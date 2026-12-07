package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type remoteSchedulerMigrationState struct {
	sync.Mutex
	tables     map[string]map[string]string
	statements []string
}

var remoteSchedulerMigrationTestStates sync.Map
var remoteSchedulerMigrationTestDriverOnce sync.Once

type remoteSchedulerMigrationDriver struct{}

func (remoteSchedulerMigrationDriver) Open(name string) (driver.Conn, error) {
	state, ok := remoteSchedulerMigrationTestStates.Load(name)
	if !ok {
		return nil, fmt.Errorf("unknown migration test state %q", name)
	}
	return remoteSchedulerMigrationConn{state: state.(*remoteSchedulerMigrationState)}, nil
}

type remoteSchedulerMigrationConn struct {
	state *remoteSchedulerMigrationState
}

func (remoteSchedulerMigrationConn) Prepare(string) (driver.Stmt, error) {
	return nil, driver.ErrSkip
}
func (remoteSchedulerMigrationConn) Close() error              { return nil }
func (remoteSchedulerMigrationConn) Begin() (driver.Tx, error) { return nil, driver.ErrSkip }

func (c remoteSchedulerMigrationConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	pragma := strings.HasPrefix(strings.ToUpper(strings.TrimSpace(query)), "PRAGMA TABLE_INFO(")
	var table string
	if pragma {
		clean := strings.NewReplacer(`"`, "", "`", "").Replace(query)
		table = strings.TrimSuffix(clean[strings.Index(clean, "(")+1:], ")")
	} else {
		if len(args) != 1 {
			return nil, fmt.Errorf("unexpected metadata query arguments")
		}
		var ok bool
		table, ok = args[0].Value.(string)
		if !ok {
			return nil, fmt.Errorf("unexpected table argument %T", args[0].Value)
		}
	}
	c.state.Lock()
	defer c.state.Unlock()
	columns := c.state.tables[table]
	names := make([]string, 0, len(columns))
	for name := range columns {
		names = append(names, name)
	}
	return &remoteSchedulerMigrationRows{columns: columns, names: names, pragma: pragma}, nil
}

func (c remoteSchedulerMigrationConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.state.Lock()
	defer c.state.Unlock()
	c.state.statements = append(c.state.statements, query)
	clean := strings.NewReplacer("`", "", `"`, "").Replace(query)
	rename := regexp.MustCompile(`(?i)^ALTER TABLE (\w+) RENAME COLUMN (\w+) TO (\w+)$`)
	if match := rename.FindStringSubmatch(clean); len(match) == 4 {
		columns := c.state.tables[match[1]]
		columns[match[3]] = columns[match[2]]
		delete(columns, match[2])
		return driver.RowsAffected(0), nil
	}
	add := regexp.MustCompile(`(?i)^ALTER TABLE (\w+) ADD COLUMN (\w+) (?:VARCHAR\(16\) NOT NULL DEFAULT 'global'|BIGINT NULL|INTEGER)$`)
	if match := add.FindStringSubmatch(clean); len(match) > 0 {
		table, column := match[1], match[2]
		if table == "" {
			table, column = match[3], match[4]
		}
		c.state.tables[table][column] = "bigint"
		if column == "task_type" {
			c.state.tables[table][column] = "varchar"
		}
		return driver.RowsAffected(0), nil
	}
	drop := regexp.MustCompile(`(?i)^ALTER TABLE (\w+) DROP COLUMN (\w+)$`)
	if match := drop.FindStringSubmatch(clean); len(match) == 3 {
		delete(c.state.tables[match[1]], match[2])
		return driver.RowsAffected(0), nil
	}
	convert := regexp.MustCompile(`(?i)^ALTER TABLE (\w+) ALTER COLUMN (\w+) TYPE BIGINT USING`)
	if match := convert.FindStringSubmatch(clean); len(match) == 3 {
		c.state.tables[match[1]][match[2]] = "bigint"
		return driver.RowsAffected(0), nil
	}
	if strings.HasPrefix(strings.ToUpper(clean), "UPDATE ") || strings.Contains(strings.ToUpper(clean), "MODIFY COLUMN") || strings.Contains(strings.ToUpper(clean), "DROP NOT NULL") {
		return driver.RowsAffected(0), nil
	}
	return nil, fmt.Errorf("unexpected migration statement: %s", query)
}

type remoteSchedulerMigrationRows struct {
	columns map[string]string
	names   []string
	index   int
	pragma  bool
}

