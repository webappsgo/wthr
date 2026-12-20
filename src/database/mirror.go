package database

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// MirrorStatus describes whether a remote-primary mirror can serve application
// traffic. It deliberately contains no database credentials or row contents.
type MirrorStatus struct {
	State     string    `json:"status"`
	LastSync  time.Time `json:"last_sync,omitempty"`
	Pending   int       `json:"pending"`
	Conflicts int       `json:"conflicts"`
	LastError string    `json:"last_error,omitempty"`
	Synced    bool      `json:"synced"`
}

// LocalSQLiteMirror owns the durable local cache and degraded-write journal.
// Application routing and recovery scheduling are managed by DualDB startup.
type LocalSQLiteMirror struct {
	store             *Store
	serverDB          *sql.DB
	usersDB           *sql.DB
	mu                sync.RWMutex
	recovery          sync.Mutex
	snapshot          sync.Mutex
	journalGate       sync.RWMutex
	syncing           atomic.Bool
	state             string
	err               string
	transitionHandler func(string, string, error)
	conflictHandler   func(string, string, string, string)
}

// OpenLocalSQLiteMirror opens the single local mirror database, with restrictive
// permissions and durable metadata/journal tables.
func OpenLocalSQLiteMirror(dataDir string) (*LocalSQLiteMirror, error) {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = "./data"
	}
	return OpenLocalSQLiteMirrorAt(filepath.Join(dataDir, "db", "cache.db"))
}

// OpenLocalSQLiteMirrorAt opens the mirror database at a configured path.
func OpenLocalSQLiteMirrorAt(path string) (*LocalSQLiteMirror, error) {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "." || path == "" {
		return nil, errors.New("mirror path is required")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create mirror directory: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, fmt.Errorf("secure mirror directory: %w", err)
	}
	store, err := OpenSQLite(path, 1)
	if err != nil {
		return nil, fmt.Errorf("open SQLite mirror: %w", err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("secure mirror file: %w", err)
	}
	const ddl = `CREATE TABLE IF NOT EXISTS cache_meta (
		table_name TEXT PRIMARY KEY,
		synced_at TEXT NOT NULL,
		watermark TEXT NOT NULL DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS mirror_journal (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		table_name TEXT NOT NULL,
		row_key TEXT NOT NULL,
		op TEXT NOT NULL CHECK(op IN ('insert','update','delete')),
		row_data TEXT NOT NULL,
		base_updated_at TEXT NOT NULL DEFAULT '',
		base_row TEXT NOT NULL DEFAULT 'null',
		written_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS mirror_dirty (
		table_name TEXT NOT NULL,
		row_key TEXT NOT NULL,
		marked_at TEXT NOT NULL,
		PRIMARY KEY(table_name,row_key)
	);
	CREATE TABLE IF NOT EXISTS mirror_conflicts (
		seq INTEGER PRIMARY KEY,
		table_name TEXT NOT NULL,
		row_key TEXT NOT NULL,
		local_updated_at TEXT NOT NULL DEFAULT '',
		remote_updated_at TEXT NOT NULL DEFAULT '',
		recorded_at TEXT NOT NULL
	);
	CREATE TABLE IF NOT EXISTS mirror_control (
		singleton INTEGER PRIMARY KEY CHECK(singleton=1),
		journal_enabled INTEGER NOT NULL DEFAULT 1 CHECK(journal_enabled IN (0,1))
	);`
	if _, err := store.DB().Exec(ddl); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror metadata: %w", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO mirror_control(singleton,journal_enabled) VALUES(1,1) ON CONFLICT(singleton) DO NOTHING`); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror journal control: %w", err)
	}
	if err := ensureMirrorJournalBaseRow(store.DB()); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("upgrade mirror journal metadata: %w", err)
	}
	if err := executeSchemaBase(store.DB(), ServerSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror server schema: %w", err)
	}
	mirrorUsersSchema := rewriteMirrorUsersSchema(UsersSchema)
	if err := executeSchemaBase(store.DB(), mirrorUsersSchema, false); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror users schema: %w", err)
	}
	if err := executeSchemaBase(store.DB(), ServerSchema, true); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror server indexes: %w", err)
	}
	if err := executeSchemaBase(store.DB(), mirrorUsersSchema, true); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror users indexes: %w", err)
	}
	if err := initializeMirrorJournalTriggers(store.DB()); err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("initialize mirror journal triggers: %w", err)
	}
	mirror := &LocalSQLiteMirror{store: store, state: "maintenance"}
	serverDB := sql.OpenDB(mirrorServerConnector{store: store, syncing: &mirror.syncing})
	serverDB.SetMaxOpenConns(1)
	serverDB.SetMaxIdleConns(1)
	usersDB := sql.OpenDB(mirrorUsersConnector{store: store, syncing: &mirror.syncing})
	usersDB.SetMaxOpenConns(1)
	usersDB.SetMaxIdleConns(1)
	mirror.serverDB = serverDB
	mirror.usersDB = usersDB
	return mirror, nil
}

type mirrorSchemaColumn struct {
	name       string
	primaryKey int
}

