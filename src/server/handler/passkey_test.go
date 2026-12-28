package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/webauthn"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

// newPasskeyHandlerTestSetup wires a PasskeyHandler against a fresh
// in-memory users.db, with the global dual-DB set so package-level model
// calls (UserModel.GetByID, etc.) resolve against the same DB instead of
// nil-panicking.
func newPasskeyHandlerTestSetup(t *testing.T) (*PasskeyHandler, *models.User) {
	t.Helper()
	t.Setenv("DOMAIN", "example.com")
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.FQDN = "example.com"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, usersDB, usersDB)
	user := newPasskeyTestUser(t, usersDB, "pkhandleruser", "password123")
	return NewPasskeyHandler(storeForDB(usersDB)), user
}

// withPasskeyHost sets a valid Host on the test request so buildWebAuthn
// can derive an RPID from it.
func withPasskeyHost(r *http.Request) *http.Request {
	r.Host = "example.com"
	return r
}

// withPasskeyUser attaches an authenticated user to the request context,
// the same key middleware.AuthMiddleware sets on a real request.
func withPasskeyUser(r *http.Request, user *models.User) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), middleware.UserContextKey, user))
}

// withPasskeyURLParam attaches a chi route param to the request context.
func withPasskeyURLParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// newPasskeyTestRequest builds a plain GET request/recorder pair.
func newPasskeyTestRequest(target string) (*http.Request, *httptest.ResponseRecorder) {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	w := httptest.NewRecorder()
	return r, w
}

// newPasskeyTestJSONRequest builds a request/recorder pair with a JSON
// (or raw string/[]byte passthrough) body, mirroring the shared
// newTestContextJSON test helper's body-encoding behavior.
func newPasskeyTestJSONRequest(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()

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
		raw, err = json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}

	r := httptest.NewRequest(method, target, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	return r, w
}

