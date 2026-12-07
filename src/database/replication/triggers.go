package replication

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/webappsgo/wthr/src/database"
)

const replicationOrigin = "shared-primary"

var sqlIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

type replicatedTable struct {
	logical       string
	physical      string
	sequenceTable string
	databaseKind  DatabaseKind
	columns       []string
	primaryKey    []string
	binaryColumns map[string]bool
}

// InstallOutboxTriggers installs transactional change capture for every table
// in the selected application schema. Each trigger inserts the complete row
// snapshot and its JSON primary key into the schema's existing outbox; because
// that insert runs in the source statement's transaction, a failed source
// write cannot publish a change event.
func InstallOutboxTriggers(ctx context.Context, store *database.Store, kind DatabaseKind) error {
	if store == nil || store.DB() == nil {
		return fmt.Errorf("replication trigger database is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if kind != ServerDatabase && kind != UsersDatabase {
		return fmt.Errorf("unsupported replication database kind %q", kind)
	}
	dialect := strings.ToLower(strings.TrimSpace(store.Dialect()))
	if dialect != "sqlite" && dialect != "postgres" && dialect != "mysql" && dialect != "mariadb" && dialect != "mssql" {
		return fmt.Errorf("replication trigger capture does not support database dialect %q", dialect)
	}
	definition := database.ServerSchema
	prefix := "srv_"
	if kind == UsersDatabase {
		definition = database.UsersSchema
		prefix = "usr_"
	}
	if store.IsSQLite() {
		prefix = ""
	}
	outbox := prefix + "replication_outbox"
	sequenceTable := prefix + "replication_sequence"
	if !store.IsSQLite() && kind == UsersDatabase {
		sequenceTable = "srv_replication_sequence"
	}
	if !sqlIdentifier.MatchString(outbox) {
		return fmt.Errorf("invalid replication outbox identifier")
	}
	if err := ensureOutboxColumns(ctx, store.DB(), dialect, outbox, string(kind)); err != nil {
		return fmt.Errorf("upgrade replication outbox schema: %w", err)
	}
	if err := ensureOutboxSequenceIndex(ctx, store.DB(), dialect, outbox); err != nil {
		return fmt.Errorf("index replication outbox sequence: %w", err)
	}
	if err := ensureReplicationSequence(ctx, store.DB(), dialect, sequenceTable); err != nil {
		return fmt.Errorf("initialize replication sequence: %w", err)
	}
	if err := retireUnsequencedOutboxEvents(ctx, store.DB(), dialect, outbox); err != nil {
		return fmt.Errorf("retire legacy replication events for snapshot recovery: %w", err)
	}
	for _, logical := range schemaTableNames(definition) {
		if strings.HasPrefix(logical, "replication_") {
			continue
		}
		physical := prefix + logical
		if !sqlIdentifier.MatchString(logical) || !sqlIdentifier.MatchString(physical) {
			return fmt.Errorf("invalid replication table identifier")
		}
		table, err := inspectReplicatedTable(ctx, store.DB(), dialect, logical, physical)
		if err != nil {
			return fmt.Errorf("inspect replication table %s: %w", logical, err)
		}
		if len(table.primaryKey) == 0 {
			return fmt.Errorf("replication table %s has no primary key", logical)
		}
		table.sequenceTable = sequenceTable
		table.databaseKind = kind
		if err := installTableTriggers(ctx, store.DB(), dialect, outbox, table); err != nil {
			return fmt.Errorf("install replication triggers for %s: %w", logical, err)
		}
	}
	return nil
}

func retireUnsequencedOutboxEvents(ctx context.Context, db *sql.DB, dialect, table string) error {
	quotedTable := `"` + table + `"`
	switch dialect {
	case "mysql", "mariadb":
		quotedTable = "`" + table + "`"
	case "mssql":
		quotedTable = "[" + table + "]"
	}
	_, err := db.ExecContext(ctx, `UPDATE `+quotedTable+` SET published_at = CURRENT_TIMESTAMP WHERE primary_commit_seq <= 0 AND published_at IS NULL`)
	return err
}

func ensureOutboxSequenceIndex(ctx context.Context, db *sql.DB, dialect, table string) error {
	index := "idx_" + table + "_sequence"
	var exists bool
	switch dialect {
	case "sqlite":
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE type = 'index' AND name = ?)`, index).Scan(&exists)
		if err != nil {
			return err
		}
	case "postgres":
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pg_indexes WHERE schemaname = current_schema() AND indexname = ?)`, index).Scan(&exists)
		if err != nil {
			return err
		}
	case "mysql", "mariadb":
		err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?)`, table, index).Scan(&exists)
		if err != nil {
			return err
		}
	case "mssql":
		err := db.QueryRowContext(ctx, `SELECT CASE WHEN EXISTS (SELECT 1 FROM sys.indexes WHERE object_id = OBJECT_ID(?) AND name = ?) THEN 1 ELSE 0 END`, table, index).Scan(&exists)
		if err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported database dialect %q", dialect)
	}
	if exists {
		return nil
	}
	quotedTable := `"` + table + `"`
	switch dialect {
	case "mysql", "mariadb":
		quotedTable = "`" + table + "`"
	case "mssql":
		quotedTable = "[" + table + "]"
	}
	indexName := index
	switch dialect {
	case "mysql", "mariadb":
		indexName = "`" + index + "`"
	case "mssql":
		indexName = "[" + index + "]"
	}
	query := `CREATE INDEX ` + indexName + ` ON ` + quotedTable + ` (published_at, primary_commit_seq)`
	_, err := db.ExecContext(ctx, query)
	return err
}

func ensureReplicationSequence(ctx context.Context, db *sql.DB, dialect, table string) error {
	query := `INSERT OR IGNORE INTO "` + table + `" (id, last_value) VALUES (1, 0)`
	switch dialect {
	case "postgres":
		query = `INSERT INTO "` + table + `" (id, last_value) VALUES (1, 0) ON CONFLICT (id) DO NOTHING`
	case "mysql", "mariadb":
		query = "INSERT IGNORE INTO `" + table + "` (id, last_value) VALUES (1, 0)"
	case "mssql":
		query = "IF NOT EXISTS (SELECT 1 FROM [" + table + "] WHERE id = 1) INSERT INTO [" + table + "] (id, last_value) VALUES (1, 0)"
	}
	_, err := db.ExecContext(ctx, query)
	return err
}

func ensureOutboxColumns(ctx context.Context, db *sql.DB, dialect, table, kind string) error {
	for _, column := range []string{"primary_commit_seq", "database_name"} {
		var exists bool
		switch dialect {
		case "sqlite":
			rows, err := db.QueryContext(ctx, `PRAGMA table_info("`+table+`")`)
			if err != nil {
				return err
			}
			for rows.Next() {
				var ordinal, notNull, primary int
				var name, dataType string
				var defaultValue sql.NullString
				if err := rows.Scan(&ordinal, &name, &dataType, &notNull, &defaultValue, &primary); err != nil {
					_ = rows.Close()
					return err
				}
				exists = exists || name == column
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
		case "postgres":
			err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?)`, table, column).Scan(&exists)
			if err != nil {
				return err
			}
		case "mysql", "mariadb":
			err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?)`, table, column).Scan(&exists)
			if err != nil {
				return err
			}
		case "mssql":
			err := db.QueryRowContext(ctx, `SELECT CASE WHEN COL_LENGTH(?, ?) IS NULL THEN 0 ELSE 1 END`, table, column).Scan(&exists)
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("unsupported database dialect %q", dialect)
		}
		if exists {
			continue
		}
		quotedTable, quotedColumn := `"`+table+`"`, `"`+column+`"`
		switch dialect {
		case "mysql", "mariadb":
			quotedTable, quotedColumn = "`"+table+"`", "`"+column+"`"
		case "mssql":
			quotedTable, quotedColumn = "["+table+"]", "["+column+"]"
		}
		definition := "BIGINT NOT NULL DEFAULT 0"
		if column == "database_name" {
			definition = "VARCHAR(16) NOT NULL DEFAULT '" + kind + "'"
		}
		if _, err := db.ExecContext(ctx, `ALTER TABLE `+quotedTable+` ADD `+quotedColumn+` `+definition); err != nil {
			return err
		}
	}
	return nil
}

func schemaTableNames(schema string) []string {
	matches := regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([A-Za-z_][A-Za-z0-9_]*)`).FindAllStringSubmatch(schema, -1)
	tables := make([]string, 0, len(matches))
	for _, match := range matches {
		if len(match) == 2 && sqlIdentifier.MatchString(match[1]) {
			tables = append(tables, match[1])
		}
	}
	return tables
}

