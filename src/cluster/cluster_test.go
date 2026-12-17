// Tests for cluster.go per AI.md requirements (Cluster) /
package cluster

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

// newTestDB opens an isolated in-memory SQLite database per
// testing-rules.md ("file:name?mode=memory&cache=shared"). Each test gets a
// unique name so tests never share state.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	if config.GetGlobalConfig() == nil {
		config.SetGlobalConfig(config.DefaultAppConfig())
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
	}
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", t.Name())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("failed to open in-memory sqlite: %v", err)
	}
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("failed to create server schema: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE cluster_join_tokens (id TEXT PRIMARY KEY, token TEXT, token_hash TEXT, hostname TEXT NOT NULL DEFAULT '', label TEXT NOT NULL DEFAULT '', created_by TEXT, created_at DATETIME DEFAULT CURRENT_TIMESTAMP, expires_at DATETIME, used_by TEXT, used_at DATETIME, lockout_until DATETIME)`); err != nil {
		t.Fatalf("failed to create cluster join token schema: %v", err)
	}
	if err := secret.NewStore(database.NewStore(db)).EnsureAll(); err != nil {
		t.Fatalf("failed to create test secrets: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("failed to close test database: %v", err)
		}
	})
	return db
}

func TestUpdateServerNodeHeartbeatRejectsRevokedMembership(t *testing.T) {
	cm := newReadyManager(t, "node-revoked", "127.0.0.1:8080")
	if _, err := cm.db.DB().Exec(`DELETE FROM server_nodes WHERE node_id = ?`, cm.nodeID); err != nil {
		t.Fatalf("remove node membership: %v", err)
	}
	err := updateServerNodeHeartbeat(context.Background(), cm.db, cm.nodeID, time.Now().UTC().Format(sqlTimestampLayout), "{}", nodeHeartbeatMetadata{})
	if !errors.Is(err, ErrNodeRemoved) {
		t.Fatalf("updateServerNodeHeartbeat() error = %v, want ErrNodeRemoved", err)
	}
}

func TestRevokeNodeSecretVersionsRecordsCurrentVersionsIdempotently(t *testing.T) {
	cm := newReadyManager(t, "node-revoke", "127.0.0.1:8080")
	ctx := context.Background()
	for _, name := range []string{secret.InstallationSecret, secret.CookieSigningKey, secret.CSRFTokenSecret} {
		if _, err := cm.db.DB().Exec(`UPDATE app_secrets SET version = version + 1 WHERE name = ?`, name); err != nil {
			t.Fatalf("rotate shared secret version %s: %v", name, err)
		}
	}
	if err := RevokeNodeSecretVersions(ctx, cm.db, cm.nodeID); err != nil {
		t.Fatalf("RevokeNodeSecretVersions(): %v", err)
	}
	var count int
	if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM app_secret_revocations WHERE node_id = ?`, cm.nodeID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatalf("revocation row count = %d, want held and current versions for 3 shared secrets", count)
	}
	if err := RevokeNodeSecretVersions(ctx, cm.db, cm.nodeID); err != nil {
		t.Fatalf("repeat RevokeNodeSecretVersions(): %v", err)
	}
	if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM app_secret_revocations WHERE node_id = ?`, cm.nodeID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 6 {
		t.Fatalf("revocation row count after retry = %d, want 6", count)
	}
}

