// Tests for maintenance.go per AI.md requirements (Backup & Restore) /
package cli

import (
	"database/sql"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
	_ "modernc.org/sqlite"
)

// TestMaintenanceCommand_Dispatch covers the command-routing error paths
// that don't touch the filesystem or a real backup/restore flow: no args,
// unknown command, and "mode" with a missing or invalid value.
func TestMaintenanceCommand_Dispatch(t *testing.T) {
	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{"no_args", []string{}, "no maintenance command specified"},
		{"unknown_command", []string{"bogus"}, "unknown maintenance command: bogus"},
		{"mode_missing_value", []string{"mode"}, "mode requires a value"},
		{"mode_invalid_value", []string{"mode", "sideways"}, "invalid mode: sideways"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := MaintenanceCommand(tt.args)
			if err == nil {
				t.Fatalf("MaintenanceCommand(%v) = nil, want error containing %q", tt.args, tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("MaintenanceCommand(%v) error = %q, want substring %q", tt.args, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestMaintenanceCommandHelp(t *testing.T) {
	output := captureStdout(t, func() {
		if err := MaintenanceCommand([]string{"--help"}); err != nil {
			t.Fatalf("MaintenanceCommand(--help) error = %v", err)
		}
	})
	for _, expected := range []string{"Maintenance commands:", "backup [file]", "restore <file>", "update [cmd]", "mode <mode>", "setup", "setup-token", "--maintenance update yes"} {
		if !strings.Contains(output, expected) {
			t.Errorf("maintenance help output missing %q", expected)
		}
	}
}

func TestRotateSetupTokenRequiresRootAndTTY(t *testing.T) {
	if err := rotateSetupToken(false, true); err == nil || !strings.Contains(err.Error(), "requires root") {
		t.Fatalf("non-root setup-token error = %v, want root requirement", err)
	}
	if err := rotateSetupToken(true, false); err == nil || !strings.Contains(err.Error(), "interactive terminal") {
		t.Fatalf("non-TTY setup-token error = %v, want terminal requirement", err)
	}
}

func TestRotateSetupTokenRefusesWhenSetupIsComplete(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := util.SaveSetupToken(configDir, "pending-token"); err != nil {
		t.Fatal(err)
	}
	if err := util.DeleteSetupToken(configDir); err != nil {
		t.Fatal(err)
	}
	if err := rotateSetupToken(true, true); err == nil || !strings.Contains(err.Error(), "no pending setup token") {
		t.Fatalf("completed setup rotation error = %v, want no-pending-token error", err)
	}
}

func TestRotateSetupTokenPersistsOnlyHashAndDisplaysOnce(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := util.SaveSetupToken(configDir, "previous-token"); err != nil {
		t.Fatal(err)
	}
	output := captureStdout(t, func() {
		if err := rotateSetupToken(true, true); err != nil {
			t.Fatalf("rotateSetupToken() error = %v", err)
		}
	})
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	const prefix = "Setup token (shown once): "
	if len(lines) != 1 || !strings.HasPrefix(lines[0], prefix) {
		t.Fatalf("setup-token output must contain exactly one labeled token line; got %d lines", len(lines))
	}
	token := strings.TrimPrefix(lines[0], prefix)
	if token == "" {
		t.Fatal("setup-token output did not include a token")
	}
	valid, err := util.ValidateSetupToken(configDir, token)
	if err != nil || !valid {
		t.Fatalf("rotated token validation = %t, %v; want valid", valid, err)
	}
	oldValid, err := util.ValidateSetupToken(configDir, "previous-token")
	if err != nil || oldValid {
		t.Fatalf("previous setup token validation = %t, %v; want invalid", oldValid, err)
	}
	hash, err := os.ReadFile(filepath.Join(configDir, "setup_token.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(hash), token) {
		t.Fatal("setup token was stored in plaintext")
	}
}

// TestSplitKey covers the dotted-key splitter used to group settings rows
// into YAML sections: single segment, nested segments, and empty string.
func TestSplitKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
		want []string
	}{
		{"single_segment", "server", []string{"server"}},
		{"two_segments", "server.mode", []string{"server", "mode"}},
		{"three_segments", "auth.session.timeout", []string{"auth", "session", "timeout"}},
		{"empty_string", "", []string{""}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := splitKey(tt.key)
			if len(got) != len(tt.want) {
				t.Fatalf("splitKey(%q) = %v, want %v", tt.key, got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("splitKey(%q)[%d] = %q, want %q", tt.key, i, got[i], tt.want[i])
				}
			}
		})
	}
}

// TestYamlQuote verifies values are only quoted when they contain YAML
// special characters — over-quoting or under-quoting both silently corrupt
// the generated server.yml.
func TestYamlQuote(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"plain_value_unquoted", "production", "production"},
		{"contains_colon_quoted", "http://x", `"http://x"`},
		{"contains_hash_quoted", "a#b", `"a#b"`},
		{"contains_quote_quoted", `a"b`, `"a\"b"`},
		{"contains_brackets_quoted", "[a,b]", `"[a,b]"`},
		{"empty_string_unquoted", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := yamlQuote(tt.value)
			if got != tt.want {
				t.Errorf("yamlQuote(%q) = %q, want %q", tt.value, got, tt.want)
			}
		})
	}
}

