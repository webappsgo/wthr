package handler

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pquerna/otp/totp"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// newAuthTestHandler wires an AuthHandler against fresh in-memory
// server.db/users.db instances and primes the database.GetServerDB/
// GetUsersDB globals HandleLogin/HandleRegister read directly (in addition
// to the h.DB field, which only backs the users.db-scoped model calls).
func newAuthTestHandler(t *testing.T) (*AuthHandler, *sql.DB, *sql.DB) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	seedAuthTestRoles(t, usersDB)
	return &AuthHandler{DB: storeForDB(usersDB)}, serverDB, usersDB
}

func TestPasswordResetWebHandlers(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, _ map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(template))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	newRequest := func(method, token, form string) *http.Request {
		r := httptest.NewRequest(method, "/server/auth/password/reset/"+token, strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("token", token)
		return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	}

	t.Run("GET validates token without consuming it and protects the response", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		userID := seedAuthUser(t, usersDB, "resetweb", "resetweb@example.test", "oldpassword123")
		reset, err := (&models.UserPasswordResetModel{Store: h.DB}).CreateReset(userID)
		if err != nil {
			t.Fatalf("create reset: %v", err)
		}
		w := httptest.NewRecorder()
		h.ShowPasswordReset(w, newRequest(http.MethodGet, reset.Token, ""))
		if w.Code != http.StatusOK {
			t.Fatalf("GET status = %d, want 200", w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("reset headers = %v, want no-store and no-referrer", w.Header())
		}
		if _, err := (&models.UserPasswordResetModel{Store: h.DB}).GetReset(reset.Token); err != nil {
			t.Fatalf("GET consumed reset token: %v", err)
		}
	})

	t.Run("POST changes password and consumes token", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		userID := seedAuthUser(t, usersDB, "resetwebpost", "resetwebpost@example.test", "oldpassword123")
		reset, err := (&models.UserPasswordResetModel{Store: h.DB}).CreateReset(userID)
		if err != nil {
			t.Fatalf("create reset: %v", err)
		}
		w := httptest.NewRecorder()
		h.CompletePasswordReset(w, newRequest(http.MethodPost, reset.Token, "password=Newpassword123%21&confirm_password=Newpassword123%21"))
		if w.Code != http.StatusSeeOther {
			t.Fatalf("POST status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		user, err := (&models.UserModel{Store: h.DB}).GetByID(userID)
		if err != nil || !(&models.UserModel{Store: h.DB}).CheckPassword(user, "Newpassword123!") {
			t.Fatalf("password was not changed: user=%v err=%v", user, err)
		}
		if _, err := (&models.UserPasswordResetModel{Store: h.DB}).GetReset(reset.Token); err == nil {
			t.Fatal("reset token remains usable after completion")
		}
	})

	t.Run("invalid token is a protected generic not found", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		w := httptest.NewRecorder()
		h.ShowPasswordReset(w, newRequest(http.MethodGet, "not-a-token", ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("GET status = %d, want 404", w.Code)
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("invalid reset headers = %v, want no-store and no-referrer", w.Header())
		}
		if strings.Contains(w.Body.String(), "not-a-token") || strings.Contains(w.Body.String(), "expired") {
			t.Fatalf("response disclosed token details: %s", w.Body.String())
		}
	})
}

func TestAdminLoginAllowsUnenrolledAccountAndEnforcesMFAAfterLogin(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allowed  []string
		withTOTP bool
	}{
		{name: "no enrolled factor", allowed: []string{"totp"}},
		{name: "enrolled TOTP excluded by policy", allowed: []string{"passkeys"}, withTOTP: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _, usersDB := newAuthTestHandler(t)
			cfg := config.DefaultAppConfig()
			cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
			config.SetGlobalConfig(cfg)
			t.Cleanup(func() { config.SetGlobalConfig(nil) })
			adminID := seedAdmin(t, usersDB, "mfa-policy-admin", "mfa-policy@example.test", "correct-horse-battery")
			if tc.withTOTP {
				secret, err := totp.Generate(totp.GenerateOpts{Issuer: "wthr test", AccountName: "mfa-policy-admin"})
				if err != nil {
					t.Fatal(err)
				}
				if err := models.StorePendingAdminTOTPSecret(storeForDB(usersDB), adminID, secret.Secret()); err != nil {
					t.Fatal(err)
				}
				code, err := totp.GenerateCode(secret.Secret(), time.Now())
				if err != nil {
					t.Fatal(err)
				}
				_, acknowledgementID, err := models.VerifyPendingAdminTOTP(storeForDB(usersDB), adminID, code)
				if err != nil {
					t.Fatal(err)
				}
				if err := models.AcknowledgeAdminTOTP(storeForDB(usersDB), adminID, acknowledgementID); err != nil {
					t.Fatal(err)
				}
			}
			if err := config.WriteSetting("security.mfa.enabled", true); err != nil {
				t.Fatalf("enable required MFA: %v", err)
			}
			if err := config.WriteSetting("security.mfa.methods", tc.allowed); err != nil {
				t.Fatalf("set allowed MFA methods: %v", err)
			}
			r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
				"identifier": "mfa-policy-admin", "password": "correct-horse-battery",
			})
			withJSONAccept(r)
			h.HandleLogin(w, r)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
			}
			gotSession := false
			for _, cookie := range w.Result().Cookies() {
				if cookie.Name == middleware.AdminSessionCookieName() && cookie.Value != "" {
					gotSession = true
				}
				if cookie.Name == authPartialSessionCookieName {
					t.Fatalf("unenrolled account received a partial session: %v", cookie)
				}
			}
			if !gotSession {
				t.Fatal("unenrolled account did not receive a full session")
			}
		})
	}
}

