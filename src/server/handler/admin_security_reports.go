package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// adminSecurityPath is the admin section that holds the disclosure feature (PART 11).
const adminSecurityPath = "/security"

// renderAdminSecurity renders one admin disclosure page.
func renderAdminSecurity(w http.ResponseWriter, r *http.Request, tmpl, page string, data map[string]interface{}) {
	renderAdminSecurityStatus(w, r, http.StatusOK, tmpl, page, data)
}

func renderAdminSecurityStatus(w http.ResponseWriter, r *http.Request, status int, tmpl, page string, data map[string]interface{}) {
	data["page"] = page
	data["flash"] = TakeFlash(w, r)
	data["title"] = Translate(r, "admin.security_reports.nav_"+page)
	middleware.RenderHTML(w, r, status, tmpl, AdminTemplateData(r, data))
}

// ShowSecurityReports lists reports, filterable by status.
// GET /server/{admin_path}/security/reports
func ShowSecurityReports(w http.ResponseWriter, r *http.Request) {
	store := newSecurityStore()
	status := r.URL.Query().Get("status")
	if status != "" && !service.ValidStatus(status) {
		status = ""
	}
	var rows []*service.SecurityReportRow
	if store != nil {
		rows, _ = store.List(status)
	}
	renderAdminSecurity(w, r, "admin/admin_security_reports.tmpl", "reports", map[string]interface{}{
		"Reports": rows, "Filter": status, "Statuses": []string{"received", "triaged", "confirmed", "patching", "disclosed", "wont_fix"},
	})
}

// ShowSecurityReport shows one report with its decrypted body. Every view is audited, never logged with content.
// GET /server/{admin_path}/security/reports/{tracking_id}
func ShowSecurityReport(w http.ResponseWriter, r *http.Request) {
	renderSecurityReport(w, r, http.StatusOK, "")
}

