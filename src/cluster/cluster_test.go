package cluster

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	_ "modernc.org/sqlite"
)

func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if config.GetGlobalConfig() == nil {
		config.SetGlobalConfig(config.DefaultAppConfig())
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
	}
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	for name, ddl := range map[string]string{"server": database.ServerSchema, "cluster fixture": database.ClusterSchema} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("create %s schema: %v", name, err)
		}
	}
	if err := secret.NewStore(database.NewStore(db)).EnsureAll(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	return db
}

func newReadyManager(t *testing.T, nodeID, address string) *ClusterManager {
	t.Helper()
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), nodeID, address, true)
	if err := cm.registerNode(); err != nil {
		t.Fatalf("register canonical node: %v", err)
	}
	return cm
}

func TestInitializeClusterTablesRejectsSingleInstanceDatabase(t *testing.T) {
	cm := NewClusterManager(database.NewStore(newTestDB(t)), "node-a", "127.0.0.1:8080", true)
	if err := cm.initializeClusterTables(); err == nil {
		t.Fatal("initializeClusterTables() accepted SQLite as a cluster database")
	}
}

func TestInitializeClusterStateTxSeedsAtomicallyAndRetries(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec(`CREATE TABLE srv_config (key TEXT PRIMARY KEY, value TEXT NOT NULL, revision BIGINT NOT NULL DEFAULT 1, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by TEXT NOT NULL DEFAULT 'admin')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE srv_config_meta (id INTEGER PRIMARY KEY, version BIGINT NOT NULL DEFAULT 0, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, cluster_id TEXT NOT NULL DEFAULT '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO srv_config_meta (id, version) VALUES (1, 0)`); err != nil {
		t.Fatal(err)
	}
	cm := NewClusterManager(database.NewStore(db), "node-a", "127.0.0.1:8080", true)
	heartbeat, _, err := cm.serverNodeMetadata()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	settings := map[string]any{"app.theme": "dark", "cluster.prune_after": "2h"}
	keys := sortedSharedConfigKeys(settings)

	bad := map[string]any{"app.theme": make(chan int)}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := initializeClusterStateTx(tx, cm, bad, sortedSharedConfigKeys(bad), heartbeat, now, ""); err == nil {
		t.Fatal("initialization accepted a non-JSON setting")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	assertEmpty := func() {
		t.Helper()
		for _, table := range []string{"nodes", "cluster_state", "srv_config"} {
			var count int
			if err := db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
				t.Fatalf("%s rows after rollback = %d, %v; want 0", table, count, err)
			}
		}
	}
	assertEmpty()

	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	newNode, err := initializeClusterStateTx(tx, cm, settings, keys, heartbeat, now, "")
	if err != nil {
		t.Fatal(err)
	}
	if !newNode {
		t.Fatal("first initializer reported an existing node")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var primaryValue string
	if err := db.QueryRow(`SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&primaryValue); err != nil {
		t.Fatal(err)
	}
	var primary recordedPrimary
	if err := json.Unmarshal([]byte(primaryValue), &primary); err != nil || primary != (recordedPrimary{NodeID: "node-a", Epoch: 1}) {
		t.Fatalf("primary state = %+v, %v", primary, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM srv_config WHERE updated_by = 'node:node-a'`).Scan(&count); err != nil || count != len(keys) {
		t.Fatalf("seeded config count = %d, %v; want %d", count, err, len(keys))
	}

	tx, err = db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	newNode, err = initializeClusterStateTx(tx, cm, settings, keys, heartbeat, now, "")
	if err != nil {
		t.Fatal(err)
	}
	if newNode {
		t.Fatal("retry reported a new node")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM srv_config`).Scan(&count); err != nil || count != len(keys) {
		t.Fatalf("config count after retry = %d, %v; want %d", count, err, len(keys))
	}
}

func TestElectPrimaryUsesRecordedPrimaryCAS(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	db := cm.db.DB()
	old := time.Now().UTC().Add(-2 * heartbeatOfflineThreshold).Format(sqlTimestampLayout)
	if _, err := db.Exec(`INSERT INTO nodes (id, hostname, ip_address, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, system_info) VALUES ('node-z', 'z', '', '', '', '', 'offline', ?, ?, 'z', '{}')`, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO cluster_state (key, node_id, value) VALUES ('cluster.primary', '', ?)`, `{"node_id":"node-z","epoch":8}`); err != nil {
		t.Fatal(err)
	}
	if err := cm.electPrimary(); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := db.QueryRow(`SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var primary recordedPrimary
	if err := json.Unmarshal([]byte(raw), &primary); err != nil {
		t.Fatal(err)
	}
	if primary != (recordedPrimary{NodeID: "node-a", Epoch: 9}) {
		t.Fatalf("recorded primary = %+v; want node-a at epoch 9", primary)
	}
}

func TestElectPrimaryCASConflictDoesNotOverwriteNewerValue(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	db := cm.db.DB()
	winner := `{"node_id":"node-a","epoch":3}`
	if _, err := db.Exec(`INSERT INTO cluster_state (key, node_id, value) VALUES ('cluster.primary', '', ?)`, winner); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	changed, err := compareAndSetRecordedPrimaryTx(tx, `{"node_id":"node-old","epoch":2}`, `{"node_id":"other","epoch":4}`, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if changed {
		t.Fatal("stale CAS changed a primary value")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var got string
	if err := db.QueryRow(`SELECT value FROM cluster_state WHERE key = 'cluster.primary' AND node_id = ''`).Scan(&got); err != nil || got != winner {
		t.Fatalf("primary after stale CAS = %q, %v; want %q", got, err, winner)
	}
}

func TestHeartbeatUpdatesCanonicalNodeAndRejectsRemovedMembership(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	if err := cm.sendHeartbeat(); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := cm.db.QueryRow(`SELECT status FROM nodes WHERE id = ?`, cm.nodeID).Scan(&status); err != nil || status != "healthy" {
		t.Fatalf("node status = %q, %v; want healthy", status, err)
	}
	if _, err := cm.db.Exec(`DELETE FROM nodes WHERE id = ?`, cm.nodeID); err != nil {
		t.Fatal(err)
	}
	if err := cm.sendHeartbeat(); !errors.Is(err, ErrNodeRemoved) {
		t.Fatalf("sendHeartbeat() error = %v; want ErrNodeRemoved", err)
	}
}

func TestRefreshNodeStatusesUsesCanonicalHeartbeatWindows(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	stale := time.Now().UTC().Add(-2 * time.Minute).Format(sqlTimestampLayout)
	if _, err := cm.db.Exec(`UPDATE nodes SET last_heartbeat = ? WHERE id = ?`, stale, cm.nodeID); err != nil {
		t.Fatal(err)
	}
	if err := cm.refreshNodeStatuses(time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := cm.db.QueryRow(`SELECT status FROM nodes WHERE id = ?`, cm.nodeID).Scan(&status); err != nil || status != "degraded" {
		t.Fatalf("status = %q, %v; want degraded", status, err)
	}
}

func TestUnregisterNodeMarksCanonicalNodeOffline(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	if err := cm.unregisterNode(); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := cm.db.QueryRow(`SELECT status FROM nodes WHERE id = ?`, cm.nodeID).Scan(&status); err != nil || status != "offline" {
		t.Fatalf("status = %q, %v; want offline", status, err)
	}
}

func TestCheckSecretVersionDriftUsesPerNodeClusterState(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	var current int64
	if err := cm.db.QueryRow(`SELECT version FROM app_secrets WHERE name = ?`, secret.InstallationSecret).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if _, err := cm.db.Exec(`UPDATE nodes SET installation_secret_version = ? WHERE id = ?`, current-1, cm.nodeID); err != nil {
		t.Fatal(err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatal(err)
	}
	var raw string
	if err := cm.db.QueryRow(`SELECT value FROM cluster_state WHERE key = 'cluster.secret_version_drift_since' AND node_id = ?`, cm.nodeID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var driftSince string
	if err := json.Unmarshal([]byte(raw), &driftSince); err != nil || driftSince == "" {
		t.Fatalf("drift state = %q, %v; want timestamp JSON", raw, err)
	}
	old := time.Now().UTC().Add(-secret.InstallationGrace - time.Minute)
	encoded, err := json.Marshal(old.Format(sqlTimestampLayout))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cm.db.Exec(`UPDATE cluster_state SET value = ? WHERE key = 'cluster.secret_version_drift_since' AND node_id = ?`, string(encoded), cm.nodeID); err != nil {
		t.Fatal(err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := cm.db.QueryRow(`SELECT status FROM nodes WHERE id = ?`, cm.nodeID).Scan(&status); err != nil || status != "degraded" {
		t.Fatalf("status after prolonged secret drift = %q, %v; want degraded", status, err)
	}
	if _, err := cm.db.Exec(`UPDATE nodes SET installation_secret_version = ? WHERE id = ?`, current, cm.nodeID); err != nil {
		t.Fatal(err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM cluster_state WHERE key = 'cluster.secret_version_drift_since' AND node_id = ?`, cm.nodeID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("drift rows after recovery = %d, %v; want 0", count, err)
	}
}

func TestPruneNodeDeletesOnlyStaleCanonicalMember(t *testing.T) {
	cm := newReadyManager(t, "node-primary", "127.0.0.1:8080")
	if _, err := cm.db.Exec(`INSERT INTO cluster_state (key, node_id, value) VALUES ('cluster.primary', '', ?)`, `{"node_id":"node-primary","epoch":1}`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	stale := now.Add(-2 * time.Hour).Format(sqlTimestampLayout)
	recent := now.Add(-30 * time.Minute).Format(sqlTimestampLayout)
	if _, err := cm.db.Exec(`INSERT INTO nodes (id, hostname, ip_address, public_url, version, commit_hash, status, last_heartbeat, joined_at, display_name, system_info) VALUES ('node-stale', 'stale', '', '', '', '', 'offline', ?, ?, 'stale', '{}'), ('node-recent', 'recent', '', '', '', '', 'healthy', ?, ?, 'recent', '{}')`, stale, stale, recent, recent); err != nil {
		t.Fatal(err)
	}
	cutoff := now.Add(-time.Hour)
	removed, err := pruneNode(context.Background(), cm.db, staleClusterNode{id: "node-stale", heartbeat: stale}, cutoff, time.Hour)
	if err != nil || !removed {
		t.Fatalf("pruneNode() = %t, %v; want removal", removed, err)
	}
	var count int
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE id = 'node-stale'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("stale node rows = %d, %v; want 0", count, err)
	}
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE id = 'node-recent'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("recent node rows = %d, %v; want 1", count, err)
	}
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM app_secret_revocations WHERE node_id = 'node-stale'`).Scan(&count); err != nil || count < 3 {
		t.Fatalf("stale-node revocations = %d, %v; want at least 3", count, err)
	}
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = 'cluster.node_pruned' AND resource_id = 'node-stale'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("prune audit events = %d, %v; want 1", count, err)
	}
}

func TestGetClusterInfoReadsRecordedPrimary(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	if _, err := cm.db.Exec(`INSERT INTO cluster_state (key, node_id, value) VALUES ('cluster.primary', '', ?)`, `{"node_id":"node-a","epoch":1}`); err != nil {
		t.Fatal(err)
	}
	nodes, err := cm.GetClusterInfo()
	if err != nil || len(nodes) != 1 || nodes[0].State != NodeStatePrimary {
		t.Fatalf("GetClusterInfo() = %+v, %v; want one recorded primary", nodes, err)
	}
}

func TestParseStoredTimestampCluster(t *testing.T) {
	want := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	for _, input := range []any{"2025-01-01 12:00:00", []byte("2025-01-01 12:00:00"), want} {
		got, ok := parseStoredTimestamp(input)
		if !ok || !got.Equal(want) {
			t.Errorf("parseStoredTimestamp(%v) = %v, %t; want %v, true", input, got, ok, want)
		}
	}
	if _, ok := parseStoredTimestamp(nil); ok {
		t.Error("parseStoredTimestamp(nil) succeeded")
	}
}

func TestSyncConfigDisabledIsNoop(t *testing.T) {
	cm := NewClusterManager(database.NewStore(newTestDB(t)), "node-a", "x", false)
	if err := cm.SyncConfig(); err != nil {
		t.Fatal(err)
	}
}

func TestPrimaryElectionStateIsThreadSafe(t *testing.T) {
	cm := newReadyManager(t, "node-a", "127.0.0.1:8080")
	if _, err := cm.db.Exec(`INSERT INTO cluster_state (key, node_id, value) VALUES ('cluster.primary', '', ?)`, `{"node_id":"node-a","epoch":1}`); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			_ = cm.IsPrimary()
			_ = cm.GetState()
		}
	}()
	if err := cm.electPrimary(); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestClusterSchemaFixtureIsNotCreatedByProductionGate(t *testing.T) {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cm := NewClusterManager(database.NewStore(db), "node-a", "x", true)
	if err := cm.initializeClusterTables(); err == nil {
		t.Fatal("SQLite cluster gate unexpectedly succeeded")
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('nodes', 'cluster_state')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("cluster table count = %d, %v; want 0", count, err)
	}
}
func TestParseLearnedOriginsVersionAcceptsEpochAndCanonicalTimestamp(t *testing.T) {
	tests := []struct {
		name  string
		value string
		valid bool
	}{
		{name: "epoch", value: "1735689600", valid: true},
		{name: "canonical timestamp", value: "2025-01-01 00:00:00", valid: true},
		{name: "invalid", value: "not-a-timestamp"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, valid := parseLearnedOriginsVersion(test.value)
			if valid != test.valid {
				t.Fatalf("parseLearnedOriginsVersion(%q) valid = %t, want %t", test.value, valid, test.valid)
			}
		})
	}
}

func TestCleanupRemovedNodeLocalWipesClusterState(t *testing.T) {
	configDir := t.TempDir()
	logDir := t.TempDir()
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Setenv("CONFIG_DIR", configDir)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	serverYAML := `server:
  database:
    driver: mysql
    host: db.example.test
    ssl_ca: ca.crt
  cache:
    type: redis
  cluster:
    enabled: true
    node_id: node-removed
  security:
    encryption_key: local-key
`
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(serverYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "secrets.yml"), []byte("server:\n  database:\n    password: db-password\n  cache:\n    password: cache-password\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sslDir, "ca.crt"), []byte("certificate"), 0o600); err != nil {
		t.Fatal(err)
	}
	securityDir := filepath.Join(configDir, "security")
	if err := os.MkdirAll(securityDir, 0o700); err != nil {
		t.Fatal(err)
	}
	privateKeyPath := filepath.Join(securityDir, "pgp.priv.asc.enc")
	if err := os.WriteFile(privateKeyPath, []byte("encrypted-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CleanupRemovedNodeLocal(configDir, logDir, "node-removed"); err != nil {
		t.Fatalf("CleanupRemovedNodeLocal: %v", err)
	}
	marker, err := os.ReadFile(filepath.Join(configDir, removedMarkerName))
	if err != nil || string(marker) != "node-removed\n" {
		t.Fatalf("removed marker = %q, %v", marker, err)
	}
	for _, path := range []string{privateKeyPath, filepath.Join(sslDir, "ca.crt")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("removed-node file %q still exists or could not be checked: %v", path, err)
		}
	}
	for key, want := range map[string]string{"server.database.driver": "sqlite", "server.cache.type": "memory"} {
		value, _, err := config.ReadSetting(key)
		if err != nil || settingText(value) != want {
			t.Errorf("%s = %v, %v; want %q", key, value, err, want)
		}
	}
	if value, _, err := config.ReadSetting("server.database.password"); err != nil || settingText(value) != "" {
		t.Errorf("database password after cleanup = %q, %v; want empty", settingText(value), err)
	}
}

func TestInitializeConfigSyncTablesRemovesLegacyClusterState(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(configDir, config.DropinDirName), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyFile := []byte("cluster:\n  enabled: true\n  id: old-cluster\n  node_id: wrong-node\n  display_name: Wrong node\n  public_url: https://wrong.example.test\n  prune_after: 2h\n")
	if err := os.WriteFile(filepath.Join(configDir, config.DropinDirName, "cluster.yml"), legacyFile, 0o600); err != nil {
		t.Fatal(err)
	}
	cm := newReadyManager(t, "node-legacy-config", "127.0.0.1:8080")
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initializeConfigSyncTables(): %v", err)
	}
	var clusterID string
	if err := cm.db.DB().QueryRow(`SELECT cluster_id FROM srv_config_meta WHERE id = 1`).Scan(&clusterID); err != nil || clusterID != "old-cluster" {
		t.Fatalf("migrated cluster identity = %q, %v; want old-cluster", clusterID, err)
	}
	legacyKeys := []string{
		"cluster.enabled", "server.cluster.enabled", "cluster.id", "server.cluster.id",
		"cluster.node_id", "cluster.display_name", "cluster.public_url",
		"server.cluster.node_id", "server.cluster.display_name", "server.cluster.public_url",
	}
	for _, key := range legacyKeys {
		if _, err := cm.db.DB().Exec(`INSERT INTO srv_config (key, value) VALUES (?, ?)`, key, `"legacy"`); err != nil {
			t.Fatalf("insert legacy setting %s: %v", key, err)
		}
	}
	if _, err := cm.db.DB().Exec(`INSERT INTO srv_config (key, value) VALUES (?, ?)`, "cluster.prune_after", `"2h"`); err != nil {
		t.Fatalf("insert shared prune setting: %v", err)
	}
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatalf("repeat initializeConfigSyncTables(): %v", err)
	}
	for _, key := range legacyKeys {
		var count int
		if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM srv_config WHERE key = ?`, key).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("legacy shared key %q remains in srv_config", key)
		}
	}
	var pruneValue string
	if err := cm.db.DB().QueryRow(`SELECT value FROM srv_config WHERE key = ?`, "cluster.prune_after").Scan(&pruneValue); err != nil || pruneValue != `"2h"` {
		t.Errorf("shared cluster.prune_after = %q, %v; want preserved row", pruneValue, err)
	}
	var clusterYAML string
	data, err := os.ReadFile(filepath.Join(configDir, config.DropinDirName, "cluster.yml"))
	if err != nil {
		t.Fatal(err)
	}
	clusterYAML = string(data)
	for _, obsolete := range []string{"enabled:", "id:", "node_id:", "display_name:", "public_url:"} {
		if strings.Contains(clusterYAML, obsolete) {
			t.Errorf("legacy cluster file still contains %q: %s", obsolete, clusterYAML)
		}
	}
}

