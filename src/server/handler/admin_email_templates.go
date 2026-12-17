package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type EmailTemplateHandler struct {
	templatesDir string
	smtp         emailTemplateSender
	render       func(string, string, map[string]any) (string, string, error)
}

type emailTemplateSender interface {
	IsEnabled() bool
	SendEmail(string, string, string) error
}

func NewEmailTemplateHandler(templatesDir string) *EmailTemplateHandler {
	return &EmailTemplateHandler{
		templatesDir: templatesDir,
	}
}

type EmailTemplate = route.AdminEmailTemplate

func (h *EmailTemplateHandler) loadTemplate(name string) (EmailTemplate, bool, error) {
	customPath := filepath.Join(h.templatesDir, "email", name+".tmpl")
	content, err := os.ReadFile(customPath)
	if err == nil {
		return parseTemplate(string(content)), true, nil
	}
	if !os.IsNotExist(err) {
		return EmailTemplate{}, false, err
	}
	content, err = server.GetTemplatesFS().ReadFile("template/email/" + name + ".tmpl")
	if err != nil {
		return EmailTemplate{}, false, err
	}
	return parseTemplate(string(content)), false, nil
}

// GetTemplate retrieves a specific email template
func (h *EmailTemplateHandler) GetTemplate(w http.ResponseWriter, r *http.Request) {
	templateName := chi.URLParam(r, "name")

	// Validate template name
	if !isValidTemplateName(templateName) {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}

	template, _, err := h.loadTemplate(templateName)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.admin.email_templates.template_not_found"))
		return
	}
	RespondData(w, r, template)
}

// resolveTemplateName returns the template a request targets. The token-auth
// API names it in the URL path; the session-auth admin form carries it in a
// form field so one editor page can drive every template from a single form.
// A submitted field wins because a form field is empty on every JSON API call.
func resolveTemplateName(r *http.Request) string {
	if name := r.FormValue("template"); name != "" {
		return name
	}

	return chi.URLParam(r, "name")
}

// UpdateTemplate updates a specific email template
func (h *EmailTemplateHandler) UpdateTemplate(w http.ResponseWriter, r *http.Request) {
	templateName := resolveTemplateName(r)

	// Validate template name
	if !isValidTemplateName(templateName) {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}

	var template route.AdminEmailTemplateUpdateRequest
	if !DecodeAndValidate(w, r, &template) {
		return
	}

	// Validate template
	if template.Subject == "" || template.Body == "" {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.subject_and_body_are_required"))
		return
	}

	// Format template content
	content := fmt.Sprintf("Subject: %s\n---\n%s\n", template.Subject, template.Body)

	// Write template file
	templatePath := filepath.Join(h.templatesDir, "email", templateName+".tmpl")
	if err := os.MkdirAll(filepath.Dir(templatePath), 0700); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", err)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_save_template"))
		return
	}
	if err := os.WriteFile(templatePath, []byte(content), 0600); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", err)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_save_template"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", nil)
		return
	}

	RespondData(w, r, route.AdminEmailTemplateMessageResponse{Message: Translate(r, "success.admin.email_templates.template_updated_successfully")})
}

// ListTemplates returns all available email templates
func (h *EmailTemplateHandler) ListTemplates(w http.ResponseWriter, r *http.Request) {
	templates := make([]route.AdminEmailTemplateListItem, 0, len(emailTemplateNames))
	for _, name := range emailTemplateNames {
		if _, custom, err := h.loadTemplate(name); err != nil {
			InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_read_templates_directory"))
			return
		} else {
			status := "default"
			if custom {
				status = "custom"
			}
			templates = append(templates, route.AdminEmailTemplateListItem{Name: name, Status: status})
		}
	}
	RespondData(w, r, route.AdminEmailTemplatesResponse{Templates: templates})
}

// TestTemplate sends a rendered test email to one explicitly supplied address.
func (h *EmailTemplateHandler) TestTemplate(w http.ResponseWriter, r *http.Request) {
	var request route.AdminEmailTemplateTestRequest
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-www-form-urlencoded") || strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseForm(); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid form data")
			return
		}
		request.To = r.FormValue("to")
		request.Subject = r.FormValue("subject")
		request.Body = r.FormValue("body")
	} else if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid request body")
		return
	}
	templateName := chi.URLParam(r, "name")
	if !isValidTemplateName(templateName) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}
	to := strings.TrimSpace(request.To)
	address, err := mail.ParseAddress(to)
	if err != nil || address.Address != to {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "to must be a valid email address")
		return
	}
	smtp := h.smtp
	if smtp == nil {
		smtp = GetSMTPService(r)
	}
	if smtp == nil || !smtp.IsEnabled() {
		RespondError(w, r, http.StatusServiceUnavailable, "SMTP_UNAVAILABLE", "SMTP is not available")
		return
	}
	subject, body, err := h.renderTemplate(r, templateName, to, request.Subject, request.Body)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "email template could not be rendered")
		return
	}
	subject = "[TEST] " + strings.TrimSpace(subject)
	if strings.TrimSpace(subject) == "[TEST]" || strings.TrimSpace(body) == "" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "template subject and body are required")
		return
	}
	if err := smtp.SendEmail(to, subject, body); err != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SMTP_UNAVAILABLE", "test email could not be sent")
		return
	}
	logSecurityAudit(r, "email.template_test", templateName, "sent")
	w.Header().Set("Cache-Control", "no-store")
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/email/templates/"+templateName), "flash.test_email_sent", "flash.test_email_failed", nil)
		return
	}
	RespondData(w, r, route.AdminEmailTemplateTestResponse{SentTo: to, Template: templateName, Subject: subject})
}