func inspectReplicatedTable(ctx context.Context, db *sql.DB, dialect, logical, physical string) (table replicatedTable, retErr error) {
	table = replicatedTable{logical: logical, physical: physical}
	if dialect == "sqlite" {
		query := `PRAGMA table_info("` + physical + `")`
		rows, err := db.QueryContext(ctx, query)
		if err != nil {
			return table, err
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("close replication table metadata: %w", closeErr))
			}
		}()
		type keyColumn struct {
			name  string
			order int
		}
		var keys []keyColumn
		for rows.Next() {
			var ordinal, notNull, primary int
			var name, dataType string
			var defaultValue sql.NullString
			if err := rows.Scan(&ordinal, &name, &dataType, &notNull, &defaultValue, &primary); err != nil {
				return table, err
			}
			if !sqlIdentifier.MatchString(name) {
				return table, fmt.Errorf("invalid column identifier")
			}
			table.columns = append(table.columns, name)
			if isBinaryColumn(dataType) {
				if table.binaryColumns == nil {
					table.binaryColumns = make(map[string]bool)
				}
				table.binaryColumns[name] = true
			}
			if primary > 0 {
				keys = append(keys, keyColumn{name: name, order: primary})
			}
		}
		if err := rows.Err(); err != nil {
			return table, err
		}
		for _, key := range keys {
			for i := len(table.primaryKey); i < key.order; i++ {
				table.primaryKey = append(table.primaryKey, "")
			}
			table.primaryKey[key.order-1] = key.name
		}
		return table, nil
	}

	columnQuery := `SELECT column_name, data_type FROM information_schema.columns WHERE table_name = ? AND table_schema = current_schema() ORDER BY ordinal_position`
	keyQuery := `SELECT kcu.column_name FROM information_schema.key_column_usage kcu JOIN information_schema.table_constraints tc ON tc.constraint_schema = kcu.constraint_schema AND tc.table_name = kcu.table_name AND tc.constraint_name = kcu.constraint_name WHERE tc.constraint_type = 'PRIMARY KEY' AND kcu.table_name = ? AND kcu.table_schema = current_schema() ORDER BY kcu.ordinal_position`
	switch dialect {
	case "mysql", "mariadb":
		columnQuery = `SELECT column_name, data_type FROM information_schema.columns WHERE table_name = ? AND table_schema = DATABASE() ORDER BY ordinal_position`
		keyQuery = `SELECT column_name FROM information_schema.key_column_usage WHERE table_name = ? AND table_schema = DATABASE() AND constraint_name = 'PRIMARY' ORDER BY ordinal_position`
	case "mssql":
		columnQuery = `SELECT c.name, t.name FROM sys.columns c JOIN sys.types t ON c.user_type_id = t.user_type_id JOIN sys.tables tb ON c.object_id = tb.object_id WHERE tb.name = ? ORDER BY c.column_id`
		keyQuery = `SELECT c.name FROM sys.indexes i JOIN sys.index_columns ic ON i.object_id = ic.object_id AND i.index_id = ic.index_id JOIN sys.columns c ON ic.object_id = c.object_id AND ic.column_id = c.column_id JOIN sys.tables tb ON i.object_id = tb.object_id WHERE i.is_primary_key = 1 AND tb.name = ? ORDER BY ic.key_ordinal`
	}
	columns, binaryColumns, err := queryColumnTypes(ctx, db, columnQuery, physical)
	if err != nil {
		return table, err
	}
	keys, err := queryIdentifiers(ctx, db, keyQuery, physical)
	if err != nil {
		return table, err
	}
	table.columns = columns
	table.primaryKey = keys
	table.binaryColumns = binaryColumns
	return table, nil
}