func renderSecurityReport(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	store := newSecurityStore()
	if store == nil {
		http.NotFound(w, r)
		return
	}
	id := chi.URLParam(r, "tracking_id")
	row, err := store.Get(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	body, contact, bodyErr := store.Body(id)
	logSecurityAudit(r, "security.report_viewed", id, "")
	data := map[string]interface{}{
		"Report": row, "Body": body, "Contact": contact, "BodyUnreadable": bodyErr != nil,
		"Statuses": []string{"received", "triaged", "confirmed", "patching", "disclosed", "wont_fix"}, "Severities": []string{"critical", "high", "medium", "low", "informational"},
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	renderAdminSecurityStatus(w, r, status, "admin/admin_security_report.tmpl", "reports", data)
}

// ListSecurityReportsAPI returns paginated report metadata and never reads encrypted bodies.
func ListSecurityReportsAPI(w http.ResponseWriter, r *http.Request) {
	page, limit := 1, 250
	if raw := r.URL.Query().Get("page"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		page = n
	}
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 250 {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		limit = n
	}
	status := r.URL.Query().Get("status")
	if status != "" && !service.ValidStatus(status) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	store := newSecurityStore()
	if store == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	rows, total, err := store.ListPage(status, limit, (page-1)*limit)
	if err != nil {
		InternalErrorCause(w, r, "process admin security report", err)
		return
	}
	items := make([]route.SecurityReport, 0, len(rows))
	for _, row := range rows {
		items = append(items, securityReportResponse(row))
	}
	writeJSON(w, http.StatusOK, route.SecurityReportsResponse{
		OK: true, Data: items,
		Pagination: route.SecurityReportPagination{Page: page, Limit: limit, Total: total, TotalPages: (total + limit - 1) / limit},
	})
}

// GetSecurityReportAPI decrypts and audits one report view.
func GetSecurityReportAPI(w http.ResponseWriter, r *http.Request) {
	store := newSecurityStore()
	if store == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	id := chi.URLParam(r, "tracking_id")
	row, err := store.Get(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.not_found"))
		return
	}
	body, contact, err := store.Body(id)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	logSecurityAudit(r, "security.report_viewed", id, "")
	var contactResponse *route.SecurityReportContact
	if contact != nil {
		contactResponse = &route.SecurityReportContact{Name: contact.Name, Email: contact.Email, PGPKey: contact.PGPKey}
	}
	RespondData(w, r, route.SecurityReportDetailResponse{Report: securityReportResponse(row), Body: securityReportBodyResponse(body), Contact: contactResponse})
}

func securityReportBodyResponse(body *service.SecurityReport) route.SecurityReportBody {
	if body == nil {
		return route.SecurityReportBody{}
	}
	return route.SecurityReportBody{
		ResearcherName: body.ResearcherName, Component: body.Component, Endpoint: body.Endpoint,
		Severity: body.Severity, Summary: body.Summary, Steps: body.Steps, Impact: body.Impact,
		SuggestedFix: body.SuggestedFix, CVERequested: body.CVERequested, DisclosureDays: body.DisclosureDays,
		CreditPreference: body.CreditPreference, CreditHandle: body.CreditHandle, AppVersion: body.AppVersion,
		CommitHash: body.CommitHash, RequestUserAgent: body.RequestUserAgent, SubmittedAt: body.SubmittedAt,
	}
}

// UpdateSecurityReportAPI updates report triage metadata without exposing encrypted content.
func UpdateSecurityReportAPI(w http.ResponseWriter, r *http.Request) {
	var input route.SecurityReportUpdateRequest
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	if input.CVEID != "" && !regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,}$`).MatchString(input.CVEID) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	store := newSecurityStore()
	if store == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	id := chi.URLParam(r, "tracking_id")
	row, err := store.Get(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.not_found"))
		return
	}
	if input.Severity == "" {
		input.Severity = row.Severity
	}
	if input.CVEID == "" {
		input.CVEID = row.CVEID
	}
	if input.Severity != "critical" && input.Severity != "high" && input.Severity != "medium" && input.Severity != "low" && input.Severity != "informational" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	if input.Status == "" {
		input.Status = row.Status
	}
	if input.ResearcherComment == "" {
		input.ResearcherComment = row.ResearcherComment
	}
	if input.DisclosureDate == "" {
		input.DisclosureDate = row.DisclosureDate
	}
	old, err := store.UpdateDetails(id, input.Status, input.ResearcherComment, input.DisclosureDate, input.Severity, input.CVEID)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	if input.Status == "disclosed" && old != "disclosed" {
		_ = store.AddThanks(id)
	}
	if input.Status != old {
		notifyResearcherStatus(r, store, id, input.Status)
	}
	if input.CVEID != "" && input.CVEID != row.CVEID {
		notifyResearcherCVE(r, store, id, input.CVEID)
	}
	logSecurityAudit(r, "security.report_updated", id, "old_status="+old+" new_status="+input.Status)
	updated, err := store.Get(id)
	if err != nil {
		InternalErrorCause(w, r, "process admin security report", err)
		return
	}
	RespondData(w, r, securityReportResponse(updated))
}

func securityReportResponse(row *service.SecurityReportRow) route.SecurityReport {
	if row == nil {
		return route.SecurityReport{}
	}
	return route.SecurityReport{
		TrackingID: row.TrackingID, Severity: row.Severity, Component: row.Component,
		Status: row.Status, ResearcherComment: row.ResearcherComment,
		DisclosureDate: row.DisclosureDate, CVERequested: row.CVERequested,
		CVEID: row.CVEID, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		ClosedAt: row.ClosedAt, BodyAlg: row.BodyAlg,
	}
}

func notifyResearcherCVE(r *http.Request, store *service.SecurityReportStore, id, cveID string) {
	smtp := GetSMTPService(r)
	if smtp == nil {
		return
	}
	_, contact, err := store.Body(id)
	if err != nil || contact == nil || contact.Email == "" {
		return
	}
	body := fmt.Sprintf("%s\n\n%s: %s\nCVE: %s", Translate(r, "email.security_report.status_intro"), Translate(r, "email.security_report.label_tracking"), id, cveID)
	if contact.PGPKey != "" {
		if sealed, sealErr := service.EncryptToArmoredKey(contact.PGPKey, []byte(body)); sealErr == nil {
			body = string(sealed)
		}
	}
	_ = smtp.SendEmail(contact.Email, Translate(r, "email.security_report.status_subject"), body)
}

// UpdateSecurityReport changes status, researcher comment and disclosure date, then emails the
// researcher a content-free status notice when SMTP works.
// POST /server/{admin_path}/security/reports/{tracking_id}
func UpdateSecurityReport(w http.ResponseWriter, r *http.Request) {
	store := newSecurityStore()
	id := chi.URLParam(r, "tracking_id")
	back := adminPagePath(r, adminSecurityPath+"/reports/"+id)
	if store == nil {
		renderSecurityReport(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	if err := r.ParseForm(); err != nil {
		renderSecurityReport(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderSecurityReport(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	for name := range r.PostForm {
		if name != "csrf_token" && name != "status" && name != "severity" && name != "researcher_comment" && name != "disclosure_date" && name != "cve_id" {
			renderSecurityReport(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	row, err := store.Get(id)
	if err != nil {
		renderSecurityReport(w, r, http.StatusNotFound, "error.not_found")
		return
	}
	newStatus := strings.TrimSpace(r.PostFormValue("status"))
	severity := strings.TrimSpace(r.PostFormValue("severity"))
	cveID := strings.TrimSpace(r.PostFormValue("cve_id"))
	comment := strings.TrimSpace(r.PostFormValue("researcher_comment"))
	disclosureDate := strings.TrimSpace(r.PostFormValue("disclosure_date"))
	old, err := store.UpdateDetails(id, newStatus, comment, disclosureDate, severity, cveID)
	if err == nil {
		logSecurityEvent(r, "security.report_updated", fmt.Sprintf("tracking_id=%s old=%s new=%s", id, old, newStatus))
		if newStatus == "disclosed" && old != "disclosed" {
			_ = store.AddThanks(id)
		}
		if newStatus != old {
			notifyResearcherStatus(r, store, id, newStatus)
		}
		if cveID != "" && cveID != row.CVEID {
			notifyResearcherCVE(r, store, id, cveID)
		}
	}
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, service.ErrReportNotFound) {
			status = http.StatusNotFound
		}
		renderSecurityReport(w, r, status, "errors.validation_failed")
		return
	}
	SetFlash(w, r, "success", "flash.security_report_updated")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// notifyResearcherStatus sends the status-change notice; it never carries report content.
func notifyResearcherStatus(r *http.Request, store *service.SecurityReportStore, id, status string) {
	smtp := GetSMTPService(r)
	if smtp == nil {
		return
	}
	_, contact, err := store.Body(id)
	if err != nil || contact == nil || contact.Email == "" {
		return
	}
	body := fmt.Sprintf("%s\n\n%s: %s\n%s: %s", Translate(r, "email.security_report.status_intro"),
		Translate(r, "email.security_report.label_tracking"), id,
		Translate(r, "email.security_report.label_status"), Translate(r, "security.report.state."+status))
	if contact.PGPKey != "" {
		if sealed, sealErr := service.EncryptToArmoredKey(contact.PGPKey, []byte(body)); sealErr == nil {
			body = string(sealed)
		}
	}
	_ = smtp.SendEmail(contact.Email, Translate(r, "email.security_report.status_subject"), body)
}

// ShowSecurityPolicyEditor edits the disclosure policy page.
// GET /server/{admin_path}/security/policy
func ShowSecurityPolicyEditor(w http.ResponseWriter, r *http.Request) {
	renderAdminSecurity(w, r, "admin/admin_security_policy.tmpl", "policy", map[string]interface{}{"Policy": securityPolicyText()})
}

func renderSecurityPolicyEditor(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	data := map[string]interface{}{"Policy": securityPolicyText()}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	renderAdminSecurityStatus(w, r, status, "admin/admin_security_policy.tmpl", "policy", data)
}

// UpdateSecurityPolicy saves the disclosure policy (Markdown, at most 65536 bytes).
// POST /server/{admin_path}/security/policy
func UpdateSecurityPolicy(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, adminSecurityPath+"/policy")
	if err := r.ParseForm(); err != nil {
		renderSecurityPolicyEditor(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	text := r.PostFormValue("policy")
	if !utf8.ValidString(text) || len(text) > 65536 {
		renderSecurityPolicyEditor(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	db := database.GetServerStore()
	if db == nil {
		renderSecurityPolicyEditor(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	if err := (&model.SettingsModel{Store: db}).SetString("web.security.policy", text); err != nil {
		renderSecurityPolicyEditor(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	auditSecurityPolicyUpdated(r, text)
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// ResetSecurityPolicyForm restores the built-in disclosure policy.
func ResetSecurityPolicyForm(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, adminSecurityPath+"/policy")
	db := database.GetServerStore()
	if db == nil {
		renderSecurityPolicyEditor(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	if err := (&model.SettingsModel{Store: db}).SetString("web.security.policy", ""); err != nil {
		renderSecurityPolicyEditor(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
		return
	}
	auditSecurityPolicyUpdated(r, "")
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// GetSecurityPolicyAPI returns the effective operator disclosure policy.
func GetAdminSecurityPolicyAPI(w http.ResponseWriter, r *http.Request) {
	policy := securityPolicyText()
	writeJSON(w, http.StatusOK, route.SecurityPolicyResponse{OK: true, Data: route.SecurityPolicyData{Policy: policy, IsDefault: securityPolicyIsDefault()}})
}

// PutAdminSecurityPolicyAPI replaces the operator disclosure policy.
func PutAdminSecurityPolicyAPI(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 393316)
	var request route.SecurityPolicyRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Policy == nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}
	var extra interface{}
	if decoder.Decode(&extra) != io.EOF {
		RespondError(w, r, http.StatusBadRequest, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}
	if !utf8.ValidString(*request.Policy) || len(*request.Policy) > 65536 {
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_INPUT", Translate(r, "errors.validation_failed"))
		return
	}
	db := database.GetServerStore()
	if db == nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	if err := (&model.SettingsModel{Store: db}).SetString("web.security.policy", *request.Policy); err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "DATABASE_ERROR", "save security policy", err)
		return
	}
	auditSecurityPolicyUpdated(r, *request.Policy)
	GetAdminSecurityPolicyAPI(w, r)
}

// DeleteAdminSecurityPolicyAPI resets the policy to the built-in default.
func DeleteAdminSecurityPolicyAPI(w http.ResponseWriter, r *http.Request) {
	db := database.GetServerStore()
	if db == nil {
		RespondError(w, r, http.StatusInternalServerError, "DATABASE_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	if err := (&model.SettingsModel{Store: db}).SetString("web.security.policy", ""); err != nil {
		RespondErrorCause(w, r, http.StatusInternalServerError, "DATABASE_ERROR", "reset security policy", err)
		return
	}
	auditSecurityPolicyUpdated(r, "")
	GetAdminSecurityPolicyAPI(w, r)
}

// ShowSecurityThanksEditor lists every hall-of-fame entry for the admin.
// GET /server/{admin_path}/security/thanks
func ShowSecurityThanksEditor(w http.ResponseWriter, r *http.Request) {
	var entries []service.ThanksEntry
	if store := newSecurityStore(); store != nil {
		entries, _ = store.Thanks(false)
	}
	renderAdminSecurity(w, r, "admin/admin_security_thanks.tmpl", "thanks", map[string]interface{}{"Entries": entries})
}

func renderSecurityThanksEditor(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	var entries []service.ThanksEntry
	if store := newSecurityStore(); store != nil {
		entries, _ = store.Thanks(false)
	}
	data := map[string]interface{}{"Entries": entries}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	renderAdminSecurityStatus(w, r, status, "admin/admin_security_thanks.tmpl", "thanks", data)
}

// UpdateSecurityThanks edits one entry (credit, visibility, sort order).
// POST /server/{admin_path}/security/thanks
func UpdateSecurityThanks(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, adminSecurityPath+"/thanks")
	if err := r.ParseForm(); err != nil {
		renderSecurityThanksEditor(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	store := newSecurityStore()
	id, idErr := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	order, orderErr := strconv.Atoi(r.PostFormValue("sort_order"))
	if idErr != nil || id <= 0 || orderErr != nil {
		renderSecurityThanksEditor(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	if store == nil {
		renderSecurityThanksEditor(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	if err := store.UpdateThanks(id, strings.TrimSpace(r.PostFormValue("credit")), config.IsTruthy(r.PostFormValue("visible")), order); err != nil {
		renderSecurityThanksEditor(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// ShowSecurityKeypair shows the keypair state and its actions.
// GET /server/{admin_path}/security/keypair
func ShowSecurityKeypair(w http.ResponseWriter, r *http.Request) {
	renderSecurityKeypair(w, r, http.StatusOK, "")
}

func renderSecurityKeypair(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	data := map[string]interface{}{"HasKey": false}
	if store := newSecurityStore(); store != nil {
		if store.PGP.Exists() {
			if info, err := store.PGP.Info(); err == nil {
				data["HasKey"], data["Info"] = true, info
			}
		}
		data["Keyservers"] = keyserverList()
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	renderAdminSecurityStatus(w, r, status, "admin/admin_security_keypair.tmpl", "keypair", data)
}

// keyserverList returns the shared web.security.keyservers configuration.
func keyserverList() []string {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return append([]string(nil), config.DefaultAppConfig().Web.Security.Keyservers...)
	}
	return append([]string(nil), cfg.Web.Security.Keyservers...)
}

// verifyAdminPassword re-prompts the signed-in admin's password for a sensitive operation.
func verifyAdminPassword(r *http.Request, password string) bool {
	db := database.GetUsersStore()
	username := AdminUsername(r)
	if db == nil || username == "" || password == "" || passwordHasSurroundingWhitespace(password) {
		return false
	}
	var hash string
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT password_hash FROM admins WHERE username = ?", username).Scan(&hash)
	if err != nil {
		return false
	}
	ok, verr := model.VerifyPassword(password, hash)
	return verr == nil && ok
}

// SecurityKeypairAction runs one keypair action. Destructive and key-exporting actions are
// sensitive operations: the admin password is re-prompted and the action is audited.
// POST /server/{admin_path}/security/keypair
func SecurityKeypairAction(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, adminSecurityPath+"/keypair")
	store := newSecurityStore()
	cfg := config.GetGlobalConfig()
	actionPath := strings.Trim(strings.TrimPrefix(r.URL.Path, back), "/")
	action := map[string]string{
		"generate": "generate", "publish": "publish", "rotate": "rotate", "export": "export_private",
		"import": "import_private", "delete": "delete",
	}[actionPath]
	if store == nil || cfg == nil || action == "" {
		status := http.StatusServiceUnavailable
		if action == "" {
			status = http.StatusBadRequest
		}
		renderSecurityKeypair(w, r, status, "flash.keypair_failed")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64*1024)
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data") {
		if r.ParseMultipartForm(64*1024) != nil {
			renderSecurityKeypair(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
	} else if r.ParseForm() != nil {
		renderSecurityKeypair(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	appName := cfg.Server.Branding.Title
	email := cfg.Server.Contact.ResolveContactEmail("security")
	sensitive := action == "delete" || action == "export_private" || action == "import_private" || action == "rotate"
	confirmations := map[string]string{"rotate": "ROTATE PGP KEY", "export_private": "EXPORT PGP KEY", "import_private": "IMPORT PGP KEY", "delete": "DELETE PGP KEY"}
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	if expected := confirmations[action]; expected != "" {
		if r.PostFormValue("confirm") != expected || len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
			logSecurityAudit(r, "security.keypair_"+action+"_denied", "pgp", "typed confirmation or reason invalid")
			renderSecurityKeypair(w, r, http.StatusUnprocessableEntity, "flash.keypair_failed")
			return
		}
	}
	if sensitive && !verifyAdminPassword(r, r.PostFormValue("password")) {
		logSecurityAudit(r, "security.keypair_"+action+"_denied", "pgp", "password re-prompt failed")
		renderSecurityKeypair(w, r, http.StatusForbidden, "flash.keypair_password_invalid")
		return
	}
	var err error
	switch action {
	case "generate", "rotate":
		if _, err = store.PGP.Generate(appName, email, action == "rotate"); err == nil {
			_, _ = store.PGP.PublishToKeyservers(r.Context(), keyserverList())
			logSecurityAudit(r, "security.keypair_"+action, "pgp", "reason="+sanitizeLogToken(reason))
		}
	case "publish":
		_, err = store.PGP.PublishToKeyservers(r.Context(), keyserverList())
	case "delete":
		if err = store.PGP.Delete(); err == nil {
			logSecurityAudit(r, "security.keypair_deleted", "pgp", "reason="+sanitizeLogToken(reason))
		}
	case "import_private":
		privateKey := r.PostFormValue("private_key")
		if file, _, fileErr := r.FormFile("private_key"); fileErr == nil {
			defer func() { _ = file.Close() }()
			data, readErr := io.ReadAll(io.LimitReader(file, 32769))
			if readErr != nil || len(data) > 32768 {
				err = errors.New("invalid private key file")
			} else {
				privateKey = string(data)
			}
		} else if privateKey == "" {
			err = errors.New("private key file is required")
		}
		if err == nil {
			var warning string
			warning, err = store.PGP.ImportPrivate(privateKey, appName+" Security")
			if err == nil {
				logSecurityAudit(r, "security.keypair_imported", "pgp", "reason="+sanitizeLogToken(reason)+" "+warning)
			}
		}
	case "export_private":
		if exportPrivateKey(w, r, store) {
			return
		}
		err = errors.New("export refused")
	default:
		err = errors.New("unknown action")
	}
	if err != nil {
		status := http.StatusInternalServerError
		if action == "import_private" || action == "export_private" {
			status = http.StatusUnprocessableEntity
		}
		renderSecurityKeypair(w, r, status, "flash.keypair_failed")
		return
	}
	SetFlash(w, r, "success", "flash.keypair_done")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

// exportPrivateKey streams the decrypted private key once per hour per admin, with a typed reason.
// It returns true when the download was written.
func exportPrivateKey(w http.ResponseWriter, r *http.Request, store *service.SecurityReportStore) bool {
	reason := strings.TrimSpace(r.PostFormValue("reason"))
	db := database.GetServerStore()
	if reason == "" || len([]rune(reason)) > 500 || db == nil {
		return false
	}
	settings := &model.SettingsModel{Store: db}
	key := "security.private_key_export." + AdminUsername(r)
	if last, err := time.Parse(time.RFC3339, settings.GetString(key, "")); err == nil && time.Since(last) < time.Hour {
		return false
	}
	armored, err := store.PGP.PrivateKey()
	if err != nil {
		return false
	}
	_ = settings.SetString(key, time.Now().UTC().Format(time.RFC3339))
	logSecurityAudit(r, "security.private_key_exported", "pgp", "reason="+sanitizeLogToken(reason))
	w.Header().Set("Content-Type", "application/pgp-keys")
	w.Header().Set("Content-Disposition", `attachment; filename="pgp.priv.asc"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(armored))
	return true
}

// DownloadSecurityPublicKey serves pgp.pub.asc from the admin panel.
// GET /server/{admin_path}/security/keypair/public
func DownloadSecurityPublicKey(w http.ResponseWriter, r *http.Request) {
	store := newSecurityStore()
	if store == nil || !store.PGP.Exists() {
		http.NotFound(w, r)
		return
	}
	pub, err := store.PGP.PublicKey()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/pgp-keys")
	w.Header().Set("Content-Disposition", `attachment; filename="pgp.pub.asc"`)
	_, _ = w.Write([]byte(pub))
}

// PurgeSecurityReports is the daily cleanup task body: closed reports past retention are deleted.
func PurgeSecurityReports(db *database.Store, retentionDays int) (int64, error) {
	return (&service.SecurityReportStore{Store: db}).Purge(retentionDays)
}
