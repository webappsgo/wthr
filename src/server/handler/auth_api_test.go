package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/pquerna/otp/totp"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// newAuthAPITestRequest builds a request/recorder pair for the auth API
// handler tests, kept local to avoid depending on the shared gin-based
// newTestContext/newTestContextJSON helpers owned by response_test.go/
// handler_helpers_test.go.
func newAuthAPITestRequest(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()

	var raw []byte
	switch v := body.(type) {
	case nil:
		raw = nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
	}

	r := httptest.NewRequest(method, target, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json")
	return r, w
}

func TestAPILoginResponseLatencyParity(t *testing.T) {
	h := newAuthAPITestHandler(t)
	seedAuthUser(t, h.DB, "latency-good", "latency-good@example.test", "correct-password-123")
	seedAuthUser(t, h.DB, "latency-wrong", "latency-wrong@example.test", "correct-password-123")

	const requestsPerOutcome = 200
	samples := map[string][]time.Duration{
		"known-correct": make([]time.Duration, 0, requestsPerOutcome),
		"known-wrong":   make([]time.Duration, 0, requestsPerOutcome),
		"unknown":       make([]time.Duration, 0, requestsPerOutcome),
	}

	for i := 0; i < requestsPerOutcome; i++ {
		cases := []struct {
			name       string
			identifier string
			password   string
			wantStatus int
		}{
			{"known-correct", "latency-good", "correct-password-123", http.StatusOK},
			{"known-wrong", "latency-wrong", "wrong-password-123", http.StatusUnauthorized},
			{"unknown", fmt.Sprintf("missing-%03d@example.test", i), "wrong-password-123", http.StatusUnauthorized},
		}
		for position := range cases {
			tc := cases[(position+i)%len(cases)]
			r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
				Identifier: tc.identifier,
				Password:   tc.password,
			})
			started := time.Now()
			h.HandleAPILogin(w, r)
			samples[tc.name] = append(samples[tc.name], time.Since(started))
			if w.Code != tc.wantStatus {
				t.Fatalf("%s request %d returned %d, want %d: %s", tc.name, i, w.Code, tc.wantStatus, w.Body.String())
			}
		}
	}

	medians := make(map[string]time.Duration, len(samples))
	for name, durations := range samples {
		sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
		medians[name] = durations[len(durations)/2]
		if medians[name] < authResponseFloor {
			t.Errorf("%s median latency = %s, want at least %s", name, medians[name], authResponseFloor)
		}
	}
	var minimum, maximum time.Duration
	for _, median := range medians {
		if minimum == 0 || median < minimum {
			minimum = median
		}
		if median > maximum {
			maximum = median
		}
	}
	if difference := maximum - minimum; difference > 25*time.Millisecond {
		t.Errorf("login outcome median latency difference = %s, want <= 25ms; medians=%v", difference, medians)
	}
}

// withAuthAPISession attaches an authenticated session to the request
// context, the same key middleware.AuthMiddleware sets on a real request.
func withAuthAPISession(r *http.Request, session *models.Session) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), middleware.SessionContextKey, session))
}

// withAuthAPIUser attaches an authenticated user to the request context,
// the same key middleware.AuthMiddleware sets on a real request.
// withAuthAPIURLParam attaches a chi route param to the request context.
func withAuthAPIURLParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// newAuthAPITestHandler wires an AuthAPIHandler against fresh in-memory
// server.db/users.db instances and primes the database.GetServerDB/
// GetUsersDB globals the package-level LoginAPIUser/RegisterAPIUser/etc.
// helpers read directly.
func newAuthAPITestHandler(t *testing.T) *AuthAPIHandler {
	t.Helper()
	previousConfig := config.GetGlobalConfig()
	testConfig := config.DefaultAppConfig()
	testConfig.Server.Security.EncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	config.SetGlobalConfig(testConfig)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	seedAuthTestRoles(t, usersDB)
	return &AuthAPIHandler{DB: storeForDB(usersDB)}
}

