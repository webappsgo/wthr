package app

import (
	"database/sql"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
)

// newStatusTestServerDB opens a fresh in-memory SQLite database standing in
// for server.db. showServerStatus only ever runs "SELECT 1" against it via
// HealthCheck, so no schema needs to be applied.
func newStatusTestServerDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:main_status_server_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open server db: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close server database: %v", err)
		}
	})
	return db
}

// newStatusTestUsersDB opens a fresh in-memory SQLite database with the real
// UsersSchema applied, mirroring server/handler/handler_helpers_test.go's
// newTestUsersDB. showServerStatus queries users, tokens, and
// user_saved_locations directly through database.GetUsersDB(), so those
// tables must exist.
func newStatusTestUsersDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:main_status_users_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open users db: %v", err)
	}
	if _, err := db.Exec(database.UsersSchema); err != nil {
		if closeErr := db.Close(); closeErr != nil {
			t.Errorf("close users database after schema failure: %v", closeErr)
		}
		t.Fatalf("apply UsersSchema: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close users database: %v", err)
		}
	})
	return db
}

// wireStatusTestDualDB registers serverDB/usersDB as the package-level
// database.DualDB that showServerStatus reads via database.GetUsersDB(),
// and restores the previous global state afterward so tests don't leak
// state into each other (same convention as
// server/handler/handler_helpers_test.go's setGlobalTestDualDB).
func wireStatusTestDualDB(t *testing.T, serverDB, usersDB *sql.DB) {
	t.Helper()
	database.SetGlobalDualDB(&database.DualDB{Server: serverDB, Users: usersDB})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })
}

// captureStatusStdout redirects os.Stdout to a pipe for the duration of fn
// and returns everything written to it, following the convention already
// established in common/banner/banner_test.go.
func captureStatusStdout(t *testing.T, fn func()) string {
	t.Helper()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error: %v", err)
	}
	orig := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()

	if err := w.Close(); err != nil {
		t.Fatalf("pipe close error: %v", err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("pipe read error: %v", err)
	}
	return string(out)
}

// TestShowServerStatus_Healthy verifies the health-check happy path: a live
// server DB connection makes HealthCheck's "SELECT 1" succeed, so the
// function must report healthy (return true) and print "connected" status.
func TestShowServerStatus_Healthy(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)

	db := database.NewStore(serverDB)

	var got bool
	out := captureStatusStdout(t, func() {
		got = showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
	})

	if !got {
		t.Fatalf("showServerStatus() = false, want true for a healthy in-memory DB")
	}
	if !strings.Contains(out, "OK: Healthy") {
		t.Errorf("output missing healthy status banner, got:\n%s", out)
	}
	if !strings.Contains(out, "Status:         connected") {
		t.Errorf("output missing connected DB status, got:\n%s", out)
	}
	if !strings.Contains(out, "First Run:      false") {
		t.Errorf("output did not reflect isFirstRun=false, got:\n%s", out)
	}
}

// TestShowServerStatus_UnhealthyOnClosedDB verifies the health-check failure
// path: closing the server DB before the call makes HealthCheck's
// "SELECT 1" fail, so the function must report unhealthy (return false) and
// print the disconnected status rather than crash.
func TestShowServerStatus_UnhealthyOnClosedDB(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)

	db := database.NewStore(serverDB)
	if err := serverDB.Close(); err != nil {
		t.Fatalf("close server db: %v", err)
	}

	var got bool
	out := captureStatusStdout(t, func() {
		got = showServerStatus(db, "/tmp/wthr-status-test/server.db", true)
	})

	if got {
		t.Fatalf("showServerStatus() = true, want false when the DB connection is closed")
	}
	if !strings.Contains(out, "Unhealthy (Database Error)") {
		t.Errorf("output missing unhealthy status banner, got:\n%s", out)
	}
	if !strings.Contains(out, "First Run:      true") {
		t.Errorf("output did not reflect isFirstRun=true, got:\n%s", out)
	}
}

// TestShowServerStatus_CountsReflectRows verifies the three COUNT(*) queries
// against the users DB actually surface real row counts in the printed
// output, not just static zeros.
func TestShowServerStatus_CountsReflectRows(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)

	if _, err := usersDB.Exec(
		`INSERT INTO users (username, email, password_hash) VALUES (?, ?, ?)`,
		"statususer", "status@example.test", "argon2id$fakehash",
	); err != nil {
		t.Fatalf("insert users row: %v", err)
	}

	db := database.NewStore(serverDB)

	out := captureStatusStdout(t, func() {
		showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
	})

	if !strings.Contains(out, "Users:          1") {
		t.Errorf("output did not reflect inserted user row, got:\n%s", out)
	}
	if !strings.Contains(out, "Locations:      0") {
		t.Errorf("output did not reflect zero saved locations, got:\n%s", out)
	}
	if !strings.Contains(out, "Active Tokens:  0") {
		t.Errorf("output did not reflect zero active tokens, got:\n%s", out)
	}
}