func queryColumnTypes(ctx context.Context, db *sql.DB, query, table string) (columns []string, binaryColumns map[string]bool, retErr error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close replication column metadata: %w", closeErr))
		}
	}()
	binaryColumns = make(map[string]bool)
	for rows.Next() {
		var name, dataType string
		if err := rows.Scan(&name, &dataType); err != nil {
			return nil, nil, err
		}
		if !sqlIdentifier.MatchString(name) {
			return nil, nil, fmt.Errorf("invalid column identifier")
		}
		columns = append(columns, name)
		if isBinaryColumn(dataType) {
			binaryColumns[name] = true
		}
	}
	return columns, binaryColumns, rows.Err()
}

func isBinaryColumn(dataType string) bool {
	switch strings.ToLower(strings.TrimSpace(dataType)) {
	case "blob", "tinyblob", "mediumblob", "longblob", "binary", "varbinary", "bytea", "image", "timestamp", "rowversion":
		return true
	default:
		return false
	}
}

func queryIdentifiers(ctx context.Context, db *sql.DB, query, table string) (values []string, retErr error) {
	rows, err := db.QueryContext(ctx, query, table)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close replication key metadata: %w", closeErr))
		}
	}()
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		if !sqlIdentifier.MatchString(value) {
			return nil, fmt.Errorf("invalid column identifier")
		}
		values = append(values, value)
	}
	return values, rows.Err()
}

