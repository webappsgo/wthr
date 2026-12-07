package cluster

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

func setupClusterSecretSync(t *testing.T) (*ClusterManager, *database.Store) {
	t.Helper()
	t.Setenv("CONFIG_DIR", t.TempDir())
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	if err := config.WriteSecret("server.database.password", "primary-secret"); err != nil {
		t.Fatal(err)
	}
	db := newTestDB(t)
	store := database.NewStore(db)
	manager := &ClusterManager{db: store, nodeID: "node-primary", currentState: NodeStatePrimary}
	return manager, store
}

func TestSyncSecretsSeedsVersionsAndAppliesAuthoritativeRemoteValues(t *testing.T) {
	manager, store := setupClusterSecretSync(t)
	if err := manager.SyncSecrets(); err != nil {
		t.Fatalf("primary SyncSecrets() error = %v", err)
	}
	var encrypted string
	var version int64
	var updatedBy string
	if err := store.QueryRowContext(context.Background(), `SELECT value_enc, version, updated_by FROM secrets WHERE key = ?`, "server.database.password").Scan(&encrypted, &version, &updatedBy); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(encrypted, "enc:v1:") || strings.Contains(encrypted, "primary-secret") || version != 1 || updatedBy != manager.nodeID {
		t.Fatalf("seeded secret = %q version=%d updated_by=%q", encrypted, version, updatedBy)
	}
	plain, err := util.DecryptAtRest(config.GetGlobalConfig().Server.Security.EncryptionKey, strings.TrimPrefix(encrypted, "enc:v1:"))
	if err != nil {
		t.Fatal(err)
	}
	var value string
	if err := json.Unmarshal([]byte(plain), &value); err != nil || value != "primary-secret" {
		t.Fatalf("decrypted secret = %q, err=%v", value, err)
	}

	if err := config.WriteSecret("server.database.password", "rotated-secret"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SyncSecrets(); err != nil {
		t.Fatalf("primary SyncSecrets() after local change error = %v", err)
	}
	if err := store.QueryRowContext(context.Background(), `SELECT value_enc, version FROM secrets WHERE key = ?`, "server.database.password").Scan(&encrypted, &version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("updated secret version = %d, want 2", version)
	}

	if err := config.DeleteSecret("server.database.password"); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.currentState = NodeStateSecondary
	manager.nodeID = "node-secondary"
	manager.secretSnapshot = nil
	manager.mu.Unlock()
	if err := manager.SyncSecrets(); err != nil {
		t.Fatalf("secondary SyncSecrets() error = %v", err)
	}
	stored, exists, err := config.ReadSecretValue("server.database.password")
	if err != nil || !exists || stored != "rotated-secret" {
		t.Fatalf("secondary secret = %v exists=%t err=%v", stored, exists, err)
	}
}

func TestSyncSecretsRejectsMissingEncryptionKeyAndUnsupportedCiphertext(t *testing.T) {
	manager, store := setupClusterSecretSync(t)
	cfg := config.GetGlobalConfig()
	cfg.Server.Security.EncryptionKey = ""
	config.SetGlobalConfig(cfg)
	if err := manager.SyncSecrets(); err == nil || !strings.Contains(err.Error(), "encryption_key") {
		t.Fatalf("SyncSecrets() without an encryption key error = %v", err)
	}

	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	config.SetGlobalConfig(cfg)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO secrets (key,value_enc,version,updated_by) VALUES (?,?,?,?)`, "server.database.password", "invalid", 1, "node-primary"); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.currentState = NodeStateSecondary
	manager.mu.Unlock()
	if err := manager.SyncSecrets(); err == nil || !strings.Contains(err.Error(), "unsupported ciphertext") {
		t.Fatalf("SyncSecrets() with unsupported ciphertext error = %v", err)
	}
}
