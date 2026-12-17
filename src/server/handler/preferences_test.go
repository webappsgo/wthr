package handler

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

// setPreferencesTestRenderer installs a stub RenderHTML so the HTML branch of
// NegotiateResponse is exercised instead of panicking on a nil func value.
func setPreferencesTestRenderer(t *testing.T) {
	t.Helper()
	orig := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(name))
	}
	t.Cleanup(func() { middleware.RenderHTML = orig })
}

// newPreferencesBrowserRequest builds a request that content negotiation
// classifies as a browser, so the HTML branch is taken.
func newPreferencesBrowserRequest(method, target, body string) *http.Request {
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Accept", "text/html")
	req.Header.Set("User-Agent", "Mozilla/5.0")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

func setPreferencesTestI18n(t *testing.T) {
	t.Helper()
	previous := i18n.GetGlobalI18n()
	service, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded translations: %v", err)
	}
	i18n.SetGlobalI18n(service)
	t.Cleanup(func() { i18n.SetGlobalI18n(previous) })
}

func acceptPreferenceCookies(req *http.Request) {
	req.AddCookie(&http.Cookie{
		Name:  "cookie_consent",
		Value: url.QueryEscape(`{"essential":true,"preferences":true,"analytics":false}`),
	})
}

func TestShowPreferencesRendersPage(t *testing.T) {
	setPreferencesTestRenderer(t)

	h := NewPreferencesHandler(nil)
	req := newPreferencesBrowserRequest(http.MethodGet, "/server/preferences", "")
	rec := httptest.NewRecorder()

	h.ShowPreferences(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("ShowPreferences() status = %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Body.String(); got != "page/preferences.tmpl" {
		t.Fatalf("ShowPreferences() rendered %q, want %q", got, "page/preferences.tmpl")
	}
}

func TestShowPreferencesUsesRegisteredHubPages(t *testing.T) {
	oldRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = oldRenderer })
	registry := route.NewPageRegistry()
	if err := registry.Add(route.Route{Method: http.MethodGet, Kind: route.KindPage, Path: "/server/preferences/sync", Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})}, route.PageMetadata{TitleKey: "preferences.sync.title", DescKey: "preferences.sync.description", Order: 10}); err != nil {
		t.Fatal(err)
	}
	h := NewPreferencesHandler(nil)
	h.SetPageRegistry(registry)
	h.ShowPreferences(httptest.NewRecorder(), newPreferencesBrowserRequest(http.MethodGet, "/server/preferences", ""))
	pages, ok := rendered["preferences_pages"].([]map[string]string)
	if !ok || len(pages) != 1 || pages[0]["Path"] != "/server/preferences/sync" || pages[0]["TitleKey"] != "preferences.sync.title" || pages[0]["DescKey"] != "preferences.sync.description" {
		t.Fatalf("preferences pages = %#v, want the registered sync page metadata", rendered["preferences_pages"])
	}
}

func TestShowPreferencesMarksGPCSignal(t *testing.T) {
	oldRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = oldRenderer })

	req := newPreferencesBrowserRequest(http.MethodGet, "/server/preferences", "")
	req.Header.Set("Sec-GPC", "1")
	NewPreferencesHandler(nil).ShowPreferences(httptest.NewRecorder(), req)
	if received, _ := rendered["gpc_received"].(bool); !received {
		t.Fatal("preferences page did not expose the received GPC signal")
	}
}

func TestSaveCCPAHonorsGPCAndExplicitChoices(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{Server: config.ServerSettings{Privacy: config.PrivacyConfig{Data: config.PrivacyDataConfig{Sold: true}}}}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	handler := NewPreferencesHandler(nil)

	t.Run("GPC cannot be overridden by opt-in", func(t *testing.T) {
		req := newPreferencesBrowserRequest(http.MethodPost, "/server/ccpa", "choice=opt-in")
		req.Header.Set("Sec-GPC", "1")
		rec := httptest.NewRecorder()
		handler.SaveCCPA(rec, req)
		if got := responseCookieValue(rec, "ccpa_opt_out"); got != "true" {
			t.Fatalf("GPC opt-out cookie = %q, want true", got)
		}
	})

	t.Run("explicit opt-in clears opt-out", func(t *testing.T) {
		req := newPreferencesBrowserRequest(http.MethodPost, "/server/ccpa", "choice=opt-in")
		rec := httptest.NewRecorder()
		handler.SaveCCPA(rec, req)
		for _, cookie := range rec.Result().Cookies() {
			if cookie.Name == "ccpa_opt_out" && cookie.MaxAge != -1 {
				t.Fatalf("opt-in cookie = %#v, want deletion", cookie)
			}
		}
	})

	t.Run("unknown choice preserves opt-out", func(t *testing.T) {
		req := newPreferencesBrowserRequest(http.MethodPost, "/server/ccpa", "choice=unknown")
		rec := httptest.NewRecorder()
		handler.SaveCCPA(rec, req)
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("unknown choice changed cookies: %#v", rec.Result().Cookies())
		}
	})
}