// TestHandleAPILogin covers the happy path (no 2FA), rejection of bad
// credentials, and the whitespace-padded-password 400 guard.
func TestHandleAPILogin(t *testing.T) {
	t.Run("valid credentials return a revocable API token", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		seedAuthUser(t, h.DB, "apiuser", "apiuser@example.com", "correcthorse123")

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "apiuser",
			Password:   "correcthorse123",
		})
		h.HandleAPILogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body struct {
			OK   bool `json:"ok"`
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if !body.OK || body.Data.Token == "" {
			t.Fatalf("expected ok=true with a Bearer API token, got %s", w.Body.String())
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("API login set a cookie: %q", w.Header().Get("Set-Cookie"))
		}
		if strings.Contains(w.Body.String(), "session_token") {
			t.Fatalf("API login returned the obsolete session_token field: %s", w.Body.String())
		}
		created, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(body.Data.Token)
		if err != nil {
			t.Fatalf("login token is not valid as a Bearer token: %v", err)
		}
		if created.Name != "login" || created.OwnerType != models.OwnerTypeUser || created.Scope != models.ScopeGlobal {
			t.Fatalf("login token properties = name %q, owner %q, scope %q", created.Name, created.OwnerType, created.Scope)
		}
		if created.ExpiresAt == nil || time.Until(*created.ExpiresAt) > 24*time.Hour || time.Until(*created.ExpiresAt) < 23*time.Hour {
			t.Fatalf("login token expiry = %v, want approximately 24 hours", created.ExpiresAt)
		}
	})

	t.Run("admin credentials return an admin Bearer token", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		admin, err := (&models.AdminModel{Store: h.DB}).CreateAdminAccount("api-admin", "api-admin@example.test", "correcthorse123", true)
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "api-admin",
			Password:   "correcthorse123",
		})
		h.HandleAPILogin(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		created, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(body.Data.Token)
		if err != nil {
			t.Fatalf("admin login token is invalid: %v", err)
		}
		if created.OwnerType != models.OwnerTypeAdmin || created.OwnerID != admin.ID || created.Name != "login" {
			t.Fatalf("admin login token properties = %+v", created)
		}
		if created.ExpiresAt == nil || time.Until(*created.ExpiresAt) > 24*time.Hour || time.Until(*created.ExpiresAt) < 23*time.Hour {
			t.Fatalf("admin login token expiry = %v, want approximately 24 hours", created.ExpiresAt)
		}
		if w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("API login set an admin cookie: %q", w.Header().Get("Set-Cookie"))
		}
	})

	t.Run("admin TOTP uses a persisted partial token", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		admin, err := (&models.AdminModel{Store: h.DB}).CreateAdminAccount("api-totp-admin", "api-totp-admin@example.test", "correcthorse123", true)
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		previous := config.GetGlobalConfig()
		cfg := config.DefaultAppConfig()
		cfg.Server.Security.EncryptionKey = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
		config.SetGlobalConfig(cfg)
		t.Cleanup(func() { config.SetGlobalConfig(previous) })
		secret := "JBSWY3DPEHPK3PXP"
		sealed, err := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, secret)
		if err != nil {
			t.Fatalf("encrypt admin TOTP secret: %v", err)
		}
		if _, err := h.DB.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('admin', ?, ?, 'active')`, admin.ID, sealed); err != nil {
			t.Fatalf("store admin TOTP secret: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "api-totp-admin",
			Password:   "correcthorse123",
		})
		h.HandleAPILogin(w, r)
		var challenge struct {
			Data struct {
				RequiresTwoFactor bool   `json:"requires_2fa"`
				PartialToken      string `json:"partial_token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &challenge); err != nil {
			t.Fatalf("decode partial response: %v", err)
		}
		if w.Code != http.StatusOK || !challenge.Data.RequiresTwoFactor || challenge.Data.PartialToken == "" {
			t.Fatalf("admin login response = %d %s", w.Code, w.Body.String())
		}
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate TOTP code: %v", err)
		}
		finishRequest, finishResponse := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken: challenge.Data.PartialToken, TwoFactorCode: code,
		})
		h.HandleAPI2FA(finishResponse, finishRequest)
		var completed struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(finishResponse.Body.Bytes(), &completed); err != nil {
			t.Fatalf("decode completed login: %v", err)
		}
		if finishResponse.Code != http.StatusOK {
			t.Fatalf("admin TOTP completion = %d %s", finishResponse.Code, finishResponse.Body.String())
		}
		validated, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(completed.Data.Token)
		if err != nil || validated.OwnerType != models.OwnerTypeAdmin {
			t.Fatalf("completed admin login token = %+v, %v", validated, err)
		}
	})

	t.Run("wrong password returns generic invalid credentials", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		seedAuthUser(t, h.DB, "apiuser2", "apiuser2@example.com", "correcthorse123")

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "apiuser2",
			Password:   "totallywrong",
		})
		h.HandleAPILogin(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
		var response ErrorResponse
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
			t.Fatalf("decode error response: %v", err)
		}
		if response.OK || response.Error != "UNAUTHORIZED" || response.Message != Translate(r, "errors.admin.invalid_credentials") {
			t.Fatalf("unexpected localized login error: %+v", response)
		}
		if strings.Contains(response.Message, "totallywrong") {
			t.Fatal("login error exposed submitted credentials")
		}
	})

	t.Run("whitespace-padded password is rejected with 400 before any DB lookup", func(t *testing.T) {
		h := newAuthAPITestHandler(t)

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "nobody",
			Password:   " padded ",
		})
		h.HandleAPILogin(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("malformed JSON body returns 400", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", "{not json")
		h.HandleAPILogin(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})

	t.Run("2FA-enabled account returns a partial token instead of a Bearer token", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "apiuser3", "apiuser3@example.com", "correcthorse123")
		secret := "JBSWY3DPEHPK3PXP"
		seedActiveUserTOTP(t, h.DB, userID, secret)

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/login", APILoginRequest{
			Identifier: "apiuser3",
			Password:   "correcthorse123",
		})
		h.HandleAPILogin(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body struct {
			Data struct {
				RequiresTwoFactor bool   `json:"requires_2fa"`
				PartialToken      string `json:"partial_token"`
				Token             string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if !body.Data.RequiresTwoFactor || body.Data.PartialToken == "" || body.Data.Token != "" {
			t.Fatalf("expected partial token without a full Bearer token, got %s", w.Body.String())
		}
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate TOTP code: %v", err)
		}
		finishRequest, finishResponse := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken:  body.Data.PartialToken,
			TwoFactorCode: code,
		})
		h.HandleAPI2FA(finishResponse, finishRequest)
		if finishResponse.Code != http.StatusOK {
			t.Fatalf("2FA completion status = %d, want 200; body=%s", finishResponse.Code, finishResponse.Body.String())
		}
		var completed struct {
			Data struct {
				Token string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(finishResponse.Body.Bytes(), &completed); err != nil {
			t.Fatalf("decode completed login: %v", err)
		}
		if _, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(completed.Data.Token); err != nil {
			t.Fatalf("completed login did not return a valid Bearer token: %v", err)
		}
		retryRequest, retryResponse := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken:  body.Data.PartialToken,
			TwoFactorCode: code,
		})
		h.HandleAPI2FA(retryResponse, retryRequest)
		if retryResponse.Code != http.StatusUnauthorized {
			t.Fatalf("reused partial token status = %d, want 401", retryResponse.Code)
		}
	})
}

func TestPersistLoginStatePropagatesStorageFailures(t *testing.T) {
	originalFailureRecorder := accountLoginFailureRecorder
	originalFailureClearer := accountLoginFailureClearer
	t.Cleanup(func() {
		accountLoginFailureRecorder = originalFailureRecorder
		accountLoginFailureClearer = originalFailureClearer
	})
	wantErr := errors.New("storage unavailable")

	t.Run("failed login lockout write is returned", func(t *testing.T) {
		accountLoginFailureRecorder = func(*database.Store, string, int64, time.Time) error { return wantErr }
		if err := persistLoginFailure(nil, 1); !errors.Is(err, wantErr) {
			t.Fatalf("persistLoginFailure() error = %v, want %v", err, wantErr)
		}
	})

	t.Run("successful login state write is returned", func(t *testing.T) {
		accountLoginFailureClearer = func(*database.Store, string, int64, time.Time) error { return wantErr }
		if err := persistLoginSuccess(nil, 1); !errors.Is(err, wantErr) {
			t.Fatalf("persistLoginSuccess() error = %v, want %v", err, wantErr)
		}
	})
}

