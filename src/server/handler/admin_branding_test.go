package handler

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	serverpkg "github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/util"
)

func setupAdminBrandingConfig(t *testing.T) *config.AppConfig {
	t.Helper()
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("CONFIG_DIR", t.TempDir())
	cfg := &config.AppConfig{}
	cfg.Server.Branding = config.BrandingConfig{Title: "Original", Tagline: "Keep this"}
	cfg.Server.SEO = config.SEOConfig{
		Author:         "Example Org",
		TitleSeparator: " | ",
		OpenGraph:      config.OpenGraphConfig{Enabled: true, Type: "website"},
		Twitter:        config.TwitterCardConfig{Enabled: true, Card: "summary_large_image"},
	}
	cfg.Web.UI.Theme = "light"
	config.ValidateBrandingConfig(cfg)
	config.SetGlobalConfig(cfg)
	return cfg
}

func TestAdminBrandingGetUsesAPIFieldNames(t *testing.T) {
	cfg := setupAdminBrandingConfig(t)
	w := httptest.NewRecorder()
	(&AdminBrandingHandler{}).Get(w, httptest.NewRequest(http.MethodGet, "/branding", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var response struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	var branding map[string]interface{}
	if err := json.Unmarshal(response.Data["branding"], &branding); err != nil {
		t.Fatalf("decode branding: %v", err)
	}
	if branding["title"] != cfg.Server.Branding.Title {
		t.Fatalf("branding title = %#v, response=%s", branding["title"], response.Data["branding"])
	}
	if _, found := branding["Title"]; found {
		t.Fatalf("branding response uses Go field names: %s", response.Data["branding"])
	}
	var web map[string]interface{}
	if err := json.Unmarshal(response.Data["web"], &web); err != nil {
		t.Fatalf("decode web settings: %v", err)
	}
	ui, ok := web["ui"].(map[string]interface{})
	if !ok || ui["accent"] != cfg.Web.UI.Accent || ui["theme"] != cfg.Web.UI.Theme {
		t.Fatalf("web UI settings = %#v, want theme and accent", web["ui"])
	}
}

func TestAdminBrandingUpdateAppliesPartialNestedPatch(t *testing.T) {
	cfg := setupAdminBrandingConfig(t)
	body := `{"branding":{"title":"Updated"},"web":{"ui":{"accent":"#336699"}}}`
	r := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/branding", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	(&AdminBrandingHandler{}).Update(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if cfg.Server.Branding.Title != "Updated" || cfg.Server.Branding.Tagline != "Keep this" || cfg.Server.SEO.Author != "Example Org" || cfg.Web.UI.Theme != "light" || cfg.Web.UI.Accent != "#336699" {
		t.Fatalf("partial update lost or missed settings: branding=%+v seo=%+v ui=%+v", cfg.Server.Branding, cfg.Server.SEO, cfg.Web.UI)
	}
}

func TestAdminBrandingUpdateValidatesPatchShapeAndValues(t *testing.T) {
	t.Run("unknown key", func(t *testing.T) {
		setupAdminBrandingConfig(t)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPatch, "/branding", strings.NewReader(`{"branding":{"unknown":"value"}}`))
		r.Header.Set("Content-Type", "application/json")
		(&AdminBrandingHandler{}).Update(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid accent", func(t *testing.T) {
		setupAdminBrandingConfig(t)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPatch, "/branding", strings.NewReader(`{"web":{"ui":{"accent":"red"}}}`))
		r.Header.Set("Content-Type", "application/json")
		(&AdminBrandingHandler{}).Update(w, r)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("oversized data URI", func(t *testing.T) {
		setupAdminBrandingConfig(t)
		image := base64.StdEncoding.EncodeToString(make([]byte, config.BrandingAssetMaxSize()+1))
		body := `{"branding":{"logo":"data:image/png;base64,` + image + `"}}`
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPatch, "/branding", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		(&AdminBrandingHandler{}).Update(w, r)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
	})
}

func TestAdminBrandingPageRendersSpecUploadFields(t *testing.T) {
	setupAdminBrandingConfig(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		w.WriteHeader(status)
		templates, err := serverpkg.LoadTemplateSet(name)
		if err != nil {
			t.Errorf("load template %s: %v", name, err)
			return
		}
		if err := templates.ExecuteTemplate(w, "base", util.TemplateData(r, data)); err != nil {
			t.Errorf("render %s: %v", name, err)
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/server/administration/branding", nil)
	(&AdminBrandingHandler{}).Show(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	for _, field := range []string{`name="logo_file"`, `name="favicon_file"`, `name="og_image_file"`} {
		if !strings.Contains(w.Body.String(), field) {
			t.Errorf("branding page missing %s", field)
		}
	}
}

func TestAdminBrandingUpdateFormUsesPostRedirectGet(t *testing.T) {
	cfg := setupAdminBrandingConfig(t)
	form := url.Values{
		"title":               {"Form Title"},
		"tagline":             {"Form tagline"},
		"description":         {"Form description"},
		"accent":              {"#336699"},
		"header_content":      {"<p>Welcome</p>"},
		"about_content":       {"About this service"},
		"privacy_content":     {"Privacy details"},
		"footer_content":      {"<p>Contact us</p>"},
		"terms_content":       {"Terms of service"},
		"keywords":            {"weather, forecasts"},
		"author":              {"Example Org"},
		"twitter_handle":      {"example"},
		"twitter_creator":     {"creator"},
		"title_separator":     {" | "},
		"canonical":           {"https://example.test"},
		"noindex":             {"true"},
		"opengraph_enabled":   {"true"},
		"opengraph_type":      {"website"},
		"opengraph_site_name": {"Example"},
		"twitter_enabled":     {"true"},
		"twitter_card":        {"summary"},
		"meta_tags":           {"theme-color=#336699"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/custom-admin/branding", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	(&AdminBrandingHandler{}).Update(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/custom-admin/branding" {
		t.Fatalf("form response = %d %q", w.Code, w.Header().Get("Location"))
	}
	if cfg.Server.Branding.Title != "Form Title" || cfg.Server.Branding.Content.Header.Body != "<p>Welcome</p>" || cfg.Web.UI.Accent != "#336699" {
		t.Fatalf("form branding state = %+v, UI=%+v", cfg.Server.Branding, cfg.Web.UI)
	}
	if cfg.Server.SEO.TwitterHandle != "@example" || cfg.Server.SEO.Twitter.Creator != "@creator" || !cfg.Server.SEO.Noindex || cfg.Server.SEO.MetaTags["theme-color"] != "#336699" {
		t.Fatalf("form SEO state = %+v", cfg.Server.SEO)
	}
}