// TestShowServerStatusUsesConfiguredAddressAndIgnoresUnsupportedOverrides verifies
// the status output follows server.address and ignores legacy environment names.
func TestShowServerStatusUsesConfiguredAddressAndIgnoresUnsupportedOverrides(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)
	originalConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Address = "127.0.0.1"
	cfg.Server.Port = 4242
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })

	t.Setenv("LISTEN", "")
	t.Setenv("SERVER_ADDRESS", "192.0.2.99")
	t.Setenv("REVERSE_PROXY", "true")
	t.Setenv("PORT", "")

	db := database.NewStore(serverDB)

	out := captureStatusStdout(t, func() {
		showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
	})

	if !strings.Contains(out, "Listen Address: 127.0.0.1:4242\n") {
		t.Errorf("output missing configured listen address line, got:\n%s", out)
	}
}

// TestShowServerStatus_DefaultAddressMode verifies that the configured
// dual-stack address is displayed as the all-interfaces listener.
func TestShowServerStatus_DefaultAddressMode(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)
	originalConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Address = "[::]"
	cfg.Server.Port = 3000
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })

	t.Setenv("LISTEN", "")
	t.Setenv("SERVER_ADDRESS", "")
	t.Setenv("REVERSE_PROXY", "")
	t.Setenv("PORT", "")

	db := database.NewStore(serverDB)

	out := captureStatusStdout(t, func() {
		showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
	})

	if !strings.Contains(out, "Listen Address: :::3000 (all interfaces)") {
		t.Errorf("output missing default all-interfaces listen address line, got:\n%s", out)
	}
}

// TestShowServerStatus_ExplicitListenAddress verifies an explicit LISTEN
// value is used verbatim, with no addressMode annotation appended.
func TestShowServerStatus_ExplicitListenAddress(t *testing.T) {
	serverDB := newStatusTestServerDB(t)
	usersDB := newStatusTestUsersDB(t)
	wireStatusTestDualDB(t, serverDB, usersDB)

	t.Setenv("LISTEN", "192.0.2.10")
	t.Setenv("SERVER_ADDRESS", "")
	t.Setenv("REVERSE_PROXY", "true")
	t.Setenv("PORT", "9000")

	db := database.NewStore(serverDB)

	out := captureStatusStdout(t, func() {
		showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
	})

	// An explicit LISTEN value must win over REVERSE_PROXY and be printed
	// with no addressMode suffix at all.
	if !strings.Contains(out, "Listen Address: 192.0.2.10:9000\n") {
		t.Errorf("output missing explicit listen address line, got:\n%s", out)
	}
}

// TestShowServerStatusEnvironmentResolution verifies MODE overrides the
// configured mode and the unsupported ENVIRONMENT alias is ignored.
func TestShowServerStatusEnvironmentResolution(t *testing.T) {
	tests := []struct {
		name        string
		mode        string
		environment string
		want        string
	}{
		{"MODE set directly", "debug", "", "debug"},
		{"ENVIRONMENT is ignored", "", "legacy-mode", "development"},
		{"MODE takes priority over ENVIRONMENT", "debug", "legacy-mode", "debug"},
		{"configured mode is used when MODE is empty", "", "", "development"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			serverDB := newStatusTestServerDB(t)
			usersDB := newStatusTestUsersDB(t)
			wireStatusTestDualDB(t, serverDB, usersDB)

			t.Setenv("MODE", tt.mode)
			t.Setenv("ENVIRONMENT", tt.environment)
			originalConfig := config.GetGlobalConfig()
			cfg := config.DefaultAppConfig()
			cfg.Server.Mode = "development"
			config.SetGlobalConfig(cfg)
			t.Cleanup(func() { config.SetGlobalConfig(originalConfig) })

			db := database.NewStore(serverDB)

			out := captureStatusStdout(t, func() {
				showServerStatus(db, "/tmp/wthr-status-test/server.db", false)
			})

			if !strings.Contains(out, "Environment:    "+tt.want) {
				t.Errorf("output missing expected environment line %q, got:\n%s", tt.want, out)
			}
		})
	}
}