// TestHandleAPIRegister covers the created-account happy path and the
// 404 gate when multi-user mode is off.
func TestHandleAPIRegister(t *testing.T) {
	t.Run("multi-user disabled returns 404", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/register", APIRegisterRequest{
			Username: "newapiuser",
			Email:    "newapiuser@example.com",
			Password: "correcthorse123",
		})
		h.HandleAPIRegister(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("valid registration creates an account", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/register", APIRegisterRequest{
			Username: "newapiuser2",
			Email:    "newapiuser2@example.com",
			Password: "correcthorse123",
		})
		h.HandleAPIRegister(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		var created struct {
			OK   bool `json:"ok"`
			Data struct {
				Status string `json:"status"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
			t.Fatalf("decode registration response: %v", err)
		}
		if !created.OK || (created.Data.Status != "active" && created.Data.Status != "pending_verification") {
			t.Fatalf("registration result = %+v", created)
		}
		var envelope map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode registration envelope: %v", err)
		}
		data, ok := envelope["data"].(map[string]interface{})
		if !ok || len(data) != 1 || data["status"] != created.Data.Status {
			t.Fatalf("registration data = %v, want status only", envelope["data"])
		}
		var count int
		if err := h.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ?`, "newapiuser2").Scan(&count); err != nil {
			t.Fatalf("count query: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected exactly one account row, got %d", count)
		}
	})

	t.Run("blocked email domain does not create an account", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{
			Mode: "open", BlockedDomains: []string{"blocked.example"},
		}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/register", APIRegisterRequest{
			Username: "blocked-domain-user", Email: "user@blocked.example", Password: "correcthorse123",
		})
		h.HandleAPIRegister(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := h.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = 'blocked-domain-user'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("blocked-domain registration created %d user rows", count)
		}
	})

	t.Run("duplicate username returns a generic validation error", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open"}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAuthUser(t, h.DB, "dupeuser", "dupeuser@example.com", "correcthorse123")

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/register", APIRegisterRequest{
			Username: "dupeuser",
			Email:    "other@example.com",
			Password: "correcthorse123",
		})
		h.HandleAPIRegister(w, r)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
		if strings.Contains(strings.ToLower(w.Body.String()), "already exists") || strings.Contains(strings.ToLower(w.Body.String()), "dupeuser") {
			t.Fatalf("duplicate registration response revealed account existence: %s", w.Body.String())
		}
		if strings.Contains(w.Body.String(), "Please try again") {
			t.Fatalf("duplicate response does not use the exact generic message: %s", w.Body.String())
		}
	})

	t.Run("duplicate username with email verification matches pending registration", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		configureWorkingSMTP(t)
		t.Setenv("DOMAIN", "example.com")
		config.SetGlobalConfig(&config.AppConfig{Users: config.UsersConfig{Enabled: true, Registration: config.RegistrationConfig{Mode: "open", RequireEmailVerification: true}}})
		t.Cleanup(func() { config.SetGlobalConfig(nil) })
		seedAuthUser(t, h.DB, "dupeverify", "dupeverify@example.test", "correcthorse123")

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/register", APIRegisterRequest{
			Username: "dupeverify",
			Email:    "other@example.test",
			Password: "correcthorse123",
		})
		started := time.Now()
		h.HandleAPIRegister(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		if elapsed := time.Since(started); elapsed < authResponseFloor {
			t.Fatalf("duplicate response took %s, below the %s auth response floor", elapsed, authResponseFloor)
		}
		var payload struct {
			Data struct {
				Status string `json:"status"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode duplicate registration response: %v", err)
		}
		if payload.Data.Status != "pending_verification" {
			t.Fatalf("status = %q, want pending_verification; body=%s", payload.Data.Status, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "dupeverify") || strings.Contains(w.Body.String(), "other@example.test") {
			t.Fatalf("duplicate response exposed account details: %s", w.Body.String())
		}
		var count int
		if err := h.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ?`, "dupeverify").Scan(&count); err != nil {
			t.Fatalf("count query: %v", err)
		}
		if count != 1 {
			t.Fatalf("duplicate registration changed account count to %d, want 1", count)
		}
	})
}

func TestAPIAccountCreationUsesConfiguredPasswordPolicy(t *testing.T) {
	h := newAuthAPITestHandler(t)
	cfg := &config.AppConfig{}
	cfg.Server.Security.Password = config.PasswordPolicyConfig{
		MinLength: 12, RequireUppercase: true, RequireLowercase: true,
		RequireNumber: true, RequireSpecial: true,
	}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })

	if _, err := RegisterAPIUser(h.DB, &APIRegisterRequest{
		Username: "policyuser", Email: "policyuser@example.test", Password: "correcthorse123",
	}); err == nil {
		t.Fatal("registration accepted a password missing the configured special character")
	}
	invite, err := (&models.UserInviteModel{Store: h.DB}).CreateInvite("policyinvite", "", "user", 7)
	if err != nil {
		t.Fatalf("create user invite: %v", err)
	}
	if _, err := CompleteAPIUserInvite(h.DB, invite.Token, "policyinvite@example.test", "correcthorse123", false); err == nil {
		t.Fatal("invite completion accepted a password missing the configured special character")
	}
}

// TestHandleAPILogout covers the authenticated success path and the
// missing-session 401.
func TestHandleAPILogout(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/logout", nil)
		h.HandleAPILogout(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
	})

	t.Run("active session is deleted", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "logoutuser", "logoutuser@example.com", "correcthorse123")
		sessionModel := &models.SessionModel{Store: storeForDB(h.DB)}
		session, err := sessionModel.CreateSession(userID, 3600)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/logout", nil)
		r = withAuthAPISession(r, session)
		h.HandleAPILogout(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := sessionModel.GetByID(session.ID); err == nil {
			t.Fatalf("expected session to be deleted after logout")
		}
	})
}

