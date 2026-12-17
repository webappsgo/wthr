package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	mssqldb "github.com/microsoft/go-mssqldb"
)

type mirrorRoutingConnector struct {
	remote    *sql.DB
	remoteRef *atomic.Pointer[sql.DB]
	mirror    *LocalSQLiteMirror
	users     bool
	maxAge    time.Duration
}

func (c mirrorRoutingConnector) Connect(context.Context) (driver.Conn, error) {
	if c.mirror == nil {
		return nil, ErrDatabaseMaintenance
	}
	return &mirrorRoutingConn{connector: c}, nil
}

func (c mirrorRoutingConnector) remoteDB() *sql.DB {
	if c.remoteRef != nil {
		return c.remoteRef.Load()
	}
	return c.remote
}

func (c mirrorRoutingConnector) Driver() driver.Driver { return mirrorRoutingDriver{} }

type mirrorRoutingDriver struct{}

func (mirrorRoutingDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("mirror routing driver requires a connector")
}

type mirrorRoutingConn struct {
	connector mirrorRoutingConnector
	tx        *mirrorRoutingTx
}

func (c *mirrorRoutingConn) Close() error { return nil }
func (c *mirrorRoutingConn) Prepare(query string) (driver.Stmt, error) {
	return &mirrorRoutingStmt{conn: c, query: query}, nil
}
func (c *mirrorRoutingConn) PrepareContext(_ context.Context, query string) (driver.Stmt, error) {
	return c.Prepare(query)
}
func (c *mirrorRoutingConn) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}
func (c *mirrorRoutingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.maintenance() {
		return nil, ErrDatabaseMaintenance
	}
	if c.degraded() {
		if !opts.ReadOnly && !c.connector.mirror.beginJournalWrite() {
			return nil, ErrDatabaseMaintenance
		}
		tx, err := c.localDB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.IsolationLevel(opts.Isolation), ReadOnly: opts.ReadOnly})
		if err != nil {
			if !opts.ReadOnly {
				c.connector.mirror.endJournalWrite()
			}
			return nil, err
		}
		c.tx = &mirrorRoutingTx{conn: c, local: tx, journalGate: !opts.ReadOnly}
		return c.tx, nil
	}
	remote := c.connector.remoteDB()
	if remote == nil {
		return nil, ErrDatabaseMaintenance
	}
	remoteTx, err := remote.BeginTx(ctx, &sql.TxOptions{Isolation: sql.IsolationLevel(opts.Isolation), ReadOnly: opts.ReadOnly})
	if err != nil {
		if !isRemoteConnectionError(err) || !c.transitionToDegraded(err) {
			return nil, err
		}
		localTx, localErr := c.localDB().BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable, ReadOnly: opts.ReadOnly})
		if localErr != nil {
			return nil, localErr
		}
		journalGate := !opts.ReadOnly
		if journalGate && !c.connector.mirror.beginJournalWrite() {
			_ = localTx.Rollback()
			return nil, ErrDatabaseMaintenance
		}
		c.tx = &mirrorRoutingTx{conn: c, local: localTx, journalGate: journalGate}
		return c.tx, nil
	}
	localTx, localErr := c.localDB().BeginTx(ctx, nil)
	if localErr != nil {
		_ = remoteTx.Rollback()
		return &mirrorRoutingTx{conn: c, remote: remoteTx}, nil
	}
	var startSeq int64
	if err := localTx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0) FROM mirror_journal`).Scan(&startSeq); err != nil {
		_ = localTx.Rollback()
		localTx = nil
	}
	c.tx = &mirrorRoutingTx{conn: c, remote: remoteTx, local: localTx, startSeq: startSeq}
	return c.tx, nil
}

func (c *mirrorRoutingConn) degraded() bool {
	return c.connector.mirror.State() == "degraded"
}

func (c *mirrorRoutingConn) maintenance() bool {
	return c.connector.mirror.State() == "maintenance"
}

func (c *mirrorRoutingConn) localDB() *sql.DB {
	if c.connector.users {
		return c.connector.mirror.UsersDB()
	}
	return c.connector.mirror.DB()
}

func (c *mirrorRoutingConn) transitionToDegraded(err error) bool {
	status := c.connector.mirror.Status(context.Background())
	if !status.Synced {
		c.connector.mirror.SetState("maintenance", err)
		return false
	}
	if status.State != "degraded" {
		c.connector.mirror.SetState("degraded", err)
	}
	return true
}

func (c *mirrorRoutingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.maintenance() {
		return nil, ErrDatabaseMaintenance
	}
	if c.tx != nil {
		return c.tx.ExecContext(ctx, query, args)
	}
	values := namedValuesToSQLArgs(args)
	if c.degraded() {
		if !c.connector.mirror.beginJournalWrite() {
			return nil, ErrDatabaseMaintenance
		}
		defer c.connector.mirror.endJournalWrite()
		return c.localDB().ExecContext(ctx, query, values...)
	}
	remote := c.connector.remoteDB()
	if remote == nil {
		return nil, ErrDatabaseMaintenance
	}
	result, err := remote.ExecContext(ctx, query, values...)
	if err != nil {
		if !isRemoteConnectionError(err) || !c.transitionToDegraded(err) {
			return nil, err
		}
		return c.localDB().ExecContext(ctx, query, values...)
	}
	if isMirrorWrite(query) {
		if mirrorErr := c.applyHealthyWrite(ctx, query, values); mirrorErr != nil {
			c.markQueryTablesDirty(ctx, query)
			log.Printf("WARN: remote write succeeded but the local database mirror could not be updated; the affected table will bypass the mirror until sync")
		}
	}
	return result, nil
}

func (c *mirrorRoutingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.maintenance() {
		return nil, ErrDatabaseMaintenance
	}
	if c.tx != nil {
		return c.tx.QueryContext(ctx, query, args)
	}
	values := namedValuesToSQLArgs(args)
	if c.degraded() {
		if isMirrorWrite(query) {
			if !c.connector.mirror.beginJournalWrite() {
				return nil, ErrDatabaseMaintenance
			}
			defer c.connector.mirror.endJournalWrite()
		}
		return queryRows(ctx, c.localDB(), query, values...)
	}
	if !isMirrorWrite(query) && c.canReadMirror(ctx, query) {
		rows, err := queryRows(ctx, c.localDB(), query, values...)
		if err == nil {
			return rows, nil
		}
	}
	remote := c.connector.remoteDB()
	if remote == nil {
		return nil, ErrDatabaseMaintenance
	}
	rows, err := queryRows(ctx, remote, query, values...)
	if err == nil {
		if isMirrorWrite(query) {
			if mirrorErr := c.applyHealthyWrite(ctx, query, values); mirrorErr != nil {
				c.markQueryTablesDirty(ctx, query)
				log.Printf("WARN: remote write succeeded but the local database mirror could not be updated; the affected table will bypass the mirror until sync")
			}
		}
		return rows, nil
	}
	if !isRemoteConnectionError(err) || !c.transitionToDegraded(err) {
		return nil, err
	}
	localRows, localErr := queryRows(ctx, c.localDB(), query, values...)
	if localErr == nil && isMirrorWrite(query) {
		_ = localRows.Close()
	}
	return localRows, localErr
}

func (c *mirrorRoutingConn) Ping(ctx context.Context) error {
	if c.maintenance() {
		return ErrDatabaseMaintenance
	}
	if c.degraded() {
		return ErrDatabaseMaintenance
	}
	remote := c.connector.remoteDB()
	if remote == nil {
		return ErrDatabaseMaintenance
	}
	return remote.PingContext(ctx)
}

func (c *mirrorRoutingConn) canReadMirror(ctx context.Context, query string) bool {
	tables := mirrorTablesInQuery(query)
	if len(tables) == 0 {
		return false
	}
	for _, name := range tables {
		localName := name
		for _, table := range standardMirrorTables(nil, nil) {
			if strings.EqualFold(table.name, name) {
				if table.users {
					if !c.connector.users {
						return false
					}
					localName = "usr_" + table.name
				} else if c.connector.users {
					return false
				}
				break
			}
		}
		if !c.connector.mirror.TableFresh(ctx, localName, c.connector.maxAge) {
			return false
		}
	}
	return true
}

func (c *mirrorRoutingConn) applyHealthyWrite(ctx context.Context, query string, args []any) error {
	tx, err := c.localDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=0 WHERE singleton=1`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=1 WHERE singleton=1`); err != nil {
		return err
	}
	return tx.Commit()
}

func (c *mirrorRoutingConn) markQueryTablesDirty(ctx context.Context, query string) {
	for _, table := range mirrorTablesInQuery(query) {
		localName := table
		for _, item := range standardMirrorTables(nil, nil) {
			if strings.EqualFold(item.name, table) && item.users == c.connector.users && item.users {
				localName = "usr_" + item.name
				break
			}
		}
		_ = c.connector.mirror.MarkDirty(ctx, localName, "*")
	}
}

func isMirrorWrite(query string) bool {
	trimmed := strings.TrimSpace(strings.ToLower(query))
	return strings.HasPrefix(trimmed, "insert ") || strings.HasPrefix(trimmed, "update ") || strings.HasPrefix(trimmed, "delete ") || strings.HasPrefix(trimmed, "replace ")
}

func mirrorTablesInQuery(query string) []string {
	return mirrorQueryTables(query)
}

var mirrorTablePattern = regexp.MustCompile(`(?i)\b(?:FROM|JOIN|UPDATE|INTO)\s+([a-zA-Z_][a-zA-Z0-9_]*)`)

func mirrorQueryTables(query string) []string {
	seen := make(map[string]bool)
	var tables []string
	for _, match := range mirrorTablePattern.FindAllStringSubmatch(query, -1) {
		if len(match) != 2 {
			continue
		}
		name := strings.Trim(match[1], `"`)
		if !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			tables = append(tables, name)
		}
	}
	return tables
}