func TestPasskeyHandlerListPasskeys(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestRequest("/api/v1/users/security/passkeys")

		h.ListPasskeys(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
		}
	})

	t.Run("authenticated with no passkeys returns empty list", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestRequest("/api/v1/users/security/passkeys")
		r = withPasskeyUser(r, user)

		h.ListPasskeys(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"passkeys": []`) {
			t.Errorf("expected empty passkeys array, got: %s", w.Body.String())
		}
	})
}

func TestPasskeyHandlerUserRegistrationContract(t *testing.T) {
	t.Run("start returns a five-minute challenge handle", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/users/security/passkeys/registration/start", map[string]string{"current_password": "password123"})
		r = withPasskeyUser(r, user)
		r = withPasskeyHost(r)
		h.StartPasskeyRegistration(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		payload := decodeAuthResponseData(t, w.Body.Bytes())
		if payload["challenge_id"] == "" || payload["options"] == nil {
			t.Fatalf("start response is missing challenge ID or options: %s", w.Body.String())
		}
		if len(w.Result().Cookies()) == 0 || w.Result().Cookies()[0].MaxAge != int(passkeyChallengeTTL.Seconds()) {
			t.Fatalf("challenge cookie does not match the five-minute challenge lifetime: %#v", w.Result().Cookies())
		}
	})

	t.Run("complete requires challenge ID and credential", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/users/security/passkeys/registration/complete", map[string]interface{}{"name": "Key"})
		r = withPasskeyUser(r, user)
		h.CompletePasskeyRegistration(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})

	t.Run("acknowledgement activates only its pending credential", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		passkeyModel := &models.UserPasskeyModel{Store: h.DB}
		_, _, acknowledgementID, err := passkeyModel.CreatePendingUserPasskeyForRPID(user.ID, "Pending key", "example.com", &webauthn.Credential{ID: []byte("pending-credential"), PublicKey: []byte{1}})
		if err != nil {
			t.Fatalf("create pending passkey: %v", err)
		}
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/users/security/recovery-keys/ack", map[string]interface{}{"acknowledgement_id": acknowledgementID, "acknowledged": true})
		r = withPasskeyUser(r, user)
		h.AcknowledgeRecoveryKeys(w, r)
		payload := decodeAuthResponseData(t, w.Body.Bytes())
		if w.Code != http.StatusOK || payload["status"] != "active" {
			t.Fatalf("status/body = %d/%s, want active acknowledgement", w.Code, w.Body.String())
		}
		if has, err := passkeyModel.HasPasskeys(user.ID); err != nil || !has {
			t.Fatalf("HasPasskeys() = %v, %v after acknowledgement; want true", has, err)
		}
	})
}

func TestPasskeyHandlerDeletePasskey(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestRequest("/api/v1/users/security/passkeys/1")
		r = withPasskeyURLParam(r, "passkey_id", "1")

		h.DeletePasskey(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid passkey id returns 400", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodDelete, "/api/v1/users/security/passkeys/abc", map[string]string{"current_password": "password123"})
		r = withPasskeyUser(r, user)
		r = withPasskeyURLParam(r, "passkey_id", "abc")

		h.DeletePasskey(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})

	t.Run("unknown passkey returns 404", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		unknownID := "11111111-1111-4111-8111-111111111111"
		r, w := newPasskeyTestJSONRequest(t, http.MethodDelete, "/api/v1/users/security/passkeys/"+unknownID, map[string]string{"current_password": "password123"})
		r = withPasskeyUser(r, user)
		r = withPasskeyURLParam(r, "passkey_id", unknownID)

		h.DeletePasskey(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404: %s", w.Code, w.Body.String())
		}
	})

	t.Run("wrong current password returns 401", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodDelete, "/api/v1/users/security/passkeys/999", map[string]string{"current_password": "wrong"})
		r = withPasskeyUser(r, user)
		r = withPasskeyURLParam(r, "passkey_id", "999")

		h.DeletePasskey(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
		}
	})

	t.Run("valid current password deletes only the caller's passkey and returns 204", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		passkey, err := (&models.UserPasskeyModel{Store: h.DB}).CreateUserPasskeyForRPID(user.ID, "test key", "example.com", &webauthn.Credential{ID: []byte("credential-1"), PublicKey: []byte{1}})
		if err != nil {
			t.Fatalf("create passkey: %v", err)
		}
		r, w := newPasskeyTestJSONRequest(t, http.MethodDelete, "/api/v1/users/security/passkeys/1", map[string]string{"current_password": "password123"})
		r = withPasskeyUser(r, user)
		r = withPasskeyURLParam(r, "passkey_id", passkey.ID)

		h.DeletePasskey(w, r)

		if w.Code != http.StatusNoContent || w.Body.Len() != 0 {
			t.Fatalf("status/body = %d/%q, want 204/empty", w.Code, w.Body.String())
		}
		count, err := (&models.UserPasskeyModel{Store: h.DB}).CountByUserID(user.ID)
		if err != nil || count != 0 {
			t.Fatalf("passkey count = %d, err=%v; want 0", count, err)
		}
	})
}

func TestPasskeyHandlerBeginPasskeyChallenge(t *testing.T) {
	t.Run("malformed body returns 400", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/challenge", "not json")
		r = withPasskeyHost(r)

		h.BeginPasskeyChallenge(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no session token performs discoverable login", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/challenge", map[string]interface{}{})
		r = withPasskeyHost(r)

		h.BeginPasskeyChallenge(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"options"`) {
			t.Errorf("expected options in response, got: %s", w.Body.String())
		}
	})

	t.Run("unknown session token returns 401", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/challenge", map[string]interface{}{
			"partial_token": "no-such-session",
		})
		r = withPasskeyHost(r)

		h.BeginPasskeyChallenge(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
		}
	})

	t.Run("user with no passkeys returns 400", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		pending, err := (&models.PartialSessionModel{Store: h.DB}).Create(models.OwnerTypeUser, user.ID, 5*time.Minute, "local")
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}

		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/challenge", map[string]interface{}{
			"partial_token": pending.Token,
		})
		r = withPasskeyHost(r)

		h.BeginPasskeyChallenge(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})
}

