package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	mysql "github.com/go-sql-driver/mysql"
	pgxstdlib "github.com/jackc/pgx/v5/stdlib"
	mssqldb "github.com/microsoft/go-mssqldb"
)

type mirrorUsersConnector struct {
	store   *Store
	syncing *atomic.Bool
}

func (c mirrorUsersConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := sqliteStoreConnector{store: c.store}.Connect(ctx)
	if err != nil {
		return nil, err
	}
	rw := &rewritingConn{base: conn, dialect: "sqlite", tablePrefix: "usr_"}
	return &guardedMirrorConn{rewriter: rw, store: c.store, syncing: c.syncing}, nil
}

func (c mirrorUsersConnector) Driver() driver.Driver { return sqliteStoreDriver{} }

type mirrorServerConnector struct {
	store   *Store
	syncing *atomic.Bool
}

func (c mirrorServerConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := sqliteStoreConnector{store: c.store}.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return &guardedMirrorConn{rewriter: &rewritingConn{base: conn, dialect: "sqlite-local"}, store: c.store, syncing: c.syncing}, nil
}

func (c mirrorServerConnector) Driver() driver.Driver { return sqliteStoreDriver{} }

type guardedMirrorConn struct {
	rewriter *rewritingConn
	store    *Store
	syncing  *atomic.Bool
}

