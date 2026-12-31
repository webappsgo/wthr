package service

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/util"
)

// encryptionRotationFixture builds both databases, a config holding a key and a CONFIG_DIR scratch directory.
func encryptionRotationFixture(t *testing.T) (*EncryptionKeyRotator, *SecurityReportStore, string) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ddb, err := database.InitDualDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ddb.GetUsersStore().DB().Exec(`INSERT OR IGNORE INTO server_roles (id, name) VALUES (3, 'user')`); err != nil {
		t.Fatalf("seed regular user role: %v", err)
	}
	t.Cleanup(func() { _ = ddb.Close() })

	key, err := newEncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = key
	cfg.Server.Security.EncryptionKeyVersion = 1
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() {
		config.SetGlobalConfig(previous)
		util.SetPreviousEncryptionKeyProvider(nil)
	})

	rotator := &EncryptionKeyRotator{ServerDB: ddb.GetServerStore(), UsersDB: ddb.GetUsersStore()}
	rotator.InstallGraceReads()
	reports := &SecurityReportStore{Store: ddb.GetServerStore(), EncryptionKey: key}
	return rotator, reports, key
}

func TestEncryptionRotationAuditIntentRecoversAfterInterruptedRebase(t *testing.T) {
	rotator, _, _ := encryptionRotationFixture(t)
	insertRotationTOTP(t, rotator, "broken-admin", "admin", "not-encrypted")
	rotator.Actor = "admin-user"
	rotator.Reason = "scheduled maintenance"
	rotator.Source = "192.0.2.4"
	if err := rotator.Rotate(); err == nil {
		t.Fatal("rotation with an undecryptable row succeeded")
	}
	if _, err := rotator.UsersDB.Exec(`DELETE FROM totp_secrets WHERE user_type = 'admin' AND user_id = (SELECT id FROM admins WHERE username = 'broken-admin')`); err != nil {
		t.Fatal(err)
	}
	var got secret.RotationIntent
	var recovered bool
	secret.SetRotationAuditHook(func(intent secret.RotationIntent, wasRecovered bool) error {
		got, recovered = intent, wasRecovered
		return nil
	})
	t.Cleanup(func() { secret.SetRotationAuditHook(nil) })
	if err := rotator.FinishUnfinishedRebase(); err != nil {
		t.Fatal(err)
	}
	if !recovered || got.Name != "encryption_key" || got.Actor != "admin-user" || got.Reason != "scheduled maintenance" || got.Source != "192.0.2.4" || got.Event != "security.encryption_key_rotated" {
		t.Fatalf("recovered audit = %#v, recovered=%v", got, recovered)
	}
}

func TestClusterEncryptionRotationKeyIsWrappedUnderPreviousKey(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	newKey, err := newEncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := rotator.ServerDB.Write(context.Background(), func(tx *sql.Tx) error {
		return writeClusterEncryptionKeyRotationTx(tx, oldKey, newKey, 2, "node-primary")
	}); err != nil {
		t.Fatal(err)
	}
	var stored string
	var version int
	var updatedBy string
	if err := rotator.ServerDB.QueryRowContext(context.Background(), `SELECT value_enc,version,updated_by FROM srv_secrets WHERE key = ?`, "security.encryption_key_rotation").Scan(&stored, &version, &updatedBy); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(stored, "enc:v1:") || strings.Contains(stored, newKey) || version != 2 || updatedBy != "node-primary" {
		t.Fatalf("rotation row = %q version=%d updated_by=%q", stored, version, updatedBy)
	}
	plain, err := util.DecryptAtRest(oldKey, strings.TrimPrefix(stored, "enc:v1:"))
	if err != nil || plain != newKey {
		t.Fatalf("old key decrypted rotation value = %q, err=%v", plain, err)
	}
}

