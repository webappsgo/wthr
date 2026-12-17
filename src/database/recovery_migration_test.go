package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestMigrateLegacyRecoveryAcknowledgementsBindsCredentialsAndClearsPayloads(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("recovery_ack_migration"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE totp_secrets (id INTEGER PRIMARY KEY, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, secret TEXT NOT NULL, state TEXT NOT NULL, pending_expires_at INTEGER);
		CREATE TABLE passkeys (id TEXT PRIMARY KEY, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, state TEXT NOT NULL, pending_expires_at INTEGER, rp_id TEXT NOT NULL, credential_json TEXT NOT NULL);
		CREATE TABLE recovery_keys (id INTEGER PRIMARY KEY AUTOINCREMENT, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, set_id TEXT NOT NULL, key_hash TEXT NOT NULL UNIQUE, state TEXT NOT NULL, used_at INTEGER, created_at INTEGER NOT NULL);
		CREATE TABLE recovery_acknowledgements (id_hash TEXT PRIMARY KEY, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, credential_kind TEXT NOT NULL, credential_id TEXT NOT NULL, set_id TEXT NOT NULL, expires_at INTEGER NOT NULL, used_at INTEGER);
		CREATE TABLE user_totp_pending_ack (user_id INTEGER PRIMARY KEY, state TEXT NOT NULL, acknowledgement_hash TEXT NOT NULL, recovery_key_hashes TEXT NOT NULL, recovery_digest TEXT NOT NULL, expires_at INTEGER NOT NULL);
		CREATE TABLE user_passkey_pending_ack (user_id INTEGER PRIMARY KEY, passkey_id TEXT NOT NULL UNIQUE, acknowledgement_hash TEXT NOT NULL, recovery_key_hashes TEXT NOT NULL, recovery_digest TEXT NOT NULL, expires_at INTEGER NOT NULL);
		CREATE TABLE admin_recovery_keys (id INTEGER PRIMARY KEY, admin_id INTEGER NOT NULL, key_hash TEXT NOT NULL, used_at INTEGER, created_at INTEGER NOT NULL);
		CREATE TABLE admin_totp_pending_ack (admin_id INTEGER PRIMARY KEY, acknowledgement_hash TEXT NOT NULL, recovery_digest TEXT NOT NULL, expires_at INTEGER NOT NULL);
		CREATE TABLE admin_passkey_pending_ack (admin_id INTEGER PRIMARY KEY, passkey_id TEXT NOT NULL UNIQUE, acknowledgement_hash TEXT NOT NULL, recovery_digest TEXT NOT NULL, expires_at INTEGER NOT NULL);
	`); err != nil {
		t.Fatalf("create migration schemas: %v", err)
	}
	expires := time.Now().Add(time.Hour).Unix()
	if _, err := db.Exec(`
		INSERT INTO totp_secrets (id,user_type,user_id,secret,state) VALUES (11,'user',1,'enc:v1:a','pending_ack'), (12,'admin',3,'enc:v1:b','pending_ack');
		INSERT INTO passkeys (id,user_type,user_id,state,rp_id,credential_json) VALUES ('pk-user','user',2,'pending_ack','example.com','{}'), ('pk-admin','admin',4,'pending_ack','example.com','{}');
	`); err != nil {
		t.Fatalf("seed credentials: %v", err)
	}
	fixtures := []struct {
		table, ack string
		userID     int
		kind       string
	}{
		{"user_totp_pending_ack", "user-totp-ack", 1, "totp"},
		{"user_passkey_pending_ack", "user-passkey-ack", 2, "passkey"},
	}
	for _, fixture := range fixtures {
		hashes := make([]string, 10)
		for i := range hashes {
			hashes[i] = fmt.Sprintf("%s-key-%d", fixture.ack, i)
		}
		encoded, err := json.Marshal(hashes)
		if err != nil {
			t.Fatal(err)
		}
		if fixture.kind == "totp" {
			_, err = db.Exec(`INSERT INTO user_totp_pending_ack (user_id,state,acknowledgement_hash,recovery_key_hashes,recovery_digest,expires_at) VALUES (?,'pending_ack',?,?,?,?)`, fixture.userID, fixture.ack, string(encoded), "digest", expires)
		} else {
			_, err = db.Exec(`INSERT INTO user_passkey_pending_ack (user_id,passkey_id,acknowledgement_hash,recovery_key_hashes,recovery_digest,expires_at) VALUES (?,?,?,?,?,?)`, fixture.userID, "pk-user", fixture.ack, string(encoded), "digest", expires)
		}
		if err != nil {
			t.Fatalf("seed %s acknowledgement: %v", fixture.table, err)
		}
	}
	for _, adminID := range []int{3, 4} {
		for i := 0; i < 10; i++ {
			if _, err := db.Exec(`INSERT INTO admin_recovery_keys (admin_id,key_hash,created_at) VALUES (?,?,?)`, adminID, fmt.Sprintf("admin-%d-key-%d", adminID, i), expires); err != nil {
				t.Fatalf("seed admin recovery key: %v", err)
			}
		}
	}
	if _, err := db.Exec(`INSERT INTO admin_totp_pending_ack (admin_id,acknowledgement_hash,recovery_digest,expires_at) VALUES (3,'admin-totp-ack','digest',?); INSERT INTO admin_passkey_pending_ack (admin_id,passkey_id,acknowledgement_hash,recovery_digest,expires_at) VALUES (4,'pk-admin','admin-passkey-ack','digest',?)`, expires, expires); err != nil {
		t.Fatalf("seed admin acknowledgements: %v", err)
	}
	if err := migrateLegacyRecoveryKeys(db, ""); err != nil {
		t.Fatalf("migrate legacy recovery keys: %v", err)
	}
	if err := migrateLegacyAdminRecoveryKeys(db, ""); err != nil {
		t.Fatalf("migrate legacy admin recovery keys: %v", err)
	}
	if err := migrateLegacyRecoveryAcknowledgements(db, ""); err != nil {
		t.Fatalf("migrate legacy acknowledgements: %v", err)
	}
	var ackCount, pendingKeyCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_acknowledgements`).Scan(&ackCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_keys WHERE state='pending_ack'`).Scan(&pendingKeyCount); err != nil {
		t.Fatal(err)
	}
	if ackCount != 4 || pendingKeyCount != 40 {
		t.Fatalf("migrated acknowledgements/keys = %d/%d, want 4/40", ackCount, pendingKeyCount)
	}
	var storedPayload string
	if err := db.QueryRow(`SELECT recovery_key_hashes FROM user_passkey_pending_ack WHERE user_id=2`).Scan(&storedPayload); err != nil {
		t.Fatal(err)
	}
	if storedPayload != "[]" {
		t.Fatalf("legacy recovery-key payload remains: %q", storedPayload)
	}
	if err := migrateLegacyRecoveryAcknowledgements(db, ""); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM recovery_acknowledgements`).Scan(&ackCount); err != nil || ackCount != 4 {
		t.Fatalf("acknowledgements after repeat = %d, %v; want 4", ackCount, err)
	}
}