func TestPruneNodeDeletesOnlyStillStaleMemberAndRecordsSecretVersions(t *testing.T) {
	cm := newReadyManager(t, "node-primary", "127.0.0.1:8080")
	ctx := context.Background()
	if _, err := cm.db.DB().Exec(`UPDATE cluster_nodes SET state = 'primary' WHERE node_id = 'node-primary'`); err != nil {
		t.Fatal(err)
	}
	if _, err := cm.db.DB().Exec(`INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy) VALUES ('node-stale', 'stale', 'secondary', ?, 0)`, time.Now().UTC().Add(-2*time.Hour).Format(sqlTimestampLayout)); err != nil {
		t.Fatal(err)
	}
	if _, err := cm.db.DB().Exec(`INSERT INTO server_nodes (id, node_id, hostname, status, last_heartbeat) VALUES ('node-stale', 'node-stale', 'node-stale', 'offline', ?)`, time.Now().UTC().Add(-2*time.Hour).Format(sqlTimestampLayout)); err != nil {
		t.Fatal(err)
	}
	var primaryID string
	if err := cm.db.DB().QueryRow(`SELECT node_id FROM cluster_nodes WHERE state = 'primary'`).Scan(&primaryID); err != nil {
		t.Fatal(err)
	}
	removed, err := pruneNode(ctx, cm.db, staleClusterNode{id: "node-stale"}, time.Now().UTC().Add(-time.Hour), time.Hour)
	if err != nil || !removed {
		t.Fatalf("pruneNode() = %v, %v; want removal", removed, err)
	}
	for _, table := range []string{"cluster_nodes", "server_nodes"} {
		var count int
		if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE node_id = 'node-stale'`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("%s stale membership count = %d, %v; want 0", table, count, err)
		}
	}
	var revocations int
	if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM app_secret_revocations WHERE node_id = 'node-stale'`).Scan(&revocations); err != nil || revocations < 3 {
		t.Fatalf("stale node revocations = %d, %v; want at least 3", revocations, err)
	}
	var auditEvents int
	if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = 'cluster.node_pruned' AND resource_id = 'node-stale'`).Scan(&auditEvents); err != nil || auditEvents != 1 {
		t.Fatalf("prune audit event count = %d, %v; want 1", auditEvents, err)
	}
	if err := cm.db.DB().QueryRow(`SELECT COUNT(*) FROM cluster_nodes WHERE node_id = ?`, primaryID).Scan(&revocations); err != nil || revocations != 1 {
		t.Fatalf("primary membership count = %d, %v; want 1", revocations, err)
	}
}

func TestCheckSecretVersionDriftMarksStaleAndRecovers(t *testing.T) {
	cm := newReadyManager(t, "node-secret-drift", "127.0.0.1:8080")
	var currentVersion int64
	if err := cm.db.DB().QueryRow(`SELECT version FROM app_secrets WHERE name = ?`, secret.InstallationSecret).Scan(&currentVersion); err != nil {
		t.Fatalf("read current installation secret version: %v", err)
	}
	if _, err := cm.db.DB().Exec(`UPDATE server_nodes SET installation_secret_version = ? WHERE node_id = ?`, currentVersion-1, cm.nodeID); err != nil {
		t.Fatalf("create secret version drift: %v", err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatalf("check initial secret drift: %v", err)
	}
	var driftSince sql.NullString
	if err := cm.db.DB().QueryRow(`SELECT secret_drift_since FROM server_nodes WHERE node_id = ?`, cm.nodeID).Scan(&driftSince); err != nil || !driftSince.Valid {
		t.Fatalf("secret_drift_since = %v, %v; want a timestamp", driftSince, err)
	}
	var status string
	var healthy bool
	if err := cm.db.DB().QueryRow(`SELECT status FROM server_nodes WHERE node_id = ?`, cm.nodeID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := cm.db.DB().QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = ?`, cm.nodeID).Scan(&healthy); err != nil {
		t.Fatal(err)
	}
	if status != "healthy" || healthy {
		t.Fatalf("initial drift state = status %q, healthy %t; want healthy and excluded from quorum", status, healthy)
	}
	oldDrift := time.Now().UTC().Add(-secret.InstallationGrace - time.Minute).Format(sqlTimestampLayout)
	if _, err := cm.db.DB().Exec(`UPDATE server_nodes SET secret_drift_since = ? WHERE node_id = ?`, oldDrift, cm.nodeID); err != nil {
		t.Fatalf("age secret drift: %v", err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatalf("check expired secret drift: %v", err)
	}
	if err := cm.db.DB().QueryRow(`SELECT status FROM server_nodes WHERE node_id = ?`, cm.nodeID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if err := cm.db.DB().QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = ?`, cm.nodeID).Scan(&healthy); err != nil {
		t.Fatal(err)
	}
	if status != "healthy" || healthy {
		t.Fatalf("expired drift state = status %q, healthy %t; want stored healthy and excluded from quorum", status, healthy)
	}
	if _, err := cm.db.DB().Exec(`UPDATE server_nodes SET installation_secret_version = ? WHERE node_id = ?`, currentVersion, cm.nodeID); err != nil {
		t.Fatalf("repair secret version: %v", err)
	}
	if err := cm.checkSecretVersionDrift(); err != nil {
		t.Fatalf("check repaired secret drift: %v", err)
	}
	if err := cm.db.DB().QueryRow(`SELECT status, secret_drift_since FROM server_nodes WHERE node_id = ?`, cm.nodeID).Scan(&status, &driftSince); err != nil {
		t.Fatal(err)
	}
	if err := cm.db.DB().QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = ?`, cm.nodeID).Scan(&healthy); err != nil {
		t.Fatal(err)
	}
	if status != "healthy" || driftSince.Valid || !healthy {
		t.Fatalf("repaired drift state = status %q, drift %v, healthy %t", status, driftSince, healthy)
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

func TestLeaveClusterRevokesMembershipAndPreservesLocalDatabaseFiles(t *testing.T) {
	db := newTestDB(t)
	store := database.NewStore(db)
	cm := NewClusterManager(store, "node-leave", "127.0.0.1:8080", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatal(err)
	}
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
	for _, table := range []string{"server_nodes", "cluster_nodes"} {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE node_id = ?`, cm.nodeID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Errorf("%s retained %d rows for the removed node", table, count)
		}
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

// newReadyManager returns a ClusterManager with cluster_nodes already
// created and this node registered, ready for election/heartbeat tests.
func newReadyManager(t *testing.T, nodeID, nodeAddress string) *ClusterManager {
	t.Helper()
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), nodeID, nodeAddress, true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("initializeClusterTables() error = %v", err)
	}
	if err := cm.registerNode(); err != nil {
		t.Fatalf("registerNode() error = %v", err)
	}
	return cm
}

// TestStart_Disabled verifies standalone mode: no DB tables touched, node
// immediately becomes primary, and Stop() is a safe no-op.
func TestStart_Disabled(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-1", "127.0.0.1:8080", false)

	if err := cm.StartClusterManager(); err != nil {
		t.Fatalf("Start() error = %v, want nil in standalone mode", err)
	}
	if !cm.IsPrimary() {
		t.Error("IsPrimary() = false, want true immediately in standalone mode")
	}
	if cm.GetState() != NodeStatePrimary {
		t.Errorf("GetState() = %v, want %v", cm.GetState(), NodeStatePrimary)
	}

	// No cluster_nodes table should have been created in standalone mode.
	var name string
	err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name='cluster_nodes'`).Scan(&name)
	if err != sql.ErrNoRows {
		t.Errorf("expected cluster_nodes table to NOT exist in standalone mode, query err = %v", err)
	}

	// Stop() must not panic or block when never actually started (enabled=false).
	cm.StopClusterManager()
}

func TestStart_EnabledRegistersAndStopsNode(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-start", "127.0.0.1:8080", true)
	if err := cm.StartClusterManager(); err != nil {
		t.Fatalf("StartClusterManager() error = %v", err)
	}
	if cm.heartbeatTick == nil {
		t.Fatal("StartClusterManager() did not start heartbeat ticker")
	}
	cm.StopClusterManager()
	var status string
	if err := db.QueryRow(`SELECT status FROM server_nodes WHERE node_id = ?`, cm.nodeID).Scan(&status); err != nil {
		t.Fatalf("query node status: %v", err)
	}
	if status != "offline" {
		t.Fatalf("node status after StopClusterManager() = %q, want offline", status)
	}
}

func TestSharedConfigHelpers(t *testing.T) {
	keys := sortedSharedConfigKeys(map[string]any{
		"server.database.password":    "secret",
		"server.cluster.node_id":      "node-a",
		"server.cluster.display_name": "Node A",
		"server.cluster.public_url":   "https://node-a.example.test",
		"cluster.enabled":             true,
		"cluster.prune_after":         "2h",
		"assets.logo":                 "logo.png",
		"app.theme":                   "dark",
	})
	wantKeys := []string{"app.theme", "assets.logo", "cluster.prune_after"}
	if fmt.Sprint(keys) != fmt.Sprint(wantKeys) {
		t.Fatalf("sortedSharedConfigKeys() = %v, want %v", keys, wantKeys)
	}
	if got := nullableTimestamp("  "); got != nil {
		t.Fatalf("nullableTimestamp(blank) = %v, want nil", got)
	}
	if got := nullableTimestamp("1735689600"); got != "2025-01-01 00:00:00" {
		t.Fatalf("nullableTimestamp(epoch) = %v", got)
	}
	if got := canonicalIP(net.ParseIP("::ffff:192.0.2.10")); got != "192.0.2.10" {
		t.Fatalf("canonicalIP(mapped IPv4) = %q", got)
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

// TestInitializeClusterTables_Idempotent verifies calling it twice does not
// error (CREATE TABLE IF NOT EXISTS).
func TestInitializeClusterTables_Idempotent(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-1", "127.0.0.1:8080", true)

	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("first call error = %v", err)
	}
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("second call error = %v", err)
	}
}

// TestRegisterNode_InsertOrReplace verifies re-registering the same node
// (e.g. after a restart) updates rather than duplicates the row.
func TestRegisterNode_InsertOrReplace(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")

	// Re-register with a different address.
	cm.nodeAddress = "10.0.0.2:8080"
	if err := cm.registerNode(); err != nil {
		t.Fatalf("re-register error = %v", err)
	}

	var count int
	if err := cm.db.QueryRow(`SELECT COUNT(*) FROM cluster_nodes WHERE node_id = ?`, "node-1").Scan(&count); err != nil {
		t.Fatalf("count query error = %v", err)
	}
	if count != 1 {
		t.Errorf("row count for node-1 = %d, want 1 (no duplicate)", count)
	}

	var address string
	if err := cm.db.QueryRow(`SELECT address FROM cluster_nodes WHERE node_id = ?`, "node-1").Scan(&address); err != nil {
		t.Fatalf("address query error = %v", err)
	}
	if address != "10.0.0.2:8080" {
		t.Errorf("address = %q, want updated address %q", address, "10.0.0.2:8080")
	}
}

func TestRegisterNodePersistsHeartbeatVersions(t *testing.T) {
	cm := newReadyManager(t, "node-versions", "10.0.0.9:8080")
	cm.SetNodeDetails("Node Versions", "test-version", "test-commit")
	if err := cm.registerNode(); err != nil {
		t.Fatalf("register node with build metadata: %v", err)
	}
	var installation, encryption, cookie, csrf int64
	var nodeID, legacyNodeID, version, commit, systemInfo, metadata string
	err := cm.db.QueryRow(`SELECT id, node_id, installation_secret_version, server_security_encryption_key_version, cookie_signing_key_version, csrf_token_secret_version, version, commit_hash, system_info, metadata FROM server_nodes WHERE node_id = ?`, "node-versions").Scan(&nodeID, &legacyNodeID, &installation, &encryption, &cookie, &csrf, &version, &commit, &systemInfo, &metadata)
	if err != nil {
		t.Fatalf("read heartbeat columns: %v", err)
	}
	if nodeID != "node-versions" || legacyNodeID != nodeID {
		t.Errorf("canonical/legacy ids = %q/%q, want node-versions/node-versions", nodeID, legacyNodeID)
	}
	if installation != 1 || encryption < 1 || cookie != 1 || csrf != 1 {
		t.Errorf("secret versions = %d/%d/%d/%d, want 1/at least 1/1/1", installation, encryption, cookie, csrf)
	}
	if version != "test-version" || commit != "test-commit" || systemInfo == "" || systemInfo == "{}" {
		t.Errorf("heartbeat version/system info were not stored: version=%q system_info=%q", version, systemInfo)
	}
	var heartbeat nodeHeartbeatMetadata
	if err := json.Unmarshal([]byte(metadata), &heartbeat); err != nil {
		t.Fatalf("decode heartbeat metadata: %v", err)
	}
	if heartbeat.ID != "node-versions" {
		t.Errorf("heartbeat id = %q, want node-versions", heartbeat.ID)
	}
}

// TestUnregisterNode marks the node unhealthy/unknown without deleting it.
func TestUnregisterNode(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")

	if err := cm.unregisterNode(); err != nil {
		t.Fatalf("unregisterNode() error = %v", err)
	}

	var state string
	var healthy bool
	if err := cm.db.QueryRow(`SELECT state, is_healthy FROM cluster_nodes WHERE node_id = ?`, "node-1").Scan(&state, &healthy); err != nil {
		t.Fatalf("query error = %v", err)
	}
	if state != "unknown" {
		t.Errorf("state = %q, want %q", state, "unknown")
	}
	if healthy {
		t.Error("is_healthy = true, want false after unregister")
	}
}

// TestElectPrimary_NoHealthyNodes verifies election fails explicitly rather
// than silently electing an empty/zero-value node when the cluster_nodes
// table has no healthy rows.
func TestElectPrimary_NoHealthyNodes(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-1", "127.0.0.1:8080", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}
	// No nodes registered at all.

	if err := cm.electPrimary(); err == nil {
		t.Error("electPrimary() with zero nodes = nil, want error")
	}
}

// TestElectPrimary_Deterministic verifies the lowest node_id (ASC) among
// healthy nodes always wins, regardless of insertion order, and that the
// winner's own currentState reflects the outcome (primary vs secondary).
func TestElectPrimary_Deterministic(t *testing.T) {
	db := newTestDB(t)

	// Two managers sharing the same underlying cluster table, simulating
	// two nodes in the same cluster.
	cmA := NewClusterManager(database.NewStore(db), "node-b", "10.0.0.2:8080", true)
	if err := cmA.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}
	if err := cmA.registerNode(); err != nil {
		t.Fatalf("register node-b error = %v", err)
	}

	cmB := NewClusterManager(database.NewStore(db), "node-a", "10.0.0.1:8080", true)
	if err := cmB.registerNode(); err != nil {
		t.Fatalf("register node-a error = %v", err)
	}

	if err := cmA.electPrimary(); err != nil {
		t.Fatalf("electPrimary() error = %v", err)
	}

	// "node-a" sorts before "node-b" — node-a must win regardless of which
	// manager triggered the election.
	if cmA.GetState() != NodeStateSecondary {
		t.Errorf("cmA (node-b) state = %v, want secondary (node-a should win)", cmA.GetState())
	}

	var primaryID string
	if err := db.QueryRow(`SELECT node_id FROM cluster_nodes WHERE state = 'primary'`).Scan(&primaryID); err != nil {
		t.Fatalf("query primary error = %v", err)
	}
	if primaryID != "node-a" {
		t.Errorf("elected primary = %q, want %q", primaryID, "node-a")
	}
}

// TestElectPrimary_IgnoresUnhealthyNodes verifies a lower node_id that is
// marked unhealthy is skipped in favor of the next healthy candidate.
func TestElectPrimary_IgnoresUnhealthyNodes(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-b", "10.0.0.2:8080", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}

	// node-a has the lowest ID but is unhealthy.
	if _, err := db.Exec(`INSERT INTO cluster_nodes (node_id, address, state, is_healthy) VALUES ('node-a', 'x', 'secondary', 0)`); err != nil {
		t.Fatalf("insert node-a error = %v", err)
	}
	if err := cm.registerNode(); err != nil {
		t.Fatalf("register node-b error = %v", err)
	}

	if err := cm.electPrimary(); err != nil {
		t.Fatalf("electPrimary() error = %v", err)
	}

	var primaryID string
	if err := db.QueryRow(`SELECT node_id FROM cluster_nodes WHERE state = 'primary'`).Scan(&primaryID); err != nil {
		t.Fatalf("query primary error = %v", err)
	}
	if primaryID != "node-b" {
		t.Errorf("elected primary = %q, want %q (unhealthy node-a must be skipped)", primaryID, "node-b")
	}
	if cm.GetState() != NodeStatePrimary {
		t.Errorf("cm.GetState() = %v, want primary", cm.GetState())
	}
}

// TestCheckClusterHealth_StaleHeartbeatTriggersElection verifies a primary
// whose heartbeat is older than the 90-second threshold is marked
// unhealthy and a new election is triggered automatically.
func TestCheckClusterHealth_StaleHeartbeatTriggersElection(t *testing.T) {
	db := newTestDB(t)
	stale := time.Now().Add(-5 * time.Minute)
	fresh := time.Now()

	if _, err := db.Exec(`CREATE TABLE cluster_nodes (
		node_id TEXT PRIMARY KEY, address TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'secondary',
		last_heartbeat TIMESTAMP NOT NULL, is_healthy INTEGER NOT NULL DEFAULT 1,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`); err != nil {
		t.Fatalf("setup error = %v", err)
	}
	if _, err := db.Exec(`INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy) VALUES ('node-old', 'x', 'primary', ?, 1)`, stale); err != nil {
		t.Fatalf("insert stale primary error = %v", err)
	}
	if _, err := db.Exec(`INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy) VALUES ('node-new', 'y', 'secondary', ?, 1)`, fresh); err != nil {
		t.Fatalf("insert fresh secondary error = %v", err)
	}

	cm := NewClusterManager(database.NewStore(db), "node-new", "y", true)

	if err := cm.checkClusterHealth(); err != nil {
		t.Fatalf("checkClusterHealth() error = %v", err)
	}

	var oldHealthy bool
	if err := db.QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = 'node-old'`).Scan(&oldHealthy); err != nil {
		t.Fatalf("query error = %v", err)
	}
	if oldHealthy {
		t.Error("stale node still marked healthy after checkClusterHealth()")
	}

	var newPrimary string
	if err := db.QueryRow(`SELECT node_id FROM cluster_nodes WHERE state = 'primary'`).Scan(&newPrimary); err != nil {
		t.Fatalf("query new primary error = %v", err)
	}
	if newPrimary != "node-new" {
		t.Errorf("new primary = %q, want %q (only remaining healthy node)", newPrimary, "node-new")
	}
}

// TestCheckClusterHealth_HealthyPrimaryNoElection verifies a healthy,
// recently-heartbeating primary is left untouched (no unnecessary
// re-election churn).
func TestCheckClusterHealth_HealthyPrimaryNoElection(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")
	if err := cm.electPrimary(); err != nil {
		t.Fatalf("initial election error = %v", err)
	}
	if cm.GetState() != NodeStatePrimary {
		t.Fatalf("sanity check failed: single node should be primary, got %v", cm.GetState())
	}

	if err := cm.checkClusterHealth(); err != nil {
		t.Fatalf("checkClusterHealth() error = %v", err)
	}

	var healthy bool
	if err := cm.db.QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = 'node-1'`).Scan(&healthy); err != nil {
		t.Fatalf("query error = %v", err)
	}
	if !healthy {
		t.Error("healthy primary was incorrectly marked unhealthy")
	}
}

