package replication

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func newTriggerTestStore(t *testing.T) *database.Store {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "trigger-outbox.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	return store
}

func TestInstallOutboxTriggersCapturesInsertUpdateDelete(t *testing.T) {
	store := newTriggerTestStore(t)
	if err := InstallOutboxTriggers(context.Background(), store, ServerDatabase); err != nil {
		t.Fatalf("InstallOutboxTriggers: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO update_check_state (id, channel, current_version, latest_version, update_available, checked_at) VALUES (?, ?, ?, ?, ?, ?)`, "server", "stable", "1.0.0", "1.0.0", false, 0); err != nil {
		t.Fatalf("insert source row: %v", err)
	}
	if _, err := store.DB().Exec(`UPDATE update_check_state SET latest_version = ?, update_available = ? WHERE id = ?`, "1.1.0", true, "server"); err != nil {
		t.Fatalf("update source row: %v", err)
	}
	if _, err := store.DB().Exec(`DELETE FROM update_check_state WHERE id = ?`, "server"); err != nil {
		t.Fatalf("delete source row: %v", err)
	}

	rows, err := store.DB().Query(`SELECT event_id, primary_commit_seq, database_name, origin_node_id, table_name, operation, primary_key, occurred_at, payload FROM replication_outbox WHERE table_name = ? ORDER BY primary_commit_seq`, "update_check_state")
	if err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	defer func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close outbox rows: %v", err)
		}
	}()
	wantOperations := []string{"insert", "update", "delete"}
	for i, want := range wantOperations {
		if !rows.Next() {
			t.Fatalf("outbox row %d missing", i)
		}
		var eventID, databaseName, origin, table, operation, primaryKey, occurredAt, payload string
		var commitSequence int64
		if err := rows.Scan(&eventID, &commitSequence, &databaseName, &origin, &table, &operation, &primaryKey, &occurredAt, &payload); err != nil {
			t.Fatalf("scan outbox row %d: %v", i, err)
		}
		if eventID == "" || commitSequence != int64(i+1) || databaseName != "server" || origin != replicationOrigin || table != "update_check_state" || operation != want || occurredAt == "" {
			t.Errorf("outbox row %d metadata = %q/%d/%q/%q/%q/%q/%q", i, eventID, commitSequence, databaseName, origin, table, operation, occurredAt)
		}
		var key, row map[string]any
		if err := json.Unmarshal([]byte(primaryKey), &key); err != nil {
			t.Fatalf("decode event primary key: %v", err)
		}
		if key["id"] != "server" {
			t.Errorf("primary key = %#v, want id=server", key)
		}
		if err := json.Unmarshal([]byte(payload), &row); err != nil {
			t.Fatalf("decode row payload: %v", err)
		}
		if row["id"] != "server" {
			t.Errorf("payload id = %#v, want server", row["id"])
		}
		if want == "delete" && row["latest_version"] != "1.1.0" {
			t.Errorf("delete payload latest_version = %#v, want last row snapshot", row["latest_version"])
		}
	}
	if rows.Next() {
		t.Fatal("unexpected extra outbox row")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestInstallOutboxTriggersRetiresUnsequencedEventsForSnapshotUpgrade(t *testing.T) {
	store := newTriggerTestStore(t)
	if _, err := store.DB().Exec(`INSERT INTO replication_outbox (event_id, origin_node_id, table_name, operation, primary_key, occurred_at, payload, primary_commit_seq, database_name) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		"legacy-event", "primary", "cluster_state", "insert", `{"key":"legacy"}`, "2026-01-01T00:00:00Z", `{"key":"legacy","value":"v"}`, "server"); err != nil {
		t.Fatal(err)
	}
	if err := InstallOutboxTriggers(context.Background(), store, ServerDatabase); err != nil {
		t.Fatalf("InstallOutboxTriggers: %v", err)
	}
	var publishedAt sql.NullString
	if err := store.DB().QueryRow(`SELECT published_at FROM replication_outbox WHERE event_id = ?`, "legacy-event").Scan(&publishedAt); err != nil {
		t.Fatal(err)
	}
	if !publishedAt.Valid {
		t.Fatal("legacy unsequenced event was left pending instead of being covered by a fresh snapshot")
	}
}

func TestOutboxTriggerWriteRollsBackWithSourceMutation(t *testing.T) {
	store := newTriggerTestStore(t)
	if err := InstallOutboxTriggers(context.Background(), store, ServerDatabase); err != nil {
		t.Fatalf("InstallOutboxTriggers: %v", err)
	}
	tx, err := store.DB().Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO update_check_state (id, channel, current_version, latest_version, update_available, checked_at) VALUES (?, ?, ?, ?, ?, ?)`, "server", "stable", "1.0.0", "1.0.0", false, 0); err != nil {
		_ = tx.Rollback()
		t.Fatalf("insert source row: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback source transaction: %v", err)
	}
	var sourceRows, outboxRows int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM update_check_state WHERE id = ?`, "server").Scan(&sourceRows); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM replication_outbox WHERE primary_key = ?`, `{"id":"server"}`).Scan(&outboxRows); err != nil {
		t.Fatal(err)
	}
	if sourceRows != 0 || outboxRows != 0 {
		t.Fatalf("source/outbox rows after rollback = %d/%d, want 0/0", sourceRows, outboxRows)
	}
}

func TestInstallOutboxTriggersRejectsInvalidInputs(t *testing.T) {
	store := newTriggerTestStore(t)
	if err := InstallOutboxTriggers(context.Background(), nil, ServerDatabase); err == nil {
		t.Fatal("InstallOutboxTriggers accepted a nil store")
	}
	if err := InstallOutboxTriggers(context.Background(), store, DatabaseKind("invalid")); err == nil {
		t.Fatal("InstallOutboxTriggers accepted an invalid database kind")
	}
	if err := installTableTriggers(context.Background(), store.DB(), "sqlite", "replication_outbox", replicatedTable{logical: "unsafe;table", physical: "unsafe;table", columns: []string{"id"}, primaryKey: []string{"id"}}); err == nil {
		t.Fatal("installTableTriggers accepted unsafe identifiers")
	}
}
