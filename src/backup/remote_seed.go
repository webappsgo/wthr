package backup

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/webappsgo/wthr/src/database"
)

var seedIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func seedRemoteFromSQLite(serverTarget, usersTarget *database.Store, dataDir string) error {
	if serverTarget == nil || usersTarget == nil {
		return fmt.Errorf("remote server and users databases are required")
	}
	serverSource, err := database.OpenSQLite(filepath.Join(dataDir, "db", "server.db"), 1)
	if err != nil {
		return fmt.Errorf("open restored server database: %w", err)
	}
	defer func() { _ = serverSource.Close() }()
	usersSource, err := database.OpenSQLite(filepath.Join(dataDir, "db", "users.db"), 1)
	if err != nil {
		return fmt.Errorf("open restored users database: %w", err)
	}
	defer func() { _ = usersSource.Close() }()

	serverTables, err := sqliteSeedTables(serverSource.DB())
	if err != nil {
		return fmt.Errorf("list restored server tables: %w", err)
	}
	usersTables, err := sqliteSeedTables(usersSource.DB())
	if err != nil {
		return fmt.Errorf("list restored users tables: %w", err)
	}
	serverEmpty, err := remoteSeedEmpty(serverTarget, serverTables)
	if err != nil {
		return err
	}
	usersEmpty, err := remoteSeedEmpty(usersTarget, usersTables)
	if err != nil {
		return err
	}
	if !serverEmpty || !usersEmpty {
		return nil
	}
	if err := copySQLiteSeed(serverSource.DB(), serverTarget, serverTables); err != nil {
		return fmt.Errorf("copy server database rows: %w", err)
	}
	if err := copySQLiteSeed(usersSource.DB(), usersTarget, usersTables); err != nil {
		return fmt.Errorf("copy users database rows: %w", err)
	}
	return nil
}