func initializeMirrorJournalTriggers(db *sql.DB) error {
	for _, table := range standardMirrorTables(nil, nil) {
		localName := table.name
		if table.users {
			localName = "usr_" + table.name
		}
		columns, err := readMirrorColumns(db, localName)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", localName, err)
		}
		var keys []mirrorSchemaColumn
		for _, column := range columns {
			if column.primaryKey > 0 {
				keys = append(keys, column)
			}
		}
		if len(keys) == 0 {
			return fmt.Errorf("table %s has no primary key for degraded-write journaling", localName)
		}
		for _, operation := range []string{"insert", "update", "delete"} {
			trigger, err := mirrorJournalTriggerSQL(localName, operation, columns, keys)
			if err != nil {
				return err
			}
			if _, err := db.Exec(trigger); err != nil {
				return fmt.Errorf("create %s journal trigger for %s: %w", operation, localName, err)
			}
		}
	}
	return nil
}

func readMirrorColumns(db *sql.DB, table string) (columns []mirrorSchemaColumn, retErr error) {
	rows, err := db.Query(`PRAGMA table_info(` + quoteMirrorIdentifier(table) + `)`)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, err
		}
		columns = append(columns, mirrorSchemaColumn{name: name, primaryKey: primaryKey})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, fmt.Errorf("table does not exist")
	}
	return columns, nil
}

func mirrorJournalTriggerSQL(table, operation string, columns, keys []mirrorSchemaColumn) (string, error) {
	if operation != "insert" && operation != "update" && operation != "delete" {
		return "", fmt.Errorf("unsupported mirror journal operation %q", operation)
	}
	triggerName := quoteMirrorIdentifier("mirror_journal_" + table + "_" + operation)
	quotedTable := quoteMirrorIdentifier(table)
	values := func(prefix string, fields []mirrorSchemaColumn) string {
		parts := make([]string, 0, len(fields)*2)
		for _, column := range fields {
			name := strings.ReplaceAll(column.name, "'", "''")
			ref := prefix + "." + quoteMirrorIdentifier(column.name)
			parts = append(parts, "'"+name+"'", "CASE WHEN typeof("+ref+")='blob' THEN json_object('__wthr_blob__',hex("+ref+")) ELSE "+ref+" END")
		}
		return "json_object(" + strings.Join(parts, ",") + ")"
	}
	keyData := values("NEW", keys)
	rowPrefix := "NEW"
	basePrefix := "OLD"
	baseUpdatedAt := `''`
	rowData := values(rowPrefix, columns)
	baseRow := values(basePrefix, columns)
	if operation == "delete" {
		keyData = values("OLD", keys)
		rowData = values("OLD", columns)
	}
	if operation == "insert" {
		baseRow = `'null'`
	} else {
		for _, column := range columns {
			if strings.EqualFold(column.name, "updated_at") {
				baseUpdatedAt = "COALESCE(CAST(OLD." + quoteMirrorIdentifier(column.name) + " AS TEXT),'')"
				break
			}
		}
	}
	return "CREATE TRIGGER IF NOT EXISTS " + triggerName + " AFTER " + strings.ToUpper(operation) + " ON " + quotedTable +
		" WHEN (SELECT journal_enabled FROM mirror_control WHERE singleton=1)=1 BEGIN INSERT INTO mirror_journal(table_name,row_key,op,row_data,base_updated_at,base_row,written_at) VALUES('" +
		strings.ReplaceAll(table, "'", "''") + "'," + keyData + ",'" + operation + "'," + rowData + "," + baseUpdatedAt + "," + baseRow + ",strftime('%Y-%m-%dT%H:%M:%fZ','now')); END", nil
}

func quoteMirrorIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

func ensureMirrorJournalBaseRow(db *sql.DB) (resultErr error) {
	rows, err := db.Query(`PRAGMA table_info(mirror_journal)`)
	if err != nil {
		return err
	}
	defer func() {
		if err := rows.Close(); resultErr == nil {
			resultErr = err
		}
	}()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return err
		}
		if name == "base_row" {
			return rows.Err()
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = db.Exec(`ALTER TABLE mirror_journal ADD COLUMN base_row TEXT NOT NULL DEFAULT 'null'`)
	return err
}