// TestHandleAPI2FA covers completing a pending login with a real TOTP code
// and rejecting an invalid one.
func TestHandleAPI2FA(t *testing.T) {
	secret := "JBSWY3DPEHPK3PXP"

	setupPending := func(t *testing.T, h *AuthAPIHandler) (userID int64, pendingToken string) {
		t.Helper()
		userID = seedAuthUser(t, h.DB, "twofauser", "twofauser@example.com", "correcthorse123")
		seedActiveUserTOTP(t, h.DB, userID, secret)
		pending, err := createPendingTwoFactorSession(h.DB, userID)
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}
		return userID, pending.ID
	}

	t.Run("valid TOTP code completes login", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		_, pendingToken := setupPending(t, h)
		code, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatalf("generate totp code: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken:  pendingToken,
			TwoFactorCode: code,
		})
		h.HandleAPI2FA(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("wrong TOTP code is rejected with 401", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		_, pendingToken := setupPending(t, h)

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken:  pendingToken,
			TwoFactorCode: "000000",
		})
		h.HandleAPI2FA(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("unknown pending session token is rejected with 401", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/2fa", API2FARequest{
			PartialToken:  "does-not-exist",
			TwoFactorCode: "123456",
		})
		h.HandleAPI2FA(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleAPIRecoveryUse covers completing a pending login with a real
// recovery key and rejecting an invalid one.
func TestHandleAPIRecoveryUse(t *testing.T) {
	t.Run("valid recovery key completes login", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "recoveryuser", "recoveryuser@example.com", "correcthorse123")
		seedActiveUserTOTP(t, h.DB, userID, "JBSWY3DPEHPK3PXP")
		keys, err := (&models.RecoveryKeyModel{Store: storeForDB(h.DB)}).GenerateRecoveryKeys(int(userID))
		if err != nil || len(keys) == 0 {
			t.Fatalf("generate recovery keys: %v", err)
		}
		pending, err := createPendingTwoFactorSession(h.DB, userID)
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/recovery/use", APIRecoveryUseRequest{
			PartialToken: pending.ID,
			RecoveryKey:  keys[0],
		})
		h.HandleAPIRecoveryUse(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid recovery key is rejected with 401", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "recoveryuser2", "recoveryuser2@example.com", "correcthorse123")
		pending, err := createPendingTwoFactorSession(h.DB, userID)
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/recovery/use", APIRecoveryUseRequest{
			PartialToken: pending.ID,
			RecoveryKey:  "wrong-key",
		})
		h.HandleAPIRecoveryUse(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleAPIRefresh covers extending an authenticated session and the
// unauthenticated 401 path.
func TestHandleAPIRefresh(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/refresh", nil)
		h.HandleAPIRefresh(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", w.Code)
		}
	})

	t.Run("user cookie session is refreshed", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "refreshuser", "refreshuser@example.com", "correcthorse123")
		sessionModel := &models.SessionModel{Store: storeForDB(h.DB)}
		session, err := sessionModel.CreateSession(userID, 3600)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/refresh", nil)
		r.AddCookie(&http.Cookie{Name: middleware.UserSessionCookieName(), Value: session.ID})
		h.HandleAPIRefresh(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := sessionModel.GetByID(session.ID); err == nil {
			t.Fatalf("expected old session to be invalidated after refresh")
		}
		if got := w.Header().Get("Set-Cookie"); !strings.Contains(got, middleware.UserSessionCookieName()+"=") {
			t.Fatalf("refresh did not rotate the user cookie: %q", got)
		}
		if strings.Contains(w.Body.String(), "session_token") || strings.Contains(w.Body.String(), "token") {
			t.Fatalf("refresh response exposed a bearer token: %s", w.Body.String())
		}
	})

	t.Run("both session cookies are rejected without rotation", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "ambiguousrefresh", "ambiguous@example.test", "correcthorse123")
		sessionModel := &models.SessionModel{Store: storeForDB(h.DB)}
		session, err := sessionModel.CreateSession(userID, 3600)
		if err != nil {
			t.Fatalf("create user session: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/refresh", nil)
		r.AddCookie(&http.Cookie{Name: middleware.UserSessionCookieName(), Value: session.ID})
		r.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieName(), Value: "invalid-admin-session"})
		h.HandleAPIRefresh(w, r)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "AMBIGUOUS_SESSION") {
			t.Fatalf("ambiguous refresh = %d %s, want 400 AMBIGUOUS_SESSION", w.Code, w.Body.String())
		}
		if _, err := sessionModel.GetByID(session.ID); err != nil {
			t.Fatalf("ambiguous refresh rotated or removed user session: %v", err)
		}
	})

	t.Run("admin cookie session is refreshed", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		admin, err := (&models.AdminModel{Store: h.DB}).CreateAdminAccount("refreshadmin", "refreshadmin@example.test", "correcthorse123", false)
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		adminSessions := &models.AdminSessionModel{Store: database.GetServerStore()}
		session, err := adminSessions.CreateSession(admin.ID, "127.0.0.1", "test", time.Hour)
		if err != nil {
			t.Fatalf("create admin session: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/refresh", nil)
		r.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieName(), Value: session.SessionID})
		h.HandleAPIRefresh(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := adminSessions.GetSession(session.SessionID); err == nil {
			t.Fatal("expected old admin session to be invalidated after refresh")
		}
		if got := w.Header().Get("Set-Cookie"); !strings.Contains(got, middleware.AdminSessionCookieName()+"=") {
			t.Fatalf("refresh did not rotate the admin cookie: %q", got)
		}
	})
}

// TestHandleAPIVerifyEmail covers successful verification, invalid tokens,
// and internal database failures.
func TestHandleAPIVerifyEmail(t *testing.T) {
	t.Run("valid token marks the account verified", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "verifyuser", "verifyuser@example.com", "correcthorse123")
		if _, err := h.DB.Exec(`UPDATE users SET verified = 0 WHERE id = ?`, userID); err != nil {
			t.Fatalf("reset verified flag: %v", err)
		}
		// The table comes from database.UsersSchema, applied by
		// newAuthAPITestHandler. A fixture must never declare its own copy: a
		// hand-rolled column set is inert only until the real schema changes,
		// at which point it silently hides the divergence instead of failing.
		//
		// The token column holds the SHA-256 hash, never the raw token, so the
		// fixture must store what CreateVerification would have stored.
		if _, err := h.DB.Exec(`INSERT INTO email_verifications (user_id, email, token_hash, token, expires_at) VALUES (?, ?, ?, ?, datetime('now','+1 hour'))`,
			userID, "verifyuser@example.com", models.HashAPIToken("good-token"), models.HashAPIToken("good-token")); err != nil {
			t.Fatalf("seed verification row: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/verify", APIVerifyEmailRequest{Token: "good-token"})
		h.HandleAPIVerifyEmail(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var verified bool
		if err := h.DB.QueryRow(`SELECT verified FROM users WHERE id = ?`, userID).Scan(&verified); err != nil {
			t.Fatalf("query verified flag: %v", err)
		}
		if !verified {
			t.Fatalf("expected email_verified = true after successful verification")
		}
	})

	t.Run("unknown token returns 400", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/verify", APIVerifyEmailRequest{Token: "bogus"})
		h.HandleAPIVerifyEmail(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("database failure during verification returns 500", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "verifybuguser", "verifybuguser@example.com", "correcthorse123")
		if _, err := h.DB.Exec(`INSERT INTO email_verifications (user_id, email, token_hash, token, expires_at) VALUES (?, ?, ?, ?, datetime('now','+1 hour'))`,
			userID, "verifybuguser@example.com", models.HashAPIToken("bug-token"), models.HashAPIToken("bug-token")); err != nil {
			t.Fatalf("seed verification row: %v", err)
		}
		// Force the subsequent UPDATE users to fail by dropping the
		// table out from under it after the verification row lookup succeeds.
		if _, err := h.DB.Exec(`DROP TABLE users`); err != nil {
			t.Fatalf("drop users to force update failure: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/verify", APIVerifyEmailRequest{Token: "bug-token"})
		h.HandleAPIVerifyEmail(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 for a DB failure; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleAPIPasswordForgot covers the always-202 enumeration-safe
// response and the malformed-body 400.
func TestHandleAPIPasswordForgot(t *testing.T) {
	t.Run("valid email always returns 202 regardless of existence", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/forgot", APIPasswordForgotRequest{Email: "nobody@example.com"})
		h.HandleAPIPasswordForgot(w, r)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202; body=%s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), "If an account exists, instructions have been sent.") {
			t.Fatalf("response is not the generic reset acknowledgement: %s", w.Body.String())
		}
	})

	t.Run("valid unknown username returns the same generic 202", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/forgot", APIPasswordForgotRequest{Username: "missing"})
		h.HandleAPIPasswordForgot(w, r)
		if w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), "If an account exists, instructions have been sent.") {
			t.Fatalf("username reset response = %d %s, want generic 202", w.Code, w.Body.String())
		}
	})

	t.Run("ambiguous identifiers are rejected", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/forgot", APIPasswordForgotRequest{
			Email: "person@example.test", Username: "person",
		})
		h.HandleAPIPasswordForgot(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("ambiguous reset request status = %d, want 400", w.Code)
		}
	})

	t.Run("malformed JSON body returns 400", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/forgot", "{not json")
		h.HandleAPIPasswordForgot(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})
}