func sqliteSeedTables(source *sql.DB) ([]string, error) {
	rows, err := source.QueryContext(context.Background(), `SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return nil, err
		}
		if !seedIdentifier.MatchString(table) {
			return nil, fmt.Errorf("unsupported SQLite table name %q", table)
		}
		tables = append(tables, table)
	}
	return tables, rows.Err()
}

func remoteSeedEmpty(target *database.Store, tables []string) (bool, error) {
	for _, table := range tables {
		if table == "app_secrets" {
			continue
		}
		physical := seedPhysicalTable(target, table)
		var count int64
		query := `SELECT COUNT(*) FROM ` + seedQuote(target.Dialect(), physical)
		if err := target.DB().QueryRowContext(context.Background(), query).Scan(&count); err != nil {
			return false, fmt.Errorf("check remote table %s: %w", table, err)
		}
		if count != 0 {
			return false, nil
		}
	}
	return true, nil
}

func copySQLiteSeed(source *sql.DB, target *database.Store, tables []string) error {
	for _, table := range tables {
		if table == "app_secrets" {
			continue
		}
		if err := copySQLiteSeedTable(source, target, table); err != nil {
			return err
		}
	}
	return nil
}

func copySQLiteSeedTable(source *sql.DB, target *database.Store, table string) error {
	columns, integerPrimaryKey, err := sqliteSeedColumns(source, table)
	if err != nil {
		return err
	}
	quotedSourceColumns := make([]string, len(columns))
	quotedTargetColumns := make([]string, len(columns))
	for index, column := range columns {
		quotedSourceColumns[index] = seedQuote("sqlite", column)
		quotedTargetColumns[index] = seedQuote(target.Dialect(), column)
	}
	rows, err := source.QueryContext(context.Background(), `SELECT `+strings.Join(quotedSourceColumns, ",")+` FROM `+seedQuote("sqlite", table))
	if err != nil {
		return fmt.Errorf("read source table %s: %w", table, err)
	}
	defer rows.Close()
	physical := seedPhysicalTable(target, table)
	quotedTable := seedQuote(target.Dialect(), physical)
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(columns)), ",")
	statement := `INSERT INTO ` + quotedTable + ` (` + strings.Join(quotedTargetColumns, ",") + `) VALUES (` + placeholders + `)`
	identityInsert := strings.EqualFold(target.Dialect(), "mssql") && integerPrimaryKey
	tx, err := target.DB().BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("begin destination table %s transaction: %w", table, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if identityInsert {
		if _, err := tx.ExecContext(context.Background(), `SET IDENTITY_INSERT `+quotedTable+` ON`); err != nil {
			return fmt.Errorf("enable explicit IDs for %s: %w", table, err)
		}
	}
	for rows.Next() {
		values := make([]any, len(columns))
		destinations := make([]any, len(values))
		for index := range values {
			destinations[index] = &values[index]
		}
		if err := rows.Scan(destinations...); err != nil {
			return fmt.Errorf("scan source table %s: %w", table, err)
		}
		if _, err := tx.ExecContext(context.Background(), statement, values...); err != nil {
			return fmt.Errorf("insert source row into %s: %w", table, err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read source table %s: %w", table, err)
	}
	if identityInsert {
		if _, err := tx.ExecContext(context.Background(), `SET IDENTITY_INSERT `+quotedTable+` OFF`); err != nil {
			return fmt.Errorf("disable explicit IDs for %s: %w", table, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit destination table %s rows: %w", table, err)
	}
	committed = true
	if target.Dialect() == "postgres" || target.Dialect() == "postgresql" || target.Dialect() == "pgsql" {
		if integerPrimaryKey {
			var sequence sql.NullString
			if err := target.DB().QueryRowContext(context.Background(), `SELECT pg_get_serial_sequence(?, ?)`, physical, "id").Scan(&sequence); err != nil {
				return fmt.Errorf("read generated ID sequence for %s: %w", table, err)
			}
			if sequence.Valid {
				query := `SELECT setval(?, COALESCE(MAX(` + seedQuote(target.Dialect(), "id") + `),1), MAX(` + seedQuote(target.Dialect(), "id") + `) IS NOT NULL) FROM ` + quotedTable
				if _, err := target.DB().ExecContext(context.Background(), query, sequence.String); err != nil {
					return fmt.Errorf("synchronize generated IDs for %s: %w", table, err)
				}
			}
		}
	}
	return nil
}

func sqliteSeedColumns(source *sql.DB, table string) ([]string, bool, error) {
	rows, err := source.QueryContext(context.Background(), `PRAGMA table_info(`+seedQuote("sqlite", table)+`)`)
	if err != nil {
		return nil, false, fmt.Errorf("inspect source table %s: %w", table, err)
	}
	defer rows.Close()
	var columns []string
	integerPrimaryKey := false
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, false, fmt.Errorf("read source table %s columns: %w", table, err)
		}
		if !seedIdentifier.MatchString(name) {
			return nil, false, fmt.Errorf("unsupported SQLite column name %q", name)
		}
		columns = append(columns, name)
		if primaryKey == 1 && strings.EqualFold(dataType, "INTEGER") {
			integerPrimaryKey = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(columns) == 0 {
		return nil, false, fmt.Errorf("source table %s has no columns", table)
	}
	return columns, integerPrimaryKey, nil
}

func seedPhysicalTable(target *database.Store, table string) string {
	prefix := database.RemoteDatabaseTablePrefix(target.DB())
	if prefix == "srv_" || prefix == "usr_" {
		return prefix + table
	}
	return table
}

func seedQuote(dialect, identifier string) string {
	if !seedIdentifier.MatchString(identifier) {
		return ""
	}
	switch strings.ToLower(dialect) {
	case "mysql", "mariadb":
		return "`" + identifier + "`"
	case "mssql", "sqlserver":
		return "[" + identifier + "]"
	default:
		return `"` + identifier + `"`
	}
}
