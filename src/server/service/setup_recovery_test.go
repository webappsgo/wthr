package service

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
	_ "modernc.org/sqlite"
)

func setupRecoveryStore(t *testing.T) *database.Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open recovery test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close recovery test database: %v", err)
		}
	})
	return database.NewStore(db)
}

func TestRecoverPrimaryCredentialsRejectsUnavailableDependencies(t *testing.T) {
	tests := []struct {
		name    string
		service *SetupRecoveryService
	}{
		{name: "nil service"},
		{name: "missing users database", service: &SetupRecoveryService{ServerDB: database.NewStore(nil)}},
		{name: "missing server database", service: &SetupRecoveryService{UsersDB: database.NewStore(nil)}},
		{name: "missing audit logger", service: &SetupRecoveryService{UsersDB: database.NewStore(nil), ServerDB: database.NewStore(nil)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.service.RecoverPrimaryCredentials(context.Background(), t.TempDir(), "NewPassword123!", "127.0.0.1"); err == nil {
				t.Fatal("RecoverPrimaryCredentials() error = nil, want unavailable dependencies error")
			}
		})
	}
}

func TestRecoverPrimaryCredentialsRequiresCredentialsRecoveryMarker(t *testing.T) {
	configDir := t.TempDir()
	if err := util.SaveSetupToken(configDir, "pending-first-run-token"); err != nil {
		t.Fatalf("save first-run setup token: %v", err)
	}
	auditLogger, err := NewAuditLogger(t.TempDir())
	if err != nil {
		t.Fatalf("create audit logger: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })
	store := setupRecoveryStore(t)
	recovery := &SetupRecoveryService{UsersDB: store, ServerDB: store, Audit: auditLogger}

	if _, err := recovery.RecoverPrimaryCredentials(context.Background(), configDir, "NewPassword123!", "127.0.0.1"); !errors.Is(err, ErrSetupRecoveryOrder) {
		t.Fatalf("RecoverPrimaryCredentials() error = %v, want %v", err, ErrSetupRecoveryOrder)
	}
}

func TestRecoverPrimaryCredentialsValidatesPasswordBeforeDatabaseAccess(t *testing.T) {
	configDir := t.TempDir()
	if err := util.SaveCredentialRecoverySetupToken(configDir, "credentials-recovery-token", false); err != nil {
		t.Fatalf("save credentials recovery marker: %v", err)
	}
	auditLogger, err := NewAuditLogger(t.TempDir())
	if err != nil {
		t.Fatalf("create audit logger: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })
	store := setupRecoveryStore(t)
	recovery := &SetupRecoveryService{UsersDB: store, ServerDB: store, Audit: auditLogger}

	if _, err := recovery.RecoverPrimaryCredentials(context.Background(), configDir, "short", "127.0.0.1"); err == nil || errors.Is(err, ErrSetupRecoveryOrder) {
		t.Fatalf("RecoverPrimaryCredentials() error = %v, want password policy error", err)
	}
	if scope, err := util.SetupTokenRecoveryScope(configDir); err != nil || scope != "credentials" {
		t.Fatalf("recovery marker after password rejection = %q, err=%v; want marker preserved", scope, err)
	}
}

func TestRecoverPrimaryCredentialsRecordsReferenceAndCompletes(t *testing.T) {
	usersStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	if _, err := usersStore.DB().Exec(database.UsersSchema); err != nil {
		_ = usersStore.Close()
		t.Fatalf("create users schema: %v", err)
	}
	serverStore, err := database.OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		_ = usersStore.Close()
		t.Fatalf("open server database: %v", err)
	}
	if _, err := serverStore.DB().Exec(database.ServerSchema); err != nil {
		_ = usersStore.Close()
		_ = serverStore.Close()
		t.Fatalf("create server schema: %v", err)
	}
	t.Cleanup(func() {
		if err := serverStore.Close(); err != nil {
			t.Errorf("close server database: %v", err)
		}
		if err := usersStore.Close(); err != nil {
			t.Errorf("close users database: %v", err)
		}
	})
	oldPassword := "OldSecurePassword123!"
	oldHash, err := model.HashPassword(oldPassword)
	if err != nil {
		t.Fatalf("hash old password: %v", err)
	}
	if _, err := usersStore.DB().Exec(`INSERT INTO admins (id,username,email,password_hash,is_super_admin,is_active) VALUES (1,'primary','primary@example.test',?,1,1)`, oldHash); err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	if _, err := serverStore.DB().Exec(`INSERT INTO admin_sessions (id,token_hash,admin_id,ip_address,expires_at) VALUES ('primary-session','session-hash',1,'127.0.0.1',?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatalf("create primary admin session: %v", err)
	}
	configDir := t.TempDir()
	recoveryToken := "credentials-recovery-token"
	if err := util.SaveCredentialRecoverySetupToken(configDir, recoveryToken, true); err != nil {
		t.Fatalf("save credentials recovery marker: %v", err)
	}
	auditDir := t.TempDir()
	auditLogger, err := NewAuditLogger(auditDir)
	if err != nil {
		t.Fatalf("create audit logger: %v", err)
	}
	defer func() {
		if err := auditLogger.Close(); err != nil {
			t.Errorf("close audit logger: %v", err)
		}
	}()
	recovery := &SetupRecoveryService{UsersDB: usersStore, ServerDB: serverStore, Audit: auditLogger}
	newPassword := "NewSecurePassword456!"
	profileToken, err := recovery.RecoverPrimaryCredentials(context.Background(), configDir, newPassword, "192.0.2.10")
	if err != nil {
		t.Fatalf("RecoverPrimaryCredentials: %v", err)
	}
	if profileToken == "" {
		t.Fatal("RecoverPrimaryCredentials returned an empty profile token")
	}
	if util.SetupTokenExists(configDir) {
		t.Fatal("successful recovery left the recovery marker")
	}
	var newHash string
	if err := usersStore.DB().QueryRow(`SELECT password_hash FROM admins WHERE id=1`).Scan(&newHash); err != nil {
		t.Fatalf("read recovered password hash: %v", err)
	}
	if valid, err := model.VerifyPassword(newPassword, newHash); err != nil || !valid {
		t.Fatalf("new primary password validation = (%t, %v), want (true, nil)", valid, err)
	}
	var sessions, profileTokens int
	if err := serverStore.DB().QueryRow(`SELECT COUNT(*) FROM admin_sessions WHERE admin_id=1`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("remaining primary sessions = %d, error %v", sessions, err)
	}
	if err := usersStore.DB().QueryRow(`SELECT COUNT(*) FROM tokens WHERE owner_type='admin' AND owner_id=1 AND name='profile'`).Scan(&profileTokens); err != nil || profileTokens != 1 {
		t.Fatalf("profile token rows = %d, error %v", profileTokens, err)
	}
	auditBytes, err := os.ReadFile(filepath.Join(auditDir, "audit.log"))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	audit := string(auditBytes)
	recoveryRef := util.HashSetupToken(recoveryToken)[:12]
	for _, event := range []string{"admin.credentials_recovered", "admin.restore_verified"} {
		if !strings.Contains(audit, event) {
			t.Errorf("audit log is missing %s", event)
		}
	}
	if !strings.Contains(audit, `"recovery_ref":"`+recoveryRef+`"`) {
		t.Errorf("audit log is missing the recovery reference %q", recoveryRef)
	}
}

func TestResetPrimaryMFAIsAuditedAndPreservesAccount(t *testing.T) {
	store := setupRecoveryStore(t)
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatalf("create users schema: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO admins (id,username,email,password_hash,is_super_admin,is_active) VALUES (1,'primary','primary@example.test','hash',1,1)`); err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO totp_secrets (user_type,user_id,secret,state) VALUES ('admin',1,'secret','active')`); err != nil {
		t.Fatalf("create TOTP secret: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO passkeys (id,credential_id,user_type,user_id,name,public_key,rp_id,credential_json) VALUES ('key-1','credential-1','admin',1,'key','public','example.test','{}')`); err != nil {
		t.Fatalf("create passkey: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO recovery_keys (user_type,user_id,set_id,key_hash,state) VALUES ('admin',1,'set-1','hash','active')`); err != nil {
		t.Fatalf("create recovery key: %v", err)
	}
	if _, err := store.DB().Exec(`INSERT INTO recovery_acknowledgements (id_hash,user_type,user_id,credential_kind,credential_id,set_id,expires_at) VALUES ('ack-1','admin',1,'passkey','key-1','set-1',?)`, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatalf("create recovery acknowledgement: %v", err)
	}
	auditDir := t.TempDir()
	auditLogger, err := NewAuditLogger(auditDir)
	if err != nil {
		t.Fatalf("create audit logger: %v", err)
	}
	defer func() {
		if err := auditLogger.Close(); err != nil {
			t.Errorf("close audit logger: %v", err)
		}
	}()
	recovery := &SetupRecoveryService{UsersDB: store, Audit: auditLogger}
	if err := recovery.ResetPrimaryMFA(context.Background(), ""); err != nil {
		t.Fatalf("ResetPrimaryMFA: %v", err)
	}
	for _, table := range []string{"totp_secrets", "passkeys", "recovery_keys", "recovery_acknowledgements"} {
		var count int
		if err := store.DB().QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE user_type='admin' AND user_id=1`).Scan(&count); err != nil || count != 0 {
			t.Errorf("%s rows = %d, error %v; want zero", table, count, err)
		}
	}
	var username string
	if err := store.DB().QueryRow(`SELECT username FROM admins WHERE id=1`).Scan(&username); err != nil || username != "primary" {
		t.Fatalf("primary admin after MFA recovery = %q, error %v", username, err)
	}
	auditBytes, err := os.ReadFile(filepath.Join(auditDir, "audit.log"))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	audit := string(auditBytes)
	if !strings.Contains(audit, `"event":"admin.mfa_recovered"`) || !strings.Contains(audit, `"id":"root"`) || !strings.Contains(audit, `"username":"primary"`) {
		t.Fatalf("MFA recovery audit entry does not identify root and the primary admin: %s", audit)
	}
}

func TestResetPrimaryMFARejectsMissingDependenciesAndAdmin(t *testing.T) {
	if err := (*SetupRecoveryService)(nil).ResetPrimaryMFA(context.Background(), ""); err == nil {
		t.Fatal("ResetPrimaryMFA accepted a nil service")
	}
	store := setupRecoveryStore(t)
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatalf("create users schema: %v", err)
	}
	auditLogger, err := NewAuditLogger(t.TempDir())
	if err != nil {
		t.Fatalf("create audit logger: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })
	recovery := &SetupRecoveryService{UsersDB: store, Audit: auditLogger}
	if err := recovery.ResetPrimaryMFA(context.Background(), ""); err == nil {
		t.Fatal("ResetPrimaryMFA succeeded without an active primary administrator")
	}
}
