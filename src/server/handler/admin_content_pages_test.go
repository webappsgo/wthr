package handler

import (
	"context"
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
)

func TestContentPageTemplateDataCoversConfiguredPageTypes(t *testing.T) {
	for _, test := range []struct {
		name    string
		content interface{}
		wantKey string
		want    string
	}{
		{name: "operator string", content: route.AdminOperatorPage{Format: "markdown", Body: "About"}, wantKey: "page_body", want: "About"},
		{name: "operator language map", content: route.AdminOperatorPage{Body: map[string]interface{}{"default": "Default text"}}, wantKey: "page_body", want: "Default text"},
		{name: "help", content: route.AdminHelpPage{Content: "Help text", Format: "markdown"}, wantKey: "page_body", want: "Help text"},
		{name: "contact", content: route.AdminContactPage{Enabled: true, RecipientEmail: "contact@example.test"}, wantKey: "contact_page"},
		{name: "unknown page type", content: struct{}{}, wantKey: "page_name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := contentPageTemplateData("about", test.content)
			if data["page_name"] != "about" {
				t.Fatalf("page_name = %#v", data["page_name"])
			}
			if test.wantKey == "contact_page" {
				if data[test.wantKey] != test.content {
					t.Fatalf("contact page = %#v", data[test.wantKey])
				}
				return
			}
			if test.wantKey == "page_name" {
				if len(data) != 1 {
					t.Fatalf("unknown page data = %#v", data)
				}
				return
			}
			if data[test.wantKey] != test.want {
				t.Fatalf("%s = %#v, want %q", test.wantKey, data[test.wantKey], test.want)
			}
		})
	}
}

func TestAnnouncementDateTimeParsingAndDisplay(t *testing.T) {
	dateTime := "2026-12-15T17:30:00-05:00"
	parsed, err := parseAnnouncementDateTime(dateTime)
	if err != nil || !parsed.Equal(time.Date(2026, 12, 15, 22, 30, 0, 0, time.UTC)) {
		t.Fatalf("parseAnnouncementDateTime(%q) = %v, %v", dateTime, parsed, err)
	}
	if got, want := announcementDateTimeLocal(dateTime), parsed.Local().Format("2006-01-02T15:04"); got != want {
		t.Fatalf("announcementDateTimeLocal() = %q, want %q", got, want)
	}
	local, err := parseAnnouncementDateTime("2026-12-15T17:30")
	if err != nil || local.Format("2006-01-02T15:04") != "2026-12-15T17:30" {
		t.Fatalf("local announcement datetime = %v, %v", local, err)
	}
	if got := announcementDateTimeLocal("invalid"); got != "" {
		t.Fatalf("invalid announcement datetime display = %q", got)
	}
	if _, err := parseAnnouncementDateTime("invalid"); err == nil {
		t.Fatal("invalid announcement datetime parsed successfully")
	}
}

func TestLastFormPostValueUsesLastValue(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/", nil)
	request.PostForm = url.Values{"value": {"first", "last"}}
	if got := lastFormPostValue(request, "value"); got != "last" {
		t.Fatalf("last posted value = %q, want last", got)
	}
	if got := lastFormPostValue(request, "missing"); got != "" {
		t.Fatalf("missing posted value = %q", got)
	}
}

func TestAdminContentPagesRenderConfiguredValues(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	current := config.DefaultAppConfig()
	current.Web.Announcements.Enabled = true
	current.Web.Announcements.Messages = []config.AnnouncementConfig{{
		ID: "maintenance", Type: "warning", Title: "Maintenance", Message: "Scheduled maintenance",
		Start: "2026-12-15T17:00:00Z", End: "2026-12-15T18:00:00Z", Dismissible: true,
	}}
	current.Server.Branding.Content.Footer = config.OperatorPageContentConfig{Format: "html", Body: "<p>Footer</p><script>bad()</script>"}
	current.Server.Branding.Content.About = config.OperatorPageContentConfig{Format: "md", Body: "About the service"}
	current.Server.Pages.Help.Content = "Help the operator"
	current.Server.Pages.Contact.Enabled = true
	current.Server.Pages.Contact.Captcha = "simple"
	current.Server.Contact.General.Email = "contact@example.test"
	config.SetGlobalConfig(current)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousRenderer := middleware.RenderHTML
	var templateName string
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		templateName, rendered = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	response := httptest.NewRecorder()
	ShowAnnouncementsPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/announcements", nil))
	if response.Code != http.StatusOK || templateName != "admin/admin_announcements.tmpl" || rendered["Enabled"] != true || len(rendered["Messages"].([]config.AnnouncementConfig)) != 2 {
		t.Fatalf("announcements page status=%d template=%q data=%#v", response.Code, templateName, rendered)
	}

	response = httptest.NewRecorder()
	ShowFooterPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/footer", nil))
	preview, ok := rendered["SanitizedPreview"].(string)
	if response.Code != http.StatusOK || templateName != "admin/admin_footer.tmpl" || !ok || !strings.Contains(preview, "<p>Footer</p>") || strings.Contains(preview, "<script>") {
		t.Fatalf("footer page status=%d template=%q data=%#v", response.Code, templateName, rendered)
	}

	for _, test := range []struct {
		name     string
		wantBody string
	}{
		{name: "about", wantBody: "About the service"},
		{name: "privacy", wantBody: ""},
		{name: "terms", wantBody: ""},
		{name: "help", wantBody: "Help the operator"},
		{name: "contact", wantBody: ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/server/administration/pages/"+test.name, nil)
			r = setURLParam(r, "page", test.name)
			response := httptest.NewRecorder()
			ShowContentPage(response, r)
			if response.Code != http.StatusOK || templateName != "admin/admin_content_page.tmpl" {
				t.Fatalf("content page status=%d template=%q data=%#v", response.Code, templateName, rendered)
			}
			if test.name == "contact" {
				contact, ok := rendered["contact_page"].(route.AdminContactPage)
				if !ok || !contact.Enabled || contact.RecipientEmail != "contact@example.test" {
					t.Fatalf("contact page data = %#v", rendered["contact_page"])
				}
			} else if rendered["page_body"] != test.wantBody {
				t.Fatalf("content page body = %#v, want %q", rendered["page_body"], test.wantBody)
			}
		})
	}

	r := httptest.NewRequest(http.MethodGet, "/server/administration/pages/missing", nil)
	r = setURLParam(r, "page", "missing")
	response = httptest.NewRecorder()
	ShowContentPage(response, r)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing content page status = %d, want 404", response.Code)
	}
}

