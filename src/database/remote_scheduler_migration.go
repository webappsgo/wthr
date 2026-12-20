package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

type remoteSchedulerColumn struct {
	dataType string
	notNull  bool
}

func migrateRemoteSchedulerSchema(db *sql.DB, dialect string) error {
	if dialect != "postgres" && dialect != "mysql" && dialect != "mariadb" && dialect != "libsql" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	if err := migrateRemoteSchedulerTable(ctx, db, dialect, "srv_scheduler_tasks", true); err != nil {
		return err
	}
	return migrateRemoteSchedulerTable(ctx, db, dialect, "srv_scheduler_history", false)
}

func migrateRemoteSchedulerTable(ctx context.Context, db *sql.DB, dialect, table string, tasks bool) error {
	columns, exists, err := remoteSchedulerColumns(ctx, db, dialect, table)
	if err != nil || !exists {
		return err
	}
	pairs := [][2]string{{"task_id", "id"}, {"task_name", "name"}}
	if !tasks {
		pairs = [][2]string{{"task_name", "task_id"}, {"ran_at", "started_at"}, {"start_time", "started_at"}, {"end_time", "finished_at"}}
	}
	for _, pair := range pairs {
		if _, hasOld := columns[pair[0]]; !hasOld {
			continue
		}
		if _, hasNew := columns[pair[1]]; hasNew {
			continue
		}
		query := "ALTER TABLE " + remoteSchedulerQuote(dialect, table) + " RENAME COLUMN " + remoteSchedulerQuote(dialect, pair[0]) + " TO " + remoteSchedulerQuote(dialect, pair[1])
		if _, err := db.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("rename remote scheduler column %s.%s: %w", table, pair[0], err)
		}
		columns, _, err = remoteSchedulerColumns(ctx, db, dialect, table)
		if err != nil {
			return err
		}
	}
	if dialect == "libsql" {
		if !tasks {
			if _, exists := columns["finished_at"]; !exists {
				if _, err := db.ExecContext(ctx, "ALTER TABLE "+remoteSchedulerQuote(dialect, table)+" ADD COLUMN finished_at INTEGER"); err != nil {
					return fmt.Errorf("add remote scheduler finish time: %w", err)
				}
				columns, _, err = remoteSchedulerColumns(ctx, db, dialect, table)
				if err != nil {
					return err
				}
			}
			if columns["finished_at"].notNull {
				if err := rebuildLibSQLSchedulerHistoryNullable(ctx, db, table); err != nil {
					return fmt.Errorf("make remote scheduler finish time nullable: %w", err)
				}
			}
		}
		return nil
	}

	if tasks {
		if _, exists := columns["task_type"]; !exists {
			query := "ALTER TABLE " + remoteSchedulerQuote(dialect, table) + " ADD COLUMN task_type VARCHAR(16) NOT NULL DEFAULT 'global'"
			if _, err := db.ExecContext(ctx, query); err != nil {
				return fmt.Errorf("add remote scheduler task type: %w", err)
			}
		}
		for _, name := range []string{"last_run", "next_run", "locked_at"} {
			columns, _, err = remoteSchedulerColumns(ctx, db, dialect, table)
			if err != nil {
				return err
			}
			if err := convertRemoteSchedulerTimestamp(ctx, db, dialect, table, name, columns); err != nil {
				return fmt.Errorf("convert remote scheduler timestamp %s.%s: %w", table, name, err)
			}
		}
		nameColumn := "name"
		if _, exists := columns[nameColumn]; !exists {
			nameColumn = "task_name"
		}
		for _, def := range config.SchedulerTaskDefs() {
			if !def.Global {
				continue
			}
			taskType := "local"
			if def.Global {
				taskType = "global"
			}
			query := "UPDATE " + remoteSchedulerQuote(dialect, table) + " SET task_type = '" + taskType + "' WHERE " + remoteSchedulerQuote(dialect, nameColumn) + " = '" + def.Name + "'"
			if _, err := db.ExecContext(ctx, query); err != nil {
				return fmt.Errorf("set remote scheduler task type for %s: %w", def.Name, err)
			}
		}
		return nil
	}

	for _, name := range []string{"started_at", "finished_at"} {
		columns, _, err = remoteSchedulerColumns(ctx, db, dialect, table)
		if err != nil {
			return err
		}
		if err := convertRemoteSchedulerTimestamp(ctx, db, dialect, table, name, columns); err != nil {
			return fmt.Errorf("convert remote scheduler timestamp %s.%s: %w", table, name, err)
		}
	}
	query := "ALTER TABLE " + remoteSchedulerQuote(dialect, table)
	if dialect == "mysql" || dialect == "mariadb" {
		query += " MODIFY COLUMN finished_at BIGINT NULL"
	} else {
		query += " ALTER COLUMN finished_at DROP NOT NULL"
	}
	if _, err := db.ExecContext(ctx, query); err != nil {
		return fmt.Errorf("make remote scheduler finish time nullable: %w", err)
	}
	if columns["duration_ms"].dataType != "" {
		query = "ALTER TABLE " + remoteSchedulerQuote(dialect, table)
		if dialect == "mysql" || dialect == "mariadb" {
			query += " MODIFY COLUMN duration_ms BIGINT NULL"
		} else {
			query += " ALTER COLUMN duration_ms DROP NOT NULL"
		}
		if _, err := db.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("make remote scheduler duration nullable: %w", err)
		}
	}
	if _, exists := columns["created_at"]; exists {
		query := "ALTER TABLE " + remoteSchedulerQuote(dialect, table) + " DROP COLUMN created_at"
		if _, err := db.ExecContext(ctx, query); err != nil {
			return fmt.Errorf("remove obsolete remote scheduler history created_at: %w", err)
		}
	}
	return nil
}