func TestResolvePasswordResetEmail(t *testing.T) {
	h := newAuthAPITestHandler(t)
	seedAuthUser(t, h.DB, "resetlookup", "resetlookup@example.test", "correcthorse123")
	tests := []struct {
		name     string
		email    string
		username string
		want     string
		wantErr  bool
	}{
		{name: "email", email: "ResetLookup@Example.Test", want: "resetlookup@example.test"},
		{name: "username", username: "RESETLOOKUP", want: "resetlookup@example.test"},
		{name: "unknown username", username: "missing", want: ""},
		{name: "missing identifier", wantErr: true},
		{name: "ambiguous identifiers", email: "resetlookup@example.test", username: "resetlookup", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := resolvePasswordResetEmail(h.DB, test.email, test.username)
			if (err != nil) != test.wantErr || got != test.want {
				t.Fatalf("resolvePasswordResetEmail() = (%q, %v), want (%q, error=%t)", got, err, test.want, test.wantErr)
			}
		})
	}
}

func TestRemoveUndeliveredPasswordReset(t *testing.T) {
	h := newAuthAPITestHandler(t)
	userID := seedAuthUser(t, h.DB, "undeliveredreset", "undelivered@example.test", "correcthorse123")
	reset, err := (&models.UserPasswordResetModel{Store: h.DB}).CreateReset(userID)
	if err != nil {
		t.Fatalf("create reset token: %v", err)
	}
	removeUndeliveredPasswordReset(h.DB, userID, reset.Token)
	var count int
	if err := h.DB.DB().QueryRow(`SELECT COUNT(*) FROM password_resets WHERE user_id = ? AND token = ?`, userID, models.HashAPIToken(reset.Token)).Scan(&count); err != nil {
		t.Fatalf("count reset tokens: %v", err)
	}
	if count != 0 {
		t.Fatalf("undelivered reset tokens remaining = %d, want 0", count)
	}
}

