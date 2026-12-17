package handler

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// AdminWebHandler handles web settings administration
type AdminWebHandler struct {
	db                    *database.Store
	llmsHandler           http.Handler
	changePasswordHandler http.Handler
	pageRegistry          *serverroute.PageRegistry
}

func (h *AdminWebHandler) SetLLMSHandler(handler http.Handler) { h.llmsHandler = handler }
func (h *AdminWebHandler) SetPageRegistry(registry *serverroute.PageRegistry) {
	h.pageRegistry = registry
}
func (h *AdminWebHandler) SetChangePasswordHandler(handler http.Handler) {
	h.changePasswordHandler = handler
}

func (h *AdminWebHandler) GetWellKnown(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	RespondData(w, r, serverroute.AdminWebWellKnownResponse{Entries: h.WellKnownEntries()})
}

// WellKnownEntries reports the supported well-known resources and their current sources.
func (h *AdminWebHandler) WellKnownEntries() []serverroute.AdminWebWellKnownEntry {
	entries := []serverroute.AdminWebWellKnownEntry{
		wellKnownEntry("security.txt", "config-backed"),
		wellKnownEntry("llms.txt", "config-backed"),
		wellKnownEntry("change-password", "dynamic"),
	}
	if h.db != nil && service.NewPGPKeyManager(h.db, filepath.Join(paths.GetConfigDir(), "security")).Exists() {
		entries = append(entries, wellKnownEntry("pgp-key.asc", "config-backed"))
	}
	return entries
}

func (h *AdminWebHandler) securityContactProjection(r *http.Request, cfg *config.AppConfig) []string {
	contacts := make([]string, 0, 3)
	if cfg.Web.Security.ReportURL != "" {
		contacts = append(contacts, cfg.Web.Security.ReportURL)
	}
	if cfg.Server.Pages.Contact.Enabled && h.db != nil {
		if id, err := service.CurrentSecurityID(h.db); err == nil {
			contacts = append(contacts, util.BuildURL(r, "/server/contact?security_id="+url.QueryEscape(id)))
		}
	}
	if cfg.Server.Contact.Security.Email != "" {
		contacts = append(contacts, "mailto:"+cfg.Server.Contact.Security.Email)
	}
	return contacts
}

func wellKnownEntry(name, generatedSource string) serverroute.AdminWebWellKnownEntry {
	path := filepath.Join(paths.GetDataDir(), "web", ".well-known", name)
	if name == "security.txt" || name == "llms.txt" {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return serverroute.AdminWebWellKnownEntry{Name: name, Source: "data-dir override", Status: "present"}
		}
	}
	return serverroute.AdminWebWellKnownEntry{Name: name, Source: generatedSource, Status: "present"}
}

func (h *AdminWebHandler) applySecuritySettingsUpdate(w http.ResponseWriter, r *http.Request, req serverroute.AdminWebSecurityUpdateRequest) bool {
	if req.Contact == nil && req.Expires == nil && req.Keyservers == nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "security settings are required")
		return false
	}
	if req.Expires != nil {
		if _, err := time.Parse(time.RFC3339, *req.Expires); err != nil {
			ValidationFailed(w, r, "invalid expires", map[string]interface{}{"field": "expires"})
			return false
		}
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "configuration is unavailable")
		return false
	}
	updatedConfig := *cfg
	cfg = &updatedConfig
	if req.Keyservers != nil {
		hosts, valid := config.NormalizeKeyserverHosts(*req.Keyservers)
		if !valid {
			ValidationFailed(w, r, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "keyservers"})
			return false
		}
		cfg.Web.Security.Keyservers = hosts
	}
	if req.Expires != nil {
		cfg.Web.Security.Expires = *req.Expires
	}
	if req.Contact != nil {
		seen := map[string]bool{}
		reportURL, email := "", ""
		hasReportURL, hasEmail := false, false
		formURL := ""
		if h.db != nil && cfg.Server.Pages.Contact.Enabled {
			if id, e := service.CurrentSecurityID(h.db); e == nil {
				formURL = util.BuildURL(r, "/server/contact?security_id="+url.QueryEscape(id))
			}
		}
		for _, raw := range *req.Contact {
			entry := strings.TrimSpace(raw)
			if seen[entry] {
				ValidationFailed(w, r, "duplicate contact entry", map[string]interface{}{"field": "contact"})
				return false
			}
			seen[entry] = true
			switch {
			case strings.HasPrefix(entry, "mailto:"):
				hasEmail = true
				if email != "" {
					ValidationFailed(w, r, "duplicate email contact", map[string]interface{}{"field": "contact"})
					return false
				}
				email = strings.TrimPrefix(entry, "mailto:")
				if email != "" {
					addr, e := mail.ParseAddress(email)
					if e != nil || addr.Address != email {
						ValidationFailed(w, r, "invalid contact email", map[string]interface{}{"field": "contact"})
						return false
					}
				}
			case strings.HasPrefix(entry, "https://") && entry == formURL:
				continue
			case strings.HasPrefix(entry, "https://"):
				hasReportURL = true
				parsed, parseErr := url.Parse(entry)
				if parseErr != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" {
					ValidationFailed(w, r, "invalid report URL", map[string]interface{}{"field": "contact"})
					return false
				}
				if reportURL != "" {
					ValidationFailed(w, r, "duplicate report URL", map[string]interface{}{"field": "contact"})
					return false
				}
				reportURL = entry
			default:
				ValidationFailed(w, r, "invalid contact entry", map[string]interface{}{"field": "contact"})
				return false
			}
		}
		if hasReportURL || len(*req.Contact) == 0 {
			cfg.Web.Security.ReportURL = reportURL
		}
		if hasEmail || len(*req.Contact) == 0 {
			cfg.Server.Contact.Security.Email = email
		}
	}
	if err := config.SaveConfig(cfg); err != nil {
		InternalError(w, r, "well-known settings could not be saved")
		return false
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "web.security.report_url,web.security.keyservers,contact.security.email,web.security.expires")
	return true
}