func remoteSchedulerColumns(ctx context.Context, db *sql.DB, dialect, table string) (map[string]remoteSchedulerColumn, bool, error) {
	if dialect == "libsql" {
		rows, err := db.QueryContext(ctx, "PRAGMA table_info("+remoteSchedulerQuote(dialect, table)+")")
		if err != nil {
			return nil, false, fmt.Errorf("inspect remote scheduler table %s: %w", table, err)
		}
		defer func() { _ = rows.Close() }()
		columns := make(map[string]remoteSchedulerColumn)
		for rows.Next() {
			var cid, notNull, primaryKey int
			var name, dataType string
			var defaultValue any
			if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
				return nil, false, fmt.Errorf("scan remote scheduler table %s: %w", table, err)
			}
			columns[strings.ToLower(name)] = remoteSchedulerColumn{dataType: strings.ToLower(dataType), notNull: notNull != 0}
		}
		if err := rows.Err(); err != nil {
			return nil, false, err
		}
		return columns, len(columns) > 0, nil
	}
	query := `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1`
	if dialect == "mysql" || dialect == "mariadb" {
		query = `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ?`
	}
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, false, fmt.Errorf("inspect remote scheduler table %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]remoteSchedulerColumn)
	for rows.Next() {
		var name, dataType string
		if err := rows.Scan(&name, &dataType); err != nil {
			return nil, false, err
		}
		columns[strings.ToLower(name)] = remoteSchedulerColumn{dataType: strings.ToLower(dataType)}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return columns, len(columns) > 0, nil
}

func rebuildLibSQLSchedulerHistoryNullable(ctx context.Context, db *sql.DB, table string) error {
	if err := createLibSQLPreMigrationSnapshot(db, table, time.Now().UTC()); err != nil {
		return fmt.Errorf("snapshot scheduler history before rebuild: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var createSQL string
	if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&createSQL); err != nil {
		return fmt.Errorf("read scheduler history schema: %w", err)
	}
	columns, err := sqliteSchedulerColumnNames(ctx, tx, table)
	if err != nil {
		return err
	}
	indexes, err := sqliteSchedulerIndexes(ctx, tx, table)
	if err != nil {
		return err
	}
	temporary := table + "_nullable_migration"
	var existing string
	err = tx.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, temporary).Scan(&existing)
	if err == nil {
		return fmt.Errorf("temporary scheduler table %q already exists", temporary)
	}
	if err != sql.ErrNoRows {
		return fmt.Errorf("check temporary scheduler table: %w", err)
	}
	createSQL, err = sqliteRenameCreateTable(createSQL, table, temporary)
	if err != nil {
		return err
	}
	createSQL, err = sqliteMakeColumnNullable(createSQL, "finished_at")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, createSQL); err != nil {
		return fmt.Errorf("create nullable scheduler history table: %w", err)
	}
	quotedColumns := make([]string, len(columns))
	for index, name := range columns {
		quotedColumns[index] = remoteSchedulerQuote("libsql", name)
	}
	columnList := strings.Join(quotedColumns, ", ")
	copyQuery := "INSERT INTO " + remoteSchedulerQuote("libsql", temporary) + " (" + columnList + ") SELECT " + columnList + " FROM " + remoteSchedulerQuote("libsql", table)
	if _, err := tx.ExecContext(ctx, copyQuery); err != nil {
		return fmt.Errorf("copy scheduler history rows: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "DROP TABLE "+remoteSchedulerQuote("libsql", table)); err != nil {
		return fmt.Errorf("replace old scheduler history table: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE "+remoteSchedulerQuote("libsql", temporary)+" RENAME TO "+remoteSchedulerQuote("libsql", table)); err != nil {
		return fmt.Errorf("rename nullable scheduler history table: %w", err)
	}
	for _, statement := range indexes {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("restore scheduler history index or trigger: %w", err)
		}
	}
	return tx.Commit()
}

func sqliteSchedulerColumnNames(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "PRAGMA table_info("+remoteSchedulerQuote("libsql", table)+")")
	if err != nil {
		return nil, fmt.Errorf("inspect scheduler history columns: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("scan scheduler history columns: %w", err)
		}
		columns = append(columns, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(columns) == 0 {
		return nil, errors.New("scheduler history has no columns")
	}
	return columns, nil
}

func sqliteSchedulerIndexes(ctx context.Context, tx *sql.Tx, table string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE type IN ('index', 'trigger') AND tbl_name = ? AND sql IS NOT NULL ORDER BY type, name`, table)
	if err != nil {
		return nil, fmt.Errorf("read scheduler history indexes and triggers: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var statements []string
	for rows.Next() {
		var statement string
		if err := rows.Scan(&statement); err != nil {
			return nil, err
		}
		statements = append(statements, statement)
	}
	return statements, rows.Err()
}

func sqliteRenameCreateTable(createSQL, oldName, newName string) (string, error) {
	tableKeyword := strings.Index(strings.ToUpper(createSQL), "TABLE")
	if tableKeyword < 0 {
		return "", fmt.Errorf("scheduler table name %q not found in schema", oldName)
	}
	start := sqliteSkipWhitespaceAndComments(createSQL, tableKeyword+len("TABLE"))
	if start+2 <= len(createSQL) && strings.EqualFold(createSQL[start:start+2], "IF") {
		for start < len(createSQL) && !isSQLWhitespace(createSQL[start]) {
			start++
		}
		start = sqliteSkipWhitespaceAndComments(createSQL, start)
		for range 2 {
			for start < len(createSQL) && !isSQLWhitespace(createSQL[start]) {
				start++
			}
			start = sqliteSkipWhitespaceAndComments(createSQL, start)
		}
	}
	end := start
	replacement := newName
	if start < len(createSQL) && (createSQL[start] == '"' || createSQL[start] == '`' || createSQL[start] == '[') {
		var skipped bool
		var err error
		end, skipped, err = sqliteSkipQuotedOrComment(createSQL, start)
		if err != nil || !skipped {
			return "", fmt.Errorf("invalid scheduler table name in schema")
		}
		closing := createSQL[end-1]
		replacement = string(createSQL[start]) + newName + string(closing)
	} else {
		for end < len(createSQL) && isSQLIdentifierPart(createSQL[end]) {
			end++
		}
	}
	rawName := strings.Trim(createSQL[start:end], "\"`[]")
	if !strings.EqualFold(rawName, oldName) {
		return "", fmt.Errorf("scheduler schema names %q, want %q", rawName, oldName)
	}
	return createSQL[:start] + replacement + createSQL[end:], nil
}

func isSQLWhitespace(char byte) bool {
	return char == ' ' || char == '\t' || char == '\r' || char == '\n'
}

func sqliteMakeColumnNullable(createSQL, columnName string) (string, error) {
	open, close, err := sqliteCreateTableBody(createSQL)
	if err != nil {
		return "", err
	}
	parts, err := sqliteSplitTableDefinitions(createSQL[open+1 : close])
	if err != nil {
		return "", err
	}
	found := false
	for index, part := range parts {
		name, ok := sqliteDefinitionColumnName(part)
		if !ok || !strings.EqualFold(name, columnName) {
			continue
		}
		parts[index], found, err = sqliteRemoveNotNull(part)
		if err != nil {
			return "", err
		}
		break
	}
	if !found {
		return "", fmt.Errorf("scheduler history schema has no %s column definition", columnName)
	}
	body := strings.Join(parts, ",")
	return createSQL[:open+1] + body + createSQL[close:], nil
}

func sqliteCreateTableBody(statement string) (int, int, error) {
	depth := 0
	open := -1
	for index := 0; index < len(statement); index++ {
		char := statement[index]
		if next, skipped, err := sqliteSkipQuotedOrComment(statement, index); err != nil {
			return 0, 0, err
		} else if skipped {
			index = next - 1
			continue
		}
		switch char {
		case '(':
			if open < 0 {
				open = index
			}
			depth++
		case ')':
			depth--
			if open >= 0 && depth == 0 {
				return open, index, nil
			}
		}
	}
	return 0, 0, errors.New("invalid scheduler history CREATE TABLE statement")
}

func sqliteSplitTableDefinitions(body string) ([]string, error) {
	var parts []string
	depth := 0
	start := 0
	for index := 0; index < len(body); index++ {
		if next, skipped, err := sqliteSkipQuotedOrComment(body, index); err != nil {
			return nil, err
		} else if skipped {
			index = next - 1
			continue
		}
		char := body[index]
		switch char {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:index])
				start = index + 1
			}
		}
	}
	if depth != 0 {
		return nil, errors.New("invalid scheduler history column definitions")
	}
	return append(parts, body[start:]), nil
}

