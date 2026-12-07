package database

import (
	"context"
	"database/sql"
	"testing"
)

func TestMigrateLegacyTOTPColumnsMovesSecretAndClearsNotNullLegacyFields(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("totp_migration"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY,
			totp_secret TEXT NOT NULL,
			totp_enabled INTEGER NOT NULL DEFAULT 0,
			two_factor_secret TEXT NOT NULL,
			two_factor_enabled INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE totp_secrets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_type TEXT NOT NULL,
			user_id INTEGER NOT NULL,
			secret TEXT NOT NULL,
			state TEXT NOT NULL,
			pending_expires_at INTEGER
		);
		INSERT INTO users (id, totp_secret, totp_enabled, two_factor_secret, two_factor_enabled)
			VALUES (7, 'enc:v1:legacy', 1, '', 0), (8, '', 0, 'enc:v1:older', 1);
	`); err != nil {
		t.Fatalf("create legacy TOTP schema: %v", err)
	}

	if err := migrateLegacyTOTPCredentials(db, ""); err != nil {
		t.Fatalf("migrateLegacyTOTPCredentials: %v", err)
	}
	var secret, state string
	if err := db.QueryRow(`SELECT secret, state FROM totp_secrets WHERE user_type = 'user' AND user_id = 7`).Scan(&secret, &state); err != nil {
		t.Fatalf("read canonical TOTP credential: %v", err)
	}
	if secret != "enc:v1:legacy" || state != "active" {
		t.Fatalf("canonical credential = %q/%q, want encrypted active credential", secret, state)
	}
	if err := db.QueryRow(`SELECT secret, state FROM totp_secrets WHERE user_type = 'user' AND user_id = 8`).Scan(&secret, &state); err != nil {
		t.Fatalf("read two_factor credential: %v", err)
	}
	if secret != "enc:v1:older" || state != "active" {
		t.Fatalf("two_factor credential = %q/%q, want encrypted active credential", secret, state)
	}
	var legacySecret string
	var enabled int
	var olderSecret string
	var olderEnabled int
	if err := db.QueryRow(`SELECT totp_secret, totp_enabled, two_factor_secret, two_factor_enabled FROM users WHERE id = 7`).Scan(&legacySecret, &enabled, &olderSecret, &olderEnabled); err != nil {
		t.Fatalf("read cleared legacy columns: %v", err)
	}
	if legacySecret != "" || enabled != 0 || olderSecret != "" || olderEnabled != 0 {
		t.Fatalf("legacy fields = %q/%d/%q/%d, want empty/0/empty/0", legacySecret, enabled, olderSecret, olderEnabled)
	}
	columns, err := tableColumns(context.Background(), db, "users")
	if err != nil {
		t.Fatalf("inspect legacy schema: %v", err)
	}
	if !columns["totp_secret"] || !columns["totp_enabled"] || !columns["two_factor_secret"] || !columns["two_factor_enabled"] {
		t.Fatal("migration removed legacy TOTP columns")
	}
	if err := migrateLegacyTOTPCredentials(db, ""); err != nil {
		t.Fatalf("repeat migrateLegacyTOTPCredentials: %v", err)
	}
	var credentialCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM totp_secrets WHERE user_type = 'user'`).Scan(&credentialCount); err != nil {
		t.Fatalf("count canonical TOTP credentials: %v", err)
	}
	if credentialCount != 2 {
		t.Fatalf("canonical credential count = %d, want 2 after repeated migration", credentialCount)
	}
}