func (c *guardedMirrorConn) check(query string) error {
	for _, match := range regexp.MustCompile(`(?i)\b(?:FROM|JOIN|UPDATE|INTO|REFERENCES|TABLE)\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(query, -1) {
		if len(match) != 2 {
			continue
		}
		table := mirrorPhysicalTable(match[1])
		if table == "cache_meta" || strings.HasPrefix(table, "mirror_") {
			continue
		}
		if !isStandardMirrorTable(table) {
			continue
		}
		var synced int
		var err error
		if conn, ok := c.rewriter.base.(*sqliteStoreConn); ok && conn.tx != nil {
			err = conn.tx.QueryRow(`SELECT COUNT(*) FROM cache_meta WHERE table_name=?`, table).Scan(&synced)
		} else {
			err = c.store.writeDB.QueryRow(`SELECT COUNT(*) FROM cache_meta WHERE table_name=?`, table).Scan(&synced)
		}
		if err != nil || synced != 1 {
			return ErrDatabaseMaintenance
		}
	}
	return nil
}

func mirrorPhysicalTable(table string) string {
	for _, item := range standardMirrorTables(nil, nil) {
		if strings.EqualFold(item.name, table) {
			if item.users {
				return "usr_" + item.name
			}
			return item.name
		}
	}
	return table
}

func isStandardMirrorTable(table string) bool {
	for _, item := range standardMirrorTables(nil, nil) {
		name := item.name
		if item.users {
			name = "usr_" + name
		}
		if strings.EqualFold(name, table) {
			return true
		}
	}
	return false
}

func (c *guardedMirrorConn) Prepare(query string) (driver.Stmt, error) {
	if err := c.check(query); err != nil {
		return nil, err
	}
	return &guardedMirrorStmt{conn: c, query: query}, nil
}

func (c *guardedMirrorConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if err := c.check(query); err != nil {
		return nil, err
	}
	return &guardedMirrorStmt{conn: c, query: query}, nil
}

func (c *guardedMirrorConn) Close() error              { return c.rewriter.Close() }
func (c *guardedMirrorConn) Begin() (driver.Tx, error) { return c.rewriter.Begin() }
func (c *guardedMirrorConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	return c.rewriter.BeginTx(ctx, opts)
}
func (c *guardedMirrorConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.syncing != nil && c.syncing.Load() {
		return nil, ErrDatabaseMaintenance
	}
	if err := c.check(query); err != nil {
		return nil, err
	}
	return c.rewriter.ExecContext(ctx, query, args)
}

type guardedMirrorStmt struct {
	conn  *guardedMirrorConn
	query string
}

func (s *guardedMirrorStmt) Close() error  { return nil }
func (s *guardedMirrorStmt) NumInput() int { return -1 }
func (s *guardedMirrorStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), namedMirrorValues(args))
}
func (s *guardedMirrorStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), namedMirrorValues(args))
}
func (s *guardedMirrorStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.conn.ExecContext(ctx, s.query, args)
}
func (s *guardedMirrorStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.conn.QueryContext(ctx, s.query, args)
}

func namedMirrorValues(values []driver.Value) []driver.NamedValue {
	args := make([]driver.NamedValue, len(values))
	for index, value := range values {
		args[index] = driver.NamedValue{Ordinal: index + 1, Value: value}
	}
	return args
}
func (c *guardedMirrorConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.check(query); err != nil {
		return nil, err
	}
	return c.rewriter.QueryContext(ctx, query, args)
}

type rewritingDriver struct {
	base        driver.Driver
	dialect     string
	tablePrefix string
}

type rewritingConn struct {
	base        driver.Conn
	dialect     string
	tablePrefix string
}

var registerRemoteDrivers sync.Once
var scopedRemoteDriversMu sync.Mutex
var scopedRemoteDrivers = make(map[string]struct{})
var remoteDBHandles sync.Map
var remoteDBTablePrefixes sync.Map
var remoteTablesOnce sync.Once
var remoteTablePrefixes map[string]string
var remoteAutoIDTables map[string]struct{}

func openRemoteSQLDriverScoped(driverName, dsn, tablePrefix string) (*sql.DB, error) {
	registerRemoteDrivers.Do(func() {
		sql.Register("wthr-postgres", &rewritingDriver{base: pgxstdlib.GetDefaultDriver(), dialect: "postgres"})
		sql.Register("wthr-mysql", &rewritingDriver{base: &mysql.MySQLDriver{}, dialect: "mysql"})
		sql.Register("wthr-mssql", &rewritingDriver{base: &mssqldb.Driver{}, dialect: "mssql"})
	})
	dialect := "postgres"
	base := driver.Driver(pgxstdlib.GetDefaultDriver())
	switch driverName {
	case "mysql", "mariadb":
		dialect, base = "mysql", &mysql.MySQLDriver{}
	case "mssql", "sqlserver":
		dialect, base = "mssql", &mssqldb.Driver{}
	}
	registered := "wthr-" + dialect
	if tablePrefix != "" {
		if tablePrefix != "srv_" && tablePrefix != "usr_" {
			return nil, fmt.Errorf("invalid remote database table prefix")
		}
		registered += "-" + strings.TrimSuffix(tablePrefix, "_")
		scopedRemoteDriversMu.Lock()
		if _, ok := scopedRemoteDrivers[registered]; !ok {
			sql.Register(registered, &rewritingDriver{base: base, dialect: dialect, tablePrefix: tablePrefix})
			scopedRemoteDrivers[registered] = struct{}{}
		}
		scopedRemoteDriversMu.Unlock()
	}
	db, err := sql.Open(registered, dsn)
	if err == nil {
		remoteDBHandles.Store(db, driverName)
		if tablePrefix != "" {
			remoteDBTablePrefixes.Store(db, tablePrefix)
		}
	}
	return db, err
}

func IsRemoteDatabase(db *sql.DB) bool {
	if db == nil {
		return false
	}
	_, ok := remoteDBHandles.Load(db)
	return ok
}

func RemoteDatabaseDialect(db *sql.DB) string {
	if db == nil {
		return ""
	}
	value, _ := remoteDBHandles.Load(db)
	dialect, _ := value.(string)
	return dialect
}

func RemoteDatabaseTablePrefix(db *sql.DB) string {
	if db == nil {
		return ""
	}
	prefix, _ := remoteDBTablePrefixes.Load(db)
	value, _ := prefix.(string)
	return value
}

func (d *rewritingDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &rewritingConn{base: conn, dialect: d.dialect, tablePrefix: d.tablePrefix}, nil
}

func (c *rewritingConn) Prepare(query string) (driver.Stmt, error) {
	statement, err := c.base.Prepare(rewriteRemoteQueryForPrefix(query, c.dialect, c.tablePrefix))
	if err != nil {
		return nil, err
	}
	return statement, nil
}

func (c *rewritingConn) Close() error { return c.base.Close() }
func (c *rewritingConn) Begin() (driver.Tx, error) {
	if conn, ok := c.base.(driver.ConnBeginTx); ok {
		return conn.BeginTx(context.Background(), driver.TxOptions{})
	}
	return nil, errors.New("underlying database driver does not support transactions")
}

func (c *rewritingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	query = rewriteRemoteQueryForPrefix(query, c.dialect, c.tablePrefix)
	if preparer, ok := c.base.(driver.ConnPrepareContext); ok {
		return preparer.PrepareContext(ctx, query)
	}
	return c.base.Prepare(query)
}

func (c *rewritingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if conn, ok := c.base.(driver.ConnBeginTx); ok {
		return conn.BeginTx(ctx, opts)
	}
	return nil, errors.New("underlying database driver does not support transactions")
}

func (c *rewritingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	query = rewriteRemoteQueryForPrefix(query, c.dialect, c.tablePrefix)
	if c.dialect == "postgres" && postgresInsertNeedsID(query) {
		if queryer, ok := c.base.(driver.QueryerContext); ok {
			rows, err := queryer.QueryContext(ctx, query+" RETURNING id", args)
			if err == nil {
				defer func() { _ = rows.Close() }()
				values := make([]driver.Value, len(rows.Columns()))
				if err := rows.Next(values); err == nil {
					id, ok := values[0].(int64)
					if !ok {
						id, _ = strconv.ParseInt(fmt.Sprint(values[0]), 10, 64)
					}
					return remoteInsertResult{lastID: id, rows: 1}, nil
				}
			}
		}
	}
	if conn, ok := c.base.(driver.ExecerContext); ok {
		return conn.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *rewritingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	query = rewriteRemoteQueryForPrefix(query, c.dialect, c.tablePrefix)
	if conn, ok := c.base.(driver.QueryerContext); ok {
		return conn.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *rewritingConn) Ping(ctx context.Context) error {
	if conn, ok := c.base.(driver.Pinger); ok {
		return conn.Ping(ctx)
	}
	return nil
}

func rewriteRemoteQuery(query, dialect string) string {
	return rewriteRemoteQueryForPrefix(query, dialect, "")
}

func rewriteRemoteQueryForPrefix(query, dialect, tablePrefix string) string {
	if dialect == "sqlite-local" {
		return query
	}
	query = rewriteRemoteTableNamesForPrefix(query, tablePrefix)
	upper := strings.ToUpper(strings.TrimSpace(query))
	if dialect == "sqlite" {
		return query
	}
	if dialect == "libsql" {
		return query
	}
	if dialect == "mysql" {
		query = rewriteMySQLConflict(query)
		if strings.HasPrefix(upper, "INSERT OR IGNORE INTO ") {
			query = "INSERT IGNORE INTO " + strings.TrimSpace(query[len("INSERT OR IGNORE INTO "):])
		}
		if strings.HasPrefix(upper, "INSERT OR REPLACE INTO ") {
			query = "REPLACE INTO " + strings.TrimSpace(query[len("INSERT OR REPLACE INTO "):])
		}
		return strings.ReplaceAll(query, "datetime('now')", "CURRENT_TIMESTAMP")
	}
	if dialect == "mssql" {
		query = strings.ReplaceAll(query, "datetime('now')", "SYSUTCDATETIME()")
		query = regexp.MustCompile(`(?i)strftime\('%s',\s*'now'\)`).ReplaceAllString(query, "DATEDIFF_BIG(SECOND, '1970-01-01', SYSUTCDATETIME())")
		query = strings.ReplaceAll(query, "INSERT OR IGNORE INTO ", "INSERT INTO ")
		return replaceQuestionMarksMSSQL(query)
	}
	if strings.HasPrefix(upper, "INSERT OR IGNORE INTO ") {
		query = "INSERT INTO " + strings.TrimSpace(query[len("INSERT OR IGNORE INTO "):])
		if !strings.Contains(strings.ToUpper(query), "ON CONFLICT") {
			query += " ON CONFLICT DO NOTHING"
		}
	}
	query = strings.ReplaceAll(query, "datetime('now')", "CURRENT_TIMESTAMP")
	return replaceQuestionMarks(query)
}

func rewriteRemoteTableNamesForPrefix(query, tablePrefix string) string {
	if tablePrefix != "srv_" && tablePrefix != "usr_" {
		return rewriteRemoteTableNames(query)
	}
	schema := ServerSchema
	if tablePrefix == "usr_" {
		schema = UsersSchema
	} else if tablePrefix == "srv_" {
		schema += "\n" + ClusterSchema
	}
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
		if len(match) != 2 {
			continue
		}
		name := match[1]
		pattern := regexp.MustCompile(`(?i)(\b(?:FROM|JOIN|UPDATE|INTO|REFERENCES|TABLE|ON)\s+)` + regexp.QuoteMeta(name) + `\b`)
		query = pattern.ReplaceAllString(query, "${1}"+tablePrefix+name)
		createTable := regexp.MustCompile(`(?i)(\bCREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+)` + regexp.QuoteMeta(name) + `\b`)
		query = createTable.ReplaceAllString(query, "${1}"+tablePrefix+name)
	}
	if tablePrefix == "srv_" {
		for name := range map[string]struct{}{"app_secrets": {}, "app_secret_revocations": {}, "cluster_locks": {}} {
			pattern := regexp.MustCompile(`(?i)(\b(?:FROM|JOIN|UPDATE|INTO|REFERENCES|TABLE|ON)\s+)` + regexp.QuoteMeta(name) + `\b`)
			query = pattern.ReplaceAllString(query, "${1}"+tablePrefix+name)
			createTable := regexp.MustCompile(`(?i)(\bCREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+)` + regexp.QuoteMeta(name) + `\b`)
			query = createTable.ReplaceAllString(query, "${1}"+tablePrefix+name)
		}
	}
	return query
}

func replaceQuestionMarksMSSQL(query string) string {
	var out strings.Builder
	index := 0
	quote := byte(0)
	for i := 0; i < len(query); i++ {
		character := query[i]
		if quote == '[' {
			out.WriteByte(character)
			if character == ']' {
				quote = 0
			}
			continue
		}
		if quote != 0 {
			out.WriteByte(character)
			if character == quote {
				if i+1 < len(query) && query[i+1] == quote {
					i++
					out.WriteByte(query[i])
				} else {
					quote = 0
				}
			}
			continue
		}
		if character == '\'' || character == '"' || character == '[' {
			quote = character
			out.WriteByte(character)
			continue
		}
		if character == '?' {
			index++
			fmt.Fprintf(&out, "@p%d", index)
			continue
		}
		out.WriteByte(character)
	}
	return out.String()
}

func rewriteRemoteTableNames(query string) string {
	remoteTablesOnce.Do(func() {
		remoteTablePrefixes = make(map[string]string)
		remoteAutoIDTables = make(map[string]struct{})
		for _, schema := range []struct{ prefix, ddl string }{{"srv_", ServerSchema + "\n" + ClusterSchema}, {"usr_", UsersSchema}} {
			for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema.ddl, -1) {
				remoteTablePrefixes[strings.ToLower(match[1])] = schema.prefix + match[1]
				body := regexp.MustCompile(`(?is)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+` + regexp.QuoteMeta(match[1]) + `\s*\((.*?)\n\)`).FindStringSubmatch(schema.ddl)
				if len(body) == 2 && regexp.MustCompile(`(?i)\bid\s+INTEGER\s+PRIMARY\s+KEY\s+AUTOINCREMENT\b`).MatchString(body[1]) {
					remoteAutoIDTables[strings.ToLower(match[1])] = struct{}{}
				}
			}
		}
		remoteTablePrefixes["app_secrets"] = "srv_app_secrets"
		remoteTablePrefixes["app_secret_revocations"] = "srv_app_secret_revocations"
		remoteTablePrefixes["cluster_locks"] = "srv_cluster_locks"
	})
	for name, prefixed := range remoteTablePrefixes {
		pattern := regexp.MustCompile(`(?i)(\b(?:FROM|JOIN|UPDATE|INTO|REFERENCES|TABLE|ON)\s+)` + regexp.QuoteMeta(name) + `\b`)
		query = pattern.ReplaceAllString(query, "${1}"+prefixed)
		createTable := regexp.MustCompile(`(?i)(\bCREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+)` + regexp.QuoteMeta(name) + `\b`)
		query = createTable.ReplaceAllString(query, "${1}"+prefixed)
	}
	return query
}

func remoteTableName(name string) string {
	remoteTablesOnce.Do(func() { _ = rewriteRemoteTableNames("") })
	if rewritten, ok := remoteTablePrefixes[strings.ToLower(name)]; ok {
		return rewritten
	}
	return name
}

func remoteTableNameForPrefix(name, prefix string) string {
	if prefix != "srv_" && prefix != "usr_" {
		return remoteTableName(name)
	}
	schema := ServerSchema
	if prefix == "usr_" {
		schema = UsersSchema
	} else if prefix == "srv_" {
		schema += "\n" + ClusterSchema
	}
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
		if len(match) == 2 && strings.EqualFold(match[1], name) {
			return prefix + name
		}
	}
	if prefix == "srv_" && (name == "app_secrets" || name == "app_secret_revocations" || name == "cluster_locks") {
		return prefix + name
	}
	return name
}

func postgresInsertNeedsID(query string) bool {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(query)), "INSERT INTO ") || strings.Contains(strings.ToUpper(query), " RETURNING ") {
		return false
	}
	match := regexp.MustCompile(`(?i)^\s*INSERT\s+INTO\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindStringSubmatch(query)
	if len(match) != 2 {
		return false
	}
	remoteTablesOnce.Do(func() { _ = rewriteRemoteTableNames("") })
	_, exists := remoteAutoIDTables[strings.ToLower(strings.TrimPrefix(match[1], "srv_"))]
	if !exists {
		_, exists = remoteAutoIDTables[strings.ToLower(strings.TrimPrefix(match[1], "usr_"))]
	}
	return exists
}

type remoteInsertResult struct{ lastID, rows int64 }

func (r remoteInsertResult) LastInsertId() (int64, error) { return r.lastID, nil }
func (r remoteInsertResult) RowsAffected() (int64, error) { return r.rows, nil }

func replaceQuestionMarks(query string) string {
	var out strings.Builder
	index := 0
	quote := byte(0)
	for i := 0; i < len(query); i++ {
		char := query[i]
		if quote != 0 {
			out.WriteByte(char)
			if char == '\\' && i+1 < len(query) {
				i++
				out.WriteByte(query[i])
				continue
			}
			if char == quote {
				if i+1 < len(query) && query[i+1] == quote {
					i++
					out.WriteByte(query[i])
				} else {
					quote = 0
				}
			}
			continue
		}
		if char == '-' && i+1 < len(query) && query[i+1] == '-' {
			for i < len(query) && query[i] != '\n' {
				out.WriteByte(query[i])
				i++
			}
			if i < len(query) {
				out.WriteByte(query[i])
			}
			continue
		}
		if char == '/' && i+1 < len(query) && query[i+1] == '*' {
			for i < len(query) {
				out.WriteByte(query[i])
				if query[i] == '*' && i+1 < len(query) && query[i+1] == '/' {
					i++
					out.WriteByte(query[i])
					break
				}
				i++
			}
			continue
		}
		if char == '\'' || char == '"' || char == '`' {
			quote = char
			out.WriteByte(char)
			continue
		}
		if char == '?' {
			index++
			fmt.Fprintf(&out, "$%d", index)
			continue
		}
		out.WriteByte(char)
	}
	return out.String()
}

func rewriteMySQLConflict(query string) string {
	conflict := regexp.MustCompile(`(?is)\s+ON\s+CONFLICT\s*\([^)]*\)\s+DO\s+NOTHING\s*$`)
	if conflict.MatchString(query) {
		query = conflict.ReplaceAllString(query, "")
		query = regexp.MustCompile(`(?i)^\s*INSERT\s+INTO\s+`).ReplaceAllString(query, "INSERT IGNORE INTO ")
		return query
	}
	conflict = regexp.MustCompile(`(?is)\s+ON\s+CONFLICT\s+DO\s+NOTHING\s*$`)
	if conflict.MatchString(query) {
		query = conflict.ReplaceAllString(query, "")
		query = regexp.MustCompile(`(?i)^\s*INSERT\s+INTO\s+`).ReplaceAllString(query, "INSERT IGNORE INTO ")
		return query
	}
	update := regexp.MustCompile(`(?is)\s+ON\s+CONFLICT\s*\([^)]*\)\s+DO\s+UPDATE\s+SET\s+(.+)$`)
	if match := update.FindStringSubmatch(query); len(match) == 2 {
		assignments := regexp.MustCompile(`excluded\.([a-zA-Z_][a-zA-Z0-9_]*)`).ReplaceAllString(match[1], "VALUES($1)")
		return update.ReplaceAllString(query, " ON DUPLICATE KEY UPDATE "+assignments)
	}
	return query
}