func (h *AdminWebHandler) PreviewWellKnown(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "name")
	if name != "security.txt" && name != "llms.txt" && name != "change-password" && name != "pgp-key.asc" {
		NotFound(w, r, "well-known entry not found")
		return
	}
	path := filepath.Join(paths.GetDataDir(), "web", ".well-known", name)
	if name == "security.txt" || name == "llms.txt" {
		if info, err := os.Lstat(path); err == nil {
			if !info.Mode().IsRegular() {
				RespondError(w, r, http.StatusForbidden, "FORBIDDEN", "well-known override is not a regular file")
				return
			}
			file, openErr := os.Open(path)
			if openErr != nil {
				InternalError(w, r, "well-known override could not be read")
				return
			}
			defer func() { _ = file.Close() }()
			data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
			if readErr != nil {
				InternalError(w, r, "well-known override could not be read")
				return
			}
			respondWellKnownPreview(w, r, serverroute.AdminWebWellKnownPreviewResponse{Name: name, Body: string(data), Source: "data-dir override"})
			return
		} else if !os.IsNotExist(err) {
			InternalError(w, r, "well-known override could not be inspected")
			return
		}
	}
	if name == "security.txt" {
		recorder := httptest.NewRecorder()
		h.ServeSecurityTxt(recorder, r)
		if recorder.Code != http.StatusOK {
			InternalError(w, r, "security.txt preview could not be rendered")
			return
		}
		respondWellKnownPreview(w, r, serverroute.AdminWebWellKnownPreviewResponse{Name: name, Body: recorder.Body.String(), Source: "config-backed"})
		return
	}
	if name == "llms.txt" {
		if h.llmsHandler == nil {
			InternalError(w, r, "llms renderer is unavailable")
			return
		}
		recorder := httptest.NewRecorder()
		h.llmsHandler.ServeHTTP(recorder, r)
		respondWellKnownPreview(w, r, serverroute.AdminWebWellKnownPreviewResponse{Name: name, Body: recorder.Body.String(), Source: "config-backed"})
		return
	}
	if name == "pgp-key.asc" {
		recorder := httptest.NewRecorder()
		ServePGPKey().ServeHTTP(recorder, r)
		if recorder.Code != http.StatusOK {
			NotFound(w, r, "well-known entry is unavailable")
			return
		}
		RespondData(w, r, serverroute.AdminWebWellKnownPreviewResponse{Name: name, Body: recorder.Body.String(), Source: "config-backed"})
		return
	}
	if name == "change-password" {
		if h.changePasswordHandler == nil {
			InternalError(w, r, "change-password renderer is unavailable")
			return
		}
		recorder := httptest.NewRecorder()
		h.changePasswordHandler.ServeHTTP(recorder, r)
		RespondData(w, r, serverroute.AdminWebWellKnownPreviewResponse{Name: name, Status: recorder.Code, Location: recorder.Header().Get("Location"), Body: recorder.Body.String(), Source: "dynamic"})
		return
	}
	NotFound(w, r, "well-known entry is unavailable")
}