func responseCookieValue(rec *httptest.ResponseRecorder, name string) string {
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == name {
			return cookie.Value
		}
	}
	return ""
}

func TestSavePreferencesSetsCookieAndRedirects(t *testing.T) {
	h := NewPreferencesHandler(nil)
	req := newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", "theme=light")
	acceptPreferenceCookies(req)
	req.Header.Set("Referer", "http://example.test/moon")
	req.Host = "example.test"
	rec := httptest.NewRecorder()

	h.SavePreferences(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("SavePreferences() status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	if loc := rec.Header().Get("Location"); loc != "/moon" {
		t.Fatalf("SavePreferences() Location = %q, want %q", loc, "/moon")
	}

	var themeCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == "theme" {
			themeCookie = c
		}
	}
	if themeCookie == nil {
		t.Fatal("SavePreferences() did not set the theme cookie")
	}
	if themeCookie.Value != "light" {
		t.Fatalf("theme cookie = %q, want %q", themeCookie.Value, "light")
	}
}

func TestSavePreferencesDecliningPreferencesDoesNotWritePreferenceCookies(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewPreferencesHandler(nil)
	req := newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", "theme=light&consent_form=1")
	acceptPreferenceCookies(req)
	req.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	rec := httptest.NewRecorder()

	h.SavePreferences(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("SavePreferences() status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	var themeExpired bool
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == "theme" && cookie.MaxAge < 0 {
			themeExpired = true
		}
	}
	if !themeExpired {
		t.Fatal("consent withdrawal did not expire the existing preference cookie")
	}
	if got := rec.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Errorf("Clear-Site-Data = %q", got)
	}
	consentValue := responseCookieValue(rec, "cookie_consent")
	consentJSON, err := url.QueryUnescape(consentValue)
	if err != nil {
		t.Fatalf("decode consent cookie: %v", err)
	}
	var consent GuestConsent
	if err := json.Unmarshal([]byte(consentJSON), &consent); err != nil {
		t.Fatalf("parse consent cookie: %v", err)
	}
	if consent.Preferences {
		t.Fatal("consent cookie retained Preferences after the visitor unchecked it")
	}
	if got := rec.Header().Get("Location"); !strings.Contains(got, "consent_required=1") {
		t.Fatalf("Location = %q, want the consent notice query", got)
	}
}

func TestSaveConsentDeclineExpiresWithdrawnPreferenceCookies(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	request := newPreferencesBrowserRequest(http.MethodPost, "/server/consent", "choice=decline")
	request.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.QueryEscape(`{"essential":true,"preferences":true,"analytics":true}`)})
	request.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	request.AddCookie(&http.Cookie{Name: "lang", Value: "fr"})
	request.AddCookie(&http.Cookie{Name: "wthr_pref_units", Value: "metric"})
	response := httptest.NewRecorder()
	NewPreferencesHandler(nil).SaveConsent(response, request)
	if got := response.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Fatalf("Clear-Site-Data = %q", got)
	}
	expired := map[string]bool{}
	for _, cookie := range response.Result().Cookies() {
		if cookie.MaxAge < 0 {
			expired[cookie.Name] = true
		}
	}
	for _, name := range []string{"theme", "lang", "wthr_pref_units"} {
		if !expired[name] {
			t.Errorf("decline did not expire %s", name)
		}
	}
	if responseCookieValue(response, "cookie_consent") == "" {
		t.Fatal("decline did not persist the essential consent choice")
	}
}

func TestConsentWithdrawalClearsBrowserDataWhenEnabled(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := NewPreferencesHandler(nil)
	request := newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", "consent_form=1&consent_preferences=on")
	request.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.QueryEscape(`{"essential":true,"preferences":true,"analytics":true}`)})
	response := httptest.NewRecorder()
	h.SavePreferences(response, request)
	if got := response.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
		t.Fatalf("Clear-Site-Data = %q, want cache and storage", got)
	}

	cfg.Web.Headers.ClearSiteDataOnConsentWithdrawal = false
	config.SetGlobalConfig(cfg)
	if err := config.WriteSetting("web.headers.clear_site_data_on_consent_withdrawal", false); err != nil {
		t.Fatal(err)
	}
	request = newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", "consent_form=1")
	request.AddCookie(&http.Cookie{Name: "cookie_consent", Value: url.QueryEscape(`{"essential":true,"preferences":true,"analytics":true}`)})
	response = httptest.NewRecorder()
	h.SavePreferences(response, request)
	if got := response.Header().Get("Clear-Site-Data"); got != "" {
		t.Fatalf("Clear-Site-Data = %q, want omitted", got)
	}
}

