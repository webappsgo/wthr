package database

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"log"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/webappsgo/wthr/src/config"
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

func TestMigrateOlderCanonicalPasskeysUsesStartupRPAndCreatesStableHandles(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "example.com")
	db, err := sql.Open("sqlite", memDSN("older_canonical_passkey"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	credential, err := json.Marshal(&webauthn.Credential{
		ID:        []byte{1, 2, 3},
		PublicKey: []byte{4, 5, 6},
	})
	if err != nil {
		t.Fatalf("marshal credential: %v", err)
	}
	if _, err := db.Exec(`
		CREATE TABLE passkeys (
			id TEXT PRIMARY KEY,
			credential_id TEXT,
			user_type TEXT NOT NULL,
			user_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			public_key TEXT,
			sign_count INTEGER,
			transport TEXT,
			aaguid TEXT,
			created_at INTEGER
		);
		INSERT INTO passkeys (id, user_type, user_id, name, public_key) VALUES ('valid', 'user', 17, 'Laptop', ?), ('invalid', 'user', 18, 'Broken', 'not-json');
	`, string(credential)); err != nil {
		t.Fatalf("create old canonical passkeys: %v", err)
	}
	if _, err := migrateOlderCanonicalPasskeys(db, ""); err != nil {
		t.Fatalf("migrate older canonical passkeys: %v", err)
	}
	var credentialID, rpID, storedCredential string
	if err := db.QueryRow(`SELECT credential_id, rp_id, credential_json FROM passkeys WHERE id='valid'`).Scan(&credentialID, &rpID, &storedCredential); err != nil {
		t.Fatalf("read migrated passkey: %v", err)
	}
	if credentialID != base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3}) || rpID != "example.com" {
		t.Fatalf("migrated lookup fields = (%q, %q)", credentialID, rpID)
	}
	var restored webauthn.Credential
	if err := json.Unmarshal([]byte(storedCredential), &restored); err != nil || string(restored.ID) != string([]byte{1, 2, 3}) {
		t.Fatalf("stored credential JSON failed round trip: %v", err)
	}
	var handles int
	if err := db.QueryRow(`SELECT COUNT(*) FROM webauthn_users WHERE user_type='user' AND user_id=17 AND rp_id='example.com'`).Scan(&handles); err != nil || handles != 1 {
		t.Fatalf("RP-scoped handle count = %d, err=%v", handles, err)
	}
	var invalidRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE id='invalid'`).Scan(&invalidRows); err != nil || invalidRows != 0 {
		t.Fatalf("unparseable passkey row count = %d, err=%v", invalidRows, err)
	}
	if _, err := migrateOlderCanonicalPasskeys(db, ""); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM webauthn_users WHERE user_type='user' AND user_id=17 AND rp_id='example.com'`).Scan(&handles); err != nil || handles != 1 {
		t.Fatalf("repeated migration changed handle count to %d, err=%v", handles, err)
	}
}