func TestLoginPageListsEnabledExternalProviders(t *testing.T) {
	h, _, _ := newAuthTestHandler(t)
	settings := &models.SettingsModel{Store: database.GetServerStore()}
	for key, raw := range map[string]string{
		"server.auth.oidc.providers": `[{"name":"corp","display_name":"Corporate"},{"name":"off","display_name":"Disabled","enabled":false}]`,
		"server.auth.ldap.providers": `[{"name":"directory","display_name":"Directory"},{"name":"off","enabled":false}]`,
		"server.auth.saml.providers": `[{"name":"federation","display_name":"Federation"},{"name":"off","enabled":false}]`,
	} {
		if err := settings.SetSetting(key, raw, "json"); err != nil {
			t.Fatalf("write %s: %v", key, err)
		}
	}
	for key, enabled := range map[string]bool{
		"server.auth.oidc.enabled": true,
		"server.auth.ldap.enabled": true,
		"server.auth.saml.enabled": true,
	} {
		if err := settings.SetBool(key, enabled); err != nil {
			t.Fatalf("write %s: %v", key, err)
		}
	}
	if err := config.WriteSecret("server.auth.oidc.providers.corp.client_secret", "test-client-secret"); err != nil {
		t.Fatalf("write OIDC client secret: %v", err)
	}
	h.OIDCService = service.NewOIDCService()
	h.LDAPService = service.NewLDAPService()
	h.SAML = &SAMLAuthHandler{Service: service.NewSAMLService()}
	previousRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		rendered = data
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	w := httptest.NewRecorder()
	h.ShowLoginPage(w, httptest.NewRequest(http.MethodGet, "/server/auth/login", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("login page status = %d, want 200", w.Code)
	}
	providers := rendered["oidcProviders"].([]map[string]string)
	if len(providers) != 1 || providers[0]["Name"] != "corp" || providers[0]["DisplayName"] != "Corporate" {
		t.Fatalf("OIDC providers = %#v, want enabled provider only", providers)
	}
	if rendered["ldapEnabled"] != true || rendered["samlEnabled"] != true {
		t.Fatalf("chooser flags = LDAP %v, SAML %v, want both enabled", rendered["ldapEnabled"], rendered["samlEnabled"])
	}
	assertLoginSSOLinks(t, rendered, []string{`href="/server/auth/oidc/corp"`, `href="/server/auth/ldap"`, `href="/server/auth/saml"`, "Corporate", "LDAP", "SAML", "auth.or"})

	for _, key := range []string{"server.auth.oidc.enabled", "server.auth.ldap.enabled", "server.auth.saml.enabled"} {
		if err := settings.SetBool(key, false); err != nil {
			t.Fatalf("disable %s: %v", key, err)
		}
	}
	rendered = nil
	w = httptest.NewRecorder()
	h.ShowLoginPage(w, httptest.NewRequest(http.MethodGet, "/server/auth/login", nil))
	if len(rendered["oidcProviders"].([]map[string]string)) != 0 || rendered["ldapEnabled"] != false || rendered["samlEnabled"] != false {
		t.Fatalf("disabled providers remained available: %#v", rendered)
	}
	assertLoginSSOLinks(t, rendered, nil)
}

func assertLoginSSOLinks(t *testing.T, data map[string]interface{}, want []string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/server/auth/login", nil)
	data["server"] = map[string]interface{}{"Lang": "en"}
	templates, err := server.LoadTemplateSetWithFuncs("page/login.tmpl", template.FuncMap{
		"tf": func(_ string, _ string, values ...string) string { return "Sign in with " + values[len(values)-1] },
	})
	if err != nil {
		t.Fatal(err)
	}
	var output strings.Builder
	if err := templates.ExecuteTemplate(&output, "content", util.TemplateData(r, data)); err != nil {
		t.Fatal(err)
	}
	html := output.String()
	for _, expected := range want {
		if !strings.Contains(html, expected) {
			t.Errorf("login page missing %q", expected)
		}
	}
	if len(want) == 0 && (strings.Contains(html, "auth.or") || strings.Contains(html, `href="/server/auth/oidc/`) || strings.Contains(html, `href="/server/auth/ldap"`) || strings.Contains(html, `href="/server/auth/saml"`)) {
		t.Error("login page rendered SSO links or separator while all providers were disabled")
	}
}

// seedAdmin inserts an active, passkey-less super admin directly into
// admins with a real Argon2id hash so VerifyCredentials
// exercises the genuine password-verification code path.
func seedAdmin(t *testing.T, db *sql.DB, username, email, password string) int64 {
	t.Helper()
	hash, err := models.HashPassword(password)
	if err != nil {
		t.Fatalf("hash admin password: %v", err)
	}
	res, err := db.Exec(`
		INSERT INTO admins (username, email, password_hash, is_super_admin, is_active, created_at, updated_at)
		VALUES (?, ?, ?, 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`, username, email, hash)
	if err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

// seedAuthUser inserts an active user account directly into users
// with a real Argon2id hash, mirroring UserModel.Create's column set.
func seedAuthUser(t *testing.T, db interface {
	Exec(string, ...any) (sql.Result, error)
}, username, email, password string) int64 {
	t.Helper()
	hash, err := models.HashPassword(password)
	if err != nil {
		t.Fatalf("hash user password: %v", err)
	}
	res, err := db.Exec(`
		INSERT INTO users (username, email, password_hash, role, email_verified, is_active, is_banned, created_at, updated_at)
		VALUES (?, ?, ?, 'user', 1, 1, 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`, username, email, hash)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	id, _ := res.LastInsertId()
	return id
}

func withJSONAccept(r *http.Request) {
	r.Header.Set("Accept", "application/json")
	r.Header.Set("Content-Type", "application/json")
}

func decodeAuthResponseData(t *testing.T, body []byte) map[string]interface{} {
	t.Helper()
	var envelope struct {
		OK   bool                   `json:"ok"`
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode response envelope: %v", err)
	}
	if !envelope.OK || envelope.Data == nil {
		t.Fatalf("response is not a successful data envelope: %s", body)
	}
	return envelope.Data
}

// TestHandleLogin_Admin covers the admin-credentials-checked-first branch of
// HandleLogin, both the success path (session issued, cookie set) and the
// wrong-password error path.
func TestHandleLogin_Admin(t *testing.T) {
	t.Run("valid admin credentials issue admin_session cookie", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAdmin(t, database.GetUsersDB(), "root-admin", "root@example.com", "correct-horse-battery")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "root-admin",
			"password":   "correct-horse-battery",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		body := decodeAuthResponseData(t, w.Body.Bytes())
		if body["type"] != "admin" {
			t.Errorf("type = %v, want admin", body["type"])
		}
		found := false
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "admin_session" && ck.Value != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected admin_session cookie to be set; got cookies=%v", w.Result().Cookies())
		}
	})

	t.Run("operator token issues a local server_token admin session", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		adminID := seedAdmin(t, usersDB, "operator-admin", "operator@example.com", "correct-horse-battery")
		const token = "adm_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		middleware.SetOperatorToken(token)
		t.Cleanup(func() { middleware.SetOperatorToken("") })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{"server_token": token})
		withJSONAccept(r)
		h.HandleLogin(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var sessionCookie *http.Cookie
		for _, cookie := range w.Result().Cookies() {
			if cookie.Name == middleware.AdminSessionCookieName() {
				sessionCookie = cookie
			}
		}
		if sessionCookie == nil || sessionCookie.Value == "" {
			t.Fatal("operator-token login did not issue an admin session")
		}
		session, err := (&models.AdminSessionModel{Store: database.GetServerStore()}).GetSession(sessionCookie.Value)
		if err != nil {
			t.Fatalf("read admin session: %v", err)
		}
		if session.AdminID != adminID || session.Source != "local" || session.AuthMethod != "server_token" {
			t.Fatalf("session identity = (%d, %q, %q), want (%d, local, server_token)", session.AdminID, session.Source, session.AuthMethod, adminID)
		}
	})

	t.Run("operator-token login continues through the shared TOTP step", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		cfg := &config.AppConfig{}
		cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
		config.SetGlobalConfig(cfg)
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		adminID := seedAdmin(t, usersDB, "operator-totp-admin", "operator-totp@example.com", "correct-horse-battery")
		secret, err := totp.Generate(totp.GenerateOpts{Issuer: "wthr test", AccountName: "operator-totp-admin"})
		if err != nil {
			t.Fatal(err)
		}
		if err := models.StorePendingAdminTOTPSecret(storeForDB(usersDB), adminID, secret.Secret()); err != nil {
			t.Fatal(err)
		}
		code, err := totp.GenerateCode(secret.Secret(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, acknowledgementID, err := models.VerifyPendingAdminTOTP(storeForDB(usersDB), adminID, code)
		if err != nil {
			t.Fatal(err)
		}
		if err := models.AcknowledgeAdminTOTP(storeForDB(usersDB), adminID, acknowledgementID); err != nil {
			t.Fatal(err)
		}
		const token = "adm_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		middleware.SetOperatorToken(token)
		t.Cleanup(func() { middleware.SetOperatorToken("") })

		loginRequest, loginResponse := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{"server_token": token})
		withJSONAccept(loginRequest)
		h.HandleLogin(loginResponse, loginRequest)
		if loginResponse.Code != http.StatusOK {
			t.Fatalf("operator token with TOTP status = %d, want 200; body=%s", loginResponse.Code, loginResponse.Body.String())
		}
		var loginEnvelope struct {
			Data struct {
				RequiresTwoFactor bool   `json:"requires_2fa"`
				PartialToken      string `json:"partial_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(loginResponse.Body.Bytes(), &loginEnvelope); err != nil {
			t.Fatalf("decode pending operator login: %v", err)
		}
		if !loginEnvelope.Data.RequiresTwoFactor || loginEnvelope.Data.PartialToken == "" {
			t.Fatalf("operator login did not return the shared 2FA continuation: %s", loginResponse.Body.String())
		}
		for _, cookie := range loginResponse.Result().Cookies() {
			if cookie.Name == middleware.AdminSessionCookieName() {
				t.Fatal("operator session issued before TOTP verification")
			}
		}

		code, err = totp.GenerateCode(secret.Secret(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		apiHandler := NewAuthAPIHandler(storeForDB(usersDB))
		verified, verifiedResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{PartialToken: loginEnvelope.Data.PartialToken, TwoFactorCode: code})
		withJSONAccept(verified)
		apiHandler.HandleAPI2FA(verifiedResponse, verified)
		if verifiedResponse.Code != http.StatusOK {
			t.Fatalf("valid TOTP status = %d, want 200; body=%s", verifiedResponse.Code, verifiedResponse.Body.String())
		}

		browserRequest := httptest.NewRequest(http.MethodPost, "/server/auth/login", strings.NewReader("server_token="+token))
		browserRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		browserResponse := httptest.NewRecorder()
		h.HandleLogin(browserResponse, browserRequest)
		if browserResponse.Code != http.StatusSeeOther || browserResponse.Header().Get("Location") != "/server/auth/2fa" {
			t.Fatalf("browser operator-token step = %d, Location %q; want 303 to shared 2FA step", browserResponse.Code, browserResponse.Header().Get("Location"))
		}
		var partialCookie *http.Cookie
		for _, cookie := range browserResponse.Result().Cookies() {
			if cookie.Name == authPartialSessionCookieName {
				partialCookie = cookie
			}
			if cookie.Name == middleware.AdminSessionCookieName() {
				t.Fatal("browser operator session issued before completing TOTP")
			}
		}
		if partialCookie == nil || partialCookie.Value == "" {
			t.Fatal("browser operator-token step did not issue the shared partial-session cookie")
		}
		partial, err := (&models.PartialSessionModel{Store: storeForDB(usersDB)}).Get(partialCookie.Value)
		if err != nil || partial.Source != "server_token" {
			t.Fatalf("browser partial session source = %#v, error %v; want server_token", partial, err)
		}
	})

	t.Run("enabled admin TOTP blocks session until a valid code is supplied", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		cfg := &config.AppConfig{}
		cfg.Server.Security.EncryptionKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
		config.SetGlobalConfig(cfg)
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		adminID := seedAdmin(t, usersDB, "totp-admin", "totp@example.com", "correct-horse-battery")
		secret, err := totp.Generate(totp.GenerateOpts{Issuer: "wthr test", AccountName: "totp-admin"})
		if err != nil {
			t.Fatal(err)
		}
		if err := models.StorePendingAdminTOTPSecret(storeForDB(usersDB), adminID, secret.Secret()); err != nil {
			t.Fatal(err)
		}
		code, err := totp.GenerateCode(secret.Secret(), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		_, acknowledgementID, err := models.VerifyPendingAdminTOTP(storeForDB(usersDB), adminID, code)
		if err != nil {
			t.Fatal(err)
		}
		if err := models.AcknowledgeAdminTOTP(storeForDB(usersDB), adminID, acknowledgementID); err != nil {
			t.Fatal(err)
		}

		required, requiredResponse := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "totp-admin", "password": "correct-horse-battery",
		})
		withJSONAccept(required)
		h.HandleLogin(requiredResponse, required)
		if requiredResponse.Code != http.StatusOK {
			t.Fatalf("password step status=%d, want 200", requiredResponse.Code)
		}
		var response struct {
			Data struct {
				Require2FA   bool   `json:"requires_2fa"`
				PartialToken string `json:"partial_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(requiredResponse.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if !response.Data.Require2FA || response.Data.PartialToken == "" {
			t.Fatalf("password step did not return a partial session: %+v", response.Data)
		}
		for _, cookie := range requiredResponse.Result().Cookies() {
			if cookie.Name == middleware.AdminSessionCookieName() || (cookie.Name == authPartialSessionCookieName && cookie.Value != response.Data.PartialToken) {
				t.Fatalf("unexpected pre-MFA cookie: %v", cookie)
			}
		}
	})

	t.Run("wrong admin password falls through and is rejected as invalid credentials", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAdmin(t, database.GetUsersDB(), "root-admin", "root@example.com", "correct-horse-battery")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "root-admin",
			"password":   "totally-wrong",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		// Admin password check fails, and there is no matching user account
		// either, so the handler should fall through to the generic
		// "Invalid credentials" user-auth error rather than ever succeeding.
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleLogin_User covers the regular-user login branch: success,
// wrong password, and the 2FA-required gate.
func TestHandleLogin_User(t *testing.T) {
	t.Run("valid user credentials issue weather_session cookie", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAuthUser(t, database.GetUsersDB(), "alice", "alice@example.com", "hunter2hunter2")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "alice",
			"password":   "hunter2hunter2",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		found := false
		for _, ck := range w.Result().Cookies() {
			if ck.Name == middleware.UserSessionCookieName() && ck.Value != "" {
				found = true
			}
		}
		if !found {
			t.Errorf("expected %s cookie to be set; got cookies=%v", middleware.UserSessionCookieName(), w.Result().Cookies())
		}
	})

	t.Run("unknown identifier returns generic invalid credentials", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "nobody",
			"password":   "whatever12345",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("whitespace-padded password rejected before any DB lookup", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "alice",
			"password":   " leading-space",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("missing identifier/password fails JSON bind with 400", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("2FA password step creates shared partial session, not a full session", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		uid := seedAuthUser(t, usersDB, "bob", "bob@example.com", "hunter2hunter2")
		seedActiveUserTOTP(t, usersDB, uid, "JBSWY3DPEHPK3PXP")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier": "bob",
			"password":   "hunter2hunter2",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body struct {
			Data struct {
				Require2FA   bool   `json:"requires_2fa"`
				PartialToken string `json:"partial_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode login response: %v", err)
		}
		if !body.Data.Require2FA || body.Data.PartialToken == "" {
			t.Errorf("login response did not return partial session: %+v", body.Data)
		}
		for _, ck := range w.Result().Cookies() {
			if ck.Name == middleware.UserSessionCookieName() || (ck.Name == authPartialSessionCookieName && ck.Value != body.Data.PartialToken) {
				t.Errorf("unexpected pre-2FA cookie: %v", ck)
			}
		}
	})

	t.Run("2FA code is not accepted at the password step", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		uid := seedAuthUser(t, usersDB, "carol", "carol@example.com", "hunter2hunter2")
		seedActiveUserTOTP(t, usersDB, uid, "JBSWY3DPEHPK3PXP")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/login", map[string]string{
			"identifier":      "carol",
			"password":        "hunter2hunter2",
			"two_factor_code": "000000",
		})
		withJSONAccept(r)
		h.HandleLogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("password step status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleRegister covers the public-registration gate, success path, and
// duplicate-username error path.
func TestHandleRegister(t *testing.T) {
	t.Run("private mode returns 404", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "private"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/register", map[string]string{
			"username":         "newuser",
			"email":            "new@example.com",
			"password":         "supersecret1",
			"confirm_password": "supersecret1",
		})
		withJSONAccept(r)
		h.HandleRegister(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("valid registration creates account and session", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/register", map[string]string{
			"username":         "newuser",
			"email":            "new@example.com",
			"password":         "supersecret1",
			"confirm_password": "supersecret1",
		})
		withJSONAccept(r)
		h.HandleRegister(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := usersDB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'newuser'`).Scan(&count); err != nil {
			t.Fatalf("query created user: %v", err)
		}
		if count != 1 {
			t.Errorf("expected exactly 1 users row for newuser, got %d", count)
		}
	})

	t.Run("blocked email domain does not create an account", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{
			Mode: "open", BlockedDomains: []string{"blocked.example"},
		}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/register", map[string]string{
			"username": "blocked-domain-user", "email": "user@blocked.example",
			"password": "supersecret1", "confirm_password": "supersecret1",
		})
		withJSONAccept(r)
		h.HandleRegister(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := usersDB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'blocked-domain-user'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("blocked-domain registration created %d user rows", count)
		}
	})

	t.Run("duplicate username returns the generic 422 response", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAuthUser(t, usersDB, "dupeuser", "dupe@example.com", "supersecret1")

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/register", map[string]string{
			"username":         "dupeuser",
			"email":            "dupe2@example.com",
			"password":         "supersecret1",
			"confirm_password": "supersecret1",
		})
		withJSONAccept(r)
		h.HandleRegister(w, r)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("mismatched confirm_password returns 400 before hitting DB", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newTestContextJSON(t, http.MethodPost, "/server/auth/register", map[string]string{
			"username":         "mismatch",
			"email":            "mismatch@example.com",
			"password":         "supersecret1",
			"confirm_password": "different1",
		})
		withJSONAccept(r)
		h.HandleRegister(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleLogout covers the authenticated (session deleted + cookie
// cleared) and unauthenticated (cookie still cleared, no panic) paths.
func TestHandleLogout(t *testing.T) {
	t.Run("GET cannot mutate logout state", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		r, w := newTestContext(http.MethodGet, "/server/auth/logout")
		h.HandleLogout(w, r)
		if w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
		}
		if got := w.Header().Get("Allow"); got != http.MethodPost {
			t.Errorf("Allow = %q, want POST", got)
		}
	})

	t.Run("clears session cookie even with no active session", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		r, w := newTestContext(http.MethodPost, "/server/auth/logout")
		h.HandleLogout(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		cleared := false
		for _, ck := range w.Result().Cookies() {
			if ck.Name == middleware.UserSessionCookieName() && ck.MaxAge < 0 {
				cleared = true
			}
		}
		if !cleared {
			t.Errorf("expected %s cookie to be cleared (MaxAge<0); got %v", middleware.UserSessionCookieName(), w.Result().Cookies())
		}
	})

	t.Run("clears the admin session cookie and returns to the login page", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		r, w := newTestContext(http.MethodPost, "/server/auth/logout")
		r.AddCookie(&http.Cookie{Name: "admin_session", Value: "not-a-real-admin-session"})
		r.Header.Set("Accept", "text/html")
		h.HandleLogout(w, r)
		if got := w.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
			t.Errorf("Clear-Site-Data = %q, want cache and storage", got)
		}

		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		if loc := w.Header().Get("Location"); loc != "/server/auth/login" {
			t.Errorf("Location = %q, want /server/auth/login", loc)
		}
		cleared := false
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "admin_session" && ck.MaxAge < 0 {
				cleared = true
			}
		}
		if !cleared {
			t.Errorf("expected admin_session cookie to be cleared; got %v", w.Result().Cookies())
		}
	})

	t.Run("honors the explicit clear site data opt-out", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		oldConfig := config.GetGlobalConfig()
		cfg := config.DefaultAppConfig()
		cfg.Web.Headers.ClearSiteDataOnLogout = false
		config.SetGlobalConfig(cfg)
		if err := config.WriteSetting("web.headers.clear_site_data_on_logout", false); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
		r, w := newTestContext(http.MethodPost, "/server/auth/logout")
		h.HandleLogout(w, r)
		if got := w.Header().Get("Clear-Site-Data"); got != "" {
			t.Errorf("Clear-Site-Data = %q, want omitted", got)
		}
	})

	t.Run("deletes session row when an active session is present", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		uid := seedAuthUser(t, usersDB, "logoutuser", "logout@example.com", "supersecret1")
		sessionModel := &models.SessionModel{Store: storeForDB(usersDB)}
		session, err := sessionModel.CreateSession(uid, 3600)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}

		r, w := newTestContext(http.MethodPost, "/server/auth/logout")
		r.Header.Set("Accept", "application/json")
		ctx := reqctx.SetValue(r.Context(), middleware.SessionContextKey, session)
		r = r.WithContext(ctx)
		h.HandleLogout(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := sessionModel.GetByID(session.ID); err == nil {
			t.Errorf("expected session to be deleted from DB after logout")
		}
	})
}