func TestSavePreferencesDropsInvalidThemeAndRedirects(t *testing.T) {
	h := NewPreferencesHandler(nil)
	req := newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", "theme=sepia")
	req.Header.Set("Accept", "application/json")
	rec := httptest.NewRecorder()

	h.SavePreferences(rec, req)

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("SavePreferences() status = %d, want %d", rec.Code, http.StatusSeeOther)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == "theme" {
			t.Fatalf("invalid theme must not set the theme cookie (got %q)", c.Value)
		}
	}
	if loc := rec.Header().Get("Location"); loc != "/" {
		t.Fatalf("invalid theme redirect = %q, want /", loc)
	}
}

func TestPreferenceExportImportRoundTrip(t *testing.T) {
	setPreferencesTestI18n(t)
	h := NewPreferencesHandler(nil)
	exportReq := httptest.NewRequest(http.MethodGet, "/server/preferences/sync", nil)
	exportReq.Header.Set("Accept", "application/json")
	exportReq.AddCookie(&http.Cookie{Name: "theme", Value: "light"})
	exportReq.AddCookie(&http.Cookie{Name: "lang", Value: "fr"})
	exportReq.AddCookie(&http.Cookie{Name: "cookie_consent", Value: "accepted"})
	exportRec := httptest.NewRecorder()
	h.ExportPreferences(exportRec, exportReq)
	if exportRec.Code != http.StatusOK {
		t.Fatalf("ExportPreferences() status = %d", exportRec.Code)
	}

	var payload struct {
		Data struct {
			URL  string `json:"url"`
			Code string `json:"code"`
		} `json:"data"`
	}
	if err := json.Unmarshal(exportRec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload.Data.URL, "cookie_consent") {
		t.Fatal("export included excluded cookie")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload.Data.Code)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != "lang=fr&theme=light" {
		t.Fatalf("canonical code payload = %q", decoded)
	}

	query := url.Values{"code": {payload.Data.Code}, "theme": {"dark"}}
	importReq := httptest.NewRequest(http.MethodGet, "/server/preferences/sync/import?"+query.Encode(), nil)
	acceptPreferenceCookies(importReq)
	importRec := httptest.NewRecorder()
	h.ImportPreferences(importRec, importReq)
	if importRec.Code != http.StatusSeeOther {
		t.Fatalf("ImportPreferences() status = %d", importRec.Code)
	}
	if got := importRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if importRec.Body.Len() != 0 {
		t.Fatalf("web import response body = %q, want empty", importRec.Body.String())
	}
	cookies := map[string]string{}
	for _, cookie := range importRec.Result().Cookies() {
		cookies[cookie.Name] = cookie.Value
	}
	if cookies["theme"] != "dark" || cookies["lang"] != "fr" {
		t.Fatalf("import cookies = %#v", cookies)
	}
	for _, cookie := range importRec.Result().Cookies() {
		if cookie.Name == "theme" {
			if cookie.Path != "/" || cookie.MaxAge != 31536000 || !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
				t.Fatalf("theme cookie attributes = %#v", cookie)
			}
		}
	}
	if _, exists := cookies["cookie_consent"]; exists {
		t.Fatal("import set excluded cookie")
	}
}

func TestPreferenceCodeFormsAndWeatherUnits(t *testing.T) {
	query := "theme=dark"
	padded := base64.URLEncoding.EncodeToString([]byte(query))
	if got := decodePreferenceCode(padded); got != query {
		t.Fatalf("padded code decoded as %q", got)
	}
	if got := decodePreferenceCode(query); got != query {
		t.Fatalf("plain query decoded as %q", got)
	}
	r := httptest.NewRequest(http.MethodGet, "/?units=metric", nil)
	r.AddCookie(&http.Cookie{Name: "wthr_pref_units", Value: "imperial"})
	if got := preferenceWeatherUnits(r); got != "metric" {
		t.Fatalf("query units = %q, want metric", got)
	}
	r = httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "wthr_pref_units", Value: "metric"})
	if got := preferenceWeatherUnits(r); got != "metric" {
		t.Fatalf("cookie units = %q, want metric", got)
	}
}

