package database

import (
	"strings"
	"testing"
)

func TestServerSchemaDoesNotCreateClusterTablesInSQLite(t *testing.T) {
	db := openMemDB(t, "single-instance-cluster-schema")
	if _, err := db.Exec(ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	for _, table := range []string{"nodes", "cluster_join_tokens", "cluster_state", "cluster_nodes"} {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil {
			t.Fatalf("check table %s: %v", table, err)
		}
		if count != 0 {
			t.Errorf("single-instance SQLite created cluster table %s", table)
		}
	}
}

func TestClusterSchemaUsesCanonicalRemoteTableNames(t *testing.T) {
	for _, table := range []string{"nodes", "cluster_join_tokens", "cluster_state"} {
		if !strings.Contains(ClusterSchema, "CREATE TABLE IF NOT EXISTS "+table+" (") {
			t.Errorf("ClusterSchema does not declare logical table %s", table)
		}
		got := remoteTableNameForPrefix(table, "srv_")
		if got != "srv_"+table {
			t.Errorf("remote table name for %s = %q, want %q", table, got, "srv_"+table)
		}
	}
	if got := remoteTableNameForPrefix("cluster_state", "usr_"); got != "cluster_state" {
		t.Errorf("user-scoped cluster table name = %q, want unchanged", got)
	}

	for _, table := range []string{"srv_nodes", "srv_cluster_join_tokens", "srv_cluster_state"} {
		if got := rewriteRemoteTableNamesForPrefix(ClusterSchema, "srv_"); !strings.Contains(got, "CREATE TABLE IF NOT EXISTS "+table+" (") {
			t.Errorf("rewritten cluster schema does not declare %s: %s", table, got)
		}
	}
}

func TestRemoteClusterStateUsesCompositeKeyAndGlobalNode(t *testing.T) {
	db := openMemDB(t, "remote-cluster-state-schema")
	if _, err := db.Exec(rewriteRemoteTableNamesForPrefix(ClusterSchema, "srv_")); err != nil {
		t.Fatalf("apply remote cluster schema: %v", err)
	}
	rows, err := db.Query(`PRAGMA table_info(srv_cluster_state)`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]struct {
		notNull    int
		defaultVal any
		primaryKey int
	})
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		columns[name] = struct {
			notNull    int
			defaultVal any
			primaryKey int
		}{notNull: notNull, defaultVal: defaultValue, primaryKey: primaryKey}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if columns["key"].primaryKey != 1 || columns["node_id"].primaryKey != 2 {
		t.Fatalf("cluster state primary key order = %d/%d, want 1/2", columns["key"].primaryKey, columns["node_id"].primaryKey)
	}
	if columns["node_id"].notNull != 1 || columns["node_id"].defaultVal != "''" {
		t.Fatalf("global node column = %#v, want NOT NULL DEFAULT empty string", columns["node_id"])
	}
	if columns["value"].notNull != 1 {
		t.Fatalf("cluster state value column = %#v, want NOT NULL", columns["value"])
	}
}
