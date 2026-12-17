package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestGetURLDetectionSettingsUsesTypedSettingsEnvelope(t *testing.T) {
	setupAdminContentConfig(t)
	r, w := adminContentJSONRequest(t, http.MethodGet, "/api/v1/server/administration/url/settings", nil)
	GetURLDetectionSettingsAPI(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GetURLDetectionSettingsAPI() = %d %s", w.Code, w.Body.String())
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Settings struct {
				Server struct {
					URLDetection map[string]json.RawMessage `json:"url_detection"`
				} `json:"server"`
				DetectedDomains  json.RawMessage `json:"detected_domains"`
				InferredWildcard json.RawMessage `json:"inferred_wildcard"`
			} `json:"settings"`
			DetectedDomains  json.RawMessage `json:"detected_domains"`
			InferredWildcard json.RawMessage `json:"inferred_wildcard"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("GetURLDetectionSettingsAPI() returned invalid JSON: %v", err)
	}
	if !body.OK || len(body.Data.Settings.Server.URLDetection) == 0 {
		t.Fatalf("GetURLDetectionSettingsAPI() omitted the typed URL settings: %#v", body.Data)
	}
	if len(body.Data.Settings.DetectedDomains) == 0 || len(body.Data.Settings.InferredWildcard) == 0 {
		t.Fatal("GetURLDetectionSettingsAPI() omitted read-only learned URL metadata")
	}
	if len(body.Data.DetectedDomains) != 0 || len(body.Data.InferredWildcard) != 0 {
		t.Fatal("GetURLDetectionSettingsAPI() exposed read-only URL metadata outside data.settings")
	}
}

func TestAdminURLDetectionPageAndForm(t *testing.T) {
	setupAdminContentConfig(t)
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	page := httptest.NewRecorder()
	(&AdminWebHandler{}).ShowURLDetection(page, httptest.NewRequest(http.MethodGet, "/server/administration/url", nil))
	if page.Code != http.StatusOK || renderedTemplate != "admin/admin_url.tmpl" {
		t.Fatalf("URL settings page = %d %q, want 200/admin/admin_url.tmpl", page.Code, renderedTemplate)
	}

	form := url.Values{
		"learning": {"true"}, "min_samples": {"12"}, "sample_window": {"24h"},
		"log_changes": {"true"}, "live_reload": {"false"}, "public_origin": {"https://weather.example.org"},
	}
	request := httptestFormRequest(http.MethodPost, "/server/administration/url", form)
	response := httptest.NewRecorder()
	(&AdminWebHandler{}).SaveURLDetectionForm(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/server/administration/url" {
		t.Fatalf("URL settings form = %d %q", response.Code, response.Header().Get("Location"))
	}
	settings := config.GetGlobalConfig().Server.URLDetection
	if !settings.Learning || settings.MinSamples != 12 || settings.SampleWindow != "24h0m0s" || !settings.LogChanges || settings.LiveReload {
		t.Fatalf("saved URL detection settings = %+v", settings)
	}
	if got := config.GetGlobalConfig().Server.PublicOrigin; got != "https://weather.example.org" {
		t.Fatalf("public origin = %q, want https://weather.example.org", got)
	}
}
