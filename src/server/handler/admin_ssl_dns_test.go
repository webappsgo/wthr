package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

const dnsHandlerKey = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="

func withDNSConfig(t *testing.T) *config.AppConfig {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Security.EncryptionKey = dnsHandlerKey
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	return cfg
}

func dnsRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestGetDNSCredentialsReturnsNamesAndSetStateOnly(t *testing.T) {
	cfg := withDNSConfig(t)
	sealed, err := util.SealDNSCredential(dnsHandlerKey, "private-token")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Server.SSL.LetsEncrypt.DNSProvider = "cloudflare"
	cfg.Server.SSL.LetsEncrypt.DNSCredentials = map[string]string{"CF_DNS_API_TOKEN": sealed}
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	rec := httptest.NewRecorder()
	h.GetDNSCredentials(rec, httptest.NewRequest(http.MethodGet, "/dns-credentials", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "private-token") || strings.Contains(rec.Body.String(), sealed) {
		t.Fatalf("credential value appeared in response: %s", rec.Body.String())
	}
	var response struct {
		Data route.SSLDNSCredentialsResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.Provider != "cloudflare" || len(response.Data.Variables) != 3 {
		t.Fatalf("unexpected response: %+v", response.Data)
	}
	states := make(map[string]bool)
	for _, variable := range response.Data.Variables {
		states[variable.Name] = variable.Set
	}
	if !states["CF_DNS_API_TOKEN"] || states["CF_API_EMAIL"] || states["CF_API_KEY"] {
		t.Fatalf("unexpected variable state: %+v", states)
	}
}

func TestDecodeDNSCredentialPatchRejectsUnknownFieldsAndPreservesNullRemoval(t *testing.T) {
	for _, body := range []string{
		`{"credential_values":{"A":"secret"}}`,
		`{"credentials":{"A":"secret"},"unexpected":true}`,
	} {
		rec := httptest.NewRecorder()
		if _, ok := decodeDNSCredentialRequest(rec, dnsRequest(http.MethodPatch, "/dns-credentials", body), false); ok || rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: accepted=%v status=%d", body, ok, rec.Code)
		}
	}
	request, ok := decodeDNSCredentialRequest(httptest.NewRecorder(), dnsRequest(http.MethodPatch, "/dns-credentials", `{"credentials":{"A":null}}`), false)
	if !ok || request.Credentials["A"] != nil {
		t.Fatalf("null credential was not represented as a deletion: %+v, accepted=%v", request, ok)
	}
}

func TestSaveDNSCredentialsRequiresCurrentPassword(t *testing.T) {
	cfg := withDNSConfig(t)
	cfg.Server.SSL.LetsEncrypt.DNSProvider = "digitalocean"
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	rec := httptest.NewRecorder()
	h.SaveDNSCredentials(rec, dnsRequest(http.MethodPatch, "/dns-credentials", `{"credentials":{"DO_AUTH_TOKEN":"private-token"}}`))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if len(cfg.Server.SSL.LetsEncrypt.DNSCredentials) != 0 || strings.Contains(rec.Body.String(), "private-token") {
		t.Fatalf("unauthorized write changed state or echoed value: %s", rec.Body.String())
	}
}

func TestDNSCredentialNamePattern(t *testing.T) {
	for _, name := range []string{"CF_DNS_API_TOKEN", "A", "DNSUPDATE_TSIG_SECRET"} {
		if !dnsCredentialNamePattern.MatchString(name) {
			t.Errorf("expected valid variable name %q", name)
		}
	}
	for _, name := range []string{"", "a", "A-B", "A.B", "1NAME", strings.Repeat("A", 65)} {
		if dnsCredentialNamePattern.MatchString(name) {
			t.Errorf("expected invalid variable name %q", name)
		}
	}
}

func TestDNSCredentialVariablesIncludeOnlyNamesAndCommonPrefill(t *testing.T) {
	variables := dnsCredentialVariables("digitalocean", map[string]string{"CUSTOM_DNS_TOKEN": "secret"})
	if len(variables) != 2 {
		t.Fatalf("variables = %+v", variables)
	}
	if variables[0].Name != "CUSTOM_DNS_TOKEN" || !variables[0].Set || variables[1].Name != "DO_AUTH_TOKEN" || variables[1].Set {
		t.Fatalf("unexpected variables: %+v", variables)
	}
}

func TestValidSSLDomainsRejectsOverlayHosts(t *testing.T) {
	for _, test := range []struct {
		name    string
		domains []string
		valid   bool
	}{
		{name: "public", domains: []string{"weather.example.com"}, valid: true},
		{name: "wildcard public", domains: []string{"*.example.com"}, valid: true},
		{name: "onion", domains: []string{"weather.onion"}},
		{name: "i2p", domains: []string{"weather.i2p"}},
		{name: "exit", domains: []string{"weather.exit"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := validSSLDomains(test.domains); got != test.valid {
				t.Fatalf("validSSLDomains(%v) = %v, want %v", test.domains, got, test.valid)
			}
		})
	}
}

func TestSSLSettingsPatchPersistsMergedSettingsAndRestartStatus(t *testing.T) {
	cfg := withDNSConfig(t)
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	rec := httptest.NewRecorder()
	h.UpdateSSLSettings(rec, dnsRequest(http.MethodPatch, "/ssl", `{"enabled":true,"letsencrypt":{"enabled":true,"email":"admin@example.com","challenge":"dns-01","dns_provider":"cloudflare"},"domains":["weather.example.com"]}`))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if !cfg.Server.SSL.Enabled || !cfg.Server.SSL.LetsEncrypt.Enabled || cfg.Server.SSL.LetsEncrypt.DNSProvider != "cloudflare" || len(cfg.Server.SSL.LetsEncrypt.Domains) != 1 {
		t.Fatalf("settings were not persisted: %+v", cfg.Server.SSL)
	}
	var response struct {
		Data route.SSLSettingsSaveResponse `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Data.Saved || !response.Data.RestartRequired {
		t.Fatalf("unexpected response: %+v", response.Data)
	}
}

func TestSSLSettingsUsesAdminContactAsACMEEmailFallback(t *testing.T) {
	cfg := withDNSConfig(t)
	cfg.Server.Contact.Admin.Email = "admin@example.com"
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	rec := httptest.NewRecorder()
	h.GetSSLSettings(rec, httptest.NewRequest(http.MethodGet, "/ssl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var response struct {
		Data route.SSLSettings `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.LetsEncrypt.Email != "admin@example.com" {
		t.Fatalf("effective ACME email = %q, want contact admin address", response.Data.LetsEncrypt.Email)
	}

	patch := dnsRequest(http.MethodPatch, "/ssl", `{"letsencrypt":{"enabled":true,"challenge":"http-01"},"domains":["weather.example.com"]}`)
	patchRecorder := httptest.NewRecorder()
	h.UpdateSSLSettings(patchRecorder, patch)
	if patchRecorder.Code != http.StatusOK {
		t.Fatalf("patch status %d: %s", patchRecorder.Code, patchRecorder.Body.String())
	}
	if cfg.Server.SSL.LetsEncrypt.Email != "" {
		t.Fatalf("fallback unexpectedly persisted as override %q", cfg.Server.SSL.LetsEncrypt.Email)
	}
}

func TestRenewCertificateRequiresAppManagedCertificateAndNoRequestFields(t *testing.T) {
	withDNSConfig(t)
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	rec := httptest.NewRecorder()
	h.RenewCertificate(rec, httptest.NewRequest(http.MethodPost, "/ssl/renew", nil))
	if rec.Code != http.StatusConflict {
		t.Fatalf("status %d, want %d: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"certificate_source": "none"`) {
		t.Fatalf("response did not identify the current source: %s", rec.Body.String())
	}
}

func TestSSLSettingsPatchRejectsReadOnlyAndUnknownFields(t *testing.T) {
	withDNSConfig(t)
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	for _, body := range []string{
		`{"certificate_source":"app"}`,
		`{"letsencrypt":{"dns_credentials":{"CF_DNS_API_TOKEN":"secret"}}}`,
	} {
		rec := httptest.NewRecorder()
		h.UpdateSSLSettings(rec, dnsRequest(http.MethodPatch, "/ssl", body))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("body %s: status %d, response %s", body, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Errorf("response echoed input: %s", rec.Body.String())
		}
	}
}

func TestSSLSettingsFormRefusalRendersPageWithoutMutation(t *testing.T) {
	cfg := withDNSConfig(t)
	h := NewSSLHandler(t.TempDir(), storeForDB(newTestServerDB(t)), "")
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("SSL/TLS"))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	body := "enabled=true&letsencrypt.enabled=true&letsencrypt.email=invalid&letsencrypt.challenge=bad&domains=weather.example.com"
	req := httptest.NewRequest(http.MethodPost, "/server/administration/ssl", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.UpdateSSLSettings(rec, req)
	if rec.Code != http.StatusUnprocessableEntity || rec.Header().Get("Location") != "" {
		t.Fatalf("form refusal status=%d location=%q", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/html") || !strings.Contains(rec.Body.String(), "SSL/TLS") {
		t.Fatalf("form refusal did not render the SSL page: %s", rec.Body.String())
	}
	if cfg.Server.SSL.Enabled || cfg.Server.SSL.LetsEncrypt.Enabled {
		t.Fatalf("rejected form mutated SSL configuration: %+v", cfg.Server.SSL)
	}
}
