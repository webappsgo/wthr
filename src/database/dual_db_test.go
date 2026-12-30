package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/config"
)

func TestSeedDatabaseSeparateEnvironmentSettingsAndProtectSecrets(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_DRIVER", "postgresql")
	t.Setenv("DB_TYPE", "postgres")
	t.Setenv("DB_HOST", "unix:///run/postgresql")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_NAME", "weather")
	t.Setenv("DB_USER", "wthr")
	t.Setenv("DB_PASSWORD", "private-db-password")
	t.Setenv("DB_TOKEN", "private-db-token")
	if err := seedDatabaseEnvironmentOnFirstRun(t.TempDir()); err != nil {
		t.Fatalf("seedDatabaseEnvironmentOnFirstRun(): %v", err)
	}
	for key, want := range map[string]string{
		"db.driver": "postgres", "db.host": "unix:///run/postgresql", "db.port": "5432",
		"db.name": "weather", "db.username": "wthr", "db.password": "private-db-password", "db.token": "private-db-token",
	} {
		got, exists, err := config.ReadSetting(key)
		if err != nil || !exists || settingText(got) != want {
			t.Errorf("ReadSetting(%q) = (%v, %v, %v), want %q", key, got, exists, err, want)
		}
	}
	secretBytes, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read secrets.yml: %v", err)
	}
	if !strings.Contains(string(secretBytes), "private-db-password") || !strings.Contains(string(secretBytes), "private-db-token") {
		t.Fatal("database credentials were not persisted in secrets.yml")
	}
	serverBytes, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if err != nil {
		t.Fatalf("read server.yml: %v", err)
	}
	if strings.Contains(string(serverBytes), "private-db-password") || strings.Contains(string(serverBytes), "private-db-token") {
		t.Fatal("database credentials leaked into server.yml")
	}
}

func TestDatabaseURLPrecedesSeparateEnvironmentSettings(t *testing.T) {
	databaseURL := (&url.URL{Scheme: "postgres", User: url.UserPassword("url-user", "url-pass"), Host: "db.example", Path: "/weather"}).String()
	t.Setenv("CONFIG_DIR", t.TempDir())
	t.Setenv("DATABASE_URL", databaseURL)
	t.Setenv("DB_TYPE", "mysql")
	t.Setenv("DB_HOST", "ignored.example")
	if err := seedDatabaseEnvironmentOnFirstRun(t.TempDir()); err != nil {
		t.Fatalf("seedDatabaseEnvironmentOnFirstRun(): %v", err)
	}
	got, exists, err := config.ReadSetting("db.url")
	if err != nil || !exists || settingText(got) != databaseURL {
		t.Fatalf("saved URL = (%v, %v, %v)", got, exists, err)
	}
	driver, _, err := config.ReadSetting("db.driver")
	if err != nil || settingText(driver) != "postgres" {
		t.Fatalf("saved driver = (%v, %v), want postgres", driver, err)
	}
	host, hostExists, err := config.ReadSetting("db.host")
	if err != nil || hostExists && settingText(host) == "ignored.example" {
		t.Fatalf("separate DB_HOST unexpectedly won: (%v, %v, %v)", host, hostExists, err)
	}
}

func TestMissingDatabaseTypeEntersMaintenanceInsteadOfStoppingStartup(t *testing.T) {
	t.Setenv("CONFIG_DIR", t.TempDir())
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_DRIVER", "")
	t.Setenv("DB_TYPE", "")
	t.Setenv("DB_HOST", "db.internal")
	t.Setenv("DB_PORT", "5432")
	dataDir := t.TempDir()
	ddb, err := InitDualDB(dataDir)
	if err != nil {
		t.Fatalf("InitDualDB() should return a maintenance database, got error: %v", err)
	}
	defer func() { _ = ddb.Close() }()
	if !ddb.GetServerStore().InMaintenance() {
		t.Fatal("missing DB_TYPE did not enter maintenance mode")
	}
}