// TestSendHeartbeat verifies the timestamp and state columns are updated
// for this node only.
func TestSendHeartbeat(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")
	cm.currentState = NodeStatePrimary

	before := time.Now().Add(-1 * time.Hour)
	if _, err := cm.db.Exec(`UPDATE cluster_nodes SET last_heartbeat = ? WHERE node_id = 'node-1'`, before); err != nil {
		t.Fatalf("setup error = %v", err)
	}

	if err := cm.sendHeartbeat(); err != nil {
		t.Fatalf("sendHeartbeat() error = %v", err)
	}

	var state string
	var lastHeartbeat time.Time
	if err := cm.db.QueryRow(`SELECT state, last_heartbeat FROM cluster_nodes WHERE node_id = 'node-1'`).Scan(&state, &lastHeartbeat); err != nil {
		t.Fatalf("query error = %v", err)
	}
	if state != "primary" {
		t.Errorf("state = %q, want %q", state, "primary")
	}
	if !lastHeartbeat.After(before) {
		t.Errorf("last_heartbeat = %v, want updated to be after %v", lastHeartbeat, before)
	}
}

// clusterTestLocalLayout mirrors the layout time.Time.String() emits, which is
// what modernc.org/sqlite writes when a Go time.Time is bound directly.
const clusterTestLocalLayout = "2006-01-02 15:04:05.999999999 -0700 MST"