func TestMigrateOlderCanonicalPasskeysSkipsIPStartupURL(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "127.0.0.1")
	db, err := sql.Open("sqlite", memDSN("older_canonical_passkey_ip"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE passkeys (id TEXT PRIMARY KEY, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, name TEXT NOT NULL, public_key TEXT)`); err != nil {
		t.Fatalf("create old canonical passkeys: %v", err)
	}
	skipped, err := migrateOlderCanonicalPasskeys(db, "")
	if err != nil {
		t.Fatalf("migration should safely skip an IP startup URL: %v", err)
	}
	if !skipped {
		t.Fatal("migration did not report its IP-host skip")
	}
	columns, err := tableColumns(t.Context(), db, "passkeys")
	if err != nil {
		t.Fatalf("inspect skipped schema: %v", err)
	}
	if columns["rp_id"] || columns["credential_json"] {
		t.Fatalf("IP startup URL partially changed old schema: %#v", columns)
	}
}

func TestMigrateOlderCanonicalPasskeysRetriesAfterUnresolvedStartupURL(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("older_canonical_passkey_unresolved"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE passkeys (id TEXT PRIMARY KEY, user_type TEXT NOT NULL, user_id INTEGER NOT NULL, name TEXT NOT NULL, public_key TEXT)`); err != nil {
		t.Fatalf("create old canonical passkeys: %v", err)
	}

	previousWriter := log.Writer()
	var warningLog bytes.Buffer
	log.SetOutput(&warningLog)
	t.Cleanup(func() { log.SetOutput(previousWriter) })

	skipped, err := migrateOlderCanonicalPasskeysWithRPID(db, "", func() (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("migration should safely skip an unresolved startup URL: %v", err)
	}
	if !skipped {
		t.Fatal("migration did not report its unresolved-host skip")
	}
	if got := strings.Count(warningLog.String(), "WARN: legacy passkey migration skipped"); got != 1 {
		t.Fatalf("unresolved-host warning count = %d, want one", got)
	}
	columns, err := tableColumns(t.Context(), db, "passkeys")
	if err != nil {
		t.Fatalf("inspect skipped schema: %v", err)
	}
	if columns["rp_id"] || columns["credential_json"] {
		t.Fatalf("unresolved startup URL partially changed old schema: %#v", columns)
	}

	skipped, err = migrateOlderCanonicalPasskeysWithRPID(db, "", func() (string, bool) { return "example.com", true })
	if err != nil {
		t.Fatalf("retry migration after configuring a hostname: %v", err)
	}
	if skipped {
		t.Fatal("migration remained skipped after a valid hostname became available")
	}
	columns, err = tableColumns(t.Context(), db, "passkeys")
	if err != nil {
		t.Fatalf("inspect migrated schema: %v", err)
	}
	if !columns["rp_id"] || !columns["credential_json"] {
		t.Fatalf("retry did not complete canonical passkey migration: %#v", columns)
	}
}

func TestMigrateLegacyPerKindPasskeysKeepsLatestRPAndHandle(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("legacy_per_kind_passkey"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE passkeys (
			id TEXT PRIMARY KEY, credential_id TEXT NOT NULL UNIQUE, user_type TEXT NOT NULL,
			user_id INTEGER NOT NULL, name TEXT NOT NULL, public_key TEXT NOT NULL,
			sign_count INTEGER NOT NULL DEFAULT 0, transports TEXT, aaguid TEXT,
			rp_id TEXT NOT NULL, credential_json TEXT NOT NULL,
			state TEXT NOT NULL DEFAULT 'active', pending_expires_at INTEGER,
			created_at INTEGER NOT NULL DEFAULT (strftime('%s','now')), last_used INTEGER
		);
		CREATE TABLE webauthn_users (
			user_type TEXT NOT NULL, user_id INTEGER NOT NULL, rp_id TEXT NOT NULL,
			user_handle TEXT NOT NULL UNIQUE, created_at INTEGER NOT NULL DEFAULT (strftime('%s','now')),
			PRIMARY KEY (user_type,user_id,rp_id)
		);
		CREATE TABLE user_passkeys (
			id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, name TEXT NOT NULL,
			credential_json TEXT NOT NULL, rp_id TEXT NOT NULL, last_used INTEGER
		);
		CREATE TABLE usr_webauthn_users (user_id INTEGER PRIMARY KEY, user_handle TEXT NOT NULL);
	`); err != nil {
		t.Fatalf("create migration tables: %v", err)
	}
	for _, item := range []struct {
		id      string
		userID  int64
		rpID    string
		lastUse int64
	}{{"older", 9, "old.example.com", 10}, {"newer", 9, "new.example.com", 20}, {"no-handle", 10, "new.example.com", 30}} {
		serialized, err := json.Marshal(&webauthn.Credential{ID: []byte(item.id), PublicKey: []byte("public-" + item.id)})
		if err != nil {
			t.Fatalf("marshal credential: %v", err)
		}
		if _, err := db.Exec(`INSERT INTO user_passkeys (id,user_id,name,credential_json,rp_id,last_used) VALUES (?,?,?,?,?,?)`, item.id, item.userID, "Key", string(serialized), item.rpID, item.lastUse); err != nil {
			t.Fatalf("seed legacy credential: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO usr_webauthn_users (user_id,user_handle) VALUES (9,'stable-legacy-handle')`); err != nil {
		t.Fatalf("seed legacy handle: %v", err)
	}
	if _, err := migrateLegacyPerKindPasskeys(db, db, "user_passkeys", "user", "user_id", []string{"usr_webauthn_users"}, ""); err != nil {
		t.Fatalf("migrate legacy per-kind passkeys: %v", err)
	}
	wantID := base64.RawURLEncoding.EncodeToString([]byte("newer"))
	var gotID, gotRP string
	if err := db.QueryRow(`SELECT credential_id,rp_id FROM passkeys WHERE user_type='user' AND user_id=9`).Scan(&gotID, &gotRP); err != nil {
		t.Fatalf("read migrated credential: %v", err)
	}
	if gotID != wantID || gotRP != "new.example.com" {
		t.Fatalf("migrated credential = (%q, %q), want (%q, new.example.com)", gotID, gotRP, wantID)
	}
	var handle string
	if err := db.QueryRow(`SELECT user_handle FROM webauthn_users WHERE user_type='user' AND user_id=9 AND rp_id='new.example.com'`).Scan(&handle); err != nil || handle != "stable-legacy-handle" {
		t.Fatalf("migrated RP handle = %q, err=%v", handle, err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id=9`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("migrated credential count = %d, err=%v; want one credential for the most recent RP", count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM webauthn_users WHERE user_type='user' AND user_id=10`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("migration generated a handle for an enrolled account with no recoverable legacy handle: count=%d, err=%v", count, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_passkeys`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("migration changed legacy passkey source rows: count=%d, err=%v", count, err)
	}
	if _, err := migrateLegacyPerKindPasskeys(db, db, "user_passkeys", "user", "user_id", []string{"usr_webauthn_users"}, ""); err != nil {
		t.Fatalf("repeat legacy migration: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM passkeys WHERE user_id=9`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("repeated migration credential count = %d, err=%v", count, err)
	}
}
