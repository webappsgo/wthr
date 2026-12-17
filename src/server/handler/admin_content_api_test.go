package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func setupAdminContentConfig(t *testing.T) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	loaded, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	config.SetGlobalConfig(loaded)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

func TestAdminContentFormRefusalsRenderCurrentPage(t *testing.T) {
	for _, test := range []struct {
		name    string
		handler http.HandlerFunc
		target  string
		form    url.Values
		want    int
	}{
		{"announcements", SaveAnnouncementsForm, "/server/administration/announcements", url.Values{"enabled": {"invalid"}}, http.StatusUnprocessableEntity},
		{"footer", SaveFooterForm, "/server/administration/footer", url.Values{"html": {strings.Repeat("x", 65537)}}, http.StatusUnprocessableEntity},
	} {
		t.Run(test.name, func(t *testing.T) {
			setupAdminContentConfig(t)
			r := httptest.NewRequest(http.MethodPost, test.target, strings.NewReader(test.form.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			defer htmlRenderGuard(t)
			test.handler(w, r)
			if w.Code != test.want || w.Header().Get("Location") != "" {
				t.Fatalf("response=%d location=%q", w.Code, w.Header().Get("Location"))
			}
			if !strings.Contains(w.Body.String(), "alert-error") {
				t.Fatalf("refusal did not render an inline error: %s", w.Body.String())
			}
		})
	}
}

func adminContentJSONRequest(t *testing.T, method, target string, body any) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	r, w := newTestContextJSON(t, method, target, body)
	r.Header.Set("Accept", "application/json")
	return r, w
}

func adminContentGetRequest(method, target string) (*http.Request, *httptest.ResponseRecorder) {
	r, w := newTestContext(method, target)
	r.Header.Set("Accept", "application/json")
	return r, w
}

func TestAdminContentAPIPages(t *testing.T) {
	setupAdminContentConfig(t)
	api := AdminContentAPI{}

	r, w := adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/pages")
	api.ListPages(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"about"`) || !strings.Contains(w.Body.String(), `"contact"`) {
		t.Fatalf("ListPages() = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/pages/about")
	api.GetPage(w, setURLParam(r, "name", "about"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"page": "about"`) {
		t.Fatalf("GetPage(about) = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/pages/about", map[string]any{"format": " Markdown ", "body": map[string]string{"en": "About us"}})
	api.PatchPage(w, setURLParam(r, "name", "about"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"format": "md"`) {
		t.Fatalf("PatchPage(about) = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/pages/help", map[string]any{"content": "Help text", "mcp": "MCP help"})
	api.PatchPage(w, setURLParam(r, "name", "help"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Help text") {
		t.Fatalf("PatchPage(help) = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/pages/contact", map[string]any{"enabled": true, "recipient_email": "help@example.test", "captcha": "turnstile", "success_message": "Received"})
	api.PatchPage(w, setURLParam(r, "name", "contact"))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "help@example.test") {
		t.Fatalf("PatchPage(contact) = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentGetRequest(http.MethodDelete, "/api/v1/server/administration/content/pages/about")
	api.DeletePage(w, setURLParam(r, "page", "about"))
	if w.Code != http.StatusOK || config.GetGlobalConfig().Server.Branding.Content.About.Body != nil {
		t.Fatalf("DeletePage(about) = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/pages/missing")
	api.GetPage(w, setURLParam(r, "name", "missing"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("GetPage(missing) status = %d, want 404", w.Code)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/pages/about", map[string]any{"format": "xml", "body": "<p>invalid</p>"})
	api.PatchPage(w, setURLParam(r, "name", "about"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PatchPage(invalid format) status = %d, want 422", w.Code)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/pages/contact", map[string]any{"recipient_email": "bad address"})
	api.PatchPage(w, setURLParam(r, "name", "contact"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PatchPage(invalid email) status = %d, want 422", w.Code)
	}
}

func TestAdminContentAPIPreviewSanitizesAndValidates(t *testing.T) {
	api := AdminContentAPI{}
	for _, test := range []struct {
		name       string
		page       string
		body       any
		wantStatus int
		wantText   string
		forbidText string
	}{
		{name: "markdown", page: "help", body: map[string]string{"format": "markdown", "body": "# Help"}, wantStatus: http.StatusOK, wantText: "<h1>Help</h1>"},
		{name: "html sanitation", page: "about", body: map[string]string{"format": "html", "body": "<script>alert(1)</script><p>safe</p>"}, wantStatus: http.StatusOK, wantText: "<p>safe</p>", forbidText: "<script>"},
		{name: "text escaping", page: "terms", body: map[string]string{"format": "text", "body": "<tag>"}, wantStatus: http.StatusOK, wantText: "&lt;tag&gt;"},
		{name: "invalid format", page: "terms", body: map[string]string{"format": "xml", "body": "x"}, wantStatus: http.StatusUnprocessableEntity},
		{name: "unknown page", page: "contact", body: map[string]string{"format": "text", "body": "x"}, wantStatus: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, w := adminContentJSONRequest(t, http.MethodPost, "/api/v1/server/administration/content/preview", test.body)
			api.PreviewPage(w, setURLParam(r, "page", test.page))
			if w.Code != test.wantStatus {
				t.Fatalf("PreviewPage() status = %d, want %d; body=%s", w.Code, test.wantStatus, w.Body.String())
			}
			if test.wantText != "" || test.forbidText != "" {
				var response struct {
					Data struct {
						HTML string `json:"html"`
					} `json:"data"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
					t.Fatalf("decode preview response: %v", err)
				}
				if test.wantText != "" && !strings.Contains(response.Data.HTML, test.wantText) {
					t.Fatalf("PreviewPage() HTML = %s, want %q", response.Data.HTML, test.wantText)
				}
				if test.forbidText != "" && strings.Contains(response.Data.HTML, test.forbidText) {
					t.Fatalf("PreviewPage() output contains unsafe text %q: %s", test.forbidText, response.Data.HTML)
				}
			}
		})
	}
}