func rewriteMirrorUsersSchema(schema string) string {
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
		if len(match) != 2 {
			continue
		}
		name := match[1]
		tablePattern := regexp.MustCompile(`(?i)(\b(?:FROM|JOIN|UPDATE|INTO|REFERENCES|TABLE|ON)\s+)` + regexp.QuoteMeta(name) + `\b`)
		schema = tablePattern.ReplaceAllString(schema, "${1}usr_"+name)
		createPattern := regexp.MustCompile(`(?i)(\bCREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+)` + regexp.QuoteMeta(name) + `\b`)
		schema = createPattern.ReplaceAllString(schema, "${1}usr_"+name)
	}
	for _, match := range regexp.MustCompile(`(?i)CREATE\s+(?:UNIQUE\s+)?INDEX\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
		if len(match) != 2 {
			continue
		}
		name := match[1]
		schema = regexp.MustCompile(`(?i)(\bINDEX\s+IF\s+NOT\s+EXISTS\s+)`+regexp.QuoteMeta(name)+`\b`).ReplaceAllString(schema, "${1}usr_"+name)
	}
	return schema
}

// DB returns the mirror's routed SQLite handle for scoped data-layer use.
func (m *LocalSQLiteMirror) DB() *sql.DB {
	if m == nil || m.store == nil {
		return nil
	}
	return m.serverDB
}

// UsersDB returns the users-scoped SQLite handle for the namespaced mirror tables.
func (m *LocalSQLiteMirror) UsersDB() *sql.DB {
	if m == nil {
		return nil
	}
	return m.usersDB
}

type mirrorTable struct {
	name   string
	prefix string
	db     *sql.DB
	users  bool
}

func standardMirrorTables(serverDB, usersDB *sql.DB) []mirrorTable {
	tables := make([]mirrorTable, 0)
	for _, source := range []struct {
		schema string
		prefix string
		db     *sql.DB
		users  bool
	}{{ServerSchema, "srv_", serverDB, false}, {UsersSchema, "usr_", usersDB, true}} {
		for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(source.schema, -1) {
			if len(match) != 2 || strings.EqualFold(match[1], "rate_limits") {
				continue
			}
			tables = append(tables, mirrorTable{name: match[1], prefix: source.prefix, db: source.db, users: source.users})
		}
	}
	return tables
}

// Snapshot copies every standard remote table, committing each table and its
// freshness metadata atomically. User tables use their usr_ mirror namespace.
func (m *LocalSQLiteMirror) Snapshot(ctx context.Context, serverDB, usersDB *sql.DB) error {
	if m == nil || m.store == nil || serverDB == nil || usersDB == nil {
		return ErrDatabaseMaintenance
	}
	m.snapshot.Lock()
	defer m.snapshot.Unlock()
	var pending int
	if err := m.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil {
		return err
	}
	if pending != 0 {
		return errors.New("cannot replace mirror while journal entries are pending")
	}
	for _, table := range standardMirrorTables(serverDB, usersDB) {
		remoteTable := table.prefix + table.name
		localTable := table.name
		targetDB := m.store.DB()
		if table.users {
			localTable = "usr_" + table.name
			targetDB = m.store.DB()
		}
		if err := snapshotMirrorTable(ctx, targetDB, table.db, remoteTable, localTable); err != nil {
			return fmt.Errorf("snapshot mirror table %s: %w", remoteTable, err)
		}
	}
	return nil
}

// Reconcile refreshes connected mirror tables from their remote watermarks.
// Tables without updated_at and dirty tables are replaced in full.
func (m *LocalSQLiteMirror) Reconcile(ctx context.Context, serverDB, usersDB *sql.DB) error {
	if m == nil || m.store == nil || serverDB == nil || usersDB == nil {
		return ErrDatabaseMaintenance
	}
	m.snapshot.Lock()
	defer m.snapshot.Unlock()
	for _, table := range standardMirrorTables(serverDB, usersDB) {
		remoteTable := table.prefix + table.name
		localTable := table.name
		if table.users {
			localTable = "usr_" + table.name
		}
		if m.IsDirty(ctx, localTable) {
			if err := snapshotMirrorTable(ctx, m.store.DB(), table.db, remoteTable, localTable); err != nil {
				return fmt.Errorf("reconcile dirty mirror table %s: %w", remoteTable, err)
			}
			continue
		}
		if err := reconcileMirrorTable(ctx, m.store.DB(), table.db, remoteTable, localTable); err != nil {
			return fmt.Errorf("reconcile mirror table %s: %w", remoteTable, err)
		}
	}
	return nil
}

func reconcileMirrorTable(ctx context.Context, localDB, remoteDB *sql.DB, remoteTable, localTable string) error {
	if !mirrorIdentifier.MatchString(remoteTable) || !mirrorIdentifier.MatchString(localTable) {
		return errors.New("mirror table name is invalid")
	}
	columns, err := readMirrorColumns(localDB, localTable)
	if err != nil {
		return err
	}
	var keys, names []string
	for _, column := range columns {
		names = append(names, column.name)
		if column.primaryKey > 0 {
			keys = append(keys, column.name)
		}
	}
	if len(keys) == 0 {
		return fmt.Errorf("table %s has no primary key", localTable)
	}
	var watermark string
	if err := localDB.QueryRowContext(ctx, `SELECT watermark FROM cache_meta WHERE table_name=?`, localTable).Scan(&watermark); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	hasUpdatedAt := false
	for _, column := range names {
		if strings.EqualFold(column, "updated_at") {
			hasUpdatedAt = true
			break
		}
	}
	full := watermark == "" || !hasUpdatedAt
	var changedRows [][]any
	query := `SELECT * FROM ` + remoteTable
	var args []any
	if !full {
		query += ` WHERE updated_at >= ?`
		args = append(args, watermark)
	}
	rows, err := remoteDB.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]any, len(names))
		pointers := make([]any, len(values))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			_ = rows.Close()
			return err
		}
		for index, value := range values {
			if raw, ok := value.([]byte); ok {
				values[index] = append([]byte(nil), raw...)
			}
		}
		changedRows = append(changedRows, values)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	remoteKeys, err := readMirrorKeySet(ctx, remoteDB, remoteTable, keys)
	if err != nil {
		return err
	}
	localWatermark := ""
	if hasUpdatedAt {
		var value any
		if err := remoteDB.QueryRowContext(ctx, `SELECT MAX(updated_at) FROM `+remoteTable).Scan(&value); err != nil {
			return err
		}
		if value != nil {
			localWatermark = fmt.Sprint(value)
		}
	}
	tx, err := localDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=0 WHERE singleton=1`); err != nil {
		return err
	}
	quotedColumns := quoteMirrorColumns(names)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")
	updates := make([]string, 0, len(names)-len(keys))
	keySet := make(map[string]bool, len(keys))
	for _, key := range keys {
		keySet[key] = true
	}
	for _, name := range names {
		if !keySet[name] {
			quoted := quoteMirrorIdentifier(name)
			updates = append(updates, quoted+"=excluded."+quoted)
		}
	}
	statement := `INSERT INTO ` + quoteMirrorIdentifier(localTable) + ` (` + quotedColumns + `) VALUES (` + placeholders + `) ON CONFLICT (` + quoteMirrorColumns(keys) + `) `
	if len(updates) == 0 {
		statement += `DO NOTHING`
	} else {
		statement += `DO UPDATE SET ` + strings.Join(updates, ",")
	}
	for _, values := range changedRows {
		if _, err := tx.ExecContext(ctx, statement, values...); err != nil {
			return err
		}
	}
	localKeys, err := readMirrorKeySetTx(ctx, tx, localTable, keys)
	if err != nil {
		return err
	}
	for keyToken, keyValues := range localKeys {
		if _, exists := remoteKeys[keyToken]; exists {
			continue
		}
		predicate, keyArgs, err := mirrorKeyPredicate(keys, keyValues)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+quoteMirrorIdentifier(localTable)+` WHERE `+predicate, keyArgs...); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO cache_meta(table_name,synced_at,watermark) VALUES(?,?,?) ON CONFLICT(table_name) DO UPDATE SET synced_at=excluded.synced_at,watermark=excluded.watermark`, localTable, time.Now().UTC().Format(time.RFC3339Nano), localWatermark); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mirror_dirty WHERE table_name=?`, localTable); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=1 WHERE singleton=1`); err != nil {
		return err
	}
	return tx.Commit()
}

func quoteMirrorColumns(columns []string) string {
	quoted := make([]string, len(columns))
	for index, column := range columns {
		quoted[index] = quoteMirrorIdentifier(column)
	}
	return strings.Join(quoted, ",")
}

func readMirrorKeySet(ctx context.Context, db *sql.DB, table string, keys []string) (result map[string][]any, retErr error) {
	if !mirrorIdentifier.MatchString(table) {
		return nil, errors.New("remote mirror table name is invalid")
	}
	for _, key := range keys {
		if !mirrorIdentifier.MatchString(key) {
			return nil, errors.New("remote mirror key column is invalid")
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT `+strings.Join(keys, ",")+` FROM `+table)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	return readMirrorKeyRows(rows, keys)
}

