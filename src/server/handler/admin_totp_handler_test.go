package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAdminTOTPHandlerSecurityPageAndRejectedActions(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	testConfig := config.DefaultAppConfig()
	testConfig.Server.PublicOrigin = ""
	config.SetGlobalConfig(testConfig)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	_, _, usersDB := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("totp-page-admin", "totp-page@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	h := NewAdminTOTPHandler(storeForDB(usersDB))

	statusRequest, statusResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/profile/security/totp")
	statusRequest = withAdminID(statusRequest, int(admin.ID))
	h.Status(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"enabled": false`) {
		t.Fatalf("status response=%d %s", statusResponse.Code, statusResponse.Body.String())
	}

	previousRenderer := middleware.RenderHTML
	var page string
	var pageData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, code int, name string, data map[string]interface{}) {
		page = name
		pageData = data
		w.WriteHeader(code)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	pageRequest, pageResponse := newTestContext(http.MethodGet, "/server/administration/profile/security")
	t.Setenv("DOMAIN", "127.0.0.1")
	pageRequest.Host = "127.0.0.1"
	pageRequest = withAdminID(pageRequest, int(admin.ID))
	h.ShowSecurityPage(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || page != "admin/admin_totp.tmpl" {
		t.Fatalf("security page status=%d template=%q", pageResponse.Code, page)
	}
	if pageData["passkeys_hostname_required"] != true {
		t.Errorf("admin security page hostname guidance = %v, want true for IP URL", pageData["passkeys_hostname_required"])
	}

	setupRequest, setupResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/setup/totp", map[string]string{"current_password": "wrong-password"})
	setupRequest = withAdminID(setupRequest, int(admin.ID))
	h.SetupTOTP(setupResponse, setupRequest)
	if setupResponse.Code != http.StatusUnauthorized {
		t.Errorf("wrong-password setup status=%d body=%s", setupResponse.Code, setupResponse.Body.String())
	}

	verifyRequest, verifyResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/setup/totp/verify", map[string]string{"code": "000000"})
	verifyRequest = withAdminID(verifyRequest, int(admin.ID))
	h.VerifyTOTP(verifyResponse, verifyRequest)
	if verifyResponse.Code != http.StatusUnauthorized {
		t.Errorf("invalid verification status=%d body=%s", verifyResponse.Code, verifyResponse.Body.String())
	}

	ackRequest, ackResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/setup/totp/recovery-keys/ack", map[string]interface{}{"acknowledgement_id": "invalid", "acknowledged": false})
	ackRequest = withAdminID(ackRequest, int(admin.ID))
	h.AcknowledgeRecoveryKeys(ackResponse, ackRequest)
	if ackResponse.Code != http.StatusBadRequest {
		t.Errorf("unacknowledged recovery keys status=%d body=%s", ackResponse.Code, ackResponse.Body.String())
	}

	regenerateRequest, regenerateResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/profile/security/totp/recovery-keys", map[string]string{"code": "000000"})
	regenerateRequest = regenerateRequest.WithContext(reqctx.SetValue(regenerateRequest.Context(), "lang", "es"))
	regenerateRequest = withAdminID(regenerateRequest, int(admin.ID))
	h.RegenerateRecoveryKeys(regenerateResponse, regenerateRequest)
	if regenerateResponse.Code != http.StatusUnauthorized {
		t.Errorf("invalid regeneration code status=%d body=%s", regenerateResponse.Code, regenerateResponse.Body.String())
	}
	var regenerateError ErrorResponse
	if err := json.Unmarshal(regenerateResponse.Body.Bytes(), &regenerateError); err != nil {
		t.Fatalf("decode regeneration error: %v", err)
	}
	if regenerateError.OK || regenerateError.Error != ErrUnauthorized {
		t.Errorf("regeneration error envelope = %+v, want canonical unauthorized error", regenerateError)
	}
	if regenerateError.Message != Translate(regenerateRequest, "errors.server.reauthentication_required") {
		t.Errorf("regeneration error = %q, want translated message", regenerateError.Message)
	}

	disableRequest, disableResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/profile/security/totp/disable", map[string]string{"current_password": "wrong-password", "totp_code": "000000"})
	disableRequest = withAdminID(disableRequest, int(admin.ID))
	h.DisableTOTP(disableResponse, disableRequest)
	if disableResponse.Code != http.StatusUnauthorized {
		t.Errorf("invalid disable code status=%d body=%s", disableResponse.Code, disableResponse.Body.String())
	}

	for name, body := range map[string]map[string]string{
		"missing factor": {"current_password": "fixture-password"},
		"two factors":    {"current_password": "fixture-password", "totp_code": "000000", "recovery_key": "unused"},
	} {
		req, response := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/profile/security/totp/disable", body)
		req = withAdminID(req, int(admin.ID))
		h.DisableTOTP(response, req)
		if response.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s status=%d body=%s, want %d", name, response.Code, response.Body.String(), http.StatusUnprocessableEntity)
		}
	}
}
