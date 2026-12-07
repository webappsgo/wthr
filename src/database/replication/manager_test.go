package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

func newReplicationTestManager(t *testing.T) (*Manager, *sql.DB) {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "replication.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE replicated_items (id TEXT PRIMARY KEY, value TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	manager, err := NewManager(store, service.NewCacheManager(), "node-a", "test-events", ServerDatabase)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	return manager, db
}

func TestRecordLocalChangeWritesMutationVersionAndOutboxAtomically(t *testing.T) {
	manager, db := newReplicationTestManager(t)
	ctx := context.Background()
	event, err := NewEvent("node-a", "replicated_items", "insert", "item-1", json.RawMessage(`{"id":"item-1","value":"local"}`))
	if err != nil {
		t.Fatal(err)
	}
	err = manager.RecordLocalChange(ctx, event, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO replicated_items (id, value) VALUES (?, ?)`, "item-1", "local")
		return err
	})
	if err != nil {
		t.Fatalf("RecordLocalChange: %v", err)
	}
	var value, outboxID, origin string
	if err := db.QueryRow(`SELECT value FROM replicated_items WHERE id = 'item-1'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT event_id, origin_node_id FROM replication_outbox`).Scan(&outboxID, &origin); err != nil {
		t.Fatal(err)
	}
	if value != "local" || outboxID != event.EventID || origin != "node-a" {
		t.Fatalf("mutation/outbox = %q/%q/%q", value, outboxID, origin)
	}
	var versionCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM replication_versions WHERE event_id = ?`, event.EventID).Scan(&versionCount); err != nil {
		t.Fatal(err)
	}
	if versionCount != 1 {
		t.Fatalf("version row count = %d, want 1", versionCount)
	}
	if published, err := manager.PublishPending(ctx, 10); err == nil || published != 0 {
		t.Fatalf("PublishPending without Redis = %d, %v; want an unavailable-stream error", published, err)
	}
}

func TestApplyRemoteEventUsesStreamOrderAndDeduplicates(t *testing.T) {
	manager, db := newReplicationTestManager(t)
	ctx := context.Background()
	baseTime := time.Now().UTC().Truncate(time.Second)
	apply := func(ctx context.Context, tx *sql.Tx, event Event) error {
		if event.Operation == "delete" {
			_, err := tx.ExecContext(ctx, `DELETE FROM replicated_items WHERE id = ?`, event.PrimaryKey)
			return err
		}
		var row struct {
			ID    string `json:"id"`
			Value string `json:"value"`
		}
		if err := json.Unmarshal(event.Payload, &row); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO replicated_items (id, value) VALUES (?, ?) ON CONFLICT(id) DO UPDATE SET value = excluded.value`, row.ID, row.Value)
		return err
	}
	newer, err := NewEvent("node-b", "replicated_items", "insert", "item-2", json.RawMessage(`{"id":"item-2","value":"new"}`))
	if err != nil {
		t.Fatal(err)
	}
	newer.OccurredAt = baseTime.Add(2 * time.Minute)
	if err := manager.ApplyRemoteEvent(ctx, newer, apply); err != nil {
		t.Fatalf("apply new event: %v", err)
	}
	if err := manager.ApplyRemoteEvent(ctx, newer, func(context.Context, *sql.Tx, Event) error {
		t.Fatal("duplicate event must not be applied again")
		return nil
	}); err != nil {
		t.Fatalf("deduplicate event: %v", err)
	}
	stale, err := NewEvent("node-c", "replicated_items", "update", "item-2", json.RawMessage(`{"id":"item-2","value":"stale"}`))
	if err != nil {
		t.Fatal(err)
	}
	stale.OccurredAt = baseTime.Add(time.Minute)
	if err := manager.ApplyRemoteEvent(ctx, stale, apply); err != nil {
		t.Fatalf("apply next stream event: %v", err)
	}
	var value string
	if err := db.QueryRow(`SELECT value FROM replicated_items WHERE id = 'item-2'`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "stale" {
		t.Fatalf("later stream event value = %q, want stale payload", value)
	}
	deleted, err := NewEvent("node-b", "replicated_items", "delete", "item-2", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	deleted.OccurredAt = baseTime.Add(3 * time.Minute)
	if err := manager.ApplyRemoteEvent(ctx, deleted, apply); err != nil {
		t.Fatalf("apply delete event: %v", err)
	}
	var rowCount, tombstoneCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM replicated_items WHERE id = 'item-2'`).Scan(&rowCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM replication_tombstones WHERE primary_key = 'item-2'`).Scan(&tombstoneCount); err != nil {
		t.Fatal(err)
	}
	if rowCount != 0 || tombstoneCount != 1 {
		t.Fatalf("row/tombstone counts = %d/%d, want 0/1", rowCount, tombstoneCount)
	}
}

func TestRecordLocalChangeRollsBackMutationOnInvalidEvent(t *testing.T) {
	manager, db := newReplicationTestManager(t)
	event := Event{EventID: "event-1", OriginNode: "different-node", Table: "replicated_items", Operation: "insert", PrimaryKey: "item-3", OccurredAt: time.Now().UTC(), Payload: json.RawMessage(`{"id":"item-3"}`)}
	err := manager.RecordLocalChange(context.Background(), event, func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO replicated_items (id, value) VALUES (?, ?)`, "item-3", "must-rollback")
		return err
	})
	if err == nil {
		t.Fatal("RecordLocalChange accepted a foreign origin")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM replicated_items WHERE id = 'item-3'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("mutation count after rejected event = %d, want 0", count)
	}
}

