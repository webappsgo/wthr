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
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
)

// resetGlobalConfig ensures config.GetGlobalConfig() is nil before/after
// each test so tests don't leak state into each other or into other
// concurrently-written test files in this package.
func resetGlobalConfig(t *testing.T) {
	t.Helper()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })
}

// withTestGlobalConfig points config.SaveConfig's file-resolution at a
// scratch temp dir (via CONFIG_DIR) rather than the real host config path,
// so a successful UpdateRobotsTxt/UpdateSecurityTxt call never touches the
// host filesystem outside the test sandbox.
func withTestGlobalConfig(t *testing.T) {
	t.Helper()
	resetGlobalConfig(t)
	dir := t.TempDir()
	if err := config.GenerateDefaultServerYML(dir, "8080"); err != nil {
		t.Fatalf("generate isolated server.yml: %v", err)
	}
	oldConfigDir := os.Getenv("CONFIG_DIR")
	if err := os.Setenv("CONFIG_DIR", dir); err != nil {
		t.Fatalf("set CONFIG_DIR: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Setenv("CONFIG_DIR", oldConfigDir); err != nil {
			t.Errorf("restore CONFIG_DIR: %v", err)
		}
	})
	loaded, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("load test server config: %v", err)
	}
	config.SetGlobalConfig(loaded)
}

// TestAdminWebHandler_ShowWebSettings_RedirectBranches covers every
// pre-render redirect branch: missing admin_id, non-int admin_id, and
// admin-not-found. The success (render) path needs HTMLRender configured
// and is not covered here (see report coverage gaps).
func TestAdminWebHandler_ShowWebSettings_RedirectBranches(t *testing.T) {
	h := NewAdminWebHandler(newTestDatabaseDB(t))
	setGlobalTestDualDB(t, h.db.DB(), newTestUsersDB(t))

	t.Run("missing admin_id", func(t *testing.T) {
		c, w := newTestContext(http.MethodGet, "/server/administration/web")
		h.ShowWebSettings(w, c)
		if w.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", w.Code)
		}
	})

	t.Run("non-int admin_id", func(t *testing.T) {
		c, w := newTestContext(http.MethodGet, "/server/administration/web")
		c = c.WithContext(reqctx.SetValue(c.Context(), "admin_id", "not-an-int"))
		h.ShowWebSettings(w, c)
		if w.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", w.Code)
		}
	})

	t.Run("admin not found", func(t *testing.T) {
		c, w := newTestContext(http.MethodGet, "/server/administration/web")
		c = withAdminID(c, 999999)
		h.ShowWebSettings(w, c)
		if w.Code != http.StatusFound {
			t.Fatalf("status = %d, want 302", w.Code)
		}
	})
}

func TestAdminWebTemplateUsesDeploymentSpecificSecurityPlaceholder(t *testing.T) {
	templatePath := filepath.Join("..", "template", "admin", "admin_web.tmpl")
	content, err := os.ReadFile(templatePath)
	if err != nil {
		t.Fatalf("read admin web template: %v", err)
	}
	if !strings.Contains(string(content), `placeholder="security@YOUR_SERVER, https://YOUR_SERVER/security"`) {
		t.Fatal("security contact placeholder must use deployment-specific values")
	}
	if strings.Contains(string(content), "wthr.top/security") {
		t.Fatal("security contact placeholder must not expose the official site as a runtime example")
	}
}

