package middleware

import (
	"database/sql"
	"fmt"
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	utils "github.com/webappsgo/wthr/src/util"
	_ "modernc.org/sqlite"
)

// setupTestConfigDir is fixed once for the whole test binary, before
// path.GetInstance()'s sync.Once fires for the first time. path.Initialize
// (src/path/paths.go:373-388) is process-global and one-shot: whichever
// CONFIG_DIR value is present the first time any code calls
// path.GetInstance()/path.GetConfigDir() wins for the remainder of the
// process, so per-test os.Setenv/t.Setenv calls after that point are
// silently ignored. TestMain pins it to a throwaway temp directory (never
// the project tree, per PART 29) before any test runs, so setup.go's calls
// to path.GetConfigDir() are test-isolated instead of touching a real
// system config path.
var setupTestConfigDir string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "wthr-middleware-setup-test-")
	if err != nil {
		panic(err)
	}
	setupTestConfigDir = dir
	if err := os.Setenv("CONFIG_DIR", dir); err != nil {
		panic(err)
	}
	// Force initialization now, under our controlled CONFIG_DIR, before any
	// test can race path.GetInstance() with a different expectation.
	_ = paths.GetConfigDir()

	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func openSetupTestServerDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:setup_server_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open server sqlite: %v", err)
	}
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply ServerSchema: %v", err)
	}
	// Server Admin accounts live in users.db (AI.md PART 12); this single connection serves as both
	if _, err := db.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply UsersSchema: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close server database: %v", err)
		}
	})

	// SetupTokenRequired/BlockSetupAfterComplete/BlockSetupAfterAdminExists
	// all query the global database handles directly, so they no longer take a
	// db parameter; this global dual-DB registration is what they actually
	// read (the same dead DB parameter pattern remains in
	// auth.go/server_context.go/admin.go's GetByAPIToken, tracked
	// separately in TODO.AI.md).
	database.SetGlobalDualDB(&database.DualDB{Server: db, Users: db})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })

	return db
}

func seedSetupAdmin(t *testing.T, db *sql.DB) {
	t.Helper()
	// Bound through dbtime rather than left to CURRENT_TIMESTAMP so the fixture
	// uses the same writer convention as production code.
	if _, err := db.Exec(`
		INSERT INTO admins (username, email, password_hash, created_at)
		VALUES (?, ?, ?, ?)
	`, "root", "root@example.com", "x", dbtime.FormatSQLTimestamp(time.Now())); err != nil {
		t.Fatalf("seed admin credential: %v", err)
	}
}

// testAppConfig returns a zero-value config; AppConfig.GetAdminPath()
// (src/config/config.go:339-344) already falls back to "admin" when
// Server.AdminPath is empty, matching the CLAUDE.md default admin path.
func testAppConfig() *config.AppConfig {
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
	return cfg
}

// signedProofCookie returns a setup_token_verified cookie carrying a valid
// signed proof for cfg, matching what the verify handler issues.
func signedProofCookie(cfg *config.AppConfig) *http.Cookie {
	return &http.Cookie{
		Name:  "setup_token_verified",
		Value: utils.SignSetupProof(cfg.Server.Security.EncryptionKey, time.Now()),
	}
}

// removeSetupToken guarantees a clean, token-file-absent starting state
// regardless of what a prior test in this file left behind.
func removeSetupToken(t *testing.T) {
	t.Helper()
	_ = os.Remove(setupTestConfigDir + "/setup_token.txt")
}

func writeSetupToken(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(setupTestConfigDir+"/setup_token.txt", []byte("test-token"), 0o600); err != nil {
		t.Fatalf("write setup_token.txt: %v", err)
	}
	t.Cleanup(func() { removeSetupToken(t) })
}

// serveThroughMiddleware runs mw(next) directly against an httptest
// request/recorder pair, mirroring what a chi router would do without
// needing to register actual routes (SetupTokenRequired/
// BlockSetupAfterComplete/etc. never inspect chi route params, only
// r.URL.Path and cookies).
func serveThroughMiddleware(t *testing.T, mw func(http.Handler) http.Handler, req *http.Request, next http.Handler) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	mw(next).ServeHTTP(w, req)
	return w
}

// TestSetupTokenRequired_NonAdminRouteSkipped verifies a request outside the
// configured admin path prefix passes straight through untouched.
func TestSetupTokenRequired_NonAdminRouteSkipped(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for a non-admin route", w.Code)
	}
}

