package handler

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	paths "github.com/webappsgo/wthr/src/paths"
	utils "github.com/webappsgo/wthr/src/util"
)

// newSetupTestHandler builds a SetupHandler against a fresh in-memory
// server.db/users.db pair wired into the package-level global DB, since
// SetupHandler's methods read via database.GetServerDB() rather than an
// injected field.
func newSetupTestHandler(t *testing.T) (*SetupHandler, *sql.DB) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	return &SetupHandler{DB: storeForDB(serverDB)}, serverDB
}

// writeRealSetupToken writes a real setup_token.txt at the process-wide
// resolved paths.GetConfigDir() location (a sync.Once singleton with no
// per-test override hook), and removes it again on cleanup so tests never
// leak state into each other or the real filesystem.
func writeRealSetupToken(t *testing.T, token string) {
	t.Helper()
	configDir := paths.GetConfigDir()
	if err := utils.SaveSetupToken(configDir, token); err != nil {
		t.Fatalf("save real setup token: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Remove(filepath.Join(configDir, "setup_token.txt"))
	})
}

// TestVerifySetupToken covers one-time setup-token validation without creating
// a browser session or persisting the credential in a cookie.
func TestVerifySetupToken(t *testing.T) {
	t.Run("valid bearer token is accepted without a cookie", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		writeRealSetupToken(t, "correct-setup-token")

		r := httptest.NewRequest(http.MethodPost, "/api/v1/setup/verify-token", nil)
		r.Header.Set("Authorization", "Bearer correct-setup-token")
		w := httptest.NewRecorder()
		h.VerifySetupToken(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if cookies := w.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("setup verification must not set cookies, got %v", cookies)
		}
	})

	t.Run("missing token returns 400", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		raw, _ := json.Marshal(map[string]string{})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/setup/verify-token", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.VerifySetupToken(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("wrong token returns 401", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		writeRealSetupToken(t, "correct-setup-token")

		r := httptest.NewRequest(http.MethodPost, "/api/v1/setup/verify-token", nil)
		r.Header.Set("Authorization", "Bearer totally-wrong")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.VerifySetupToken(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestSetupTOTPUsesSetupTokenWithoutCurrentPassword(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	if _, err := database.GetUsersDB().Exec(`
		INSERT INTO admins (username, email, password_hash, is_super_admin, is_active)
		VALUES ('setup-admin', 'setup-admin@example.test', 'not-used', 1, 1)
	`); err != nil {
		t.Fatalf("seed setup admin: %v", err)
	}
	oldConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	writeRealSetupToken(t, "correct-setup-token")
	r := httptest.NewRequest(http.MethodPost, "/server/administration/setup/totp/setup", nil)
	r.Header.Set("Authorization", "Bearer correct-setup-token")
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()
	h.SetupTOTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var response map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode TOTP setup response: %v", err)
	}
	if response["ok"] != true || response["totp_setup"] == nil {
		t.Fatalf("setup response did not include a pending TOTP setup")
	}
}

// newVerifiedSetupRequest builds a JSON request carrying the one-time setup
// token in the dedicated authentication header.
func newVerifiedSetupRequest(t *testing.T, body map[string]interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()

	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/setup/admin", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")

	writeRealSetupToken(t, "correct-setup-token")
	r.Header.Set("Authorization", "Bearer correct-setup-token")
	return r, w
}