// farWestZone and farEastZone are fixed offsets chosen so a wall-clock text
// comparison and a real instant comparison always disagree, whatever zone the
// machine running the tests happens to be in. Their names are short and
// all-uppercase because the "MST" element of clusterTestLocalLayout reads back
// only three-letter names or four/five-letter names ending in T - a longer name
// such as "FARWEST" makes every fixture below unparseable, so the cases would
// silently test the fail-closed path instead of a real zone comparison.
var (
	farWestZone = time.FixedZone("WST", -11*60*60)
	farEastZone = time.FixedZone("EAST", 13*60*60)
)

// TestCheckClusterHealth_MixedZoneHeartbeats verifies node freshness is decided
// on the absolute instant, not on the text a heartbeat happens to be stored as.
// Heartbeats written by an older build carry the writer's local zone, so
// comparing them as text marked live nodes stale (and stale nodes live)
// depending on which side of UTC the writer sat on.
func TestCheckClusterHealth_MixedZoneHeartbeats(t *testing.T) {
	now := time.Now().UTC()

	tests := []struct {
		name        string
		heartbeat   string
		wantHealthy bool
	}{
		{
			name:        "fresh canonical utc",
			heartbeat:   now.Format(sqlTimestampLayout),
			wantHealthy: true,
		},
		{
			name:        "fresh far west local layout",
			heartbeat:   now.In(farWestZone).Format(clusterTestLocalLayout),
			wantHealthy: true,
		},
		{
			name:        "fresh far west local layout with monotonic suffix",
			heartbeat:   now.In(farWestZone).Format(clusterTestLocalLayout) + " m=+0.000000001",
			wantHealthy: true,
		},
		{
			name:        "stale far east local layout",
			heartbeat:   now.Add(-5 * time.Minute).In(farEastZone).Format(clusterTestLocalLayout),
			wantHealthy: false,
		},
		{
			name:        "stale canonical utc",
			heartbeat:   now.Add(-5 * time.Minute).Format(sqlTimestampLayout),
			wantHealthy: false,
		},
		{
			name:        "just inside the degraded threshold",
			heartbeat:   now.Add(-heartbeatDegradedThreshold + 30*time.Second).Format(sqlTimestampLayout),
			wantHealthy: true,
		},
		{
			name:        "unparseable value is left alone",
			heartbeat:   "not-a-timestamp",
			wantHealthy: true,
		},
	}

	db := newTestDB(t)
	// This node is always fresh so the election checkClusterHealth triggers
	// always has a candidate.
	cm := NewClusterManager(database.NewStore(db), "node-anchor", "10.0.0.1:8080", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("initializeClusterTables() error = %v", err)
	}
	if err := cm.registerNode(); err != nil {
		t.Fatalf("registerNode() error = %v", err)
	}

	for i, tt := range tests {
		nodeID := fmt.Sprintf("node-%02d", i)
		if _, err := db.Exec(`INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy) VALUES (?, ?, 'secondary', ?, 1)`, nodeID, nodeID, tt.heartbeat); err != nil {
			t.Fatalf("insert %s error = %v", nodeID, err)
		}
	}

	if err := cm.checkClusterHealth(); err != nil {
		t.Fatalf("checkClusterHealth() error = %v", err)
	}

	for i, tt := range tests {
		nodeID := fmt.Sprintf("node-%02d", i)
		t.Run(tt.name, func(t *testing.T) {
			var healthy bool
			if err := db.QueryRow(`SELECT is_healthy FROM cluster_nodes WHERE node_id = ?`, nodeID).Scan(&healthy); err != nil {
				t.Fatalf("query %s error = %v", nodeID, err)
			}
			if healthy != tt.wantHealthy {
				t.Errorf("is_healthy = %v, want %v (heartbeat stored as %q)", healthy, tt.wantHealthy, tt.heartbeat)
			}
		})
	}
}