func namedValuesToSQLArgs(args []driver.NamedValue) []any {
	values := make([]any, len(args))
	for index, arg := range args {
		if arg.Name == "" {
			values[index] = arg.Value
		} else {
			values[index] = sql.Named(arg.Name, arg.Value)
		}
	}
	return values
}

type mirrorQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func queryRows(ctx context.Context, db mirrorQueryer, query string, args ...any) (driver.Rows, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		_ = rows.Close()
		return nil, err
	}
	return &mirrorSQLRows{rows: rows, columns: columns}, nil
}

type mirrorSQLRows struct {
	rows    *sql.Rows
	columns []string
}

func (r *mirrorSQLRows) Columns() []string { return r.columns }
func (r *mirrorSQLRows) Close() error      { return r.rows.Close() }
func (r *mirrorSQLRows) Next(dest []driver.Value) error {
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}
		return io.EOF
	}
	values := make([]any, len(dest))
	pointers := make([]any, len(dest))
	for index := range values {
		pointers[index] = &values[index]
	}
	if err := r.rows.Scan(pointers...); err != nil {
		return err
	}
	for index, value := range values {
		converted, err := mirrorDriverValue(value)
		if err != nil {
			return err
		}
		dest[index] = converted
	}
	return nil
}

func mirrorDriverValue(value any) (driver.Value, error) {
	switch typed := value.(type) {
	case nil, int64, float64, bool, []byte, string, time.Time:
		return typed, nil
	case int:
		return int64(typed), nil
	case int8:
		return int64(typed), nil
	case int16:
		return int64(typed), nil
	case int32:
		return int64(typed), nil
	case uint:
		return int64(typed), nil
	case uint8:
		return int64(typed), nil
	case uint16:
		return int64(typed), nil
	case uint32:
		return int64(typed), nil
	case uint64:
		if typed > uint64(^uint64(0)>>1) {
			return nil, fmt.Errorf("database value is outside int64 range")
		}
		return int64(typed), nil
	default:
		return nil, fmt.Errorf("unsupported database result type %T", value)
	}
}