func respondWellKnownPreview(w http.ResponseWriter, r *http.Request, response serverroute.AdminWebWellKnownPreviewResponse) {
	if shouldRespondText(r) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, response.Body)
		return
	}
	RespondData(w, r, response)
}

// NewAdminWebHandler creates a new admin web handler
func NewAdminWebHandler(db *database.Store) *AdminWebHandler {
	return &AdminWebHandler{db: db}
}

// ShowWebSettings renders the web settings admin page
// GET /admin/server/web
func (h *AdminWebHandler) ShowWebSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	adminIDValue, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	adminID, ok := adminIDValue.(int)
	if !ok {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	adminModel := &models.AdminModel{Store: database.GetUsersStore()}
	admin, err := adminModel.GetByID(int64(adminID))
	if err != nil {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	securityContact := ""
	securityReportURL := ""
	securityExpires := ""
	robots := config.DefaultRobotsConfig()
	adminPath := config.DefaultAdminPath
	feed := config.FeedConfig{MaxItems: config.DefaultFeedMaxItems}
	if cfg != nil {
		securityContact = cfg.Server.Contact.Security.Email
		securityReportURL = cfg.Web.Security.ReportURL
		securityExpires = cfg.Web.Security.Expires
		robots = cfg.Web.Robots
		adminPath = cfg.GetAdminPath()
		feed = cfg.Server.SEO.Feed
	}
	webSettings := &models.SettingsModel{Store: database.GetServerStore()}

	// Get app URL for template variable replacement
	appURL := util.BuildURL(r, "")

	serverCtx, _ := middleware.GetServerContext(r.Context())
	apiPath := "/api/v1"
	if cfg != nil {
		apiPath = cfg.GetAPIPath()
	}

	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_web.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title":              Translate(r, "admin.web.title"),
		"RobotsAllow":        strings.Join(robots.Allow, "\n"),
		"RobotsDeny":         strings.Join(robots.Deny, "\n"),
		"RobotsPreview":      robots.RobotsTxt(adminPath, appURL),
		"FeedMaxItems":       feed.MaxItems,
		"FeedTitle":          feed.Title,
		"FeedMaxLimit":       config.MaxFeedMaxItems,
		"CORS":               currentCORSView(),
		"flash":              TakeFlash(w, r),
		"SecurityContact":    securityContact,
		"SecurityLanguages":  "",
		"SecurityPolicy":     securityReportURL,
		"SecurityEncryption": "",
		"SecurityExpires":    securityExpires,
		"AppURL":             appURL,
		"User":               admin,
		"server":             serverCtx,
		"MCPEnabled":         true,
		"RobotsEnabled":      webSettings.GetBool("web.robots_enabled", true),
		"SecurityEnabled":    webSettings.GetBool("web.security_enabled", true),
		"MCPEndpointURL":     util.BuildURL(r, apiPath+"/server/mcp"),
	}))
}

// ShowRobotsSettings renders the dedicated robots.txt settings page.
func (h *AdminWebHandler) ShowRobotsSettings(w http.ResponseWriter, r *http.Request) {
	robots := currentRobotsView(r)
	renderRobotsSettings(w, r, http.StatusOK, strings.Join(robots.Allow, "\n"), strings.Join(robots.Deny, "\n"), "")
}

func renderRobotsSettings(w http.ResponseWriter, r *http.Request, status int, allow, deny, formError string) {
	adminID := AdminID(r)
	if adminID == 0 {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	admin, err := (&models.AdminModel{Store: database.GetUsersStore()}).GetByID(int64(adminID))
	if err != nil {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	robots := currentRobotsView(r)
	serverCtx, _ := middleware.GetServerContext(r.Context())
	middleware.RenderHTML(w, r, status, "admin/admin_web_robots.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title":         Translate(r, "admin.web.robots_heading"),
		"RobotsAllow":   allow,
		"RobotsDeny":    deny,
		"RobotsPreview": robots.Preview,
		"User":          admin,
		"server":        serverCtx,
		"flash":         TakeFlash(w, r),
		"form_error":    formError,
	}))
}

// ShowSecuritySettings renders the generated security.txt settings page.
func (h *AdminWebHandler) ShowSecuritySettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	h.renderSecuritySettings(w, r, http.StatusOK, cfg.Server.Contact.Security.Email, cfg.Web.Security.ReportURL, cfg.Web.Security.Expires, strings.Join(cfg.Web.Security.Keyservers, "\n"), "")
}

