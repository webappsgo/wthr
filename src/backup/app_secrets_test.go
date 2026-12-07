package backup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/database"
)

func TestBackupExportsAndRestoreReplacesAppSecrets(t *testing.T) {
	configDir := t.TempDir()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openBackupSecretStore(t)
	if _, err := store.ExecContext(t.Context(), `INSERT INTO app_secrets (name, value, version, updated_at) VALUES (?, ?, ?, ?)`, "installation_secret", "backup-value", 7, "2026-11-26T00:00:00Z"); err != nil {
		t.Fatal(err)
	}

	svc := New(configDir, dataDir)
	archivePath := filepath.Join(t.TempDir(), "backup.tar.gz")
	if _, _, err := svc.CreateBackupArchive(BackupOptions{ConfigDir: configDir, DataDir: dataDir, ServerDB: store, OutputPath: archivePath}); err != nil {
		t.Fatalf("CreateBackupArchive(): %v", err)
	}
	archive, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	secrets, found, err := extractAppSecrets(archive)
	if err != nil {
		t.Fatalf("extractAppSecrets(): %v", err)
	}
	if !found || len(secrets) != 1 || secrets[0].Name != "installation_secret" || secrets[0].Value != "backup-value" || secrets[0].Version != 7 {
		t.Fatalf("exported application secrets = %#v, found=%t", secrets, found)
	}
	if _, err := store.ExecContext(t.Context(), `UPDATE app_secrets SET value = ?, version = ? WHERE name = ?`, "destination-value", 2, "installation_secret"); err != nil {
		t.Fatal(err)
	}

	restoredConfigDir := t.TempDir()
	restoredDataDir := t.TempDir()
	if err := svc.Restore(RestoreOptions{BackupPath: archivePath, ConfigDir: restoredConfigDir, DataDir: restoredDataDir, ServerDB: store}); err != nil {
		t.Fatalf("Restore(): %v", err)
	}
	var gotValue string
	var gotVersion int64
	if err := store.QueryRowContext(t.Context(), `SELECT value, version FROM app_secrets WHERE name = ?`, "installation_secret").Scan(&gotValue, &gotVersion); err != nil {
		t.Fatal(err)
	}
	if gotValue != "backup-value" || gotVersion != 7 {
		t.Fatalf("restored secret = (%q, %d), want (%q, 7)", gotValue, gotVersion, "backup-value")
	}
}

func TestApplyPendingAppSecretsImportsAndRemovesSnapshot(t *testing.T) {
	configDir := t.TempDir()
	store := openBackupSecretStore(t)
	data, err := json.Marshal([]appSecretBackupRow{{Name: "installation_secret", Value: "restored", Version: 4}})
	if err != nil {
		t.Fatal(err)
	}
	pendingPath := filepath.Join(configDir, ".app_secrets.restore.json")
	if err := os.WriteFile(pendingPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ApplyPendingAppSecrets(configDir, store); err != nil {
		t.Fatalf("ApplyPendingAppSecrets(): %v", err)
	}
	var value string
	if err := store.QueryRowContext(t.Context(), `SELECT value FROM app_secrets WHERE name = ?`, "installation_secret").Scan(&value); err != nil {
		t.Fatal(err)
	}
	if value != "restored" {
		t.Fatalf("restored value = %q, want restored", value)
	}
	if _, err := os.Stat(pendingPath); !os.IsNotExist(err) {
		t.Fatalf("pending payload remains after import, stat err = %v", err)
	}
}

func openBackupSecretStore(t *testing.T) *database.Store {
	t.Helper()
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatalf("OpenSQLite(): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.ExecContext(t.Context(), database.ServerSchema); err != nil {
		t.Fatalf("create server schema: %v", err)
	}
	return store
}
