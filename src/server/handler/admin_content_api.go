package handler

import (
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/microcosm-cc/bluemonday"
	"github.com/russross/blackfriday/v2"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// AdminContentAPI serves canonical operator-authored content and site policy.
type AdminContentAPI struct{}

func NamedPageHandler(name, parameter string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		chi.RouteContext(r.Context()).URLParams.Add(parameter, name)
		handler(w, r)
	}
}

func contentConfig(w http.ResponseWriter, r *http.Request) *config.AppConfig {
	cfg, err := config.CurrentConfig()
	if err != nil || cfg == nil {
		if err != nil {
			InternalErrorCause(w, r, "load content configuration", err)
		} else {
			InternalError(w, r, Translate(r, "errors.common.internal_error"))
		}
		return nil
	}
	copy := *cfg
	return &copy
}

func saveContentConfig(w http.ResponseWriter, r *http.Request, cfg *config.AppConfig) bool {
	if err := config.SaveConfig(cfg); err != nil {
		InternalErrorCause(w, r, "save content configuration", err)
		return false
	}
	config.SetGlobalConfig(cfg)
	return true
}

func decodeContentPatch(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
		return false
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
		return false
	}
	return true
}

func auditConfigUpdated(r *http.Request, resource string) {
	value, ok := reqctx.GetValue(r.Context(), "auditLogger")
	logger, valid := value.(*service.AuditLogger)
	if !ok || !valid || logger == nil {
		return
	}
	_ = logger.LogSuccess("config.updated", "configuration", "admin", strconv.FormatInt(int64(AdminID(r)), 10), util.TrustedGetClientIP(r), map[string]interface{}{"resource": resource})
}

func (AdminContentAPI) GetAnnouncements(w http.ResponseWriter, r *http.Request) {
	cfg := contentConfig(w, r)
	if cfg != nil {
		RespondData(w, r, announcementsResponse(cfg.Web.Announcements))
	}
}

func (AdminContentAPI) PatchAnnouncements(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminAnnouncementsPatch
	if !decodeContentPatch(w, r, &req) {
		return
	}
	if req.Web.Announcements == nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	ids := map[string]bool{}
	for i, m := range req.Web.Announcements.Messages {
		if strings.TrimSpace(m.ID) == "" || ids[m.ID] {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": fmt.Sprintf("messages[%d].id", i), "rule": "required_or_unique"})
			return
		}
		ids[m.ID] = true
		switch m.Type {
		case "warning", "info", "error", "success":
		default:
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": fmt.Sprintf("messages[%d].type", i), "rule": "valid_value"})
			return
		}
		start, e1 := time.Parse(time.RFC3339, m.Start)
		end, e2 := time.Parse(time.RFC3339, m.End)
		if e1 != nil || e2 != nil || !end.After(start) {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": fmt.Sprintf("messages[%d].time_range", i), "rule": "valid_range"})
			return
		}
	}
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	cfg.Web.Announcements = configAnnouncements(*req.Web.Announcements)
	if saveContentConfig(w, r, cfg) {
		auditConfigUpdated(r, "web.announcements")
		RespondData(w, r, announcementsResponse(cfg.Web.Announcements))
	}
}

func announcementsResponse(value config.AnnouncementsConfig) serverroute.AdminAnnouncementsResponse {
	var response serverroute.AdminAnnouncementsResponse
	response.Web.Announcements.Enabled = value.Enabled
	response.Web.Announcements.Messages = make([]serverroute.AdminAnnouncement, 0, len(value.Messages))
	for _, message := range value.Messages {
		response.Web.Announcements.Messages = append(response.Web.Announcements.Messages, serverroute.AdminAnnouncement{
			ID: message.ID, Type: message.Type, Title: message.Title, Message: message.Message,
			Start: message.Start, End: message.End, Dismissible: message.Dismissible,
		})
	}
	return response
}