func (h *AdminWebHandler) renderSecuritySettings(w http.ResponseWriter, r *http.Request, status int, email, reportURL, expires, keyservers, formError string) {
	adminID := AdminID(r)
	if adminID == 0 {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	admin, err := (&models.AdminModel{Store: database.GetUsersStore()}).GetByID(int64(adminID))
	if err != nil {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	preview, err := h.renderSecurityTxtPreview(r)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.internal_error"))
		return
	}
	serverCtx, _ := middleware.GetServerContext(r.Context())
	middleware.RenderHTML(w, r, status, "admin/admin_web_security.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title":              Translate(r, "admin.web.security_heading"),
		"SecurityExpires":    expires,
		"SecurityReportURL":  reportURL,
		"SecurityEmail":      email,
		"SecurityKeyservers": keyservers,
		"SecurityPreview":    preview,
		"User":               admin,
		"server":             serverCtx,
		"flash":              TakeFlash(w, r),
		"form_error":         formError,
	}))
}

// ShowWellKnownSettings renders read-only metadata and previews for supported entries.
func (h *AdminWebHandler) ShowWellKnownSettings(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID == 0 {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	admin, err := (&models.AdminModel{Store: database.GetUsersStore()}).GetByID(int64(adminID))
	if err != nil {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}
	wellKnownEntries := h.WellKnownEntries()
	entries := make([]map[string]string, 0, len(wellKnownEntries))
	for _, entry := range wellKnownEntries {
		previewRequest := r.Clone(r.Context())
		previewRequest.Header = r.Header.Clone()
		previewRequest.Header.Set("Accept", "text/plain")
		routeContext := chi.NewRouteContext()
		routeContext.URLParams.Add("name", entry.Name)
		previewRequest = previewRequest.WithContext(context.WithValue(previewRequest.Context(), chi.RouteCtxKey, routeContext))
		preview := httptest.NewRecorder()
		h.PreviewWellKnown(preview, previewRequest)
		body := ""
		if preview.Code == http.StatusOK {
			body = preview.Body.String()
		}
		tier := "feature-gated"
		if entry.Name == "security.txt" || entry.Name == "llms.txt" {
			tier = "required"
		}
		entries = append(entries, map[string]string{"name": entry.Name, "source": entry.Source, "status": entry.Status, "tier": tier, "preview": body})
	}
	serverCtx, _ := middleware.GetServerContext(r.Context())
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_web_well_known.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title":            Translate(r, "admin.web.title"),
		"WellKnownEntries": entries,
		"User":             admin,
		"server":           serverCtx,
	}))
}

// UpdateWebSettingsForm saves the web feature toggles from the no-JavaScript form.
func (h *AdminWebHandler) UpdateWebSettingsForm(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, "/web")
	if r.ParseForm() != nil {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("invalid web settings form"))
		return
	}
	settings := &models.SettingsModel{Store: database.GetServerStore()}
	formBool := func(key string) string {
		values := r.PostForm[key]
		if len(values) == 0 {
			return ""
		}
		return values[len(values)-1]
	}
	for _, update := range []struct{ key, value string }{
		{"web.robots_enabled", formBool("robots_txt")},
		{"web.security_enabled", formBool("security_txt")},
	} {
		if update.value != "true" && update.value != "false" {
			redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("invalid web setting"))
			return
		}
		if err := settings.SetSetting(update.key, update.value, "bool"); err != nil {
			redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
	}
	redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", nil)
}

// robotsView is the robots.txt configuration as the admin API returns it.
type robotsView = serverroute.AdminWebRobotsResponse

// currentRobotsView builds the robots view for the request, with the preview
// rendered exactly as /robots.txt serves it.
func currentRobotsView(r *http.Request) robotsView {
	robots := config.DefaultRobotsConfig()
	adminPath := config.DefaultAdminPath
	if cfg := config.GetGlobalConfig(); cfg != nil {
		robots = cfg.Web.Robots
		adminPath = cfg.GetAdminPath()
	}
	return robotsView{
		Allow:   robots.Allow,
		Deny:    robots.Deny,
		Preview: robots.RobotsTxt(adminPath, util.BuildURL(r, "")),
	}
}

// GetRobotsTxt returns the robots.txt allow and deny paths with a preview of the
// generated file.
// GET /api/{api_version}/server/{admin_path}/web/robots (and /web/robots/preview)
func (h *AdminWebHandler) GetRobotsTxt(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, currentRobotsView(r))
}

// PreviewRobotsTxt returns only the generated robots.txt body.
func (h *AdminWebHandler) PreviewRobotsTxt(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, serverroute.AdminWebRobotsPreviewResponse{Preview: currentRobotsView(r).Preview})
}