// TestSetMaintenanceMode_InvalidMode verifies unrecognized mode strings are
// rejected before any file I/O occurs (no CONFIG_DIR side effects for an
// invalid mode).
func TestSetMaintenanceMode_InvalidMode(t *testing.T) {
	err := setMaintenanceMode("bogus")
	if err == nil {
		t.Fatal("setMaintenanceMode(\"bogus\") = nil, want error")
	}
	if !strings.Contains(err.Error(), "invalid mode") {
		t.Errorf("error = %q, want substring \"invalid mode\"", err.Error())
	}
}

// TestSetMaintenanceMode_WritesConfig verifies both the "prod"/"dev"
// shorthand and full mode names normalize correctly and are written to
// CONFIG_DIR/server.yml.
func TestSetMaintenanceMode_WritesConfig(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"shorthand_prod", "prod", "production"},
		{"shorthand_dev", "dev", "development"},
		{"full_production", "production", "production"},
		{"full_development", "development", "development"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("CONFIG_DIR", dir)

			if err := setMaintenanceMode(tt.input); err != nil {
				t.Fatalf("setMaintenanceMode(%q) error = %v", tt.input, err)
			}

			data, err := os.ReadFile(filepath.Join(dir, "server.yml"))
			if err != nil {
				t.Fatalf("server.yml not written: %v", err)
			}
			if !strings.Contains(string(data), "mode: "+tt.want) {
				t.Errorf("server.yml content = %q, want it to contain %q", data, "mode: "+tt.want)
			}
		})
	}
}

// TestUpdateYAMLKey covers appending a new key when the section doesn't
// exist yet, replacing an existing key in place, and leaving other
// sections/keys untouched.
func TestUpdateYAMLKey(t *testing.T) {
	t.Run("appends_when_missing", func(t *testing.T) {
		got := updateYAMLKey("", "server.mode", "production")
		if !strings.Contains(got, "server:") || !strings.Contains(got, "mode: production") {
			t.Errorf("updateYAMLKey() = %q, want new server section with mode key", got)
		}
	})

	t.Run("replaces_existing_key_in_section", func(t *testing.T) {
		existing := "server:\n  mode: development\n  port: 8080\n"
		got := updateYAMLKey(existing, "server.mode", "production")
		if !strings.Contains(got, "mode: production") {
			t.Errorf("updateYAMLKey() = %q, want updated mode", got)
		}
		if strings.Contains(got, "mode: development") {
			t.Errorf("updateYAMLKey() = %q, old value still present", got)
		}
		if !strings.Contains(got, "port: 8080") {
			t.Errorf("updateYAMLKey() = %q, unrelated key was lost", got)
		}
	})

	t.Run("does_not_touch_other_sections", func(t *testing.T) {
		existing := "auth:\n  timeout: 24h\nserver:\n  mode: development\n"
		got := updateYAMLKey(existing, "server.mode", "production")
		if !strings.Contains(got, "timeout: 24h") {
			t.Errorf("updateYAMLKey() = %q, unrelated section was modified", got)
		}
	})
}