func TestSharedConfigWriteAndReset(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cm := newReadyManager(t, "node-config-write", "127.0.0.1:8080")
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initializeConfigSyncTables(): %v", err)
	}
	config.SetSharedConfigSyncHooks(cm.writeSharedSetting, cm.deleteSharedSetting)
	t.Cleanup(func() { config.SetSharedConfigSyncHooks(nil, nil) })
	if err := cm.writeSharedSetting("web.ui.theme", "light"); err != nil {
		t.Fatalf("writeSharedSetting(): %v", err)
	}
	var stored string
	if err := cm.db.DB().QueryRow(`SELECT value FROM srv_config WHERE key = ?`, "web.ui.theme").Scan(&stored); err != nil {
		t.Fatalf("read shared setting: %v", err)
	}
	if stored != `"light"` {
		t.Fatalf("stored shared setting = %q, want JSON string", stored)
	}
	var revision int64
	if err := cm.db.DB().QueryRow(`SELECT revision FROM srv_config WHERE key = ?`, "web.ui.theme").Scan(&revision); err != nil || revision != 1 {
		t.Fatalf("initial shared setting revision = %d, %v; want 1", revision, err)
	}
	if err := config.DeleteSetting("web.ui.theme"); err != nil {
		t.Fatalf("DeleteSetting(): %v", err)
	}
	if err := cm.db.DB().QueryRow(`SELECT value FROM srv_config WHERE key = ?`, "web.ui.theme").Scan(&stored); err != nil {
		t.Fatalf("read reset shared setting: %v", err)
	}
	if stored != `"dark"` {
		t.Fatalf("reset shared setting = %q, want default dark", stored)
	}
	if err := cm.db.DB().QueryRow(`SELECT revision FROM srv_config WHERE key = ?`, "web.ui.theme").Scan(&revision); err != nil || revision != 2 {
		t.Fatalf("reset shared setting revision = %d, %v; want 2", revision, err)
	}
}