func readMirrorKeySetTx(ctx context.Context, tx *sql.Tx, table string, keys []string) (result map[string][]any, retErr error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+quoteMirrorColumns(keys)+` FROM `+quoteMirrorIdentifier(table))
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, closeErr)
		}
	}()
	return readMirrorKeyRows(rows, keys)
}

func readMirrorKeyRows(rows *sql.Rows, keys []string) (map[string][]any, error) {
	result := make(map[string][]any)
	for rows.Next() {
		values := make([]any, len(keys))
		pointers := make([]any, len(keys))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		for index, value := range values {
			values[index] = normalizeMirrorValue(value)
		}
		encoded, err := json.Marshal(values)
		if err != nil {
			return nil, err
		}
		result[string(encoded)] = values
	}
	return result, rows.Err()
}

func mirrorKeyPredicate(keys []string, values []any) (string, []any, error) {
	if len(keys) == 0 || len(keys) != len(values) {
		return "", nil, errors.New("mirror key columns and values do not match")
	}
	conditions := make([]string, len(keys))
	for index, key := range keys {
		if !mirrorIdentifier.MatchString(key) {
			return "", nil, fmt.Errorf("invalid mirror key column %q", key)
		}
		conditions[index] = quoteMirrorIdentifier(key) + `=?`
	}
	return strings.Join(conditions, " AND "), values, nil
}

