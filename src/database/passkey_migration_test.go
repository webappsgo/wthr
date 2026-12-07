package database

import (
	"database/sql"
	"testing"
)

func TestMigrateLegacyPasskeyStateAddsCanonicalFieldsAndCopiesAdminState(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("passkey_migration"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE passkeys (
			id TEXT PRIMARY KEY,
			user_type TEXT NOT NULL,
			user_id INTEGER NOT NULL
		);
		CREATE TABLE admin_passkey_metadata (
			passkey_id TEXT PRIMARY KEY,
			state TEXT NOT NULL
		);
		INSERT INTO passkeys (id, user_type, user_id) VALUES ('pk-active', 'admin', 4), ('pk-pending', 'admin', 4);
		INSERT INTO admin_passkey_metadata (passkey_id, state) VALUES ('pk-pending', 'pending_ack');
	`); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := migrateLegacyPasskeyState(db, ""); err != nil {
		t.Fatalf("migrateLegacyPasskeyState: %v", err)
	}
	columns, err := tableColumns(t.Context(), db, "passkeys")
	if err != nil {
		t.Fatalf("inspect passkeys: %v", err)
	}
	if !columns["state"] || !columns["pending_expires_at"] {
		t.Fatalf("canonical passkey columns missing: %#v", columns)
	}
	var activeState, pendingState string
	if err := db.QueryRow(`SELECT state FROM passkeys WHERE id='pk-active'`).Scan(&activeState); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT state FROM passkeys WHERE id='pk-pending'`).Scan(&pendingState); err != nil {
		t.Fatal(err)
	}
	if activeState != "active" || pendingState != "pending_ack" {
		t.Fatalf("migrated states = %q/%q, want active/pending_ack", activeState, pendingState)
	}
}