// PreviewTemplate renders submitted editor content with sample values without
// saving the template or contacting SMTP.
func (h *EmailTemplateHandler) PreviewTemplate(w http.ResponseWriter, r *http.Request) {
	var request route.AdminEmailTemplatePreviewRequest
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid form data")
			return
		}
		request.Subject, request.Body = r.FormValue("subject"), r.FormValue("body")
	} else if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid request body")
		return
	}
	templateName := chi.URLParam(r, "name")
	if !isValidTemplateName(templateName) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}
	to := "user@example.com"
	subject, body, err := h.renderTemplate(r, templateName, to, request.Subject, request.Body)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "email template could not be rendered")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if wantsFormSubmission(r) {
		editable := h.EditorTemplates()
		var current *EditorTemplate
		for i := range editable {
			if editable[i].Name == templateName {
				editable[i].Subject, editable[i].Body = request.Subject, request.Body
				current = &editable[i]
				break
			}
		}
		if current == nil {
			current = &EditorTemplate{Name: templateName, Subject: request.Subject, Body: request.Body}
			editable = append(editable, *current)
		}
		middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_email_editor.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.email_templates.title"), "page": "email-templates",
			"breadcrumb": Translate(r, "admin.email_templates.breadcrumb"), "flash": TakeFlash(w, r),
			"templates": editable, "selected": templateName, "current": current,
			"admin_email": adminEmailForRequest(r), "preview_subject": subject, "preview_body": body,
		}))
		return
	}
	RespondData(w, r, route.AdminEmailTemplatePreviewResponse{Template: templateName, Subject: subject, Body: body})
}

// ResetTemplate removes a custom override so the embedded default is used.
func (h *EmailTemplateHandler) ResetTemplate(w http.ResponseWriter, r *http.Request) {
	templateName := chi.URLParam(r, "name")
	if !isValidTemplateName(templateName) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}
	templatePath := filepath.Join(h.templatesDir, "email", templateName+".tmpl")
	if err := os.Remove(templatePath); err != nil && !os.IsNotExist(err) {
		InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_reset_template"))
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_reset", "flash.email_template_reset_failed", nil)
		return
	}
	RespondData(w, r, route.AdminEmailTemplateMessageResponse{Message: Translate(r, "success.admin.email_templates.template_reset_successfully")})
}

func (h *EmailTemplateHandler) renderTemplate(r *http.Request, name, recipient, subjectInput, bodyInput string) (string, string, error) {
	cfg := config.GetGlobalConfig()
	_, fqdn, _ := util.GetURLVars(r)
	appURL := util.BuildURL(r, "")
	appName := "wthr"
	if cfg != nil {
		if value := strings.TrimSpace(cfg.Server.Branding.Title); value != "" {
			appName = value
		}
	}
	data := map[string]any{
		"app_name": appName, "app_url": appURL, "fqdn": fqdn,
		"recipient_email": recipient, "recipient_username": "sampleuser",
		"reset_link": appURL + "/server/auth/reset/sample123", "verify_link": appURL + "/server/auth/verify/sample123",
		"expires": "24 hours", "ip": "192.168.1.100", "timestamp": time.Now().UTC().Format(time.RFC3339),
		"admin_email": adminEmailForRequest(r),
	}
	render := h.render
	if render == nil {
		render = service.RenderEmailTemplate
	}
	subject, body, err := render(name, requestLanguage(r), data)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(subjectInput) != "" {
		subject = subjectInput
	}
	if strings.TrimSpace(bodyInput) != "" {
		body = bodyInput
	}
	for key, value := range data {
		subject = strings.ReplaceAll(subject, "{"+key+"}", fmt.Sprint(value))
		body = strings.ReplaceAll(body, "{"+key+"}", fmt.Sprint(value))
	}
	if strings.TrimSpace(subject) == "" || strings.TrimSpace(body) == "" {
		return "", "", fmt.Errorf("template subject and body are required")
	}
	return subject, body, nil
}

func adminEmailForRequest(r *http.Request) string {
	if id := AdminID(r); id > 0 {
		if admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(id); err == nil && admin != nil {
			return admin.Email
		}
	}
	return ""
}