func sqliteDefinitionColumnName(definition string) (string, bool) {
	start := sqliteSkipWhitespaceAndComments(definition, 0)
	definition = definition[start:]
	if definition == "" || strings.HasPrefix(strings.ToUpper(definition), "CONSTRAINT ") ||
		strings.HasPrefix(strings.ToUpper(definition), "PRIMARY ") || strings.HasPrefix(strings.ToUpper(definition), "UNIQUE ") ||
		strings.HasPrefix(strings.ToUpper(definition), "CHECK ") || strings.HasPrefix(strings.ToUpper(definition), "FOREIGN ") {
		return "", false
	}
	if definition[0] == '"' || definition[0] == '`' || definition[0] == '[' {
		end, _, err := sqliteSkipQuotedOrComment(definition, 0)
		if err != nil || end <= 1 {
			return "", false
		}
		closing := end - 1
		return strings.ReplaceAll(definition[1:closing], string(definition[0])+string(definition[0]), string(definition[0])), true
	}
	end := 0
	for end < len(definition) && definition[end] != ' ' && definition[end] != '\t' && definition[end] != '\r' && definition[end] != '\n' {
		end++
	}
	if end == 0 {
		return "", false
	}
	return definition[:end], true
}

func sqliteRemoveNotNull(definition string) (string, bool, error) {
	for index := 0; index < len(definition); {
		if next, skipped, err := sqliteSkipQuotedOrComment(definition, index); err != nil {
			return "", false, err
		} else if skipped {
			index = next
			continue
		}
		char := definition[index]
		if !isSQLIdentifierStart(char) {
			index++
			continue
		}
		start := index
		for index < len(definition) && isSQLIdentifierPart(definition[index]) {
			index++
		}
		if !strings.EqualFold(definition[start:index], "NOT") {
			continue
		}
		nullStart := index
		for nullStart < len(definition) && (definition[nullStart] == ' ' || definition[nullStart] == '\t' || definition[nullStart] == '\r' || definition[nullStart] == '\n') {
			nullStart++
		}
		nullEnd := nullStart
		for nullEnd < len(definition) && isSQLIdentifierPart(definition[nullEnd]) {
			nullEnd++
		}
		if nullEnd > nullStart && strings.EqualFold(definition[nullStart:nullEnd], "NULL") {
			return definition[:start] + definition[nullEnd:], true, nil
		}
	}
	return definition, false, nil
}