func TestInitializeConfigSyncTablesAddsRevisionWithoutChangingStoredValues(t *testing.T) {
	cm := newReadyManager(t, "node-config-revision-migration", "127.0.0.1:8080")
	if _, err := cm.db.DB().Exec(`CREATE TABLE srv_config (key VARCHAR(255) PRIMARY KEY, value TEXT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL);
		INSERT INTO srv_config (key, value, updated_at, updated_by) VALUES ('app.theme', '"legacy"', '2025-01-02 03:04:05', 'node:legacy');`); err != nil {
		t.Fatalf("create legacy srv_config: %v", err)
	}
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initializeConfigSyncTables(): %v", err)
	}
	var value string
	var revision int64
	if err := cm.db.DB().QueryRow(`SELECT value, revision FROM srv_config WHERE key = ?`, "app.theme").Scan(&value, &revision); err != nil {
		t.Fatalf("read migrated setting: %v", err)
	}
	if value != `"legacy"` || revision != 1 {
		t.Fatalf("migrated setting = (%q, revision %d), want legacy value at revision 1", value, revision)
	}
}

func TestFileSyncRejectsStaleObservedRevision(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("app.theme", "light"); err != nil {
		t.Fatalf("seed local setting: %v", err)
	}

	store := database.NewStore(newTestDB(t))
	primary := NewClusterManager(store, "node-config-cas-primary", "127.0.0.1:8080", true)
	if err := primary.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initialize primary tables: %v", err)
	}
	if err := primary.writeConfigToSharedDatabase(); err != nil {
		t.Fatalf("seed primary config: %v", err)
	}
	observer := NewClusterManager(store, "node-config-cas-observer", "127.0.0.1:8081", true)
	if err := observer.pullConfigFromSharedDatabase(); err != nil {
		t.Fatalf("observe initial revision: %v", err)
	}
	if err := primary.writeSharedSetting("app.theme", "dark"); err != nil {
		t.Fatalf("write newer setting: %v", err)
	}
	if err := config.WriteSetting("app.theme", "stale-local-edit"); err != nil {
		t.Fatalf("write stale local edit: %v", err)
	}
	if err := observer.writeConfigToSharedDatabase(); err != nil {
		t.Fatalf("sync stale file edit: %v", err)
	}
	var value string
	var revision int64
	if err := store.DB().QueryRow(`SELECT value, revision FROM srv_config WHERE key = ?`, "app.theme").Scan(&value, &revision); err != nil {
		t.Fatalf("read shared setting: %v", err)
	}
	if value != `"dark"` || revision != 2 {
		t.Fatalf("stale edit replaced shared config: value=%q revision=%d; want dark at revision 2", value, revision)
	}
}

