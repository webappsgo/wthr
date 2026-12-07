package replication

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

func openSnapshotStore(t *testing.T, name string) *database.Store {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), name+".db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.ServerSchema); err != nil {
		t.Fatalf("create server schema: %v", err)
	}
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatalf("create users schema: %v", err)
	}
	return store
}

func openSnapshotManager(t *testing.T, store *database.Store, kind DatabaseKind) *Manager {
	t.Helper()
	manager, err := NewManager(store, service.NewCacheManager(), "replica-a", "db:changes:"+string(kind), kind)
	if err != nil {
		t.Fatal(err)
	}
	return manager
}

func TestBootstrapSnapshotCopiesRowsAndMarksComplete(t *testing.T) {
	ctx := context.Background()
	source := openSnapshotStore(t, "source")
	targetStore := openSnapshotStore(t, "target")
	if _, err := source.DB().Exec(`INSERT INTO server_nodes (node_id, hostname) VALUES (?, ?), (?, ?)`, "node-a", "alpha", "node-b", "beta"); err != nil {
		t.Fatal(err)
	}
	target := openSnapshotManager(t, targetStore, ServerDatabase)
	apply := func(ctx context.Context, tx *sql.Tx, event Event) error {
		return ApplyRowEvent(ctx, tx, targetStore, ServerDatabase, event)
	}
	if err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", apply); err != nil {
		t.Fatalf("BootstrapSnapshot: %v", err)
	}
	var rows int
	if err := targetStore.DB().QueryRow(`SELECT COUNT(*) FROM server_nodes`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("replicated row count = %d, want 2", rows)
	}
	markerID := snapshotMarkerID("primary-a", "replica-a", ServerDatabase)
	var outcome string
	if err := targetStore.DB().QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, markerID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "complete" {
		t.Fatalf("snapshot marker = %q, want complete", outcome)
	}
	if err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", apply); err != nil {
		t.Fatalf("repeat BootstrapSnapshot: %v", err)
	}
	if err := targetStore.DB().QueryRow(`SELECT COUNT(*) FROM server_nodes`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("row count after completed bootstrap retry = %d, want 2", rows)
	}
}

func TestBootstrapSnapshotResumesAfterPartialFailure(t *testing.T) {
	ctx := context.Background()
	source := openSnapshotStore(t, "source")
	targetStore := openSnapshotStore(t, "target")
	if _, err := source.DB().Exec(`INSERT INTO server_nodes (node_id, hostname) VALUES (?, ?), (?, ?)`, "node-a", "alpha", "node-b", "beta"); err != nil {
		t.Fatal(err)
	}
	target := openSnapshotManager(t, targetStore, ServerDatabase)
	attempts := 0
	failOnce := func(ctx context.Context, tx *sql.Tx, event Event) error {
		attempts++
		if attempts == 2 {
			return errors.New("simulated interruption")
		}
		return ApplyRowEvent(ctx, tx, targetStore, ServerDatabase, event)
	}
	if err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", failOnce); err == nil {
		t.Fatal("BootstrapSnapshot succeeded after injected apply failure")
	}
	markerID := snapshotMarkerID("primary-a", "replica-a", ServerDatabase)
	var outcome string
	if err := targetStore.DB().QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, markerID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "snapshot" {
		t.Fatalf("partial snapshot marker = %q, want snapshot", outcome)
	}
	apply := func(ctx context.Context, tx *sql.Tx, event Event) error {
		return ApplyRowEvent(ctx, tx, targetStore, ServerDatabase, event)
	}
	if err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", apply); err != nil {
		t.Fatalf("resume BootstrapSnapshot: %v", err)
	}
	var rows int
	if err := targetStore.DB().QueryRow(`SELECT COUNT(*) FROM server_nodes`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("row count after resumed bootstrap = %d, want 2", rows)
	}
	if err := targetStore.DB().QueryRow(`SELECT outcome FROM replication_events WHERE event_id = ?`, markerID).Scan(&outcome); err != nil {
		t.Fatal(err)
	}
	if outcome != "complete" {
		t.Fatalf("resumed snapshot marker = %q, want complete", outcome)
	}
}

func TestBootstrapSnapshotRejectsNonemptyReplicaWithoutMarker(t *testing.T) {
	ctx := context.Background()
	source := openSnapshotStore(t, "source")
	targetStore := openSnapshotStore(t, "target")
	if _, err := targetStore.DB().Exec(`INSERT INTO server_nodes (node_id, hostname) VALUES (?, ?)`, "local-node", "local"); err != nil {
		t.Fatal(err)
	}
	target := openSnapshotManager(t, targetStore, ServerDatabase)
	err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", func(context.Context, *sql.Tx, Event) error { return nil })
	if err == nil {
		t.Fatal("BootstrapSnapshot accepted a nonempty target without a completion marker")
	}
}

func TestRefreshSnapshotReconcilesRowsDeletedSincePreviousSnapshot(t *testing.T) {
	ctx := context.Background()
	source := openSnapshotStore(t, "source")
	targetStore := openSnapshotStore(t, "target")
	if _, err := source.DB().Exec(`INSERT INTO server_nodes (node_id, hostname) VALUES (?, ?), (?, ?)`, "node-a", "alpha", "node-b", "beta"); err != nil {
		t.Fatal(err)
	}
	target := openSnapshotManager(t, targetStore, ServerDatabase)
	apply := func(ctx context.Context, tx *sql.Tx, event Event) error {
		return ApplyRowEvent(ctx, tx, targetStore, ServerDatabase, event)
	}
	if err := BootstrapSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", apply); err != nil {
		t.Fatalf("initial BootstrapSnapshot: %v", err)
	}
	if _, err := source.DB().Exec(`DELETE FROM server_nodes WHERE node_id = ?`, "node-a"); err != nil {
		t.Fatal(err)
	}
	if err := RefreshSnapshot(ctx, source, target, ServerDatabase, "primary-a", "replica-a", apply); err != nil {
		t.Fatalf("RefreshSnapshot: %v", err)
	}
	var count int
	if err := targetStore.DB().QueryRow(`SELECT COUNT(*) FROM server_nodes WHERE node_id = ?`, "node-a").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("deleted primary row remains in refreshed replica snapshot")
	}
	if err := targetStore.DB().QueryRow(`SELECT COUNT(*) FROM server_nodes WHERE node_id = ?`, "node-b").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("retained primary row count = %d, want 1", count)
	}
}

func TestParseSnapshotTimeAcceptsSQLServerUTCPrecisionWithoutZoneSuffix(t *testing.T) {
	parsed, err := parseSnapshotTime("2026-11-30T05:06:42.8112109")
	if err != nil {
		t.Fatalf("parse SQL Server UTC timestamp: %v", err)
	}
	if parsed.Location() != time.UTC || parsed.Year() != 2026 || parsed.Month() != time.November || parsed.Day() != 30 || parsed.Nanosecond() != 811210900 {
		t.Fatalf("parsed SQL Server timestamp = %s, want UTC 2026-11-30T05:06:42.8112109Z", parsed.Format(time.RFC3339Nano))
	}
}