// TestSendHeartbeat_WritesCanonicalUTC verifies the heartbeat lands in the one
// layout every reader parses, in UTC, so heartbeats written on machines in
// different zones stay directly comparable.
func TestSendHeartbeat_WritesCanonicalUTC(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")

	if err := cm.sendHeartbeat(); err != nil {
		t.Fatalf("sendHeartbeat() error = %v", err)
	}

	// CAST(... AS TEXT) keeps the driver from converting the column to a
	// time.Time on the way out, so the assertion sees the bytes actually on
	// disk rather than a re-rendered value.
	var stored string
	if err := cm.db.QueryRow(`SELECT CAST(last_heartbeat AS TEXT) FROM cluster_nodes WHERE node_id = 'node-1'`).Scan(&stored); err != nil {
		t.Fatalf("query error = %v", err)
	}

	parsed, err := time.Parse(sqlTimestampLayout, stored)
	if err != nil {
		t.Fatalf("last_heartbeat %q is not in the canonical layout: %v", stored, err)
	}
	if drift := time.Since(parsed); drift < -time.Minute || drift > time.Minute {
		t.Errorf("last_heartbeat is %s away from now, want within a minute", drift)
	}
}

// TestRegisterNode_WritesCanonicalUTC pins the created_at/updated_at values
// registerNode writes.
//
// Both columns used to be left to the schema's CURRENT_TIMESTAMP default, which
// is canonical UTC text on SQLite but a native timestamp in the server's own
// zone on PostgreSQL, MySQL and SQL Server. Every reader in this package parses
// the column as canonical UTC text, so the values are now bound explicitly.
func TestRegisterNode_WritesCanonicalUTC(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")

	// CAST(... AS TEXT) keeps the driver from converting the columns to a
	// time.Time on the way out, so the assertion sees the bytes on disk.
	var createdAt, updatedAt string
	err := cm.db.QueryRow(`
		SELECT CAST(created_at AS TEXT), CAST(updated_at AS TEXT)
		FROM cluster_nodes
		WHERE node_id = 'node-1'
	`).Scan(&createdAt, &updatedAt)
	if err != nil {
		t.Fatalf("query error = %v", err)
	}

	for _, column := range []struct {
		name  string
		value string
	}{{"created_at", createdAt}, {"updated_at", updatedAt}} {
		parsed, err := time.Parse(sqlTimestampLayout, column.value)
		if err != nil {
			t.Fatalf("%s %q is not in the canonical layout: %v", column.name, column.value, err)
		}
		if drift := time.Since(parsed); drift < -time.Minute || drift > time.Minute {
			t.Errorf("%s is %s away from now, want within a minute", column.name, drift)
		}
	}
}