func (r *remoteSchedulerMigrationRows) Columns() []string {
	if r.pragma {
		return []string{"cid", "name", "type", "notnull", "dflt_value", "pk"}
	}
	return []string{"column_name", "data_type"}
}
func (r *remoteSchedulerMigrationRows) Close() error { return nil }
func (r *remoteSchedulerMigrationRows) Next(dest []driver.Value) error {
	if r.index >= len(r.names) {
		return io.EOF
	}
	name := r.names[r.index]
	if r.pragma {
		dest[0], dest[1], dest[2], dest[3], dest[4], dest[5] = int64(r.index), name, r.columns[name], int64(0), nil, int64(0)
	} else {
		dest[0], dest[1] = name, r.columns[name]
	}
	r.index++
	return nil
}

func TestMigrateRemoteSchedulerSchemaUpgradesPrefixedTables(t *testing.T) {
	remoteSchedulerMigrationTestDriverOnce.Do(func() {
		sql.Register("wthr-remote-scheduler-migration-test", remoteSchedulerMigrationDriver{})
	})
	for _, dialect := range []string{"postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			state := &remoteSchedulerMigrationState{tables: map[string]map[string]string{
				"srv_scheduler_tasks": {
					"task_id": "text", "task_name": "text", "enabled": "boolean", "schedule": "text",
					"last_run": "timestamp", "next_run": "timestamp", "locked_at": "timestamp",
				},
				"srv_scheduler_history": {
					"id": "bigint", "task_name": "text", "start_time": "timestamp", "end_time": "timestamp",
					"duration_ms": "integer", "created_at": "timestamp",
				},
			}}
			dsn := fmt.Sprintf("%p-%s", state, dialect)
			remoteSchedulerMigrationTestStates.Store(dsn, state)
			defer remoteSchedulerMigrationTestStates.Delete(dsn)
			db, err := sql.Open("wthr-remote-scheduler-migration-test", dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = db.Close() }()

			if err := migrateRemoteSchedulerSchema(db, dialect); err != nil {
				t.Fatalf("migrateRemoteSchedulerSchema: %v", err)
			}
			for table, want := range map[string][]string{
				"srv_scheduler_tasks":   {"id", "name", "task_type", "last_run", "next_run", "locked_at"},
				"srv_scheduler_history": {"task_id", "started_at", "finished_at", "duration_ms"},
			} {
				for _, column := range want {
					if _, ok := state.tables[table][column]; !ok {
						t.Errorf("%s missing canonical column %s", table, column)
					}
				}
			}
			for _, obsolete := range []string{"task_name", "start_time", "end_time", "created_at"} {
				if _, ok := state.tables["srv_scheduler_history"][obsolete]; ok {
					t.Errorf("legacy history column %s remains", obsolete)
				}
			}
			if got := state.tables["srv_scheduler_tasks"]["last_run"]; got != "bigint" {
				t.Errorf("last_run type = %q, want bigint", got)
			}
			if got := state.tables["srv_scheduler_history"]["started_at"]; got != "bigint" {
				t.Errorf("started_at type = %q, want bigint", got)
			}
			conversion := "EXTRACT(EPOCH FROM"
			if dialect == "mysql" {
				conversion = "UNIX_TIMESTAMP("
			}
			foundConversion := false
			for _, statement := range state.statements {
				if strings.Contains(statement, conversion) {
					foundConversion = true
				}
			}
			if !foundConversion {
				t.Errorf("migration did not use %q for timestamp conversion", conversion)
			}
		})
	}
}