// TestSetupTokenRequired_SetupRouteSkipped verifies the setup wizard route
// itself is exempted from this middleware (it handles its own auth).
func TestSetupTokenRequired_SetupRouteSkipped(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for the setup wizard route", w.Code)
	}
}

// TestSetupTokenRequired_AdminExistsPassesThrough verifies that once an
// admin account exists, the middleware steps aside for the normal auth flow.
func TestSetupTokenRequired_AdminExistsPassesThrough(t *testing.T) {
	db := openSetupTestServerDB(t)
	seedSetupAdmin(t, db)
	cfg := testAppConfig()

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/server/administration/dashboard", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (normal auth flow) once an admin exists", w.Code)
	}
}

// TestSetupTokenRequired_NoAdminNoTokenFileShows503 verifies that with no
// admin account and no setup token file present, the middleware fails
// closed with a 503 error page rather than silently proceeding.
func TestSetupTokenRequired_NoAdminNoTokenFileShows503(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	removeSetupToken(t)

	SetHTMLTemplates(template.Must(template.New("page/error.tmpl").Parse("error stub {{.error}}|{{.message}}")))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want the 503 error page instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503 when no admin exists and no setup token file is present", w.Code)
	}
	// setupTranslate returns the raw key when no global i18n instance is
	// registered, and the English value when one is (either shape is correct).
	body := w.Body.String()
	if !strings.Contains(body, "errors.setup.incomplete") && !strings.Contains(body, "Server setup incomplete") {
		t.Errorf("body = %q, want the setup-incomplete key or its English translation", body)
	}
}

// TestSetupTokenRequired_NoAdminTokenFileUnverifiedShowsForm verifies that
// with a setup token file present but no verified cookie, the token entry
// form is rendered.
func TestSetupTokenRequired_NoAdminTokenFileUnverifiedShowsForm(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	writeSetupToken(t)

	SetHTMLTemplates(template.Must(template.New("admin/setup_token.tmpl").Parse("token form stub")))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want the token entry form instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 (token entry form)", w.Code)
	}
}

