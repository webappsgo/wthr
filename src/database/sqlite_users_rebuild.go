package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var sqliteUsersCreatePrefix = regexp.MustCompile(`(?i)^CREATE TABLE\s+(?:IF NOT EXISTS\s+)?(?:"users"|\[users\]|` + "`users`" + `|users)`)
var sqliteUsersRoleColumn = regexp.MustCompile(`(?im)(^|,)([\t ]*role_id\s+INTEGER)([^\n,]*)`)
var sqliteNotNullPrefix = regexp.MustCompile(`(?i)^\s*NOT\s+NULL\b`)

func rebuildSQLiteUsersRoleID(db *sql.DB, backupDir string) error {
	if db == nil {
		return errors.New("users database is unavailable")
	}
	if err := createPreMigrationSnapshot(db, "users", backupDir, time.Now().UTC()); err != nil {
		return fmt.Errorf("snapshot users table before rebuild: %w", err)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		return fmt.Errorf("open users migration connection: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var createSQL string
	if err := conn.QueryRowContext(context.Background(), `SELECT sql FROM sqlite_master WHERE type='table' AND name='users'`).Scan(&createSQL); err != nil {
		return fmt.Errorf("read users table definition: %w", err)
	}
	createStart := strings.Index(strings.ToUpper(createSQL), "CREATE TABLE")
	if createStart < 0 {
		return errors.New("users table definition has no CREATE TABLE statement")
	}
	createSQL = createSQL[createStart:]
	prefix := sqliteUsersCreatePrefix.FindStringIndex(createSQL)
	if prefix == nil {
		return fmt.Errorf("users table definition has an unsupported CREATE TABLE form: %q", createSQL)
	}
	createSQL = "CREATE TABLE users__role_id_rebuild" + createSQL[prefix[1]:]
	roleColumn := sqliteUsersRoleColumn.FindStringSubmatchIndex(createSQL)
	if roleColumn == nil {
		return errors.New("users table definition has no role_id INTEGER column")
	}
	roleClause := createSQL[roleColumn[6]:roleColumn[7]]
	roleClause = sqliteNotNullPrefix.ReplaceAllString(roleClause, "")
	createSQL = createSQL[:roleColumn[6]] + " NOT NULL" + roleClause + createSQL[roleColumn[7]:]
	var missing int64
	if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users WHERE role_id IS NULL`).Scan(&missing); err != nil {
		return fmt.Errorf("validate users role_id before rebuild: %w", err)
	}
	if missing != 0 {
		return fmt.Errorf("users table still has %d rows without role_id", missing)
	}
	objects, err := readSQLiteUsersObjects(conn)
	if err != nil {
		return err
	}
	columns, err := readSQLiteUsersColumns(conn)
	if err != nil {
		return err
	}
	var sourceRows int64
	if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users`).Scan(&sourceRows); err != nil {
		return fmt.Errorf("count users before rebuild: %w", err)
	}
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`); err != nil {
		return fmt.Errorf("disable SQLite foreign keys for users rebuild: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`)
		}
	}()
	tx, err := conn.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("begin users table rebuild: %w", err)
	}
	rollback := func(cause error) error { return errors.Join(cause, tx.Rollback()) }
	if _, err := tx.ExecContext(context.Background(), createSQL); err != nil {
		return rollback(fmt.Errorf("create canonical users table: %w", err))
	}
	quoted := make([]string, len(columns))
	for index, column := range columns {
		quoted[index] = `"` + column + `"`
	}
	columnList := strings.Join(quoted, ", ")
	if _, err := tx.ExecContext(context.Background(), `INSERT INTO users__role_id_rebuild (`+columnList+`) SELECT `+columnList+` FROM users`); err != nil {
		return rollback(fmt.Errorf("copy users rows: %w", err))
	}
	var copiedRows int64
	if err := tx.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users__role_id_rebuild`).Scan(&copiedRows); err != nil {
		return rollback(fmt.Errorf("count copied users: %w", err))
	}
	if copiedRows != sourceRows {
		return rollback(fmt.Errorf("users row count changed during rebuild: source=%d copy=%d", sourceRows, copiedRows))
	}
	if err := checkSQLiteForeignKeys(tx); err != nil {
		return rollback(err)
	}
	if _, err := tx.ExecContext(context.Background(), `DROP TABLE users`); err != nil {
		return rollback(fmt.Errorf("replace users table: %w", err))
	}
	if _, err := tx.ExecContext(context.Background(), `ALTER TABLE users__role_id_rebuild RENAME TO users`); err != nil {
		return rollback(fmt.Errorf("rename rebuilt users table: %w", err))
	}
	for _, statement := range objects {
		if _, err := tx.ExecContext(context.Background(), statement); err != nil {
			return rollback(fmt.Errorf("restore users index or trigger: %w", err))
		}
	}
	if err := checkSQLiteForeignKeys(tx); err != nil {
		return rollback(err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit users table rebuild: %w", err)
	}
	committed = true
	if _, err := conn.ExecContext(context.Background(), `PRAGMA foreign_keys = ON`); err != nil {
		return fmt.Errorf("restore SQLite foreign keys after users rebuild: %w", err)
	}
	if err := checkSQLiteForeignKeys(conn); err != nil {
		return fmt.Errorf("validate users foreign keys after rebuild: %w", err)
	}
	var finalRows int64
	if err := conn.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM users`).Scan(&finalRows); err != nil {
		return fmt.Errorf("count users after rebuild: %w", err)
	}
	if finalRows != sourceRows {
		return fmt.Errorf("users row count changed after rebuild: source=%d result=%d", sourceRows, finalRows)
	}
	return nil
}

func readSQLiteUsersObjects(conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(context.Background(), `SELECT sql FROM sqlite_master WHERE tbl_name='users' AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY type, name`)
	if err != nil {
		return nil, fmt.Errorf("read users indexes and triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var objects []string
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return nil, fmt.Errorf("scan users index or trigger: %w", err)
		}
		objects = append(objects, statement)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users indexes and triggers: %w", err)
	}
	return objects, nil
}

func readSQLiteUsersColumns(conn *sql.Conn) ([]string, error) {
	rows, err := conn.QueryContext(context.Background(), `PRAGMA table_info(users)`)
	if err != nil {
		return nil, fmt.Errorf("read users columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var sequence, notNull, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&sequence, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("scan users column: %w", err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users columns: %w", err)
	}
	if len(columns) == 0 {
		return nil, errors.New("users table has no columns")
	}
	return columns, nil
}

func checkSQLiteForeignKeys(queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}) error {
	rows, err := queryer.QueryContext(context.Background(), `PRAGMA foreign_key_check`)
	if err != nil {
		return fmt.Errorf("check SQLite foreign keys: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var table string
		var rowID sql.NullInt64
		var parent string
		var foreignKeyID int
		if err := rows.Scan(&table, &rowID, &parent, &foreignKeyID); err != nil {
			return fmt.Errorf("read SQLite foreign key violation: %w", err)
		}
		return fmt.Errorf("SQLite foreign key violation in %s referencing %s", table, parent)
	}
	return rows.Err()
}