func installTableTriggers(ctx context.Context, db *sql.DB, dialect, outbox string, table replicatedTable) error {
	if db == nil || !sqlIdentifier.MatchString(outbox) || !sqlIdentifier.MatchString(table.logical) || !sqlIdentifier.MatchString(table.physical) {
		return fmt.Errorf("invalid replication trigger identifiers")
	}
	if len(table.columns) == 0 || len(table.primaryKey) == 0 {
		return fmt.Errorf("table columns and primary key are required")
	}
	for _, column := range append(append([]string{}, table.columns...), table.primaryKey...) {
		if !sqlIdentifier.MatchString(column) {
			return fmt.Errorf("invalid column identifier")
		}
	}
	switch dialect {
	case "sqlite":
		return installSQLiteTriggers(ctx, db, outbox, table)
	case "postgres":
		return installPostgresTrigger(ctx, db, outbox, table)
	case "mysql", "mariadb":
		return installMySQLTriggers(ctx, db, outbox, table)
	case "mssql":
		return installMSSQLTrigger(ctx, db, outbox, table)
	default:
		return fmt.Errorf("unsupported database dialect %q", dialect)
	}
}

func installMSSQLTrigger(ctx context.Context, db *sql.DB, outbox string, table replicatedTable) error {
	trigger := triggerIdentifier(table.physical, "capture")
	joinFor := func(left, right string) []string {
		parts := make([]string, len(table.primaryKey))
		for index, key := range table.primaryKey {
			parts[index] = left + ".[" + key + "] = " + right + ".[" + key + "]"
		}
		return parts
	}
	projectionFor := func(alias string, columns []string, binary bool) string {
		projection := make([]string, len(columns))
		for index, column := range columns {
			value := alias + ".[" + column + "]"
			if binary && table.binaryColumns[column] {
				value = "CASE WHEN " + value + " IS NULL THEN NULL ELSE CONCAT('hex:', CONVERT(varchar(max), " + value + ", 2)) END"
			}
			projection[index] = value + " AS [" + column + "]"
		}
		return "(SELECT " + strings.Join(projection, ", ") + " FOR JSON PATH, WITHOUT_ARRAY_WRAPPER)"
	}
	insertEvent := func(source, alias, operation, filter string) string {
		keyOrder := make([]string, len(table.primaryKey))
		for index, key := range table.primaryKey {
			keyOrder[index] = alias + ".[" + key + "]"
		}
		count := "(SELECT COUNT_BIG(*) FROM " + source + " " + alias + " " + filter + ")"
		sequence := "(SELECT last_value FROM [" + table.sequenceTable + "]) - " + count + " + ROW_NUMBER() OVER (ORDER BY " + strings.Join(keyOrder, ", ") + ")"
		return "UPDATE [" + table.sequenceTable + "] WITH (UPDLOCK, HOLDLOCK) SET last_value = last_value + (SELECT COUNT_BIG(*) FROM " + source + " " + alias + " " + filter + "); " +
			"INSERT INTO [" + outbox + "] (event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload) " +
			"SELECT LOWER(REPLACE(CONVERT(varchar(36), NEWID()), '-', '')), " + sequence + ", '" + string(table.databaseKind) + "', '" + replicationOrigin + "', '" + table.logical + "', " + operation + ", " +
			projectionFor(alias, table.primaryKey, false) + ", CONVERT(varchar(33), SYSUTCDATETIME(), 127) + 'Z', " + projectionFor(alias, table.columns, true) +
			" FROM " + source + " " + alias + " " + filter + "; "
	}
	updatedOperation := "CASE WHEN EXISTS (SELECT 1 FROM deleted d WHERE " + strings.Join(joinFor("i", "d"), " AND ") + ") THEN 'update' ELSE 'insert' END"
	deletedFilter := "WHERE NOT EXISTS (SELECT 1 FROM inserted i WHERE " + strings.Join(joinFor("i", "d"), " AND ") + ")"
	query := "CREATE OR ALTER TRIGGER [" + trigger + "] ON [" + table.physical + "] AFTER INSERT, UPDATE, DELETE AS BEGIN SET NOCOUNT ON; " +
		insertEvent("inserted", "i", updatedOperation, "") + insertEvent("deleted", "d", "'delete'", deletedFilter) + "END"
	_, err := db.ExecContext(ctx, query)
	return err
}

