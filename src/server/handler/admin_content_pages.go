package handler

import (
	"fmt"
	"html/template"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/microcosm-cc/bluemonday"
	"github.com/russross/blackfriday/v2"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"golang.org/x/net/html"
)

func ShowAnnouncementsPage(w http.ResponseWriter, r *http.Request) {
	renderAnnouncementsPage(w, r, http.StatusOK, "")
}

func renderAnnouncementsPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load announcements configuration", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	messages := append([]config.AnnouncementConfig(nil), cfg.Web.Announcements.Messages...)
	for index := range messages {
		messages[index].Start = announcementDateTimeLocal(messages[index].Start)
		messages[index].End = announcementDateTimeLocal(messages[index].End)
	}
	messages = append(messages, config.AnnouncementConfig{})
	data := map[string]interface{}{
		"Title": "admin.announcements.title", "Enabled": cfg.Web.Announcements.Enabled,
		"Messages": messages, "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_announcements.tmpl", AdminTemplateData(r, data))
}

func SaveAnnouncementsForm(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, key string) { renderAnnouncementsPage(w, r, status, key) }
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	enabled, err := config.ParseBool(lastFormPostValue(r, "enabled"), false)
	if err != nil {
		fail(http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	messages := make([]config.AnnouncementConfig, 0)
	ids := map[string]bool{}
	removeIndex, _ := strconv.Atoi(r.PostForm.Get("remove_index"))
	for index := 0; index < 50; index++ {
		prefix := fmt.Sprintf("messages[%d].", index)
		item := config.AnnouncementConfig{
			ID:      strings.TrimSpace(r.PostForm.Get(prefix + "id")),
			Type:    strings.TrimSpace(r.PostForm.Get(prefix + "type")),
			Title:   strings.TrimSpace(r.PostForm.Get(prefix + "title")),
			Message: strings.TrimSpace(r.PostForm.Get(prefix + "message")),
			Start:   strings.TrimSpace(r.PostForm.Get(prefix + "start")),
			End:     strings.TrimSpace(r.PostForm.Get(prefix + "end")),
		}
		item.Dismissible, err = config.ParseBool(lastFormPostValue(r, prefix+"dismissible"), false)
		if err != nil {
			fail(http.StatusUnprocessableEntity, "errors.validation_failed")
			return
		}
		if item.ID == "" && item.Type == "" && item.Title == "" && item.Message == "" && item.Start == "" && item.End == "" {
			continue
		}
		if r.PostForm.Get("remove_index") != "" && index == removeIndex {
			continue
		}
		if item.ID == "" || ids[item.ID] || item.Title == "" || item.Message == "" {
			fail(http.StatusUnprocessableEntity, "flash.announcements_invalid")
			return
		}
		ids[item.ID] = true
		switch item.Type {
		case "warning", "info", "error", "success":
		default:
			fail(http.StatusUnprocessableEntity, "flash.announcements_invalid")
			return
		}
		start, startErr := parseAnnouncementDateTime(item.Start)
		end, endErr := parseAnnouncementDateTime(item.End)
		if startErr != nil || endErr != nil || !end.After(start) {
			fail(http.StatusUnprocessableEntity, "flash.announcements_invalid")
			return
		}
		item.Start = start.UTC().Format(time.RFC3339)
		item.End = end.UTC().Format(time.RFC3339)
		messages = append(messages, item)
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	cfg.Web.Announcements = config.AnnouncementsConfig{Enabled: enabled, Messages: messages}
	if err := config.SaveConfig(cfg); err != nil {
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "web.announcements")
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/announcements"), http.StatusSeeOther)
}

func ShowFooterPage(w http.ResponseWriter, r *http.Request) {
	renderFooterPage(w, r, http.StatusOK, "")
}

func renderFooterPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load footer configuration", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	source := operatorBodyForDisplay(cfg.Server.Branding.Content.Footer.Body)
	preview := bluemonday.UGCPolicy().Sanitize(source)
	data := map[string]interface{}{
		"Title": "admin.footer_editor.title", "FooterSource": source,
		"SanitizedPreview": preview, "RenderedPreview": template.HTML(preview), "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_footer.tmpl", AdminTemplateData(r, data))
}

func SaveFooterForm(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, key string) { renderFooterPage(w, r, status, key) }
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	source := strings.TrimSpace(r.PostForm.Get("html"))
	if len(source) > 65536 {
		fail(http.StatusUnprocessableEntity, "flash.footer_content_invalid")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load footer configuration for update", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if source == "" {
		cfg.Server.Branding.Content.Footer = config.OperatorPageContentConfig{}
	} else {
		cfg.Server.Branding.Content.Footer = config.OperatorPageContentConfig{Format: "html", Body: source}
	}
	if err := config.SaveBrandingArea(cfg); err != nil {
		LogErrorCause(r, "save footer configuration", err)
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.branding.content.footer")
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/footer"), http.StatusSeeOther)
}

func ShowContentPage(w http.ResponseWriter, r *http.Request) {
	renderContentPage(w, r, http.StatusOK, "")
}

func renderContentPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load page content configuration", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	name := chi.URLParam(r, "page")
	content, ok := contentPage(cfg, name)
	if !ok {
		NotFound(w, r, Translate(r, "error.not_found"))
		return
	}
	data := contentPageTemplateData(name, content)
	data["Title"] = "admin.pages.editor_title"
	data["flash"] = TakeFlash(w, r)
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_content_page.tmpl", AdminTemplateData(r, data))
}