func sqliteSkipWhitespaceAndComments(statement string, index int) int {
	for index < len(statement) {
		if statement[index] == ' ' || statement[index] == '\t' || statement[index] == '\r' || statement[index] == '\n' {
			index++
			continue
		}
		if next, skipped, err := sqliteSkipQuotedOrComment(statement, index); err == nil && skipped && (strings.HasPrefix(statement[index:], "--") || strings.HasPrefix(statement[index:], "/*")) {
			index = next
			continue
		}
		break
	}
	return index
}

func sqliteSkipQuotedOrComment(statement string, index int) (int, bool, error) {
	if index >= len(statement) {
		return index, false, nil
	}
	if statement[index] == '-' && index+1 < len(statement) && statement[index+1] == '-' {
		end := strings.IndexByte(statement[index+2:], '\n')
		if end < 0 {
			return len(statement), true, nil
		}
		return index + 2 + end + 1, true, nil
	}
	if statement[index] == '/' && index+1 < len(statement) && statement[index+1] == '*' {
		end := strings.Index(statement[index+2:], "*/")
		if end < 0 {
			return 0, false, errors.New("unterminated SQL comment in scheduler schema")
		}
		return index + 2 + end + 2, true, nil
	}
	opening := statement[index]
	if opening != '\'' && opening != '"' && opening != '`' && opening != '[' {
		return index, false, nil
	}
	closing := opening
	if opening == '[' {
		closing = ']'
	}
	for cursor := index + 1; cursor < len(statement); cursor++ {
		if statement[cursor] != closing {
			continue
		}
		if closing != ']' && cursor+1 < len(statement) && statement[cursor+1] == closing {
			cursor++
			continue
		}
		return cursor + 1, true, nil
	}
	return 0, false, errors.New("unterminated quoted identifier in scheduler schema")
}

