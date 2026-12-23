package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	paths "github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// securityLogger receives security.log events; main wires it at startup.
var securityLogger *util.Logger

// SetSecurityLogger sets the logger that writes security.log and audit.log entries.
func SetSecurityLogger(l *util.Logger) { securityLogger = l }

// logSecurityEvent writes one security.log line. Callers never pass report content or PII.
func logSecurityEvent(r *http.Request, event, details string) {
	if securityLogger != nil {
		securityLogger.Security(util.TrustedGetClientIP(r), event, details)
	}
}

// logSecurityAudit writes one audit entry and reports failures to the application log.
func logSecurityAudit(r *http.Request, action, resource, detail string) {
	if err := writeSecurityAudit(r, action, resource, detail); err != nil {
		log.Printf("audit log write failed: action=%s error=%v", action, err)
	}
}

func writeSecurityAudit(r *http.Request, action, resource, detail string) error {
	if securityLogger == nil {
		return fmt.Errorf("security audit logger is unavailable")
	}
	return securityLogger.Audit(AdminUsername(r), action, resource, "", detail, util.TrustedGetClientIP(r), r.UserAgent(), true, "")
}

// securityKeyDir is where the project keypair files live (PART 11: {config_dir}/security/).
var securityKeyDir = func() string { return filepath.Join(paths.GetConfigDir(), "security") }

// newSecurityStore builds the report store over the server database.
func newSecurityStore() *service.SecurityReportStore {
	db := database.GetServerStore()
	if db == nil {
		return nil
	}
	key := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		key = cfg.Server.Security.EncryptionKey
	}
	return &service.SecurityReportStore{Store: db, EncryptionKey: key, PGP: service.NewPGPKeyManager(db, securityKeyDir())}
}

// securityIDFromRequest returns the supplied security_id when it is currently valid, else "".
// An invalid or expired id silently falls back to the standard contact mode and is logged
// only as the first 8 hex characters of its SHA-256 (PART 11).
func securityIDFromRequest(r *http.Request, supplied string) string {
	supplied = strings.TrimSpace(supplied)
	if supplied == "" {
		return ""
	}
	db := database.GetServerStore()
	if db != nil && service.ValidSecurityID(db, supplied) {
		return supplied
	}
	logSecurityEvent(r, "security.security_id_invalid", fmt.Sprintf("ua=%q id_hash=%s", r.UserAgent(), service.SecurityIDFingerprint(supplied)))
	return ""
}

// securityComponentOptions are the affected-component suggestions, taken from the IDEA.md features.
var securityComponentOptions = []string{"weather", "alerts", "earthquakes", "hurricanes", "moon", "locations", "accounts", "admin", "api", "frontend", "other"}

var securitySeverities = []string{"critical", "high", "medium", "low", "informational"}
var securityCredits = []string{"real_name", "handle", "no", "anonymous"}

// securityFieldSpecs is the single definition of the security-report fields (PART 11
// "Security-mode form fields"): the HTML form, the API description and the validation
// all read it.
func securityFieldSpecs() []contactFieldSpec {
	return []contactFieldSpec{
		{Name: "name", Type: "text", Required: true, MaxLength: intPtr(contactNameMax)},
		{Name: "email", Type: "email", Required: true, MaxLength: intPtr(contactEmailMax)},
		{Name: "researcher_gpg", Type: "textarea", MaxLength: intPtr(16384), MaxLengthWhen: []contactMaxLengthWhen{{Prefix: "https://", MaxLength: 2048}}},
		{Name: "affected_component", Type: "text", Required: true, MaxLength: intPtr(255), Options: securityComponentOptions},
		{Name: "affected_endpoint", Type: "text", MaxLength: intPtr(2048)},
		{Name: "severity", Type: "enum", Required: true, Options: securitySeverities},
		{Name: "summary", Type: "text", Required: true, MaxLength: intPtr(200)},
		{Name: "steps", Type: "textarea", Required: true, MaxLength: intPtr(10000)},
		{Name: "impact", Type: "textarea", Required: true, MaxLength: intPtr(5000)},
		{Name: "suggested_fix", Type: "textarea", MaxLength: intPtr(5000)},
		{Name: "cve_requested", Type: "checkbox"},
		{Name: "disclosure_days", Type: "number"},
		{Name: "credit_preference", Type: "enum", Required: true, Options: securityCredits},
		{Name: "credit_handle", Type: "text", MaxLength: intPtr(100), RequiredWhen: &contactRequiredWhen{Field: "credit_preference", Equals: "handle"}},
		{Name: "disclosure_agreement", Type: "checkbox", Required: true},
		{Name: "captcha", Type: "captcha", Required: true},
	}
}

