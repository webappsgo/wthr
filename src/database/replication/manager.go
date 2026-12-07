// Package replication provides the transactional outbox and conflict-aware
// consumer used by Mixed Mode database synchronization.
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
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

// DatabaseKind identifies the schema namespace for remote database tables.
// Local SQLite files use unprefixed table names.
type DatabaseKind string

const (
	ServerDatabase DatabaseKind = "server"
	UsersDatabase  DatabaseKind = "users"
)

// Event is a stable, typed database change. Payload is a JSON row snapshot or
// tombstone supplied by the application-specific writer/consumer callback.
type Event = service.DatabaseChangeEvent

// ApplyFunc applies one winning remote event inside the target database
// transaction. It must perform database work only; the manager owns commit,
// version state, deduplication, and acknowledgement.
type ApplyFunc func(context.Context, *sql.Tx, Event) error

// Manager coordinates transactional outbox writes and durable Stream delivery.
type Manager struct {
	store         *database.Store
	cache         *service.CacheManager
	nodeID        string
	stream        string
	prefix        string
	sequenceTable string
	kind          DatabaseKind
	applyMu       sync.Mutex
}

// NewManager creates a replication manager for one server or users database.
func NewManager(store *database.Store, cache *service.CacheManager, nodeID, stream string, kind DatabaseKind) (*Manager, error) {
	if store == nil {
		return nil, errors.New("replication database is unavailable")
	}
	if cache == nil {
		return nil, errors.New("replication cache is unavailable")
	}
	if !validName(nodeID) || !validName(stream) {
		return nil, errors.New("replication node and stream names are required and must be valid")
	}
	if kind != ServerDatabase && kind != UsersDatabase {
		return nil, fmt.Errorf("unsupported replication database kind %q", kind)
	}
	manager := &Manager{store: store, cache: cache, nodeID: nodeID, stream: stream, kind: kind}
	if !store.IsSQLite() {
		switch kind {
		case ServerDatabase:
			manager.prefix = "srv_"
		case UsersDatabase:
			manager.prefix = "usr_"
		default:
			return nil, fmt.Errorf("unsupported remote replication database kind %q", kind)
		}
	}
	manager.sequenceTable = manager.table("replication_sequence")
	if !store.IsSQLite() && kind == UsersDatabase {
		manager.sequenceTable = "srv_replication_sequence"
	}
	if err := ensureReplicationSequence(context.Background(), store.DB(), strings.ToLower(store.Dialect()), manager.sequenceTable); err != nil {
		return nil, fmt.Errorf("initialize replication sequence: %w", err)
	}
	return manager, nil
}

// NewEvent constructs a stable event ID before entering the retryable database
// transaction. Keep and reuse the returned event if the caller retries.
func NewEvent(originNode, table, operation, primaryKey string, payload json.RawMessage) (Event, error) {
	event := Event{
		EventID:    uuid.NewString(),
		OriginNode: originNode,
		Table:      table,
		Operation:  strings.ToLower(strings.TrimSpace(operation)),
		PrimaryKey: primaryKey,
		OccurredAt: time.Now().UTC(),
		Payload:    append(json.RawMessage(nil), payload...),
	}
	if err := validateEvent(event); err != nil {
		return Event{}, err
	}
	return event, nil
}

// RecordLocalChange applies a local mutation and records its outbox event and
// current row version in the same SQL transaction.
func (m *Manager) RecordLocalChange(ctx context.Context, event Event, mutate func(context.Context, *sql.Tx) error) error {
	if m == nil || m.store == nil {
		return errors.New("replication manager is unavailable")
	}
	if mutate == nil {
		return errors.New("local replication mutation is required")
	}
	ctx = contextOrBackground(ctx)
	if err := validateEvent(event); err != nil {
		return err
	}
	if event.OriginNode != m.nodeID {
		return errors.New("local replication event origin does not match this node")
	}
	event.Database = string(m.kind)
	event = normalizeEvent(event)
	return database.WithTransaction(ctx, m.store, func(tx *sql.Tx) error {
		sequence, err := nextCommitSequence(ctx, tx, m.store.Dialect(), m.sequenceTable)
		if err != nil {
			return err
		}
		event.CommitSequence = sequence
		if err := mutate(ctx, tx); err != nil {
			return err
		}
		if err := saveVersion(ctx, tx, m, event); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO `+m.table("replication_outbox")+` (event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			event.EventID, event.CommitSequence, event.Database, event.OriginNode, event.Table, event.Operation, event.PrimaryKey,
			event.OccurredAt.Format(time.RFC3339Nano), string(event.Payload))
		if err != nil {
			return fmt.Errorf("write replication outbox event: %w", err)
		}
		return nil
	})
}