// TestHashPasswordArgon2id verifies the output matches the documented
// Argon2id encoding ($argon2id$v=19$m=65536,t=3,p=4$salt$hash), that two
// hashes of the same password differ (random salt), and that no error is
// returned for a normal input.
func TestHashPasswordArgon2id(t *testing.T) {
	hash1, err := hashPasswordArgon2id("correct horse battery staple")
	if err != nil {
		t.Fatalf("hashPasswordArgon2id() error = %v", err)
	}

	wantPrefix := "$argon2id$v=19$m=65536,t=3,p=4$"
	if !strings.HasPrefix(hash1, wantPrefix) {
		t.Errorf("hash = %q, want prefix %q", hash1, wantPrefix)
	}

	parts := strings.Split(hash1, "$")
	if len(parts) != 6 {
		t.Fatalf("hash has %d $-delimited parts, want 6 (got %q)", len(parts), hash1)
	}

	hash2, err := hashPasswordArgon2id("correct horse battery staple")
	if err != nil {
		t.Fatalf("hashPasswordArgon2id() second call error = %v", err)
	}
	if hash1 == hash2 {
		t.Error("two hashes of the same password are identical; salt is not random")
	}
}

// TestVerifyDirectoryWritable covers: directory doesn't exist (auto-create),
// directory exists and is writable, and the write-test probe file being
// cleaned up afterward.
func TestVerifyDirectoryWritable(t *testing.T) {
	t.Run("creates_missing_directory", func(t *testing.T) {
		base := t.TempDir()
		dir := filepath.Join(base, "does-not-exist-yet")
		if err := verifyDirectoryWritable(dir); err != nil {
			t.Fatalf("verifyDirectoryWritable() error = %v", err)
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("directory was not created: %v", err)
		}
	})

	t.Run("existing_writable_directory_leaves_no_probe_file", func(t *testing.T) {
		dir := t.TempDir()
		if err := verifyDirectoryWritable(dir); err != nil {
			t.Fatalf("verifyDirectoryWritable() error = %v", err)
		}
		if _, err := os.Stat(filepath.Join(dir, ".write-test")); !os.IsNotExist(err) {
			t.Error(".write-test probe file was not cleaned up")
		}
	})

	t.Run("path_is_a_file_not_a_directory", func(t *testing.T) {
		base := t.TempDir()
		filePath := filepath.Join(base, "not-a-dir")
		if err := os.WriteFile(filePath, []byte("x"), 0644); err != nil {
			t.Fatalf("setup: %v", err)
		}
		if err := verifyDirectoryWritable(filePath); err == nil {
			t.Error("verifyDirectoryWritable() on a regular file = nil, want error")
		}
	})
}

// TestVerifyDatabaseFile covers a missing file, a valid in-memory SQLite
// database opened via a shared-cache DSN (per testing-rules.md), and a file
// that exists but is not a valid database.
func TestVerifyDatabaseFile(t *testing.T) {
	t.Run("missing_file_errors", func(t *testing.T) {
		if err := verifyDatabaseFile(filepath.Join(t.TempDir(), "nope.db")); err == nil {
			t.Error("verifyDatabaseFile() on missing file = nil, want error")
		}
	})

	t.Run("valid_sqlite_file_ok", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "server.db")
		setupDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("setup: sql.Open error = %v", err)
		}
		if _, err := setupDB.Exec("CREATE TABLE t (id INTEGER)"); err != nil {
			t.Fatalf("setup: create table error = %v", err)
		}
		_ = setupDB.Close()

		if err := verifyDatabaseFile(dbPath); err != nil {
			t.Errorf("verifyDatabaseFile() error = %v, want nil for valid db file", err)
		}
	})

	t.Run("non_database_file_errors", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "not-a-db.db")
		if err := os.WriteFile(path, []byte("this is not a sqlite file"), 0644); err != nil {
			t.Fatalf("setup: %v", err)
		}
		if err := verifyDatabaseFile(path); err == nil {
			t.Error("verifyDatabaseFile() on garbage file = nil, want error")
		}
	})
}