func SaveContentPageForm(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "page")
	fail := func(status int, key string) { renderContentPage(w, r, status, key) }
	if err := r.ParseForm(); err != nil {
		fail(http.StatusBadRequest, "errors.invalid_request")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		fail(http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	resource := "server.pages." + name
	switch name {
	case "about", "privacy", "terms":
		format := strings.ToLower(strings.TrimSpace(r.PostForm.Get("format")))
		if format == "markdown" {
			format = "md"
		}
		if format == "text" {
			format = "txt"
		}
		if format != "md" && format != "txt" && format != "html" {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		content := operatorContentFromForm(r.PostForm, "body", format)
		if !validOperatorBody(content.Body) {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		switch name {
		case "about":
			cfg.Server.Branding.Content.About = content
		case "privacy":
			cfg.Server.Branding.Content.Privacy = content
		case "terms":
			cfg.Server.Branding.Content.Terms = content
		}
		resource = "server.branding.content." + name
	case "help":
		body := strings.TrimSpace(r.PostForm.Get("content"))
		if len(body) > 256*1024 {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		cfg.Server.Pages.Help.Content = body
		cfg.Server.Pages.Help.Format = "markdown"
	case "contact":
		enabled, boolErr := config.ParseBool(lastFormPostValue(r, "enabled"), false)
		if boolErr != nil {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		captcha := strings.TrimSpace(r.PostForm.Get("captcha"))
		if captcha != config.CaptchaSimple && captcha != config.CaptchaReCaptcha && captcha != config.CaptchaHCaptcha {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		recipient := strings.TrimSpace(r.PostForm.Get("recipient_email"))
		if recipient != "" {
			if _, err := mail.ParseAddress(recipient); err != nil {
				fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
				return
			}
		}
		cfg.Server.Pages.Contact.Enabled = enabled
		cfg.Server.Pages.Contact.Captcha = captcha
		successMessage := strings.TrimSpace(r.PostForm.Get("success_message"))
		if len(successMessage) > 2000 {
			fail(http.StatusUnprocessableEntity, "flash.page_content_invalid")
			return
		}
		cfg.Server.Pages.Contact.SuccessMessage = successMessage
		cfg.Server.Contact.General.Email = recipient
	default:
		NotFound(w, r, "page not found")
		return
	}
	if err := config.SaveConfig(cfg); err != nil {
		fail(http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, resource)
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/pages/"+url.PathEscape(name)), http.StatusSeeOther)
}

func ResetContentPageForm(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "page")
	if err := r.ParseForm(); err != nil {
		renderContentPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if r.PostForm.Get("confirm") != name {
		renderContentPage(w, r, http.StatusUnprocessableEntity, "flash.page_reset_confirmation_failed")
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		renderContentPage(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	switch name {
	case "about":
		cfg.Server.Branding.Content.About = config.OperatorPageContentConfig{}
	case "privacy":
		cfg.Server.Branding.Content.Privacy = config.OperatorPageContentConfig{}
	case "terms":
		cfg.Server.Branding.Content.Terms = config.OperatorPageContentConfig{}
	case "help":
		cfg.Server.Pages.Help.Content = ""
		cfg.Server.Pages.Help.Format = ""
	default:
		NotFound(w, r, "page cannot be reset")
		return
	}
	if err := config.SaveConfig(cfg); err != nil {
		renderContentPage(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.pages."+name)
	SetFlash(w, r, "success", "flash.page_reset")
	http.Redirect(w, r, adminPagePath(r, "/pages/"+url.PathEscape(name)), http.StatusSeeOther)
}

func PreviewContentPageForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderContentPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	name := chi.URLParam(r, "page")
	format, body := strings.ToLower(strings.TrimSpace(r.PostForm.Get("format"))), strings.TrimSpace(r.PostForm.Get("body"))
	if name == "help" {
		format, body = "markdown", strings.TrimSpace(r.PostForm.Get("content"))
	}
	if name != "about" && name != "privacy" && name != "terms" && name != "help" || len(body) > 256*1024 {
		renderContentPage(w, r, http.StatusUnprocessableEntity, "flash.page_content_invalid")
		return
	}
	var rendered []byte
	switch format {
	case "markdown", "md":
		rendered = blackfriday.Run([]byte(body))
	case "text", "txt":
		rendered = []byte("<pre>" + html.EscapeString(body) + "</pre>")
	case "html":
		rendered = []byte(body)
	default:
		renderContentPage(w, r, http.StatusUnprocessableEntity, "flash.page_content_invalid")
		return
	}
	preview := bluemonday.UGCPolicy().SanitizeBytes(rendered)
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalErrorCause(w, r, "load page content configuration for preview", err)
		return
	}
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	content, _ := contentPage(cfg, name)
	data := contentPageTemplateData(name, content)
	data["Title"] = "admin.pages.editor_title"
	data["page_body"] = body
	data["page_format"] = format
	data["PreviewHTML"] = template.HTML(preview)
	data["flash"] = TakeFlash(w, r)
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_content_page.tmpl", AdminTemplateData(r, data))
}

func contentPageTemplateData(name string, content interface{}) map[string]interface{} {
	data := map[string]interface{}{"page_name": name}
	switch page := content.(type) {
	case route.AdminOperatorPage:
		data["page_format"], data["page_body"] = page.Format, operatorBodyForDisplay(page.Body)
	case route.AdminHelpPage:
		data["page_format"], data["page_body"] = "markdown", page.Content
	case route.AdminContactPage:
		data["contact_page"] = page
	}
	return data
}

func announcementDateTimeLocal(value string) string {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return ""
	}
	return parsed.Local().Format("2006-01-02T15:04")
}

func parseAnnouncementDateTime(value string) (time.Time, error) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed, nil
	}
	parsed, err := time.ParseInLocation("2006-01-02T15:04", value, time.Local)
	return parsed, err
}

func lastFormPostValue(r *http.Request, key string) string {
	values := r.PostForm[key]
	if len(values) == 0 {
		return ""
	}
	return values[len(values)-1]
}