// TestGetCurrentUser covers the unauthenticated 401 and authenticated 200
// paths of GetCurrentUser.
func TestGetCurrentUser(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		r, w := newTestContext(http.MethodGet, "/api/v1/users")
		h.GetCurrentUser(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("authenticated user gets profile payload", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		uid := seedAuthUser(t, usersDB, "profileuser", "profile@example.com", "supersecret1")

		r, w := newTestContext(http.MethodGet, "/api/v1/users")
		r = setCurrentUser(r, uid)
		h.GetCurrentUser(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	})
}

// TestUpdateProfile covers the unauthenticated 401, malformed-body 400, and
// success 200 paths, plus the nil-request edge case on the free function.
func TestUpdateProfile(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _, _ := newAuthTestHandler(t)
		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/users", map[string]string{"display_name": "x"})
		h.UpdateProfile(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("malformed JSON body returns 400", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		uid := seedAuthUser(t, usersDB, "malformeduser", "malformed@example.com", "supersecret1")

		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/users", "{not json")
		r = setCurrentUser(r, uid)
		h.UpdateProfile(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("valid update persists display name and phone", func(t *testing.T) {
		h, _, usersDB := newAuthTestHandler(t)
		uid := seedAuthUser(t, usersDB, "updateuser", "update@example.com", "supersecret1")

		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/users", map[string]string{
			"display_name": "New Name",
			"phone":        "555-1234",
		})
		r = setCurrentUser(r, uid)
		h.UpdateProfile(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var displayName, phone string
		if err := usersDB.QueryRow(`SELECT display_name, phone FROM users WHERE id = ?`, uid).Scan(&displayName, &phone); err != nil {
			t.Fatalf("query updated user: %v", err)
		}
		if displayName != "New Name" || phone != "555-1234" {
			t.Errorf("got display_name=%q phone=%q, want New Name/555-1234", displayName, phone)
		}
	})

	t.Run("nil request to UpdateCurrentUserProfile returns an error instead of panicking", func(t *testing.T) {
		_, _, usersDB := newAuthTestHandler(t)
		if err := UpdateCurrentUserProfile(storeForDB(usersDB), 1, nil); err == nil {
			t.Errorf("expected error for nil request, got nil")
		}
	})
}

// TestLoadCurrentUserProfile_UnknownUser covers the error path where the
// backing user row does not exist (e.g. deleted between session issuance
// and this call).
func TestLoadCurrentUserProfile_UnknownUser(t *testing.T) {
	_, _, usersDB := newAuthTestHandler(t)
	if _, err := LoadCurrentUserProfile(storeForDB(usersDB), 999999); err == nil {
		t.Errorf("expected error looking up a non-existent user ID, got nil")
	}
}

// TestShowLoginPage_RedirectsWhenAlreadyAuthenticated covers ShowLoginPage's
// early-return branch for already-authenticated users, without needing an
// HTML renderer wired up (the redirect happens before any template
// rendering, so it is safe to call without a configured template renderer).
func TestShowLoginPage_RedirectsWhenAlreadyAuthenticated(t *testing.T) {
	h, _, usersDB := newAuthTestHandler(t)
	config.SetGlobalConfig(&config.AppConfig{})
	t.Cleanup(func() { config.SetGlobalConfig(nil) })
	uid := seedAuthUser(t, usersDB, "alreadyin", "alreadyin@example.com", "supersecret1")

	r, w := newTestContext(http.MethodGet, "/server/auth/login")
	r = setCurrentUser(r, uid)
	h.ShowLoginPage(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302; body=%s", w.Code, w.Body.String())
	}
	if loc := w.Header().Get("Location"); loc == "" {
		t.Errorf("expected a non-empty Location redirect header")
	}
}

// TestShowRegisterPage_NotFoundWhenRegistrationPrivate covers the 404 gate
// (routed via the JSON-error branch since we request application/json, so
// it is safe to call without a template renderer configured).
func TestShowRegisterPage_NotFoundWhenRegistrationPrivate(t *testing.T) {
	h, _, _ := newAuthTestHandler(t)
	config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "private"}}})
	t.Cleanup(func() { config.SetGlobalConfig(nil) })

	r, w := newTestContext(http.MethodGet, "/server/auth/register")
	r.Header.Set("Accept", "application/json")
	h.ShowRegisterPage(w, r)

	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
	}
}