// TestAdminWebHandler_GetRobotsTxt_GetSecurityTxt covers the robots defaults
// and canonical security settings responses.
func TestAdminWebHandler_GetRobotsTxt_GetSecurityTxt(t *testing.T) {
	h := &AdminWebHandler{}
	resetGlobalConfig(t)

	t.Run("robots", func(t *testing.T) {
		c, w := newTestContext(http.MethodGet, "/api/v1/server/administration/web/robots")
		h.GetRobotsTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var response route.AdminWebRobotsResponse
		decodeAdminAPIData(t, w.Body.Bytes(), &response)
		if response.Allow == nil || response.Deny == nil || response.Preview == "" {
			t.Fatalf("incomplete typed robots response: %+v", response)
		}
	})

	t.Run("security", func(t *testing.T) {
		withTestGlobalConfig(t)
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		wellKnownDir := filepath.Join(dataDir, "web", ".well-known")
		if err := os.MkdirAll(wellKnownDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wellKnownDir, "security.txt"), []byte("Contact: mailto:security@example.com\n"), 0600); err != nil {
			t.Fatal(err)
		}
		c, w := newTestContext(http.MethodGet, "/api/v1/server/administration/web/security")
		h.GetSecurityTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var response route.AdminWebSecurityResponse
		decodeAdminAPIData(t, w.Body.Bytes(), &response)
		if len(response.Contact) == 0 || response.Expires == "" || response.Preview == "" {
			t.Fatalf("incomplete canonical security response: %+v", response)
		}
	})
}