// TestParseStoredTimestamp_Cluster covers the package-local timestamp parser
// against every layout a cluster_nodes row can actually hold.
func TestParseStoredTimestamp_Cluster(t *testing.T) {
	want := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name   string
		stored interface{}
		wantOK bool
	}{
		{name: "canonical utc text", stored: "2025-01-01 12:00:00", wantOK: true},
		{name: "canonical utc bytes", stored: []byte("2025-01-01 12:00:00"), wantOK: true},
		{name: "local zone layout", stored: want.In(farWestZone).Format(clusterTestLocalLayout), wantOK: true},
		{name: "local zone layout with monotonic suffix", stored: want.In(farEastZone).Format(clusterTestLocalLayout) + " m=+0.000000001", wantOK: true},
		{name: "rfc3339", stored: "2025-01-01T12:00:00Z", wantOK: true},
		{name: "driver returned time", stored: want.In(farEastZone), wantOK: true},
		{name: "null", stored: nil, wantOK: false},
		{name: "unparseable", stored: "not-a-timestamp", wantOK: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseStoredTimestamp(tt.stored)
			if ok != tt.wantOK {
				t.Fatalf("parseStoredTimestamp(%v) ok = %v, want %v", tt.stored, ok, tt.wantOK)
			}
			if !tt.wantOK {
				return
			}
			if !got.Equal(want) {
				t.Fatalf("parseStoredTimestamp(%v) = %s, want %s", tt.stored, got, want)
			}
		})
	}
}