// invalidSecurityField returns the first field of values that breaks the published rules, or "".
// Values are trimmed in place; limits count Unicode characters.
func invalidSecurityField(values map[string]string) string {
	for _, spec := range securityFieldSpecs() {
		if spec.Type == "captcha" {
			continue
		}
		value := strings.TrimSpace(values[spec.Name])
		values[spec.Name] = value
		required := spec.Required
		if spec.RequiredWhen != nil && values[spec.RequiredWhen.Field] == spec.RequiredWhen.Equals {
			required = true
		}
		if spec.Type == "checkbox" {
			if required && !config.IsTruthy(value) {
				return spec.Name
			}
			continue
		}
		if value == "" {
			if required {
				return spec.Name
			}
			continue
		}
		limit := 0
		if spec.MaxLength != nil {
			limit = *spec.MaxLength
		}
		for _, when := range spec.MaxLengthWhen {
			if strings.HasPrefix(value, when.Prefix) {
				limit = when.MaxLength
			}
		}
		if limit > 0 && utf8.RuneCountInString(value) > limit {
			return spec.Name
		}
		if (spec.Type == "text" || spec.Type == "email") && strings.ContainsAny(value, "\r\n") {
			return spec.Name
		}
		if spec.Type == "enum" && !stringIn(value, spec.Options) {
			return spec.Name
		}
		if spec.Type == "number" {
			if days, err := strconv.Atoi(value); err != nil || days < 1 || days > 3650 {
				return spec.Name
			}
		}
	}
	return ""
}

func stringIn(value string, options []string) bool {
	for _, o := range options {
		if o == value {
			return true
		}
	}
	return false
}

// Result keys of a security report submission.
const (
	securityReceived = "received"
	securityInvalid  = "invalid"
	securityFailed   = "failed"
)

// deliverSecurityReport validates, captcha-checks and stores one report. It returns a result
// key, the tracking id on success and the first invalid field on failure.
func deliverSecurityReport(r *http.Request, cfg *config.AppConfig, securityID string, values map[string]string, captcha contactForm) (result, trackingID, field string) {
	if field = invalidSecurityField(values); field != "" {
		return securityInvalid, "", field
	}
	if mail := (&contactForm{Name: values["name"], Email: values["email"], Subject: "x", Message: "x"}); invalidContactIdentity(mail) != "" {
		return securityInvalid, "", invalidContactIdentity(mail)
	}
	if res := checkContactCaptcha(r, cfg, captcha); res != "" {
		return res, "", "captcha"
	}
	return storeSecurityReport(r, cfg, securityID, values)
}