func installSQLiteTriggers(ctx context.Context, db *sql.DB, outbox string, table replicatedTable) error {
	for _, operation := range []string{"INSERT", "UPDATE", "DELETE"} {
		triggerName := triggerIdentifier(table.physical, operation)
		rowAlias := "NEW"
		if operation == "DELETE" {
			rowAlias = "OLD"
		}
		payload := sqliteJSONObject(table.columns, rowAlias, table.binaryColumns)
		primaryKey := sqliteJSONObject(table.primaryKey, rowAlias, table.binaryColumns)
		query := `CREATE TRIGGER IF NOT EXISTS "` + triggerName + `" AFTER ` + operation + ` ON "` + table.physical + `" BEGIN UPDATE "` + table.sequenceTable + `" SET last_value = last_value + 1 WHERE id = 1; INSERT INTO "` + outbox + `" (event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload) SELECT lower(hex(randomblob(16))), last_value, '` + string(table.databaseKind) + `', '` + replicationOrigin + `', '` + table.logical + `', '` + strings.ToLower(operation) + `', ` + primaryKey + `, strftime('%Y-%m-%dT%H:%M:%fZ','now'), ` + payload + ` FROM "` + table.sequenceTable + `" WHERE id = 1; END`
		if _, err := db.ExecContext(ctx, query); err != nil {
			return err
		}
	}
	return nil
}

func installPostgresTrigger(ctx context.Context, db *sql.DB, outbox string, table replicatedTable) error {
	function := triggerIdentifier(table.physical, "capture") + "_fn"
	rowPK := postgresJSONObject(table.primaryKey, "row_data")
	rowData := postgresRowJSONObject(table.columns, "NEW", table.binaryColumns)
	oldRowData := postgresRowJSONObject(table.columns, "OLD", table.binaryColumns)
	// row_data is built from NEW or OLD before extracting its primary key, so the
	// same expression handles inserts, updates, and deletes.
	query := `CREATE OR REPLACE FUNCTION "` + function + `"() RETURNS trigger AS $wthr$
DECLARE row_data jsonb;
DECLARE commit_seq BIGINT;
BEGIN
  IF TG_OP = 'DELETE' THEN row_data := ` + oldRowData + `; ELSE row_data := ` + rowData + `; END IF;
  UPDATE "` + table.sequenceTable + `" SET last_value = last_value + 1 WHERE id = 1 RETURNING last_value INTO commit_seq;
  INSERT INTO "` + outbox + `" (event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload)
	  VALUES (md5(random()::text || clock_timestamp()::text), commit_seq, '` + string(table.databaseKind) + `', '` + replicationOrigin + `', '` + table.logical + `', lower(TG_OP), ` + rowPK + `, to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"'), row_data::text);
  RETURN NULL;
END;
$wthr$ LANGUAGE plpgsql`
	if _, err := db.ExecContext(ctx, query); err != nil {
		return err
	}
	triggerName := triggerIdentifier(table.physical, "capture")
	create := `CREATE TRIGGER "` + triggerName + `" AFTER INSERT OR UPDATE OR DELETE ON "` + table.physical + `" FOR EACH ROW EXECUTE FUNCTION "` + function + `"()`
	// Concurrent node startups can race on shared schema installation; the
	// duplicate_object handler makes installing the same trigger idempotent.
	create = `DO $wthr$ BEGIN ` + create + `; EXCEPTION WHEN duplicate_object THEN NULL; END; $wthr$`
	_, err := db.ExecContext(ctx, create)
	return err
}