// TestGetClusterInfo_Ordering verifies results follow the literal SQL
// "ORDER BY state DESC, node_id ASC": since "secondary" > "primary"
// alphabetically, secondary nodes sort BEFORE the primary (node_id ASC
// within each group), not the "primary first" ordering the column name
// might suggest. A UI or CLI relying on this order would silently
// misrender if it regressed.
func TestGetClusterInfo_Ordering(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-z", "z", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}

	inserts := []struct{ id, state string }{
		{"node-c", "secondary"},
		{"node-a", "secondary"},
		{"node-b", "primary"},
	}
	for _, ins := range inserts {
		if _, err := db.Exec(`INSERT INTO cluster_nodes (node_id, address, state, last_heartbeat, is_healthy) VALUES (?, ?, ?, ?, 1)`, ins.id, ins.id, ins.state, time.Now()); err != nil {
			t.Fatalf("insert %s error = %v", ins.id, err)
		}
	}

	nodes, err := cm.GetClusterInfo()
	if err != nil {
		t.Fatalf("GetClusterInfo() error = %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("got %d nodes, want 3", len(nodes))
	}

	wantOrder := []string{"node-a", "node-c", "node-b"}
	for i, want := range wantOrder {
		if nodes[i].ID != want {
			t.Errorf("nodes[%d].ID = %q, want %q (full order: %v)", i, nodes[i].ID, want, nodes)
		}
	}
}

// TestGetClusterInfo_Empty verifies an empty cluster returns an empty,
// non-error result rather than nil-panicking downstream consumers.
func TestGetClusterInfo_Empty(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-1", "x", true)
	if err := cm.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}

	nodes, err := cm.GetClusterInfo()
	if err != nil {
		t.Fatalf("GetClusterInfo() error = %v", err)
	}
	if len(nodes) != 0 {
		t.Errorf("got %d nodes, want 0 for empty cluster", len(nodes))
	}
}