func storeSecurityReport(r *http.Request, cfg *config.AppConfig, securityID string, values map[string]string) (result, trackingID, field string) {
	store := newSecurityStore()
	if store == nil {
		return securityFailed, "", ""
	}
	armoredKey := ""
	if values["researcher_gpg"] != "" {
		key, err := service.FetchResearcherKey(r.Context(), values["researcher_gpg"])
		if err != nil {
			return securityInvalid, "", "researcher_gpg"
		}
		armoredKey = key
	}
	days, _ := strconv.Atoi(values["disclosure_days"])
	if days == 0 {
		days = 90
	}
	report := service.SecurityReport{
		ResearcherName: values["name"], Component: values["affected_component"], Endpoint: values["affected_endpoint"],
		Severity: values["severity"], Summary: values["summary"], Steps: values["steps"], Impact: values["impact"],
		SuggestedFix: values["suggested_fix"], CVERequested: config.IsTruthy(values["cve_requested"]), DisclosureDays: days,
		CreditPreference: values["credit_preference"], CreditHandle: values["credit_handle"],
		AppVersion: Version, CommitHash: CommitID, RequestUserAgent: r.UserAgent(), SubmittedAt: util.Now(),
	}
	tracking, token, err := store.Create(securityID, report, service.ReportContact{Name: values["name"], Email: values["email"], PGPKey: armoredKey})
	if err != nil {
		logSecurityEvent(r, "security.report_failed", "store error")
		return securityFailed, "", ""
	}
	notified := dispatchSecurityReportWebhooks(r, cfg, tracking, report)
	if notifySecurityReport(r, cfg, tracking, token, report, values["email"], armoredKey) {
		notified = true
	}
	if securityLogger != nil {
		securityLogger.Security("", "security.report_received", fmt.Sprintf("tracking_id=%s notified=%t severity=%s component=%s", tracking, notified, report.Severity, sanitizeLogToken(report.Component)))
	}
	return securityReceived, tracking, ""
}

func dispatchSecurityReportWebhooks(r *http.Request, cfg *config.AppConfig, tracking string, report service.SecurityReport) bool {
	if cfg == nil {
		cfg = config.GetGlobalConfig()
	}
	if cfg == nil {
		return false
	}
	base := service.ContactWebhookMessage{
		Event: "security.report_received", Subject: Translate(r, "email.security_report.maintainer_subject") + " " + tracking,
		Severity: report.Severity, ProjectName: "wthr", ProjectVersion: Version,
		TrackingID: tracking, FailureRateKey: util.TrustedGetClientIP(r),
	}
	base.Body = fmt.Sprintf("%s (%s, %s). Read this report in the security reports tracker or with the security maintenance command.", tracking, sanitizeLogToken(report.Severity), sanitizeLogToken(report.Component))
	sent, _ := service.DispatchContactWebhooksWithRetry(r.Context(), cfg.Server.Contact, "security", base)
	return sent > 0
}

// sanitizeLogToken keeps a free-text component safe for one log line.
func sanitizeLogToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '/' {
			b.WriteRune(r)
		}
		if b.Len() >= 40 {
			break
		}
	}
	return b.String()
}

func securityReportEmailRecipient(contact config.ContactConfig) (string, bool) {
	if recipient := strings.TrimSpace(contact.Security.Email); recipient != "" {
		return recipient, false
	}
	return strings.TrimSpace(contact.Admin.Email), true
}

