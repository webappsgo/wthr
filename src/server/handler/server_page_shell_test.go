package handler

import (
	"bytes"
	"html/template"
	"io/fs"
	"net/http/httptest"
	"path"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func TestAdminHeaderShowsCurrentUsernameWithoutOpeningProfileMenu(t *testing.T) {
	header, err := fs.ReadFile(server.GetTemplatesFS(), "template/partial/admin/header.tmpl")
	if err != nil {
		t.Fatalf("read admin header template: %v", err)
	}
	source := string(header)
	topbarEnd := strings.Index(source, "</header>")
	if topbarEnd < 0 {
		t.Fatal("admin topbar has no closing header")
	}
	topbar := source[:topbarEnd]
	avatarStart := strings.Index(topbar, `<summary class="avatar admin-account"`)
	if avatarStart < 0 {
		t.Fatal("admin profile menu summary is missing")
	}
	avatarEnd := strings.Index(topbar[avatarStart:], "</summary>")
	if avatarEnd < 0 || !strings.Contains(topbar[avatarStart:avatarStart+avatarEnd], "{{.admin_username}}") {
		t.Fatal("current administrator username is hidden inside the collapsed profile menu")
	}
}

func TestDocumentationLinksUseRepositoryFallback(t *testing.T) {
	root := server.GetTemplatesFS()
	for _, name := range []string{
		"template/page/api_docs.tmpl",
		"template/partial/footer.tmpl",
		"template/partial/admin/footer.tmpl",
	} {
		source, err := fs.ReadFile(root, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if !strings.Contains(string(source), "https://github.com/webappsgo/wthr/tree/main/docs") {
			t.Errorf("%s does not link to the accessible repository documentation", name)
		}
	}
}

func TestAdminDashboardUsesSharedResponsivePanelGrid(t *testing.T) {
	root := server.GetTemplatesFS()
	dashboard, err := fs.ReadFile(root, "template/admin/admin.tmpl")
	if err != nil {
		t.Fatalf("read admin dashboard template: %v", err)
	}
	markup := string(dashboard)
	if strings.Count(markup, `class="panel"`) != 4 || !strings.Contains(markup, `class="grid"`) || strings.Contains(markup, `stat-card`) {
		t.Fatalf("dashboard must use four shared panels in a grid, got %s", markup)
	}
	static := server.GetStaticFS()
	components, err := fs.ReadFile(static, "static/css/components.css")
	if err != nil {
		t.Fatalf("read shared component stylesheet: %v", err)
	}
	admin, err := fs.ReadFile(static, "static/css/admin.css")
	if err != nil {
		t.Fatalf("read admin page stylesheet: %v", err)
	}
	if !strings.Contains(string(components), ".panel {") || !strings.Contains(string(components), ".panel-header {") || !strings.Contains(string(components), ".panel-body {") {
		t.Fatal("shared panel styles are missing")
	}
	if !strings.Contains(string(admin), ".page-dashboard") || !strings.Contains(string(admin), "--grid-min: 20rem") {
		t.Fatal("dashboard panel grid must use the specified 20rem minimum")
	}
}

func TestTermsPageIncludesRequiredDefaultSections(t *testing.T) {
	source, err := fs.ReadFile(server.GetTemplatesFS(), "template/page/terms.tmpl")
	if err != nil {
		t.Fatalf("read terms template: %v", err)
	}
	for _, key := range []string{
		"terms.acceptance_title", "terms.account_title", "terms.acceptable_use_title",
		"terms.content_title", "terms.termination_title", "terms.liability_title",
		"terms.changes_title", "terms.governing_law_title",
	} {
		if !strings.Contains(string(source), key) {
			t.Errorf("terms template is missing required section %s", key)
		}
	}
}

func TestAdminFirewallAndBlockedIPTemplatesFollowRouteContracts(t *testing.T) {
	firewallTemplate, err := server.LoadTemplateSet("admin/admin_firewall.tmpl")
	if err != nil {
		t.Fatalf("load firewall template: %v", err)
	}
	firewallData := map[string]interface{}{
		"lang": "en", "admin_path": "/server/administration",
		"Links": []map[string]string{{"href": "/server/administration/security/allowlist", "label": "Allowlist"}},
	}
	var firewallOutput bytes.Buffer
	if err := firewallTemplate.ExecuteTemplate(&firewallOutput, "content", firewallData); err != nil {
		t.Fatalf("render firewall template: %v", err)
	}
	if strings.Contains(firewallOutput.String(), "<form") || !strings.Contains(firewallOutput.String(), `href="/server/administration/security/allowlist"`) {
		t.Fatalf("firewall overview must be read-only and render its management links: %s", firewallOutput.String())
	}

	blockedTemplate, err := server.LoadTemplateSet("admin/admin_blocked_ips.tmpl")
	if err != nil {
		t.Fatalf("load blocked IP template: %v", err)
	}
	blockedData := map[string]interface{}{
		"lang": "en", "admin_path": "/server/administration", "csrf_token": "csrf",
		"Blocks":  []blockedIPPageRecord{{Block: route.IPBlock{IP: "203.0.113.10", Type: "permanent", Reason: "manual"}, Path: "203.0.113.10", Active: true}},
		"History": []blockedIPPageRecord{}, "Block": nil,
	}
	var blockedOutput bytes.Buffer
	if err := blockedTemplate.ExecuteTemplate(&blockedOutput, "content", blockedData); err != nil {
		t.Fatalf("render blocked IP template: %v", err)
	}
	for _, expected := range []string{
		`action="/server/administration/security/blocked-ips"`,
		`action="/server/administration/security/blocked-ips/bulk"`,
		`name="csrf_token"`, `name="duration"`, `name="ip"`,
	} {
		if !strings.Contains(blockedOutput.String(), expected) {
			t.Errorf("blocked IP template omitted %q: %s", expected, blockedOutput.String())
		}
	}
}

func TestAuthenticationPagesUseSharedPublicShellComponents(t *testing.T) {
	root := server.GetTemplatesFS()
	for _, name := range []string{
		"template/page/login.tmpl", "template/page/register.tmpl",
		"template/page/external_username.tmpl", "template/page/saml_post_logout_response.tmpl",
	} {
		source, err := fs.ReadFile(root, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(source)
		if !strings.Contains(text, `class="section-card"`) {
			t.Errorf("%s must place its form inside a shared section card", name)
		}
		if strings.Contains(text, `login-container`) || strings.Contains(text, `register-container`) {
			t.Errorf("%s uses an auth-specific wrapper instead of shared page classes", name)
		}
		buttons := regexp.MustCompile(`(?s)<button\b[^>]*type="submit"[^>]*>`).FindAllString(text, -1)
		for _, button := range buttons {
			classes := regexp.MustCompile(`\bclass="([^"]*)"`).FindStringSubmatch(button)
			if len(classes) != 2 || !containsClass(classes[1], "btn") {
				t.Errorf("%s submit button omits the shared .btn class: %s", name, button)
			}
		}
	}
}

func TestSetupAndSAMLCompletionPagesUseSharedSectionCards(t *testing.T) {
	root := server.GetTemplatesFS()
	for _, name := range []string{
		"template/page/setup_admin.tmpl", "template/page/setup_api_token.tmpl",
		"template/page/setup_complete.tmpl", "template/page/setup_security.tmpl",
		"template/page/setup_server_config.tmpl", "template/page/setup_services.tmpl",
		"template/page/saml_api_complete.tmpl",
	} {
		source, err := fs.ReadFile(root, name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		text := string(source)
		if !strings.Contains(text, `class="section-card`) {
			t.Errorf("%s must place its page content in shared section cards", name)
		}
		if !strings.Contains(text, `aria-labelledby=`) {
			t.Errorf("%s section card must be labelled by its heading", name)
		}
	}
}

func containsClass(classes, want string) bool {
	for _, class := range strings.Fields(classes) {
		if class == want {
			return true
		}
	}
	return false
}

// TestServerPageTemplatesDeclareSharedShell checks every page template,
// including nested user pages, for the PART 16 shared page-shell structure.
func TestServerPageTemplatesDeclareSharedShell(t *testing.T) {
	translations, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded translations: %v", err)
	}

	root := server.GetTemplatesFS()
	data := map[string]interface{}{
		"server": map[string]interface{}{
			"Lang": "en", "Title": "wthr", "Description": "Weather", "Theme": "dark", "ThemeClass": "theme-dark",
			"BuildDate":     "2025-12-04T13:05:13Z",
			"AccentCSS":     false,
			"ToastDuration": 3, "ToastWarningDuration": 5,
			"Logo": "", "Logo200": "", "Logo50": "", "Tor": map[string]interface{}{
				"Enabled": true, "Running": true, "Expose": true,
				"OnionAddress": "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.onion",
			},
			"I2P": map[string]interface{}{"Enabled": false, "Running": false},
		},
		"lang": "en", "user": map[string]interface{}{
			"Email": "", "Role": "guest", "Bio": "", "DisplayName": "", "Language": "en",
			"Location": "", "Timezone": "UTC", "Website": "", "Visibility": "public",
			"CreatedAt": time.Time{}, "UpdatedAt": time.Time{}, "ID": 1, "Phone": "",
			"TwoFactorEnabled": false, "Username": "guest", "AvatarURL": "",
		},
		"cancel_url": "/",
		"csrf_token": "test-csrf-token", "available_languages": []i18n.LanguageSpec{{Code: "en", NativeName: "English"}},
		"SignedInRegularUser": false, "AdminSignedIn": false, "registrationPublic": false,
		"user_notifications_available": false, "user_notifications": []interface{}{},
		"user_unread_notification_count": 0,
		"health": publicHealthResponse{
			Project: publicHealthProject{Name: "wthr", Description: "Weather"},
			Status:  "healthy", Timestamp: "2026-01-15T10:30:00Z",
			DegradedReasons: []string{"server_token_invalid", "config_conflict"},
		},
		"health_check_rows": []healthCheckRow{
			{Label: "🌍 GeoIP country", Class: "status-ok", Icon: "✅", Text: "OK"},
			{Label: "🛡️ Blocklist: ads", Class: "status-warning", Icon: "⚠️", Text: "Degraded"},
		},
		"health_stats": map[string]string{
			"requests_total": "1,234", "requests_24h": "56", "active_connections": "7",
		},
		"health_status_class": "status-ok", "health_status_text": "All Systems Operational",
		"health_timestamp_display":  "January 15, 2026 at 10:30:00 UTC",
		"health_build_date_display": "January 15, 2026 at 10:30:00 UTC",
		"health_refresh_url":        "/server/healthz",
		"i2p": map[string]interface{}{
			"Show": true, "Expose": true,
			"Address": "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.b32.i2p",
		},
		"operator_about":       template.HTML("<p>Operator about extension</p>"),
		"operator_help":        template.HTML("<p>Project help content</p>"),
		"operator_privacy":     template.HTML("<p>Operator privacy extension</p>"),
		"operator_terms":       template.HTML("<p>Operator terms replacement</p>"),
		"Privacy":              config.DefaultPrivacyConfig(),
		"DataUsage":            "Weather data is used to provide forecasts.",
		"AnalyticsDescription": "Analytics are disabled.",
		"TrackingEnabled":      false,
		"ConsentPreferences":   false,
		"ConsentAnalytics":     false,
		"CCPAOptedOut":         false,
		"DPOEmail":             "",
		"DPOName":              "",
		"GPCReceived":          false,
		"locationCount":        0,
		"Earthquake":           service.Earthquake{ID: "test-event", Time: time.Unix(0, 0), Place: "Test location", Magnitude: 1.0, Tsunami: 0, Status: "reviewed", Type: "earthquake", MagnitudeType: "mb", Alert: "orange"},
		"Earthquakes":          []interface{}{},
		"formatTimestamp":      func(interface{}, string) string { return "formatted time" },
		"formatBuildDatetime":  func(...string) string { return "formatted build time" },
		"timestampRFC3339":     func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
	}
	privacy := config.DefaultPrivacyConfig()
	privacy.Data.Sold = false
	data["Privacy"] = privacy
	data["display_name"] = "Test identity provider"
	data["PasswordPolicy"] = map[string]interface{}{
		"security.password.min_length": 8, "security.password.require_uppercase": false,
		"security.password.require_lowercase": false, "security.password.require_number": false,
		"security.password.require_special": false, "security.password.max_age_days": 0,
		"security.password.history_count": 0,
	}
	data["latest"] = map[string]bool{}
	err = fs.WalkDir(root, "template/page", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() || path.Ext(name) != ".tmpl" {
			return walkErr
		}
		source, err := fs.ReadFile(root, name)
		if err != nil {
			return err
		}
		if !bytes.Contains(source, []byte(`{{define "content"}}`)) {
			t.Errorf("%s must define content for the selected shared layout", name)
			return nil
		}
		pageName := strings.TrimPrefix(name, "template/")
		funcs := template.FuncMap{
			"t": func(lang, key string) string { return translations.T(lang, key) },
		}
		templates, err := server.LoadTemplateSetWithFuncs(pageName, funcs)
		if err != nil {
			t.Errorf("load %s: %v", name, err)
			return nil
		}
		var rendered bytes.Buffer
		data["page"] = strings.TrimSuffix(path.Base(pageName), ".tmpl")
		data["admin_page_css"] = server.IsAdminPageTemplate(pageName)
		if err := templates.ExecuteTemplate(&rendered, "base", data); err != nil {
			t.Errorf("render %s: %v", name, err)
			return nil
		}
		markup := rendered.String()
		if !server.IsAdminPageTemplate(pageName) {
			footerStart := strings.Index(markup, `<footer class="site-footer">`)
			if footerStart < 0 {
				t.Errorf("render %s: public footer is missing", name)
			} else if footerEnd := strings.Index(markup[footerStart:], `</footer>`); footerEnd < 0 {
				t.Errorf("render %s: public footer is not closed", name)
			} else {
				footer := markup[footerStart : footerStart+footerEnd]
				for _, label := range []string{"About", "Privacy", "Terms", "Help", "API", "Preferences", "English"} {
					if !strings.Contains(footer, label) {
						t.Errorf("render %s: footer omits %q", name, label)
					}
				}
				for _, class := range []string{"footer-onion", "footer-i2p"} {
					rowStart := strings.Index(footer, `class="`+class+`"`)
					if rowStart < 0 {
						t.Errorf("render %s: footer omits address row %q", name, class)
						continue
					}
					row := footer[rowStart:]
					rowEnd := strings.Index(row, "</p>")
					if rowEnd < 0 || strings.Index(row[:rowEnd], "<a ") > strings.Index(row[:rowEnd], "<code") || strings.Index(row[:rowEnd], "<code") > strings.Index(row[:rowEnd], "<button") {
						t.Errorf("render %s: address row %q must order icon, address and copy control inline", name, class)
					}
				}
			}
		}
		if pageName == "page/healthz.tmpl" {
			for _, required := range []string{
				`<div class="status-banner status-ok">`,
				`<span class="status status-ok">✅ OK</span>`,
				`<span class="status status-warning">⚠️ Degraded</span>`,
				`<dl class="info-list stats-grid">`,
				`data-health-refresh`,
				`href="/server/healthz"`,
				`>Refresh</a>`,
				`<time datetime="2026-01-15T10:30:00Z">`,
				`Degraded reasons`, `Operator token`, `Conflicting legacy settings`,
			} {
				if !strings.Contains(markup, required) {
					t.Errorf("render healthz: missing required markup %q", required)
				}
			}
			if strings.Contains(markup, "health.check.unknown") {
				t.Error("render healthz: unknown health-check translation is visible")
			}
			if strings.Contains(markup, `class="auto-refresh"`) {
				t.Error("render healthz: JavaScript-only countdown must not appear in server HTML")
			}
		}
		if pageName == "page/about.tmpl" {
			if !strings.Contains(markup, `class="footer-onion"`) || !strings.Contains(markup, "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.onion") {
				t.Error("about page footer must display the published Tor address with its access-guidance link")
			}
			if !strings.Contains(markup, `class="footer-i2p"`) || !strings.Contains(markup, "abcdefghijklmnopqrstuvwxyz234567abcdefghijklmnopqrstuvwxyz234567.b32.i2p") {
				t.Error("about page footer must display the published I2P address with its access-guidance link")
			}
			if strings.Count(markup, "IP Geolocation by DB-IP") != 1 {
				t.Error("about page must render the canonical DB-IP attribution exactly once")
			}
			data["SignedInRegularUser"] = true
			var signedIn bytes.Buffer
			if err := templates.ExecuteTemplate(&signedIn, "base", data); err != nil {
				t.Errorf("render signed-in shell: %v", err)
			} else {
				markup := signedIn.String()
				for _, expected := range []string{`href="/users/security"`, `href="/users/tokens"`, `href="/server/preferences"`, `href="/server/help"`} {
					if !strings.Contains(markup, expected) {
						t.Errorf("signed-in regular-user header is missing %s", expected)
					}
				}
				if strings.Contains(markup, `href="/server/auth/login"`) || strings.Contains(markup, `href="/server/auth/register"`) {
					t.Error("signed-in regular-user header still shows guest authentication links")
				}
			}
			data["SignedInRegularUser"] = false
		}
		if pageName == "page/privacy.tmpl" {
			if !strings.Contains(markup, "Data Storage and Sharing") || strings.Count(markup, "Third-Party Services") != 1 {
				t.Error("privacy page must distinguish storage/sharing from the third-party services section")
			}
			if !strings.Contains(markup, "This service does not store personal data on the server.") && !strings.Contains(markup, "Data processed by this service is stored on the server.") {
				t.Error("privacy page must render the configured server storage statement")
			}
			notice := regexp.MustCompile(`(?s)<section[^>]*id="ccpa-notice"[^>]*>.*?</section>`).FindString(rendered.String())
			if notice == "" {
				t.Errorf("%s must render the CCPA notice when data is not sold", name)
			} else if !strings.Contains(notice, "We do not sell your personal information.") {
				t.Errorf("%s CCPA notice has incorrect disclosure text: %s", name, notice)
			}
		}
		page := rendered.String()
		if data["admin_page_css"] == true {
			if !strings.Contains(page, `/static/css/admin.css`) {
				t.Errorf("%s must load the admin stylesheet stack", name)
			}
		} else if !strings.Contains(page, `/static/css/public.css`) || strings.Contains(page, `/static/css/admin.css`) {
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
		footerEnd := strings.Index(page, "</footer>")
		panelStart := strings.Index(page, `<nav class="nav-panel"`)
		overlayStart := strings.Index(page, `<label class="nav-overlay"`)
		if mainEnd < 0 || footerEnd < mainEnd || panelStart < footerEnd || overlayStart < panelStart {
			t.Errorf("%s must render the mobile navigation panel and overlay after the footer", name)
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
		templates, err := server.LoadTemplateSet("page/about.tmpl")
		if err != nil {
			t.Fatalf("load About page for %s: %v", lang, err)
		}
		if err := templates.ExecuteTemplate(&rendered, "base", data); err != nil {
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
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{BaseURL: "/edge"}})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	templates, err := server.LoadTemplateSet("page/about.tmpl")
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	translations, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded translations: %v", err)
	}
	templates = templates.Funcs(template.FuncMap{
		"t":    func(lang, key string) string { return translations.T(lang, key) },
		"path": func(value string) string { return util.OriginRelativePath(config.GetGlobalConfig(), value) },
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
				"lang": test.lang, "page": "about", "current_url": "/server/about",
				"robots": "noindex,nofollow", "gpc_opt_out": false,
				"server": map[string]interface{}{
					"Lang": test.lang, "ThemeClass": test.theme, "Title": "wthr", "Tagline": "Weather",
					"Description": "Weather forecasts", "Version": "test", "BuildDate": "unknown",
					"GitOrg": "webappsgo", "GitRepo": "wthr", "ToastDuration": 3, "ToastWarningDuration": 5,
					"Tor": map[string]interface{}{"Enabled": false},
					"I2P": map[string]interface{}{"Enabled": false},
				},
				"user":       map[string]interface{}{"Role": "guest", "Username": "guest"},
				"csrf_token": "", "available_languages": []interface{}{},
				"SignedInRegularUser": false, "AdminSignedIn": false, "registrationPublic": false,
				"user_notifications_available": false, "user_notifications": []interface{}{},
				"user_unread_notification_count": 0, "admin_page_css": false,
				"formatBuildDatetime": func(...string) string { return "" },
			}
			var rendered bytes.Buffer
			if err := templates.ExecuteTemplate(&rendered, "base", data); err != nil {
				t.Fatalf("render page shell: %v", err)
			}
			page := rendered.String()
			if !strings.Contains(page, test.wantDir) {
				t.Errorf("head does not contain locale direction %s", test.wantDir)
			}
			if !strings.Contains(page, test.wantColor) {
				t.Errorf("head does not contain theme color rule %s", test.wantColor)
			}
			for _, want := range []string{
				`name="wthr-service-worker" content="/edge/sw.js"`,
				`name="wthr-notifications-page" content="/edge/users/notifications"`,
				`name="wthr-notifications-websocket" content="/edge/users/notifications/ws"`,
			} {
				if !strings.Contains(page, want) {
					t.Errorf("head does not contain baseurl-prefixed route metadata %s", want)
				}
			}
		})
	}
}

func TestExternalUsernameRespectsProviderUsernamePolicy(t *testing.T) {
	templates, err := server.LoadTemplateSet("page/external_username.tmpl")
	if err != nil {
		t.Fatalf("load external username template: %v", err)
	}
	translations, err := i18n.NewEmbeddedI18n("en")
	if err != nil {
		t.Fatalf("load embedded translations: %v", err)
	}
	templates = templates.Funcs(template.FuncMap{
		"t":    func(lang, key string) string { return translations.T(lang, key) },
		"path": func(value string) string { return value },
	})

	render := func(data map[string]interface{}) string {
		t.Helper()
		var output bytes.Buffer
		if err := templates.ExecuteTemplate(&output, "content", data); err != nil {
			t.Fatalf("render external username content: %v", err)
		}
		return output.String()
	}
	baseData := map[string]interface{}{
		"lang": "en", "title": "Choose your username", "username": "suggested-name",
		"csrf_token": "csrf", "server": map[string]interface{}{"Lang": "en"},
	}

	editable := render(map[string]interface{}{
		"lang": baseData["lang"], "title": baseData["title"], "username": baseData["username"],
		"csrf_token": baseData["csrf_token"], "server": baseData["server"], "AllowCustomUsername": true,
	})
	editableInput := regexp.MustCompile(`<input\b[^>]*\bname="username"[^>]*>`).FindString(editable)
	if editableInput == "" || strings.Contains(editableInput, "readonly") {
		t.Fatal("custom username policy did not leave the username field editable")
	}

	readOnly := render(map[string]interface{}{
		"lang": baseData["lang"], "title": baseData["title"], "username": baseData["username"],
		"csrf_token": baseData["csrf_token"], "server": baseData["server"], "AllowCustomUsername": false,
	})
	if !strings.Contains(readOnly, `name="username"`) || !strings.Contains(readOnly, `value="suggested-name" autocomplete="username" readonly`) {
		t.Fatal("disabled custom usernames did not render the suggested value as read-only")
	}

	blocked := render(map[string]interface{}{
		"lang": baseData["lang"], "title": baseData["title"], "username": "",
		"csrf_token": baseData["csrf_token"], "server": baseData["server"],
		"AllowCustomUsername": false, "UsernameBlocked": true,
	})
	if !strings.Contains(blocked, translations.T("en", "auth.external_username.blocked_contact_admin")) || strings.Contains(blocked, `<form`) || strings.Contains(blocked, `name="username"`) {
		t.Fatal("blocked username policy must show the contact-admin message without a username form")
	}
}

func TestTemplateIdentityFlagsUseTrustedSessionContext(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	request := httptest.NewRequest("GET", "/", nil)
	request = request.WithContext(reqctx.SetValue(request.Context(), "user", &model.User{Role: "user"}))
	request = request.WithContext(reqctx.SetValue(request.Context(), "auth_method", "session"))
	data := util.TemplateData(request, map[string]interface{}{"SignedInRegularUser": false, "AdminSignedIn": true})
	if data["SignedInRegularUser"] != true || data["AdminSignedIn"] != false {
		t.Fatalf("regular-user template flags = (%v, %v), want (true, false)", data["SignedInRegularUser"], data["AdminSignedIn"])
	}

	request = httptest.NewRequest("GET", "/", nil)
	request = request.WithContext(reqctx.SetValue(request.Context(), "user", &model.User{Role: "admin"}))
	data = util.TemplateData(request, map[string]interface{}{})
	if data["SignedInRegularUser"] != false {
		t.Fatalf("admin user context set SignedInRegularUser = %v, want false", data["SignedInRegularUser"])
	}
}
