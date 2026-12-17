package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func operatorTokenFixture(t *testing.T, token string) {
	t.Helper()
	withTestGlobalConfig(t)
	config.GetGlobalConfig().Server.Token = token
	middleware.SetOperatorToken(token)
	t.Cleanup(func() { middleware.SetOperatorToken("") })
}

func operatorTokenFormRequest(t *testing.T, fields url.Values) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/server/administration/security/token/regenerate", strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	return r, w
}

func TestRegenerateOperatorTokenReplacesTheValueForPasswordSession(t *testing.T) {
	newAdminsTestHandler(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(data["NewOperatorToken"].(string)))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	admin := newAdminsTestAdmin(t, "operatortokenadmin", "password123")
	const oldToken = "adm_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	operatorTokenFixture(t, oldToken)
	h := NewAdminOperatorTokenHandler()

	r, w := operatorTokenFormRequest(t, url.Values{"current_password": {"password123"}})
	r = withAdminID(r, int(admin.ID))
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_auth_method", "local"))
	h.RegenerateOperatorToken(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", w.Code, w.Body.String())
	}
	fresh := config.GetGlobalConfig().Server.Token
	if !middleware.IsOperatorTokenFormat(fresh) || fresh == oldToken {
		t.Fatalf("a new token in the adm_ format must be saved, got %q", fresh)
	}
	if !strings.Contains(w.Body.String(), fresh) {
		t.Error("the new value must be shown once in the HTML response")
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("the response carrying the token must not be cached, got %q", w.Header().Get("Cache-Control"))
	}
	if middleware.IsOperatorToken(oldToken) || !middleware.IsOperatorToken(fresh) {
		t.Error("the previous value must stop working at once and the new one must work")
	}
}

func TestRegenerateOperatorTokenRejectsInvalidPassword(t *testing.T) {
	newAdminsTestHandler(t)
	admin := newAdminsTestAdmin(t, "operatortokenadmin2", "password123")
	const keepToken = "adm_bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	operatorTokenFixture(t, keepToken)
	h := NewAdminOperatorTokenHandler()

	r, w := operatorTokenFormRequest(t, url.Values{"current_password": {"wrong-password"}})
	r = withAdminID(r, int(admin.ID))
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_auth_method", "local"))
	h.RegenerateOperatorToken(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
	}
	if config.GetGlobalConfig().Server.Token != keepToken || !middleware.IsOperatorToken(keepToken) {
		t.Error("a wrong password must leave the token unchanged")
	}
}

func TestRegenerateOperatorTokenRequiresSessionSpecificProof(t *testing.T) {
	newAdminsTestHandler(t)
	operatorTokenFixture(t, "adm_cccccccccccccccccccccccccccccccc")
	h := NewAdminOperatorTokenHandler()
	r, w := operatorTokenFormRequest(t, url.Values{"current_password": {"x"}})
	h.RegenerateOperatorToken(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", w.Code)
	}
}

func TestRegenerateOperatorTokenRequiresPasskeyProofForPasskeyOnlyAdmin(t *testing.T) {
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, usersDB, usersDB)
	admin, err := (&models.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("operator-passkey-admin", "operator-passkey@example.test", "password123", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	credential := &webauthn.Credential{ID: []byte("operator-passkey-credential"), PublicKey: []byte{1}}
	if _, err := (&models.AdminPasskeyModel{Store: storeForDB(usersDB)}).CreateAdminPasskeyForRPID(admin.ID, "Admin key", "example.com", credential); err != nil {
		t.Fatalf("create admin passkey: %v", err)
	}
	const keepToken = "adm_eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	operatorTokenFixture(t, keepToken)
	h := NewAdminOperatorTokenHandler()
	for name, fields := range map[string]url.Values{
		"missing assertion": {"server_token": {keepToken}},
		"invalid assertion": {"server_token": {keepToken}, "challenge_id": {"unknown"}, "credential": {"not-a-webauthn-assertion"}},
	} {
		t.Run(name, func(t *testing.T) {
			r, w := operatorTokenFormRequest(t, fields)
			r = withAdminID(r, int(admin.ID))
			r = r.WithContext(reqctx.SetValue(r.Context(), "admin_auth_method", "server_token"))
			h.RegenerateOperatorToken(w, r)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
			}
			if config.GetGlobalConfig().Server.Token != keepToken || !middleware.IsOperatorToken(keepToken) {
				t.Error("an invalid passkey assertion must leave the operator token unchanged")
			}
		})
	}
}

func TestRegenerateOperatorTokenDoesNotAcceptJSONAPI(t *testing.T) {
	operatorTokenFixture(t, "adm_dddddddddddddddddddddddddddddddd")
	h := NewAdminOperatorTokenHandler()
	r, w := newAdminsJSONRequest(t, http.MethodPost, "/api/v1/server/administration/security/operator-token", map[string]string{"current_password": "x"})
	h.RegenerateOperatorToken(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", w.Code)
	}
}
