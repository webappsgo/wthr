package handler

import (
	"bytes"
	"html/template"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/service"
)

// TestServerPageTemplatesDeclareSharedShell checks every page template,
// including nested user pages, for the PART 16 shared page-shell structure.
func TestServerPageTemplatesDeclareSharedShell(t *testing.T) {
	root := server.GetTemplatesFS()
	templates, err := server.LoadTemplates()
	if err != nil {
		t.Fatalf("load page templates: %v", err)
	}
	data := map[string]interface{}{
		"server": map[string]interface{}{
			"Lang": "en", "Title": "wthr", "Description": "Weather", "Theme": "dark", "ThemeClass": "theme-dark",
			"AccentCSS":     false,
			"ToastDuration": 3, "ToastWarningDuration": 5,
			"Logo": "", "Logo200": "", "Logo50": "", "Tor": map[string]interface{}{"Enabled": false},
			"I2P": map[string]interface{}{"Enabled": false, "Running": false},
		},
		"lang": "en", "user": map[string]interface{}{
			"Email": "", "Role": "guest", "Bio": "", "DisplayName": "", "Language": "en",
			"Location": "", "Timezone": "UTC", "Website": "", "Visibility": "public",
			"CreatedAt": time.Time{}, "UpdatedAt": time.Time{}, "ID": 1, "Phone": "",
			"TwoFactorEnabled": false, "Username": "guest",
		},
		"csrf_token": "test-csrf-token", "available_languages": []interface{}{},
		"operator_about": template.HTML("<p>Operator about extension</p>"),
		"operator_help":  template.HTML("<p>Project help content</p>"),
		"operator_privacy": template.HTML("<p>Operator privacy extension</p>"),
		"operator_terms": template.HTML("<p>Operator terms replacement</p>"),
		"locationCount":    0,
		"Earthquake":       service.Earthquake{ID: "test-event", Time: time.Unix(0, 0), Place: "Test location", Magnitude: 1.0, Tsunami: 0, Status: "reviewed", Type: "earthquake", MagnitudeType: "mb", Alert: "orange"},
		"Earthquakes":      []interface{}{},
		"formatTimestamp":  func(time.Time, string) string { return "formatted time" },
		"timestampRFC3339": func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
	}
	err = fs.WalkDir(root, "template/page", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || path.Ext(name) != ".tmpl" {
			return walkErr
		}
		source, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		if bytes.Contains(source, []byte("{{define ")) {
			return nil
		}
		var rendered bytes.Buffer
		templateName := strings.TrimPrefix(name, "template/")
		if err := templates.ExecuteTemplate(&rendered, templateName, data); err != nil {
			t.Errorf("render %s: %v", name, err)
			return nil
		}
		page := rendered.String()
		if !strings.Contains(page, `/static/css/public.css`) || strings.Contains(page, `/static/css/admin.css`) {
			t.Errorf("%s must load the public stylesheet stack without admin.css", name)
		}
		if strings.Contains(page, "/static/css/accent.css") {
			t.Errorf("%s links to accent.css when no accent stylesheet is configured", name)
		}
		mainTag := regexp.MustCompile(`(?is)<main\b[^>]*>`).FindString(page)
		if strings.Count(page, "<main") != 1 || !regexp.MustCompile(`(?is)\bid="main-content"`).MatchString(mainTag) || !regexp.MustCompile(`(?is)\bclass="[^"]*\bsite-main\b[^"]*"`).MatchString(mainTag) {
			t.Errorf("%s must declare exactly one site-main element with id main-content", name)
		}
		if strings.Count(page, `class="banner-dock"`) != 1 || strings.Index(page, `class="banner-dock"`) > strings.Index(page, `class="nav-checkbox"`) {
			t.Errorf("%s must render one banner dock before the navigation controls", name)
		}
		if strings.Count(page, `class="site-footer"`) != 1 {
			t.Errorf("%s must render exactly one shared site footer", name)
		}
		toastRegion := regexp.MustCompile(`(?is)<div\b[^>]*\bid="toast-container"[^>]*>`).FindString(page)
		for _, attribute := range []string{`role="status"`, `data-toast-duration="3"`, `data-toast-warning-duration="5"`} {
			if !strings.Contains(toastRegion, attribute) {
				t.Errorf("%s toast region must include %s", name, attribute)
			}
		}
		if !regexp.MustCompile(`\baria-label="[^"]+"`).MatchString(toastRegion) {
			t.Errorf("%s toast region must have a non-empty accessible name", name)
		}
		if (name == "template/page/help.tmpl") != strings.Contains(page, "data-install-action") {
			t.Errorf("%s install action must appear only on the Help page", name)
		}
		mainEnd := strings.Index(page, "</main>")
		panelStart := strings.Index(page, `<nav class="nav-panel"`)
		overlayStart := strings.Index(page, `<label class="nav-overlay"`)
		if mainEnd < 0 || panelStart < mainEnd || overlayStart < panelStart {
			t.Errorf("%s must render the mobile navigation panel and overlay after main", name)
		}
		if !strings.Contains(page, `class="nav-checkbox"`) || !strings.Contains(page, `class="nav-toggle"`) {
			t.Errorf("%s must render the shared checkbox and hamburger navigation controls", name)
		}
		checkbox := regexp.MustCompile(`(?is)<input\b[^>]*\bclass="nav-checkbox"[^>]*>`).FindString(page)
		allowedCheckboxAttributes := map[string]bool{"type": true, "id": true, "class": true, "aria-label": true}
		for _, attribute := range regexp.MustCompile(`([a-zA-Z_:][a-zA-Z0-9_:.-]*)\s*=`).FindAllStringSubmatch(checkbox, -1) {
			if !allowedCheckboxAttributes[attribute[1]] {
				t.Errorf("%s navigation checkbox has forbidden %q attribute", name, attribute[1])
			}
			delete(allowedCheckboxAttributes, attribute[1])
		}
		if len(allowedCheckboxAttributes) != 0 {
			t.Errorf("%s navigation checkbox is missing required attributes: %v", name, allowedCheckboxAttributes)
		}
		if strings.Contains(page, "nav-drawer") || strings.Contains(page, "nav-scrim") || strings.Contains(page, "nav-toggle-label") {
			t.Errorf("%s must use the AI.md navigation class names", name)
		}
		if strings.Count(page, "<h1") != 1 || !regexp.MustCompile(`class="[^"]*\bpage-title\b[^"]*"`).MatchString(page) {
			t.Errorf("%s must declare exactly one h1 with class page-title", name)
		}
		if !regexp.MustCompile(`class="[^"]*\bpage-header\b[^"]*"`).MatchString(page) {
			t.Errorf("%s must place its title in the shared page header", name)
		}
		if !regexp.MustCompile(`class="[^"]*\bcontainer\b[^"]*\bcontainer-(sm|md|lg)\b[^"]*"`).MatchString(page) {
			t.Errorf("%s must use one shared container width modifier", name)
		}
		if !strings.Contains(page, `href="#main-content"`) || !strings.Contains(page, `href="#navigation"`) {
			t.Errorf("%s must render both skip links", name)
		}
		if strings.Index(page, `href="#main-content"`) > strings.Index(page, `href="#navigation"`) {
			t.Errorf("%s must render the main-content skip link before the navigation skip link", name)
		}
		if strings.Contains(page, `type="application/json"`) {
			t.Errorf("%s must not embed executable-script data blocks; use escaped data markup", name)
		}
		if !strings.Contains(page, `class="site-header"`) || !strings.Contains(page, `class="site-brand"`) || !strings.Contains(page, `class="nav-links"`) || !strings.Contains(page, `class="site-header-link"`) || !strings.Contains(page, `class="site-header-actions"`) {
			t.Errorf("%s must render the shared public header and navigation", name)
		}
		if strings.Contains(page, `class="navbar-brand"`) || strings.Contains(page, `class="navbar-link"`) || strings.Contains(page, `class="header-actions"`) {
			t.Errorf("%s uses a legacy header vocabulary in place of the AI.md names", name)
		}
		for _, script := range regexp.MustCompile(`(?is)<script\b([^>]*)>(.*?)</script>`).FindAllStringSubmatch(page, -1) {
			attrs, body := script[1], strings.TrimSpace(script[2])
			if body != "" && !regexp.MustCompile(`(?i)type=["']application/ld\+json["']`).MatchString(attrs) {
				t.Errorf("%s must not render inline executable script bodies", name)
			}
		}
		if regexp.MustCompile(`(?i)\sstyle\s*=|\son[a-z]+\s*=`).MatchString(page) {
			t.Errorf("%s must not render inline styles or event handlers", name)
		}
		for _, form := range regexp.MustCompile(`(?is)<form\b[^>]*>.*?</form>`).FindAllString(page, -1) {
			post := regexp.MustCompile(`(?i)\bmethod=["']?post`).MatchString(form)
			action := regexp.MustCompile(`(?i)\baction=["']([^"']*)["']`).FindStringSubmatch(form)
			internalPost := action == nil || strings.HasPrefix(action[1], "/")
			if post && internalPost && !strings.Contains(form, `name="csrf_token"`) {
				t.Errorf("%s renders a POST form without a CSRF token", name)
			}
			for _, control := range regexp.MustCompile(`(?is)<(input|select|textarea)\b([^>]*)>`).FindAllStringSubmatch(form, -1) {
				attrs := control[2]
				if regexp.MustCompile(`(?i)\btype=["']?(hidden|submit|button|reset|image)\b`).MatchString(attrs) || regexp.MustCompile(`(?i)\baria-label\s*=`).MatchString(attrs) {
					continue
				}
				id := regexp.MustCompile(`(?i)\bid=["']([^"']+)["']`).FindStringSubmatch(attrs)
				if id != nil && strings.Contains(form, `for="`+id[1]+`"`) {
					continue
				}
				position := strings.Index(form, control[0])
				labelStart := strings.LastIndex(form[:position], "<label")
				labelEnd := strings.LastIndex(form[:position], "</label>")
				if labelStart <= labelEnd {
					t.Errorf("%s renders a form control without an associated label", name)
				}
			}
		}
		if strings.Contains(strings.ToLower(page), `href="javascript:`) || strings.Contains(strings.ToLower(page), `action="javascript:`) {
			t.Errorf("%s must not use javascript: URLs", name)
		}
		if strings.Contains(page, "<table") {
			if !strings.Contains(page, `class="data-table"`) && !strings.Contains(page, " data-table") {
				t.Errorf("%s tables must use the shared data-table class", name)
			}
			if !strings.Contains(page, "<thead") {
				t.Errorf("%s tables must have a thead", name)
			}
			if !strings.Contains(page, "table-wrapper") {
				t.Errorf("%s tables must be inside a table-wrapper", name)
			}
		}
		for _, match := range regexp.MustCompile(`<section\b[^>]*class="[^"]*\bsection-card\b[^"]*"[^>]*aria-labelledby="([^"]+)"[^>]*>([\s\S]*?)</section>`).FindAllStringSubmatch(page, -1) {
			heading := regexp.MustCompile(`<h[1-6]\b[^>]*id="([^"]+)"`).FindStringSubmatch(match[2])
			if heading == nil || heading[1] != match[1] {
				t.Errorf("%s has a section card whose aria-labelledby does not match its heading", name)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk page templates: %v", err)
	}
	serverData := data["server"].(map[string]interface{})
	for _, lang := range []string{"ar", "de", "en", "es", "fr", "it", "ja", "zh"} {
		serverData["Lang"] = lang
		var rendered bytes.Buffer
		if err := templates.ExecuteTemplate(&rendered, "page/about.tmpl", data); err != nil {
			t.Fatalf("render About page for %s: %v", lang, err)
		}
		if !strings.Contains(rendered.String(), `<a href="https://db-ip.com/">IP Geolocation by DB-IP</a>`) {
			t.Errorf("About page for %s is missing the verbatim DB-IP attribution", lang)
		}
	}
}

func TestEveryTemplateMainUsesSharedSiteMainLandmark(t *testing.T) {
	root := server.GetTemplatesFS()
	mainTag := regexp.MustCompile(`(?is)<main\b[^>]*>`)
	if err := fs.WalkDir(root, "template", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || path.Ext(name) != ".tmpl" {
			return walkErr
		}
		source, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		matches := mainTag.FindAll(source, -1)
		for _, tag := range matches {
			if !regexp.MustCompile(`(?is)\bid="main-content"`).Match(tag) || !regexp.MustCompile(`(?is)\bclass="[^"]*\bsite-main\b[^"]*"`).Match(tag) {
				t.Errorf("%s has a main landmark without id=main-content and class=site-main: %s", name, tag)
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("walk templates: %v", err)
	}
}

func TestHeadUsesLocaleDirectionAndThemeColor(t *testing.T) {
	templates, err := server.LoadTemplates()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	translations := i18n.GetGlobalI18n()
	if translations == nil {
		t.Fatal("embedded translations are unavailable")
	}
	templates = templates.Funcs(template.FuncMap{
		"t": func(lang, key string) string { return translations.T(lang, key) },
	})
	for _, test := range []struct {
		name      string
		lang      string
		theme     string
		wantDir   string
		wantColor string
	}{
		{name: "English dark", lang: "en", theme: "theme-dark", wantDir: `dir="ltr"`, wantColor: `content="#282a36"`},
		{name: "Arabic light", lang: "ar", theme: "theme-light", wantDir: `dir="rtl"`, wantColor: `content="#ffffff"`},
		{name: "Arabic automatic", lang: "ar", theme: "theme-auto", wantDir: `dir="rtl"`, wantColor: `media="(prefers-color-scheme: light)"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := map[string]interface{}{
				"lang": test.lang,
				"server": map[string]interface{}{
					"Lang": test.lang, "ThemeClass": test.theme, "Title": "wthr",
				},
			}
			var rendered bytes.Buffer
			if err := templates.ExecuteTemplate(&rendered, "head", data); err != nil {
				t.Fatalf("render head: %v", err)
			}
			page := rendered.String()
			if !strings.Contains(page, test.wantDir) {
				t.Errorf("head does not contain locale direction %s", test.wantDir)
			}
			if !strings.Contains(page, test.wantColor) {
				t.Errorf("head does not contain theme color rule %s", test.wantColor)
			}
		})
	}
}