// splitRobotsLines splits a textarea value into one path per line.
func splitRobotsLines(value string) []string {
	return strings.FieldsFunc(value, func(c rune) bool { return c == '\n' || c == '\r' })
}

// UpdateRobotsTxt saves the robots.txt allow and deny paths. A browser form post
// (one path per line in each textarea, or `reset` to restore the defaults)
// redirects back to the page with a flash; a JSON body carries `allow` and
// `deny` arrays.
// POST /server/{admin_path}/web/robots, PATCH /api/{api_version}/server/{admin_path}/web/robots
func (h *AdminWebHandler) UpdateRobotsTxt(w http.ResponseWriter, r *http.Request) {
	var allow, deny []string
	reset := false
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			robots := currentRobotsView(r)
			renderRobotsSettings(w, r, http.StatusBadRequest, strings.Join(robots.Allow, "\n"), strings.Join(robots.Deny, "\n"), Translate(r, "errors.invalid_request"))
			return
		}
		reset = r.PostForm.Get("reset") != ""
		allow = splitRobotsLines(r.PostForm.Get("allow"))
		deny = splitRobotsLines(r.PostForm.Get("deny"))
	} else {
		var req serverroute.AdminWebRobotsUpdateRequest
		if !DecodeAndValidate(w, r, &req) {
			return
		}
		allow, deny = req.Allow, req.Deny
	}
	if reset {
		defaults := config.DefaultRobotsConfig()
		allow, deny = defaults.Allow, defaults.Deny
	}

	if config.GetGlobalConfig() == nil {
		if wantsFormSubmission(r) {
			robots := currentRobotsView(r)
			renderRobotsSettings(w, r, http.StatusInternalServerError, strings.Join(robots.Allow, "\n"), strings.Join(robots.Deny, "\n"), Translate(r, "errors.internal_error"))
		} else {
			InternalError(w, r, Translate(r, "errors.internal_error"))
		}
		return
	}

	errs := config.UpdateWebRobots(allow, deny)
	if wantsFormSubmission(r) {
		if len(errs) > 0 {
			if errs[0].Field == "web.robots" {
				renderRobotsSettings(w, r, http.StatusInternalServerError, strings.Join(allow, "\n"), strings.Join(deny, "\n"), Translate(r, "errors.internal_error"))
				return
			}
			renderRobotsSettings(w, r, http.StatusUnprocessableEntity, strings.Join(allow, "\n"), strings.Join(deny, "\n"), Translate(r, "errors.validation_failed"))
			return
		}
		redirectAdminForm(w, r, adminPagePath(r, "/web/robots"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	if len(errs) > 0 {
		if errs[0].Field == "web.robots" {
			InternalError(w, r, Translate(r, "errors.internal_error"))
			return
		}
		ValidationFailed(w, r, Translate(r, "errors.validation_failed"), map[string]interface{}{
			"field":  errs[0].Field,
			"errors": errs,
		})
		return
	}
	RespondSuccessData(w, r, serverroute.AdminWebRobotsUpdateData{
		Message: Translate(r, "admin.web.robots_updated_message"),
		Robots:  currentRobotsView(r),
	})
}

// corsView is the web.cors setting as the admin API returns it, with the response
// headers a browser from the first listed origin (or any origin for *) would receive.
type corsView = serverroute.AdminWebCORSResponse

// currentCORSView builds the CORS view of the live configuration.
func currentCORSView() corsView {
	setting := config.DefaultCORSSetting
	if cfg := config.GetGlobalConfig(); cfg != nil {
		setting = cfg.Web.CORS
	}
	trimmed := strings.TrimSpace(setting)
	view := corsView{CORS: trimmed, AllowAll: trimmed == config.DefaultCORSSetting}
	if !view.AllowAll {
		view.Origins = trimmed
	}

	sampleOrigin := "https://example.com"
	if first := strings.TrimSpace(strings.Split(trimmed, ",")[0]); first != "" && !view.AllowAll {
		sampleOrigin = first
	}
	headers := middleware.CORSHeaderPreview(trimmed, sampleOrigin)
	view.Preview = serverroute.AdminWebCORSPreview{
		AllowOrigin: headers.Get("Access-Control-Allow-Origin"), AllowMethods: headers.Get("Access-Control-Allow-Methods"),
		AllowHeaders: headers.Get("Access-Control-Allow-Headers"), AllowCredentials: headers.Get("Access-Control-Allow-Credentials"),
		MaxAge: headers.Get("Access-Control-Max-Age"), Vary: headers.Get("Vary"),
	}
	return view
}

// corsSettingFromInput turns the admin input into a web.cors value: allow all gives *,
// otherwise the comma-separated origins, and an empty list turns CORS off.
func corsSettingFromInput(allowAll bool, origins string) string {
	if allowAll {
		return config.DefaultCORSSetting
	}
	parts := strings.FieldsFunc(origins, func(c rune) bool { return c == ',' || c == '\n' || c == '\r' })
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			cleaned = append(cleaned, part)
		}
	}
	return strings.Join(cleaned, ",")
}