// handlerZoneWest and handlerZoneEast are fixed, deliberately non-local zones
// used by the timestamp regression tests in this package. A timestamp written
// in handlerZoneWest reads 11 hours behind UTC as wall-clock text, and one
// written in handlerZoneEast reads 13 hours ahead, so text ordering
// contradicts true instant ordering by a wider margin than any real host
// offset. A test built on them fails on every host timezone if a text
// comparison is ever reintroduced. Both names are short, all-uppercase and
// digit-free so the "MST" element of handlerLocalLayout can read them back;
// a name with digits or more than six letters would leave every fixture below
// unparseable and quietly exercise the fail-closed path instead.
var (
	handlerZoneWest = time.FixedZone("WST", -11*60*60)
	handlerZoneEast = time.FixedZone("EAT", 13*60*60)
)

// handlerLocalLayout is the layout modernc.org/sqlite produces when a bound
// time.Time is serialized through time.Time.String(). Rows in this layout
// coexist on disk with the canonical UTC text CURRENT_TIMESTAMP emits.
const handlerLocalLayout = "2006-01-02 15:04:05.999999999 -0700 MST"

// TestShowLoginPage_AdminSessionExpiryComparedAsInstant is the regression test
// for the admin-session validity check in ShowLoginPage. The old query filtered
// with "AND datetime(expires_at) > datetime('now')", which returns NULL for any
// row not stored in canonical UTC text: a live session written in a non-UTC
// layout never matched (silently logged out), while an already-expired row
// whose wall-clock text reads in the future would match under any text
// comparison. Both zone-skewed cases below fail against that implementation.
func TestShowLoginPage_AdminSessionExpiryComparedAsInstant(t *testing.T) {
	now := time.Now()

	cases := []struct {
		name         string
		sessionID    string
		expiresAt    string
		wantRedirect bool
	}{
		{
			name:         "live session in canonical UTC text redirects",
			sessionID:    "sess-live-utc",
			expiresAt:    dbtime.FormatSQLTimestamp(now.Add(time.Hour)),
			wantRedirect: true,
		},
		{
			name:         "expired session in canonical UTC text does not redirect",
			sessionID:    "sess-expired-utc",
			expiresAt:    dbtime.FormatSQLTimestamp(now.Add(-time.Hour)),
			wantRedirect: false,
		},
		{
			name:         "live session whose zone-skewed text reads as past still redirects",
			sessionID:    "sess-live-west",
			expiresAt:    now.Add(time.Hour).In(handlerZoneWest).Format(handlerLocalLayout),
			wantRedirect: true,
		},
		{
			name:         "expired session whose zone-skewed text reads as future does not redirect",
			sessionID:    "sess-expired-east",
			expiresAt:    now.Add(-time.Hour).In(handlerZoneEast).Format(handlerLocalLayout),
			wantRedirect: false,
		},
		{
			name:         "unparseable expiry fails closed and does not redirect",
			sessionID:    "sess-unparseable",
			expiresAt:    "not-a-timestamp",
			wantRedirect: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, serverDB, usersDB := newAuthTestHandler(t)
			config.SetGlobalConfig(&config.AppConfig{})
			t.Cleanup(func() { config.SetGlobalConfig(nil) })

			adminID := seedAdmin(t, usersDB, "sessionadmin", "sessionadmin@example.com", "supersecret1")
			if _, err := serverDB.Exec(`
				INSERT INTO admin_sessions (id, token_hash, admin_id, expires_at)
				VALUES (?, ?, ?, ?)
			`, "00000000-0000-4000-8000-000000000003", models.HashAdminSessionToken(tc.sessionID), adminID, tc.expiresAt); err != nil {
				t.Fatalf("seed admin session: %v", err)
			}

			r, w := newTestContext(http.MethodGet, "/server/auth/login")
			// A JSON Accept header keeps the non-redirect branch out of the HTML
			// renderer, which no test in this package has a template renderer set for.
			r.Header.Set("Accept", "application/json")
			r.AddCookie(&http.Cookie{Name: "admin_session", Value: tc.sessionID})
			h.ShowLoginPage(w, r)

			redirected := w.Code == http.StatusFound
			if redirected != tc.wantRedirect {
				t.Fatalf("redirected = %v (status %d), want %v; body=%s", redirected, w.Code, tc.wantRedirect, w.Body.String())
			}
			if tc.wantRedirect && w.Header().Get("Location") == "" {
				t.Errorf("expected a non-empty Location redirect header")
			}
		})
	}
}

