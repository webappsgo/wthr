package replication

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

// BootstrapSnapshot copies the primary's consistent application-table snapshot
// into an empty replica. Its durable target marker is set to complete only
// after every row has been applied. Row event IDs are deterministic for the
// source, replica, schema, table and primary key, so a restart safely resumes
// after partial application.
func BootstrapSnapshot(ctx context.Context, source *database.Store, target *Manager, kind DatabaseKind, sourceID, replicaID string, apply ApplyFunc) error {
	return bootstrapSnapshot(ctx, source, target, kind, sourceID, replicaID, apply, false)
}

func RefreshSnapshot(ctx context.Context, source *database.Store, target *Manager, kind DatabaseKind, sourceID, replicaID string, apply ApplyFunc) error {
	return bootstrapSnapshot(ctx, source, target, kind, sourceID, replicaID, apply, true)
}

func bootstrapSnapshot(ctx context.Context, source *database.Store, target *Manager, kind DatabaseKind, sourceID, replicaID string, apply ApplyFunc, refresh bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if source == nil || source.DB() == nil || target == nil || target.store == nil {
		return errors.New("snapshot source and replica are required")
	}
	if source == target.store || source.DB() == target.store.DB() {
		return errors.New("snapshot source and replica must be different databases")
	}
	if kind != ServerDatabase && kind != UsersDatabase {
		return fmt.Errorf("unsupported snapshot database kind %q", kind)
	}
	if strings.TrimSpace(sourceID) == "" || strings.TrimSpace(replicaID) == "" {
		return errors.New("snapshot source and replica identities are required")
	}
	if apply == nil {
		return errors.New("snapshot apply callback is required")
	}
	markerID := snapshotMarkerID(sourceID, replicaID, kind)
	marker, err := snapshotMarker(ctx, target, markerID)
	if err != nil {
		return err
	}
	if marker == "complete" && !refresh {
		return nil
	}
	if refresh {
		if err := setSnapshotMarker(ctx, target, markerID, "snapshot"); err != nil {
			return err
		}
		if err := clearSnapshotApplicationRows(ctx, target, kind, markerID); err != nil {
			return err
		}
	}
	if marker == "" {
		hasData, err := replicaHasApplicationData(ctx, target.store, kind)
		if err != nil {
			return err
		}
		if hasData {
			return errors.New("snapshot replica contains application data but has no completed bootstrap marker")
		}
		if err := setSnapshotMarker(ctx, target, markerID, "snapshot"); err != nil {
			return err
		}
	}

	schema := database.ServerSchema
	if kind == UsersDatabase {
		schema = database.UsersSchema
	}
	tables := schemaTableNames(schema)
	if len(tables) == 0 {
		return errors.New("snapshot schema contains no application tables")
	}
	tx, snapshotAt, err := beginConsistentSnapshot(ctx, source)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	for _, tableName := range tables {
		if strings.HasPrefix(strings.ToLower(tableName), "replication_") {
			continue
		}
		table, err := inspectSourceSnapshotTable(ctx, source, kind, tableName)
		if err != nil {
			return fmt.Errorf("inspect snapshot table %s: %w", tableName, err)
		}
		if len(table.primaryKey) == 0 || len(table.columns) == 0 {
			return fmt.Errorf("snapshot table %s has no columns or primary key", tableName)
		}
		if err := copySnapshotTable(ctx, tx, source, target, kind, table, markerID, snapshotAt, apply); err != nil {
			return fmt.Errorf("copy snapshot table %s: %w", tableName, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("finish consistent primary snapshot: %w", err)
	}
	committed = true
	if err := setSnapshotMarker(ctx, target, markerID, "complete"); err != nil {
		return fmt.Errorf("mark replica snapshot complete: %w", err)
	}
	return nil
}

func clearSnapshotApplicationRows(ctx context.Context, target *Manager, kind DatabaseKind, markerID string) error {
	schema := database.ServerSchema
	if kind == UsersDatabase {
		schema = database.UsersSchema
	}
	tables := schemaTableNames(schema)
	return database.WithTransaction(ctx, target.store, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM `+target.table("replication_events")+` WHERE event_id LIKE 'snapshot:%' AND event_id <> ?`, markerID); err != nil {
			return fmt.Errorf("clear prior snapshot event markers: %w", err)
		}
		for index := len(tables) - 1; index >= 0; index-- {
			name := tables[index]
			if strings.HasPrefix(strings.ToLower(name), "replication_") {
				continue
			}
			physical := name
			if !target.store.IsSQLite() {
				prefix := "srv_"
				if kind == UsersDatabase {
					prefix = "usr_"
				}
				physical = prefix + name
			}
			if !sqlIdentifier.MatchString(physical) {
				return errors.New("snapshot table identifier is invalid")
			}
			query := `DELETE FROM "` + physical + `"`
			switch strings.ToLower(target.store.Dialect()) {
			case "mysql", "mariadb":
				query = "DELETE FROM `" + physical + "`"
			case "mssql", "sqlserver":
				query = "DELETE FROM [" + physical + "]"
			}
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return fmt.Errorf("clear replica snapshot table %s: %w", name, err)
			}
		}
		return nil
	})
}

func snapshotMarkerID(sourceID, replicaID string, kind DatabaseKind) string {
	digest := sha256.Sum256([]byte(string(kind) + "\x00" + sourceID + "\x00" + replicaID))
	return "snapshot:" + hex.EncodeToString(digest[:])
}

func snapshotMarker(ctx context.Context, manager *Manager, eventID string) (string, error) {
	var outcome string
	err := database.QueryRowContext(ctx, manager.store, database.TimeoutSimpleSelect,
		`SELECT outcome FROM `+manager.table("replication_events")+` WHERE event_id = ?`, eventID).Scan(&outcome)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read replica snapshot marker: %w", err)
	}
	if outcome != "snapshot" && outcome != "complete" {
		return "", errors.New("replica snapshot marker has an invalid state")
	}
	return outcome, nil
}

func setSnapshotMarker(ctx context.Context, manager *Manager, eventID, outcome string) error {
	if outcome != "snapshot" && outcome != "complete" {
		return errors.New("invalid replica snapshot state")
	}
	return database.WithTransaction(ctx, manager.store, func(tx *sql.Tx) error {
		if outcome == "snapshot" {
			updated, err := tx.ExecContext(ctx, `UPDATE `+manager.table("replication_events")+` SET applied_at = ?, outcome = ? WHERE event_id = ?`, time.Now().UTC(), outcome, eventID)
			if err != nil {
				return fmt.Errorf("reset replica snapshot marker: %w", err)
			}
			count, err := updated.RowsAffected()
			if err != nil {
				return fmt.Errorf("check replica snapshot marker reset: %w", err)
			}
			if count != 0 {
				return nil
			}
			query := `INSERT OR IGNORE INTO ` + manager.table("replication_events") + ` (event_id, applied_at, outcome) VALUES (?, ?, ?)`
			args := []any{eventID, time.Now().UTC(), outcome}
			if strings.EqualFold(manager.store.Dialect(), "mssql") {
				query = `IF NOT EXISTS (SELECT 1 FROM ` + manager.table("replication_events") + ` WHERE event_id = ?) INSERT INTO ` + manager.table("replication_events") + ` (event_id, applied_at, outcome) VALUES (?, ?, ?)`
				args = []any{eventID, eventID, time.Now().UTC(), outcome}
			}
			_, err = tx.ExecContext(ctx, query, args...)
			if err != nil {
				return fmt.Errorf("start replica snapshot marker: %w", err)
			}
			return nil
		}
		result, err := tx.ExecContext(ctx, `UPDATE `+manager.table("replication_events")+` SET applied_at = ?, outcome = ? WHERE event_id = ? AND outcome = 'snapshot'`, time.Now().UTC(), outcome, eventID)
		if err != nil {
			return fmt.Errorf("complete replica snapshot marker: %w", err)
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check replica snapshot marker: %w", err)
		}
		if updated == 0 {
			var current string
			if err := tx.QueryRowContext(ctx, `SELECT outcome FROM `+manager.table("replication_events")+` WHERE event_id = ?`, eventID).Scan(&current); err != nil {
				return fmt.Errorf("read replica snapshot completion state: %w", err)
			}
			if current != "complete" {
				return errors.New("replica snapshot marker was not pending")
			}
		}
		return nil
	})
}

func replicaHasApplicationData(ctx context.Context, store *database.Store, kind DatabaseKind) (bool, error) {
	schema := database.ServerSchema
	if kind == UsersDatabase {
		schema = database.UsersSchema
	}
	for _, table := range schemaTableNames(schema) {
		if strings.HasPrefix(strings.ToLower(table), "replication_") {
			continue
		}
		physical := table
		if !store.IsSQLite() {
			prefix := "srv_"
			if kind == UsersDatabase {
				prefix = "usr_"
			}
			physical = prefix + table
		}
		if !sqlIdentifier.MatchString(physical) {
			return false, errors.New("snapshot table identifier is invalid")
		}
		var found int
		query := `SELECT 1 FROM "` + physical + `" LIMIT 1`
		if dialect := strings.ToLower(store.Dialect()); dialect == "mysql" || dialect == "mariadb" {
			query = "SELECT 1 FROM `" + physical + "` LIMIT 1"
		} else if strings.EqualFold(store.Dialect(), "mssql") {
			query = "SELECT TOP 1 1 FROM [" + physical + "]"
		}
		err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect, query).Scan(&found)
		if err == nil {
			return true, nil
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		return false, fmt.Errorf("check whether replica table %s is empty: %w", table, err)
	}
	return false, nil
}

func beginConsistentSnapshot(ctx context.Context, source *database.Store) (*sql.Tx, time.Time, error) {
	var options *sql.TxOptions
	if !source.IsSQLite() {
		options = &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
		if dialect := strings.ToLower(source.Dialect()); dialect == "postgres" || dialect == "postgresql" || dialect == "pgsql" || dialect == "mysql" || dialect == "mariadb" {
			options.ReadOnly = true
		}
	}
	tx, err := source.DB().BeginTx(ctx, options)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("begin consistent primary snapshot: %w", err)
	}
	var raw any
	query := `SELECT strftime('%Y-%m-%dT%H:%M:%fZ','now')`
	switch strings.ToLower(source.Dialect()) {
	case "postgres", "postgresql", "pgsql":
		query = `SELECT transaction_timestamp()`
	case "mysql", "mariadb":
		query = `SELECT DATE_FORMAT(UTC_TIMESTAMP(6), '%Y-%m-%dT%H:%i:%s.%fZ')`
	case "mssql":
		query = `SELECT CONVERT(varchar(33), SYSUTCDATETIME(), 127)`
	case "sqlite":
	default:
		_ = tx.Rollback()
		return nil, time.Time{}, fmt.Errorf("snapshot source database dialect %q is unsupported", source.Dialect())
	}
	if err := tx.QueryRowContext(ctx, query).Scan(&raw); err != nil {
		_ = tx.Rollback()
		return nil, time.Time{}, fmt.Errorf("read primary snapshot timestamp: %w", err)
	}
	snapshotAt, err := parseSnapshotTime(raw)
	if err != nil {
		_ = tx.Rollback()
		return nil, time.Time{}, err
	}
	// Leave the snapshot baseline just before writes that commit after the
	// repeatable-read view was established. This keeps post-snapshot trigger
	// events newer even when SQLite's clock has only millisecond precision.
	return tx, snapshotAt.Add(-time.Millisecond), nil
}

func parseSnapshotTime(value any) (time.Time, error) {
	if timestamp, ok := value.(time.Time); ok {
		return timestamp.UTC(), nil
	}
	text, ok := value.(string)
	if !ok {
		if bytes, isBytes := value.([]byte); isBytes {
			text = string(bytes)
		} else {
			return time.Time{}, errors.New("primary snapshot timestamp has an unsupported type")
		}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999Z", "2006-01-02 15:04:05.999999", "2006-01-02 15:04:05.999"} {
		if timestamp, err := time.Parse(layout, text); err == nil {
			return timestamp.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("primary snapshot timestamp is invalid (type %T, value %q)", value, text)
}

func inspectSourceSnapshotTable(ctx context.Context, source *database.Store, kind DatabaseKind, logical string) (replicatedTable, error) {
	physical := logical
	if !source.IsSQLite() {
		prefix := "srv_"
		if kind == UsersDatabase {
			prefix = "usr_"
		}
		physical = prefix + logical
	}
	return inspectReplicatedTable(ctx, source.DB(), strings.ToLower(source.Dialect()), logical, physical)
}

func copySnapshotTable(ctx context.Context, sourceTx *sql.Tx, source *database.Store, target *Manager, kind DatabaseKind, table replicatedTable, markerID string, snapshotAt time.Time, apply ApplyFunc) (retErr error) {
	quotedColumns := make([]string, len(table.columns))
	for index, column := range table.columns {
		if !sqlIdentifier.MatchString(column) {
			return errors.New("snapshot column identifier is invalid")
		}
		quotedColumns[index] = quoteSnapshotIdentifier(source.Dialect(), column)
	}
	query := `SELECT ` + strings.Join(quotedColumns, ", ") + ` FROM ` + quoteSnapshotIdentifier(source.Dialect(), table.physical)
	rows, err := sourceTx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close primary snapshot rows: %w", closeErr))
		}
	}()
	for rows.Next() {
		values := make([]any, len(table.columns))
		scan := make([]any, len(table.columns))
		for index := range scan {
			scan[index] = &values[index]
		}
		if err := rows.Scan(scan...); err != nil {
			return fmt.Errorf("read snapshot row: %w", err)
		}
		row := make(map[string]any, len(table.columns))
		for index, column := range table.columns {
			row[column] = snapshotJSONValue(values[index], table.binaryColumns[column])
		}
		primaryKey := make(map[string]any, len(table.primaryKey))
		for _, column := range table.primaryKey {
			value, exists := row[column]
			if !exists || value == nil {
				return fmt.Errorf("snapshot row has a null primary key column %q", column)
			}
			primaryKey[column] = value
		}
		keyJSON, err := json.Marshal(primaryKey)
		if err != nil {
			return fmt.Errorf("encode snapshot primary key: %w", err)
		}
		payload, err := json.Marshal(row)
		if err != nil {
			return fmt.Errorf("encode snapshot row: %w", err)
		}
		event := Event{
			EventID:    snapshotRowEventID(markerID, table.logical, keyJSON),
			OriginNode: replicationOrigin,
			Table:      table.logical,
			Operation:  "insert",
			PrimaryKey: string(keyJSON),
			OccurredAt: snapshotAt,
			Payload:    payload,
		}
		if err := validateEvent(event); err != nil {
			return fmt.Errorf("validate snapshot row event: %w", err)
		}
		if err := target.ApplyRemoteEvent(ctx, event, func(ctx context.Context, tx *sql.Tx, event Event) error {
			return apply(ctx, tx, event)
		}); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate primary snapshot rows: %w", err)
	}
	return nil
}

func snapshotJSONValue(value any, binary bool) any {
	bytes, ok := value.([]byte)
	if !ok {
		return value
	}
	if binary {
		return "hex:" + hex.EncodeToString(bytes)
	}
	return string(bytes)
}

func snapshotRowEventID(markerID, table string, primaryKey []byte) string {
	digest := sha256.Sum256(append(append([]byte(markerID+"\x00"+table+"\x00"), primaryKey...), byte(0)))
	return "snapshot:" + hex.EncodeToString(digest[:])
}

func quoteSnapshotIdentifier(dialect, identifier string) string {
	if !sqlIdentifier.MatchString(identifier) {
		return ""
	}
	if strings.EqualFold(dialect, "mysql") || strings.EqualFold(dialect, "mariadb") {
		return "`" + identifier + "`"
	}
	if strings.EqualFold(dialect, "mssql") {
		return "[" + identifier + "]"
	}
	return `"` + identifier + `"`
}
