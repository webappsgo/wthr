package replication

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/database"
)

var (
	logicalTablePattern = regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`)
	validSQLIdentifier  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	metadataTables      = map[string]struct{}{
		"replication_outbox":     {},
		"replication_events":     {},
		"replication_versions":   {},
		"replication_tombstones": {},
	}
)

type tableMetadata struct {
	columns     map[string]struct{}
	columnTypes map[string]string
	identity    map[string]bool
	primaryKey  []string
}

// ApplyRowEvent applies one schema-whitelisted row event to the target replica.
// Event ordering, deduplication, and origin filtering remain the responsibility
// of Manager.ApplyRemoteEvent.
func ApplyRowEvent(ctx context.Context, tx *sql.Tx, store *database.Store, kind DatabaseKind, event Event) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if tx == nil || store == nil {
		return errors.New("replication target transaction and database are required")
	}
	if kind != ServerDatabase && kind != UsersDatabase {
		return fmt.Errorf("unsupported replication database kind %q", kind)
	}
	table, err := logicalTableName(event.Table, kind)
	if err != nil {
		return err
	}
	schema := database.ServerSchema
	if kind == UsersDatabase {
		schema = database.UsersSchema
	}
	if !schemaContainsTable(schema, table) {
		return fmt.Errorf("replication table %q is not part of the %s schema", table, kind)
	}
	if _, excluded := metadataTables[strings.ToLower(table)]; excluded {
		return fmt.Errorf("replication metadata table %q cannot be applied", table)
	}
	if !validSQLIdentifier.MatchString(table) {
		return errors.New("replication table name is invalid")
	}

	metadata, err := loadTableMetadata(ctx, tx, store, kind, table)
	if err != nil {
		return err
	}
	if len(metadata.primaryKey) == 0 {
		return fmt.Errorf("replication table %q has no primary key", table)
	}
	primaryValues, err := decodePrimaryKey(event.PrimaryKey, metadata.primaryKey)
	if err != nil {
		return err
	}
	operation := strings.ToLower(strings.TrimSpace(event.Operation))
	switch operation {
	case "delete":
		return applyDelete(ctx, tx, store, kind, table, metadata.primaryKey, primaryValues)
	case "insert", "update":
		payload, err := decodeRowPayload(event.Payload, metadata)
		if err != nil {
			return err
		}
		for _, column := range metadata.primaryKey {
			value, exists := payload[column]
			if !exists {
				return fmt.Errorf("replication payload is missing primary-key column %q", column)
			}
			if !equalJSONValues(value, primaryValues[column]) {
				return fmt.Errorf("replication payload primary key %q does not match event key", column)
			}
		}
		return applyUpsert(ctx, tx, store, kind, table, metadata.primaryKey, metadata.identity, payload)
	default:
		return fmt.Errorf("unsupported replication operation %q", event.Operation)
	}
}

func logicalTableName(raw string, kind DatabaseKind) (string, error) {
	table := strings.TrimSpace(raw)
	prefix := "srv_"
	if kind == UsersDatabase {
		prefix = "usr_"
	}
	if strings.HasPrefix(strings.ToLower(table), prefix) {
		table = table[len(prefix):]
	}
	if table == "" || !validSQLIdentifier.MatchString(table) {
		return "", errors.New("replication table name is invalid")
	}
	return table, nil
}

func schemaContainsTable(schema, table string) bool {
	for _, match := range logicalTablePattern.FindAllStringSubmatch(schema, -1) {
		if strings.EqualFold(match[1], table) {
			return true
		}
	}
	return false
}

func loadTableMetadata(ctx context.Context, tx *sql.Tx, store *database.Store, kind DatabaseKind, table string) (metadata tableMetadata, retErr error) {
	metadata = tableMetadata{columns: make(map[string]struct{}), columnTypes: make(map[string]string), identity: make(map[string]bool)}
	physicalTable := table
	if !store.IsSQLite() {
		prefix := "srv_"
		if kind == UsersDatabase {
			prefix = "usr_"
		}
		physicalTable = prefix + table
	}
	if store.IsSQLite() {
		query := `PRAGMA table_info("` + table + `")`
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return metadata, fmt.Errorf("inspect replication table %q: %w", table, err)
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil && retErr == nil {
				retErr = fmt.Errorf("close replication table metadata for %q: %w", table, closeErr)
			}
		}()
		primary := make(map[int]string)
		for rows.Next() {
			var cid, notNull, pk int
			var name, columnType string
			var defaultValue sql.NullString
			if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
				return metadata, fmt.Errorf("read replication table metadata for %q: %w", table, err)
			}
			if !validSQLIdentifier.MatchString(name) {
				return metadata, fmt.Errorf("replication table %q has an invalid column name", table)
			}
			metadata.columns[name] = struct{}{}
			metadata.columnTypes[name] = columnType
			if pk > 0 {
				primary[pk] = name
			}
		}
		if err := rows.Err(); err != nil {
			return metadata, fmt.Errorf("iterate replication table metadata for %q: %w", table, err)
		}
		for position := 1; position <= len(primary); position++ {
			name, ok := primary[position]
			if !ok {
				return metadata, fmt.Errorf("replication table %q has a discontinuous primary key", table)
			}
			metadata.primaryKey = append(metadata.primaryKey, name)
		}
		return metadata, nil
	}

	dialect := strings.ToLower(store.Dialect())
	columnsQuery := `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? ORDER BY ordinal_position`
	primaryQuery := `SELECT kcu.column_name FROM information_schema.table_constraints tc JOIN information_schema.key_column_usage kcu ON kcu.constraint_name = tc.constraint_name AND kcu.table_schema = tc.table_schema AND kcu.table_name = tc.table_name WHERE tc.constraint_type = 'PRIMARY KEY' AND tc.table_schema = current_schema() AND tc.table_name = ? ORDER BY kcu.ordinal_position`
	if dialect == "mysql" || dialect == "mariadb" {
		columnsQuery = `SELECT column_name, data_type FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? ORDER BY ordinal_position`
		primaryQuery = `SELECT kcu.column_name FROM information_schema.table_constraints tc JOIN information_schema.key_column_usage kcu ON kcu.constraint_name = tc.constraint_name AND kcu.table_schema = tc.table_schema AND kcu.table_name = tc.table_name WHERE tc.constraint_type = 'PRIMARY KEY' AND tc.table_schema = DATABASE() AND tc.table_name = ? ORDER BY kcu.ordinal_position`
	} else if dialect == "mssql" {
		columnsQuery = `SELECT c.name, t.name FROM sys.columns c JOIN sys.types t ON c.user_type_id = t.user_type_id JOIN sys.tables tb ON c.object_id = tb.object_id WHERE tb.name = ? ORDER BY c.column_id`
		primaryQuery = `SELECT c.name FROM sys.indexes i JOIN sys.index_columns ic ON i.object_id = ic.object_id AND i.index_id = ic.index_id JOIN sys.columns c ON ic.object_id = c.object_id AND ic.column_id = c.column_id JOIN sys.tables tb ON i.object_id = tb.object_id WHERE i.is_primary_key = 1 AND tb.name = ? ORDER BY ic.key_ordinal`
	} else if dialect != "postgres" {
		return metadata, fmt.Errorf("replication target database dialect %q is unsupported", dialect)
	}
	rows, err := tx.QueryContext(ctx, columnsQuery, physicalTable)
	if err != nil {
		return metadata, fmt.Errorf("inspect replication table %q: %w", table, err)
	}
	for rows.Next() {
		var name, columnType string
		if err := rows.Scan(&name, &columnType); err != nil {
			_ = rows.Close()
			return metadata, fmt.Errorf("read replication column metadata for %q: %w", table, err)
		}
		if !validSQLIdentifier.MatchString(name) {
			_ = rows.Close()
			return metadata, fmt.Errorf("replication table %q has an invalid column name", table)
		}
		metadata.columns[name] = struct{}{}
		metadata.columnTypes[name] = columnType
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return metadata, fmt.Errorf("iterate replication column metadata for %q: %w", table, err)
	}
	if err := rows.Close(); err != nil {
		return metadata, fmt.Errorf("close replication column metadata for %q: %w", table, err)
	}
	if dialect == "mssql" {
		identityRows, err := tx.QueryContext(ctx, `SELECT c.name FROM sys.columns c JOIN sys.tables tb ON c.object_id = tb.object_id WHERE tb.name = ? AND c.is_identity = 1`, physicalTable)
		if err != nil {
			return metadata, fmt.Errorf("inspect identity columns for replication table %q: %w", table, err)
		}
		for identityRows.Next() {
			var name string
			if err := identityRows.Scan(&name); err != nil {
				_ = identityRows.Close()
				return metadata, fmt.Errorf("read identity column metadata for %q: %w", table, err)
			}
			metadata.identity[name] = true
		}
		if err := identityRows.Err(); err != nil {
			_ = identityRows.Close()
			return metadata, fmt.Errorf("iterate identity column metadata for %q: %w", table, err)
		}
		if err := identityRows.Close(); err != nil {
			return metadata, fmt.Errorf("close identity column metadata for %q: %w", table, err)
		}
	}
	rows, err = tx.QueryContext(ctx, primaryQuery, physicalTable)
	if err != nil {
		return metadata, fmt.Errorf("inspect primary key for replication table %q: %w", table, err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil && retErr == nil {
			retErr = fmt.Errorf("close primary-key metadata for %q: %w", table, closeErr)
		}
	}()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return metadata, fmt.Errorf("read primary-key metadata for %q: %w", table, err)
		}
		if _, exists := metadata.columns[name]; !exists {
			return metadata, fmt.Errorf("primary key for replication table %q references unknown column %q", table, name)
		}
		metadata.primaryKey = append(metadata.primaryKey, name)
	}
	if err := rows.Err(); err != nil {
		return metadata, fmt.Errorf("iterate primary-key metadata for %q: %w", table, err)
	}
	return metadata, nil
}

func decodePrimaryKey(raw string, columns []string) (map[string]any, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &values); err != nil || values == nil {
		return nil, errors.New("replication primary key must be a JSON object")
	}
	if len(values) != len(columns) {
		return nil, errors.New("replication primary key does not match the target table")
	}
	decoded := make(map[string]any, len(values))
	for _, column := range columns {
		rawValue, ok := values[column]
		if !ok {
			return nil, fmt.Errorf("replication primary key is missing column %q", column)
		}
		value, err := decodeJSONValue(rawValue)
		if err != nil {
			return nil, fmt.Errorf("decode replication primary key column %q: %w", column, err)
		}
		if value == nil {
			return nil, fmt.Errorf("replication primary key column %q cannot be null", column)
		}
		decoded[column] = value
	}
	return decoded, nil
}

func decodeRowPayload(payload json.RawMessage, metadata tableMetadata) (map[string]any, error) {
	var values map[string]json.RawMessage
	if err := json.Unmarshal(payload, &values); err != nil || values == nil {
		return nil, errors.New("replication row payload must be a JSON object")
	}
	if len(values) == 0 {
		return nil, errors.New("replication row payload is empty")
	}
	decoded := make(map[string]any, len(values))
	for column, raw := range values {
		if !validSQLIdentifier.MatchString(column) {
			return nil, fmt.Errorf("replication payload contains invalid column %q", column)
		}
		if _, ok := metadata.columns[column]; !ok {
			return nil, fmt.Errorf("replication payload contains unknown column %q", column)
		}
		value, err := decodeJSONValue(raw)
		if err != nil {
			return nil, fmt.Errorf("decode replication payload column %q: %w", column, err)
		}
		if binaryColumnType(metadata.columnTypes[column]) {
			if encoded, ok := value.(string); ok && strings.HasPrefix(encoded, "hex:") {
				decoded, err := hex.DecodeString(strings.TrimPrefix(encoded, "hex:"))
				if err != nil {
					return nil, fmt.Errorf("decode binary replication payload column %q: invalid hexadecimal value", column)
				}
				value = decoded
			}
		}
		decoded[column] = value
	}
	return decoded, nil
}

func binaryColumnType(columnType string) bool {
	switch strings.ToLower(strings.TrimSpace(columnType)) {
	case "blob", "tinyblob", "mediumblob", "longblob", "bytea", "binary", "varbinary", "image":
		return true
	default:
		return false
	}
}

func decodeJSONValue(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalizeJSONValue(value)
}

func normalizeJSONValue(value any) (any, error) {
	switch typed := value.(type) {
	case json.Number:
		if strings.ContainsAny(typed.String(), ".eE") {
			return strconv.ParseFloat(typed.String(), 64)
		}
		return strconv.ParseInt(typed.String(), 10, 64)
	case map[string]any, []any:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return nil, err
		}
		return string(encoded), nil
	default:
		return value, nil
	}
}

func equalJSONValues(left, right any) bool {
	leftJSON, leftErr := json.Marshal(left)
	rightJSON, rightErr := json.Marshal(right)
	return leftErr == nil && rightErr == nil && string(leftJSON) == string(rightJSON)
}

func applyDelete(ctx context.Context, tx *sql.Tx, store *database.Store, kind DatabaseKind, table string, primaryKey []string, values map[string]any) error {
	where, args := primaryKeyPredicate(store, primaryKey, values)
	query := `DELETE FROM ` + quoteIdentifier(store, physicalTableName(store, kind, table)) + ` WHERE ` + where
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("delete replicated row from %q: %w", table, err)
	}
	return nil
}

func applyUpsert(ctx context.Context, tx *sql.Tx, store *database.Store, kind DatabaseKind, table string, primaryKey []string, identity map[string]bool, payload map[string]any) error {
	columns := make([]string, 0, len(payload))
	for column := range payload {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	quotedColumns := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	args := make([]any, len(columns))
	primaryValues := make(map[string]any, len(primaryKey))
	for _, column := range primaryKey {
		primaryValues[column] = payload[column]
	}
	for index, column := range columns {
		quotedColumns[index] = quoteIdentifier(store, column)
		placeholders[index] = "?"
		args[index] = payload[column]
	}
	updates := make([]string, 0, len(columns)-len(primaryKey))
	for _, column := range columns {
		if containsString(primaryKey, column) {
			continue
		}
		quoted := quoteIdentifier(store, column)
		updates = append(updates, quoted+` = excluded.`+column)
	}
	if strings.EqualFold(store.Dialect(), "mssql") {
		if len(updates) > 0 {
			setParts := make([]string, 0, len(updates))
			for _, column := range columns {
				if !containsString(primaryKey, column) {
					setParts = append(setParts, quoteIdentifier(store, column)+" = ?")
				}
			}
			setArgs := make([]any, 0, len(columns)+len(primaryKey))
			for _, column := range columns {
				if !containsString(primaryKey, column) {
					setArgs = append(setArgs, payload[column])
				}
			}
			where, keyArgs := primaryKeyPredicate(store, primaryKey, primaryValues)
			setArgs = append(setArgs, keyArgs...)
			result, err := tx.ExecContext(ctx, `UPDATE `+quoteIdentifier(store, physicalTableName(store, kind, table))+` SET `+strings.Join(setParts, ", ")+` WHERE `+where, setArgs...)
			if err != nil {
				return fmt.Errorf("update replicated row in %q: %w", table, err)
			}
			count, err := result.RowsAffected()
			if err != nil {
				return fmt.Errorf("check replicated row update in %q: %w", table, err)
			}
			if count > 0 {
				return nil
			}
		}
		query := `INSERT INTO ` + quoteIdentifier(store, physicalTableName(store, kind, table)) + ` (` + strings.Join(quotedColumns, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")"
		identityPresent := false
		for column := range identity {
			if _, included := payload[column]; included {
				identityPresent = true
				break
			}
		}
		if identityPresent {
			if _, err := tx.ExecContext(ctx, "SET IDENTITY_INSERT "+quoteIdentifier(store, physicalTableName(store, kind, table))+" ON"); err != nil {
				return fmt.Errorf("enable identity insert for %q: %w", table, err)
			}
		}
		_, insertErr := tx.ExecContext(ctx, query, args...)
		if identityPresent {
			if _, err := tx.ExecContext(ctx, "SET IDENTITY_INSERT "+quoteIdentifier(store, physicalTableName(store, kind, table))+" OFF"); err != nil {
				return errors.Join(insertErr, fmt.Errorf("disable identity insert for %q: %w", table, err))
			}
		}
		if insertErr != nil {
			return fmt.Errorf("insert replicated row into %q: %w", table, insertErr)
		}
		return nil
	}
	if dialect := strings.ToLower(store.Dialect()); dialect == "mysql" || dialect == "mariadb" {
		_, keyArgs := primaryKeyPredicate(store, primaryKey, primaryValues)
		updateQuery, existsQuery, insertQuery := mysqlUpsertQueries(dialect, physicalTableName(store, kind, table), columns, primaryKey)
		if len(updates) > 0 {
			updateArgs := make([]any, 0, len(updates)+len(primaryKey))
			for _, column := range columns {
				if containsString(primaryKey, column) {
					continue
				}
				updateArgs = append(updateArgs, payload[column])
			}
			updateArgs = append(updateArgs, keyArgs...)
			if _, err := tx.ExecContext(ctx, updateQuery, updateArgs...); err != nil {
				return fmt.Errorf("update replicated row in %q: %w", table, err)
			}
		}
		var exists int
		err := tx.QueryRowContext(ctx, existsQuery, keyArgs...).Scan(&exists)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check replicated row in %q: %w", table, err)
		}
		if _, err := tx.ExecContext(ctx, insertQuery, args...); err != nil {
			return fmt.Errorf("insert replicated row into %q: %w", table, err)
		}
		return nil
	}
	conflictColumns := make([]string, len(primaryKey))
	for index, column := range primaryKey {
		conflictColumns[index] = quoteIdentifier(store, column)
	}
	conflictAction := `DO NOTHING`
	if len(updates) > 0 {
		conflictAction = `DO UPDATE SET ` + strings.Join(updates, ", ")
	}
	query := `INSERT INTO ` + quoteIdentifier(store, physicalTableName(store, kind, table)) + ` (` + strings.Join(quotedColumns, ", ") + `) VALUES (` + strings.Join(placeholders, ", ") + `) ON CONFLICT (` + strings.Join(conflictColumns, ", ") + `) ` + conflictAction
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert replicated row into %q: %w", table, err)
	}
	return nil
}

func primaryKeyPredicate(store *database.Store, primaryKey []string, values map[string]any) (string, []any) {
	parts := make([]string, len(primaryKey))
	args := make([]any, len(primaryKey))
	for index, column := range primaryKey {
		parts[index] = quoteIdentifier(store, column) + " = ?"
		args[index] = values[column]
	}
	return strings.Join(parts, " AND "), args
}

func physicalTableName(store *database.Store, kind DatabaseKind, table string) string {
	if store.IsSQLite() {
		return table
	}
	if kind == UsersDatabase {
		return "usr_" + table
	}
	return "srv_" + table
}

func quoteIdentifier(store *database.Store, identifier string) string {
	return quoteIdentifierForDialect(store.Dialect(), identifier)
}

func quoteIdentifierForDialect(dialect, identifier string) string {
	if !validSQLIdentifier.MatchString(identifier) {
		return ""
	}
	if dialect := strings.ToLower(dialect); dialect == "mysql" || dialect == "mariadb" {
		return "`" + identifier + "`"
	}
	if strings.EqualFold(dialect, "mssql") {
		return "[" + identifier + "]"
	}
	return `"` + identifier + `"`
}

func mysqlUpsertQueries(dialect, table string, columns, primaryKey []string) (string, string, string) {
	quotedColumns := make([]string, len(columns))
	placeholders := make([]string, len(columns))
	setParts := make([]string, 0, len(columns)-len(primaryKey))
	keyParts := make([]string, len(primaryKey))
	for index, column := range columns {
		quotedColumns[index] = quoteIdentifierForDialect(dialect, column)
		placeholders[index] = "?"
		if !containsString(primaryKey, column) {
			setParts = append(setParts, quotedColumns[index]+" = ?")
		}
	}
	for index, column := range primaryKey {
		keyParts[index] = quoteIdentifierForDialect(dialect, column) + " = ?"
	}
	tableName := quoteIdentifierForDialect(dialect, table)
	update := ""
	if len(setParts) > 0 {
		update = `UPDATE ` + tableName + ` SET ` + strings.Join(setParts, ", ") + ` WHERE ` + strings.Join(keyParts, " AND ")
	}
	exists := `SELECT 1 FROM ` + tableName + ` WHERE ` + strings.Join(keyParts, " AND ")
	insert := `INSERT INTO ` + tableName + ` (` + strings.Join(quotedColumns, ", ") + `) VALUES (` + strings.Join(placeholders, ", ") + `)`
	return update, exists, insert
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