func TestRejectedDatabaseURLEntersMaintenanceInsteadOfFallingBackToSQLite(t *testing.T) {
	t.Setenv("CONFIG_DIR", t.TempDir())
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DB_TYPE", "")
	t.Setenv("DB_HOST", "")
	if err := config.WriteSetting("db.driver", "sqlite"); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("db.url", "jdbc:unsupported://db.example/weather"); err != nil {
		t.Fatal(err)
	}
	ddb, err := InitDualDB(t.TempDir())
	if err != nil {
		t.Fatalf("InitDualDB() should return a maintenance database, got error: %v", err)
	}
	defer func() { _ = ddb.Close() }()
	if !ddb.GetServerStore().InMaintenance() {
		t.Fatal("rejected database URL fell back instead of entering maintenance mode")
	}
}

func memDSN(prefix string) string {
	return fmt.Sprintf("file:%s_%d?mode=memory&cache=shared", prefix, time.Now().UnixNano())
}

func setDatabaseTestConfig(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatalf("write isolated server config: %v", err)
	}
	t.Setenv("CONFIG_DIR", configDir)
}

// TestInitServerDB_NewDatabase exercises initServerDB directly against a
// temporary file and verifies pool settings, schema
// creation, and idempotent schema updates.
func TestInitServerDB_NewDatabase(t *testing.T) {
	store, err := initServerDB(filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatalf("initServerDB: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()

	stats := db.Stats()
	if stats.MaxOpenConnections != poolMaxOpen {
		t.Errorf("MaxOpenConnections = %d, want %d", stats.MaxOpenConnections, poolMaxOpen)
	}

	// admin_sessions must exist from ServerSchema.
	if _, err := db.Exec("SELECT COUNT(*) FROM admin_sessions"); err != nil {
		t.Errorf("admin_sessions table missing: %v", err)
	}

	// Server Admin accounts live in users.db (AI.md requirements), never in server.db.
	if _, err := db.Exec("SELECT COUNT(*) FROM admins"); err == nil {
		t.Error("admins table exists in server.db, want it only in users.db")
	}
}

func TestMigrateSQLiteNullablePasswordHash(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("nullablepassword"))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL, password_hash TEXT NOT NULL);
		CREATE UNIQUE INDEX idx_test_users_username ON users(username);
		INSERT INTO users (id, username, password_hash) VALUES (1, 'existing', 'hash');
	`); err != nil {
		t.Fatalf("create legacy users table: %v", err)
	}
	if err := migrateSQLiteNullablePasswordHash(db); err != nil {
		t.Fatalf("migrateSQLiteNullablePasswordHash: %v", err)
	}
	var notNull int
	rows, err := db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		t.Fatalf("inspect users schema: %v", err)
	}
	for rows.Next() {
		var cid, required, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &required, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		if name == "password_hash" {
			notNull = required
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if notNull != 0 {
		t.Fatal("password_hash remains NOT NULL")
	}
	var username, passwordHash string
	if err := db.QueryRow(`SELECT username, password_hash FROM users WHERE id = 1`).Scan(&username, &passwordHash); err != nil {
		t.Fatalf("read preserved user: %v", err)
	}
	if username != "existing" || passwordHash != "hash" {
		t.Fatalf("migration changed existing row: %q/%q", username, passwordHash)
	}
	if _, err := db.Exec(`INSERT INTO users (id, username, password_hash) VALUES (2, 'pending', NULL)`); err != nil {
		t.Fatalf("insert passwordless user: %v", err)
	}
}

func TestMigrateLegacyAdminSessionsHashesTokensAndReplacesIDs(t *testing.T) {
	db, err := sql.Open("sqlite", memDSN("legacyadminsession"))
	if err != nil {
		t.Fatalf("open legacy database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE admin_sessions (
			id TEXT PRIMARY KEY,
			admin_id INTEGER NOT NULL,
			expires_at DATETIME NOT NULL,
			created_at DATETIME
		);
		CREATE TABLE audit_log (ulid TEXT PRIMARY KEY);
		CREATE TABLE server_blocklists (id INTEGER PRIMARY KEY, type TEXT, value TEXT);
		CREATE TABLE server_join_tokens (
			id TEXT PRIMARY KEY,
			token TEXT UNIQUE,
			token_hash TEXT,
			hostname TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			created_by TEXT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			expires_at DATETIME,
			used_by TEXT,
			used_at DATETIME,
			lockout_until DATETIME
		);
		CREATE TABLE learned_origins (host TEXT PRIMARY KEY, first_seen INTEGER NOT NULL, observed_at INTEGER NOT NULL, source TEXT NOT NULL);
		INSERT INTO learned_origins (host, first_seen, observed_at, source) VALUES ('proxy.example.com', 1, 2, 'trusted_proxy');
		CREATE TABLE server_nodes (node_id TEXT PRIMARY KEY);
		CREATE TABLE app_secrets (name TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE security_reports (id TEXT PRIMARY KEY);
		CREATE TABLE user_activity (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, event_type TEXT NOT NULL, occurred_at DATETIME NOT NULL, result TEXT NOT NULL DEFAULT 'success');
		CREATE TABLE user_activity_log (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, activity_type TEXT NOT NULL, created_at DATETIME, status TEXT);
		INSERT INTO admin_sessions (id, admin_id, expires_at)
		VALUES ('legacy-raw-admin-cookie', 1, '2030-01-01 00:00:00');
	`); err != nil {
		t.Fatalf("seed legacy admin session: %v", err)
	}
	if err := applySchemaUpdates(db, serverSchemaUpdates); err != nil {
		t.Fatalf("apply server schema updates: %v", err)
	}
	var learnedScheme string
	if err := db.QueryRow(`SELECT scheme FROM learned_origins WHERE host = 'proxy.example.com'`).Scan(&learnedScheme); err != nil {
		t.Fatalf("read migrated learned-origin scheme: %v", err)
	}
	if learnedScheme != "https" {
		t.Fatalf("migrated learned-origin scheme = %q, want https", learnedScheme)
	}
	if err := migrateLegacyAdminSessions(db); err != nil {
		t.Fatalf("migrate legacy admin sessions: %v", err)
	}

	var rowID, tokenHash string
	if err := db.QueryRow(`SELECT id, token_hash FROM admin_sessions`).Scan(&rowID, &tokenHash); err != nil {
		t.Fatalf("read migrated session: %v", err)
	}
	if _, err := uuid.Parse(rowID); err != nil {
		t.Fatalf("migrated row id = %q, want UUID: %v", rowID, err)
	}
	expectedHash := sha256.Sum256([]byte("legacy-raw-admin-cookie"))
	if tokenHash != hex.EncodeToString(expectedHash[:]) {
		t.Fatalf("token_hash = %q, want hash of legacy raw cookie token", tokenHash)
	}
	if rowID == "legacy-raw-admin-cookie" || tokenHash == "legacy-raw-admin-cookie" {
		t.Fatal("migration left the legacy raw cookie token in the row")
	}
	if err := migrateLegacyAdminSessions(db); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	var repeatedID, repeatedHash string
	if err := db.QueryRow(`SELECT id, token_hash FROM admin_sessions`).Scan(&repeatedID, &repeatedHash); err != nil {
		t.Fatalf("read session after repeat migration: %v", err)
	}
	if repeatedID != rowID || repeatedHash != tokenHash {
		t.Fatalf("repeat migration changed row: (%q, %q), want (%q, %q)", repeatedID, repeatedHash, rowID, tokenHash)
	}
}