// PublishPending sends unpublished outbox events to the durable stream. The
// event ID is preserved across retries; duplicate deliveries are deduplicated
// by each receiving database before mutation.
func (m *Manager) PublishPending(ctx context.Context, limit int) (int, error) {
	if m == nil || m.store == nil || m.cache == nil {
		return 0, errors.New("replication manager is unavailable")
	}
	ctx = contextOrBackground(ctx)
	limit = boundedLimit(limit)
	order := `primary_commit_seq`
	query := `SELECT event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload FROM ` + m.table("replication_outbox") + ` WHERE published_at IS NULL ORDER BY ` + order + ` LIMIT ?`
	if strings.EqualFold(m.store.Dialect(), "mssql") {
		query = `SELECT TOP (?) event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload FROM ` + m.table("replication_outbox") + ` WHERE published_at IS NULL ORDER BY ` + order
	}
	rows, err := database.QueryContext(ctx, m.store, database.TimeoutSimpleSelect, query, limit)
	if err != nil {
		return 0, fmt.Errorf("read replication outbox: %w", err)
	}
	var events []Event
	for rows.Next() {
		var event Event
		var occurredAt, payload string
		if err := rows.Scan(&event.EventID, &event.CommitSequence, &event.Database, &event.OriginNode, &event.Table, &event.Operation, &event.PrimaryKey, &occurredAt, &payload); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("scan replication outbox event: %w", err)
		}
		event.OccurredAt, err = time.Parse(time.RFC3339Nano, occurredAt)
		if err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("parse replication outbox timestamp: %w", err)
		}
		event.Payload = json.RawMessage(payload)
		events = append(events, event)
		if len(events) == limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("iterate replication outbox: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("close replication outbox: %w", err)
	}
	published := 0
	for _, event := range events {
		if _, err := m.cache.PublishDatabaseChange(ctx, m.stream, event); err != nil {
			return published, err
		}
		if err := database.WithTransaction(ctx, m.store, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE `+m.table("replication_outbox")+` SET published_at = ? WHERE event_id = ? AND published_at IS NULL`, time.Now().UTC(), event.EventID)
			if err != nil {
				return fmt.Errorf("mark replication event published: %w", err)
			}
			return nil
		}); err != nil {
			return published, err
		}
		published++
	}
	return published, nil
}

func (m *Manager) NextPendingSequence(ctx context.Context) (int64, bool, error) {
	if m == nil || m.store == nil {
		return 0, false, errors.New("replication database is unavailable")
	}
	query := `SELECT primary_commit_seq FROM ` + m.table("replication_outbox") + ` WHERE published_at IS NULL ORDER BY primary_commit_seq LIMIT 1`
	if strings.EqualFold(m.store.Dialect(), "mssql") {
		query = `SELECT TOP (1) primary_commit_seq FROM ` + m.table("replication_outbox") + ` WHERE published_at IS NULL ORDER BY primary_commit_seq`
	}
	var sequence int64
	err := database.QueryRowContext(contextOrBackground(ctx), m.store, database.TimeoutSimpleSelect, query).Scan(&sequence)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("read next replication commit sequence: %w", err)
	}
	if sequence <= 0 {
		return 0, false, errors.New("pending replication outbox event has no primary commit sequence")
	}
	return sequence, true, nil
}

func (m *Manager) CurrentCommitSequence(ctx context.Context) (int64, error) {
	if m == nil || m.store == nil {
		return 0, errors.New("replication database is unavailable")
	}
	var sequence int64
	if err := database.QueryRowContext(contextOrBackground(ctx), m.store, database.TimeoutSimpleSelect,
		`SELECT last_value FROM `+m.sequenceTable+` WHERE id = 1`).Scan(&sequence); err != nil {
		return 0, fmt.Errorf("read primary commit sequence: %w", err)
	}
	return sequence, nil
}

func (m *Manager) SetReplicaCommitSequence(ctx context.Context, sequence int64) error {
	if m == nil || m.store == nil || m.kind != ServerDatabase || sequence < 0 {
		return errors.New("valid server replication database and nonnegative sequence are required")
	}
	return database.WithTransaction(contextOrBackground(ctx), m.store, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE `+m.sequenceTable+` SET last_value = ? WHERE id = 1`, sequence)
		if err != nil {
			return fmt.Errorf("save replica commit sequence: %w", err)
		}
		updated, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check replica commit sequence: %w", err)
		}
		if updated != 1 {
			return errors.New("replica commit sequence row is unavailable")
		}
		return nil
	})
}