// TestVerifyAdminExists covers: no admins table at all
// (query error), table present but empty (zero admins), and table with at
// least one row. The populated cases build the table from the real
// database.ServerSchema.
func TestVerifyAdminExists(t *testing.T) {
	t.Run("missing_table_errors", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "empty.db")
		setupDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("setup: %v", err)
		}
		_ = setupDB.Close()

		if err := verifyAdminExists(dbPath); err == nil {
			t.Error("verifyAdminExists() with no table = nil, want error")
		}
	})

	t.Run("zero_admins_errors", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "users.db")
		applySchema(t, dbPath, database.UsersSchema)

		if err := verifyAdminExists(dbPath); err == nil {
			t.Error("verifyAdminExists() with zero rows = nil, want error")
		}
	})

	t.Run("admin_present_ok", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "users.db")
		applySchema(t, dbPath, database.UsersSchema)
		// username, email and password_hash are all NOT NULL in the real schema.
		execFixture(t, dbPath,
			"INSERT INTO admins (id, username, email, password_hash) VALUES (1, ?, ?, ?)",
			"admin", "admin@example.com", "hash",
		)

		if err := verifyAdminExists(dbPath); err != nil {
			t.Errorf("verifyAdminExists() error = %v, want nil with one admin present", err)
		}
	})
}

// TestOpenDatabase_Succeeds is a regression test confirming openDatabase
// opens a real SQLite file: it previously called sql.Open("sqlite3", dbPath),
// but the only SQLite driver imported and registered anywhere in this
// codebase is modernc.org/sqlite, which registers itself as "sqlite" (not
// "sqlite3") -- database/sql.Open does not validate the driver name eagerly,
// so the mismatch only surfaced on Ping with an "unknown driver" error. Now
// that openDatabase uses "sqlite" (AI.md requirements), it must succeed.
func TestOpenDatabase_Succeeds(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "server.db")
	setupDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	_ = setupDB.Close()

	store, err := openDatabase(dbPath)
	if err != nil {
		t.Fatalf("openDatabase() error = %v, want nil", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close opened database: %v", err)
		}
	})
}

// TestVerifySystem_AllMissing covers the failure path: no server.db, no
// users.db, no server.yml, and no geoip directory. Missing server.db/
// users.db are hard failures; missing server.yml/geoip are warnings only,
// so the overall result must still be a "verification failed" error
// counting exactly the two hard failures.
func TestVerifySystem_AllMissing(t *testing.T) {
	base := t.TempDir()
	t.Setenv("DATA_DIR", filepath.Join(base, "data"))
	t.Setenv("CONFIG_DIR", filepath.Join(base, "config"))
	t.Setenv("LOG_DIR", filepath.Join(base, "log"))

	var err error
	out := captureStdout(t, func() { err = verifySystem() })

	if err == nil {
		t.Fatal("verifySystem() with nothing set up = nil, want error")
	}
	if !strings.Contains(err.Error(), "verification failed") {
		t.Errorf("error = %q, want substring %q", err.Error(), "verification failed")
	}
	if !strings.Contains(out, "System verification failed with 2 error(s)") {
		t.Errorf("output = %q, want it to report 2 errors", out)
	}
}