func TestResetContentPageRequiresTypedPageName(t *testing.T) {
	for _, test := range []struct {
		name    string
		confirm string
		want    int
	}{
		{name: "mismatch", confirm: "privacy", want: http.StatusUnprocessableEntity},
		{name: "empty", confirm: "", want: http.StatusUnprocessableEntity},
	} {
		t.Run(test.name, func(t *testing.T) {
			previousConfig := config.GetGlobalConfig()
			config.SetGlobalConfig(config.DefaultAppConfig())
			t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
			previousRenderer := middleware.RenderHTML
			middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
				w.WriteHeader(status)
			}
			t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
			form := url.Values{"confirm": {test.confirm}}
			request := httptest.NewRequest(http.MethodPost, "/server/administration/pages/about/delete", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			routeContext := chi.NewRouteContext()
			routeContext.URLParams.Add("page", "about")
			request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, routeContext))
			response := httptest.NewRecorder()
			ResetContentPageForm(response, request)
			if response.Code != test.want || response.Header().Get("Location") != "" {
				t.Fatalf("reset response status=%d location=%q", response.Code, response.Header().Get("Location"))
			}
		})
	}
}

func TestPreviewContentPageFormSanitizesHTMLAndRendersPlainText(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, test := range []struct {
		name   string
		format string
		body   string
		want   string
	}{{
		name: "html strips scripts", format: "html", body: "<p>Safe</p><script>bad()</script>", want: "<p>Safe</p>",
	}, {
		name: "text escapes markup", format: "txt", body: "<script>bad()</script>", want: "&lt;script&gt;bad()&lt;/script&gt;",
	}, {
		name: "markdown renders", format: "markdown", body: "**Safe**", want: "<strong>Safe</strong>",
	}, {
		name: "help uses content field", format: "html", body: "**Help**", want: "<strong>Help</strong>",
	}} {
		t.Run(test.name, func(t *testing.T) {
			page := "about"
			form := url.Values{"format": {test.format}, "body": {test.body}}
			if test.name == "help uses content field" {
				page = "help"
				form = url.Values{"format": {test.format}, "body": {"ignored"}, "content": {test.body}}
			}
			request := httptest.NewRequest(http.MethodPost, "/server/administration/pages/"+page+"/preview", strings.NewReader(form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request = setURLParam(request, "page", page)
			response := httptest.NewRecorder()
			PreviewContentPageForm(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("preview status = %d, body=%s", response.Code, response.Body.String())
			}
			preview, ok := rendered["PreviewHTML"].(template.HTML)
			if !ok || !strings.Contains(string(preview), test.want) || strings.Contains(string(preview), "<script>") {
				t.Fatalf("sanitized preview = %#v, want safe content containing %q", rendered["PreviewHTML"], test.want)
			}
		})
	}

	request := httptest.NewRequest(http.MethodPost, "/server/administration/pages/about/preview", strings.NewReader(url.Values{"format": {"unknown"}, "body": {"content"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = setURLParam(request, "page", "about")
	response := httptest.NewRecorder()
	PreviewContentPageForm(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unsupported preview format status = %d, want 422", response.Code)
	}
}

func TestSaveContentPageFormPersistsAboutHelpAndContactSettings(t *testing.T) {
	for _, test := range []struct {
		name  string
		form  url.Values
		check func(*testing.T, *config.AppConfig)
	}{{
		name: "about",
		form: url.Values{"format": {"markdown"}, "body": {"About the **weather** service"}},
		check: func(t *testing.T, cfg *config.AppConfig) {
			t.Helper()
			if cfg.Server.Branding.Content.About.Format != "md" || cfg.Server.Branding.Content.About.Body != "About the **weather** service" {
				t.Fatalf("about content = %#v", cfg.Server.Branding.Content.About)
			}
		},
	}, {
		name: "help",
		form: url.Values{"content": {"Help operators"}},
		check: func(t *testing.T, cfg *config.AppConfig) {
			t.Helper()
			if cfg.Server.Pages.Help.Format != "markdown" || cfg.Server.Pages.Help.Content != "Help operators" {
				t.Fatalf("help content = %#v", cfg.Server.Pages.Help)
			}
		},
	}, {
		name: "contact",
		form: url.Values{"enabled": {"true"}, "captcha": {config.CaptchaSimple}, "recipient_email": {"contact@example.test"}, "success_message": {"Message received"}},
		check: func(t *testing.T, cfg *config.AppConfig) {
			t.Helper()
			if !cfg.Server.Pages.Contact.Enabled || cfg.Server.Pages.Contact.Captcha != config.CaptchaSimple || cfg.Server.Contact.General.Email != "contact@example.test" || cfg.Server.Pages.Contact.SuccessMessage != "Message received" {
				t.Fatalf("contact page settings = %#v / %#v", cfg.Server.Pages.Contact, cfg.Server.Contact.General)
			}
		},
	}} {
		t.Run(test.name, func(t *testing.T) {
			setupAdminContentConfig(t)
			request := httptest.NewRequest(http.MethodPost, "/server/administration/pages/"+test.name, strings.NewReader(test.form.Encode()))
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			request = setURLParam(request, "page", test.name)
			response := httptest.NewRecorder()
			SaveContentPageForm(response, request)
			assertAdminFormRedirect(t, response, adminPagePath(request, "/pages/"+url.PathEscape(test.name)))
			test.check(t, config.GetGlobalConfig())
		})
	}
}

func TestSaveAnnouncementAndFooterFormsPersistValidContent(t *testing.T) {
	t.Run("announcement", func(t *testing.T) {
		setupAdminContentConfig(t)
		form := url.Values{
			"enabled":                 {"true"},
			"messages[0].id":          {"maintenance"},
			"messages[0].type":        {"info"},
			"messages[0].title":       {"Planned maintenance"},
			"messages[0].message":     {"Forecast updates pause briefly"},
			"messages[0].start":       {"2026-12-17T10:00:00Z"},
			"messages[0].end":         {"2026-12-17T11:00:00Z"},
			"messages[0].dismissible": {"true"},
		}
		request := httptest.NewRequest(http.MethodPost, "/server/administration/announcements", strings.NewReader(form.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		SaveAnnouncementsForm(response, request)
		assertAdminFormRedirect(t, response, adminPagePath(request, "/announcements"))
		cfg := config.GetGlobalConfig()
		if !cfg.Web.Announcements.Enabled || len(cfg.Web.Announcements.Messages) != 1 {
			t.Fatalf("announcement settings = %#v", cfg.Web.Announcements)
		}
		message := cfg.Web.Announcements.Messages[0]
		if message.ID != "maintenance" || message.Title != "Planned maintenance" || !message.Dismissible {
			t.Fatalf("saved announcement = %#v", message)
		}
	})

	t.Run("footer", func(t *testing.T) {
		setupAdminContentConfig(t)
		request := httptest.NewRequest(http.MethodPost, "/server/administration/footer", strings.NewReader(url.Values{"html": {"<p>Welcome</p>"}}.Encode()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		response := httptest.NewRecorder()
		SaveFooterForm(response, request)
		assertAdminFormRedirect(t, response, adminPagePath(request, "/footer"))
		footer := config.GetGlobalConfig().Server.Branding.Content.Footer
		if footer.Format != "html" || footer.Body != "<p>Welcome</p>" {
			t.Fatalf("saved footer = %#v", footer)
		}
	})
}

func TestResetContentPageFormPersistsTheRequestedReset(t *testing.T) {
	setupAdminContentConfig(t)
	cfg := config.GetGlobalConfig()
	cfg.Server.Branding.Content.About = config.OperatorPageContentConfig{Format: "md", Body: "old content"}
	form := url.Values{"confirm": {"about"}}
	request := httptest.NewRequest(http.MethodPost, "/server/administration/pages/about/delete", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = setURLParam(request, "page", "about")
	response := httptest.NewRecorder()
	ResetContentPageForm(response, request)
	assertAdminFormRedirect(t, response, adminPagePath(request, "/pages/about"))
	if got := config.GetGlobalConfig().Server.Branding.Content.About; got != (config.OperatorPageContentConfig{}) {
		t.Fatalf("reset About content = %#v", got)
	}
}