// GetCORSSettings returns web.cors with a preview of the headers it produces.
// GET /api/{api_version}/server/{admin_path}/web/cors
func (h *AdminWebHandler) GetCORSSettings(w http.ResponseWriter, r *http.Request) {
	RespondData(w, r, currentCORSView())
}

// UpdateCORSSettings saves web.cors. A browser form post carries `allow_all` and
// `origins` (comma or one per line) and redirects back with a flash; a JSON body
// carries the same two fields. The change applies to the next request.
// POST /server/{admin_path}/web/cors, PATCH /api/{api_version}/server/{admin_path}/web/cors
func (h *AdminWebHandler) UpdateCORSSettings(w http.ResponseWriter, r *http.Request) {
	var allowAll bool
	var origins string
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
			return
		}
		allowAll = r.PostForm.Get("allow_all") != ""
		origins = r.PostForm.Get("origins")
	} else {
		var req serverroute.AdminWebCORSUpdateRequest
		if !DecodeAndValidate(w, r, &req) {
			return
		}
		allowAll, origins = req.AllowAll, req.Origins
	}

	errs := config.UpdateWebCORS(corsSettingFromInput(allowAll, origins))
	if wantsFormSubmission(r) {
		if len(errs) > 0 {
			SetFlash(w, r, "error", "flash.cors_invalid")
			http.Redirect(w, r, adminPagePath(r, "/web"), http.StatusSeeOther)
			return
		}
		SetFlash(w, r, "success", "flash.settings_saved")
		http.Redirect(w, r, adminPagePath(r, "/web"), http.StatusSeeOther)
		return
	}
	if len(errs) > 0 {
		details := make(map[string]string, len(errs))
		for _, e := range errs {
			details[e.Field] = Translate(r, e.Message)
		}
		ValidationFailed(w, r, Translate(r, "errors.validation_failed"), map[string]interface{}{"fields": details})
		return
	}
	RespondSuccessData(w, r, serverroute.AdminWebCORSUpdateData{Message: Translate(r, "admin.web.cors_updated_message"), CORS: currentCORSView()})
}

// UpdateFeedSettings saves the syndication feed limits (server.seo.feed.*).
// POST /server/{admin_path}/web/feeds, PATCH /api/{api_version}/server/{admin_path}/web/feeds
func (h *AdminWebHandler) UpdateFeedSettings(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminWebFeedSettingsRequest
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/web"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		maxItems, err := strconv.Atoi(r.PostForm.Get("max_items"))
		req.MaxItems, req.Title = maxItems, r.PostForm.Get("title")
		if err != nil || maxItems < 1 || maxItems > config.MaxFeedMaxItems || len(req.Title) > 140 {
			redirectAdminForm(w, r, adminPagePath(r, "/web"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("invalid feed settings"))
			return
		}
	} else if !DecodeAndValidate(w, r, &req) {
		return
	}

	cfg := config.GetGlobalConfig()
	var saveErr error
	if cfg == nil {
		saveErr = fmt.Errorf("global config not initialized")
	} else {
		cfg.Server.SEO.Feed = config.FeedConfig{MaxItems: req.MaxItems, Title: strings.TrimSpace(req.Title)}
		config.ValidateBrandingConfig(cfg)
		saveErr = config.SaveBrandingArea(cfg)
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/web"), "flash.settings_saved", "flash.settings_save_failed", saveErr)
		return
	}
	if saveErr != nil {
		InternalError(w, r, Translate(r, "errors.admin.web.feed_update_failed"))
		return
	}
	RespondSuccess(w, r, Translate(r, "admin.web.feed_updated_message"), serverroute.AdminWebFeedSettingsResponse{
		MaxItems: req.MaxItems,
		Title:    strings.TrimSpace(req.Title),
	})
}