// EnsureConsumerGroup creates this database's durable group from the earliest
// retained stream entry. Each node should use a distinct group.
func (m *Manager) EnsureConsumerGroup(ctx context.Context, group string) error {
	if m == nil || m.cache == nil {
		return errors.New("replication cache is unavailable")
	}
	ctx = contextOrBackground(ctx)
	return m.cache.EnsureDatabaseChangeConsumerGroup(ctx, m.stream, group)
}

// EnsureConsumerGroupFromLatest starts a new replica at the current stream
// tail so snapshot bootstrap does not replay the stream's retained history.
func (m *Manager) EnsureConsumerGroupFromLatest(ctx context.Context, group string) error {
	if m == nil || m.cache == nil {
		return errors.New("replication cache is unavailable")
	}
	ctx = contextOrBackground(ctx)
	return m.cache.EnsureDatabaseChangeConsumerGroupFromLatest(ctx, m.stream, group)
}

// ApplyRemoteEvent applies each unique event in the durable stream's commit
// order. Event deduplication, row-version state, and tombstones commit
// atomically with the application callback.
func (m *Manager) ApplyRemoteEvent(ctx context.Context, event Event, apply ApplyFunc) error {
	if m == nil || m.store == nil {
		return errors.New("replication manager is unavailable")
	}
	ctx = contextOrBackground(ctx)
	if err := validateEvent(event); err != nil {
		return err
	}
	if apply == nil {
		return errors.New("remote replication apply callback is required")
	}
	event = normalizeEvent(event)
	m.applyMu.Lock()
	defer m.applyMu.Unlock()
	return database.WithTransaction(ctx, m.store, func(tx *sql.Tx) error {
		claimQuery := `INSERT INTO ` + m.table("replication_events") + ` (event_id, applied_at, outcome) VALUES (?, ?, 'processing') ON CONFLICT(event_id) DO NOTHING`
		if strings.EqualFold(m.store.Dialect(), "mssql") {
			claimQuery = `IF NOT EXISTS (SELECT 1 FROM ` + m.table("replication_events") + ` WHERE event_id = ?) INSERT INTO ` + m.table("replication_events") + ` (event_id, applied_at, outcome) VALUES (?, ?, 'processing')`
		}
		claimArgs := []any{event.EventID, time.Now().UTC()}
		if strings.EqualFold(m.store.Dialect(), "mssql") {
			claimArgs = []any{event.EventID, event.EventID, time.Now().UTC()}
		}
		result, err := tx.ExecContext(ctx, claimQuery, claimArgs...)
		if err != nil {
			return fmt.Errorf("claim replicated event: %w", err)
		}
		claimed, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("check replicated event claim: %w", err)
		}
		if claimed == 0 {
			return nil
		}
		outcome := "applied"
		if event.OriginNode == m.nodeID {
			outcome = "origin"
		} else {
			if err := apply(ctx, tx, event); err != nil {
				return fmt.Errorf("apply replicated %s on %s: %w", event.Operation, event.Table, err)
			}
			if err := saveVersion(ctx, tx, m, event); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE `+m.table("replication_events")+` SET outcome = ? WHERE event_id = ?`, outcome, event.EventID)
		if err != nil {
			return fmt.Errorf("finish replicated event: %w", err)
		}
		return nil
	})
}

// ConsumeOnce commits each event locally before acknowledging its stream entry.
// It retries this consumer's pending deliveries before blocking for new ones.
func (m *Manager) ConsumeOnce(ctx context.Context, group, consumer string, count int64, block time.Duration, apply ApplyFunc) (int, error) {
	if m == nil || m.cache == nil {
		return 0, errors.New("replication cache is unavailable")
	}
	ctx = contextOrBackground(ctx)
	if err := m.EnsureConsumerGroup(ctx, group); err != nil {
		return 0, err
	}
	events, err := m.cache.ReadPendingDatabaseChanges(ctx, m.stream, group, consumer, count)
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		events, err = m.cache.ReadDatabaseChanges(ctx, m.stream, group, consumer, count, block)
		if err != nil {
			return 0, err
		}
	}
	processed := 0
	for _, event := range events {
		if err := m.ApplyRemoteEvent(ctx, event, apply); err != nil {
			return processed, err
		}
		if err := m.cache.AcknowledgeDatabaseChanges(ctx, m.stream, group, event.MessageID); err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func saveVersion(ctx context.Context, tx *sql.Tx, m *Manager, event Event) error {
	var err error
	deleted := strings.EqualFold(event.Operation, "delete")
	entityHash := hashEntity(event.Table, event.PrimaryKey)
	versionTable := m.table("replication_versions")
	versionArgs := []any{entityHash, event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID, deleted}
	versionQuery := `INSERT INTO ` + versionTable + ` (entity_hash, table_name, primary_key, occurred_at, origin_node_id, event_id, deleted) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(entity_hash) DO UPDATE SET table_name = excluded.table_name, primary_key = excluded.primary_key, occurred_at = excluded.occurred_at, origin_node_id = excluded.origin_node_id, event_id = excluded.event_id, deleted = excluded.deleted`
	if strings.EqualFold(m.store.Dialect(), "mssql") {
		versionQuery = `UPDATE ` + versionTable + ` SET table_name = ?, primary_key = ?, occurred_at = ?, origin_node_id = ?, event_id = ?, deleted = ? WHERE entity_hash = ?`
		versionArgs = []any{event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID, deleted, entityHash}
		result, updateErr := tx.ExecContext(ctx, versionQuery, versionArgs...)
		if updateErr != nil {
			return fmt.Errorf("save replicated entity version: %w", updateErr)
		}
		count, countErr := result.RowsAffected()
		if countErr != nil {
			return fmt.Errorf("check replicated entity version: %w", countErr)
		}
		if count == 0 {
			_, updateErr = tx.ExecContext(ctx, `INSERT INTO `+versionTable+` (entity_hash, table_name, primary_key, occurred_at, origin_node_id, event_id, deleted) VALUES (?, ?, ?, ?, ?, ?, ?)`, entityHash, event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID, deleted)
		}
		if updateErr != nil {
			return fmt.Errorf("save replicated entity version: %w", updateErr)
		}
	} else {
		_, err := tx.ExecContext(ctx, versionQuery, versionArgs...)
		if err != nil {
			return fmt.Errorf("save replicated entity version: %w", err)
		}
	}
	if deleted {
		tombstoneQuery := `INSERT INTO ` + m.table("replication_tombstones") + ` (entity_hash, table_name, primary_key, occurred_at, origin_node_id, event_id) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(entity_hash) DO UPDATE SET table_name = excluded.table_name, primary_key = excluded.primary_key, occurred_at = excluded.occurred_at, origin_node_id = excluded.origin_node_id, event_id = excluded.event_id`
		tombstoneArgs := []any{entityHash, event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID}
		if strings.EqualFold(m.store.Dialect(), "mssql") {
			tombstoneQuery = `UPDATE ` + m.table("replication_tombstones") + ` SET table_name = ?, primary_key = ?, occurred_at = ?, origin_node_id = ?, event_id = ? WHERE entity_hash = ?`
			tombstoneArgs = []any{event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID, entityHash}
			result, updateErr := tx.ExecContext(ctx, tombstoneQuery, tombstoneArgs...)
			if updateErr == nil {
				var count int64
				count, updateErr = result.RowsAffected()
				if updateErr == nil && count == 0 {
					_, updateErr = tx.ExecContext(ctx, `INSERT INTO `+m.table("replication_tombstones")+` (entity_hash, table_name, primary_key, occurred_at, origin_node_id, event_id) VALUES (?, ?, ?, ?, ?, ?)`, entityHash, event.Table, event.PrimaryKey, event.OccurredAt.Format(time.RFC3339Nano), event.OriginNode, event.EventID)
				}
			}
			err = updateErr
		} else {
			_, err = tx.ExecContext(ctx, tombstoneQuery, tombstoneArgs...)
		}
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM `+m.table("replication_tombstones")+` WHERE entity_hash = ?`, entityHash)
	}
	if err != nil {
		return fmt.Errorf("save replicated tombstone: %w", err)
	}
	return nil
}