// TestVerifySystem_AllPresent covers the success path: valid server.db and
// users.db files, an admin row present, server.yml present, and writable
// log/data directories -- verifySystem must return nil.
func TestVerifySystem_AllPresent(t *testing.T) {
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	configDir := filepath.Join(base, "config")
	logDir := filepath.Join(base, "log")
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("LOG_DIR", logDir)

	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	serverDBPath := filepath.Join(dbDir, "server.db")
	applySchema(t, serverDBPath, database.ServerSchema)

	// Server Admin accounts live in users.db (AI.md requirements).
	usersDBPath := filepath.Join(dbDir, "users.db")
	applySchema(t, usersDBPath, database.UsersSchema)
	// username, email and password_hash are all NOT NULL in the real schema.
	execFixture(t, usersDBPath,
		"INSERT INTO admins (id, username, email, password_hash) VALUES (1, ?, ?, ?)",
		"admin", "admin@example.com", "hash",
	)

	if err := os.MkdirAll(configDir, 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server:\n  mode: production\n"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "geoip"), 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}

	var verr error
	out := captureStdout(t, func() { verr = verifySystem() })

	if verr != nil {
		t.Fatalf("verifySystem() error = %v, want nil when everything is present", verr)
	}
	if !strings.Contains(out, "System verification completed successfully") {
		t.Errorf("output = %q, want success message", out)
	}
}

// TestAdminRecoverySetup_MissingDatabase verifies first-run setup initializes
// only the token hash when the database has not been created yet.
func TestAdminRecoverySetup_MissingDatabase(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("CONFIG_DIR", configDir)
	var setupErr error
	output := captureStdout(t, func() {
		setupErr = adminRecoverySetup("")
	})
	if setupErr != nil {
		t.Fatalf("adminRecoverySetup() without a database = %v, want first-run initialization", setupErr)
	}
	if !util.SetupTokenExists(configDir) {
		t.Fatal("first-run setup did not persist its token hash")
	}
	if strings.Contains(output, "Setup token (shown once):") {
		t.Fatalf("non-TTY output disclosed the setup token: %q", output)
	}
}

// TestAdminRecoverySetup_FirstRun covers the first-run path (no admins exist):
// adminRecoverySetup should display a setup token and return without prompting.
// Per AI.md requirements, the actual credential creation happens via WebUI wizard.
func TestAdminRecoverySetup_FirstRun(t *testing.T) {
	dataDir := t.TempDir()
	configDir := t.TempDir()
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	dbPath := filepath.Join(dbDir, "server.db")
	applySchema(t, dbPath, database.ServerSchema)
	applySchema(t, filepath.Join(dbDir, "users.db"), database.UsersSchema)

	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONFIG_DIR", configDir)

	var err error
	output := captureStdout(t, func() {
		err = adminRecoverySetup("")
	})
	if err != nil {
		t.Fatalf("adminRecoverySetup(\"\") first-run = %v, want nil", err)
	}
	if !strings.Contains(output, "First-run detected") {
		t.Errorf("output = %q, want it to indicate first-run", output)
	}
	if strings.Contains(output, "Setup token (shown once):") {
		t.Errorf("non-TTY output disclosed setup token: %q", output)
	}
	if !util.SetupTokenExists(configDir) {
		t.Fatal("first-run setup did not persist a token hash")
	}
}

// TestAdminRecoverySetup_FirstRun_ShowsToken verifies that on first-run (empty database),
// adminRecoverySetup displays a unique setup token without database modification.
// Per AI.md requirements, the actual credential setup happens via WebUI wizard with the token.
func TestAdminRecoverySetup_FirstRun_ShowsToken(t *testing.T) {
	dataDir := t.TempDir()
	configDir := t.TempDir()
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		t.Fatalf("setup: %v", err)
	}
	dbPath := filepath.Join(dbDir, "server.db")
	applySchema(t, dbPath, database.ServerSchema)
	applySchema(t, filepath.Join(dbDir, "users.db"), database.UsersSchema)

	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONFIG_DIR", configDir)

	var err error
	out := captureStdout(t, func() {
		err = adminRecoverySetup("")
	})
	if err != nil {
		t.Fatalf("adminRecoverySetup(\"\") first-run error = %v, want nil", err)
	}

	// Setup token disclosure is forbidden when stdout is not a TTY.
	if !strings.Contains(out, "First-run detected") {
		t.Errorf("output missing first-run indicator")
	}
	if strings.Contains(out, "Setup token (shown once):") {
		t.Errorf("non-TTY output disclosed setup token: %q", out)
	}
	if !util.SetupTokenExists(configDir) {
		t.Fatal("first-run setup did not persist a token hash")
	}

	// Verify no admin account was created (setup only shows token; WebUI creates account)
	verifyDB, err := sql.Open("sqlite", filepath.Join(filepath.Dir(dbPath), "users.db"))
	if err != nil {
		t.Fatalf("verify DB open: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()

	var count int
	if err := verifyDB.QueryRow("SELECT COUNT(*) FROM admins").Scan(&count); err != nil {
		t.Fatalf("verify query: %v", err)
	}
	if count != 0 {
		t.Errorf("admin account count = %d, want 0 (setup only shows token, doesn't create account)", count)
	}
}

// TestAdminRecoverySetupCredentialsPreservesAdmin verifies setup starts only
// the scoped recovery flow and preserves existing admin and server state.
func TestAdminRecoverySetupCredentialsPreservesAdmin(t *testing.T) {
	dataDir := t.TempDir()
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0755); err != nil {
		t.Fatalf("create database directory: %v", err)
	}
	usersPath := filepath.Join(dbDir, "users.db")
	serverPath := filepath.Join(dbDir, "server.db")
	applySchema(t, usersPath, database.UsersSchema)
	applySchema(t, serverPath, database.ServerSchema)
	configDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONFIG_DIR", configDir)

	execFixture(t, usersPath, "INSERT INTO admins (id, username, email, password_hash, is_super_admin, is_active) VALUES (1, 'root', 'root@example.com', 'hash', 1, 1)")
	execFixture(t, usersPath, "INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4) VALUES ('admin', 1, 'profile', 'adm-hash', 'adm_1234', '1234')")
	execFixture(t, usersPath, "INSERT INTO users (id, username, email, password_hash) VALUES (5, 'weather', 'w@example.com', 'hash')")
	execFixture(t, usersPath, "INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4) VALUES ('user', 5, 'cli', 'usr-hash', 'usr_1234', '1234')")
	execFixture(t, serverPath, "INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at) VALUES ('s1', 'h1', 1, '2099-01-01 00:00:00')")
	if err := util.SaveRecoverySetupToken(configDir, "previous-restore-token", "restore"); err != nil {
		t.Fatalf("seed restore recovery marker: %v", err)
	}

	var recoveryErr error
	output := captureStdout(t, func() {
		withStdin(t, "credentials\nRECOVER CREDENTIALS\n", func() {
			recoveryErr = adminRecoverySetupWithOptions("", true, true, os.Stdin)
		})
	})
	if recoveryErr != nil {
		t.Fatalf("adminRecoverySetupWithOptions() = %v", recoveryErr)
	}
	if !strings.Contains(output, "Setup token (shown once): ") {
		t.Fatalf("recovery output did not disclose the token once: %q", output)
	}
	scope, err := util.SetupTokenRecoveryScope(configDir)
	if err != nil || scope != "credentials" {
		t.Fatalf("recovery scope = %q, %v; want credentials", scope, err)
	}
	replacedRestore, err := util.SetupTokenReplacedRestore(configDir)
	if err != nil || !replacedRestore {
		t.Fatalf("recovery replacement metadata = (%t, %v), want true", replacedRestore, err)
	}

	count := func(dbPath, query string) int {
		verifyDB, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatalf("open %s: %v", dbPath, err)
		}
		defer func() { _ = verifyDB.Close() }()
		var n int
		if err := verifyDB.QueryRow(query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		return n
	}

	for _, check := range []struct {
		path, query string
		want        int
	}{
		{usersPath, "SELECT COUNT(*) FROM admins WHERE id = 1 AND username = 'root' AND is_super_admin = 1 AND is_active = 1", 1},
		{usersPath, "SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id = 1 AND name = 'profile' AND token_hash = 'adm-hash'", 1},
		{serverPath, "SELECT COUNT(*) FROM admin_sessions WHERE admin_id = 1", 1},
		{usersPath, "SELECT COUNT(*) FROM users", 1},
		{usersPath, "SELECT COUNT(*) FROM tokens WHERE owner_type = 'user'", 1},
	} {
		if got := count(check.path, check.query); got != check.want {
			t.Errorf("%s = %d, want %d", check.query, got, check.want)
		}
	}
}

func TestAdminRecoverySetupMFAResetsPrimaryFactorsAndAudits(t *testing.T) {
	dataDir := t.TempDir()
	dbDir := filepath.Join(dataDir, "db")
	if err := os.MkdirAll(dbDir, 0700); err != nil {
		t.Fatalf("create database directory: %v", err)
	}
	usersPath := filepath.Join(dbDir, "users.db")
	serverPath := filepath.Join(dbDir, "server.db")
	applySchema(t, usersPath, database.UsersSchema)
	applySchema(t, serverPath, database.ServerSchema)
	configDir := t.TempDir()
	logDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONFIG_DIR", configDir)
	execFixture(t, usersPath, "INSERT INTO admins (id, username, email, password_hash, is_super_admin, is_active) VALUES (1, 'root', 'root@example.test', 'hash', 1, 1), (2, 'operator', 'operator@example.test', 'hash', 0, 1)")
	execFixture(t, usersPath, "INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4) VALUES ('admin', 1, 'profile', 'profile-hash', 'adm_test', 'test')")
	execFixture(t, serverPath, "INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at) VALUES ('primary-session', 'session-hash', 1, '2099-01-01 00:00:00')")
	execFixture(t, usersPath, "INSERT INTO users (id, username, email, password_hash) VALUES (5, 'weather', 'weather@example.test', 'hash')")
	for _, account := range []struct {
		id       int
		typeName string
	}{
		{1, "admin"}, {2, "admin"}, {5, "user"},
	} {
		execFixture(t, usersPath, "INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES (?, ?, 'sealed', 'active')", account.typeName, account.id)
		accountID := strconv.Itoa(account.id)
		execFixture(t, usersPath, "INSERT INTO passkeys (id, credential_id, user_type, user_id, name, public_key, rp_id, credential_json) VALUES (?, ?, ?, ?, 'key', 'public', 'example.test', '{}')", account.typeName+"-"+accountID, "credential-"+accountID, account.typeName, account.id)
		execFixture(t, usersPath, "INSERT INTO recovery_keys (user_type, user_id, set_id, key_hash, state) VALUES (?, ?, 'set', ?, 'active')", account.typeName, account.id, "hash-"+accountID)
		execFixture(t, usersPath, "INSERT INTO recovery_acknowledgements (id_hash, user_type, user_id, credential_kind, credential_id, set_id, expires_at) VALUES (?, ?, ?, 'totp', '1', 'set', 9999999999)", "ack-"+accountID, account.typeName, account.id)
	}

	var recoveryErr error
	output := captureStdout(t, func() {
		withStdin(t, "mfa\nRECOVER MFA\n", func() {
			recoveryErr = adminRecoverySetupWithLogDir("", true, true, logDir, os.Stdin)
		})
	})
	if recoveryErr != nil {
		t.Fatalf("adminRecoverySetupWithLogDir() = %v", recoveryErr)
	}
	if strings.Contains(output, "Setup token (shown once):") {
		t.Fatalf("MFA recovery unexpectedly issued a setup token: %q", output)
	}

	verifyDB, err := sql.Open("sqlite", usersPath)
	if err != nil {
		t.Fatalf("open users database: %v", err)
	}
	defer func() { _ = verifyDB.Close() }()
	for _, table := range []string{"totp_secrets", "passkeys", "recovery_keys", "recovery_acknowledgements"} {
		var primaryCount, otherCount int
		if err := verifyDB.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE user_type = 'admin' AND user_id = 1").Scan(&primaryCount); err != nil {
			t.Fatalf("count primary %s: %v", table, err)
		}
		if err := verifyDB.QueryRow("SELECT COUNT(*) FROM " + table + " WHERE user_id <> 1").Scan(&otherCount); err != nil {
			t.Fatalf("count other %s: %v", table, err)
		}
		if primaryCount != 0 || otherCount != 2 {
			t.Errorf("%s rows after recovery: primary=%d other=%d, want 0 and 2", table, primaryCount, otherCount)
		}
	}
	var passwordHash string
	if err := verifyDB.QueryRow("SELECT password_hash FROM admins WHERE id = 1").Scan(&passwordHash); err != nil || passwordHash != "hash" {
		t.Fatalf("primary password hash after MFA reset = %q, err=%v", passwordHash, err)
	}
	var tokenCount, sessionCount int
	if err := verifyDB.QueryRow("SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id = 1 AND name = 'profile' AND token_hash = 'profile-hash'").Scan(&tokenCount); err != nil || tokenCount != 1 {
		t.Fatalf("primary profile token count after MFA reset = %d, err=%v", tokenCount, err)
	}
	serverDB, err := sql.Open("sqlite", serverPath)
	if err != nil {
		t.Fatalf("open server database: %v", err)
	}
	defer func() { _ = serverDB.Close() }()
	if err := serverDB.QueryRow("SELECT COUNT(*) FROM admin_sessions WHERE admin_id = 1").Scan(&sessionCount); err != nil || sessionCount != 1 {
		t.Fatalf("primary session count after MFA reset = %d, err=%v", sessionCount, err)
	}
	auditFiles, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("list audit files: %v", err)
	}
	var auditData []byte
	for _, file := range auditFiles {
		data, err := os.ReadFile(filepath.Join(logDir, file.Name()))
		if err != nil {
			t.Fatalf("read audit file %q: %v", file.Name(), err)
		}
		auditData = append(auditData, data...)
	}
	if !strings.Contains(string(auditData), "admin.mfa_recovered") {
		t.Fatalf("MFA recovery audit event missing: %s", auditData)
	}
}
