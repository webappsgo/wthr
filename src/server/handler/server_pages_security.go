package handler

import (
	htmltemplate "html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/microcosm-cc/bluemonday"
	"github.com/russross/blackfriday/v2"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// securityOverview builds the data behind /server/security and its JSON mirror: the contact
// channels in RFC 9116 preference order (GitHub private reporting, the security-report form with
// the current security_id, the mailto CC address), the security.txt expiry, the PGP key state and
// the policy and hall-of-fame links. Every URL is resolved per request.
func securityOverview(r *http.Request, cfg *config.AppConfig) map[string]interface{} {
	contacts := make([]map[string]string, 0)
	settings := &model.SettingsModel{}
	if db := database.GetServerStore(); db != nil {
		settings = &model.SettingsModel{Store: db}
		if report := safeSecurityReportURL(settings.GetString("web.security.report_url", "")); report != "" {
			contacts = append(contacts, map[string]string{"type": "github", "url": report})
		}
		if cfg != nil && cfg.Server.Pages.Contact.Enabled {
			if id, err := service.CurrentSecurityID(db); err == nil {
				if url, ok := util.BuildAbsoluteURL(r, "/server/contact?security_id="+id); ok {
					contacts = append(contacts, map[string]string{"type": "contact_form", "url": url})
				}
			}
		}
	}
	if cfg != nil {
		if email := strings.TrimSpace(cfg.Server.Contact.ResolveContactEmail("security")); email != "" {
			contacts = append(contacts, map[string]string{"type": "email", "address": email})
		}
	}
	expires := ""
	pgp := map[string]interface{}{"available": false, "url": nil, "fingerprint": nil}
	if db := database.GetServerStore(); db != nil {
		expires = settings.GetString("security.expires", "")
		manager := service.NewPGPKeyManager(db, securityKeyDir())
		if manager.Exists() {
			if info, err := manager.Info(); err == nil {
				pgp = map[string]interface{}{"available": true, "url": nil, "fingerprint": info.Fingerprint}
				if keyURL, ok := util.BuildAbsoluteURL(r, "/.well-known/pgp-key.asc"); ok {
					pgp = map[string]interface{}{"available": true, "url": keyURL, "fingerprint": info.Fingerprint}
				}
			}
		}
	}
	var policyURL, thanksURL, reportURL interface{}
	if value, ok := util.BuildAbsoluteURL(r, "/server/security/policy"); ok {
		policyURL = value
	}
	if value, ok := util.BuildAbsoluteURL(r, "/server/security/thanks"); ok {
		thanksURL = value
	}
	if cfg != nil && cfg.Server.Pages.Contact.Enabled {
		if value, ok := util.BuildAbsoluteURL(r, "/server/contact"); ok {
			reportURL = value
		}
	}
	result := map[string]interface{}{
		"contacts":   contacts,
		"expires":    expires,
		"pgp":        pgp,
		"policy_url": policyURL,
		"thanks_url": thanksURL,
	}
	if cfg != nil && cfg.Server.Pages.Contact.Enabled {
		result["report_url"] = reportURL
	}
	return result
}

func safeSecurityReportURL(raw string) string {
	parsed, err := url.ParseRequestURI(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
		return ""
	}
	return parsed.String()
}

func securityAPIResponse(overview map[string]interface{}) route.SecurityOverviewResponse {
	contacts := make([]route.SecurityContact, 0)
	if values, ok := overview["contacts"].([]map[string]string); ok {
		for _, value := range values {
			contactValue := value["value"]
			if contactValue == "" {
				contactValue = value["url"]
			}
			if contactValue == "" {
				contactValue = value["address"]
			}
			contacts = append(contacts, route.SecurityContact{Type: value["type"], Value: contactValue})
		}
	}
	pgpValues, _ := overview["pgp"].(map[string]interface{})
	pgp := route.SecurityPGPInfo{
		Available:   pgpValues["available"].(bool),
		URL:         overviewStringPointer(pgpValues, "url"),
		Fingerprint: overviewStringPointer(pgpValues, "fingerprint"),
	}
	policyURL := overviewStringPointer(overview, "policy_url")
	thanksURL := overviewStringPointer(overview, "thanks_url")
	var reportURL **string
	if cfgEnabled, exists := overview["report_url"]; exists {
		var value *string
		if text, ok := cfgEnabled.(string); ok && text != "" {
			value = &text
		}
		reportURL = &value
	}
	return route.SecurityOverviewResponse{
		Contacts:  contacts,
		Expires:   overview["expires"].(string),
		PGP:       pgp,
		PolicyURL: policyURL,
		ThanksURL: thanksURL,
		ReportURL: reportURL,
	}
}

func overviewStringPointer(values map[string]interface{}, key string) *string {
	text, ok := values[key].(string)
	if !ok || text == "" {
		return nil
	}
	return &text
}

// securityPolicyText returns the operator-edited disclosure policy (Markdown), or "" for the default.
func securityPolicyText() string {
	if db := database.GetServerStore(); db != nil {
		if policy := (&model.SettingsModel{Store: db}).GetString("web.security.policy", ""); strings.TrimSpace(policy) != "" {
			return policy
		}
	}
	return defaultSecurityPolicyText()
}

func securityPolicyIsDefault() bool {
	if db := database.GetServerStore(); db != nil {
		return strings.TrimSpace((&model.SettingsModel{Store: db}).GetString("web.security.policy", "")) == ""
	}
	return true
}

func renderSecurityPolicyMarkdown(policy string) htmltemplate.HTML {
	if strings.TrimSpace(policy) == "" {
		return ""
	}
	rendered := blackfriday.Run([]byte(policy))
	sanitizer := bluemonday.NewPolicy().AllowElements("p", "h1", "h2", "h3", "h4", "h5", "h6", "ul", "ol", "li", "blockquote", "em", "strong", "del", "code", "pre", "table", "thead", "tbody", "tr", "th", "td", "hr", "br")
	return htmltemplate.HTML(sanitizer.SanitizeBytes(rendered))
}

func renderSecurityPolicyPageMarkdown(policy string) htmltemplate.HTML {
	rendered := string(renderSecurityPolicyMarkdown(policy))
	rendered = strings.ReplaceAll(rendered, "<h1>", "<h2>")
	rendered = strings.ReplaceAll(rendered, "</h1>", "</h2>")
	return htmltemplate.HTML(rendered)
}

// ShowSecurityPage renders the human-readable security overview.
// GET /server/security
func ShowSecurityPage(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		overview := securityOverview(r, cfg)
		data := map[string]interface{}{
			"page":           "security",
			"server":         pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo":       util.GetHostInfo(r),
			"Overview":       overview,
			"ContactEnabled": cfg.Server.Pages.Contact.Enabled,
		}
		NegotiateResponse(w, r, "page/security.tmpl", data)
	}
}