func configAnnouncements(value serverroute.AdminAnnouncements) config.AnnouncementsConfig {
	result := config.AnnouncementsConfig{Enabled: value.Enabled, Messages: make([]config.AnnouncementConfig, 0, len(value.Messages))}
	for _, message := range value.Messages {
		result.Messages = append(result.Messages, config.AnnouncementConfig{
			ID: message.ID, Type: message.Type, Title: message.Title, Message: message.Message,
			Start: message.Start, End: message.End, Dismissible: message.Dismissible,
		})
	}
	return result
}

func (AdminContentAPI) GetFooter(w http.ResponseWriter, r *http.Request) {
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	html := operatorBodyForDisplay(cfg.Server.Branding.Content.Footer.Body)
	RespondData(w, r, serverroute.AdminFooterResponse{HTML: html, Preview: bluemonday.UGCPolicy().Sanitize(html)})
}

func (AdminContentAPI) PatchFooter(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminFooterPatch
	if !decodeContentPatch(w, r, &req) {
		return
	}
	var html string
	if len(req.HTML) == 0 || json.Unmarshal(req.HTML, &html) != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	if strings.TrimSpace(html) == "" {
		cfg.Server.Branding.Content.Footer = config.OperatorPageContentConfig{}
	} else {
		cfg.Server.Branding.Content.Footer = config.OperatorPageContentConfig{Format: "html", Body: html}
	}
	if err := config.SaveBrandingArea(cfg); err != nil {
		InternalErrorCause(w, r, "save footer content", err)
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.branding.content.footer")
	(AdminContentAPI{}).GetFooter(w, r)
}

func contentPage(cfg *config.AppConfig, name string) (interface{}, bool) {
	switch name {
	case "about":
		return operatorPageResponse(cfg.Server.Branding.Content.About), true
	case "privacy":
		return operatorPageResponse(cfg.Server.Branding.Content.Privacy), true
	case "terms":
		return operatorPageResponse(cfg.Server.Branding.Content.Terms), true
	case "help":
		return serverroute.AdminHelpPage{Content: cfg.Server.Pages.Help.Content, Format: "markdown", MCP: cfg.Server.Pages.Help.MCP}, true
	case "contact":
		return serverroute.AdminContactPage{
			Enabled: cfg.Server.Pages.Contact.Enabled, RecipientEmail: cfg.Server.Contact.General.Email,
			Captcha: cfg.Server.Pages.Contact.Captcha, SuccessMessage: cfg.Server.Pages.Contact.SuccessMessage,
		}, true
	default:
		return nil, false
	}
}

func operatorPageResponse(value config.OperatorPageContentConfig) serverroute.AdminOperatorPage {
	return serverroute.AdminOperatorPage{Format: value.Format, Body: value.Body}
}

func adminPagesResponse(cfg *config.AppConfig) serverroute.AdminPagesResponse {
	return serverroute.AdminPagesResponse{
		About:   operatorPageResponse(cfg.Server.Branding.Content.About),
		Privacy: operatorPageResponse(cfg.Server.Branding.Content.Privacy),
		Contact: serverroute.AdminContactPage{
			Enabled: cfg.Server.Pages.Contact.Enabled, RecipientEmail: cfg.Server.Contact.General.Email,
			Captcha: cfg.Server.Pages.Contact.Captcha, SuccessMessage: cfg.Server.Pages.Contact.SuccessMessage,
		},
		Help:  serverroute.AdminHelpPage{Content: cfg.Server.Pages.Help.Content, Format: "markdown", MCP: cfg.Server.Pages.Help.MCP},
		Terms: operatorPageResponse(cfg.Server.Branding.Content.Terms),
	}
}

func (AdminContentAPI) ListPages(w http.ResponseWriter, r *http.Request) {
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	RespondData(w, r, adminPagesResponse(cfg))
}

func (AdminContentAPI) GetPrivacy(w http.ResponseWriter, r *http.Request) {
	cfg := contentConfig(w, r)
	if cfg != nil {
		RespondData(w, r, cfg.Server.Privacy)
	}
}

func (AdminContentAPI) PatchPrivacy(w http.ResponseWriter, r *http.Request) {
	var body map[string]json.RawMessage
	if !decodeContentPatch(w, r, &body) {
		return
	}
	current := config.GetGlobalConfig()
	if current == nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	merged, err := json.Marshal(current.Server.Privacy)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(merged, &values) != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	if err := validatePrivacyPatchKeys(body, ""); err != nil {
		RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	mergePrivacyJSON(values, body)
	merged, err = json.Marshal(values)
	var updated config.PrivacyConfig
	if err != nil || json.Unmarshal(merged, &updated) != nil {
		RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	updated.Content = current.Server.Privacy.Content
	if err := validatePrivacyConfig(updated); err != nil {
		RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	cfg := *current
	cfg.Server.Privacy = updated
	if saveContentConfig(w, r, &cfg) {
		auditConfigUpdated(r, "server.privacy")
		RespondData(w, r, cfg.Server.Privacy)
	}
}

func mergePrivacyJSON(dst, patch map[string]json.RawMessage) {
	for key, raw := range patch {
		var incoming map[string]json.RawMessage
		var existing map[string]json.RawMessage
		if json.Unmarshal(raw, &incoming) == nil && json.Unmarshal(dst[key], &existing) == nil && existing != nil {
			mergePrivacyJSON(existing, incoming)
			if merged, err := json.Marshal(existing); err == nil {
				dst[key] = merged
				continue
			}
		}
		dst[key] = raw
	}
}

func validatePrivacyPatchKeys(values map[string]json.RawMessage, prefix string) error {
	allowed := map[string]map[string]bool{
		"":                     {"data": true, "retention": true, "consent": true, "cookies": true, "third_party": true},
		"data":                 {"sold": true, "stored_on_server": true, "sharing": true},
		"data.sharing":         {"condition": true, "when": true, "data": true},
		"retention":            {"period": true, "export_available": true, "deletion_available": true},
		"consent":              {"show_until_acknowledged": true, "message": true, "message_if_sold": true, "policy": true, "buttons": true, "show_preferences": true, "preferences_text": true},
		"consent.policy":       {"text": true, "url": true, "version": true},
		"consent.buttons":      {"decline": true, "accept": true},
		"cookies":              {"preferences": true, "analytics": true},
		"cookies.category":     {"enabled": true, "description": true, "description_suffix_not_sold": true, "description_suffix_sold": true},
		"third_party":          {"services": true},
		"third_party.services": {"name": true, "purpose": true, "data_sent": true, "policy_url": true},
	}
	for key, raw := range values {
		if !allowed[prefix][key] {
			return fmt.Errorf("unknown privacy setting %s", strings.Trim(strings.Join([]string{prefix, key}, "."), "."))
		}
		if strings.TrimSpace(string(raw)) == "null" {
			return fmt.Errorf("privacy setting %s cannot be null", strings.Trim(strings.Join([]string{prefix, key}, "."), "."))
		}
		child := key
		if prefix != "" {
			child = prefix + "." + key
		}
		if child == "cookies.preferences" || child == "cookies.analytics" {
			child = "cookies.category"
		}
		if child == "data.sharing" || child == "third_party.services" {
			var entries []map[string]json.RawMessage
			if err := json.Unmarshal(raw, &entries); err != nil || entries == nil {
				return fmt.Errorf("privacy setting %s must be an array", child)
			}
			for _, entry := range entries {
				if entry == nil {
					return fmt.Errorf("privacy setting %s entries must be objects", child)
				}
				if err := validatePrivacyPatchKeys(entry, child); err != nil {
					return err
				}
			}
		} else if nested := allowed[child]; nested != nil {
			var object map[string]json.RawMessage
			if err := json.Unmarshal(raw, &object); err != nil || object == nil {
				return fmt.Errorf("privacy setting %s must be an object", child)
			}
			if err := validatePrivacyPatchKeys(object, child); err != nil {
				return err
			}
		}
	}
	return nil
}

func privacyTextTooLong(value string, limit int) bool { return utf8.RuneCountInString(value) > limit }

func validatePrivacyConfig(p config.PrivacyConfig) error {
	bad := func(field string) error { return fmt.Errorf("invalid privacy setting %s", field) }
	if privacyTextTooLong(p.Consent.Message, 2000) {
		return bad("consent.message")
	}
	if privacyTextTooLong(p.Consent.MessageIfSold, 2000) {
		return bad("consent.message_if_sold")
	}
	if privacyTextTooLong(p.Retention.Period, 2000) {
		return bad("retention.period")
	}
	if privacyTextTooLong(p.Consent.Buttons.Accept, 40) || privacyTextTooLong(p.Consent.Buttons.Decline, 40) || privacyTextTooLong(p.Consent.PreferencesText, 40) {
		return bad("consent.buttons")
	}
	if privacyTextTooLong(p.Consent.Policy.Text, 80) {
		return bad("consent.policy.text")
	}
	if version := p.Consent.Policy.Version; version != "" && (len(version) < 1 || len(version) > 32 || strings.Trim(version, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-") != "") {
		return bad("consent.policy.version")
	}
	policyURL := p.Consent.Policy.URL
	if policyURL != "" {
		parsed, err := url.Parse(policyURL)
		if err != nil || (strings.HasPrefix(policyURL, "/") && strings.HasPrefix(policyURL, "//")) || (!strings.HasPrefix(policyURL, "/") && (parsed.Scheme != "https" || parsed.Host == "")) {
			return bad("consent.policy.url")
		}
	}
	for _, item := range []struct {
		name  string
		value config.PrivacyCookieCategory
	}{{"preferences", p.Cookies.Preferences}, {"analytics", p.Cookies.Analytics}} {
		if privacyTextTooLong(item.value.Description, 500) || privacyTextTooLong(item.value.DescriptionSuffixNotSold, 500) || privacyTextTooLong(item.value.DescriptionSuffixSold, 500) {
			return bad("cookies." + item.name + ".description")
		}
	}
	if len(p.Data.Sharing) > 20 {
		return bad("data.sharing")
	}
	for i, item := range p.Data.Sharing {
		if privacyTextTooLong(item.Condition, 500) || privacyTextTooLong(item.When, 500) || privacyTextTooLong(item.Data, 500) {
			return bad(fmt.Sprintf("data.sharing[%d]", i))
		}
	}
	if len(p.ThirdParty.Services) > 50 {
		return bad("third_party.services")
	}
	for i, item := range p.ThirdParty.Services {
		if privacyTextTooLong(item.Name, 200) || privacyTextTooLong(item.Purpose, 200) || privacyTextTooLong(item.Data, 200) {
			return bad(fmt.Sprintf("third_party.services[%d]", i))
		}
		if item.URL != "" {
			parsed, err := url.Parse(item.URL)
			if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
				return bad(fmt.Sprintf("third_party.services[%d].policy_url", i))
			}
		}
	}
	return nil
}

func (AdminContentAPI) GetPage(w http.ResponseWriter, r *http.Request) {
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	name := chi.URLParam(r, "name")
	value, ok := contentPage(cfg, name)
	if !ok {
		NotFound(w, r, "page not found")
		return
	}
	RespondData(w, r, serverroute.AdminPageResponse{Page: name, Content: value})
}

func (AdminContentAPI) PatchPage(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	cfg := contentConfig(w, r)
	if cfg == nil {
		return
	}
	switch name {
	case "about", "privacy", "terms":
		var patch serverroute.AdminOperatorPagePatch
		if !decodeContentPatch(w, r, &patch) {
			return
		}
		var body interface{}
		if len(patch.Body) == 0 || json.Unmarshal(patch.Body, &body) != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		page := config.OperatorPageContentConfig{Format: patch.Format, Body: body}
		page.Format = strings.ToLower(strings.TrimSpace(page.Format))
		if page.Format == "markdown" {
			page.Format = "md"
		}
		if page.Format == "text" {
			page.Format = "txt"
		}
		if page.Format != "html" && page.Format != "md" && page.Format != "txt" {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		if !validOperatorBody(page.Body) {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		switch name {
		case "about":
			cfg.Server.Branding.Content.About = page
		case "privacy":
			cfg.Server.Branding.Content.Privacy = page
		case "terms":
			cfg.Server.Branding.Content.Terms = page
		}
	case "help":
		var patch serverroute.AdminHelpPagePatch
		if !decodeContentPatch(w, r, &patch) {
			return
		}
		if patch.Content == nil && patch.MCP == nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
		if patch.Content != nil {
			cfg.Server.Pages.Help.Content = *patch.Content
		}
		if patch.MCP != nil {
			cfg.Server.Pages.Help.MCP = *patch.MCP
		}
		cfg.Server.Pages.Help.Format = "markdown"
	case "contact":
		var patch serverroute.AdminContactPagePatch
		if !decodeContentPatch(w, r, &patch) {
			return
		}
		if patch.Enabled != nil {
			cfg.Server.Pages.Contact.Enabled = *patch.Enabled
		}
		if patch.Captcha != nil {
			cfg.Server.Pages.Contact.Captcha = *patch.Captcha
		}
		if patch.SuccessMessage != nil {
			cfg.Server.Pages.Contact.SuccessMessage = *patch.SuccessMessage
		}
		if patch.RecipientEmail != nil {
			if *patch.RecipientEmail != "" {
				addr, err := mail.ParseAddress(*patch.RecipientEmail)
				if err != nil || addr.Address != *patch.RecipientEmail {
					RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
					return
				}
			}
			cfg.Server.Contact.General.Email = *patch.RecipientEmail
		}
	default:
		NotFound(w, r, "page not found")
		return
	}
	if !saveContentConfig(w, r, cfg) {
		return
	}
	resource := "server.pages." + name
	if name == "about" || name == "privacy" || name == "terms" {
		resource = "server.branding.content." + name
	}
	auditConfigUpdated(r, resource)
	(AdminContentAPI{}).GetPage(w, r)
}

func (AdminContentAPI) DeletePage(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "page")
	cfg := contentConfig(w, r)
	if cfg == nil {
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
		cfg.Server.Pages.Help.Body = nil
	default:
		NotFound(w, r, "page cannot be reset")
		return
	}
	if saveContentConfig(w, r, cfg) {
		resource := "server.pages." + name
		if name != "help" {
			resource = "server.branding.content." + name
		}
		auditConfigUpdated(r, resource)
		RespondSuccess(w, r, "page reset", serverroute.AdminPageDeleteResponse{Page: name})
	}
}

func (AdminContentAPI) PreviewPage(w http.ResponseWriter, r *http.Request) {
	page := chi.URLParam(r, "page")
	switch page {
	case "about", "privacy", "terms", "help":
	default:
		NotFound(w, r, "page preview is unavailable")
		return
	}
	var req serverroute.AdminPagePreviewRequest
	if !decodeContentPatch(w, r, &req) {
		return
	}
	if req.Body == "" {
		req.Body = req.Content
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format != "html" && format != "markdown" && format != "md" && format != "text" && format != "txt" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	if len(req.Body) > 256*1024 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	rendered := []byte(req.Body)
	if format == "markdown" || format == "md" {
		rendered = blackfriday.Run(rendered)
	}
	if format == "text" || format == "txt" {
		rendered = []byte("<pre>" + html.EscapeString(req.Body) + "</pre>")
	}
	safe := bluemonday.UGCPolicy().SanitizeBytes(rendered)
	RespondData(w, r, serverroute.AdminPagePreviewResponse{HTML: string(safe)})
}

func validOperatorBody(body interface{}) bool {
	switch value := body.(type) {
	case string:
		return len(value) <= 256*1024
	case map[string]interface{}:
		if len(value) == 0 {
			return false
		}
		for lang, text := range value {
			s, ok := text.(string)
			if !ok || strings.TrimSpace(lang) == "" || len(s) > 256*1024 {
				return false
			}
		}
		return true
	case map[string]string:
		if len(value) == 0 {
			return false
		}
		for lang, text := range value {
			if strings.TrimSpace(lang) == "" || len(text) > 256*1024 {
				return false
			}
		}
		return true
	default:
		return false
	}
}
