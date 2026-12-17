package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/util"
)

type fakeMCP struct {
	enabled bool
	tools   []MCPToolInfo
}

func (f fakeMCP) Enabled() bool                 { return f.enabled }
func (f fakeMCP) PublicToolList() []MCPToolInfo { return f.tools }

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	var out map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, w.Body.String())
	}
	return out
}

func TestGetDPOAPIFallbackChain(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Contact.Admin.Email = "admin@example.com"

	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/dpo", nil)
	r.Header.Set("Accept", "application/json")
	r.Host = "wthr.example"
	w := httptest.NewRecorder()
	GetDPOAPI(cfg).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 even without an address", w.Code)
	}
	body := decodeBody(t, w)["data"].(map[string]interface{})
	if body["email"] != "" {
		t.Errorf("admin address leaked: %v", body["email"])
	}
	if body["privacy_url"] != nil {
		privacyURL, ok := body["privacy_url"].(string)
		if !ok || !strings.HasSuffix(privacyURL, "/server/privacy") || !strings.HasPrefix(privacyURL, "http") {
			t.Errorf("privacy_url must be absolute or null when no origin resolves, got %v", body["privacy_url"])
		}
	}
	cfg.Server.Contact.General.Email = "general@example.com"
	w = httptest.NewRecorder()
	GetDPOAPI(cfg).ServeHTTP(w, r)
	if got := decodeBody(t, w)["data"].(map[string]interface{})["email"]; got != "general@example.com" {
		t.Errorf("general fallback = %v", got)
	}

	cfg.Server.Contact.DPO = config.ContactDPOConfig{Name: "Dana", Email: "dpo@example.com"}
	w = httptest.NewRecorder()
	GetDPOAPI(cfg).ServeHTTP(w, r)
	body = decodeBody(t, w)["data"].(map[string]interface{})
	if body["email"] != "dpo@example.com" || body["name"] != "Dana" {
		t.Errorf("dpo = %v", body)
	}
}

func TestRenderSecurityPolicyMarkdownSanitizesContent(t *testing.T) {
	rendered := string(renderSecurityPolicyMarkdown("# Policy\n\n[research](https://example.test)\n\n<script>alert(1)</script>"))
	if !strings.Contains(rendered, "<h1>") || !strings.Contains(rendered, "research") {
		t.Fatalf("Markdown was not rendered: %s", rendered)
	}
	if strings.Contains(rendered, "<a ") || strings.Contains(rendered, "https://example.test") || strings.Contains(rendered, "<script") || strings.Contains(rendered, "alert(1)") {
		t.Fatalf("unsafe policy content was retained: %s", rendered)
	}
}

func TestMCPHelpDisabledIs404(t *testing.T) {
	cfg := &config.AppConfig{}
	for _, enabled := range []bool{false} {
		w := httptest.NewRecorder()
		GetMCPHelpAPI(cfg, fakeMCP{enabled: enabled}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/server/help/mcp", nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("api status = %d, want 404 when MCP is disabled", w.Code)
		}
		w = httptest.NewRecorder()
		ShowMCPHelpPage(cfg, fakeMCP{enabled: enabled}).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/server/help/mcp", nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("page status = %d, want 404 when MCP is disabled", w.Code)
		}
	}
}

func TestMCPHelpAPIContent(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Pages.Help.MCP = "Ask about Berlin."
	src := fakeMCP{enabled: true, tools: []MCPToolInfo{{Name: "getWeather", Description: "Current weather"}}}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/help/mcp", nil)
	r.Header.Set("Accept", "application/json")
	r.Host = "wthr.example.com"
	w := httptest.NewRecorder()
	GetMCPHelpAPI(cfg, src).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	body := decodeBody(t, w)
	if body["ok"] != true {
		t.Fatalf("envelope ok = %v", body["ok"])
	}
	data := body["data"].(map[string]interface{})
	if data["enabled"] != true || data["project"] != "Ask about Berlin." {
		t.Errorf("data = %v", data)
	}
	if !strings.HasSuffix(data["url"].(string), "/api/v1/server/mcp") {
		t.Errorf("url = %v", data["url"])
	}
	if len(data["aliases"].([]interface{})) != 2 || len(data["tools"].([]interface{})) != 1 {
		t.Errorf("aliases/tools = %v / %v", data["aliases"], data["tools"])
	}
	if data["auth"].(map[string]interface{})["scheme"] != "Bearer" {
		t.Errorf("auth = %v", data["auth"])
	}
}