func TestPullConfigFromSharedDatabaseAppliesChanges(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("app.theme", "light"); err != nil {
		t.Fatalf("seed local setting: %v", err)
	}
	cm := newReadyManager(t, "node-config-pull", "127.0.0.1:8080")
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatalf("initializeConfigSyncTables(): %v", err)
	}
	if _, err := cm.db.DB().Exec(`INSERT INTO srv_config (key, value, updated_at, updated_by) VALUES (?, ?, ?, ?), (?, ?, ?, ?)`,
		"app.theme", `"dark"`, "2025-01-01 00:00:00", "node:primary",
		"web.ui.theme", deletedConfigSentinel, "2025-01-01 00:00:00", "node:primary"); err != nil {
		t.Fatalf("seed shared settings: %v", err)
	}
	if _, err := cm.db.DB().Exec(`UPDATE srv_config_meta SET version = 1 WHERE id = 1`); err != nil {
		t.Fatalf("advance shared config version: %v", err)
	}
	if err := config.WriteSetting("web.ui.theme", "light"); err != nil {
		t.Fatalf("seed lower local value: %v", err)
	}
	if err := cm.pullConfigFromSharedDatabase(); err != nil {
		t.Fatalf("pullConfigFromSharedDatabase(): %v", err)
	}
	if value, _, err := config.ReadSetting("app.theme"); err != nil || value != "dark" {
		t.Fatalf("pulled app.theme = %v, %v; want dark", value, err)
	}
	if value, _, err := config.ReadSetting("web.ui.theme"); err != nil || value != "dark" {
		t.Fatalf("shared web.ui.theme = %v, %v; want dark despite lower local light", value, err)
	}
	var stored string
	var revision int64
	if err := cm.db.DB().QueryRow(`SELECT value, revision FROM srv_config WHERE key = ?`, "web.ui.theme").Scan(&stored, &revision); err != nil {
		t.Fatalf("read migrated shared default: %v", err)
	}
	if stored != `"dark"` || revision != 2 {
		t.Fatalf("legacy deleted shared setting = (%q, revision %d), want default dark at revision 2", stored, revision)
	}
}
func TestLeaveClusterRevokesMembershipAndPreservesLocalDatabaseFiles(t *testing.T) {
	db := newTestDB(t)
	store := database.NewStore(db)
	cm := NewClusterManager(store, "node-leave", "127.0.0.1:8080", true)
	if err := cm.registerNode(); err != nil {
		t.Fatal(err)
	}
	configDir := t.TempDir()
	dataDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSecret("server.database.password", "db-password"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(dataDir, "db", "server.db"),
		filepath.Join(dataDir, "db", "users.db"),
		filepath.Join(configDir, "security", "pgp.priv.asc.enc"),
		filepath.Join(configDir, "security", "pgp.pub.asc"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("retained forensic state"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := LeaveCluster(context.Background(), store, dataDir, configDir, cm.nodeID); err != nil {
		t.Fatalf("LeaveCluster(): %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM nodes WHERE id = ?`, cm.nodeID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("nodes retained %d rows for the removed node", count)
	}
	var revocationCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM app_secret_revocations WHERE node_id = ?`, cm.nodeID).Scan(&revocationCount); err != nil {
		t.Fatal(err)
	}
	if revocationCount != 3 {
		t.Errorf("revocation row count = %d, want one version row for each of the three app secrets", revocationCount)
	}
	for _, base := range []string{"server.db", "users.db"} {
		matches, err := filepath.Glob(filepath.Join(dataDir, "db", "removed-nodes", "node-leave-*", base))
		if err != nil || len(matches) != 1 {
			t.Errorf("archived %s matches = %v, error = %v; want one", base, matches, err)
		}
	}
	if _, err := os.Stat(filepath.Join(configDir, "security", "pgp.priv.asc.enc")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("shared encrypted PGP private key still exists or could not be checked: %v", err)
	}
	if _, err := os.Stat(filepath.Join(configDir, "security", "pgp.pub.asc")); err != nil {
		t.Errorf("public PGP key should remain for forensic review: %v", err)
	}
	for key, want := range map[string]string{"server.database.driver": "sqlite", "server.cache.type": "memory"} {
		value, _, err := config.ReadSetting(key)
		if err != nil || settingText(value) != want {
			t.Errorf("%s = %v, %v; want %q", key, value, err, want)
		}
	}
}