func TestPasskeyLookupResolvesAdminCredentialOwner(t *testing.T) {
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, usersDB, usersDB)
	admin, err := (&models.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("passkey-lookup-admin", "passkey-lookup@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	credential := &webauthn.Credential{ID: []byte("admin-credential"), PublicKey: []byte{1}}
	if _, err := (&models.AdminPasskeyModel{Store: storeForDB(usersDB)}).CreateAdminPasskeyForRPID(admin.ID, "Admin key", "example.com", credential); err != nil {
		t.Fatalf("create admin passkey: %v", err)
	}

	resolved, err := NewPasskeyHandler(storeForDB(usersDB)).passkeyLookupForRP(credential.ID, "example.com")
	if err != nil {
		t.Fatalf("passkeyLookupForRP() error = %v", err)
	}
	owner, ok := resolved.(*adminPasskeyUser)
	if !ok || owner.admin.ID != admin.ID {
		t.Fatalf("passkeyLookupForRP() owner = %#v, want admin %d", resolved, admin.ID)
	}
}

func TestPasskeyHandlerVerifyPasskey(t *testing.T) {
	t.Run("empty body returns 400", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/verify", nil)

		h.VerifyPasskey(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})

	t.Run("no ceremony cookie returns 400", func(t *testing.T) {
		h, _ := newPasskeyHandlerTestSetup(t)
		r, w := newPasskeyTestJSONRequest(t, http.MethodPost, "/api/v1/server/auth/passkey/verify", map[string]interface{}{})

		h.VerifyPasskey(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
		}
	})
}

func TestCompletePasskeyTwoFactorSessionPersistsSAMLMappingAndRollsBack(t *testing.T) {
	t.Run("mapping failure revokes new session and preserves pending session", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		pending, err := createPendingTwoFactorSession(h.DB, user.ID, "saml:test")
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}
		pending.Data["saml_provider"] = "test"
		pending.Data["saml_external_id"] = "subject-1"
		if err := (&models.SessionModel{Store: h.DB}).UpdateData(pending.ID, pending.Data); err != nil {
			t.Fatalf("persist pending metadata: %v", err)
		}

		response, err := completePasskeyTwoFactorSession(h.DB, pending, user, "192.0.2.20", func(*database.Store, *models.Session, string) error {
			return errors.New("mapping unavailable")
		})
		if err == nil || response != nil {
			t.Fatalf("completePasskeyTwoFactorSession() = (%#v, %v), want mapping failure", response, err)
		}
		var sessionCount int
		if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM user_sessions WHERE user_id=?`, user.ID).Scan(&sessionCount); err != nil {
			t.Fatalf("count sessions: %v", err)
		}
		if sessionCount != 1 {
			t.Fatalf("user session count = %d, want only the pending session", sessionCount)
		}
		if _, err := (&models.SessionModel{Store: h.DB}).GetByID(pending.ID); err != nil {
			t.Fatalf("pending session was consumed after mapping failure: %v", err)
		}
	})

	t.Run("successful mapping consumes pending session", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		pending, err := createPendingTwoFactorSession(h.DB, user.ID, "saml:test")
		if err != nil {
			t.Fatalf("create pending session: %v", err)
		}
		pending.Data["saml_provider"] = "test"
		pending.Data["saml_external_id"] = "subject-2"
		if err := (&models.SessionModel{Store: h.DB}).UpdateData(pending.ID, pending.Data); err != nil {
			t.Fatalf("persist pending metadata: %v", err)
		}

		response, err := completePasskeyTwoFactorSession(h.DB, pending, user, "192.0.2.20", attachSAMLMappingAfterTwoFactor)
		if err != nil {
			t.Fatalf("completePasskeyTwoFactorSession() error = %v", err)
		}
		if response == nil || response.Token == "" {
			t.Fatalf("completePasskeyTwoFactorSession() = %#v, want full session token", response)
		}
		var mappingCount int
		if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM user_saml_sessions WHERE provider_name=? AND external_id=?`, "test", "subject-2").Scan(&mappingCount); err != nil {
			t.Fatalf("count SAML mappings: %v", err)
		}
		if mappingCount != 1 {
			t.Fatalf("SAML mapping count = %d, want 1", mappingCount)
		}
		if _, err := (&models.SessionModel{Store: h.DB}).GetByID(pending.ID); err == nil {
			t.Fatal("pending session remains after successful completion")
		}
	})
}