type mirrorRoutingStmt struct {
	conn  *mirrorRoutingConn
	query string
}

func (s *mirrorRoutingStmt) Close() error  { return nil }
func (s *mirrorRoutingStmt) NumInput() int { return -1 }
func (s *mirrorRoutingStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), namedMirrorValues(args))
}
func (s *mirrorRoutingStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), namedMirrorValues(args))
}
func (s *mirrorRoutingStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}
func (s *mirrorRoutingStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}

type mirrorRoutingTx struct {
	conn        *mirrorRoutingConn
	remote      *sql.Tx
	local       *sql.Tx
	startSeq    int64
	closed      bool
	journalGate bool
}

func (tx *mirrorRoutingTx) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	values := namedValuesToSQLArgs(args)
	if tx.remote == nil {
		return tx.local.ExecContext(ctx, query, values...)
	}
	result, err := tx.remote.ExecContext(ctx, query, values...)
	if err != nil {
		if !isRemoteConnectionError(err) || !tx.conn.transitionToDegraded(err) || tx.local == nil || !tx.enableJournalGate() {
			return nil, err
		}
		_ = tx.remote.Rollback()
		tx.remote = nil
		return tx.local.ExecContext(ctx, query, values...)
	}
	if tx.local != nil {
		if _, err := tx.local.ExecContext(ctx, query, values...); err != nil {
			_ = tx.local.Rollback()
			tx.local = nil
			tx.conn.markQueryTablesDirty(ctx, query)
		}
	}
	return result, nil
}