// GetSecurityTxt retrieves security.txt content
// GET /{api_version}/admin/server/web/security
func (h *AdminWebHandler) GetSecurityTxt(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	preview, err := h.renderSecurityTxtPreview(r)
	if err != nil {
		InternalError(w, r, "security.txt preview could not be rendered")
		return
	}
	RespondData(w, r, serverroute.AdminWebSecurityResponse{
		Contact: h.securityContactProjection(r, cfg), Expires: securityTxtExpires(preview, cfg.Web.Security.Expires),
		Keyservers: append([]string(nil), cfg.Web.Security.Keyservers...), Preview: preview,
	})
}

// PreviewSecurityTxt returns the exact generated or operator-overridden security.txt body.
func (h *AdminWebHandler) PreviewSecurityTxt(w http.ResponseWriter, r *http.Request) {
	preview, err := h.renderSecurityTxtPreview(r)
	if err != nil {
		InternalError(w, r, "security.txt preview could not be rendered")
		return
	}
	RespondData(w, r, serverroute.AdminWebSecurityPreviewResponse{Preview: preview})
}

func (h *AdminWebHandler) renderSecurityTxtPreview(r *http.Request) (string, error) {
	recorder := httptest.NewRecorder()
	h.ServeSecurityTxt(recorder, r)
	if recorder.Code != http.StatusOK {
		return "", fmt.Errorf("security.txt preview returned HTTP %d", recorder.Code)
	}
	return recorder.Body.String(), nil
}

func securityTxtExpires(preview, configured string) string {
	for _, line := range strings.Split(preview, "\n") {
		if value, ok := strings.CutPrefix(line, "Expires: "); ok {
			return strings.TrimSpace(value)
		}
	}
	return configured
}

// UpdateSecurityTxt updates security.txt content
// PATCH /{api_version}/admin/server/web/security
func (h *AdminWebHandler) UpdateSecurityTxt(w http.ResponseWriter, r *http.Request) {
	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			cfg := config.GetGlobalConfig()
			if cfg != nil {
				h.renderSecuritySettings(w, r, http.StatusBadRequest, cfg.Server.Contact.Security.Email, cfg.Web.Security.ReportURL, cfg.Web.Security.Expires, strings.Join(cfg.Web.Security.Keyservers, "\n"), Translate(r, "errors.invalid_request"))
			} else {
				InternalError(w, r, Translate(r, "errors.internal_error"))
			}
			return
		}
		email := strings.TrimSpace(r.PostForm.Get("security_email"))
		reportURL := strings.TrimSpace(r.PostForm.Get("report_url"))
		expiresInput := strings.TrimSpace(r.PostForm.Get("expires"))
		keyserversText := r.PostForm.Get("keyservers")
		if len(email) > 500 || len(reportURL) > 2048 || strings.ContainsAny(email+reportURL, "\r\n") {
			h.renderSecuritySettings(w, r, http.StatusUnprocessableEntity, email, reportURL, expiresInput, keyserversText, Translate(r, "errors.validation_failed"))
			return
		}
		parsedExpiry, err := time.Parse("2006-01-02", expiresInput)
		if err != nil {
			h.renderSecuritySettings(w, r, http.StatusUnprocessableEntity, email, reportURL, expiresInput, keyserversText, Translate(r, "errors.validation_failed"))
			return
		}
		expires := parsedExpiry.UTC().Format(time.RFC3339)
		contacts := make([]string, 0, 3)
		if reportURL != "" {
			contacts = append(contacts, reportURL)
		}
		if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Pages.Contact.Enabled && h.db != nil {
			if id, err := service.CurrentSecurityID(h.db); err == nil {
				contacts = append(contacts, util.BuildURL(r, "/server/contact?security_id="+url.QueryEscape(id)))
			}
		}
		if email == "" {
			contacts = append(contacts, "mailto:")
		} else {
			contacts = append(contacts, "mailto:"+email)
		}
		keyservers := splitRobotsLines(keyserversText)
		request := serverroute.AdminWebSecurityUpdateRequest{Contact: &contacts, Expires: &expires, Keyservers: &keyservers}
		result := httptest.NewRecorder()
		if !h.applySecuritySettingsUpdate(result, r, request) {
			status := result.Code
			if status < http.StatusBadRequest {
				status = http.StatusUnprocessableEntity
			}
			message := Translate(r, "errors.validation_failed")
			if status >= http.StatusInternalServerError {
				message = Translate(r, "errors.internal_error")
			}
			h.renderSecuritySettings(w, r, status, email, reportURL, expiresInput, keyserversText, message)
			return
		}
		redirectAdminForm(w, r, adminPagePath(r, "/web/security"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	var req serverroute.AdminWebSecurityUpdateRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}
	if !h.applySecuritySettingsUpdate(w, r, req) {
		return
	}
	cfg := config.GetGlobalConfig()
	preview, err := h.renderSecurityTxtPreview(r)
	if err != nil || cfg == nil {
		InternalError(w, r, "security.txt preview could not be rendered")
		return
	}
	RespondData(w, r, serverroute.AdminWebSecurityUpdateResponse{
		OK: true, Message: Translate(r, "admin.web.security_updated_message"),
		Contact: h.securityContactProjection(r, cfg), Expires: securityTxtExpires(preview, cfg.Web.Security.Expires),
		Keyservers: append([]string(nil), cfg.Web.Security.Keyservers...), Preview: preview,
	})
}