// GetSecurityAPI is the JSON mirror of /server/security.
// GET /api/{api_version}/server/security
func GetSecurityAPI(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondNegotiatedData(w, r, http.StatusOK, securityAPIResponse(securityOverview(r, cfg)))
	}
}

// ShowSecurityPolicyPage renders the coordinated-disclosure policy.
// GET /server/security/policy
func ShowSecurityPolicyPage(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := map[string]interface{}{
			"page":       "security_policy",
			"server":     pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo":   util.GetHostInfo(r),
			"PolicyHTML": renderSecurityPolicyPageMarkdown(securityPolicyText()),
		}
		NegotiateResponse(w, r, "page/security_policy.tmpl", data)
	}
}

// GetSecurityPolicyAPI is the JSON mirror of the disclosure policy.
// GET /api/{api_version}/server/security/policy
func GetSecurityPolicyAPI() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondNegotiatedData(w, r, http.StatusOK, route.PublicSecurityPolicyResponse{Policy: securityPolicyText()})
	}
}

// ShowSecurityThanksPage renders the acknowledgments page.
// GET /server/security/thanks
func ShowSecurityThanksPage(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := map[string]interface{}{
			"page":     "security_thanks",
			"server":   pageServerData(r, map[string]interface{}{"Title": cfg.Server.Branding.Title}),
			"HostInfo": util.GetHostInfo(r),
			"Entries":  publicThanks(),
		}
		NegotiateResponse(w, r, "page/security_thanks.tmpl", data)
	}
}

// GetSecurityThanksAPI is the JSON mirror of the acknowledgments page.
// GET /api/{api_version}/server/security/thanks
func GetSecurityThanksAPI() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondNegotiatedData(w, r, http.StatusOK, route.SecurityThanksResponse{Entries: publicThanks()})
	}
}

// publicThanks lists the visible hall-of-fame entries; each credit honors the researcher's preference.
func publicThanks() []route.SecurityThanksEntry {
	entries := []route.SecurityThanksEntry{}
	if store := newSecurityStore(); store != nil {
		if found, err := store.Thanks(true); err == nil && found != nil {
			for _, entry := range found {
				entries = append(entries, route.SecurityThanksEntry{Credit: entry.Credit, Date: entry.Date, Severity: entry.Severity})
			}
		}
	}
	return entries
}
