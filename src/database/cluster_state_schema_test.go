package database

import (
	"path/filepath"
	"testing"
)

func TestServerClusterStateUsesCompositeKeyAndGlobalNode(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}

	rows, err := store.DB().Query(`PRAGMA table_info(cluster_state)`)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := rows.Close(); err != nil {
			t.Errorf("close cluster state schema rows: %v", err)
		}
	})
	columns := make(map[string]struct {
		notNull      int
		defaultValue any
		primaryKey   int
	})
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		columns[name] = struct {
			notNull      int
			defaultValue any
			primaryKey   int
		}{notNull: notNull, defaultValue: defaultValue, primaryKey: primaryKey}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if columns["key"].primaryKey != 1 || columns["node_id"].primaryKey != 2 {
		t.Fatalf("cluster state primary key order = %d/%d, want 1/2", columns["key"].primaryKey, columns["node_id"].primaryKey)
	}
	if columns["node_id"].notNull != 1 || columns["node_id"].defaultValue != "''" {
		t.Fatalf("global node column = %#v, want NOT NULL DEFAULT empty string", columns["node_id"])
	}
	if columns["value"].notNull != 1 {
		t.Fatalf("cluster state value column = %#v, want NOT NULL", columns["value"])
	}
}

func TestMigrateLegacyClusterStatePreservesRowsAndSource(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	if _, err := store.DB().Exec(`CREATE TABLE server_cluster_state (key TEXT PRIMARY KEY, value TEXT, updated_at TEXT);
		INSERT INTO server_cluster_state (key, value, updated_at) VALUES ('cluster.name', '"legacy"', '2025-01-02T03:04:05Z');`); err != nil {
		t.Fatalf("create legacy cluster state: %v", err)
	}
	if err := migrateLegacyClusterState(store.DB()); err != nil {
		t.Fatalf("migrate legacy cluster state: %v", err)
	}
	var value, updatedAt string
	if err := store.DB().QueryRow(`SELECT value, updated_at FROM cluster_state WHERE key = ? AND node_id = ''`, "cluster.name").Scan(&value, &updatedAt); err != nil {
		t.Fatalf("read migrated global state: %v", err)
	}
	if value != `"legacy"` || updatedAt != "2025-01-02T03:04:05Z" {
		t.Fatalf("migrated state = %q at %q, want legacy value and timestamp", value, updatedAt)
	}
	if err := migrateLegacyClusterState(store.DB()); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	var currentCount, legacyCount int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM cluster_state WHERE key = 'cluster.name' AND node_id = ''`).Scan(&currentCount); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM server_cluster_state WHERE key = 'cluster.name'`).Scan(&legacyCount); err != nil {
		t.Fatal(err)
	}
	if currentCount != 1 || legacyCount != 1 {
		t.Fatalf("row counts current=%d legacy=%d, want 1 and retained 1", currentCount, legacyCount)
	}
}