func TestNewEventRejectsInvalidEnvelope(t *testing.T) {
	tests := []struct {
		name      string
		origin    string
		table     string
		operation string
		primary   string
		payload   json.RawMessage
	}{
		{name: "invalid origin", origin: "node/a", table: "items", operation: "insert", primary: "1", payload: json.RawMessage(`{}`)},
		{name: "invalid table", origin: "node-a", table: "items users", operation: "insert", primary: "1", payload: json.RawMessage(`{}`)},
		{name: "unsupported operation", origin: "node-a", table: "items", operation: "replace", primary: "1", payload: json.RawMessage(`{}`)},
		{name: "empty primary key", origin: "node-a", table: "items", operation: "insert", payload: json.RawMessage(`{}`)},
		{name: "invalid JSON", origin: "node-a", table: "items", operation: "insert", primary: "1", payload: json.RawMessage(`{`)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewEvent(test.origin, test.table, test.operation, test.primary, test.payload); err == nil {
				t.Fatal("NewEvent accepted an invalid envelope")
			}
		})
	}
}

func TestManagerRejectsMissingDependenciesAndInvalidNames(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "validation.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close validation database: %v", err)
		}
	})
	cache := service.NewCacheManager()
	if _, err := NewManager(nil, cache, "node-a", "events", ServerDatabase); err == nil {
		t.Fatal("NewManager accepted a missing database")
	}
	if _, err := NewManager(store, nil, "node-a", "events", ServerDatabase); err == nil {
		t.Fatal("NewManager accepted a missing cache")
	}
	if _, err := NewManager(store, cache, "node/a", "events", ServerDatabase); err == nil {
		t.Fatal("NewManager accepted an invalid node name")
	}
	if _, err := NewManager(store, cache, "node-a", "", ServerDatabase); err == nil {
		t.Fatal("NewManager accepted an empty stream name")
	}
	if _, err := NewManager(store, cache, "node-a", "events", DatabaseKind("invalid")); err == nil {
		t.Fatal("NewManager accepted an unsupported remote database kind")
	}
}

func TestApplyRemoteEventIgnoresOriginAndRejectsMissingInputs(t *testing.T) {
	manager, db := newReplicationTestManager(t)
	event, err := NewEvent("node-a", "replicated_items", "insert", "own-item", json.RawMessage(`{"id":"own-item","value":"local"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.ApplyRemoteEvent(context.Background(), event, func(context.Context, *sql.Tx, Event) error {
		t.Fatal("an event returning to its origin must not be applied")
		return nil
	}); err != nil {
		t.Fatalf("ignore origin event: %v", err)
	}
	var outcome string
	if err := db.QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, event.EventID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "origin" {
		t.Fatalf("origin event outcome = %q, want origin", outcome)
	}
	if err := (*Manager)(nil).ApplyRemoteEvent(context.Background(), event, func(context.Context, *sql.Tx, Event) error { return nil }); err == nil {
		t.Fatal("ApplyRemoteEvent accepted a nil manager")
	}
	if err := manager.ApplyRemoteEvent(context.Background(), event, nil); err == nil {
		t.Fatal("ApplyRemoteEvent accepted a nil callback")
	}
}

func TestReplicationRejectsMissingCallbacksAndRollsBackFailedMutation(t *testing.T) {
	manager, db := newReplicationTestManager(t)
	ctx := context.Background()
	event, err := NewEvent("node-a", "replicated_items", "insert", "rollback-item", json.RawMessage(`{"id":"rollback-item"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := (*Manager)(nil).RecordLocalChange(ctx, event, func(context.Context, *sql.Tx) error { return nil }); err == nil {
		t.Fatal("RecordLocalChange accepted a nil manager")
	}
	if err := manager.RecordLocalChange(ctx, event, nil); err == nil {
		t.Fatal("RecordLocalChange accepted a nil mutation")
	}
	if err := manager.RecordLocalChange(ctx, event, func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO replicated_items (id, value) VALUES (?, ?)`, "rollback-item", "temporary"); err != nil {
			return err
		}
		return errors.New("fail after mutation")
	}); err == nil {
		t.Fatal("RecordLocalChange accepted a failed mutation")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM replicated_items WHERE id = 'rollback-item'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("failed mutation left %d rows, want 0", count)
	}
	if published, err := manager.PublishPending(ctx, 10); err != nil || published != 0 {
		t.Fatalf("PublishPending with empty outbox = %d, %v; want 0, nil", published, err)
	}
	if _, err := (*Manager)(nil).PublishPending(ctx, 1); err == nil {
		t.Fatal("PublishPending accepted a nil manager")
	}
	if err := (*Manager)(nil).EnsureConsumerGroup(ctx, "group-a"); err == nil {
		t.Fatal("EnsureConsumerGroup accepted a nil manager")
	}
}