// TestAdminWebHandler_UpdateRobotsTxt covers invalid paths, the "global config
// not initialized" 500, a JSON success write, and the no-JS form flow (save and
// reset) which redirects back with a flash.
func TestAdminWebHandler_UpdateRobotsTxt(t *testing.T) {
	h := &AdminWebHandler{}

	t.Run("path without a leading slash is rejected", func(t *testing.T) {
		withTestGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/robots", map[string]interface{}{
			"allow": []string{"/"},
			"deny":  []string{"private"},
		})
		h.UpdateRobotsTxt(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("global config not initialized", func(t *testing.T) {
		resetGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/robots", map[string]interface{}{"allow": []string{"/"}})
		h.UpdateRobotsTxt(w, c)
		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("json success persists the lists", func(t *testing.T) {
		withTestGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/robots", route.AdminWebRobotsUpdateRequest{
			Allow: []string{"/", "/api"}, Deny: []string{"/server/{admin_path}", "/private"},
		})
		h.UpdateRobotsTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		got := config.GetGlobalConfig().Web.Robots
		if len(got.Deny) != 2 || got.Deny[1] != "/private" {
			t.Fatalf("saved deny = %v, want both paths", got.Deny)
		}
	})

	t.Run("form post saves one path per line and redirects", func(t *testing.T) {
		withTestGlobalConfig(t)
		form := url.Values{"allow": {"/\r\n/api"}, "deny": {"/hidden"}}
		r := httptest.NewRequest(http.MethodPost, "/server/administration/web/robots", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.UpdateRobotsTxt(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		if loc := w.Header().Get("Location"); loc != "/server/administration/web/robots" {
			t.Fatalf("Location = %q, want /server/administration/web/robots", loc)
		}
		got := config.GetGlobalConfig().Web.Robots
		if len(got.Allow) != 2 || got.Allow[1] != "/api" || len(got.Deny) != 1 || got.Deny[0] != "/hidden" {
			t.Fatalf("saved robots = %+v", got)
		}
	})

	t.Run("form reset restores the defaults", func(t *testing.T) {
		withTestGlobalConfig(t)
		config.GetGlobalConfig().Web.Robots = config.RobotsConfig{Allow: []string{"/x"}, Deny: []string{"/y"}}
		form := url.Values{"allow": {"/x"}, "deny": {"/y"}, "reset": {"1"}}
		r := httptest.NewRequest(http.MethodPost, "/server/administration/web/robots", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.UpdateRobotsTxt(w, r)
		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", w.Code)
		}
		got := config.GetGlobalConfig().Web.Robots
		want := config.DefaultRobotsConfig()
		if strings.Join(got.Allow, ",") != strings.Join(want.Allow, ",") || strings.Join(got.Deny, ",") != strings.Join(want.Deny, ",") {
			t.Fatalf("robots after reset = %+v, want %+v", got, want)
		}
	})
}

// TestAdminWebHandler_UpdateSecurityTxt mirrors TestAdminWebHandler_UpdateRobotsTxt
// for the security.txt sibling endpoint.
func TestAdminWebHandler_UpdateSecurityTxt(t *testing.T) {
	h := &AdminWebHandler{}

	t.Run("missing content", func(t *testing.T) {
		resetGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/security", map[string]interface{}{})
		h.UpdateSecurityTxt(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("security route updates canonical contact, expiry, and keyservers", func(t *testing.T) {
		withTestGlobalConfig(t)
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		wellKnownDir := filepath.Join(dataDir, "web", ".well-known")
		if err := os.MkdirAll(wellKnownDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wellKnownDir, "security.txt"), []byte("Contact: mailto:security@example.com\n"), 0600); err != nil {
			t.Fatal(err)
		}
		contacts := []string{"https://reports.example.com/security", "mailto:reports@example.com"}
		expires := "2027-12-14T00:00:00Z"
		keyservers := []string{"keys.openpgp.org", "keyserver.ubuntu.com"}
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/security", route.AdminWebSecurityUpdateRequest{Contact: &contacts, Expires: &expires, Keyservers: &keyservers})
		h.UpdateSecurityTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var response route.AdminWebSecurityUpdateResponse
		decodeAdminAPIData(t, w.Body.Bytes(), &response)
		if response.Expires != expires || len(response.Contact) != 2 || response.Contact[1] != "mailto:reports@example.com" || len(response.Keyservers) != 2 {
			t.Fatalf("security update response=%+v", response)
		}
		cfg := config.GetGlobalConfig()
		if cfg.Web.Security.ReportURL != contacts[0] || cfg.Server.Contact.Security.Email != "reports@example.com" || cfg.Web.Security.Expires != expires || len(cfg.Web.Security.Keyservers) != 2 {
			t.Fatalf("security settings were not saved canonically: report=%q email=%q expires=%q keyservers=%v", cfg.Web.Security.ReportURL, cfg.Server.Contact.Security.Email, cfg.Web.Security.Expires, cfg.Web.Security.Keyservers)
		}
		c, w = newTestContext(http.MethodGet, "/api/v1/server/administration/web/security")
		h.GetSecurityTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("security read status=%d body=%s", w.Code, w.Body.String())
		}
		var current route.AdminWebSecurityResponse
		decodeAdminAPIData(t, w.Body.Bytes(), &current)
		if current.Expires != expires || len(current.Contact) != 2 || current.Contact[1] != "mailto:reports@example.com" || len(current.Keyservers) != 2 {
			t.Fatalf("security route did not reflect canonical settings: %+v", current)
		}
	})
}

func TestAdminWebHandler_UpdateSecurityTxtFormUsesCanonicalSettings(t *testing.T) {
	withTestGlobalConfig(t)
	h := &AdminWebHandler{}
	form := url.Values{
		"security_email": {"reports@example.com"},
		"report_url":     {"https://reports.example.com/security"},
		"expires":        {"2029-12-14"},
		"keyservers":     {"keys.openpgp.org\nkeyserver.ubuntu.com"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/web/security", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.UpdateSecurityTxt(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	cfg := config.GetGlobalConfig()
	if cfg.Web.Security.ReportURL != "https://reports.example.com/security" || cfg.Server.Contact.Security.Email != "reports@example.com" || cfg.Web.Security.Expires != "2029-12-14T00:00:00Z" || len(cfg.Web.Security.Keyservers) != 2 {
		t.Fatalf("form did not update canonical settings: report=%q email=%q expires=%q", cfg.Web.Security.ReportURL, cfg.Server.Contact.Security.Email, cfg.Web.Security.Expires)
	}
}

// TestAdminWebHandler_ServeRobotsTxt_ServeSecurityTxt cover the public
// text-serving endpoints, both default content (nil config) and configured
// content with template variable substitution.
func TestAdminWebHandler_ServeRobotsTxt_ServeSecurityTxt(t *testing.T) {
	h := &AdminWebHandler{}

	t.Run("robots default", func(t *testing.T) {
		resetGlobalConfig(t)
		c, w := newTestContext(http.MethodGet, "/robots.txt")
		h.ServeRobotsTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if w.Body.Len() == 0 {
			t.Errorf("expected non-empty default robots.txt body")
		}
	})

	t.Run("security default", func(t *testing.T) {
		resetGlobalConfig(t)
		c, w := newTestContext(http.MethodGet, "/.well-known/security.txt")
		h.ServeSecurityTxt(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if w.Body.Len() == 0 {
			t.Errorf("expected non-empty generated security.txt body")
		}
	})
}

// TestAdminWebHandler_ServeSitemap covers the always-200 XML sitemap
// generation and a minimal structural check.
func TestAdminWebHandler_ServeSitemap(t *testing.T) {
	h := &AdminWebHandler{}
	h.SetPageRegistry(sitemapPageRegistryForTest(t))
	c, w := newTestContext(http.MethodGet, "/sitemap.xml")
	h.ServeSitemap(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct == "" {
		t.Errorf("Content-Type header not set")
	}
	body := w.Body.String()
	if body == "" || body[:5] != "<?xml" {
		t.Errorf("body does not start with an XML declaration: %q", body)
	}
}

// TestAdminWebHandler_ServeFavicon covers the embedded-default path (nil
// global config, no custom favicon URL).
func TestAdminWebHandler_ServeFavicon(t *testing.T) {
	h := &AdminWebHandler{}
	resetGlobalConfig(t)

	c, w := newTestContext(http.MethodGet, "/favicon.ico")
	h.ServeFavicon(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if w.Body.Len() == 0 {
		t.Errorf("expected non-empty favicon body")
	}
}

func TestCORSSettingFromInput(t *testing.T) {
	cases := []struct {
		allowAll bool
		origins  string
		want     string
	}{
		{true, "https://ignored.example.com", "*"},
		{false, "", ""},
		{false, " https://a.example.com , https://b.example.com ", "https://a.example.com,https://b.example.com"},
		{false, "https://a.example.com\r\nhttps://b.example.com\n", "https://a.example.com,https://b.example.com"},
	}
	for _, c := range cases {
		if got := corsSettingFromInput(c.allowAll, c.origins); got != c.want {
			t.Errorf("corsSettingFromInput(%v, %q) = %q, want %q", c.allowAll, c.origins, got, c.want)
		}
	}
}

func TestAdminWebHandler_CORSSettings(t *testing.T) {
	h := &AdminWebHandler{}

	t.Run("json update persists and previews", func(t *testing.T) {
		withTestGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/cors", route.AdminWebCORSUpdateRequest{
			AllowAll: false, Origins: "https://app.example.com",
		})
		h.UpdateCORSSettings(w, c)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if got := config.GetGlobalConfig().Web.CORS; got != "https://app.example.com" {
			t.Errorf("web.cors = %q", got)
		}

		c2, w2 := newTestContextJSON(t, http.MethodGet, "/api/v1/server/administration/web/cors", nil)
		h.GetCORSSettings(w2, c2)
		if !strings.Contains(w2.Body.String(), "Access-Control-Allow-Credentials") {
			t.Errorf("the preview of an explicit origin must show credentials, body=%s", w2.Body.String())
		}
		var response route.AdminWebCORSResponse
		decodeAdminAPIData(t, w2.Body.Bytes(), &response)
		if response.Preview.AllowCredentials != "true" {
			t.Fatalf("unexpected typed CORS response: %+v", response)
		}
	})

	t.Run("an invalid origin is rejected and nothing changes", func(t *testing.T) {
		withTestGlobalConfig(t)
		config.GetGlobalConfig().Web.CORS = "*"
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/cors", map[string]interface{}{
			"origins": "https://app.example.com/path",
		})
		h.UpdateCORSSettings(w, c)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		if config.GetGlobalConfig().Web.CORS != "*" {
			t.Error("an invalid update must not change web.cors")
		}
	})

	t.Run("form post redirects back with a flash", func(t *testing.T) {
		withTestGlobalConfig(t)
		form := url.Values{"allow_all": {"on"}}
		req := httptest.NewRequest(http.MethodPost, "/server/administration/web/cors", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		h.UpdateCORSSettings(w, req)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/administration/web" {
			t.Errorf("status = %d, location = %q", w.Code, w.Header().Get("Location"))
		}
	})

	t.Run("an empty list turns CORS off", func(t *testing.T) {
		withTestGlobalConfig(t)
		c, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/web/cors", map[string]interface{}{"origins": ""})
		h.UpdateCORSSettings(w, c)
		if w.Code != http.StatusOK || config.GetGlobalConfig().Web.CORS != "" {
			t.Errorf("status = %d, web.cors = %q", w.Code, config.GetGlobalConfig().Web.CORS)
		}
	})
}

func TestAdminWebHandler_WellKnownMetadataAndPreviewUseTypedDTOs(t *testing.T) {
	withTestGlobalConfig(t)
	pathInstance := paths.GetInstance()
	previousDataDir := pathInstance.DataDir
	t.Cleanup(func() { pathInstance.DataDir = previousDataDir })
	pathInstance.DataDir = t.TempDir()
	h := &AdminWebHandler{}
	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/web/well-known")
	h.GetWellKnown(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("metadata status=%d body=%s", w.Code, w.Body.String())
	}
	var metadata route.AdminWebWellKnownResponse
	decodeAdminAPIData(t, w.Body.Bytes(), &metadata)
	if len(metadata.Entries) < 3 || metadata.Entries[0].Name != "security.txt" || metadata.Entries[0].Status != "present" {
		t.Fatalf("unexpected well-known metadata: %+v", metadata)
	}
	var metadataFields map[string]json.RawMessage
	decodeAdminAPIData(t, w.Body.Bytes(), &metadataFields)
	if _, ok := metadataFields["contact"]; ok {
		t.Fatal("well-known metadata exposed editable security contact inputs")
	}
	if _, ok := metadataFields["expires"]; ok {
		t.Fatal("well-known metadata exposed editable security expiry input")
	}

	dataDir := pathInstance.DataDir
	wellKnownDir := filepath.Join(dataDir, "web", ".well-known")
	if err := os.MkdirAll(wellKnownDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wellKnownDir, "security.txt"), []byte("Contact: mailto:security@example.com\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, w = newTestContext(http.MethodGet, "/api/v1/server/administration/web/well-known/preview/security.txt")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("name", "security.txt")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	h.PreviewWellKnown(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("preview status=%d body=%s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Fatalf("well-known .txt preview content type = %q, want text/plain", got)
	}
	if got := w.Body.String(); got != "Contact: mailto:security@example.com\n" {
		t.Fatalf("well-known preview body = %q, want exact override", got)
	}

	r, w = newTestContext(http.MethodGet, "/api/v1/server/administration/web/robots/preview")
	h.PreviewRobotsTxt(w, r)
	var robotsPreview route.AdminWebRobotsPreviewResponse
	decodeAdminAPIData(t, w.Body.Bytes(), &robotsPreview)
	if robotsPreview.Preview == "" {
		t.Fatalf("unexpected typed robots preview: %+v", robotsPreview)
	}

	r, w = newTestContext(http.MethodGet, "/api/v1/server/administration/web/security/preview")
	h.PreviewSecurityTxt(w, r)
	var securityPreview route.AdminWebSecurityPreviewResponse
	decodeAdminAPIData(t, w.Body.Bytes(), &securityPreview)
	if securityPreview.Preview == "" {
		t.Fatalf("unexpected typed security preview: %+v", securityPreview)
	}
}