// TestCreateAdmin covers the Primary Admin creation success path (session +
// API token cookies issued, row present in admins), the
// unverified-setup-token 401 guard, and the too-short-password validation
// error.
func TestCreateAdmin(t *testing.T) {
	t.Run("success creates the primary admin and issues cookies", func(t *testing.T) {
		oldConfig := config.GetGlobalConfig()
		config.SetGlobalConfig(nil)
		t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
		h, _ := newSetupTestHandler(t)

		r, w := newVerifiedSetupRequest(t, map[string]interface{}{
			"username":         "administrator",
			"email":            "admin@example.com",
			"password":         "correct-horse-battery-staple",
			"confirm_password": "correct-horse-battery-staple",
		})
		h.CreateAdmin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := database.GetUsersDB().QueryRow(`SELECT COUNT(*) FROM admins WHERE username = ?`, "administrator").Scan(&count); err != nil {
			t.Fatalf("query admin count: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected 1 admin row, got %d", count)
		}
		var emailVerified bool
		if err := database.GetUsersDB().QueryRow(`SELECT email_verified FROM admins WHERE username = ?`, "administrator").Scan(&emailVerified); err != nil {
			t.Fatalf("query primary admin email state: %v", err)
		}
		if !emailVerified {
			t.Fatal("primary admin email should be auto-verified when email verification is disabled")
		}

		hasAPIToken := false
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "setup_api_token" && ck.Value != "" {
				hasAPIToken = true
			}
		}
		if !hasAPIToken {
			t.Fatalf("expected setup_api_token cookie to be set, got %v", w.Result().Cookies())
		}
	})

	t.Run("unverified setup token is rejected with 401", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		raw, _ := json.Marshal(map[string]interface{}{
			"username":         "administrator",
			"email":            "admin@example.com",
			"password":         "correct-horse-battery-staple",
			"confirm_password": "correct-horse-battery-staple",
		})
		r := httptest.NewRequest(http.MethodPost, "/api/v1/setup/admin", bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()
		h.CreateAdmin(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("too-short password is rejected with 400 before touching the DB", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		r, w := newVerifiedSetupRequest(t, map[string]interface{}{
			"username":         "administrator",
			"email":            "admin@example.com",
			"password":         "short",
			"confirm_password": "short",
		})
		h.CreateAdmin(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := database.GetUsersDB().QueryRow(`SELECT COUNT(*) FROM admins`).Scan(&count); err != nil {
			t.Fatalf("query admin count: %v", err)
		}
		if count != 0 {
			t.Fatalf("expected no admin row to be created, got %d", count)
		}
	})
}

// TestGetSetupStatus covers the three status stages: no admin yet (not
// started), admin created but wizard incomplete, and fully completed.
func TestGetSetupStatus(t *testing.T) {
	t.Run("no admin yet reports not_started", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body struct {
			Status     string `json:"status"`
			IsComplete bool   `json:"is_complete"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Status != "not_started" || body.IsComplete {
			t.Fatalf("got status=%q is_complete=%v, want not_started/false", body.Status, body.IsComplete)
		}
	})

	t.Run("setup marked completed reports completed", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		if _, err := database.GetUsersDB().Exec(`
			INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
			VALUES ('administrator', 'admin@example.com', 'hash', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		`); err != nil {
			t.Fatalf("seed admin: %v", err)
		}
		if err := config.WriteSetting("setup.completed", true); err != nil {
			t.Fatalf("seed setup.completed: %v", err)
		}

		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		var body struct {
			Status     string `json:"status"`
			IsComplete bool   `json:"is_complete"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body.Status != "completed" || !body.IsComplete {
			t.Fatalf("got status=%q is_complete=%v, want completed/true", body.Status, body.IsComplete)
		}
	})

	t.Run("DB failure returns 500", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		if _, err := database.GetUsersDB().Exec(`DROP TABLE admins`); err != nil {
			t.Fatalf("drop table: %v", err)
		}

		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})
}

// --- setup_wizard.go (net/http, plain ResponseWriter) ---

// newSetupWizardTestDBs wires a fresh in-memory server/users DB pair into
// the global dual DB, matching the gin-based tests' convention, since
// SetupStatusHandler/SetupWizardHandler also read via database.GetServerDB().
func newSetupWizardTestDBs(t *testing.T) *sql.DB {
	t.Helper()
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	return serverDB
}

// TestSetupStatusHandler_Wizard covers the plain net/http status endpoint's
// method-not-allowed guard and its "not done" JSON payload.
func TestSetupStatusHandler_Wizard(t *testing.T) {
	t.Run("GET with no admins reports setup_done=false", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		r := httptest.NewRequest(http.MethodGet, "/api/setup/status", nil)
		w := httptest.NewRecorder()
		SetupStatusHandler(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body SetupWizardResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if !body.Ok || body.SetupDone {
			t.Fatalf("got ok=%v setup_done=%v, want ok=true setup_done=false", body.Ok, body.SetupDone)
		}
	})

	t.Run("POST is rejected with 405", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		r := httptest.NewRequest(http.MethodPost, "/api/setup/status", nil)
		w := httptest.NewRecorder()
		SetupStatusHandler(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", w.Code)
		}
	})
}

// TestSetupWizardHandler covers the full first-run admin creation success
// path (with a real setup token file), the invalid-setup-token 401, the
// validation-error 400 (weak password), and the already-completed 403.
func TestSetupWizardHandler(t *testing.T) {
	t.Run("valid request creates the first admin", func(t *testing.T) {
		oldConfig := config.GetGlobalConfig()
		config.SetGlobalConfig(nil)
		t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
		newSetupWizardTestDBs(t)
		writeRealSetupToken(t, "wizard-setup-token")

		reqBody, _ := json.Marshal(SetupWizardRequest{
			SetupToken:      "wizard-setup-token",
			Username:        "administrator",
			Email:           "admin@example.com",
			Password:        "CorrectHorse123",
			ConfirmPassword: "CorrectHorse123",
		})
		r := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()
		SetupWizardHandler(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := database.GetUsersDB().QueryRow(`SELECT COUNT(*) FROM admins WHERE username = ?`, "administrator").Scan(&count); err != nil {
			t.Fatalf("query admin count: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected 1 admin row, got %d", count)
		}
		var emailVerified bool
		if err := database.GetUsersDB().QueryRow(`SELECT email_verified FROM admins WHERE username = ?`, "administrator").Scan(&emailVerified); err != nil {
			t.Fatalf("query initial admin email state: %v", err)
		}
		if !emailVerified {
			t.Fatal("initial admin email should be auto-verified when email verification is disabled")
		}
	})

	t.Run("invalid setup token is rejected with 401", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		writeRealSetupToken(t, "wizard-setup-token")

		reqBody, _ := json.Marshal(SetupWizardRequest{
			SetupToken:      "wrong-token",
			Username:        "administrator",
			Email:           "admin@example.com",
			Password:        "CorrectHorse123",
			ConfirmPassword: "CorrectHorse123",
		})
		r := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()
		SetupWizardHandler(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("weak password fails validation with 400", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		writeRealSetupToken(t, "wizard-setup-token")

		reqBody, _ := json.Marshal(SetupWizardRequest{
			SetupToken:      "wizard-setup-token",
			Username:        "administrator",
			Email:           "admin@example.com",
			Password:        "weak",
			ConfirmPassword: "weak",
		})
		r := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()
		SetupWizardHandler(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("setup already completed is rejected with 403", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		if _, err := database.GetUsersDB().Exec(`
			INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
			VALUES ('existing', 'existing@example.com', 'hash', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		`); err != nil {
			t.Fatalf("seed existing admin: %v", err)
		}

		reqBody, _ := json.Marshal(SetupWizardRequest{
			SetupToken:      "irrelevant",
			Username:        "administrator",
			Email:           "admin@example.com",
			Password:        "CorrectHorse123",
			ConfirmPassword: "CorrectHorse123",
		})
		r := httptest.NewRequest(http.MethodPost, "/api/setup", bytes.NewReader(reqBody))
		w := httptest.NewRecorder()
		SetupWizardHandler(w, r)

		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestValidateSetupRequest is a table-driven test of the pure validation
// function backing SetupWizardHandler, covering every rejection branch plus
// the happy path.
func TestValidateSetupRequest(t *testing.T) {
	base := SetupWizardRequest{
		Username:        "administrator",
		Email:           "admin@example.com",
		Password:        "CorrectHorse123",
		ConfirmPassword: "CorrectHorse123",
	}

	tests := []struct {
		name    string
		mutate  func(r SetupWizardRequest) SetupWizardRequest
		wantErr bool
	}{
		{"valid request", func(r SetupWizardRequest) SetupWizardRequest { return r }, false},
		{"empty username", func(r SetupWizardRequest) SetupWizardRequest { r.Username = ""; return r }, true},
		{"username too short", func(r SetupWizardRequest) SetupWizardRequest { r.Username = "a"; return r }, true},
		{"invalid username characters", func(r SetupWizardRequest) SetupWizardRequest { r.Username = "admin!"; return r }, true},
		{"empty email", func(r SetupWizardRequest) SetupWizardRequest { r.Email = ""; return r }, true},
		{"invalid email format", func(r SetupWizardRequest) SetupWizardRequest { r.Email = "not-an-email"; return r }, true},
		{"empty password", func(r SetupWizardRequest) SetupWizardRequest { r.Password = ""; r.ConfirmPassword = ""; return r }, true},
		{"password with leading whitespace", func(r SetupWizardRequest) SetupWizardRequest {
			r.Password = " CorrectHorse123"
			r.ConfirmPassword = " CorrectHorse123"
			return r
		}, true},
		{"password too short", func(r SetupWizardRequest) SetupWizardRequest { r.Password = "Ab1"; r.ConfirmPassword = "Ab1"; return r }, true},
		{"password missing complexity", func(r SetupWizardRequest) SetupWizardRequest {
			r.Password = "alllowercase1"
			r.ConfirmPassword = "alllowercase1"
			return r
		}, true},
		{"password confirmation mismatch", func(r SetupWizardRequest) SetupWizardRequest { r.ConfirmPassword = "Different123"; return r }, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := tt.mutate(base)
			err := validateSetupRequest(&req)
			if tt.wantErr && err == nil {
				t.Fatalf("expected an error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("expected no error, got %v", err)
			}
		})
	}
}

// TestSetupRequiredMiddleware covers the three branches: setup-endpoint
// bypass, API redirect (JSON 503), and web redirect (303), plus the
// pass-through once setup is complete.
func TestSetupRequiredMiddleware(t *testing.T) {
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	t.Run("setup endpoint bypasses the check even with no admin", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		called = false
		r := httptest.NewRequest(http.MethodGet, "/setup/status", nil)
		w := httptest.NewRecorder()
		SetupRequiredMiddleware(next).ServeHTTP(w, r)
		if !called {
			t.Fatalf("expected the setup endpoint to bypass the middleware and call next")
		}
	})

	t.Run("API request with no admin gets a 503 JSON response", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		called = false
		r := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
		w := httptest.NewRecorder()
		SetupRequiredMiddleware(next).ServeHTTP(w, r)

		if called {
			t.Fatalf("expected next NOT to be called before setup is complete")
		}
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("web request with no admin is redirected to /setup", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		called = false
		r := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		w := httptest.NewRecorder()
		SetupRequiredMiddleware(next).ServeHTTP(w, r)

		if called {
			t.Fatalf("expected next NOT to be called before setup is complete")
		}
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		if loc := w.Header().Get("Location"); loc != "/setup" {
			t.Fatalf("Location = %q, want /setup", loc)
		}
	})

	t.Run("once an admin exists, requests pass through", func(t *testing.T) {
		newSetupWizardTestDBs(t)
		if _, err := database.GetUsersDB().Exec(`
			INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
			VALUES ('administrator', 'admin@example.com', 'hash', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		`); err != nil {
			t.Fatalf("seed admin: %v", err)
		}
		called = false
		r := httptest.NewRequest(http.MethodGet, "/dashboard", nil)
		w := httptest.NewRecorder()
		SetupRequiredMiddleware(next).ServeHTTP(w, r)

		if !called {
			t.Fatalf("expected next to be called once setup is complete")
		}
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})
}

// TestGenerateRandomPassword verifies the generated password has the
// requested length, draws only from the documented charset, and produces a
// different value on each call (crypto/rand-backed, not a fixed sequence).
func TestGenerateRandomPassword(t *testing.T) {
	const charset = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789!@#-_$"

	t.Run("returns requested length from the documented charset", func(t *testing.T) {
		pw, err := generateRandomPassword(24)
		if err != nil {
			t.Fatalf("generateRandomPassword() error = %v", err)
		}
		if len(pw) != 24 {
			t.Fatalf("generateRandomPassword(24) length = %d, want 24", len(pw))
		}
		for _, c := range pw {
			if !bytes.ContainsRune([]byte(charset), c) {
				t.Fatalf("generateRandomPassword() produced out-of-charset rune %q", c)
			}
		}
	})

	t.Run("zero length returns an empty string", func(t *testing.T) {
		pw, err := generateRandomPassword(0)
		if err != nil {
			t.Fatalf("generateRandomPassword(0) error = %v", err)
		}
		if pw != "" {
			t.Fatalf("generateRandomPassword(0) = %q, want empty string", pw)
		}
	})

	t.Run("consecutive calls differ", func(t *testing.T) {
		first, err := generateRandomPassword(32)
		if err != nil {
			t.Fatalf("generateRandomPassword() error = %v", err)
		}
		second, err := generateRandomPassword(32)
		if err != nil {
			t.Fatalf("generateRandomPassword() error = %v", err)
		}
		if first == second {
			t.Fatal("generateRandomPassword() returned identical values on consecutive calls, want randomness")
		}
	})
}
