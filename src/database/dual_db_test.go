package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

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

	// Server Admin accounts live in users.db (AI.md PART 12), never in server.db.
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
		CREATE TABLE admin_invites (token TEXT PRIMARY KEY, invited_email TEXT NOT NULL, invited_by INTEGER NOT NULL, created_at DATETIME, expires_at DATETIME, used_by INTEGER, used_at DATETIME);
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

	// AI.md PART 10: schema updates run on every startup, so a second pass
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
	for _, item := range []struct{ schema, prefix string }{{ServerSchema, "srv_"}, {UsersSchema, "usr_"}} {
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