func isSQLIdentifierStart(char byte) bool {
	return char == '_' || char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z'
}

func isSQLIdentifierPart(char byte) bool {
	return isSQLIdentifierStart(char) || char >= '0' && char <= '9'
}

func convertRemoteSchedulerTimestamp(ctx context.Context, db *sql.DB, dialect, table, column string, columns map[string]remoteSchedulerColumn) error {
	current, exists := columns[column]
	if exists && isRemoteIntegerType(current.dataType) {
		return nil
	}
	quotedTable := remoteSchedulerQuote(dialect, table)
	quotedColumn := remoteSchedulerQuote(dialect, column)
	if dialect == "postgres" {
		if !exists {
			return nil
		}
		query := "ALTER TABLE " + quotedTable + " ALTER COLUMN " + quotedColumn + " TYPE BIGINT USING CASE WHEN " + quotedColumn + " IS NULL THEN NULL ELSE EXTRACT(EPOCH FROM " + quotedColumn + ")::BIGINT END"
		_, err := db.ExecContext(ctx, query)
		return err
	}
	temporary := column + "_unix_migration"
	quotedTemporary := remoteSchedulerQuote(dialect, temporary)
	if !exists {
		if _, hasTemporary := columns[temporary]; !hasTemporary {
			return nil
		}
		_, err := db.ExecContext(ctx, "ALTER TABLE "+quotedTable+" RENAME COLUMN "+quotedTemporary+" TO "+quotedColumn)
		return err
	}
	if _, hasTemporary := columns[temporary]; !hasTemporary {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+quotedTable+" ADD COLUMN "+quotedTemporary+" BIGINT NULL"); err != nil {
			return err
		}
	}
	if _, err := db.ExecContext(ctx, "UPDATE "+quotedTable+" SET "+quotedTemporary+" = UNIX_TIMESTAMP("+quotedColumn+")"); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "ALTER TABLE "+quotedTable+" DROP COLUMN "+quotedColumn); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, "ALTER TABLE "+quotedTable+" RENAME COLUMN "+quotedTemporary+" TO "+quotedColumn)
	return err
}

func isRemoteIntegerType(dataType string) bool {
	switch strings.ToLower(dataType) {
	case "bigint", "integer", "int", "int2", "int4", "int8", "smallint", "mediumint":
		return true
	default:
		return false
	}
}

func remoteSchedulerQuote(dialect, name string) string {
	if dialect == "mysql" || dialect == "mariadb" {
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}
