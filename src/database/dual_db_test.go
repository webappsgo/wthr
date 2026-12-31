package database

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestSeedDatabaseSeparateEnvironmentSettingsAndProtectSecrets(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DATABASE_URL", "")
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
	if _, err := db.Exec(`INSERT INTO server_roles (id, name, permissions_json, builtin) VALUES (3, 'user', '[]', 1)`); err != nil {
		t.Fatalf("insert user role: %v", err)
	}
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

// TestApplySchemaUpdates_CurrentSchemaIsNoOp verifies the update list is a
// no-op against the base schema, which already declares every column it adds.
func TestApplySchemaUpdates_CurrentSchemaIsNoOp(t *testing.T) {
	serverDB := newSchemaDB(t, "server_schema_current")
	usersDB := newSchemaDB(t, "users_schema_current")
	if _, err := serverDB.Exec(ServerSchema); err != nil {
		t.Fatalf("create server base schema: %v", err)
	}
	if _, err := usersDB.Exec(UsersSchema); err != nil {
		t.Fatalf("create users base schema: %v", err)
	}
	for pass := 1; pass <= 2; pass++ {
		if err := applySchemaUpdates(usersDB.DB, usersSchemaUpdates); err != nil {
			t.Fatalf("apply users schema updates pass %d: %v", pass, err)
		}
		if err := applySchemaUpdates(serverDB.DB, serverSchemaUpdates); err != nil {
			t.Fatalf("apply server schema updates pass %d: %v", pass, err)
		}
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