func insertRotationTOTP(t *testing.T, rotator *EncryptionKeyRotator, username, userType, secret string) {
	t.Helper()
	var insertAccount string
	if userType == "admin" {
		insertAccount = `INSERT INTO admins (username, email, password) VALUES (?, ?, 'x')`
	} else {
		insertAccount = `INSERT INTO users (username, email, password) VALUES (?, ?, 'x')`
	}
	if _, err := rotator.UsersDB.Exec(insertAccount, username, username+"@example.com"); err != nil {
		t.Fatalf("insert %s account: %v", userType, err)
	}
	var userID int64
	var query string
	if userType == "admin" {
		query = `SELECT id FROM admins WHERE username = ?`
	} else {
		query = `SELECT id FROM users WHERE username = ?`
	}
	if err := rotator.UsersDB.QueryRow(query, username).Scan(&userID); err != nil {
		t.Fatalf("read %s account ID: %v", userType, err)
	}
	if _, err := rotator.UsersDB.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES (?, ?, ?, 'active')`, userType, userID, secret); err != nil {
		t.Fatalf("insert canonical %s TOTP credential: %v", userType, err)
	}
}

func TestRotateEncryptionKeyReencryptsEveryDependentRow(t *testing.T) {
	rotator, reports, oldKey := encryptionRotationFixture(t)
	backupPassword, err := util.EncryptAtRest(oldKey, "backup-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSecret("backup.encryption.password", backupPassword); err != nil {
		t.Fatal(err)
	}

	sealedSecret, err := util.EncryptAtRest(oldKey, "JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	insertRotationTOTP(t, rotator, "alice", "user", sealedSecret)
	adminTOTPSecret, err := util.EncryptAtRest(oldKey, "JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	insertRotationTOTP(t, rotator, "admin", "admin", adminTOTPSecret)
	trackingID, _, err := reports.Create("a1b2c3d4e5f60718", sampleReport(), ReportContact{Name: "Ada", Email: "ada@example.com"})
	if err != nil {
		t.Fatal(err)
	}

	if err := rotator.Rotate(); err != nil {
		t.Fatalf("rotation failed: %v", err)
	}

	cfg := config.GetGlobalConfig()
	newKey := cfg.Server.Security.EncryptionKey
	if newKey == oldKey || cfg.Server.Security.EncryptionKeyVersion != 2 {
		t.Fatalf("the key must change and its version increment, got version %d", cfg.Server.Security.EncryptionKeyVersion)
	}

	var storedSecret string
	if err := rotator.UsersDB.QueryRow(`SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = (SELECT id FROM users WHERE username = 'alice')`).Scan(&storedSecret); err != nil {
		t.Fatal(err)
	}
	if plain, err := util.DecryptAtRest(newKey, storedSecret); err != nil || plain != "JBSWY3DPEHPK3PXP" {
		t.Errorf("the 2FA secret must now open under the new key, got %q, %v", plain, err)
	}
	if _, err := util.DecryptAtRest(oldKey, storedSecret); err == nil {
		t.Error("the 2FA secret must no longer open under the old key")
	}
	var storedAdminTOTPSecret string
	if err := rotator.UsersDB.QueryRow(`SELECT secret FROM totp_secrets WHERE user_type = 'admin' AND user_id = (SELECT id FROM admins WHERE username = 'admin')`).Scan(&storedAdminTOTPSecret); err != nil {
		t.Fatal(err)
	}
	if plain, err := util.DecryptAtRest(newKey, storedAdminTOTPSecret); err != nil || plain != "JBSWY3DPEHPK3PXP" {
		t.Errorf("the admin TOTP secret must now open under the new key, got %q, %v", plain, err)
	}
	if _, err := util.DecryptAtRest(oldKey, storedAdminTOTPSecret); err == nil {
		t.Error("the admin TOTP secret must no longer open under the old key")
	}

	reports.EncryptionKey = newKey
	report, contact, err := reports.Body(trackingID)
	if err != nil || report == nil || contact == nil || contact.Email != "ada@example.com" {
		t.Errorf("the report body and contact must read back under the new key, got %v, %v, %v", report, contact, err)
	}

	if pending, err := rotator.PendingRows(); err != nil || pending != 0 {
		t.Errorf("nothing may be left to re-encrypt, got %d, %v", pending, err)
	}
	if rotator.PreviousKey() != oldKey {
		t.Error("the previous key must stay readable during the grace period")
	}
	storedBackupPassword, err := config.ReadBackupEncryptionPassword()
	if err != nil {
		t.Fatal(err)
	}
	if plain, err := util.DecryptAtRest(newKey, storedBackupPassword); err != nil || plain != "backup-password" {
		t.Errorf("the scheduled-backup password must be re-encrypted under the new key, got %q, %v", plain, err)
	}
}

func TestGraceReadsOpenARowThatStillUsesThePreviousKey(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	sealed, _ := util.EncryptAtRest(oldKey, "legacy")
	if err := rotator.Rotate(); err != nil {
		t.Fatal(err)
	}
	newKey := config.GetGlobalConfig().Server.Security.EncryptionKey

	plain, usedPrevious, err := util.DecryptAtRestGrace(newKey, sealed)
	if err != nil || plain != "legacy" || !usedPrevious {
		t.Errorf("a value sealed before the rotation must open through the grace read, got %q %v %v", plain, usedPrevious, err)
	}
}

func TestSecondRotationIsRefusedWhileRowsAreStillOnThePreviousKey(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	if err := rotator.Rotate(); err != nil {
		t.Fatal(err)
	}
	currentKey, _, err := currentEncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	clusterCiphertext, err := util.EncryptAtRest(currentKey, `"cluster-secret"`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotator.ServerDB.Exec(`INSERT INTO srv_secrets (key, value_enc, version, updated_by) VALUES (?, ?, 1, ?)`, "db.password", "enc:v1:"+clusterCiphertext, "node-a"); err != nil {
		t.Fatalf("insert cluster secret: %v", err)
	}

	// A row sealed under the previous key and not yet re-encrypted blocks a second rotation
	stale, _ := util.EncryptAtRest(oldKey, "still-old")
	insertRotationTOTP(t, rotator, "bob", "user", stale)
	staleAdminTOTP, err := util.EncryptAtRest(oldKey, "JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	insertRotationTOTP(t, rotator, "stale-admin", "admin", staleAdminTOTP)
	if pending, err := rotator.PendingRows(); err != nil || pending != 2 {
		t.Fatalf("pending user and admin secrets = %d, %v; want 2", pending, err)
	}
	if err := rotator.Rotate(); err != ErrEncryptionRotationPending {
		t.Fatalf("err = %v, want ErrEncryptionRotationPending", err)
	}

	if err := rotator.FinishUnfinishedRebase(); err != nil {
		t.Fatal(err)
	}
	if err := rotator.Rotate(); err != nil {
		t.Errorf("once every row is on the current key a rotation must work, got %v", err)
	}
}

func TestRebaseAdminTOTPRejectsUndecryptableSecret(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	newKey, err := newEncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	insertRotationTOTP(t, rotator, "broken-admin", "admin", "not-an-encrypted-secret")
	if err := rotator.Rebase(oldKey, newKey); err == nil {
		t.Fatal("Rebase accepted an admin TOTP secret that neither key can decrypt")
	}
	var stored string
	if err := rotator.UsersDB.QueryRow(`SELECT secret FROM totp_secrets WHERE user_type = 'admin' AND user_id = (SELECT id FROM admins WHERE username = 'broken-admin')`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != "not-an-encrypted-secret" {
		t.Fatalf("failed rebase changed stored admin TOTP secret to %q", stored)
	}
}

func TestRebaseReencryptsClusterSecrets(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	newKey, err := newEncryptionKey()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := util.EncryptAtRest(oldKey, `"secret-value"`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rotator.ServerDB.Exec(`INSERT INTO srv_secrets (key, value_enc, version, updated_by) VALUES (?, ?, 1, ?)`, "db.password", "enc:v1:"+sealed, "node-a"); err != nil {
		t.Fatalf("insert cluster secret: %v", err)
	}
	if err := rotator.rebaseClusterSecrets(oldKey, newKey); err != nil {
		t.Fatalf("rebase cluster secrets: %v", err)
	}
	var stored string
	var version int64
	if err := rotator.ServerDB.QueryRow(`SELECT value_enc, version FROM srv_secrets WHERE key = ?`, "db.password").Scan(&stored, &version); err != nil {
		t.Fatal(err)
	}
	body, ok := strings.CutPrefix(stored, "enc:v1:")
	if !ok {
		t.Fatalf("ciphertext prefix missing: %q", stored)
	}
	if plain, err := util.DecryptAtRest(newKey, body); err != nil || plain != `"secret-value"` {
		t.Fatalf("new key decrypt = %q, %v", plain, err)
	}
	if _, err := util.DecryptAtRest(oldKey, body); err == nil {
		t.Fatal("old key still decrypts cluster secret")
	}
	if version != 2 {
		t.Fatalf("version = %d, want 2", version)
	}
}

func TestRetireExpiredRemovesThePreviousKeyAfterTheGracePeriod(t *testing.T) {
	rotator, _, _ := encryptionRotationFixture(t)
	if retired, err := rotator.RetireExpired(); err != nil || retired {
		t.Fatalf("nothing to retire before any rotation, got %v, %v", retired, err)
	}
	if err := rotator.Rotate(); err != nil {
		t.Fatal(err)
	}
	if retired, _ := rotator.RetireExpired(); retired {
		t.Fatal("a previous key inside its grace period must stay")
	}

	if err := rotator.writeRow(encryptionKeyUntilRow, "2000-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if retired, err := rotator.RetireExpired(); err != nil || !retired {
		t.Fatalf("an expired previous key must be retired, got %v, %v", retired, err)
	}
	if rotator.PreviousKey() != "" {
		t.Error("a retired previous key must no longer be returned")
	}
}

func TestRotateEncryptionKeyNeedsAConfiguredKey(t *testing.T) {
	rotator, _, _ := encryptionRotationFixture(t)
	config.GetGlobalConfig().Server.Security.EncryptionKey = ""
	if err := rotator.Rotate(); err != ErrEncryptionKeyUnavailable {
		t.Errorf("err = %v, want ErrEncryptionKeyUnavailable", err)
	}
}

func TestRotateEncryptionKeyIgnoresClusterRowsWithoutRemotePrimary(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	configDir := os.Getenv("CONFIG_DIR")
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := rotator.ServerDB.Exec(`CREATE TABLE cluster_nodes (node_id TEXT PRIMARY KEY, address TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'secondary', last_heartbeat DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, is_healthy INTEGER NOT NULL DEFAULT 1, created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"node-a", "node-b", "node-c"} {
		if _, err := rotator.ServerDB.Exec(`INSERT INTO cluster_nodes (node_id, address) VALUES (?, ?)`, id, id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := rotator.ServerDB.Exec(`INSERT INTO server_nodes (id, node_id, hostname, status, last_heartbeat) VALUES ('node-a', 'node-a', 'node-a', 'healthy', ?)`, time.Now().UTC().Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"node-b", "node-c"} {
		if _, err := rotator.ServerDB.Exec(`INSERT INTO server_nodes (id, node_id, hostname, status, last_heartbeat) VALUES (?, ?, ?, 'offline', ?)`, id, id, id, time.Now().UTC().Add(-10*time.Minute).Format("2006-01-02 15:04:05")); err != nil {
			t.Fatal(err)
		}
	}
	if err := rotator.Rotate(); err != nil {
		t.Fatalf("local SQLite rotation must not use cluster quorum state: %v", err)
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || cfg.Server.Security.EncryptionKey == oldKey || cfg.Server.Security.EncryptionKeyVersion != 2 {
		t.Fatal("local SQLite key rotation did not complete")
	}
	if _, err := rotator.readRow(encryptionKeyPreviousRow); err != nil {
		t.Fatalf("previous-key row after rotation: %v", err)
	}
}

func TestRotateEncryptionKeyReencryptsDNSCredentials(t *testing.T) {
	rotator, _, oldKey := encryptionRotationFixture(t)
	if err := os.WriteFile(filepath.Join(os.Getenv("CONFIG_DIR"), "server.yml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	sealed, err := util.SealDNSCredential(oldKey, "dns-token")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.GetGlobalConfig()
	cfg.Server.SSL.LetsEncrypt.DNSProvider = "cloudflare"
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = map[string]string{"CF_DNS_API_TOKEN": sealed}
	if err := config.WriteSecret("ssl.letsencrypt.dns.credentials.CF_DNS_API_TOKEN", sealed); err != nil {
		t.Fatal(err)
	}

	if err := rotator.Rotate(); err != nil {
		t.Fatalf("rotation failed: %v", err)
	}

	cfg = config.GetGlobalConfig()
	newKey := cfg.Server.Security.EncryptionKey
	if newKey == oldKey {
		t.Fatal("rotation did not replace the configured key")
	}
	stored := cfg.Server.SSL.LetsEncrypt.DNSCredentials["CF_DNS_API_TOKEN"]
	if stored == sealed {
		probe := map[string]string{"CF_DNS_API_TOKEN": sealed}
		probeChanged, probeErr := util.RebaseDNSCredentials(oldKey, newKey, probe)
		t.Fatalf("rotation left DNS ciphertext unchanged (utility probe changed=%t, error=%v)", probeChanged, probeErr)
	}
	plain, _, err := util.OpenDNSCredential(newKey, stored)
	if err != nil || plain != "dns-token" {
		t.Errorf("the credential must open under the new key, got %q, %v", plain, err)
	}
	if _, err := util.DecryptAtRest(oldKey, strings.TrimPrefix(stored, util.DNSCredentialPrefix)); err == nil {
		t.Errorf("the rotated DNS credential still opens under the old key (same-key=%t, unchanged=%t, prefix=%t)", newKey == oldKey, stored == sealed, strings.HasPrefix(stored, util.DNSCredentialPrefix))
	}
	file, err := os.ReadFile(filepath.Join(os.Getenv("CONFIG_DIR"), "secrets.yml"))
	if err != nil || !strings.Contains(string(file), stored) {
		t.Errorf("secrets.yml must carry the re-encrypted value: %v", err)
	}
	if pending, err := rotator.PendingRows(); err != nil || pending != 0 {
		t.Errorf("nothing may be left to re-encrypt, got %d, %v", pending, err)
	}
}