func snapshotMirrorTable(ctx context.Context, localDB, remoteDB *sql.DB, remoteTable, localTable string) error {
	rows, err := remoteDB.QueryContext(ctx, "SELECT * FROM "+remoteTable)
	if err != nil {
		return err
	}
	columns, err := rows.Columns()
	if err != nil {
		_ = rows.Close()
		return err
	}
	var records [][]any
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			_ = rows.Close()
			return err
		}
		for i, value := range values {
			if bytes, ok := value.([]byte); ok {
				values[i] = append([]byte(nil), bytes...)
			}
		}
		records = append(records, values)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	tx, err := localDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=0 WHERE singleton=1`); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+localTable); err != nil {
		return err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
	quotedColumns := make([]string, len(columns))
	for i, column := range columns {
		quotedColumns[i] = `"` + strings.ReplaceAll(column, `"`, `""`) + `"`
	}
	statement := "INSERT INTO " + localTable + " (" + strings.Join(quotedColumns, ",") + ") VALUES (" + placeholders + ")"
	for _, values := range records {
		if _, err := tx.ExecContext(ctx, statement, values...); err != nil {
			return err
		}
	}
	watermark := ""
	for _, column := range columns {
		if strings.EqualFold(column, "updated_at") {
			var value any
			if err := remoteDB.QueryRowContext(ctx, "SELECT MAX(updated_at) FROM "+remoteTable).Scan(&value); err != nil {
				return err
			}
			if value != nil {
				watermark = fmt.Sprint(value)
			}
			break
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cache_meta(table_name,synced_at,watermark) VALUES(?,?,?) ON CONFLICT(table_name) DO UPDATE SET synced_at=excluded.synced_at,watermark=excluded.watermark`, localTable, time.Now().UTC().Format(time.RFC3339Nano), watermark)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM mirror_dirty WHERE table_name=?`, localTable); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=1 WHERE singleton=1`); err != nil {
		return err
	}
	return tx.Commit()
}

// TableFresh reports whether a table has a committed snapshot within maxAge
// and has no unresolved dirty rows.
func (m *LocalSQLiteMirror) TableFresh(ctx context.Context, table string, maxAge time.Duration) bool {
	if m == nil || m.store == nil || table == "" || maxAge <= 0 {
		return false
	}
	var syncedAt string
	if err := m.store.DB().QueryRowContext(ctx, `SELECT synced_at FROM cache_meta WHERE table_name=?`, table).Scan(&syncedAt); err != nil {
		return false
	}
	parsed, err := time.Parse(time.RFC3339Nano, syncedAt)
	if err != nil || time.Since(parsed) > maxAge {
		return false
	}
	var dirty int
	if err := m.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_dirty WHERE table_name=?`, table).Scan(&dirty); err != nil {
		return false
	}
	return dirty == 0
}

// MarkDirty records a mirror row that must not be served until its table is
// successfully reconciled.
func (m *LocalSQLiteMirror) MarkDirty(ctx context.Context, table, key string) error {
	if m == nil || m.store == nil || table == "" || key == "" {
		return ErrDatabaseMaintenance
	}
	_, err := m.store.DB().ExecContext(ctx, `INSERT INTO mirror_dirty(table_name,row_key,marked_at) VALUES(?,?,?) ON CONFLICT(table_name,row_key) DO UPDATE SET marked_at=excluded.marked_at`, table, key, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// IsDirty reports whether a mirror table has rows that must bypass local reads.
func (m *LocalSQLiteMirror) IsDirty(ctx context.Context, table string) bool {
	if m == nil || m.store == nil || table == "" {
		return true
	}
	var count int
	return m.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_dirty WHERE table_name=?`, table).Scan(&count) != nil || count != 0
}

// Recover replays degraded writes before replacing each mirror table from the
// remote primary. Writes are rejected only during the full replacement phase.
func (m *LocalSQLiteMirror) Recover(ctx context.Context, serverDB, usersDB *sql.DB) error {
	if m == nil || m.store == nil || serverDB == nil || usersDB == nil {
		return ErrDatabaseMaintenance
	}
	m.recovery.Lock()
	defer m.recovery.Unlock()
	if err := PingWithTimeout(serverDB); err != nil {
		m.SetState("degraded", err)
		return err
	}
	if err := PingWithTimeout(usersDB); err != nil {
		m.SetState("degraded", err)
		return err
	}
	m.SetState("degraded", nil)
	for {
		if err := m.ReplayJournal(ctx, serverDB, usersDB); err != nil {
			m.SetState("degraded", err)
			return err
		}
		m.syncing.Store(true)
		m.journalGate.Lock()
		var pending int
		if err := m.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_journal`).Scan(&pending); err != nil {
			m.journalGate.Unlock()
			m.syncing.Store(false)
			m.SetState("degraded", err)
			return err
		}
		if pending != 0 {
			m.journalGate.Unlock()
			m.syncing.Store(false)
			continue
		}
		if err := m.Snapshot(ctx, serverDB, usersDB); err != nil {
			m.journalGate.Unlock()
			m.syncing.Store(false)
			m.SetState("degraded", err)
			return err
		}
		m.journalGate.Unlock()
		m.syncing.Store(false)
		m.SetState("connected", nil)
		return nil
	}
}

func (m *LocalSQLiteMirror) beginJournalWrite() bool {
	if m == nil {
		return false
	}
	m.journalGate.RLock()
	if m.syncing.Load() {
		m.journalGate.RUnlock()
		return false
	}
	return true
}

func (m *LocalSQLiteMirror) endJournalWrite() {
	if m != nil {
		m.journalGate.RUnlock()
	}
}

type mirrorJournalEntry struct {
	seq           int64
	table         string
	key           string
	op            string
	rowData       string
	baseUpdatedAt string
	baseRow       string
}

