package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

func adminSAMLProviderRequest(target string, provider string, body []byte) *http.Request {
	r := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if provider != "" {
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("provider", provider)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
	}
	return r
}

func assertSAMLProviderResponseRedacted(t *testing.T, body []byte) {
	t.Helper()
	for _, forbidden := range []string{"sp_cert_path", "sp_key_path", "sp_private_key_pem", "idp_metadata_xml"} {
		if strings.Contains(string(body), forbidden) {
			t.Errorf("SAML response contains forbidden field %q: %s", forbidden, body)
		}
	}
}

func TestDeleteSAMLProviderFormRefusalRendersAuthPage(t *testing.T) {
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/security/auth/saml/example", strings.NewReader("confirm=wrong"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	ctx := chi.NewRouteContext()
	ctx.URLParams.Add("provider", "example")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
	w := httptest.NewRecorder()
	defer htmlRenderGuard(t)
	h.DeleteSAMLProvider(w, r)
	if w.Code != http.StatusUnprocessableEntity || w.Header().Get("Location") != "" {
		t.Fatalf("refusal response=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	if !strings.Contains(w.Body.String(), "alert-error") {
		t.Fatalf("refusal did not render inline error: %s", w.Body.String())
	}
}

func TestAdminSAMLProviderAPILifecycle(t *testing.T) {
	newAdminTestHandler(t)
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	metadataServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "not SAML metadata")
	}))
	t.Cleanup(metadataServer.Close)
	valid := service.SAMLProviderConfig{Name: "  example  ", IDPMetadataURL: metadataServer.URL + "/metadata"}
	body, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	h.CreateSAMLProviderAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers", "", body))
	if w.Code != http.StatusCreated {
		t.Fatalf("create status = %d, body=%s", w.Code, w.Body.String())
	}
	assertSAMLProviderResponseRedacted(t, w.Body.Bytes())
	var created struct {
		Data service.SAMLProviderConfig `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Data.Name != "example" || created.Data.CertExpiryDays != 365 || !created.Data.AutoGenerateCert {
		t.Fatalf("created provider defaults = %#v", created.Data)
	}

	w = httptest.NewRecorder()
	h.ListSAMLProvidersAPI(w, httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/auth/saml/providers", nil))
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`"name": "example"`)) {
		t.Fatalf("list response = %d %s", w.Code, w.Body.String())
	}
	assertSAMLProviderResponseRedacted(t, w.Body.Bytes())
	w = httptest.NewRecorder()
	h.GetSAMLProviderAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/example", "example", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d, body=%s", w.Code, w.Body.String())
	}
	assertSAMLProviderResponseRedacted(t, w.Body.Bytes())
	w = httptest.NewRecorder()
	h.CreateSAMLProviderAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers", "", body))
	if w.Code != http.StatusConflict {
		t.Fatalf("duplicate create status = %d, body=%s", w.Code, w.Body.String())
	}

	valid.SPEntityID = "https://service.example.test/entity"
	updateBody, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	h.UpdateSAMLProviderAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/example", "example", updateBody))
	if w.Code != http.StatusOK {
		t.Fatalf("update status = %d, body=%s", w.Code, w.Body.String())
	}
	assertSAMLProviderResponseRedacted(t, w.Body.Bytes())

	w = httptest.NewRecorder()
	h.SAMLProviderMetadataAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/missing/metadata", "missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing metadata provider status = %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.SAMLProviderMetadataAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/example/metadata", "example", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unreachable provider metadata status = %d, body=%s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.DeleteSAMLProvider(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/example", "example", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.GetSAMLProviderAPI(w, adminSAMLProviderRequest("/api/v1/server/administration/auth/saml/providers/example", "example", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("get deleted provider status = %d", w.Code)
	}
}

func TestAdminSAMLProviderAPIInitializesAndReusesEnabledKeypair(t *testing.T) {
	newAdminTestHandler(t)
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{Security: config.SecurityConfig{
		EncryptionKey: base64.StdEncoding.EncodeToString([]byte("01234567890123456789012345678901")),
	}}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	if err := config.WriteSetting("server.auth.saml.enabled", true); err != nil {
		t.Fatal(err)
	}
	metadataServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "not SAML metadata")
	}))
	t.Cleanup(metadataServer.Close)

	provider := service.SAMLProviderConfig{Name: "example", IDPMetadataURL: metadataServer.URL + "/metadata"}
	body, err := json.Marshal(provider)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	h.CreateSAMLProviderAPI(response, adminSAMLProviderRequest("/providers", "", body))
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	key, err := service.ReadSAMLSPPrivateKeySecret("example")
	if err != nil || key == "" {
		t.Fatalf("generated key missing, err=%v", err)
	}

	provider.SPEntityID = "https://service.example.test/entity"
	body, err = json.Marshal(provider)
	if err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	h.UpdateSAMLProviderAPI(response, adminSAMLProviderRequest("/providers/example", "example", body))
	if response.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", response.Code, response.Body.String())
	}
	updatedKey, err := service.ReadSAMLSPPrivateKeySecret("example")
	if err != nil || updatedKey != key {
		t.Fatalf("update replaced generated key, err=%v", err)
	}

	if err := config.WriteSetting("server.auth.saml.enabled", false); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	h.UpdateSAMLProviderAPI(response, adminSAMLProviderRequest("/providers/example", "example", body))
	if response.Code != http.StatusOK {
		t.Fatalf("disabled provider update status=%d body=%s", response.Code, response.Body.String())
	}
	disabledKey, err := service.ReadSAMLSPPrivateKeySecret("example")
	if err != nil || disabledKey != key {
		t.Fatalf("disabling SAML removed or changed generated key, err=%v", err)
	}
}

func TestAdminSAMLProviderRejectsInvalidInputAndUnknownUpdate(t *testing.T) {
	newAdminTestHandler(t)
	h := &AdminAuthSettingsHandler{ConfigPath: newAuthSettingsTestConfigFile(t)}
	for _, body := range [][]byte{[]byte("{"), []byte(`{"name":"!bad","idp_metadata_url":"file:///etc/passwd"}`)} {
		w := httptest.NewRecorder()
		h.CreateSAMLProviderAPI(w, adminSAMLProviderRequest("/providers", "", body))
		if w.Code != http.StatusBadRequest {
			t.Errorf("invalid create status = %d, body=%s", w.Code, w.Body.String())
		}
	}
	validBody := []byte(`{"name":"unused","idp_metadata_url":"https://idp.example.test/metadata"}`)
	w := httptest.NewRecorder()
	h.UpdateSAMLProviderAPI(w, adminSAMLProviderRequest("/providers/missing", "missing", validBody))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown update status = %d, body=%s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.DeleteSAMLProvider(w, adminSAMLProviderRequest("/providers/missing", "missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("unknown delete status = %d", w.Code)
	}
}