// notifySecurityReport sends one configured maintainer notification and the researcher
// acknowledgment when SMTP works. Maintainer report content is encrypted before sending.
func notifySecurityReport(r *http.Request, cfg *config.AppConfig, tracking, token string, report service.SecurityReport, researcherEmail, researcherKey string) bool {
	smtp := GetSMTPService(r)
	notified := false
	if cfg == nil {
		cfg = config.GetGlobalConfig()
	}
	if smtp != nil && cfg != nil {
		recipient, adminFallback := securityReportEmailRecipient(cfg.Server.Contact)
		if recipient != "" {
			subject := Translate(r, "email.security_report.maintainer_subject") + " " + tracking
			if adminFallback {
				body := fmt.Sprintf("Security report %s received (%s, %s). Read it in the authenticated security reports tracker or with the security maintenance command.", tracking, sanitizeLogToken(report.Severity), sanitizeLogToken(report.Component))
				notified = smtp.SendEmail(recipient, subject, body) == nil
			} else {
				content, marshalErr := json.Marshal(struct {
					Tracking string                 `json:"tracking_id"`
					Report   service.SecurityReport `json:"report"`
				}{tracking, report})
				if marshalErr == nil {
					store := newSecurityStore()
					var publicKey string
					if store != nil && store.PGP != nil && store.PGP.Exists() {
						publicKey, _ = store.PGP.PublicKey()
					}
					if strings.TrimSpace(publicKey) != "" {
						if sealed, sealErr := service.EncryptToArmoredKey(publicKey, content); sealErr == nil {
							notified = smtp.SendEmail(recipient, subject, string(sealed)) == nil
						}
					} else if sealed, sealErr := util.EncryptAtRest(cfg.Server.Security.EncryptionKey, string(content)); sealErr == nil {
						warning := Translate(r, "email.security_report.maintainer_warning")
						notified = smtp.SendEmailAttachment(recipient, subject, warning, tracking+".enc", "application/octet-stream", []byte(sealed)) == nil
					}
				}
			}
		}
	}
	link := util.BuildURL(r, "/server/security/report/"+tracking) + "?token=" + url.QueryEscape(token)
	body := fmt.Sprintf("%s\n\n%s: %s\n%s: %s\n\n%s", Translate(r, "email.security_report.ack_intro"),
		Translate(r, "email.security_report.label_tracking"), tracking,
		Translate(r, "email.security_report.label_status_link"), link, Translate(r, "email.security_report.ack_footer"))
	if researcherKey != "" {
		if sealed, err := service.EncryptToArmoredKey(researcherKey, []byte(body)); err == nil {
			body = string(sealed)
		}
	}
	if smtp == nil {
		return notified
	}
	_ = smtp.SendEmail(researcherEmail, Translate(r, "email.security_report.ack_subject"), body)
	return notified
}

// securityFormValues reads the security fields from a parsed form.
func securityFormValues(r *http.Request) map[string]string {
	values := map[string]string{}
	for _, spec := range securityFieldSpecs() {
		if spec.Type != "captcha" {
			values[spec.Name] = r.PostFormValue(spec.Name)
		}
	}
	return values
}

// renderSecurityReceived renders the confirmation after a web submission.
func renderSecurityReceived(w http.ResponseWriter, r *http.Request, cfg *config.AppConfig, tracking string) {
	data := map[string]interface{}{
		"page":       "security_report_received",
		"server":     pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
		"HostInfo":   util.GetHostInfo(r),
		"TrackingID": tracking,
	}
	NegotiateResponse(w, r, "page/security_report_received.tmpl", data)
}

// securityReportFormData builds the template data of the security-mode contact form.
func securityReportFormData(w http.ResponseWriter, r *http.Request, cfg *config.AppConfig, securityID string, captcha map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{
		"page":       "contact",
		"server":     pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
		"HostInfo":   util.GetHostInfo(r),
		"flash":      TakeFlash(w, r),
		"Captcha":    captcha,
		"SecurityID": securityID,
		"Components": securityComponentOptions,
		"Severities": securitySeverities,
		"Credits":    securityCredits,
		"Fields":     securityFieldSpecs(),
	}
}

// ShowSecurityReportStatus is the researcher status page.
// GET /server/security/report/{tracking_id}?token=... (no API mirror: the emailed one-shot link stays off the API surface)
func ShowSecurityReportStatus(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		store := newSecurityStore()
		if store == nil {
			http.NotFound(w, r)
			return
		}
		row, err := store.ResearcherView(chi.URLParam(r, "tracking_id"), r.URL.Query().Get("token"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		data := map[string]interface{}{
			"page":     "security_report_status",
			"server":   pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo": util.GetHostInfo(r),
			"Report":   row,
		}
		NegotiateResponse(w, r, "page/security_report_status.tmpl", data)
	}
}

// ServePGPKey serves the project public key. GET /.well-known/pgp-key.asc
func ServePGPKey() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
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
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write([]byte(pub))
	}
}