func TestMCPHelpAPIGeneratesNonEmptyProjectGuidance(t *testing.T) {
	cfg := &config.AppConfig{}
	src := fakeMCP{enabled: true, tools: []MCPToolInfo{{Name: "getWeather", Description: "Get current weather"}}}
	response := mcpHelpData(httptest.NewRequest(http.MethodGet, "/api/v1/server/help/mcp", nil), cfg, src)
	if !strings.Contains(response.Project, "`getWeather`") || !strings.Contains(response.Project, "Get current weather") || !strings.Contains(response.Project, "project has written no additional MCP guidance yet") {
		t.Fatalf("generated project guidance is incomplete: %q", response.Project)
	}
}

func TestHelpAndMCPTemplatesMatchDocumentationContract(t *testing.T) {
	help, err := os.ReadFile("../template/page/help.tmpl")
	if err != nil {
		t.Fatalf("read help template: %v", err)
	}
	helpText := string(help)
	for _, required := range []string{`/server/docs/swagger`, `/server/docs/graphql`, `and .server.I2P.Enabled .server.I2P.Running .server.I2P.Address`} {
		if !strings.Contains(helpText, required) {
			t.Errorf("help template missing %q", required)
		}
	}
	mcp, err := os.ReadFile("../template/page/help_mcp.tmpl")
	if err != nil {
		t.Fatalf("read MCP help template: %v", err)
	}
	mcpText := string(mcp)
	for _, required := range []string{`MCP-Protocol-Version: 2026-07-28`, `Mcp-Method: tools/list`, `"method":"tools/list"`, `id="project"`, `code-block`, `data-js-copy`} {
		if !strings.Contains(mcpText, required) {
			t.Errorf("MCP help template missing %q", required)
		}
	}
	if strings.Contains(mcpText, `"method":"initialize"`) || strings.Contains(mcpText, `Anonymous access works`) {
		t.Fatal("MCP help template documents an unsupported handshake or anonymous access")
	}
}

func TestSecurityAPIs(t *testing.T) {
	resetGlobalConfig(t)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DOMAIN", "wthr.example.com")
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatalf("write isolated config: %v", err)
	}
	setGlobalTestDualDB(t, newTestServerDB(t), newTestUsersDB(t))
	cfg := &config.AppConfig{}
	cfg.Server.Contact.Security.Email = "security@example.com"
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/security", nil)
	r.Header.Set("Accept", "application/json")
	r.Host = "wthr.example.com"
	w := httptest.NewRecorder()
	GetSecurityAPI(cfg).ServeHTTP(w, r)
	body := decodeBody(t, w)["data"].(map[string]interface{})
	contacts := body["contacts"].([]interface{})
	if len(contacts) != 1 || contacts[0].(map[string]interface{})["type"] != "email" || contacts[0].(map[string]interface{})["value"] != "security@example.com" {
		t.Errorf("contacts = %v", contacts)
	}
	pgp := body["pgp"].(map[string]interface{})
	if pgp["available"] != false || pgp["url"] != nil || pgp["fingerprint"] != nil {
		t.Errorf("pgp = %v", body["pgp"])
	}
	for _, key := range []string{"policy_url", "thanks_url", "expires"} {
		if _, ok := body[key]; !ok {
			t.Errorf("missing %s", key)
		}
	}
	cfg.Server.Pages.Contact.Enabled = true
	w = httptest.NewRecorder()
	GetSecurityAPI(cfg).ServeHTTP(w, r)
	data := decodeBody(t, w)["data"].(map[string]interface{})
	if reportURL, ok := data["report_url"].(string); !ok || !strings.HasSuffix(reportURL, "/server/contact") || !strings.HasPrefix(reportURL, "http://wthr.example.com") {
		t.Errorf("report_url = %v, want an absolute request-origin URL", data["report_url"])
	}

	w = httptest.NewRecorder()
	policyReq := httptest.NewRequest(http.MethodGet, "/api/v1/server/security/policy", nil)
	policyReq.Header.Set("Accept", "application/json")
	GetSecurityPolicyAPI().ServeHTTP(w, policyReq)
	if _, ok := decodeBody(t, w)["data"].(map[string]interface{})["policy"]; !ok {
		t.Error("policy field missing")
	}
	w = httptest.NewRecorder()
	thanksReq := httptest.NewRequest(http.MethodGet, "/api/v1/server/security/thanks", nil)
	thanksReq.Header.Set("Accept", "application/json")
	GetSecurityThanksAPI().ServeHTTP(w, thanksReq)
	if _, ok := decodeBody(t, w)["data"].(map[string]interface{})["entries"]; !ok {
		t.Error("entries field missing")
	}
}

