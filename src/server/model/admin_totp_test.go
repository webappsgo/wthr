package model

import (
	"bytes"
	"encoding/base64"
	"log"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

func TestAdminTOTPEnrollmentRecoveryAndDisable(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	if _, err := db.Exec(`INSERT INTO admins (username,email,password_hash) VALUES ('totp-admin','totp@example.test','hash')`); err != nil {
		t.Fatalf("insert admin: %v", err)
	}
	old := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(old) })
	const adminID = int64(1)
	secret, err := totp.Generate(totp.GenerateOpts{Issuer: "Test", AccountName: "admin"})
	if err != nil {
		t.Fatalf("generate secret: %v", err)
	}
	if err := StorePendingAdminTOTPSecret(store, adminID, secret.Secret()); err != nil {
		t.Fatalf("store secret: %v", err)
	}
	var stored string
	if err := db.QueryRow(`SELECT secret FROM totp_secrets WHERE user_type = 'admin' AND user_id = ?`, adminID).Scan(&stored); err != nil {
		t.Fatalf("read encrypted secret: %v", err)
	}
	if stored == secret.Secret() {
		t.Fatal("TOTP secret was stored in plaintext")
	}
	code, err := totp.GenerateCode(secret.Secret(), time.Now())
	if err != nil {
		t.Fatalf("generate TOTP code: %v", err)
	}
	keys, acknowledgementID, err := VerifyPendingAdminTOTP(store, adminID, code)
	if err != nil {
		t.Fatalf("verify pending TOTP: %v", err)
	}
	if len(keys) != 10 || acknowledgementID == "" {
		t.Fatalf("pending TOTP returned %d recovery keys and ack ID %q", len(keys), acknowledgementID)
	}
	status, err := AdminTOTPStatusFor(store, adminID)
	if err != nil || status.Enabled {
		t.Fatalf("TOTP became active before recovery acknowledgement: %+v err=%v", status, err)
	}
	if err := AcknowledgeAdminTOTP(store, adminID, "wrong-acknowledgement"); err == nil {
		t.Fatal("invalid recovery acknowledgement was accepted")
	}
	if err := AcknowledgeAdminTOTP(store, adminID, acknowledgementID); err != nil {
		t.Fatalf("acknowledge recovery keys: %v", err)
	}
	if err := AcknowledgeAdminTOTP(store, adminID, acknowledgementID); err == nil {
		t.Fatal("replayed recovery acknowledgement was accepted")
	}
	valid, err := VerifyAdminTOTP(store, adminID, code, false)
	if err != nil || !valid {
		t.Fatalf("verify TOTP: valid=%t err=%v", valid, err)
	}
	valid, err = VerifyAdminTOTP(store, adminID, keys[0], true)
	if err != nil || !valid {
		t.Fatalf("consume recovery key: valid=%t err=%v", valid, err)
	}
	valid, err = VerifyAdminTOTP(store, adminID, keys[0], true)
	if err != nil || valid {
		t.Fatalf("reused recovery key accepted: valid=%t err=%v", valid, err)
	}
	newKeys, err := RegenerateAdminRecoveryKeys(store, adminID)
	if err != nil || len(newKeys) != 10 {
		t.Fatalf("regenerate keys: count=%d err=%v", len(newKeys), err)
	}
	valid, err = VerifyAdminTOTP(store, adminID, code, false)
	if err != nil || !valid {
		t.Fatalf("verify after regeneration: valid=%t err=%v", valid, err)
	}
	if err := DisableAdminTOTP(store, adminID); err != nil {
		t.Fatalf("disable TOTP: %v", err)
	}
	status, err = AdminTOTPStatusFor(store, adminID)
	if err != nil || status.Enabled {
		t.Fatalf("expected disabled status: %+v err=%v", status, err)
	}
}

func TestAdminTOTPReadsPreviousEncryptionKeyDuringGrace(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	for _, admin := range []struct{ username, email string }{{"pending-grace", "pending-grace@example.test"}, {"active-grace", "active-grace@example.test"}} {
		if _, err := db.Exec(`INSERT INTO admins (username,email,password_hash) VALUES (?,?, 'hash')`, admin.username, admin.email); err != nil {
			t.Fatalf("insert admin %q: %v", admin.username, err)
		}
	}
	oldKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x11}, 32))
	newKey := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	oldConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = oldKey
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() {
		config.SetGlobalConfig(oldConfig)
		util.SetPreviousEncryptionKeyProvider(nil)
	})

	pendingSecret, err := totp.Generate(totp.GenerateOpts{Issuer: "Test", AccountName: "pending"})
	if err != nil {
		t.Fatal(err)
	}
	if err := StorePendingAdminTOTPSecret(store, 1, pendingSecret.Secret()); err != nil {
		t.Fatalf("store pending secret: %v", err)
	}
	activeSecret, err := totp.Generate(totp.GenerateOpts{Issuer: "Test", AccountName: "active"})
	if err != nil {
		t.Fatal(err)
	}
	sealedActive, err := util.EncryptAtRest(oldKey, activeSecret.Secret())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('admin', 2, ?, 'active')`, sealedActive); err != nil {
		t.Fatal(err)
	}

	config.GetGlobalConfig().Server.Security.EncryptionKey = newKey
	util.SetPreviousEncryptionKeyProvider(func() string { return oldKey })
	if got, err := PendingAdminTOTPSecret(store, 1); err != nil || got != pendingSecret.Secret() {
		t.Fatalf("pending TOTP secret after key rotation = %q, %v", got, err)
	}
	code, err := totp.GenerateCode(activeSecret.Secret(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	valid, err := VerifyAdminTOTP(store, 2, code, false)
	if err != nil || !valid {
		t.Fatalf("verify TOTP with previous encryption key = %t, %v", valid, err)
	}
}

func TestAdminTOTPDecryptFailureIsLogged(t *testing.T) {
	db := newModelUsersDB(t)
	store := database.NewStore(db)
	if _, err := db.Exec(`INSERT INTO admins (username,email,password_hash) VALUES ('broken-totp','broken@example.test','hash')`); err != nil {
		t.Fatal(err)
	}
	var adminID int64
	if err := db.QueryRow(`SELECT id FROM admins WHERE username = 'broken-totp'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state, pending_expires_at) VALUES ('admin', ?, 'invalid-ciphertext', 'pending_setup', ?)`, adminID, time.Now().Add(time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	oldConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x33}, 32))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })

	var output bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousWriter) })
	if _, err := PendingAdminTOTPSecret(store, adminID); err == nil {
		t.Fatal("invalid TOTP ciphertext unexpectedly decrypted")
	}
	if !bytes.Contains(output.Bytes(), []byte("security.decrypt_failed")) {
		t.Fatalf("decrypt failure log = %q, want security.decrypt_failed", output.String())
	}
}
