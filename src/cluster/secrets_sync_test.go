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
	if err := config.WriteSecret("db.password", "primary-secret"); err != nil {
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
	if err := store.QueryRowContext(context.Background(), `SELECT value_enc, version, updated_by FROM srv_secrets WHERE key = ?`, "db.password").Scan(&encrypted, &version, &updatedBy); err != nil {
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

	if err := config.WriteSecret("db.password", "rotated-secret"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SyncSecrets(); err != nil {
		t.Fatalf("primary SyncSecrets() after local change error = %v", err)
	}
	if err := store.QueryRowContext(context.Background(), `SELECT value_enc, version FROM srv_secrets WHERE key = ?`, "db.password").Scan(&encrypted, &version); err != nil {
		t.Fatal(err)
	}
	if version != 2 {
		t.Fatalf("updated secret version = %d, want 2", version)
	}

	if err := config.DeleteSecret("db.password"); err != nil {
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
	stored, exists, err := config.ReadSecretValue("db.password")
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
	if _, err := store.ExecContext(context.Background(), `INSERT INTO srv_secrets (key,value_enc,version,updated_by) VALUES (?,?,?,?)`, "db.password", "invalid", 1, "node-primary"); err != nil {
		t.Fatal(err)
	}
	manager.mu.Lock()
	manager.currentState = NodeStateSecondary
	manager.mu.Unlock()
	if err := manager.SyncSecrets(); err == nil || !strings.Contains(err.Error(), "unsupported ciphertext") {
		t.Fatalf("SyncSecrets() with unsupported ciphertext error = %v", err)
	}
}

func TestSyncSecretsMigratesLegacyTableAdditively(t *testing.T) {
	manager, store := setupClusterSecretSync(t)
	legacy, err := util.EncryptAtRest(config.GetGlobalConfig().Server.Security.EncryptionKey, `"legacy-value"`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(context.Background(), `CREATE TABLE secrets (key VARCHAR(512) PRIMARY KEY, value_enc TEXT NOT NULL, version BIGINT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(context.Background(), `INSERT INTO secrets (key,value_enc,version,updated_by) VALUES (?,?,?,?)`, "db.password", "enc:v1:"+legacy, 4, "legacy-node"); err != nil {
		t.Fatal(err)
	}
	if err := manager.SyncSecrets(); err != nil {
		t.Fatal(err)
	}
	var value string
	var version int64
	var actor string
	if err := store.QueryRowContext(context.Background(), `SELECT value_enc,version,updated_by FROM srv_secrets WHERE key = ?`, "db.password").Scan(&value, &version, &actor); err != nil {
		t.Fatal(err)
	}
	if value != "enc:v1:"+legacy || version != 4 || actor != "legacy-node" {
		t.Fatalf("migrated row = %q, %d, %q", value, version, actor)
	}
	var legacyCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM secrets`).Scan(&legacyCount); err != nil || legacyCount != 1 {
		t.Fatalf("legacy table was destructively removed: count=%d err=%v", legacyCount, err)
	}
}

func TestSyncSecretsAppliesPendingEncryptionKeyRotation(t *testing.T) {
	manager, store := setupClusterSecretSync(t)
	manager.currentState = NodeStateSecondary
	oldKey := config.GetGlobalConfig().Server.Security.EncryptionKey
	newKey := base64.StdEncoding.EncodeToString([]byte("abcdef0123456789abcdef0123456789"))
	encodedNewKey, err := json.Marshal(newKey)
	if err != nil {
		t.Fatal(err)
	}
	sealedRotation, err := util.EncryptAtRest(oldKey, string(encodedNewKey))
	if err != nil {
		t.Fatal(err)
	}
	sealedRegular, err := util.EncryptAtRest(newKey, `"shared-value"`)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct {
		name, value string
		version     int
	}{
		{"security.encryption_key_rotation", "enc:v1:" + sealedRotation, 2},
		{"db.password", "enc:v1:" + sealedRegular, 1},
	} {
		if _, err := store.ExecContext(context.Background(), `INSERT INTO srv_secrets (key,value_enc,version,updated_by) VALUES (?,?,?,?)`, row.name, row.value, row.version, "node-primary"); err != nil {
			t.Fatal(err)
		}
	}
	if err := manager.SyncSecrets(); err != nil {
		t.Fatal(err)
	}
	if cfg := config.GetGlobalConfig(); cfg.Server.Security.EncryptionKey != newKey || cfg.Server.Security.EncryptionKeyVersion != 2 {
		t.Fatalf("applied encryption key version = %d", cfg.Server.Security.EncryptionKeyVersion)
	}
	var rotationRowCount int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM srv_secrets WHERE key = ?`, "security.encryption_key_rotation").Scan(&rotationRowCount); err != nil {
		t.Fatal(err)
	}
	if rotationRowCount != 1 {
		t.Fatal("a secondary removed the rotation row before the primary observed cluster convergence")
	}
}