func TestPasskeyLoginCredentialMatchesTransport(t *testing.T) {
	t.Run("API login issues a named 24-hour Bearer token", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		response, err := createPasskeyUserLoginResponse(h.DB, user, false, "192.0.2.1")
		if err != nil {
			t.Fatalf("create API passkey login response: %v", err)
		}
		token, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(response.Token)
		if err != nil {
			t.Fatalf("API passkey login token is invalid: %v", err)
		}
		if token.OwnerType != models.OwnerTypeUser || token.OwnerID != user.ID || token.Name != "login" || token.ExpiresAt == nil {
			t.Fatalf("API passkey login token = %+v, want expiring user login token", token)
		}
		if time.Until(*token.ExpiresAt) > 24*time.Hour || time.Until(*token.ExpiresAt) < 23*time.Hour {
			t.Fatalf("API passkey login expiry = %v, want approximately 24 hours", token.ExpiresAt)
		}
		if _, err := (&models.SessionModel{Store: h.DB}).GetByID(response.Token); err == nil {
			t.Fatal("API passkey login returned a session credential instead of a Bearer token")
		}
	})

	t.Run("browser login issues a user session", func(t *testing.T) {
		h, user := newPasskeyHandlerTestSetup(t)
		response, err := createPasskeyUserLoginResponse(h.DB, user, true, "192.0.2.1")
		if err != nil {
			t.Fatalf("create browser passkey login response: %v", err)
		}
		if _, err := (&models.SessionModel{Store: h.DB}).GetByID(response.Token); err != nil {
			t.Fatalf("browser passkey login session is invalid: %v", err)
		}
		if _, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(response.Token); err == nil {
			t.Fatal("browser passkey login returned a Bearer token instead of a session credential")
		}
	})
}