// TestHandleAPIPasswordReset covers the success path, the invalid-token
// 400, and documents a second instance of the same case-sensitivity bug
// class as HandleAPIVerifyEmail.
func TestHandleAPIPasswordReset(t *testing.T) {
	seedResetRow := func(t *testing.T, h *AuthAPIHandler, userID int64, token string) {
		t.Helper()
		// password_resets is created by database.UsersSchema; see the note
		// in TestHandleAPIVerifyEmail on why a fixture never redeclares it. The
		// token column stores the SHA-256 hash, so the fixture hashes too.
		if _, err := h.DB.Exec(`INSERT INTO password_resets (user_id, token, expires_at) VALUES (?, ?, datetime('now','+1 hour'))`,
			userID, models.HashAPIToken(token)); err != nil {
			t.Fatalf("seed reset row: %v", err)
		}
	}

	t.Run("valid token resets the password and revokes sessions", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "resetuser", "resetuser@example.com", "oldpassword1")
		sessionModel := &models.SessionModel{Store: storeForDB(h.DB)}
		oldSession, err := sessionModel.CreateSession(userID, 3600)
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		seedResetRow(t, h, userID, "reset-token")

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/reset", APIPasswordResetRequest{
			Token:    "reset-token",
			Password: "brandnewpassword1",
		})
		h.HandleAPIPasswordReset(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if _, err := sessionModel.GetByID(oldSession.ID); err == nil {
			t.Fatalf("expected all sessions to be revoked after a password reset")
		}
	})

	t.Run("unknown token returns 400", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/reset", APIPasswordResetRequest{
			Token:    "bogus",
			Password: "brandnewpassword1",
		})
		h.HandleAPIPasswordReset(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("short password returns 400 before touching the DB", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/reset", "{\"token\":\"x\",\"password\":\"short\"}")
		h.HandleAPIPasswordReset(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("database failure during reset returns 500", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "resetbuguser", "resetbuguser@example.com", "oldpassword1")
		seedResetRow(t, h, userID, "bug-reset-token")
		if _, err := h.DB.Exec(`DROP TABLE users`); err != nil {
			t.Fatalf("drop users to force update failure: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/password/reset", APIPasswordResetRequest{
			Token:    "bug-reset-token",
			Password: "brandnewpassword1",
		})
		h.HandleAPIPasswordReset(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500 for a DB failure; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestTokenHashingRoundTrip is a regression test for a functional break: the
// model layer wrote email_verifications.token and
// password_resets.token as models.HashAPIToken(token), while the API
// handlers looked those rows up by the RAW token. Nothing matched, so a link
// issued through the model could never be redeemed through the API - and the
// handler's own reset writer stored the token in plaintext, which PART 11
// forbids outright. Both sides now agree on the hash.
func TestTokenHashingRoundTrip(t *testing.T) {
	t.Run("pending notification email applies only after verification", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "rtpending", "rtpending@example.com", "correcthorse123")
		if _, err := h.DB.Exec(`UPDATE users SET notification_email = ?, notification_email_verified = 1 WHERE id = ?`, "old-notify@example.com", userID); err != nil {
			t.Fatalf("seed notification email: %v", err)
		}
		verification, err := (&models.UserEmailVerificationModel{Store: storeForDB(h.DB)}).CreateVerificationForPurpose(userID, "new-notify@example.com", "notification")
		if err != nil {
			t.Fatalf("create notification email verification: %v", err)
		}
		var address string
		if err := h.DB.QueryRow(`SELECT notification_email FROM users WHERE id = ?`, userID).Scan(&address); err != nil {
			t.Fatalf("read pending address: %v", err)
		}
		if address != "old-notify@example.com" {
			t.Fatalf("notification address changed before confirmation: %q", address)
		}
		if err := VerifyAPIUserEmail(h.DB, &APIVerifyEmailRequest{Token: verification.Token}); err != nil {
			t.Fatalf("verify pending notification address: %v", err)
		}
		if err := h.DB.QueryRow(`SELECT notification_email FROM users WHERE id = ?`, userID).Scan(&address); err != nil {
			t.Fatalf("read confirmed address: %v", err)
		}
		if address != "new-notify@example.com" {
			t.Fatalf("confirmed notification address = %q, want new address", address)
		}
	})

	t.Run("model-issued verification token is redeemable through the API", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "rtverify", "rtverify@example.com", "correcthorse123")
		if _, err := h.DB.Exec(`UPDATE users SET verified = 0 WHERE id = ?`, userID); err != nil {
			t.Fatalf("reset verified flag: %v", err)
		}

		verification, err := (&models.UserEmailVerificationModel{Store: storeForDB(h.DB)}).CreateVerification(userID, "rtverify@example.com")
		if err != nil {
			t.Fatalf("create verification: %v", err)
		}

		// The raw token must never reach the table; only its hash does.
		var stored string
		if err := h.DB.QueryRow(`SELECT token FROM email_verifications WHERE id = ?`, verification.ID).Scan(&stored); err != nil {
			t.Fatalf("read stored token: %v", err)
		}
		if stored == verification.Token {
			t.Fatalf("verification token is stored in plaintext; a leaked users.db would be directly replayable")
		}
		if stored != models.HashAPIToken(verification.Token) {
			t.Fatalf("stored token is not the SHA-256 hash of the issued token")
		}

		if err := VerifyAPIUserEmail(h.DB, &APIVerifyEmailRequest{Token: verification.Token}); err != nil {
			t.Fatalf("VerifyAPIUserEmail with a model-issued token: %v; "+
				"if this fails the writer and the reader disagree on hashing again, and no "+
				"emailed verification link works in production", err)
		}

		var verified bool
		if err := h.DB.QueryRow(`SELECT verified FROM users WHERE id = ?`, userID).Scan(&verified); err != nil {
			t.Fatalf("query verified flag: %v", err)
		}
		if !verified {
			t.Fatalf("email_verified is still false after a successful verification")
		}
	})

	t.Run("admin verification token updates only its matching admin owner", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		admin, err := (&models.AdminModel{Store: storeForDB(h.DB)}).CreateAdminAccount("rtverifyadmin", "old-admin@example.com", "correcthorse123", false)
		if err != nil {
			t.Fatalf("create admin: %v", err)
		}
		verification, err := (&models.UserEmailVerificationModel{Store: storeForDB(h.DB)}).CreateVerificationForOwner("admin", admin.ID, "new-admin@example.com", "account")
		if err != nil {
			t.Fatalf("create admin verification: %v", err)
		}
		if err := VerifyAPIUserEmail(h.DB, &APIVerifyEmailRequest{Token: verification.Token}); err != nil {
			t.Fatalf("verify admin email: %v", err)
		}
		var email string
		var verified bool
		if err := h.DB.QueryRow(`SELECT email, email_verified FROM admins WHERE id = ?`, admin.ID).Scan(&email, &verified); err != nil {
			t.Fatalf("read verified admin: %v", err)
		}
		if email != "new-admin@example.com" || !verified {
			t.Fatalf("admin state = (%q, %v), want confirmed email", email, verified)
		}
		var userCount int
		if err := h.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, "new-admin@example.com").Scan(&userCount); err != nil {
			t.Fatal(err)
		}
		if userCount != 0 {
			t.Fatalf("admin confirmation changed matching user rows: %d", userCount)
		}
	})

	t.Run("model-issued reset token is redeemable through the API", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		userID := seedAuthUser(t, h.DB, "rtreset", "rtreset@example.com", "oldpassword1")

		reset, err := (&models.UserPasswordResetModel{Store: storeForDB(h.DB)}).CreateReset(userID)
		if err != nil {
			t.Fatalf("create reset: %v", err)
		}

		var stored string
		if err := h.DB.QueryRow(`SELECT token FROM password_resets WHERE id = ?`, reset.ID).Scan(&stored); err != nil {
			t.Fatalf("read stored token: %v", err)
		}
		if stored == reset.Token {
			t.Fatalf("reset token is stored in plaintext; anyone with read access to users.db could seize any account")
		}

		if err := ResetAPIUserPassword(h.DB, &APIPasswordResetRequest{Token: reset.Token, Password: "brandnewpassword1"}); err != nil {
			t.Fatalf("ResetAPIUserPassword with a model-issued token: %v", err)
		}

		var hash string
		if err := h.DB.QueryRow(`SELECT password FROM users WHERE id = ?`, userID).Scan(&hash); err != nil {
			t.Fatalf("query password hash: %v", err)
		}
		ok, err := util.VerifyPassword("brandnewpassword1", hash)
		if err != nil {
			t.Fatalf("verify new password: %v", err)
		}
		if !ok {
			t.Fatalf("password was not actually changed by the reset")
		}
	})
}