// ServeRobotsTxt serves robots.txt generated from web.robots.allow and
// web.robots.deny, with the absolute sitemap URL for the host the client used.
// GET /robots.txt
func (h *AdminWebHandler) ServeRobotsTxt(w http.ResponseWriter, r *http.Request) {
	view := currentRobotsView(r)

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := fmt.Fprint(w, view.Preview); err != nil {
		return
	}
}

// ServeSecurityTxt serves security.txt file
// GET /.well-known/security.txt
func (h *AdminWebHandler) ServeSecurityTxt(w http.ResponseWriter, r *http.Request) {
	securityTxt := ""
	hasOverride := false
	path := filepath.Join(paths.GetDataDir(), "web", ".well-known", "security.txt")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			InternalError(w, r, "security.txt override is not a regular file")
			return
		}
		file, openErr := os.Open(path)
		if openErr != nil {
			InternalError(w, r, "security.txt override could not be read")
			return
		}
		data, readErr := io.ReadAll(io.LimitReader(file, 1<<20))
		_ = file.Close()
		if readErr != nil {
			InternalError(w, r, "security.txt override could not be read")
			return
		}
		securityTxt, hasOverride = string(data), true
	} else if !os.IsNotExist(err) {
		InternalError(w, r, "security.txt override could not be inspected")
		return
	}
	if !hasOverride {
		securityTxt = service.NewSecurityTxtService(&models.SettingsModel{Store: database.GetServerStore()}).Generate(util.BuildURL(r, ""))
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	// Cache for 24 hours
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, securityTxt); err != nil {
		return
	}
}

// ServeFavicon serves the favicon.ico
// GET /favicon.ico
// Per AI.md requirements: Embedded default, customizable via admin panel
func (h *AdminWebHandler) ServeFavicon(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()

	// Check if custom favicon is configured
	if cfg != nil && cfg.Web.FaviconURL != "" {
		// Redirect to custom favicon URL
		http.Redirect(w, r, cfg.Web.FaviconURL, http.StatusFound)
		return
	}

	// Serve embedded default favicon (16x16 weather icon)
	// Base64 encoded minimal ICO file - simple cloud/sun icon
	faviconB64 := "AAABAAEAEBAAAAEAIABoBAAAFgAAACgAAAAQAAAAIAAAAAEAIAAAAAAAAAQAABILAAASCwAAAAAAAAAAAAD///8A////AP///wD///8A////AP///wCRub7/kbm+/5G5vv+Rub7/////AP///wD///8A////AP///wD///8A////AP///wD///8A////AP///wCRub7/tbKe/7Wynv+1sp7/kbm+/////wD///8A////AP///wD///8A////AP///wD///8A////AP///wCRub7/tbKe/7Wynv+1sp7/tbKe/5G5vv////8A////AP///wD///8A////AP///wD///8A////AP///wCRub7/tbKe/8a7n//Gu5//xruf/7Wynv+Rub7/////AP///wD///8A////AP///wD///8A////AP///wCRub7/tbKe/7Wynv+1sp7/tbKe/7Wynv+1sp7/kbm+/////wD///8A////AP///wD///8A////AP///wCRub7/kbm+/5G5vv+Rub7/kbm+/5G5vv+Rub7/kbm+/////wD///8A////AP///wD///8A////AP///wD///8A////AP///wD///8A////AP///wD///8A////AP///wD///8A////AP///wD///8A////AP///wD//wAA/D8AAP4/AAD/fwAA/38AAP9/AAD/fwAA/38AAP9/AAD/fwAA/38AAP9/AAD/fwAA/38AAP9/AAD//wAA"

	faviconData, err := base64.StdEncoding.DecodeString(faviconB64)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "image/x-icon")
	// Cache for 7 days
	w.Header().Set("Cache-Control", "public, max-age=604800")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(faviconData)
}