func TestAdminContentAPIAnnouncementsFooterAndPrivacy(t *testing.T) {
	setupAdminContentConfig(t)
	api := AdminContentAPI{}

	r, w := adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/announcements", map[string]any{"web": map[string]any{"announcements": map[string]any{"enabled": true, "messages": []any{map[string]any{"id": "maintenance", "type": "warning", "title": "Maintenance", "message": "Soon", "start": "2026-12-06T00:00:00Z", "end": "2026-12-07T00:00:00Z"}}}}})
	api.PatchAnnouncements(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PatchAnnouncements() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/announcements")
	api.GetAnnouncements(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "maintenance") {
		t.Fatalf("GetAnnouncements() = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/footer", map[string]string{"html": "<p>Footer</p>"})
	api.PatchFooter(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Footer") {
		t.Fatalf("PatchFooter() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/footer")
	api.GetFooter(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Footer") {
		t.Fatalf("GetFooter() = %d %s", w.Code, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/privacy", json.RawMessage(`{"consent":{"message":"Updated"}}`))
	api.PatchPrivacy(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Updated") {
		t.Fatalf("PatchPrivacy() = %d %s", w.Code, w.Body.String())
	}
	r, w = adminContentGetRequest(http.MethodGet, "/api/v1/server/administration/content/privacy")
	api.GetPrivacy(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GetPrivacy() = %d %s", w.Code, w.Body.String())
	}
}

func TestAdminContentAPIRejectsInvalidContent(t *testing.T) {
	setupAdminContentConfig(t)
	api := AdminContentAPI{}

	r, w := adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/announcements", map[string]any{"web": map[string]any{"announcements": map[string]any{"messages": []any{map[string]any{"id": "bad", "type": "unknown", "start": "invalid", "end": "invalid"}}}}})
	api.PatchAnnouncements(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid announcement status = %d, want 422", w.Code)
	}
	if err := validatePrivacyPatchKeys(map[string]json.RawMessage{"consent": json.RawMessage(`{"unknown":true}`)}, ""); err == nil {
		t.Fatal("unknown nested privacy key was accepted")
	}

	for _, patch := range []string{`{"unknown":true}`, `{"consent":{"unknown":true}}`} {
		r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/content/privacy", patch)
		api.PatchPrivacy(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("privacy patch %s status = %d, want 400", patch, w.Code)
		}
	}

	if err := validatePrivacyPatchKeys(map[string]json.RawMessage{"consent": json.RawMessage(`{"message":"ok"}`)}, ""); err != nil {
		t.Fatalf("valid privacy patch key rejected: %v", err)
	}
	if err := validatePrivacyPatchKeys(map[string]json.RawMessage{"cookies": json.RawMessage(`{"essential":{"enabled":false}}`)}, ""); err == nil {
		t.Fatal("non-configurable essential cookie category was accepted")
	}
	if err := validatePrivacyConfig(config.PrivacyConfig{}); err != nil {
		t.Fatalf("privacy config with fixed essential category rejected: %v", err)
	}
	if !privacyTextTooLong("éé", 1) || privacyTextTooLong("é", 1) {
		t.Fatal("privacy text length did not count Unicode runes")
	}
}