// TestHandleAPIUserInviteValidate covers a valid invite token and the
// generic invalid-token response and public invite metadata shape.
func TestHandleAPIUserInviteValidate(t *testing.T) {
	t.Run("valid invite token returns invite details", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		invite, err := (&models.UserInviteModel{Store: storeForDB(h.DB)}).CreateInvite("inviteduser", "", "user", 7)
		if err != nil {
			t.Fatalf("create invite: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodGet, "/api/v1/server/auth/invite/user/"+invite.Token, nil)
		r = withAuthAPIURLParam(r, "token", invite.Token)
		h.HandleAPIUserInviteValidate(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var payload struct {
			Data UserInviteValidationResponse `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode invite response: %v", err)
		}
		if !payload.Data.Valid || payload.Data.Username != "inviteduser" || payload.Data.ExpiresAt.IsZero() {
			t.Fatalf("invite metadata = %+v", payload.Data)
		}
		if bytes.Contains(w.Body.Bytes(), []byte("email")) || bytes.Contains(w.Body.Bytes(), []byte("role")) {
			t.Fatalf("invite metadata exposed unexpected fields: %s", w.Body.String())
		}
	})

	t.Run("unknown invite token returns 410", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodGet, "/api/v1/server/auth/invite/user/bogus", nil)
		r = withAuthAPIURLParam(r, "token", "bogus")
		h.HandleAPIUserInviteValidate(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestHandleAPIUserInviteComplete covers accepting a valid invite and
// creating the resulting account.
func TestHandleAPIUserInviteComplete(t *testing.T) {
	t.Run("valid invite completion creates an account", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		invite, err := (&models.UserInviteModel{Store: storeForDB(h.DB)}).CreateInvite("completedinviteuser", "", "user", 7)
		if err != nil {
			t.Fatalf("create invite: %v", err)
		}

		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/invite/user/"+invite.Token, map[string]string{
			"email":    "completeinvite@example.com",
			"password": "correcthorse123",
		})
		r = withAuthAPIURLParam(r, "token", invite.Token)
		h.HandleAPIUserInviteComplete(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := h.DB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ? AND email = ?`, "completedinviteuser", "completeinvite@example.com").Scan(&count); err != nil {
			t.Fatalf("count query: %v", err)
		}
		if count != 1 {
			t.Fatalf("expected exactly one account row, got %d", count)
		}
		r, w = newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/invite/user/"+invite.Token, map[string]string{"email": "another@example.com", "password": "correcthorse123"})
		r = withAuthAPIURLParam(r, "token", invite.Token)
		h.HandleAPIUserInviteComplete(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("replay status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("expired/unknown invite token returns an error status", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/invite/user/bogus", map[string]string{
			"email":    "whoever@example.com",
			"password": "correcthorse123",
		})
		r = withAuthAPIURLParam(r, "token", "bogus")
		h.HandleAPIUserInviteComplete(w, r)
		if w.Code < 400 {
			t.Fatalf("status = %d, want a 4xx error", w.Code)
		}
	})
}

func TestHandleAPIServerInviteTokenResponses(t *testing.T) {
	t.Run("valid validation response exposes only validity and expiry", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		admin, err := (&models.AdminModel{Store: storeForDB(h.DB)}).CreateAdminAccount("inviteissuer", "issuer@example.test", "correcthorse123", false)
		if err != nil {
			t.Fatalf("create invite issuer: %v", err)
		}
		invite, err := (&models.AdminInviteModel{Store: storeForDB(h.DB)}).CreateAnonymousInvite(admin.ID, time.Now().UTC().Add(time.Hour), 1)
		if err != nil {
			t.Fatalf("create invite: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodGet, "/api/v1/server/auth/invite/server/"+invite.Token, nil)
		r = withAuthAPIURLParam(r, "token", invite.Token)
		h.HandleAPIServerInviteValidate(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var payload struct {
			Data struct {
				Valid     bool      `json:"valid"`
				ExpiresAt time.Time `json:"expires_at"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode invite response: %v", err)
		}
		if !payload.Data.Valid || payload.Data.ExpiresAt.IsZero() || bytes.Contains(w.Body.Bytes(), []byte("email")) {
			t.Fatalf("unexpected invite response: %s", w.Body.String())
		}
	})

	t.Run("valid completion consumes invite and returns documented fields", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		issuer, err := (&models.AdminModel{Store: storeForDB(h.DB)}).CreateAdminAccount("completionissuer", "issuer2@example.test", "correcthorse123", false)
		if err != nil {
			t.Fatalf("create invite issuer: %v", err)
		}
		invite, err := (&models.AdminInviteModel{Store: storeForDB(h.DB)}).CreateAnonymousInvite(issuer.ID, time.Now().Add(time.Hour), 1)
		if err != nil {
			t.Fatalf("create invite: %v", err)
		}
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/invite/server/"+invite.Token, map[string]string{
			"username": "invitedadmin",
			"email":    "newadmin@example.test",
			"password": "correcthorse123",
		})
		r = withAuthAPIURLParam(r, "token", invite.Token)
		h.HandleAPIServerInviteComplete(w, r)
		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		var payload struct {
			Data struct {
				Admin struct {
					Username string `json:"username"`
					Email    string `json:"email"`
				} `json:"admin"`
				Status string `json:"status"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode completion response: %v", err)
		}
		if payload.Data.Admin.Username != "invitedadmin" || payload.Data.Admin.Email != util.MaskEmail("newadmin@example.test") || payload.Data.Status != "active" {
			t.Fatalf("unexpected completion response: %s", w.Body.String())
		}
		if bytes.Contains(w.Body.Bytes(), []byte(invite.Token)) || bytes.Contains(w.Body.Bytes(), []byte("newadmin@example.test")) {
			t.Fatalf("completion response disclosed a credential or raw email: %s", w.Body.String())
		}
	})

	t.Run("invalid validation token is generic and protected", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodGet, "/api/v1/server/auth/invite/server/invalid-secret", nil)
		r = withAuthAPIURLParam(r, "token", "invalid-secret")
		h.HandleAPIServerInviteValidate(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}
		if got := w.Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("Referrer-Policy = %q, want no-referrer", got)
		}
		if bytes.Contains(w.Body.Bytes(), []byte("invalid-secret")) || bytes.Contains(w.Body.Bytes(), []byte("expired")) {
			t.Fatalf("response disclosed invite token state: %s", w.Body.String())
		}
	})

	t.Run("invalid completion token has generic response", func(t *testing.T) {
		h := newAuthAPITestHandler(t)
		r, w := newAuthAPITestRequest(t, http.MethodPost, "/api/v1/server/auth/invite/server/invalid-secret", map[string]string{
			"username": "newadmin",
			"email":    "newadmin@example.test",
			"password": "correcthorse123",
		})
		r = withAuthAPIURLParam(r, "token", "invalid-secret")
		h.HandleAPIServerInviteComplete(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
		if bytes.Contains(w.Body.Bytes(), []byte("invalid-secret")) || bytes.Contains(w.Body.Bytes(), []byte("expired")) {
			t.Fatalf("response disclosed invite token state: %s", w.Body.String())
		}
	})
}

// TestVerifyAPIUserEmail_ExpiryComparedAsInstant is the regression test for the
// email-verification expiry check. The old implementation filtered in SQL with
// "AND expires_at > ?" bound to a raw time.Time, which the SQLite driver
// serializes as time.Time.String() in the host's LOCAL zone. That compared two
// incompatible text encodings lexicographically, so a live token whose stored
// text reads as past was rejected and an expired token whose stored text reads
// as future was accepted. Expiry is now decided in Go by dbtime.IsAfter, which
// also fails closed on a stored value it cannot parse. Every zone-skewed case
// below fails against the old SQL-side comparison on any host timezone.
func TestVerifyAPIUserEmail_ExpiryComparedAsInstant(t *testing.T) {
	now := time.Now()

	cases := []struct {
		name      string
		token     string
		expiresAt string
		wantOK    bool
	}{
		{
			name:      "live token in canonical UTC text verifies",
			token:     "verify-live-utc",
			expiresAt: dbtime.FormatSQLTimestamp(now.Add(time.Hour)),
			wantOK:    true,
		},
		{
			name:      "expired token in canonical UTC text is rejected",
			token:     "verify-expired-utc",
			expiresAt: dbtime.FormatSQLTimestamp(now.Add(-time.Hour)),
			wantOK:    false,
		},
		{
			name:      "live token whose zone-skewed text reads as past still verifies",
			token:     "verify-live-west",
			expiresAt: now.Add(time.Hour).In(handlerZoneWest).Format(handlerLocalLayout),
			wantOK:    true,
		},
		{
			name:      "expired token whose zone-skewed text reads as future is rejected",
			token:     "verify-expired-east",
			expiresAt: now.Add(-time.Hour).In(handlerZoneEast).Format(handlerLocalLayout),
			wantOK:    false,
		},
		{
			name:      "unparseable stored expiry fails closed",
			token:     "verify-unparseable",
			expiresAt: "not-a-timestamp",
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newAuthAPITestHandler(t)
			userID := seedAuthUser(t, h.DB, "verifyzone", "verifyzone@example.com", "correcthorse123")
			if _, err := h.DB.Exec(`UPDATE users SET verified = 0 WHERE id = ?`, userID); err != nil {
				t.Fatalf("reset verified flag: %v", err)
			}
			// Store only the token hash, matching the production writer.
			if _, err := h.DB.Exec(`
				INSERT INTO email_verifications (user_id, email, token_hash, token, expires_at)
				VALUES (?, ?, ?, ?, ?)
			`, userID, "verifyzone@example.com", models.HashAPIToken(tc.token), models.HashAPIToken(tc.token), tc.expiresAt); err != nil {
				t.Fatalf("seed verification row: %v", err)
			}

			err := VerifyAPIUserEmail(h.DB, &APIVerifyEmailRequest{Token: tc.token})
			if tc.wantOK && err != nil {
				t.Fatalf("VerifyAPIUserEmail = %v, want success for stored expiry %q", err, tc.expiresAt)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("VerifyAPIUserEmail accepted stored expiry %q, want rejection", tc.expiresAt)
			}

			var verified bool
			if err := h.DB.QueryRow(`SELECT verified FROM users WHERE id = ?`, userID).Scan(&verified); err != nil {
				t.Fatalf("query verified flag: %v", err)
			}
			if verified != tc.wantOK {
				t.Fatalf("email_verified = %v, want %v for stored expiry %q", verified, tc.wantOK, tc.expiresAt)
			}
		})
	}
}

// TestResetAPIUserPassword_ExpiryComparedAsInstant is the regression test for
// the password-reset expiry check, which carried the same SQL-side
// "expires_at > ?" comparison against a locally-serialized time.Time as
// VerifyAPIUserEmail above. Accepting an expired reset token is the more severe
// half of that defect, so each case additionally asserts whether the stored
// password hash was allowed to change.
func TestResetAPIUserPassword_ExpiryComparedAsInstant(t *testing.T) {
	now := time.Now()

	cases := []struct {
		name      string
		token     string
		expiresAt string
		wantOK    bool
	}{
		{
			name:      "live token in canonical UTC text resets",
			token:     "reset-live-utc",
			expiresAt: dbtime.FormatSQLTimestamp(now.Add(time.Hour)),
			wantOK:    true,
		},
		{
			name:      "expired token in canonical UTC text is rejected",
			token:     "reset-expired-utc",
			expiresAt: dbtime.FormatSQLTimestamp(now.Add(-time.Hour)),
			wantOK:    false,
		},
		{
			name:      "live token whose zone-skewed text reads as past still resets",
			token:     "reset-live-west",
			expiresAt: now.Add(time.Hour).In(handlerZoneWest).Format(handlerLocalLayout),
			wantOK:    true,
		},
		{
			name:      "expired token whose zone-skewed text reads as future is rejected",
			token:     "reset-expired-east",
			expiresAt: now.Add(-time.Hour).In(handlerZoneEast).Format(handlerLocalLayout),
			wantOK:    false,
		},
		{
			name:      "unparseable stored expiry fails closed",
			token:     "reset-unparseable",
			expiresAt: "not-a-timestamp",
			wantOK:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newAuthAPITestHandler(t)
			userID := seedAuthUser(t, h.DB, "resetzone", "resetzone@example.com", "oldpassword1")
			var originalHash string
			if err := h.DB.QueryRow(`SELECT password FROM users WHERE id = ?`, userID).Scan(&originalHash); err != nil {
				t.Fatalf("read original hash: %v", err)
			}
			// ResetAPIUserPassword looks the row up by models.HashAPIToken(token),
			// the same way RequestAPIUserPasswordReset stores it (PART 11 forbids
			// keeping a usable token at rest) - seeding the raw token here would
			// never match and every case would fail closed.
			if _, err := h.DB.Exec(`
				INSERT INTO password_resets (user_id, token, expires_at)
				VALUES (?, ?, ?)
			`, userID, models.HashAPIToken(tc.token), tc.expiresAt); err != nil {
				t.Fatalf("seed reset row: %v", err)
			}

			err := ResetAPIUserPassword(h.DB, &APIPasswordResetRequest{
				Token:    tc.token,
				Password: "brandnewpassword1",
			})
			if tc.wantOK && err != nil {
				t.Fatalf("ResetAPIUserPassword = %v, want success for stored expiry %q", err, tc.expiresAt)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("ResetAPIUserPassword accepted stored expiry %q, want rejection", tc.expiresAt)
			}

			var currentHash string
			if err := h.DB.QueryRow(`SELECT password FROM users WHERE id = ?`, userID).Scan(&currentHash); err != nil {
				t.Fatalf("read current hash: %v", err)
			}
			changed := currentHash != originalHash
			if changed != tc.wantOK {
				t.Fatalf("password hash changed = %v, want %v for stored expiry %q", changed, tc.wantOK, tc.expiresAt)
			}
		})
	}
}
