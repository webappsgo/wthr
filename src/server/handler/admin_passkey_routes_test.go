package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func TestAdminPasskeySecurityStatusRejectsAnonymousRequest(t *testing.T) {
	h := &AdminPasskeyHandler{}
	w := httptest.NewRecorder()
	h.SecurityStatus(w, httptest.NewRequest(http.MethodGet, "/server/administration/profile/security/passkeys/status", nil))
	var body struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode anonymous response: %v", err)
	}
	if w.Code != http.StatusUnauthorized || body.OK {
		t.Fatalf("security status = %d %q, want anonymous denial", w.Code, w.Body.String())
	}
}

func TestAdminPasskeySetupRenameAndDeleteWebRoutes(t *testing.T) {
	_, serverDB, usersDB := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("passkey-web-admin", "passkey-web@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	passkeys := &model.AdminPasskeyModel{Store: storeForDB(usersDB)}
	passkey, err := passkeys.CreateAdminPasskeyForRPID(admin.ID, "Original key", "example.com", &webauthn.Credential{ID: []byte("web-passkey-credential"), PublicKey: []byte{1}})
	if err != nil {
		t.Fatalf("create passkey: %v", err)
	}
	handler := &AdminPasskeyHandler{DB: storeForDB(usersDB), AuditDB: storeForDB(serverDB)}

	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	pageRequest := httptest.NewRequest(http.MethodGet, "/server/administration/profile/security/passkeys", nil)
	pageRequest = withAdminID(pageRequest, int(admin.ID))
	pageResponse := httptest.NewRecorder()
	handler.ShowSetupPage(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || renderedTemplate != "admin/admin_passkey_setup.tmpl" {
		t.Fatalf("passkey setup page = %d %q", pageResponse.Code, renderedTemplate)
	}

	apiRequest, apiResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/profile/security/passkeys/"+passkey.ID, map[string]string{"name": "Renamed API key"})
	apiRequest = withAdminID(apiRequest, int(admin.ID))
	apiRequest = setURLParam(apiRequest, "id", passkey.ID)
	handler.RenamePasskey(apiResponse, apiRequest)
	if apiResponse.Code != http.StatusOK {
		t.Fatalf("API rename = %d %s", apiResponse.Code, apiResponse.Body.String())
	}
	stored, err := passkeys.FindByPublicID(admin.ID, passkey.ID)
	if err != nil || stored.Name != "Renamed API key" {
		t.Fatalf("renamed passkey = %+v, err=%v", stored, err)
	}

	form := adminFormRequest("/server/administration/"+admin.Username+"/profile/security/passkeys/"+passkey.ID+"/rename", url.Values{"name": {"Renamed web key"}})
	form = withAdminID(form, int(admin.ID))
	form = setURLParam(form, "id", passkey.ID)
	formResponse := httptest.NewRecorder()
	handler.RenamePasskeyWeb(formResponse, form)
	if formResponse.Code != http.StatusSeeOther {
		t.Fatalf("web rename = %d %s", formResponse.Code, formResponse.Body.String())
	}
	stored, err = passkeys.FindByPublicID(admin.ID, passkey.ID)
	if err != nil || stored.Name != "Renamed web key" {
		t.Fatalf("web-renamed passkey = %+v, err=%v", stored, err)
	}

	deleteForm := adminFormRequest("/server/administration/"+admin.Username+"/profile/security/passkeys/"+passkey.ID+"/delete", url.Values{"current_password": {"fixture-password"}})
	deleteForm = withAdminID(deleteForm, int(admin.ID))
	deleteForm = setURLParam(deleteForm, "id", passkey.ID)
	deleteResponse := httptest.NewRecorder()
	handler.DeletePasskeyWeb(deleteResponse, deleteForm)
	if deleteResponse.Code != http.StatusSeeOther {
		t.Fatalf("web delete = %d %s", deleteResponse.Code, deleteResponse.Body.String())
	}
	if _, err := passkeys.FindByPublicID(admin.ID, passkey.ID); err == nil {
		t.Fatal("passkey remained after successful web deletion")
	}
}