func TestDefaultSecurityPolicyTextDoesNotUseReferenceFQDN(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Branding.Title = "Weather Service"
	cfg.Server.FQDN = "weather.example.test"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })

	policy := defaultSecurityPolicyText()
	if !strings.Contains(policy, "# Weather Service Security Policy") || !strings.Contains(policy, "this deployment") || strings.Contains(policy, "weather.example.test") {
		t.Fatalf("default policy used the reference FQDN as identity: %s", policy)
	}
}

func TestServeTrackingScript(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.Tracking = config.TrackingConfig{Type: "google", ID: "G-TEST1"}
	cfg.Server.Tor.Enabled = true
	cfg.Server.Tor.Expose = true
	util.SetTorAddressProvider(func() (string, bool) { return "abcdefghijklmnop.onion", true })
	t.Cleanup(func() { util.SetTorAddressProvider(nil) })
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })

	consent := `%7B%22essential%22%3Atrue%2C%22analytics%22%3Atrue%7D`
	cases := []struct {
		name   string
		host   string
		cookie string
		want   int
	}{
		{"no consent", "wthr.example.com", "", http.StatusNotFound},
		{"analytics declined", "wthr.example.com", `%7B%22analytics%22%3Afalse%7D`, http.StatusNotFound},
		{"consent given", "wthr.example.com", consent, http.StatusOK},
		{"onion never", "abcdefghijklmnop.onion", consent, http.StatusNotFound},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/server/tracking.js", nil)
		r.Host = c.host
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: "cookie_consent", Value: c.cookie})
		}
		w := httptest.NewRecorder()
		ServeTrackingScript(w, r)
		if w.Code != c.want {
			t.Errorf("%s: status = %d, want %d", c.name, w.Code, c.want)
		}
		if c.want == http.StatusOK {
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/javascript") {
				t.Errorf("content type = %q", ct)
			}
			if w.Header().Get("Cache-Control") != "no-cache" {
				t.Errorf("cache control = %q", w.Header().Get("Cache-Control"))
			}
			if !strings.Contains(w.Body.String(), `gtag('config',"G-TEST1")`) {
				t.Errorf("body = %q", w.Body.String())
			}
		}
	}

	if !middleware.TrackingAllowed(func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(&http.Cookie{Name: "cookie_consent", Value: consent})
		return r
	}()) {
		t.Error("TrackingAllowed must be true with consent on a clearnet host")
	}
}

func TestContactAPIRequiresCaptcha(t *testing.T) {
	db := newServerPagesTestDB(t)
	cfg := newServerPagesTestConfig()
	cfg.Server.Pages.Contact.Antispam.MinFillSeconds = 0
	manager, err := getContactAntispam(db, cfg)
	if err != nil {
		t.Fatal(err)
	}
	formToken, err := manager.NewContactFormToken(time.Now().Add(-5 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	body := validContactBody()
	delete(body, "captcha_id")
	delete(body, "captcha_answer")
	body["form_token"] = formToken
	r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/contact", body)
	HandleContactFormSubmission(storeForDB(db), cfg).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("missing captcha status = %d, want 400", w.Code)
	}
	response := decodeBody(t, w)
	if response["ok"] != false || response["error"] != "VALIDATION_FAILED" {
		t.Errorf("error body = %v", response)
	}

	invalid := validContactBody()
	delete(invalid, "name")
	invalid["form_token"] = formToken
	r, w = newTestContextJSON(t, http.MethodPost, "/api/v1/server/contact", invalid)
	HandleContactFormSubmission(storeForDB(db), cfg).ServeHTTP(w, r)
	if got := decodeBody(t, w)["error"]; got != "VALIDATION_FAILED" {
		t.Errorf("invalid form error = %v", got)
	}
}

func TestPrivacyConfiguredMarkdownIsRenderedAndSanitized(t *testing.T) {
	content := renderPrivacyMarkdown("# Data use\n\nSafe **formatted** text.\n\n<script>alert(1)</script>")
	markup := string(content)
	if !strings.Contains(markup, "<h3>Data use</h3>") || !strings.Contains(markup, "<strong>formatted</strong>") {
		t.Fatalf("privacy Markdown was not rendered with page-safe heading levels: %s", markup)
	}
	if strings.Contains(markup, "<script") || strings.Contains(markup, "alert(1)") {
		t.Fatalf("privacy Markdown retained executable content: %s", markup)
	}
}