// ReplayJournal applies pending writes in durable sequence order. row_key is a
// JSON object mapping primary-key column names to values; a scalar key maps to
// the conventional id column. Conflict records contain timestamps and keys
// only, never row contents.
func (m *LocalSQLiteMirror) ReplayJournal(ctx context.Context, serverDB, usersDB *sql.DB) error {
	if m == nil || m.store == nil || serverDB == nil || usersDB == nil {
		return ErrDatabaseMaintenance
	}
	for {
		var entry mirrorJournalEntry
		err := m.store.DB().QueryRowContext(ctx, `SELECT seq,table_name,row_key,op,row_data,base_updated_at,base_row FROM mirror_journal ORDER BY seq LIMIT 1`).Scan(&entry.seq, &entry.table, &entry.key, &entry.op, &entry.rowData, &entry.baseUpdatedAt, &entry.baseRow)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		table, remoteTable, err := resolveMirrorJournalTable(entry.table, serverDB, usersDB)
		if err != nil {
			return err
		}
		keys, err := decodeMirrorKey(entry.key)
		if err != nil {
			return fmt.Errorf("decode mirror journal key at sequence %d: %w", entry.seq, err)
		}
		row, err := decodeMirrorRow(entry.rowData)
		if err != nil {
			return fmt.Errorf("decode mirror journal row at sequence %d: %w", entry.seq, err)
		}
		base, err := decodeMirrorBaseRow(entry.baseRow)
		if err != nil {
			return fmt.Errorf("decode mirror journal base row at sequence %d: %w", entry.seq, err)
		}
		tx, err := table.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		remote, found, err := readMirrorRemoteRow(ctx, tx, remoteTable, keys)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		alreadyApplied := mirrorJournalAlreadyApplied(entry, found, remote, row)
		conflict := !alreadyApplied && !mirrorReplayMatches(entry, found, remote, base)
		if !conflict && !alreadyApplied {
			if err := applyMirrorJournalRow(ctx, tx, remoteTable, entry.op, keys, row, found); err != nil {
				_ = tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit mirror journal sequence %d: %w", entry.seq, err)
		}
		if err := m.finishMirrorJournalEntry(ctx, entry, conflict, row, remote); err != nil {
			return err
		}
		if conflict {
			m.mu.RLock()
			handler := m.conflictHandler
			m.mu.RUnlock()
			if handler != nil {
				handler(entry.table, entry.key, mirrorUpdatedAt(row), mirrorUpdatedAt(remote))
			}
		}
	}
}

func mirrorJournalAlreadyApplied(entry mirrorJournalEntry, found bool, remote, row map[string]any) bool {
	if entry.op == "delete" {
		return !found
	}
	return found && mirrorRowsEqual(remote, row)
}

func resolveMirrorJournalTable(name string, serverDB, usersDB *sql.DB) (mirrorTable, string, error) {
	for _, table := range standardMirrorTables(serverDB, usersDB) {
		localName := table.name
		if table.users {
			localName = "usr_" + table.name
		}
		if name == table.name || name == localName || name == table.prefix+table.name {
			return table, table.prefix + table.name, nil
		}
	}
	return mirrorTable{}, "", fmt.Errorf("unknown mirror journal table %q", name)
}

func decodeMirrorKey(encoded string) (map[string]any, error) {
	var key map[string]any
	if err := json.Unmarshal([]byte(encoded), &key); err == nil && len(key) != 0 {
		return decodeMirrorBlobValues(key).(map[string]any), nil
	}
	var scalar any
	if err := json.Unmarshal([]byte(encoded), &scalar); err != nil {
		return nil, err
	}
	return map[string]any{"id": decodeMirrorBlobValues(scalar)}, nil
}

func decodeMirrorRow(encoded string) (map[string]any, error) {
	var row map[string]any
	err := json.Unmarshal([]byte(encoded), &row)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, errors.New("journal row must be a JSON object")
	}
	return decodeMirrorBlobValues(row).(map[string]any), nil
}

func decodeMirrorBaseRow(encoded string) (map[string]any, error) {
	if encoded == "" || encoded == "null" {
		return nil, nil
	}
	var row map[string]any
	err := json.Unmarshal([]byte(encoded), &row)
	if err != nil {
		return nil, err
	}
	return decodeMirrorBlobValues(row).(map[string]any), nil
}

func decodeMirrorBlobValues(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 1 {
			if encoded, ok := typed["__wthr_blob__"].(string); ok {
				if decoded, err := hex.DecodeString(encoded); err == nil {
					return decoded
				}
			}
		}
		for key, item := range typed {
			typed[key] = decodeMirrorBlobValues(item)
		}
		return typed
	case []any:
		for index, item := range typed {
			typed[index] = decodeMirrorBlobValues(item)
		}
		return typed
	default:
		return value
	}
}