func TestPasskeyVerifyAPIResponsePlacesBearerAtDataToken(t *testing.T) {
	response := &AuthLoginResponse{Token: "usr_test_login_token"}
	w := httptest.NewRecorder()
	writeJSON(w, http.StatusOK, response)
	var envelope struct {
		Data struct {
			Token  string          `json:"token"`
			Result json.RawMessage `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode API passkey response: %v", err)
	}
	if envelope.Data.Token != response.Token || len(envelope.Data.Result) != 0 {
		t.Fatalf("API passkey response data = %s, want token at data.token", w.Body.String())
	}
	if len(w.Result().Cookies()) != 0 {
		t.Fatalf("API passkey response set cookies: %v", w.Result().Cookies())
	}
}

func TestCompletePasskeyTwoFactorAPILoginIssuesBearerTokenAndConsumesPartialSession(t *testing.T) {
	h, user := newPasskeyHandlerTestSetup(t)
	partial, err := (&models.PartialSessionModel{Store: h.DB}).Create(models.OwnerTypeUser, user.ID, 5*time.Minute, "local")
	if err != nil {
		t.Fatalf("create partial session: %v", err)
	}
	pending := &models.Session{
		ID:     partial.Token,
		UserID: int(user.ID),
		Data:   map[string]interface{}{"partial_session": true},
	}
	response, err := completePasskeyTwoFactorAPILogin(h.DB, pending, user, "192.0.2.1")
	if err != nil {
		t.Fatalf("complete API passkey second factor: %v", err)
	}
	token, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(response.Token)
	if err != nil {
		t.Fatalf("API passkey second-factor token is invalid: %v", err)
	}
	if token.OwnerType != models.OwnerTypeUser || token.OwnerID != user.ID || token.Name != "login" || token.ExpiresAt == nil {
		t.Fatalf("API passkey second-factor token = %+v, want expiring user login token", token)
	}
	if _, err := (&models.PartialSessionModel{Store: h.DB}).Get(partial.Token); err == nil {
		t.Fatal("successful API passkey completion left the partial session reusable")
	}
	if _, err := (&models.SessionModel{Store: h.DB}).GetByID(partial.Token); err == nil {
		t.Fatal("successful API passkey completion created a browser session")
	}
}

func TestCompleteAdminPasskeySecondFactorIssuesBearerTokenAndConsumesPartialSession(t *testing.T) {
	h, _ := newPasskeyHandlerTestSetup(t)
	admin, err := (&models.AdminModel{Store: h.DB}).CreateAdminAccount("passkey-mfa-admin", "passkey-mfa-admin@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	partial, err := (&models.PartialSessionModel{Store: h.DB}).Create(models.OwnerTypeAdmin, admin.ID, 5*time.Minute, "local")
	if err != nil {
		t.Fatalf("create partial session: %v", err)
	}

	response, err := completePasskeyTwoFactorAdminAPILogin(h.DB, partial, admin, "192.0.2.10")
	if err != nil {
		t.Fatalf("complete admin API passkey second factor: %v", err)
	}
	token, err := (&models.TokenModelV2{Store: h.DB}).ValidateToken(response.Token)
	if err != nil {
		t.Fatalf("admin passkey second-factor token is invalid: %v", err)
	}
	if token.OwnerType != models.OwnerTypeAdmin || token.OwnerID != admin.ID || token.Name != "login" || token.ExpiresAt == nil {
		t.Fatalf("admin passkey second-factor token = %+v, want expiring admin login token", token)
	}
	if time.Until(*token.ExpiresAt) > 24*time.Hour || time.Until(*token.ExpiresAt) < 23*time.Hour {
		t.Fatalf("admin passkey second-factor expiry = %v, want approximately 24 hours", token.ExpiresAt)
	}
	if _, err := (&models.PartialSessionModel{Store: h.DB}).Get(partial.Token); err == nil {
		t.Fatal("successful admin passkey completion left the partial session reusable")
	}
	if _, err := (&models.SessionModel{Store: h.DB}).GetByID(partial.Token); err == nil {
		t.Fatal("API admin passkey completion created a browser session")
	}
}

func TestPasskeyUserHandleIsStableAndRPScoped(t *testing.T) {
	usersDB := newTestUsersDB(t)
	store := storeForDB(usersDB)
	first, err := models.EnsureWebAuthnUserHandle(store, models.OwnerTypeUser, 42, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	reused, err := models.EnsureWebAuthnUserHandle(store, models.OwnerTypeUser, 42, "example.com")
	if err != nil {
		t.Fatal(err)
	}
	otherRP, err := models.EnsureWebAuthnUserHandle(store, models.OwnerTypeUser, 42, "other.example")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, reused) {
		t.Fatal("handle changed for the same account and RP ID")
	}
	if bytes.Equal(first, otherRP) {
		t.Fatal("different RP IDs shared a user handle")
	}
}

func TestPasskeyUserWebAuthnAccessors(t *testing.T) {
	user := &models.User{ID: 7, Username: "waid", Email: "waid@example.com"}
	pu := &passkeyUser{user: user, userHandle: []byte("opaque-test-user-handle")}

	if string(pu.WebAuthnID()) != "opaque-test-user-handle" {
		t.Errorf("WebAuthnID() = %q, want stored opaque handle", string(pu.WebAuthnID()))
	}
	if pu.WebAuthnName() != "waid" {
		t.Errorf("WebAuthnName() = %q, want %q", pu.WebAuthnName(), "waid")
	}
	if pu.WebAuthnDisplayName() != "waid" {
		t.Errorf("WebAuthnDisplayName() = %q, want %q", pu.WebAuthnDisplayName(), "waid")
	}
	if creds := pu.WebAuthnCredentials(); creds != nil {
		t.Errorf("WebAuthnCredentials() = %v, want nil for zero-value passkeyUser", creds)
	}
}
