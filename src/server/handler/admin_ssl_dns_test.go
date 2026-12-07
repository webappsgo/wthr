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
		Provider  string                  `json:"provider"`
		Variables []dnsCredentialVariable `json:"variables"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Provider != "cloudflare" || len(response.Variables) != 3 {
		t.Fatalf("unexpected response: %+v", response)
	}
	states := make(map[string]bool)
	for _, variable := range response.Variables {
		states[variable.Name] = variable.Set
	}
	if !states["CF_DNS_API_TOKEN"] || states["CF_API_EMAIL"] || states["CF_API_KEY"] {
		t.Fatalf("unexpected variable state: %+v", states)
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
	var response map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response["saved"] != true || response["restart_required"] != true {
		t.Fatalf("unexpected response: %+v", response)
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