func readMirrorRemoteRow(ctx context.Context, tx *sql.Tx, table string, keys map[string]any) (result map[string]any, found bool, resultErr error) {
	where, args, err := mirrorPredicate(keys)
	if err != nil {
		return nil, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT * FROM `+table+` WHERE `+where, args...)
	if err != nil {
		return nil, false, err
	}
	defer func() {
		if err := rows.Close(); resultErr == nil && err != nil {
			resultErr = err
		}
	}()
	columns, err := rows.Columns()
	if err != nil {
		return nil, false, err
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return nil, false, nil
	}
	values := make([]any, len(columns))
	pointers := make([]any, len(values))
	for i := range values {
		pointers[i] = &values[i]
	}
	if err := rows.Scan(pointers...); err != nil {
		return nil, false, err
	}
	result = make(map[string]any, len(columns))
	for i, column := range columns {
		result[column] = normalizeMirrorValue(values[i])
	}
	if rows.Next() {
		return nil, false, errors.New("mirror journal key matched multiple remote rows")
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return result, true, nil
}

func normalizeMirrorValue(value any) any {
	if bytes, ok := value.([]byte); ok {
		return string(bytes)
	}
	return value
}

func mirrorReplayMatches(entry mirrorJournalEntry, found bool, remote, base map[string]any) bool {
	if entry.op == "insert" {
		return !found
	}
	if !found {
		return false
	}
	if updatedAt, hasUpdatedAt := mirrorColumn(remote, "updated_at"); hasUpdatedAt {
		return fmt.Sprint(updatedAt) == entry.baseUpdatedAt
	}
	return mirrorRowsEqual(remote, base)
}

func mirrorColumn(row map[string]any, name string) (any, bool) {
	for column, value := range row {
		if strings.EqualFold(column, name) {
			return value, true
		}
	}
	return nil, false
}

func mirrorRowsEqual(left, right map[string]any) bool {
	if len(left) != len(right) {
		return false
	}
	for key, value := range left {
		if !jsonValueEqual(normalizeMirrorValue(value), normalizeMirrorValue(right[key])) {
			return false
		}
	}
	return true
}

func jsonValueEqual(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

func applyMirrorJournalRow(ctx context.Context, tx *sql.Tx, table, op string, keys, row map[string]any, found bool) error {
	where, keyArgs, err := mirrorPredicate(keys)
	if err != nil {
		return err
	}
	if op == "delete" {
		if !found {
			return nil
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE `+where, keyArgs...)
		return err
	}
	if len(row) == 0 {
		return errors.New("journal row is empty")
	}
	columns := make([]string, 0, len(row))
	for column := range row {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	quoted := make([]string, len(columns))
	values := make([]any, len(columns))
	for i, column := range columns {
		if !mirrorIdentifier.MatchString(column) {
			return fmt.Errorf("invalid journal column %q", column)
		}
		quoted[i], values[i] = `"`+column+`"`, row[column]
	}
	if found {
		assignments := make([]string, len(columns))
		for i, column := range quoted {
			assignments[i] = column + "=?"
		}
		values = append(values, keyArgs...)
		_, err := tx.ExecContext(ctx, `UPDATE `+table+` SET `+strings.Join(assignments, ",")+` WHERE `+where, values...)
		return err
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
	_, err = tx.ExecContext(ctx, `INSERT INTO `+table+` (`+strings.Join(quoted, ",")+") VALUES ("+placeholders+")", values...)
	return err
}

var mirrorIdentifier = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

func mirrorPredicate(keys map[string]any) (string, []any, error) {
	if len(keys) == 0 {
		return "", nil, errors.New("mirror journal key is empty")
	}
	columns := make([]string, 0, len(keys))
	for column := range keys {
		if !mirrorIdentifier.MatchString(column) {
			return "", nil, fmt.Errorf("invalid journal key column %q", column)
		}
		columns = append(columns, column)
	}
	sort.Strings(columns)
	conditions := make([]string, len(columns))
	args := make([]any, len(columns))
	for i, column := range columns {
		conditions[i] = `"` + column + `"=?`
		args[i] = keys[column]
	}
	return strings.Join(conditions, " AND "), args, nil
}

func (m *LocalSQLiteMirror) finishMirrorJournalEntry(ctx context.Context, entry mirrorJournalEntry, conflict bool, local, remote map[string]any) error {
	localUpdatedAt := mirrorUpdatedAt(local)
	remoteUpdatedAt := mirrorUpdatedAt(remote)
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		if conflict {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO mirror_conflicts(seq,table_name,row_key,local_updated_at,remote_updated_at,recorded_at) VALUES(?,?,?,?,?,?)`, entry.seq, entry.table, entry.key, localUpdatedAt, remoteUpdatedAt, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM mirror_journal WHERE seq=?`, entry.seq)
		return err
	})
}

func mirrorUpdatedAt(row map[string]any) string {
	if value, ok := mirrorColumn(row, "updated_at"); ok {
		return fmt.Sprint(value)
	}
	return ""
}

