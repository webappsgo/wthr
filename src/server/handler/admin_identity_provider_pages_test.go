package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestIdentityProviderKindUsesRouteParameter(t *testing.T) {
	for _, tc := range []struct{ kind, want string }{{"oidc", "oidc"}, {"ldap", "ldap"}, {"saml", "saml"}, {"unknown", ""}} {
		r := httptest.NewRequest("GET", "/", nil)
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("kind", tc.kind)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
		if got := identityProviderKind(r); got != tc.want {
			t.Errorf("identityProviderKind(%q) = %q, want %q", tc.kind, got, tc.want)
		}
	}
}

func TestIdentityProviderKindUsesConcreteAdminRoutes(t *testing.T) {
	for _, kind := range []string{"oidc", "ldap", "saml"} {
		for _, suffix := range []string{"", "/new", "/provider", "/provider/enabled"} {
			path := "/server/custom-admin/security/auth/" + kind + suffix
			r := httptest.NewRequest(http.MethodGet, path, nil)
			if got := identityProviderKind(r); got != kind {
				t.Errorf("identityProviderKind(%q) = %q, want %q", path, got, kind)
			}
		}
	}
	for _, path := range []string{"/server/custom-admin/security/auth/unknown", "/server/custom-admin/security/other/oidc", "/"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if got := identityProviderKind(r); got != "" {
			t.Errorf("identityProviderKind(%q) = %q, want empty", path, got)
		}
	}
}

func TestSAMLIdentityProviderFormExcludesFilesystemPathsAndPrivateKey(t *testing.T) {
	provider := service.SAMLProviderConfig{
		Name: "example", DisplayName: "Example SAML", SPCertPath: "/private/cert.pem", SPKeyPath: "/private/key.pem",
		IDPMetadataXML: "<EntityDescriptor/>",
	}
	form := makeSAMLIdentityProviderForm(provider, httptest.NewRequest(http.MethodGet, "/server/administration/security/auth/saml/example", nil))
	encoded, err := json.Marshal(form)
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{provider.SPCertPath, provider.SPKeyPath, "SPCertPath", "SPKeyPath", "sp_private_key"} {
		if strings.Contains(string(encoded), forbidden) {
			t.Errorf("SAML form context exposed %q", forbidden)
		}
	}
	if form.CertificateRegenerateURL != "/server/administration/security/auth/saml/example/certificate" {
		t.Errorf("certificate action = %q, want registered POST route", form.CertificateRegenerateURL)
	}
}

func TestIdentityProviderPagesCreateAndActionForms(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	h := &AdminAuthSettingsHandler{ConfigPath: configPath}
	previousRenderer := middleware.RenderHTML
	var template string
	var data map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, values map[string]interface{}) {
		template, data = name, values
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, kind := range []string{"oidc", "ldap", "saml"} {
		request := withIdentityProviderParams(httptest.NewRequest(http.MethodGet, "/server/administration/security/auth/"+kind, nil), kind, "", "")
		response := httptest.NewRecorder()
		h.ShowIdentityProviderList(response, request)
		if response.Code != http.StatusOK || template != "admin/admin_identity_providers.tmpl" || data["kind"] != kind {
			t.Fatalf("%s list status=%d template=%q data=%#v", kind, response.Code, template, data)
		}
		request = withIdentityProviderParams(httptest.NewRequest(http.MethodGet, "/server/administration/security/auth/"+kind+"/new", nil), kind, "", "")
		response = httptest.NewRecorder()
		h.ShowIdentityProviderForm(response, request)
		if response.Code != http.StatusOK || template != "admin/admin_identity_provider_form.tmpl" {
			t.Fatalf("%s form status=%d template=%q", kind, response.Code, template)
		}
	}

	values := url.Values{
		"name": {"example"}, "display_name": {"Example Login"}, "enabled": {"1"},
		"client_id": {"client-id"}, "client_secret": {"provider-secret"},
		"issuer_url": {"https://issuer.example.test"}, "redirect_url": {"https://app.example.test/callback"},
		"scopes": {"openid email profile"}, "username_claim": {"preferred_username"},
	}
	request := httptest.NewRequest(http.MethodPost, "/server/administration/security/auth/oidc/new", strings.NewReader(values.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = withIdentityProviderParams(request, "oidc", "", "")
	response := httptest.NewRecorder()
	h.SaveIdentityProviderForm(response, request)
	if response.Code != http.StatusSeeOther || !strings.Contains(response.Header().Get("Location"), "/security/auth/oidc") {
		t.Fatalf("create OIDC form status=%d location=%q", response.Code, response.Header().Get("Location"))
	}

	request = withIdentityProviderParams(httptest.NewRequest(http.MethodGet, "/server/administration/security/auth/oidc/example", nil), "oidc", "example", "")
	response = httptest.NewRecorder()
	h.ShowIdentityProviderForm(response, request)
	provider, ok := data["provider"].(map[string]interface{})
	if response.Code != http.StatusOK || !ok || provider["ClientSecret"] != nil {
		t.Fatalf("edit OIDC form status=%d provider=%#v", response.Code, data["provider"])
	}

	action := url.Values{"enabled": {"0"}}
	request = httptest.NewRequest(http.MethodPost, "/server/administration/security/auth/oidc/example/enabled", strings.NewReader(action.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = withIdentityProviderParams(request, "oidc", "example", "enabled")
	response = httptest.NewRecorder()
	h.IdentityProviderActionForm(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("toggle OIDC form status=%d location=%q", response.Code, response.Header().Get("Location"))
	}

	request = withIdentityProviderParams(httptest.NewRequest(http.MethodGet, "/server/administration/security/auth/oidc/missing", nil), "oidc", "missing", "")
	response = httptest.NewRecorder()
	h.ShowIdentityProviderForm(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing provider form status=%d", response.Code)
	}
}

func withIdentityProviderParams(r *http.Request, kind, provider, action string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("kind", kind)
	if provider != "" {
		rctx.URLParams.Add("provider", provider)
	}
	if action != "" {
		rctx.URLParams.Add("action", action)
	}
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}