// TestSyncConfig_DisabledIsNoop verifies SyncConfig short-circuits when the
// cluster manager is not enabled, never touching the database.
func TestSyncConfig_DisabledIsNoop(t *testing.T) {
	db := newTestDB(t)
	cm := NewClusterManager(database.NewStore(db), "node-1", "x", false)

	if err := cm.SyncConfig(); err != nil {
		t.Fatalf("SyncConfig() error = %v, want nil when disabled", err)
	}
}

// TestPullConfigFromSharedDatabase_Empty verifies a newly initialized shared
// config database can be read before the primary seeds it.
func TestPullConfigFromSharedDatabase_Empty(t *testing.T) {
	cm := newReadyManager(t, "node-2", "10.0.0.2:8080")
	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatal(err)
	}
	if err := cm.pullConfigFromSharedDatabase(); err != nil {
		t.Errorf("pullConfigFromSharedDatabase() on empty config = %v, want nil", err)
	}
}

// TestPushConfigToSecondaries_NoSecondaries verifies a primary with zero
// secondaries returns nil (nothing to push) rather than erroring.
func TestPushConfigToSecondaries_NoSecondaries(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")
	if err := cm.electPrimary(); err != nil {
		t.Fatalf("electPrimary() error = %v", err)
	}

	if err := cm.initializeConfigSyncTables(); err != nil {
		t.Fatal(err)
	}
	if err := cm.SyncConfig(); err != nil {
		t.Errorf("SyncConfig() error = %v, want nil with no secondaries", err)
	}
}

// TestSyncConfig_PrimaryPushesSecondaryPulls exercises SyncConfig's
// branch selection end to end: the elected primary must take the push
// path, and a secondary must take the pull path (and succeed once a
// healthy primary exists).
func TestSyncConfig_PrimaryPushesSecondaryPulls(t *testing.T) {
	db := newTestDB(t)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("branding.title", "Weather"); err != nil {
		t.Fatal(err)
	}

	cmPrimary := NewClusterManager(database.NewStore(db), "node-a", "10.0.0.1:8080", true)
	if err := cmPrimary.initializeClusterTables(); err != nil {
		t.Fatalf("setup error = %v", err)
	}
	if err := cmPrimary.initializeConfigSyncTables(); err != nil {
		t.Fatalf("config setup error = %v", err)
	}
	if err := cmPrimary.registerNode(); err != nil {
		t.Fatalf("register primary error = %v", err)
	}

	cmSecondary := NewClusterManager(database.NewStore(db), "node-b", "10.0.0.2:8080", true)
	if err := cmSecondary.registerNode(); err != nil {
		t.Fatalf("register secondary error = %v", err)
	}

	if err := cmPrimary.electPrimary(); err != nil {
		t.Fatalf("electPrimary() error = %v", err)
	}
	if !cmPrimary.IsPrimary() {
		t.Fatal("sanity check failed: node-a should be primary (lowest node_id)")
	}

	config.SetSharedConfigSyncHooks(nil, nil)
	if err := cmPrimary.SyncConfig(); err != nil {
		t.Errorf("SyncConfig() on primary error = %v, want nil", err)
	}

	cmSecondary.currentState = NodeStateSecondary
	if err := cmSecondary.initializeConfigSyncTables(); err != nil {
		t.Fatalf("secondary config setup error = %v", err)
	}
	if err := cmSecondary.SyncConfig(); err != nil {
		t.Errorf("SyncConfig() on secondary error = %v, want nil (healthy primary exists)", err)
	}
}

// TestIsPrimary_And_GetState_ConcurrentReads guards against a data race on
// currentState: readers use mu.RLock while a writer holds mu.Lock in
// electPrimary. This test exercises IsPrimary/GetState concurrently with
// an election under the race detector.
func TestIsPrimary_And_GetState_ConcurrentReads(t *testing.T) {
	cm := newReadyManager(t, "node-1", "10.0.0.1:8080")

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			_ = cm.IsPrimary()
			_ = cm.GetState()
		}
	}()

	for i := 0; i < 5; i++ {
		if err := cm.electPrimary(); err != nil {
			t.Fatalf("electPrimary() error = %v", err)
		}
	}
	<-done
}