// TestSetupTokenRequired_NoAdminAdminSubPathRedirectsToRoot verifies that
// before setup, the token entry form is served only at the admin root and
// every other admin sub-path redirects there, so an unauthenticated
// /server/administration/dashboard never returns the form with a 200.
func TestSetupTokenRequired_NoAdminAdminSubPathRedirectsToRoot(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	writeSetupToken(t)

	SetHTMLTemplates(template.Must(template.New("admin/setup_token.tmpl").Parse("token form stub")))
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want a redirect to the admin root instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration/dashboard", nil)
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusFound {
		t.Errorf("status = %d, want 302 for an admin sub-path before setup", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/server/administration" {
		t.Errorf("Location = %q, want %q", loc, "/server/administration")
	}
}

// TestSetupTokenRequired_VerifiedTokenCookieRedirectsToWizard verifies that
// with a validly signed setup_token_verified cookie, the request is
// redirected straight to the setup wizard.
func TestSetupTokenRequired_VerifiedTokenCookieRedirectsToWizard(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	writeSetupToken(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want a redirect instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration", nil)
	req.AddCookie(signedProofCookie(cfg))
	w := serveThroughMiddleware(t, SetupTokenRequired(cfg), req, next)

	if w.Code != http.StatusFound {
		t.Errorf("status = %d, want 302 redirect to the setup wizard", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/server/administration/setup" {
		t.Errorf("Location = %q, want %q", loc, "/server/administration/setup")
	}
}

// TestBlockSetupAfterComplete_AdminExistsRedirects verifies that once an
// admin exists, setup routes redirect to the admin dashboard instead of
// letting the setup wizard run again.
func TestBlockSetupAfterComplete_AdminExistsRedirects(t *testing.T) {
	db := openSetupTestServerDB(t)
	seedSetupAdmin(t, db)
	cfg := testAppConfig()

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want a redirect instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
	w := serveThroughMiddleware(t, BlockSetupAfterComplete(cfg), req, next)

	if w.Code != http.StatusFound {
		t.Errorf("status = %d, want 302 redirect once setup is complete", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/server/administration/dashboard" {
		t.Errorf("Location = %q, want %q", loc, "/server/administration/dashboard")
	}
}

// TestBlockSetupAfterComplete_NoAdminTokenPresentPassesThrough verifies
// setup is allowed to proceed when no admin exists yet and the setup token
// file is still present.
func TestBlockSetupAfterComplete_NoAdminTokenPresentPassesThrough(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	writeSetupToken(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
	w := serveThroughMiddleware(t, BlockSetupAfterComplete(cfg), req, next)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 to let setup proceed", w.Code)
	}
}

// TestBlockSetupAfterComplete_NoAdminNoTokenRedirectsToAdminRoot verifies
// the inconsistent-state case (no admin, no token file) redirects back to
// the admin root rather than crashing or looping.
func TestBlockSetupAfterComplete_NoAdminNoTokenRedirectsToAdminRoot(t *testing.T) {
	openSetupTestServerDB(t)
	cfg := testAppConfig()
	removeSetupToken(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("wrapped handler reached, want a redirect instead")
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
	w := serveThroughMiddleware(t, BlockSetupAfterComplete(cfg), req, next)

	if w.Code != http.StatusFound {
		t.Errorf("status = %d, want 302 redirect for the inconsistent no-admin/no-token state", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/server/administration" {
		t.Errorf("Location = %q, want %q", loc, "/server/administration")
	}
}

// TestRequireSetupTokenVerified covers both the verified and unverified
// cookie branches; this middleware never touches the DB or filesystem.
func TestRequireSetupTokenVerified(t *testing.T) {
	cfg := testAppConfig()

	tests := []struct {
		name       string
		cookie     *http.Cookie
		wantStatus int
		wantReach  bool
	}{
		{"no cookie redirects", nil, http.StatusFound, false},
		{"wrong value redirects", &http.Cookie{Name: "setup_token_verified", Value: "nope"}, http.StatusFound, false},
		{"literal true is rejected", &http.Cookie{Name: "setup_token_verified", Value: "true"}, http.StatusFound, false},
		{"verified cookie reaches handler", signedProofCookie(cfg), http.StatusOK, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reached := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reached = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
			if tt.cookie != nil {
				req.AddCookie(tt.cookie)
			}
			w := serveThroughMiddleware(t, RequireSetupTokenVerified(cfg), req, next)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
			if reached != tt.wantReach {
				t.Errorf("handler reached = %v, want %v", reached, tt.wantReach)
			}
		})
	}
}

// TestBlockSetupAfterAdminExists covers both branches: an existing admin
// redirects to the dashboard, no admin lets the request through.
func TestBlockSetupAfterAdminExists(t *testing.T) {
	t.Run("admin exists redirects", func(t *testing.T) {
		db := openSetupTestServerDB(t)
		seedSetupAdmin(t, db)
		cfg := testAppConfig()

		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Error("wrapped handler reached, want a redirect instead")
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
		w := serveThroughMiddleware(t, BlockSetupAfterAdminExists(cfg), req, next)

		if w.Code != http.StatusFound {
			t.Errorf("status = %d, want 302 redirect when an admin already exists", w.Code)
		}
	})

	t.Run("no admin passes through", func(t *testing.T) {
		openSetupTestServerDB(t)
		cfg := testAppConfig()

		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
		req := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
		w := serveThroughMiddleware(t, BlockSetupAfterAdminExists(cfg), req, next)

		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200 to let setup proceed when no admin exists", w.Code)
		}
	})
}

// sanity-check that utils.SetupTokenExists observes the same directory these
// tests write to/remove from, guarding against a future path.GetConfigDir()
// refactor silently breaking this file's assumptions.
func TestSetupTestHarness_TokenFileToggleObservedByConfigDir(t *testing.T) {
	if paths.GetConfigDir() != setupTestConfigDir {
		t.Fatalf("paths.GetConfigDir() = %q, want the TestMain-pinned %q - "+
			"CONFIG_DIR override was not honored, likely because something "+
			"else in this test binary called paths.GetInstance() before "+
			"TestMain set CONFIG_DIR", paths.GetConfigDir(), setupTestConfigDir)
	}

	removeSetupToken(t)
	if utils.SetupTokenExists(setupTestConfigDir) {
		t.Fatal("SetupTokenExists = true after removal, want false")
	}
	writeSetupToken(t)
	if !utils.SetupTokenExists(setupTestConfigDir) {
		t.Fatal("SetupTokenExists = false after writing the token file, want true")
	}
}