func validateEvent(event Event) error {
	if !validName(event.EventID) || !validName(event.OriginNode) || !validName(event.Table) {
		return errors.New("replication event ID, origin node, and table must be valid names")
	}
	if strings.TrimSpace(event.PrimaryKey) == "" || len(event.PrimaryKey) > 4096 || strings.ContainsRune(event.PrimaryKey, '\x00') {
		return errors.New("replication event primary key is invalid")
	}
	switch strings.ToLower(strings.TrimSpace(event.Operation)) {
	case "insert", "update", "delete":
	default:
		return fmt.Errorf("unsupported replication operation %q", event.Operation)
	}
	if event.OccurredAt.IsZero() {
		return errors.New("replication event timestamp is required")
	}
	if len(event.Payload) == 0 || len(event.Payload) > 8<<20 || !json.Valid(event.Payload) {
		return errors.New("replication event payload must be valid JSON no larger than 8 MiB")
	}
	return nil
}

func normalizeEvent(event Event) Event {
	event.Operation = strings.ToLower(strings.TrimSpace(event.Operation))
	event.OccurredAt = event.OccurredAt.UTC()
	event.Payload = append(json.RawMessage(nil), event.Payload...)
	return event
}

func validName(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && !strings.ContainsRune("._:-", char) {
			return false
		}
	}
	return true
}