func installMySQLTriggers(ctx context.Context, db *sql.DB, outbox string, table replicatedTable) error {
	for _, operation := range []string{"INSERT", "UPDATE", "DELETE"} {
		triggerName := triggerIdentifier(table.physical, operation)
		var existing int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = DATABASE() AND trigger_name = ?`, triggerName).Scan(&existing); err != nil {
			return err
		}
		if existing != 0 {
			continue
		}
		rowAlias := "NEW"
		if operation == "DELETE" {
			rowAlias = "OLD"
		}
		payload := mysqlJSONObject(table.columns, rowAlias, table.binaryColumns)
		primaryKey := mysqlJSONObject(table.primaryKey, rowAlias, table.binaryColumns)
		query := `CREATE TRIGGER ` + triggerName + ` AFTER ` + operation + ` ON ` + table.physical + ` FOR EACH ROW BEGIN UPDATE ` + table.sequenceTable + ` SET last_value = LAST_INSERT_ID(last_value + 1) WHERE id = 1; INSERT INTO ` + outbox + ` (event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload) VALUES (REPLACE(UUID(), '-', ''), LAST_INSERT_ID(), '` + string(table.databaseKind) + `', '` + replicationOrigin + `', '` + table.logical + `', '` + strings.ToLower(operation) + `', ` + primaryKey + `, DATE_FORMAT(UTC_TIMESTAMP(6), '%Y-%m-%dT%H:%i:%s.%fZ'), ` + payload + `); END`
		if _, err := db.ExecContext(ctx, query); err != nil {
			// Multiple app nodes may install the same global primary triggers at
			// startup. If another node won the create race, the trigger is ready.
			if checkErr := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = DATABASE() AND trigger_name = ?`, triggerName).Scan(&existing); checkErr == nil && existing != 0 {
				continue
			}
			return err
		}
	}
	return nil
}

func sqliteJSONObject(columns []string, alias string, binaryColumns map[string]bool) string {
	parts := make([]string, 0, len(columns)*2)
	for _, column := range columns {
		value := alias + `."` + column + `"`
		if binaryColumns[column] {
			value = `CASE WHEN typeof(` + value + `) = 'blob' THEN 'hex:' || hex(` + value + `) ELSE ` + value + ` END`
		}
		parts = append(parts, "'"+column+"'", value)
	}
	return "json_object(" + strings.Join(parts, ", ") + ")"
}

func postgresJSONObject(columns []string, row string) string {
	parts := make([]string, 0, len(columns)*2)
	for _, column := range columns {
		parts = append(parts, "'"+column+"'", row+` -> '`+column+`'`)
	}
	return "jsonb_build_object(" + strings.Join(parts, ", ") + ")::text"
}

func postgresRowJSONObject(columns []string, alias string, binaryColumns map[string]bool) string {
	parts := make([]string, 0, len(columns)*2)
	for _, column := range columns {
		value := alias + `."` + column + `"`
		if binaryColumns[column] {
			value = `CASE WHEN ` + value + ` IS NULL THEN NULL ELSE 'hex:' || encode(` + value + `, 'hex') END`
		}
		parts = append(parts, "'"+column+"'", value)
	}
	return "jsonb_build_object(" + strings.Join(parts, ", ") + ")"
}

func mysqlJSONObject(columns []string, alias string, binaryColumns map[string]bool) string {
	parts := make([]string, 0, len(columns)*2)
	for _, column := range columns {
		value := alias + ".`" + column + "`"
		if binaryColumns[column] {
			value = `CASE WHEN ` + value + ` IS NULL THEN NULL ELSE CONCAT('hex:', HEX(` + value + `)) END`
		}
		parts = append(parts, "'"+column+"'", value)
	}
	return "JSON_OBJECT(" + strings.Join(parts, ", ") + ")"
}

func triggerIdentifier(table, operation string) string {
	name := "wthr_rep_" + strings.ToLower(table) + "_" + strings.ToLower(operation)
	if len(name) > 60 {
		digest := sha256.Sum256([]byte(name))
		name = name[:51] + "_" + hex.EncodeToString(digest[:4])
	}
	return name
}
