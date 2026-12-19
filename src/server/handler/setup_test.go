package handler

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	paths "github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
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

func TestRecoverPrimaryCredentialsAPI(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	adminModel := &model.AdminModel{Store: database.GetUsersStore()}
	admin, err := adminModel.CreateAdminAccount("primary-recovery", "primary-recovery@example.test", "OldPassword123!", true)
	if err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	if _, _, _, err := adminModel.CreateOrRotateProfileAPIToken(admin.ID); err != nil {
		t.Fatalf("seed profile token: %v", err)
	}
	if _, err := (&model.AdminSessionModel{Store: h.DB}).CreateSession(admin.ID, "127.0.0.1", "setup recovery test", 24*time.Hour); err != nil {
		t.Fatalf("seed admin session: %v", err)
	}
	if err := utils.SaveCredentialRecoverySetupToken(paths.GetConfigDir(), "credentials-recovery-token", true); err != nil {
		t.Fatalf("save recovery marker: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(paths.GetConfigDir(), "setup_token.txt")) })
	payload, err := json.Marshal(route.SetupRecoveryRequest{Password: "NewPassword123!"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/recovery", bytes.NewReader(payload))
	auditDir := t.TempDir()
	auditLogger, err := service.NewAuditLogger(auditDir)
	if err != nil {
		t.Fatalf("create recovery audit logger: %v", err)
	}
	t.Cleanup(func() { _ = auditLogger.Close() })
	r = r.WithContext(reqctx.SetValue(r.Context(), "auditLogger", auditLogger))
	r.Header.Set("Authorization", "Bearer credentials-recovery-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.RecoverPrimaryCredentials(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("recovery status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var response route.SetupRecoveryResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode recovery response: %v", err)
	}
	if !response.OK || response.Data.Token == "" {
		t.Fatal("recovery response did not disclose the replacement profile token")
	}
	if _, err := adminModel.VerifyCredentials("primary-recovery", "NewPassword123!"); err != nil {
		t.Fatalf("new primary password was not accepted: %v", err)
	}
	var profileTokenCount, sessionCount int
	if err := database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'`, admin.ID).Scan(&profileTokenCount); err != nil {
		t.Fatal(err)
	}
	if err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM admin_sessions WHERE admin_id = ?`, admin.ID).Scan(&sessionCount); err != nil {
		t.Fatal(err)
	}
	if profileTokenCount != 1 || sessionCount != 0 {
		t.Fatalf("recovery left profile tokens=%d sessions=%d, want 1 and 0", profileTokenCount, sessionCount)
	}
	if err := auditLogger.Close(); err != nil {
		t.Fatalf("close recovery audit logger: %v", err)
	}
	auditFiles, err := os.ReadDir(auditDir)
	if err != nil {
		t.Fatalf("list recovery audit logs: %v", err)
	}
	var auditData []byte
	for _, entry := range auditFiles {
		if entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(auditDir, entry.Name()))
		if err != nil {
			t.Fatalf("read recovery audit log %q: %v", entry.Name(), err)
		}
		auditData = append(auditData, data...)
	}
	if !strings.Contains(string(auditData), "admin.credentials_recovered") || !strings.Contains(string(auditData), "admin.restore_verified") {
		t.Fatalf("recovery audit log is missing required events: %s", auditData)
	}
	if utils.SetupTokenExists(paths.GetConfigDir()) {
		t.Fatal("recovery marker remained after successful credential recovery")
	}
}

func TestRecoverPrimaryCredentialsKeepsMarkerWhenAuditFails(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	adminModel := &model.AdminModel{Store: database.GetUsersStore()}
	if _, err := adminModel.CreateAdminAccount("primary-audit-failure", "primary-audit-failure@example.test", "OldPassword123!", true); err != nil {
		t.Fatalf("create primary admin: %v", err)
	}
	if err := utils.SaveCredentialRecoverySetupToken(paths.GetConfigDir(), "credentials-audit-failure-token", false); err != nil {
		t.Fatalf("save recovery marker: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(paths.GetConfigDir(), "setup_token.txt")) })
	logger, err := service.NewAuditLogger(t.TempDir())
	if err != nil {
		t.Fatalf("create recovery audit logger: %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("close recovery audit logger: %v", err)
	}
	payload, err := json.Marshal(route.SetupRecoveryRequest{Password: "NewPassword123!"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/recovery", bytes.NewReader(payload))
	r = r.WithContext(reqctx.SetValue(r.Context(), "auditLogger", logger))
	r.Header.Set("Authorization", "Bearer credentials-audit-failure-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.RecoverPrimaryCredentials(w, r)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("recovery status = %d, want 500; body=%s", w.Code, w.Body.String())
	}
	if !utils.SetupTokenExists(paths.GetConfigDir()) {
		t.Fatal("recovery marker was removed after audit logging failed")
	}
}

func TestRecoverPrimaryCredentialsRequiresCredentialsMarker(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	writeRealSetupToken(t, "pending-first-run-token")
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/recovery", strings.NewReader(`{"password":"NewPassword123!"}`))
	r.Header.Set("Authorization", "Bearer pending-first-run-token")
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	h.RecoverPrimaryCredentials(w, r)

	if w.Code != http.StatusConflict {
		t.Fatalf("recovery status = %d, want 409; body=%s", w.Code, w.Body.String())
	}
	var response map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode recovery response: %v", err)
	}
	if response["error"] != "SETUP_STEP_ORDER" {
		t.Fatalf("recovery error = %#v, want SETUP_STEP_ORDER", response["error"])
	}
	if !utils.SetupTokenExists(paths.GetConfigDir()) {
		t.Fatal("first-run setup token was removed after out-of-order recovery request")
	}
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

func TestProcessServicesPersistsTLSSettingsOnly(t *testing.T) {
	tests := []struct {
		name        string
		form        url.Values
		wantEnabled bool
		wantACME    bool
	}{
		{name: "HTTPS remains disabled by default", form: url.Values{}, wantEnabled: false, wantACME: false},
		{name: "HTTPS and ACME choices persist", form: url.Values{"enable_ssl": {"true"}, "enable_letsencrypt": {"true"}, "ssl_domain": {"weather.example.test"}, "ssl_email": {"ops@example.test"}}, wantEnabled: true, wantACME: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _ = newSetupTestHandler(t)
			writeRealSetupToken(t, "valid-setup-token")
			for _, step := range []string{"account", "token", "config", "security"} {
				if _, err := database.GetUsersDB().Exec(`INSERT INTO setup_progress (step, status, updated_at) VALUES (?, 'done', CURRENT_TIMESTAMP)`, step); err != nil {
					t.Fatalf("seed setup step %s: %v", step, err)
				}
			}
			previousRenderer := middleware.RenderHTML
			middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
				w.WriteHeader(status)
			}
			t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
			r := httptest.NewRequest(http.MethodPost, "/server/administration/setup/services", strings.NewReader(tt.form.Encode()))
			r.Header.Set("Authorization", "Bearer valid-setup-token")
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			(&SetupHandler{}).ProcessServices(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("ProcessServices status = %d, want 200; body=%s", w.Code, w.Body.String())
			}
			enabled, exists, err := config.ReadSetting("ssl.enabled")
			if err != nil || !exists || enabled != tt.wantEnabled {
				t.Fatalf("ssl.enabled = (%v, %t, %v), want (%t, true, nil)", enabled, exists, err, tt.wantEnabled)
			}
			acme, exists, err := config.ReadSetting("ssl.letsencrypt.enabled")
			if err != nil || !exists || acme != tt.wantACME {
				t.Fatalf("ssl.letsencrypt.enabled = (%v, %t, %v), want (%t, true, nil)", acme, exists, err, tt.wantACME)
			}
			if _, exists, err := config.ReadSetting("user.enabled"); err != nil || exists {
				t.Fatalf("setup Step 5 unexpectedly wrote user.enabled: exists=%t err=%v", exists, err)
			}
		})
	}
}

func TestSetupTOTPUsesSetupTokenWithoutCurrentPassword(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	if _, err := database.GetUsersDB().Exec(`
		INSERT INTO admins (username, email, password_hash, is_super_admin, is_active)
			VALUES ('setup-admin', 'setup-admin@example.test', 'not-used', 1, 0)
	`); err != nil {
		t.Fatalf("seed setup admin: %v", err)
	}
	for _, step := range []string{"account", "token", "config"} {
		if _, err := database.GetUsersDB().Exec(`INSERT INTO setup_progress (step, status, updated_at) VALUES (?, 'done', CURRENT_TIMESTAMP)`, step); err != nil {
			t.Fatalf("seed setup step %s: %v", step, err)
		}
	}
	if _, err := database.GetUsersDB().Exec(`INSERT INTO setup_progress (step, status, value, updated_at) VALUES ('security', 'pending', '{"two_factor":true}', CURRENT_TIMESTAMP)`); err != nil {
		t.Fatalf("seed pending security step: %v", err)
	}
	oldConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	writeRealSetupToken(t, "correct-setup-token")
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/setup/totp/setup", nil)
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
	data, _ := response["data"].(map[string]interface{})
	if response["ok"] != true || data["secret"] == nil || data["qr_code"] == nil {
		t.Fatalf("setup response did not include a pending TOTP setup")
	}
}

func TestSetupWebActionsRequireCSRF(t *testing.T) {
	t.Run("rejects a form with setup token but no CSRF proof", func(t *testing.T) {
		_, _ = newSetupTestHandler(t)
		writeRealSetupToken(t, "correct-setup-token")
		r := httptest.NewRequest(http.MethodPost, "/server/administration/setup/account", strings.NewReader("setup_token=correct-setup-token"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		if requireSetupRequestToken(w, r) {
			t.Fatal("setup web action accepted without CSRF proof")
		}
		if w.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("accepts a valid CSRF-protected form", func(t *testing.T) {
		_, _ = newSetupTestHandler(t)
		writeRealSetupToken(t, "correct-setup-token")
		csrfResponse := httptest.NewRecorder()
		csrfRequest := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
		middleware.CSRFProtection(middleware.DefaultCSRFConfig())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(csrfResponse, csrfRequest)
		var csrfToken string
		for _, cookie := range csrfResponse.Result().Cookies() {
			if cookie.Name == middleware.DefaultCSRFConfig().CookieName {
				csrfToken = cookie.Value
				break
			}
		}
		if csrfToken == "" {
			t.Fatal("CSRF middleware did not issue a token")
		}
		form := url.Values{"setup_token": {"correct-setup-token"}, "csrf_token": {csrfToken}}
		r := httptest.NewRequest(http.MethodPost, "/server/administration/setup/account", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.AddCookie(&http.Cookie{Name: middleware.DefaultCSRFConfig().CookieName, Value: csrfToken})
		w := httptest.NewRecorder()
		if !requireSetupRequestToken(w, r) {
			t.Fatalf("valid setup form rejected: status=%d body=%s", w.Code, w.Body.String())
		}
	})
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

// TestCreateAdmin covers pending Primary Admin creation without a session or
// API token, the
// unverified-setup-token 401 guard, and the too-short-password validation
// error.
func TestCreateAdmin(t *testing.T) {
	t.Run("success creates an inactive pending admin without cookies", func(t *testing.T) {
		oldConfig := config.GetGlobalConfig()
		config.SetGlobalConfig(nil)
		t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
		h, _ := newSetupTestHandler(t)

		r, w := newVerifiedSetupRequest(t, map[string]interface{}{
			"username":         "steward",
			"email":            "admin@example.com",
			"password":         "correct-horse-battery-staple",
			"confirm_password": "correct-horse-battery-staple",
		})
		h.CreateAdmin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := database.GetUsersDB().QueryRow(`SELECT COUNT(*) FROM admins WHERE username = ?`, "steward").Scan(&count); err != nil {
			t.Fatalf("query admin count: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected 1 admin row, got %d", count)
		}
		var emailVerified bool
		if err := database.GetUsersDB().QueryRow(`SELECT email_verified FROM admins WHERE username = ?`, "steward").Scan(&emailVerified); err != nil {
			t.Fatalf("query primary admin email state: %v", err)
		}
		if !emailVerified {
			t.Fatal("primary admin email should be auto-verified when email verification is disabled")
		}

		var isActive bool
		if err := database.GetUsersDB().QueryRow(`SELECT is_active FROM admins WHERE username = ?`, "steward").Scan(&isActive); err != nil {
			t.Fatalf("query pending admin status: %v", err)
		}
		if isActive {
			t.Fatal("setup account must remain inactive until completion")
		}
		if cookies := w.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("setup account must not issue a session or token cookie, got %v", cookies)
		}
	})

	t.Run("unverified setup token is rejected with 401", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		raw, _ := json.Marshal(map[string]interface{}{
			"username":         "steward",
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
			"username":         "steward",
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

func TestProcessServerConfigMissingTokenAckRotatesPendingTokenAtomically(t *testing.T) {
	h, _ := newSetupTestHandler(t)
	writeRealSetupToken(t, "correct-setup-token")
	if _, err := database.GetUsersDB().Exec(`
		INSERT INTO admins (username, email, password_hash, is_super_admin, is_active)
		VALUES ('steward', 'steward@example.com', 'hash', 1, 0)
	`); err != nil {
		t.Fatalf("seed pending primary admin: %v", err)
	}
	if err := (&model.AdminModel{Store: database.GetUsersStore()}).StoreDefaultAPIToken(1, "adm_old_setup_token"); err != nil {
		t.Fatalf("store unacknowledged setup token: %v", err)
	}
	for _, step := range []string{"account", "token"} {
		if _, err := database.GetUsersDB().Exec(`INSERT INTO setup_progress (step, status, updated_at) VALUES (?, 'done', CURRENT_TIMESTAMP)`, step); err != nil {
			t.Fatalf("seed setup step %s: %v", step, err)
		}
	}
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		if name != "page/setup_api_token.tmpl" {
			t.Errorf("rendered template = %q, want replacement token step", name)
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	csrfResponse := httptest.NewRecorder()
	csrfRequest := httptest.NewRequest(http.MethodGet, "/server/administration/setup", nil)
	middleware.CSRFProtection(middleware.DefaultCSRFConfig())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(csrfResponse, csrfRequest)
	var csrfToken string
	for _, cookie := range csrfResponse.Result().Cookies() {
		if cookie.Name == middleware.DefaultCSRFConfig().CookieName {
			csrfToken = cookie.Value
			break
		}
	}
	if csrfToken == "" {
		t.Fatal("CSRF middleware did not issue a token")
	}
	form := url.Values{"setup_token": {"correct-setup-token"}, "csrf_token": {csrfToken}}
	request := httptest.NewRequest(http.MethodPost, "/server/administration/setup/config", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.AddCookie(&http.Cookie{Name: middleware.DefaultCSRFConfig().CookieName, Value: csrfToken})
	response := httptest.NewRecorder()
	h.ProcessServerConfig(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 replacement token page: %s", response.Code, response.Body.String())
	}
	var tokenHash string
	if err := database.GetUsersDB().QueryRow(`SELECT token_hash FROM tokens WHERE owner_type = 'admin' AND owner_id = 1 AND name = 'default'`).Scan(&tokenHash); err != nil {
		t.Fatalf("read replacement token hash: %v", err)
	}
	if tokenHash == model.HashAPIToken("adm_old_setup_token") {
		t.Fatal("missing token acknowledgement did not replace the API token hash")
	}
	var tokenStatus string
	if err := database.GetUsersDB().QueryRow(`SELECT status FROM setup_progress WHERE step = 'token'`).Scan(&tokenStatus); err != nil {
		t.Fatalf("read token progress: %v", err)
	}
	if tokenStatus != "pending" {
		t.Fatalf("token status = %q, want pending after replacement", tokenStatus)
	}
}

// TestGetSetupStatus reports each durable step as pending or done.
func TestGetSetupStatus(t *testing.T) {
	t.Run("no admin yet reports not_started", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body route.SetupStatusResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if !body.OK || body.Data.Steps.Account != "pending" {
			t.Fatalf("got setup status %#v, want account pending", body)
		}
	})

	t.Run("setup marked completed reports completed", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		if _, err := database.GetUsersDB().Exec(`
			INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
			VALUES ('steward', 'admin@example.com', 'hash', 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
		`); err != nil {
			t.Fatalf("seed admin: %v", err)
		}
		if _, err := database.GetUsersDB().Exec(`INSERT INTO setup_progress (step, status, updated_at) VALUES ('account', 'done', CURRENT_TIMESTAMP)`); err != nil {
			t.Fatalf("seed account step: %v", err)
		}

		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		var body route.SetupStatusResponse
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if !body.OK || body.Data.Steps.Account != "done" || body.Data.Steps.Token != "pending" {
			t.Fatalf("got setup status %#v, want account done and token pending", body)
		}
	})

	t.Run("DB failure returns 500", func(t *testing.T) {
		h, _ := newSetupTestHandler(t)
		if _, err := database.GetUsersDB().Exec(`DROP TABLE setup_progress`); err != nil {
			t.Fatalf("drop setup_progress table: %v", err)
		}

		r := httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil)
		w := httptest.NewRecorder()
		h.GetSetupStatus(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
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