func boundedLimit(value int) int {
	if value <= 0 {
		return 100
	}
	if value > 1000 {
		return 1000
	}
	return value
}

func hashEntity(table, primaryKey string) string {
	digest := sha256.Sum256([]byte(table + "\x00" + primaryKey))
	return hex.EncodeToString(digest[:])
}

func (m *Manager) table(name string) string { return m.prefix + name }

func nextCommitSequence(ctx context.Context, tx *sql.Tx, dialect, table string) (int64, error) {
	query := `UPDATE "` + table + `" SET last_value = last_value + 1 WHERE id = 1 RETURNING last_value`
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case "sqlite":
	case "postgres", "postgresql", "pgsql":
	case "mysql", "mariadb":
		if _, err := tx.ExecContext(ctx, "UPDATE `"+table+"` SET last_value = LAST_INSERT_ID(last_value + 1) WHERE id = 1"); err != nil {
			return 0, fmt.Errorf("increment primary commit sequence: %w", err)
		}
		var sequence int64
		if err := tx.QueryRowContext(ctx, `SELECT LAST_INSERT_ID()`).Scan(&sequence); err != nil {
			return 0, fmt.Errorf("read primary commit sequence: %w", err)
		}
		return sequence, nil
	case "mssql", "sqlserver":
		query = `UPDATE [PLACEHOLDER] SET last_value = last_value + 1 OUTPUT INSERTED.last_value WHERE id = 1`
		query = strings.Replace(query, "[PLACEHOLDER]", "["+table+"]", 1)
	default:
		return 0, fmt.Errorf("replication sequence does not support database dialect %q", dialect)
	}
	var sequence int64
	if err := tx.QueryRowContext(ctx, query).Scan(&sequence); err != nil {
		return 0, fmt.Errorf("allocate primary commit sequence: %w", err)
	}
	return sequence, nil
}

func contextOrBackground(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}