// TableSynced reports whether the named table has a committed full snapshot.
func (m *LocalSQLiteMirror) TableSynced(ctx context.Context, table string) bool {
	if m == nil || m.store == nil || table == "" {
		return false
	}
	var count int
	err := m.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cache_meta WHERE table_name=?`, table).Scan(&count)
	return err == nil && count == 1
}

// RequireTableSynced prevents callers from serving a table without a committed
// full snapshot.
func (m *LocalSQLiteMirror) RequireTableSynced(ctx context.Context, table string) error {
	if !m.TableSynced(ctx, table) {
		return ErrDatabaseMaintenance
	}
	return nil
}

// SetState updates the externally visible mirror state without exposing errors
// that may contain connection URLs or credentials.
func (m *LocalSQLiteMirror) SetState(state string, err error) {
	if m == nil {
		return
	}
	m.mu.Lock()
	previous := m.state
	m.state = state
	m.err = ""
	if err != nil {
		m.err = "remote database unavailable"
	}
	handler := m.transitionHandler
	m.mu.Unlock()
	if handler != nil && previous != state {
		handler(previous, state, err)
	}
}

// SetTransitionHandler installs a callback for state changes and returns the
// current state so startup can report an outage detected before registration.
func (m *LocalSQLiteMirror) SetTransitionHandler(handler func(string, string, error)) string {
	if m == nil {
		return "unavailable"
	}
	m.mu.Lock()
	m.transitionHandler = handler
	state := m.state
	m.mu.Unlock()
	return state
}

func (m *LocalSQLiteMirror) SetConflictHandler(handler func(string, string, string, string)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.conflictHandler = handler
	m.mu.Unlock()
}

// State returns the externally visible mirror state without querying SQLite.
func (m *LocalSQLiteMirror) State() string {
	if m == nil {
		return "unavailable"
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.state
}

func (m *LocalSQLiteMirror) IsSyncing() bool {
	return m != nil && m.syncing.Load()
}

// Status returns a privacy-safe snapshot suitable for health reporting.
func (m *LocalSQLiteMirror) Status(ctx context.Context) MirrorStatus {
	if m == nil || m.store == nil {
		return MirrorStatus{State: "unavailable"}
	}
	m.mu.RLock()
	state, lastErr := m.state, m.err
	m.mu.RUnlock()
	status := MirrorStatus{State: state, LastError: lastErr}
	_ = m.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_journal`).Scan(&status.Pending)
	_ = m.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM mirror_conflicts`).Scan(&status.Conflicts)
	status.Synced = m.fullySynced(ctx)
	var lastSync string
	if m.DB().QueryRowContext(ctx, `SELECT MAX(synced_at) FROM cache_meta`).Scan(&lastSync) == nil {
		status.LastSync, _ = time.Parse(time.RFC3339Nano, lastSync)
	}
	return status
}

func (m *LocalSQLiteMirror) fullySynced(ctx context.Context) bool {
	expected := 0
	for _, table := range standardMirrorTables(nil, nil) {
		name := table.name
		if table.users {
			name = "usr_" + name
		}
		expected++
		if !m.TableSynced(ctx, name) {
			return false
		}
	}
	var actual int
	if err := m.store.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM cache_meta`).Scan(&actual); err != nil {
		return false
	}
	return actual >= expected
}

// AppendDegradedWrite applies a caller-supplied local mutation and inserts its
// replay record in the same SQLite transaction.
func (m *LocalSQLiteMirror) AppendDegradedWrite(ctx context.Context, table, key, op, baseUpdatedAt string, row any, apply func(*sql.Tx) error) error {
	return m.AppendDegradedWriteWithBaseRow(ctx, table, key, op, baseUpdatedAt, nil, row, apply)
}

// AppendDegradedWriteWithBaseRow records the exact pre-write row alongside the
// mutation so replay can detect conflicts for tables without updated_at.
func (m *LocalSQLiteMirror) AppendDegradedWriteWithBaseRow(ctx context.Context, table, key, op, baseUpdatedAt string, baseRow, row any, apply func(*sql.Tx) error) error {
	if m == nil || m.store == nil {
		return ErrDatabaseMaintenance
	}
	if m.syncing.Load() {
		return ErrDatabaseMaintenance
	}
	if table == "" || key == "" || (op != "insert" && op != "update" && op != "delete") || apply == nil {
		return errors.New("invalid degraded mirror write")
	}
	data, err := json.Marshal(row)
	if err != nil {
		return fmt.Errorf("encode mirror journal row: %w", err)
	}
	baseData := "null"
	if baseRow != nil {
		encoded, encodeErr := json.Marshal(baseRow)
		if encodeErr != nil {
			return fmt.Errorf("encode mirror journal base row: %w", encodeErr)
		}
		baseData = string(encoded)
	}
	return m.store.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=0 WHERE singleton=1`); err != nil {
			return err
		}
		if err := apply(tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO mirror_journal(table_name,row_key,op,row_data,base_updated_at,base_row,written_at) VALUES(?,?,?,?,?,?,?)`, table, key, op, string(data), baseUpdatedAt, baseData, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE mirror_control SET journal_enabled=1 WHERE singleton=1`)
		return err
	})
}

// Close closes the local mirror file handles.
func (m *LocalSQLiteMirror) Close() error {
	if m == nil || m.store == nil {
		return nil
	}
	if m.serverDB != nil {
		_ = m.serverDB.Close()
	}
	if m.usersDB != nil {
		_ = m.usersDB.Close()
	}
	return m.store.Close()
}