// TestRequiresEmailVerification covers the three gates in
// requiresEmailVerification(): the config flag, and (per AI.md requirements)
// whether a usable SMTP configuration actually exists. With no SMTP the
// function must report false so registration auto-logs-in and auto-verifies
// instead of stranding the account on a verification step that can never
// complete.
func TestRequiresEmailVerification(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("no config skips verification", func(t *testing.T) {
		t.Setenv("SMTP_HOST", "")
		t.Setenv("SMTP_FROM_ADDRESS", "")
		config.SetGlobalConfig(nil)
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		if requiresEmailVerification() {
			t.Fatal("requiresEmailVerification() = true with a nil config, want false")
		}
	})

	t.Run("config flag off skips verification", func(t *testing.T) {
		t.Setenv("SMTP_HOST", "")
		t.Setenv("SMTP_FROM_ADDRESS", "")
		config.SetGlobalConfig(&config.AppConfig{
			Users: config.UsersConfig{
				Enabled: true,
				Registration: config.RegistrationConfig{
					Mode:                     "open",
					RequireEmailVerification: false,
				},
			},
		})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		if requiresEmailVerification() {
			t.Fatal("requiresEmailVerification() = true with the config flag off, want false")
		}
	})

	t.Run("config flag on but no smtp skips verification", func(t *testing.T) {
		t.Setenv("SMTP_HOST", "")
		t.Setenv("SMTP_FROM_ADDRESS", "")
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, nil)
		config.SetGlobalConfig(&config.AppConfig{
			Users: config.UsersConfig{
				Enabled: true,
				Registration: config.RegistrationConfig{
					Mode:                     "open",
					RequireEmailVerification: true,
				},
			},
		})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		if requiresEmailVerification() {
			t.Fatal("requiresEmailVerification() = true with no SMTP configured, want false " +
				"(AI.md requirements: verification is skipped entirely without SMTP)")
		}
	})

	t.Run("config flag on with smtp requires verification", func(t *testing.T) {
		t.Setenv("SMTP_HOST", "")
		t.Setenv("SMTP_FROM_ADDRESS", "")
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, nil)
		seedServerConfigRow(t, serverDB, "notify.email.from_email", "noreply@example.com", "string")
		config.SetGlobalConfig(&config.AppConfig{
			Users: config.UsersConfig{
				Enabled: true,
				Registration: config.RegistrationConfig{
					Mode:                     "open",
					RequireEmailVerification: true,
				},
			},
		})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		// AI.md requirements enables email only for a configured AND working
		// server, so a config pointing at an unroutable TEST-NET-1 address
		// must still leave verification skipped.
		replaceServerConfigRow(t, serverDB, "notify.email.smtp_host", "192.0.2.1")
		if requiresEmailVerification() {
			t.Fatal("requiresEmailVerification() = true with an unreachable SMTP host, want false " +
				"(AI.md requirements: only a working SMTP server enables email)")
		}

		// A real handshake against a local responder is the startup check the
		// process shares; once it succeeds the same code path must report
		// verification as required.
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		go serveHandshakeOnlySMTP(listener)

		_, port, err := net.SplitHostPort(listener.Addr().String())
		if err != nil {
			t.Fatalf("SplitHostPort: %v", err)
		}
		replaceServerConfigRow(t, serverDB, "notify.email.smtp_host", "127.0.0.1")
		seedServerConfigRow(t, serverDB, "notify.email.smtp_port", port, "string")
		if err := service.SharedSMTPService(database.GetServerStore()).VerifyConfiguredConnection(); err != nil {
			t.Fatalf("VerifyConfiguredConnection: %v", err)
		}

		if !requiresEmailVerification() {
			t.Fatal("requiresEmailVerification() = false with a working SMTP server, want true")
		}
	})
}