func requestLanguage(r *http.Request) string {
	if lang := strings.TrimSpace(r.Header.Get("Accept-Language")); lang != "" {
		return strings.SplitN(lang, ",", 2)[0]
	}
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.I18n.DefaultLanguage != "" {
		return cfg.Server.I18n.DefaultLanguage
	}
	return "en"
}

// Helper: Parse template file content
func parseTemplate(content string) EmailTemplate {
	lines := strings.Split(content, "\n")
	template := EmailTemplate{}

	separatorIndex := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == "---" {
			separatorIndex = i
			break
		}
		if strings.HasPrefix(line, "Subject:") {
			template.Subject = strings.TrimSpace(strings.TrimPrefix(line, "Subject:"))
		}
	}

	if separatorIndex > 0 && separatorIndex < len(lines)-1 {
		template.Body = strings.TrimSpace(strings.Join(lines[separatorIndex+1:], "\n"))
	}

	return template
}

// emailTemplateNames is the allow-list of editable email templates, in the
// order the editor page lists them. It is the single source for both name
// validation and the page's template picker.
var emailTemplateNames = []string{
	"welcome",
	"user_welcome",
	"admin_welcome",
	"password_reset",
	"password_reset_admin",
	"email_verify",
	"login_alert",
	"security_alert",
	"mfa_reminder",
	"2fa_enabled",
	"2fa_disabled",
	"recovery_key_used",
	"recovery_keys_low",
	"password_changed",
	"token_regenerated",
	"backup_complete",
	"backup_failed",
	"ssl_expiring",
	"ssl_renewed",
	"ssl_renewal_failed",
	"scheduler_error",
	"disk_low",
	"database_error",
	"startup",
	"shutdown",
	"update_available",
	"update_installed",
	"update_failed",
	"update_staged",
	"breach_notification",
	"breach_admin_alert",
	"maintenance_recovered",
	"account_disabled",
	"user_invite",
	"test",
}

// Helper: Validate template name
func isValidTemplateName(name string) bool {
	for _, valid := range emailTemplateNames {
		if name == valid {
			return true
		}
	}
	return false
}

// EditorTemplate is one row of the session-auth template editor: the template
// name plus the content on disk. A template file that cannot be read is skipped
// rather than failing the whole page, so one bad file never blanks the editor.
type EditorTemplate struct {
	Name    string
	Subject string
	Body    string
	Status  string
}

// EditorTemplates returns every allow-listed template with its custom
// override or embedded default in the order used by the editor. The editor
// renders the selected template server-side, so it works without JavaScript.
func (h *EmailTemplateHandler) EditorTemplates() []EditorTemplate {
	editable := make([]EditorTemplate, 0, len(emailTemplateNames))

	for _, name := range emailTemplateNames {
		template, custom, err := h.loadTemplate(name)
		if err != nil {
			continue
		}
		status := "default"
		if custom {
			status = "custom"
		}
		editable = append(editable, EditorTemplate{Name: name, Subject: template.Subject, Body: template.Body, Status: status})
	}

	return editable
}

// ExportTemplate exports a template as JSON
func (h *EmailTemplateHandler) ExportTemplate(w http.ResponseWriter, r *http.Request) {
	templateName := chi.URLParam(r, "name")

	if !isValidTemplateName(templateName) {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}

	template, _, err := h.loadTemplate(templateName)
	if err != nil {
		NotFound(w, r, Translate(r, "errors.admin.email_templates.template_not_found"))
		return
	}

	// Set headers for download
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%s.json", templateName))
	w.Header().Set("Content-Type", "application/json")

	if err := json.NewEncoder(w).Encode(template); err != nil {
		log.Printf("WARNING: failed to export email template %q: %v", templateName, err)
	}
}

// ImportTemplate imports a template from JSON
func (h *EmailTemplateHandler) ImportTemplate(w http.ResponseWriter, r *http.Request) {
	templateName := resolveTemplateName(r)

	if !isValidTemplateName(templateName) {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.invalid_template_name"))
		return
	}

	var template route.AdminEmailTemplateUpdateRequest
	if !DecodeAndValidate(w, r, &template) {
		return
	}

	if template.Subject == "" || template.Body == "" {
		BadRequest(w, r, Translate(r, "errors.admin.email_templates.subject_and_body_are_required"))
		return
	}

	content := fmt.Sprintf("Subject: %s\n---\n%s\n", template.Subject, template.Body)
	templatePath := filepath.Join(h.templatesDir, "email", templateName+".tmpl")

	if err := os.MkdirAll(filepath.Dir(templatePath), 0700); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", err)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_import_template"))
		return
	}
	if err := os.WriteFile(templatePath, []byte(content), 0600); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", err)
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.email_templates.failed_to_import_template"))
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/email/templates"), "flash.email_template_saved", "flash.email_template_save_failed", nil)
		return
	}

	RespondData(w, r, route.AdminEmailTemplateMessageResponse{Message: Translate(r, "success.admin.email_templates.template_imported_successfully")})
}