func TestMigrateRemoteSchedulerSchemaUsesLibSQLColumnMetadata(t *testing.T) {
	remoteSchedulerMigrationTestDriverOnce.Do(func() {
		sql.Register("wthr-remote-scheduler-migration-test", remoteSchedulerMigrationDriver{})
	})
	state := &remoteSchedulerMigrationState{tables: map[string]map[string]string{
		"srv_scheduler_tasks":   {"task_id": "TEXT", "task_name": "TEXT"},
		"srv_scheduler_history": {"task_id": "TEXT", "ran_at": "INTEGER", "status": "TEXT"},
	}}
	dsn := fmt.Sprintf("%p-libsql", state)
	remoteSchedulerMigrationTestStates.Store(dsn, state)
	defer remoteSchedulerMigrationTestStates.Delete(dsn)
	db, err := sql.Open("wthr-remote-scheduler-migration-test", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	if err := migrateRemoteSchedulerSchema(db, "libsql"); err != nil {
		t.Fatalf("migrateRemoteSchedulerSchema: %v", err)
	}
	if _, ok := state.tables["srv_scheduler_tasks"]["id"]; !ok {
		t.Error("task_id was not renamed to id")
	}
	if _, ok := state.tables["srv_scheduler_tasks"]["name"]; !ok {
		t.Error("task_name was not renamed to name")
	}
	if _, ok := state.tables["srv_scheduler_history"]["started_at"]; !ok {
		t.Error("ran_at was not renamed to started_at")
	}
	if _, ok := state.tables["srv_scheduler_history"]["finished_at"]; !ok {
		t.Error("missing finished_at column was not added")
	}
	if err := migrateRemoteSchedulerSchema(db, "libsql"); err != nil {
		t.Fatalf("second migration pass: %v", err)
	}
	for _, statement := range state.statements {
		if strings.Contains(statement, "DROP COLUMN") {
			t.Errorf("migration dropped data: %s", statement)
		}
	}
}

func TestMigrateRemoteSchedulerSchemaRebuildsLibSQLHistoryWithNullableFinishTime(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("scheduler_nullable_finish"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()

	statements := []string{
		`CREATE TABLE srv_scheduler_history (
			id TEXT PRIMARY KEY,
			task_id TEXT NOT NULL,
			ran_at INTEGER NOT NULL,
			end_time INTEGER NOT NULL,
			status TEXT NOT NULL CHECK (status IN ('running', 'success', 'failed')),
			error TEXT,
			duration_ms INTEGER,
			extra TEXT NOT NULL DEFAULT 'preserve'
		)`,
		`CREATE INDEX idx_legacy_scheduler_history_task ON srv_scheduler_history(task_id)`,
		`INSERT INTO srv_scheduler_history (id, task_id, ran_at, end_time, status, extra) VALUES ('run-a', 'backup_daily', 2000000000, 0, 'running', 'kept')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("execute fixture statement: %v", err)
		}
	}

	if err := migrateRemoteSchedulerSchema(db, "libsql"); err != nil {
		t.Fatalf("migrateRemoteSchedulerSchema(): %v", err)
	}
	if err := migrateRemoteSchedulerSchema(db, "libsql"); err != nil {
		t.Fatalf("second migration pass: %v", err)
	}

	var id, taskID, status, extra string
	var startedAt int64
	var finishedAt sql.NullInt64
	if err := db.QueryRow(`SELECT id, task_id, started_at, finished_at, status, extra FROM srv_scheduler_history WHERE id = 'run-a'`).Scan(&id, &taskID, &startedAt, &finishedAt, &status, &extra); err != nil {
		t.Fatalf("read migrated history row: %v", err)
	}
	if id != "run-a" || taskID != "backup_daily" || startedAt != 2000000000 || !finishedAt.Valid || finishedAt.Int64 != 0 || status != "running" || extra != "kept" {
		t.Fatalf("migrated history row = (%q, %q, %d, %#v, %q, %q)", id, taskID, startedAt, finishedAt, status, extra)
	}
	var idType string
	var idPrimaryKey int
	var finishNotNull int
	rows, err := db.Query(`PRAGMA table_info(srv_scheduler_history)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		if name == "id" {
			idType, idPrimaryKey = dataType, primaryKey
		}
		if name == "finished_at" {
			finishNotNull = notNull
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if idType != "TEXT" || idPrimaryKey != 1 {
		t.Errorf("history primary key type/flag = %q/%d, want TEXT/1", idType, idPrimaryKey)
	}
	if finishNotNull != 0 {
		t.Errorf("finished_at notnull = %d, want 0", finishNotNull)
	}
	var indexCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = 'idx_legacy_scheduler_history_task'`).Scan(&indexCount); err != nil {
		t.Fatal(err)
	}
	if indexCount != 1 {
		t.Errorf("preserved legacy history index count = %d, want 1", indexCount)
	}
	if _, err := db.Exec(`INSERT INTO srv_scheduler_history (id, task_id, started_at, finished_at, status, extra) VALUES ('run-b', 'backup_daily', 2000000001, NULL, 'running', 'nullable')`); err != nil {
		t.Errorf("insert running row with NULL finished_at: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO srv_scheduler_history (id, task_id, started_at, status, extra) VALUES ('run-invalid', 'backup_daily', 2000000002, 'invalid', 'rejected')`); err == nil {
		t.Error("migration did not preserve the legacy status check constraint")
	}
}
