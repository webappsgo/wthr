package util

import (
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

// SafeRedirectPath returns candidate when it is a safe same-site, path-only
// redirect target, or the empty string when it must not be used as one.
// Rejects empty, non-rooted, protocol-relative ("//evil.com"), and
// backslash-based ("/\evil.com") targets, which browsers can interpret as
// scheme-qualified URLs and enable an open redirect. Shared by every
// form-submit redirect target in the codebase (theme toggle, preferences)
// so the guard is defined and maintained in exactly one place.
func SafeRedirectPath(candidate string) string {
	if candidate == "" ||
		!strings.HasPrefix(candidate, "/") ||
		strings.HasPrefix(candidate, "//") ||
		strings.HasPrefix(candidate, "/\\") {
		return ""
	}
	return candidate
}

// LanguageInfo holds metadata about a supported language for UI display.
// Defined here (in utils) to avoid import cycles with server/service.
type LanguageInfo struct {
	Code       string
	Name       string
	NativeName string
	Direction  string
}

// langInfoProvider is a local interface so template_helpers does not
// import server/service directly (which would create an import cycle).
type langInfoProvider interface {
	GetLanguageInfos() []LanguageInfo
}

// ServerContext holds server information for templates.
type ServerContext struct {
	Title       string
	Tagline     string
	Description string
	Version     string
	BuildDate   string
	Tor         map[string]interface{}
	I2P         map[string]interface{}
	// SEO fields per AI.md requirements
	Keywords      string
	Author        string
	OGImage       string
	TwitterHandle string
	Lang          string
	// Site verification per AI.md requirements
	VerifyGoogle    string
	VerifyBing      string
	VerifyYandex    string
	VerifyBaidu     string
	VerifyPinterest string
	VerifyFacebook  string
}

// i2pLinkProvider reports the published eepsite address and whether the I2P
// footer/help links should be shown at all.
// AI.md requirements: the link is rendered only when I2P is enabled, running, and
// an address has actually been published.
var i2pLinkProvider func() (string, bool)
var torAddressProvider func() (string, bool)
var overlayProviderMu sync.RWMutex

// SetI2PLinkProvider registers the resolver used to render the shared I2P links.
// Passing nil clears the provider, which hides every I2P link again.
func SetI2PLinkProvider(provider func() (string, bool)) {
	overlayProviderMu.Lock()
	defer overlayProviderMu.Unlock()
	i2pLinkProvider = provider
}

// SetTorAddressProvider registers the resolver used in operator branding content.
func SetTorAddressProvider(provider func() (string, bool)) {
	overlayProviderMu.Lock()
	defer overlayProviderMu.Unlock()
	torAddressProvider = provider
}

func ActiveTorAddress() string {
	overlayProviderMu.RLock()
	provider := torAddressProvider
	overlayProviderMu.RUnlock()
	if provider == nil {
		return ""
	}
	address, active := provider()
	if !active {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(address))
}

// TorTemplateInfo returns only the address fields that public HTML is allowed
// to render under the operator's explicit exposure setting.
func TorTemplateInfo(cfg *config.AppConfig) map[string]interface{} {
	enabled := cfg != nil && cfg.Server.Tor.Enabled
	expose := enabled && cfg.Server.Tor.Expose
	address := ActiveTorAddress()
	running := address != ""
	if !enabled || !expose || !running {
		address = ""
	}
	return map[string]interface{}{
		"Enabled": enabled, "Running": running, "Expose": expose, "OnionAddress": address,
	}
}

// I2PTemplateInfo returns runtime state and only publishes the eepsite address
// when the operator enabled public exposure.
func I2PTemplateInfo(cfg *config.AppConfig) map[string]interface{} {
	enabled := cfg != nil && (cfg.Server.I2P.Enabled || cfg.Server.Features.I2P)
	expose := enabled && cfg.Server.I2P.Expose
	base := i2pTemplateInfo()
	running, _ := base["Show"].(bool)
	address, _ := base["Address"].(string)
	if !enabled || !running || !expose {
		address = ""
	}
	return map[string]interface{}{
		"Enabled": enabled, "Running": running, "Expose": expose,
		"Show": enabled && running && address != "", "Address": address,
	}
}

// i2pTemplateInfo resolves the shared I2P template payload for every page.
func i2pTemplateInfo() map[string]interface{} {
	overlayProviderMu.RLock()
	provider := i2pLinkProvider
	overlayProviderMu.RUnlock()
	if provider == nil {
		return map[string]interface{}{"Show": false, "Address": ""}
	}
	address, show := provider()
	if address == "" {
		show = false
	}
	return map[string]interface{}{"Show": show, "Address": address}
}

func fallbackTheme(r *http.Request) (string, string) {
	theme := "dark"
	if cfg := config.GetGlobalConfig(); cfg != nil && validTemplateTheme(cfg.Web.UI.Theme) {
		theme = cfg.Web.UI.Theme
	}
	if cookie, err := r.Cookie("theme"); err == nil && validTemplateTheme(cookie.Value) {
		theme = cookie.Value
	}
	return theme, "theme-" + theme
}

func validTemplateTheme(theme string) bool {
	return theme == "dark" || theme == "light" || theme == "auto"
}

// TemplateData enriches template data with server context, user info, and i18n data.
func TemplateData(r *http.Request, data map[string]interface{}) map[string]interface{} {
	// Get server context from the request context (set by middleware)
	serverCtxInterface, exists := reqctx.GetValue(r.Context(), "server")

	var serverCtx interface{}
	if !exists {
		// Fallback to defaults
		theme, themeClass := fallbackTheme(r)
		serverCtx = map[string]interface{}{
			"Title":                "wthr",
			"Tagline":              "Global weather data, self-hosted",
			"Description":          "Unified weather platform: forecasts, alerts, earthquakes, hurricanes",
			"Version":              "unknown",
			"BuildDate":            "unknown",
			"Tor":                  map[string]interface{}{"Enabled": false, "Running": false, "Expose": false, "OnionAddress": ""},
			"I2P":                  map[string]interface{}{"Enabled": false, "Running": false, "Expose": false, "Address": ""},
			"Keywords":             "weather, forecast, alerts, earthquakes, hurricanes",
			"Author":               "webappsgo",
			"Lang":                 "en",
			"Theme":                theme,
			"ThemeClass":           themeClass,
			"ToastDuration":        "3",
			"ToastWarningDuration": "5",
			"ConsentRequired":      r.URL.Query().Get("consent_required") == "1",
		}
	} else {
		serverCtx = serverCtxInterface
	}

	// Get user context from the request context (set by auth middleware)
	userCtxInterface, userExists := reqctx.GetValue(r.Context(), "user")
	var userCtx interface{}
	if !userExists {
		// Fallback to empty user (guest)
		userCtx = map[string]string{
			"Email": "",
			"Role":  "guest",
		}
	} else {
		userCtx = userCtxInterface
	}

	// Get CSRF token from context (set by CSRF middleware)
	// Per AI.md requirements: "All forms include hidden CSRF token field"
	csrfToken, _ := reqctx.GetValue(r.Context(), "csrf_token")
	if csrfToken == nil {
		csrfToken = ""
	}

	// Build the OpenGraph URL through the shared resolver so the trusted proxy,
	// overlay network, configured base URL and request path stay consistent.
	currentURL := BuildURL(r, r.URL.Path)
	if cfg, _ := config.CurrentConfig(); cfg != nil && cfg.Server.SEO.Canonical != "" {
		currentURL = strings.TrimRight(cfg.Server.SEO.Canonical, "/") + OriginRelativePathForRequest(r, r.URL.Path)
	}

	// Compute the per-route robots directive per AI.md requirements "Robots Directive"
	// Only explicitly allow-listed public routes are indexable; everything else fails closed
	robots := RobotsMetaForPath(r.URL.Path)
	if cfg, _ := config.CurrentConfig(); cfg != nil && cfg.Server.SEO.Noindex {
		robots = "noindex,nofollow"
	}

	// Get configurable paths per AI.md requirements
	// Templates must use these instead of hardcoded "/server/administration/" or "/api/v1/server/administration/"
	cfg, _ := config.CurrentConfig()
	adminPath := "/server/administration"
	apiPath := "/api/v1"
	adminAPIPath := "/api/v1/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
		apiPath = cfg.GetAPIPath()
		adminAPIPath = cfg.GetAdminAPIPath()
	}

	// Get active language from i18n middleware (per AI.md requirements fallback chain)
	lang := "en"
	if l, ok := reqctx.GetValue(r.Context(), "lang"); ok {
		if s, ok := l.(string); ok && s != "" {
			lang = s
		}
	}

	// Get available languages for language selector UI (per AI.md requirements)
	var availableLangs []LanguageInfo
	if i18n, ok := reqctx.GetValue(r.Context(), "i18n"); ok {
		if svc, ok := i18n.(langInfoProvider); ok {
			availableLangs = svc.GetLanguageInfos()
		}
	}

	// Create enriched data
	brandingConfig := config.GetGlobalConfig()
	operatorVersion := "unknown"
	if value, ok := reqctx.GetValue(r.Context(), "operator_version"); ok {
		if text, ok := value.(string); ok && text != "" {
			operatorVersion = text
		}
	}
	buildDatetime := "unknown"
	if value, ok := reqctx.GetValue(r.Context(), "operator_build_datetime"); ok {
		if text, ok := value.(string); ok && text != "" {
			buildDatetime = text
		}
	}
	formatBuildDate := func(value string) string {
		if buildAt, err := time.Parse(time.RFC3339, value); err == nil {
			return FormatTimestamp(r, buildAt, "datetime-zone")
		}
		return value
	}
	formattedBuildDatetime := formatBuildDate(buildDatetime)
	cfg = config.GetGlobalConfig()
	torInfo := TorTemplateInfo(cfg)
	onionAddress, _ := torInfo["OnionAddress"].(string)
	i2pInfo := I2PTemplateInfo(cfg)
	i2pAddress, _ := i2pInfo["Address"].(string)
	if show, _ := i2pInfo["Show"].(bool); !show {
		i2pAddress = ""
	}
	operatorVariables := map[string]string{
		"project_version": operatorVersion,
		"build_datetime":  formattedBuildDatetime,
		"onion_address":   onionAddress,
		"i2p_address":     i2pAddress,
	}
	enriched := map[string]interface{}{
		"formatBuildDatetime": func(value ...string) string {
			if len(value) > 0 && value[0] != "" {
				return formatBuildDate(value[0])
			}
			return formattedBuildDatetime
		},
		"formatTimestamp": func(value interface{}, kind string) string {
			return FormatTimestampValue(r, value, kind)
		},
		"timestampRFC3339": func(value time.Time) string {
			return value.UTC().Format(time.RFC3339Nano)
		},
		"server":              serverCtx,
		"user":                userCtx,
		"csrf_token":          csrfToken,
		"current_url":         currentURL,
		"robots":              robots,
		"gpc_opt_out":         r.Header.Get("Sec-GPC") == "1",
		"admin_path":          adminPath,
		"api_path":            apiPath,
		"admin_api_path":      adminAPIPath,
		"lang":                lang,
		"available_languages": availableLangs,
		"i2p":                 i2pInfo,
		"tor":                 torInfo,
		"operator_header":     operatorHTML(brandingConfig, "header", lang, operatorVariables),
		"operator_about":      operatorHTML(brandingConfig, "about", lang, operatorVariables),
		"operator_privacy":    operatorHTML(brandingConfig, "privacy", lang, operatorVariables),
		"operator_footer":     operatorHTML(brandingConfig, "footer", lang, operatorVariables),
		"operator_terms":      operatorHTML(brandingConfig, "terms", lang, operatorVariables),
	}

	// Merge user-provided data
	for k, v := range data {
		enriched[k] = v
	}

	// Authentication chrome is derived only from the trusted middleware
	// context, after caller data is merged so page data cannot impersonate it.
	authMethod, _ := reqctx.GetValue(r.Context(), "auth_method")
	enriched["SignedInRegularUser"] = isRegularUserSession(userCtxInterface, userExists) && authMethod == "session"
	enriched["AdminSignedIn"] = false
	policy := config.CurrentPasswordPolicy()
	enriched["PasswordPolicy"] = map[string]interface{}{
		"security.password.min_length":        policy.MinLength,
		"security.password.require_uppercase": policy.RequireUppercase,
		"security.password.require_lowercase": policy.RequireLowercase,
		"security.password.require_number":    policy.RequireNumber,
		"security.password.require_special":   policy.RequireSpecial,
		"security.password.max_age_days":      policy.MaxAgeDays,
		"security.password.history_count":     policy.HistoryCount,
	}

	return enriched
}

func isRegularUserSession(value interface{}, exists bool) bool {
	if !exists || value == nil {
		return false
	}
	typeOf := reflect.TypeOf(value)
	if typeOf.Kind() == reflect.Pointer {
		typeOf = typeOf.Elem()
	}
	if typeOf.Name() != "User" || typeOf.PkgPath() != "github.com/webappsgo/wthr/src/server/model" {
		return false
	}
	valueOf := reflect.ValueOf(value)
	if valueOf.Kind() == reflect.Pointer {
		if valueOf.IsNil() {
			return false
		}
		valueOf = valueOf.Elem()
	}
	role := valueOf.FieldByName("Role")
	return role.IsValid() && role.Kind() == reflect.String && role.String() != "admin"
}