func (tx *mirrorRoutingTx) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	values := namedValuesToSQLArgs(args)
	if tx.remote == nil {
		return queryRows(ctx, tx.local, query, values...)
	}
	rows, err := queryRows(ctx, tx.remote, query, values...)
	if err != nil && isRemoteConnectionError(err) && tx.conn.transitionToDegraded(err) && tx.local != nil && tx.enableJournalGate() {
		_ = tx.remote.Rollback()
		tx.remote = nil
		return queryRows(ctx, tx.local, query, values...)
	}
	if err == nil && isMirrorWrite(query) && tx.local != nil {
		localRows, localErr := queryRows(ctx, tx.local, query, values...)
		if localErr != nil {
			_ = tx.local.Rollback()
			tx.local = nil
			tx.conn.markQueryTablesDirty(ctx, query)
		} else {
			_ = localRows.Close()
		}
	}
	return rows, err
}

func (tx *mirrorRoutingTx) Commit() error {
	if tx.closed {
		return sql.ErrTxDone
	}
	tx.closed = true
	tx.conn.tx = nil
	defer tx.releaseJournalGate()
	if tx.remote == nil {
		return tx.local.Commit()
	}
	remoteErr := tx.remote.Commit()
	if remoteErr != nil {
		if isRemoteConnectionError(remoteErr) && tx.conn.transitionToDegraded(remoteErr) && tx.local != nil && tx.enableJournalGate() {
			return tx.local.Commit()
		}
		if tx.local != nil {
			_ = tx.local.Rollback()
		}
		return remoteErr
	}
	if tx.local == nil {
		return nil
	}
	if _, err := tx.local.Exec(`DELETE FROM mirror_journal WHERE seq>?`, tx.startSeq); err != nil {
		_ = tx.local.Rollback()
		tx.conn.markAllTablesDirty(context.Background())
		return nil
	}
	if err := tx.local.Commit(); err != nil {
		tx.conn.markAllTablesDirty(context.Background())
		log.Printf("WARN: remote transaction succeeded but the local database mirror could not commit; affected tables will bypass the mirror until sync")
	}
	return nil
}

func (tx *mirrorRoutingTx) Rollback() error {
	if tx.closed {
		return sql.ErrTxDone
	}
	tx.closed = true
	tx.conn.tx = nil
	var remoteErr, localErr error
	if tx.remote != nil {
		remoteErr = tx.remote.Rollback()
	}
	if tx.local != nil {
		localErr = tx.local.Rollback()
	}
	tx.releaseJournalGate()
	return errors.Join(remoteErr, localErr)
}

func (tx *mirrorRoutingTx) enableJournalGate() bool {
	if tx.journalGate {
		return true
	}
	if !tx.conn.connector.mirror.beginJournalWrite() {
		return false
	}
	tx.journalGate = true
	return true
}

func (tx *mirrorRoutingTx) releaseJournalGate() {
	if tx.journalGate {
		tx.conn.connector.mirror.endJournalWrite()
		tx.journalGate = false
	}
}

func (c *mirrorRoutingConn) markAllTablesDirty(ctx context.Context) {
	for _, table := range standardMirrorTables(nil, nil) {
		if table.users != c.connector.users {
			continue
		}
		name := table.name
		if table.users {
			name = "usr_" + name
		}
		_ = c.connector.mirror.MarkDirty(ctx, name, "*")
	}
}

func isRemoteConnectionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) || errors.Is(err, io.EOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) && (strings.HasPrefix(postgresError.Code, "08") || postgresError.Code == "57P01" || postgresError.Code == "57P02" || postgresError.Code == "57P03") {
		return true
	}
	var mysqlError *mysql.MySQLError
	if errors.As(err, &mysqlError) {
		switch mysqlError.Number {
		case 1040, 2002, 2003, 2006, 2013, 2055:
			return true
		}
	}
	var sqlServerError *mssqldb.Error
	if errors.As(err, &sqlServerError) {
		switch sqlServerError.Number {
		case 10053, 10054, 10060:
			return true
		}
	}
	var networkError net.Error
	return errors.As(err, &networkError)
}

var _ driver.Conn = (*mirrorRoutingConn)(nil)
var _ driver.ConnPrepareContext = (*mirrorRoutingConn)(nil)
var _ driver.ConnBeginTx = (*mirrorRoutingConn)(nil)
var _ driver.ExecerContext = (*mirrorRoutingConn)(nil)
var _ driver.QueryerContext = (*mirrorRoutingConn)(nil)
var _ driver.Pinger = (*mirrorRoutingConn)(nil)
var _ driver.StmtExecContext = (*mirrorRoutingStmt)(nil)
var _ driver.StmtQueryContext = (*mirrorRoutingStmt)(nil)
var _ driver.Tx = (*mirrorRoutingTx)(nil)