func TestInitServerDB_InvalidPath(t *testing.T) {
	// A path pointing into a nonexistent directory should fail to open/ping
	// rather than panicking.
	_, err := initServerDB("/nonexistent/dir/that/should/not/exist/server.db")
	if err == nil {
		t.Fatal("initServerDB with invalid path = nil error, want error")
	}
}

func TestInitUsersDB_NewDatabase(t *testing.T) {
	setDatabaseTestConfig(t)
	store, err := initUsersDB(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatalf("initUsersDB: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()

	stats := db.Stats()
	if stats.MaxOpenConnections != poolMaxOpen {
		t.Errorf("MaxOpenConnections = %d, want %d", stats.MaxOpenConnections, poolMaxOpen)
	}

	// A brand-new DB's user_sessions table already has token_hash (base
	// schema is post-v7), so no migration path should have been needed.
	if _, err := db.Exec("SELECT token_hash FROM user_sessions LIMIT 0"); err != nil {
		t.Errorf("user_sessions.token_hash missing on fresh db: %v", err)
	}
}

func TestInitUsersDBEnforcesUniqueExternalAdminIdentity(t *testing.T) {
	setDatabaseTestConfig(t)
	store, err := initUsersDB(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatalf("initUsersDB: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()
	if _, err := db.Exec(`INSERT INTO admins (username,email,password,source,external_id) VALUES ('linked-one','one@example.test','hash','oidc:example','subject-1')`); err != nil {
		t.Fatalf("insert first linked admin: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admins (username,email,password,source,external_id) VALUES ('linked-two','two@example.test','hash','oidc:example','subject-1')`); err == nil {
		t.Fatal("duplicate external identity was accepted")
	}
	for _, admin := range []struct{ username, email string }{
		{"local-one", "local-one@example.test"},
		{"local-two", "local-two@example.test"},
	} {
		if _, err := db.Exec(`INSERT INTO admins (username,email,password,source) VALUES (?,?,?,'local')`, admin.username, admin.email, "hash"); err != nil {
			t.Fatalf("insert local admin %s with NULL external ID: %v", admin.username, err)
		}
	}
}

func TestInitUsersDBEnforcesUniqueExternalUserIdentity(t *testing.T) {
	setDatabaseTestConfig(t)
	store, err := initUsersDB(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatalf("initUsersDB: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	db := store.DB()
	if _, err := db.Exec(`INSERT INTO users (username,email,source,external_id) VALUES ('linked-one','one@example.test','oidc:example','subject-1')`); err != nil {
		t.Fatalf("insert first linked user: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (username,email,source,external_id) VALUES ('linked-two','two@example.test','oidc:example','subject-1')`); err == nil {
		t.Fatal("duplicate external user identity was accepted")
	}
	for _, user := range []struct{ username, email string }{
		{"local-one", "local-one@example.test"},
		{"local-two", "local-two@example.test"},
	} {
		if _, err := db.Exec(`INSERT INTO users (username,email,source) VALUES (?,?, 'local')`, user.username, user.email); err != nil {
			t.Fatalf("insert local user %s with NULL external ID: %v", user.username, err)
		}
	}
}

func TestInitUsersDB_InvalidPath(t *testing.T) {
	_, err := initUsersDB("/nonexistent/dir/that/should/not/exist/users.db")
	if err == nil {
		t.Fatal("initUsersDB with invalid path = nil error, want error")
	}
}

// TestApplySchemaUpdates_AddsMissingColumns seeds a legacy users schema whose
// user_sessions table predates the data and token_hash columns, then verifies
// applySchemaUpdates brings it forward and is safe to run again.
func TestApplySchemaUpdates_AddsMissingColumns(t *testing.T) {
	db := newSchemaDB(t, "schemaupdates")

	if _, err := db.Exec(`
		CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL,
			email TEXT NOT NULL,
			password_hash TEXT NOT NULL
		);
		CREATE TABLE email_verifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			token TEXT NOT NULL,
			used_at DATETIME
		);
		CREATE TABLE admins (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL
		);
		CREATE TABLE admin_preferences (admin_id INTEGER PRIMARY KEY, updated_at DATETIME);
		CREATE TABLE tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			owner_type TEXT NOT NULL,
			owner_id INTEGER NOT NULL,
			name TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			token_prefix TEXT NOT NULL,
			scope TEXT NOT NULL DEFAULT 'global',
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE user_preferences (
			user_id INTEGER PRIMARY KEY
		);
		CREATE TABLE user_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			session_id TEXT NOT NULL
		);
		CREATE TABLE user_invites (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT UNIQUE NOT NULL
		);
		CREATE TABLE user_activity (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, event_type TEXT NOT NULL, occurred_at DATETIME NOT NULL, result TEXT NOT NULL DEFAULT 'success');
		CREATE TABLE user_activity_log (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL, activity_type TEXT NOT NULL, created_at DATETIME, status TEXT);
		CREATE TABLE user_activity_daily (user_id INTEGER NOT NULL, activity_date DATE NOT NULL, api_request_count INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,activity_date));
		CREATE TABLE user_api_daily_counts (user_id INTEGER NOT NULL, day TEXT NOT NULL, requests INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(user_id,day));
		CREATE TABLE account_login_attempts (id INTEGER PRIMARY KEY, account_kind TEXT NOT NULL, account_id INTEGER NOT NULL, failed_at DATETIME NOT NULL);
		CREATE TABLE login_failures (id INTEGER PRIMARY KEY, account_kind TEXT NOT NULL, account_id INTEGER NOT NULL, created_at INTEGER NOT NULL);
		CREATE TABLE account_locks (account_kind TEXT NOT NULL, account_id INTEGER NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(account_kind,account_id));
		CREATE TABLE user_notifications (id TEXT PRIMARY KEY, user_id INTEGER NOT NULL, created_at DATETIME);
		CREATE TABLE admin_notifications (id TEXT PRIMARY KEY, admin_id INTEGER NOT NULL, created_at DATETIME);
		CREATE TABLE admin_invites (token TEXT PRIMARY KEY, invited_by INTEGER NOT NULL, created_at DATETIME, expires_at DATETIME, used_by INTEGER, used_at DATETIME);
	`); err != nil {
		t.Fatalf("create legacy users schema: %v", err)
	}

	if err := applySchemaUpdates(db.DB, usersSchemaUpdates); err != nil {
		t.Fatalf("applySchemaUpdates: %v", err)
	}

	for _, column := range []string{"data", "token_hash"} {
		if _, err := db.Exec("SELECT " + column + " FROM user_sessions LIMIT 0"); err != nil {
			t.Errorf("user_sessions.%s missing after schema updates: %v", column, err)
		}
	}
	for _, column := range []string{"username", "role"} {
		if _, err := db.Exec("SELECT " + column + " FROM user_invites LIMIT 0"); err != nil {
			t.Errorf("user_invites.%s missing after schema updates: %v", column, err)
		}
	}

	// AI.md requirements: schema updates run on every startup, so a second pass
	// must be a no-op rather than a duplicate-column failure.
	if err := applySchemaUpdates(db.DB, usersSchemaUpdates); err != nil {
		t.Errorf("applySchemaUpdates run twice: %v", err)
	}
}

// TestApplySchemaUpdates_CurrentSchemaIsNoOp verifies the update list is a
// no-op against the base schema, which already declares every column it adds.
func TestApplySchemaUpdates_CurrentSchemaIsNoOp(t *testing.T) {
	db := newSchemaDB(t, "schemaupdatescurrent")

	if _, err := db.Exec(UsersSchema); err != nil {
		t.Fatalf("create base schema: %v", err)
	}

	if err := applySchemaUpdates(db.DB, usersSchemaUpdates); err != nil {
		t.Fatalf("applySchemaUpdates against current schema: %v", err)
	}
	if err := applySchemaUpdates(db.DB, serverSchemaUpdates); err != nil {
		t.Fatalf("applySchemaUpdates(serverSchemaUpdates): %v", err)
	}
}

func TestApplySchemaUpdatesAddsColumnsBeforeIndexes(t *testing.T) {
	db := newSchemaDB(t, "schema_update_order")
	if _, err := db.Exec(`CREATE TABLE schema_order_probe (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	updates := []string{
		`CREATE INDEX IF NOT EXISTS idx_schema_order_probe_value ON schema_order_probe(value)`,
		`ALTER TABLE schema_order_probe ADD COLUMN value TEXT NOT NULL DEFAULT ''`,
	}
	if err := applySchemaUpdates(db.DB, updates); err != nil {
		t.Fatalf("apply out-of-order schema updates: %v", err)
	}
}

func TestApplySchemaUpdatesRunsDataMigrationsBeforeIndexes(t *testing.T) {
	db := newSchemaDB(t, "schema_data_before_indexes")
	if _, err := db.Exec(`CREATE TABLE schema_order_probe (id INTEGER PRIMARY KEY, value TEXT NOT NULL); INSERT INTO schema_order_probe (id, value) VALUES (1, 'duplicate'), (2, 'duplicate')`); err != nil {
		t.Fatal(err)
	}
	updates := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_schema_order_probe_value ON schema_order_probe(value)`,
		`UPDATE schema_order_probe SET value = CAST(id AS TEXT)`,
	}
	if err := applySchemaUpdates(db.DB, updates); err != nil {
		t.Fatalf("apply out-of-order data and index updates: %v", err)
	}
	var indexedRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND name='idx_schema_order_probe_value'`).Scan(&indexedRows); err != nil || indexedRows != 1 {
		t.Fatalf("schema index count = %d, err=%v; want 1", indexedRows, err)
	}
}

func TestApplySchemaUpdatesAddsLegacyAdminSessionColumns(t *testing.T) {
	db := newSchemaDB(t, "adminauthmethodmigration")
	legacy := strings.Replace(ServerSchema, ",\n\tauth_method TEXT NOT NULL DEFAULT 'password' CHECK (auth_method IN ('password', 'server_token'))", "", 1)
	legacy = strings.ReplaceAll(legacy, "\ttoken_hash TEXT NOT NULL,\n", "")
	legacy = strings.ReplaceAll(legacy, "\tsource TEXT NOT NULL DEFAULT 'local',\n", "")
	legacy = strings.ReplaceAll(legacy, "\tidp_sid TEXT,\n", "")
	legacy = strings.ReplaceAll(legacy, "\tidp_sub TEXT,\n", "")
	if _, err := db.Exec(legacy); err != nil {
		t.Fatalf("create legacy server schema: %v", err)
	}
	if err := applySchemaUpdates(db.DB, serverSchemaUpdates); err != nil {
		t.Fatalf("apply server schema updates: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at) VALUES ('session', 'hash', 1, '2099-01-01')`); err != nil {
		t.Fatalf("insert migrated admin session: %v", err)
	}
	var method string
	if err := db.QueryRow(`SELECT auth_method FROM admin_sessions WHERE id = 'session'`).Scan(&method); err != nil || method != "password" {
		t.Fatalf("migrated auth_method = (%q, %v), want password", method, err)
	}
	if _, err := db.Exec(`UPDATE admin_sessions SET auth_method = 'server_token' WHERE id = 'session'`); err != nil {
		t.Fatalf("set operator auth method: %v", err)
	}
	if err := applySchemaUpdates(db.DB, serverSchemaUpdates); err != nil {
		t.Fatalf("repeat server schema updates: %v", err)
	}
}

func TestMigrateLegacyInvitesMovesAndHashesBothKinds(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO admins (id, username, email, password) VALUES (1, 'operator', 'operator@example.test', 'hash')`); err != nil {
		t.Fatal(err)
	}
	userRaw := "one-time-user-raw-code"
	adminRaw := "one-time-admin-raw-token"
	if _, err := store.DB().Exec(`INSERT INTO user_invites (code, username, email, role, created_at, expires_at, max_uses, use_count) VALUES (?, 'invitee', 'private@example.test', 'user', '2026-01-01 00:00:00', '2099-01-01 00:00:00', 1, 0)`, userRaw); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO admin_invites (token, invited_by, created_at, expires_at, max_uses, use_count) VALUES (?, 1, '2026-01-01 00:00:00', '2099-01-01 00:00:00', 1, 0)`, adminRaw); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyInvites(store.DB()); err != nil {
		t.Fatalf("migrateLegacyInvites: %v", err)
	}
	if err := migrateLegacyInvites(store.DB()); err != nil {
		t.Fatalf("repeat migrateLegacyInvites: %v", err)
	}
	var count int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM invites`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("canonical invite count = %d, want 2", count)
	}
	for _, test := range []struct {
		kind string
		raw  string
		by   sql.NullInt64
	}{{"user", userRaw, sql.NullInt64{}}, {"server_admin", adminRaw, sql.NullInt64{Int64: 1, Valid: true}}} {
		var storedHash string
		var createdBy sql.NullInt64
		if err := store.DB().QueryRow(`SELECT code_hash, created_by FROM invites WHERE kind = ?`, test.kind).Scan(&storedHash, &createdBy); err != nil {
			t.Fatal(err)
		}
		if storedHash != inviteCodeHash(test.raw) || createdBy != test.by {
			t.Fatalf("%s invite migration = (%q, %+v), want (%q, %+v)", test.kind, storedHash, createdBy, inviteCodeHash(test.raw), test.by)
		}
	}
	var legacyUserCode, legacyAdminToken string
	var legacyEmail sql.NullString
	if err := store.DB().QueryRow(`SELECT code, email FROM user_invites`).Scan(&legacyUserCode, &legacyEmail); err != nil {
		t.Fatal(err)
	}
	if legacyUserCode == userRaw || legacyUserCode != inviteCodeHash(userRaw) || legacyEmail.Valid {
		t.Fatal("legacy user invite retained plaintext code or email")
	}
	if err := store.DB().QueryRow(`SELECT token FROM admin_invites`).Scan(&legacyAdminToken); err != nil {
		t.Fatal(err)
	}
	if legacyAdminToken == adminRaw || legacyAdminToken != inviteCodeHash(adminRaw) {
		t.Fatal("legacy admin invite retained plaintext token")
	}
}

// TestIsColumnExistsError covers each driver phrasing the helper must treat as
// "already applied" and confirms unrelated errors still propagate.
func TestIsColumnExistsError(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("duplicate column name: data"), true},
		{errors.New("column \"data\" of relation \"user_sessions\" already exists"), true},
		{errors.New("Duplicate key name 'idx_sessions_hash'"), true},
		{errors.New("no such table: user_sessions"), false},
	}

	for _, tc := range cases {
		if got := isColumnExistsError(tc.err); got != tc.want {
			t.Errorf("isColumnExistsError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

func TestInitDualDB(t *testing.T) {
	setDatabaseTestConfig(t)
	dataDir := t.TempDir()

	ddb, err := InitDualDB(dataDir)
	if err != nil {
		t.Fatalf("InitDualDB: %v", err)
	}
	t.Cleanup(func() { _ = ddb.Close() })

	if ddb.Server == nil || ddb.Users == nil {
		t.Fatal("InitDualDB returned nil Server or Users db")
	}

	wantServerPath := filepath.Join(dataDir, "db", "server.db")
	wantUsersPath := filepath.Join(dataDir, "db", "users.db")
	// Confirm the files were actually created at the documented paths.
	if _, err := os.Stat(wantServerPath); err != nil {
		t.Errorf("server.db not created at %s: %v", wantServerPath, err)
	}
	if _, err := os.Stat(wantUsersPath); err != nil {
		t.Errorf("users.db not created at %s: %v", wantUsersPath, err)
	}

	status, _, err := ddb.HealthCheck()
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if status != "connected" {
		t.Errorf("HealthCheck status = %q, want connected", status)
	}
}

func TestRemoteUnavailableStartsInMaintenanceWithoutSyncedMirror(t *testing.T) {
	mirror, err := OpenLocalSQLiteMirror(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ddb := remoteUnavailableDualDB(mirror, errors.New("unreachable"))
	t.Cleanup(func() { _ = ddb.Close() })
	if ddb.Mirror.Status(context.Background()).State != "maintenance" {
		t.Fatalf("mirror state = %q, want maintenance", ddb.Mirror.Status(context.Background()).State)
	}
	if !ddb.GetServerStore().InMaintenance() || !ddb.GetUsersStore().InMaintenance() {
		t.Fatal("unsynced mirror stores must refuse writes in maintenance mode")
	}
}

func TestDualDB_Close(t *testing.T) {
	ddb := &DualDB{
		Server: openMemDB(t, "closeserver"),
		Users:  openMemDB(t, "closeusers"),
	}
	if err := ddb.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Using a closed DB must error, not panic.
	if err := ddb.Server.Ping(); err == nil {
		t.Error("Ping on closed server db = nil error, want error")
	}
}

func TestDualDB_HealthCheck_ServerDown(t *testing.T) {
	ddb := &DualDB{
		Server: mustOpenMem(t, "hcserver"),
		Users:  mustOpenMem(t, "hcusers"),
	}
	_ = ddb.Server.Close()

	status, _, err := ddb.HealthCheck()
	if err == nil {
		t.Fatal("HealthCheck with closed server db = nil error, want error")
	}
	if status != "error" {
		t.Errorf("status = %q, want error", status)
	}
	if !strings.Contains(err.Error(), "server database unhealthy") {
		t.Errorf("error = %q, want substring %q", err.Error(), "server database unhealthy")
	}
}

func TestDualDB_HealthCheck_UsersDown(t *testing.T) {
	ddb := &DualDB{
		Server: mustOpenMem(t, "hc2server"),
		Users:  mustOpenMem(t, "hc2users"),
	}
	_ = ddb.Users.Close()

	status, _, err := ddb.HealthCheck()
	if err == nil {
		t.Fatal("HealthCheck with closed users db = nil error, want error")
	}
	if status != "error" {
		t.Errorf("status = %q, want error", status)
	}
	if !strings.Contains(err.Error(), "users database unhealthy") {
		t.Errorf("error = %q, want substring %q", err.Error(), "users database unhealthy")
	}
}

func TestDualDB_GettersAndWrappers(t *testing.T) {
	serverDB := mustOpenMem(t, "wrapserver")
	usersDB := mustOpenMem(t, "wrapusers")
	ddb := &DualDB{Server: serverDB, Users: usersDB}

	if ddb.GetServerDB() != serverDB {
		t.Error("GetServerDB() did not return the configured Server db")
	}
	if ddb.GetUsersDB() != usersDB {
		t.Error("GetUsersDB() did not return the configured Users db")
	}

	if _, err := ddb.ExecServer("CREATE TABLE t (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("ExecServer: %v", err)
	}
	if _, err := ddb.ExecServer("INSERT INTO t (id) VALUES (1)"); err != nil {
		t.Fatalf("ExecServer insert: %v", err)
	}
	var id int
	if err := ddb.QueryRowServer("SELECT id FROM t WHERE id = ?", 1).Scan(&id); err != nil {
		t.Fatalf("QueryRowServer: %v", err)
	}
	if id != 1 {
		t.Errorf("id = %d, want 1", id)
	}
	rows, err := ddb.QueryServer("SELECT id FROM t")
	if err != nil {
		t.Fatalf("QueryServer: %v", err)
	}
	_ = rows.Close()

	if _, err := ddb.ExecUsers("CREATE TABLE u (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatalf("ExecUsers: %v", err)
	}
	if _, err := ddb.ExecUsers("INSERT INTO u (id) VALUES (1)"); err != nil {
		t.Fatalf("ExecUsers insert: %v", err)
	}
	if err := ddb.QueryRowUsers("SELECT id FROM u WHERE id = ?", 1).Scan(&id); err != nil {
		t.Fatalf("QueryRowUsers: %v", err)
	}
	rows, err = ddb.QueryUsers("SELECT id FROM u")
	if err != nil {
		t.Fatalf("QueryUsers: %v", err)
	}
	_ = rows.Close()
}

// mustOpenMem is a small local alias for openMemDB to make each dual_db
// test's intent explicit at the call site.
func mustOpenMem(t *testing.T, name string) *sql.DB {
	t.Helper()
	return openMemDB(t, name)
}

func TestRemoteDatabaseHasApplicationData(t *testing.T) {
	db := mustOpenMem(t, "remote-data-detection")
	for _, item := range []struct{ schema, prefix string }{{ServerSchema, "srv_"}, {UsersSchema, "usr_"}, {ClusterSchema, "srv_"}} {
		schema := item.schema
		if _, err := db.Exec(schema); err != nil {
			t.Fatalf("create schema: %v", err)
		}
		for _, match := range regexp.MustCompile(`(?i)CREATE\s+TABLE\s+IF\s+NOT\s+EXISTS\s+([a-zA-Z_][a-zA-Z0-9_]*)`).FindAllStringSubmatch(schema, -1) {
			name := match[1]
			if _, err := db.Exec("CREATE TABLE " + item.prefix + name + " AS SELECT * FROM " + name + " WHERE 0"); err != nil {
				t.Fatalf("create prefixed table %s: %v", name, err)
			}
		}
	}
	hasData, err := remoteDatabaseHasApplicationData(db)
	if err != nil || hasData {
		t.Fatalf("empty database: hasData=%t err=%v, want false", hasData, err)
	}
	if _, err := db.Exec(`INSERT INTO srv_app_secrets (name, value, version) VALUES ('installation_secret', 'value', 1)`); err != nil {
		t.Fatal(err)
	}
	hasData, err = remoteDatabaseHasApplicationData(db)
	if err != nil || !hasData {
		t.Fatalf("nonempty database: hasData=%t err=%v, want true", hasData, err)
	}
}