func TestPreferenceImportAcceptsSupportedCodeForms(t *testing.T) {
	setPreferencesTestI18n(t)
	h := NewPreferencesHandler(nil)
	query := "theme=light&lang=fr"
	encoded := base64.RawURLEncoding.EncodeToString([]byte(query))
	fullURL := "https://example.test/server/preferences/sync/import?" + query
	tests := []struct {
		name string
		code string
	}{
		{"plain query", query},
		{"unpadded base64url", encoded},
		{"padded base64url", base64.URLEncoding.EncodeToString([]byte(query))},
		{"pasted full URL", fullURL},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			values := url.Values{"code": {tt.code}}
			req := httptest.NewRequest(http.MethodGet, "/server/preferences/sync/import?"+values.Encode(), nil)
			acceptPreferenceCookies(req)
			rec := httptest.NewRecorder()
			h.ImportPreferences(rec, req)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("status = %d, want 303", rec.Code)
			}
			got := map[string]string{}
			for _, cookie := range rec.Result().Cookies() {
				got[cookie.Name] = cookie.Value
			}
			if got["theme"] != "light" || got["lang"] != "fr" {
				t.Fatalf("imported cookies = %#v", got)
			}
		})
	}
}

func TestPreferenceImportFiltersAndKeepsExistingCookies(t *testing.T) {
	setPreferencesTestI18n(t)
	h := NewPreferencesHandler(nil)
	query := url.Values{
		"theme": {"light"}, "lang": {"fr"}, "wthr_pref_units": {"imperial"},
		"cookie_consent": {"accepted"}, "ccpa_opt_out": {"true"}, "wthr_build": {"build"}, "session": {"secret"},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/server/preferences/sync/import?"+query.Encode(), nil)
	req.AddCookie(&http.Cookie{Name: "wthr_pref_units", Value: "metric"})
	rec := httptest.NewRecorder()
	h.ImportPreferences(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("API import status = %d", rec.Code)
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Theme           string            `json:"theme"`
			Prefs           map[string]string `json:"prefs"`
			Applied         []string          `json:"applied"`
			Ignored         []string          `json:"ignored"`
			ConsentRequired bool              `json:"consent_required"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Data.Theme != "dark" || body.Data.Prefs["units"] != "metric" || len(body.Data.Applied) != 0 || !body.Data.ConsentRequired {
		t.Fatalf("import response = %#v", body)
	}
	for _, name := range []string{"theme", "lang", "wthr_pref_units", "cookie_consent", "wthr_build", "session"} {
		found := false
		for _, ignored := range body.Data.Ignored {
			if ignored == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("ignored does not contain %q: %#v", name, body.Data.Ignored)
		}
	}
	for _, ignored := range body.Data.Ignored {
		if ignored == "ccpa_opt_out" {
			t.Fatal("CCPA control field must never appear in ignored")
		}
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == "wthr_pref_units" && cookie.Value != "kelvin" {
			t.Fatalf("invalid pref overwrote existing value: %q", cookie.Value)
		}
	}
}

func TestPreferencesRedirectTarget(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		referer string
		want    string
	}{
		{"explicit redirect field wins", "theme=dark&redirect=/earthquake", "http://example.test/moon", "/earthquake"},
		{"referer path is used when no field", "theme=dark", "http://example.test/moon?zoom=3", "/moon?zoom=3"},
		{"no referer falls back to root", "theme=dark", "", "/"},
		{"cross-host referer is rejected", "theme=dark", "http://evil.example/moon", "/"},
		{"protocol-relative redirect field is rejected", "theme=dark&redirect=//evil.example", "", "/"},
		{"backslash redirect field is rejected", "theme=dark&redirect=/\\evil.example", "", "/"},
		{"non-rooted redirect field is rejected", "theme=dark&redirect=evil.example", "", "/"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := newPreferencesBrowserRequest(http.MethodPost, "/server/preferences", tt.body)
			req.Host = "example.test"
			if tt.referer != "" {
				req.Header.Set("Referer", tt.referer)
			}
			if got := preferencesRedirectTarget(req); got != tt.want {
				t.Fatalf("preferencesRedirectTarget() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDismissAnnouncementAppendsAndDeduplicatesCookie(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Web.CSRF.Enabled = false
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	req := newPreferencesBrowserRequest(http.MethodPost, "/server/announcements/dismiss", "id=notice-1&redirect=%2Fearthquakes")
	req.AddCookie(&http.Cookie{Name: "dismissed_announcements", Value: "notice-1%2Cnotice-2"})
	rec := httptest.NewRecorder()
	NewPreferencesHandler(nil).DismissAnnouncement(rec, req)

	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/earthquakes" {
		t.Fatalf("response = %d, Location %q; want 303 to /earthquakes", rec.Code, rec.Header().Get("Location"))
	}
	value := responseCookieValue(rec, "dismissed_announcements")
	decoded, err := url.QueryUnescape(value)
	if err != nil {
		t.Fatalf("decode dismissal cookie: %v", err)
	}
	if decoded != "notice-1,notice-2" {
		t.Fatalf("dismissal cookie = %q, want existing IDs without duplicates", decoded)
	}
}