func TestHandleRegisterDuplicateWithVerificationMatchesPendingSuccess(t *testing.T) {
	h, _, usersDB := newAuthTestHandler(t)
	configureWorkingSMTP(t)
	config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open", RequireEmailVerification: true}}})
	t.Cleanup(func() { config.SetGlobalConfig(nil) })
	seedAuthUser(t, usersDB, "duplicateverify", "duplicateverify@example.test", "correcthorse123")

	request := httptest.NewRequest(http.MethodPost, "/server/auth/register", strings.NewReader(`{"username":"duplicateverify","email":"new@example.test","password":"correcthorse123","confirm_password":"correcthorse123"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Host = "example.test"
	t.Setenv("DOMAIN", "example.com")
	started := time.Now()
	response := httptest.NewRecorder()
	h.HandleRegister(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201; body=%s", response.Code, response.Body.String())
	}
	if elapsed := time.Since(started); elapsed < authResponseFloor {
		t.Fatalf("duplicate response took %s, below the %s auth response floor", elapsed, authResponseFloor)
	}
	payload := decodeAuthResponseData(t, response.Body.Bytes())
	if payload["status"] != "pending_verification" || payload["verification_required"] != true {
		t.Fatalf("duplicate response data = %+v, want pending verification", payload)
	}
	if strings.Contains(response.Body.String(), "duplicateverify") || strings.Contains(response.Body.String(), "new@example.test") {
		t.Fatalf("duplicate response exposed account details: %s", response.Body.String())
	}
	var users, verificationTokens int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ?`, "duplicateverify").Scan(&users); err != nil {
		t.Fatalf("count existing users: %v", err)
	}
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM email_verifications`).Scan(&verificationTokens); err != nil {
		t.Fatalf("count verification tokens: %v", err)
	}
	if users != 1 || verificationTokens != 0 {
		t.Fatalf("duplicate registration changed state: users=%d verification_tokens=%d", users, verificationTokens)
	}
}

func configureWorkingSMTP(t *testing.T) {
	t.Helper()
	t.Setenv("SMTP_HOST", "")
	t.Setenv("SMTP_PORT", "")
	t.Setenv("SMTP_FROM_ADDRESS", "")
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen for test SMTP: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go serveHandshakeOnlySMTP(listener)
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split test SMTP address: %v", err)
	}
	seedServerConfigRow(t, database.GetServerDB(), "notify.email.smtp_host", "127.0.0.1", "string")
	seedServerConfigRow(t, database.GetServerDB(), "notify.email.smtp_port", port, "string")
	seedServerConfigRow(t, database.GetServerDB(), "notify.email.from_email", "noreply@example.test", "string")
	if err := service.SharedSMTPService(database.GetServerStore()).VerifyConfiguredConnection(); err != nil {
		t.Fatalf("verify test SMTP configuration: %v", err)
	}
}

// replaceServerConfigRow updates a setting in its canonical config file.
func replaceServerConfigRow(t *testing.T, db *sql.DB, key, value string) {
	t.Helper()
	if err := config.WriteSetting(key, value); err != nil {
		t.Fatalf("write setting %s: %v", key, err)
	}
}

func seedServerConfigRow(t *testing.T, db *sql.DB, key, value, settingType string) {
	t.Helper()
	if err := (&models.SettingsModel{}).SetSetting(key, value, settingType); err != nil {
		t.Fatalf("write setting %s: %v", key, err)
	}
}

// serveHandshakeOnlySMTP accepts one connection and answers the greeting and
// EHLO with 2xx replies — the minimum AI.md requirements requires before email
// features may be treated as enabled.
func serveHandshakeOnlySMTP(listener net.Listener) {
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	if _, err = conn.Write([]byte("220 127.0.0.1 ESMTP test\r\n")); err != nil {
		return
	}
	buf := make([]byte, 512)
	for {
		n, err := conn.Read(buf)
		if err != nil || n == 0 {
			return
		}
		if _, err = conn.Write([]byte("250 127.0.0.1\r\n")); err != nil {
			return
		}
	}
}
