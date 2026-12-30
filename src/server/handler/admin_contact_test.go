package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestSaveAdminContactNotificationsStoresAndRemovesWebhookSecrets(t *testing.T) {
	withTestGlobalConfig(t)
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)

	post := func(values url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/server/administration/contact", strings.NewReader(values.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		SaveAdminContactNotifications(rec, req)
		return rec
	}

	values := url.Values{"role": {"general"}, "email": {"general@example.test"}, "webhook_generic": {"https://hooks.example.test/contact"}}
	if rec := post(values); rec.Code != http.StatusSeeOther {
		t.Fatalf("save status = %d, want 303; body=%s", rec.Code, rec.Body.String())
	}
	urlKey := "contact.general.webhooks_generic"
	secretKey := urlKey + "_secret"
	if got, err := config.ReadSecret(urlKey); err != nil || got != "https://hooks.example.test/contact" {
		t.Fatalf("saved URL secret = %q, %v", got, err)
	}
	secret, err := config.ReadSecret(secretKey)
	if err != nil || secret == "" {
		t.Fatalf("generated signing secret = %q, %v", secret, err)
	}

	if rec := post(url.Values{"role": {"general"}, "email": {"general@example.test"}, "webhook_generic": {""}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("remove status = %d, want 303; body=%s", rec.Code, rec.Body.String())
	}
	for _, key := range []string{urlKey, secretKey} {
		if got, err := config.ReadSecret(key); err != nil || got != "" {
			t.Errorf("removed secret %q = %q, %v; want empty", key, got, err)
		}
	}
}

func TestAdminContactAPIReadsOnlyCanonicalSettingsAndPatchesDPO(t *testing.T) {
	withTestGlobalConfig(t)
	cfg := config.DefaultAppConfig()
	cfg.Server.Contact.General.Email = "general@example.test"
	cfg.Server.Contact.DPO = config.ContactDPOConfig{Name: "Privacy Lead", Email: "privacy@example.test"}
	cfg.Server.Contact.General.Webhooks = map[string]string{"generic": "https://hooks.example.test/contact?token=hidden"}
	config.SetGlobalConfig(cfg)
	if err := config.WriteSecret("contact.general.webhooks_generic_secret", "signing-secret-value"); err != nil {
		t.Fatal(err)
	}

	get := httptest.NewRecorder()
	GetAdminContactSettings(get, httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/contact", nil))
	if get.Code != http.StatusOK || !strings.Contains(get.Body.String(), "contact.general.email") || !strings.Contains(get.Body.String(), "privacy@example.test") {
		t.Fatalf("GET contact response = %d %s", get.Code, get.Body.String())
	}
	if strings.Contains(get.Body.String(), "signing-secret-value") {
		t.Fatal("GET contact exposed a webhook signing secret")
	}

	patch := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/contact", strings.NewReader(`{"contact.dpo.name":"Privacy Officer","contact.dpo.email":"dpo@example.test"}`))
	patch.Header.Set("Content-Type", "application/json")
	updated := httptest.NewRecorder()
	PatchAdminContactSettings(updated, patch)
	if updated.Code != http.StatusOK || !strings.Contains(updated.Body.String(), "dpo@example.test") {
		t.Fatalf("PATCH contact response = %d %s", updated.Code, updated.Body.String())
	}
	if got := config.GetGlobalConfig().Server.Contact.DPO.Name; got != "Privacy Officer" {
		t.Fatalf("saved DPO name = %q", got)
	}
}

func TestPatchAdminContactSettingsRejectsUnknownKeys(t *testing.T) {
	withTestGlobalConfig(t)
	config.SetGlobalConfig(config.DefaultAppConfig())
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/contact", strings.NewReader(`{"contact.alias.email":"x@example.test"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	PatchAdminContactSettings(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown contact key status = %d, want 422: %s", response.Code, response.Body.String())
	}
}

func TestTestAdminContactWebhooksAPIRejectsInvalidRole(t *testing.T) {
	withTestGlobalConfig(t)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/contact/test", strings.NewReader(`{"role":"unknown"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	TestAdminContactWebhooksAPI(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid role status = %d, want 422: %s", response.Code, response.Body.String())
	}
}

func TestShowAdminContactNotificationsDoesNotExposeSigningSecrets(t *testing.T) {
	withTestGlobalConfig(t)
	config.SetGlobalConfig(config.DefaultAppConfig())
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("rendered"))
		if _, ok := data["roles"].([]contactWebhookFormRole); !ok {
			t.Errorf("render data roles type = %T", data["roles"])
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	configDir := os.Getenv("CONFIG_DIR")
	if err := config.WriteSecret("contact.admin.webhooks_generic_secret", "signing-secret-value"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/server/administration/contact", nil)
	rec := httptest.NewRecorder()
	ShowAdminContactNotifications(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("show status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "signing-secret-value") {
		t.Fatal("Notify page exposed a webhook signing secret")
	}
}

func TestAdminContactWebhooksHandlesMissingConfigurationAndRole(t *testing.T) {
	withTestGlobalConfig(t)
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedStatus int
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, _ map[string]interface{}) {
		renderedTemplate = template
		renderedStatus = status
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	config.SetGlobalConfig(nil)
	for _, role := range []string{"unknown", "general"} {
		req := httptest.NewRequest(http.MethodPost, "/server/administration/contact/test", strings.NewReader("role="+role))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		TestAdminContactWebhooks(rec, req)
		if rec.Code != http.StatusUnprocessableEntity || rec.Header().Get("Location") != "" || renderedStatus != http.StatusUnprocessableEntity || renderedTemplate != "admin/admin_notify.tmpl" {
			t.Errorf("role %q response/render = %d/%d template=%q location=%q, want same-page 422", role, rec.Code, renderedStatus, renderedTemplate, rec.Header().Get("Location"))
		}
	}
	config.SetGlobalConfig(config.DefaultAppConfig())
	req := httptest.NewRequest(http.MethodPost, "/server/administration/contact/test", strings.NewReader("role=general"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	TestAdminContactWebhooks(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("unconfigured webhook response = %d, want 502", rec.Code)
	}
}
