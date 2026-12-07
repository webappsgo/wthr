package util

import (
	"net/http"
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
	// SEO fields per AI.md PART 16
	Keywords      string
	Author        string
	OGImage       string
	TwitterHandle string
	Lang          string
	// Site verification per AI.md PART 16
	VerifyGoogle    string
	VerifyBing      string
	VerifyYandex    string
	VerifyBaidu     string
	VerifyPinterest string
	VerifyFacebook  string
}

// i2pLinkProvider reports the published eepsite address and whether the I2P
// footer/help links should be shown at all.
// AI.md PART 32.2: the link is rendered only when I2P is enabled, running, and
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

// TemplateData enriches template data with server context, user info, and i18n data.
func TemplateData(r *http.Request, data map[string]interface{}) map[string]interface{} {
	// Get server context from the request context (set by middleware)
	serverCtxInterface, exists := reqctx.GetValue(r.Context(), "server")

	var serverCtx interface{}
	if !exists {
		// Fallback to defaults
		serverCtx = map[string]interface{}{
			"Title":                "wthr",
			"Tagline":              "Global weather data, self-hosted",
			"Description":          "Unified weather platform: forecasts, alerts, earthquakes, hurricanes",
			"Version":              "unknown",
			"Keywords":             "weather, forecast, alerts, earthquakes, hurricanes",
			"Author":               "webappsgo",
			"Lang":                 "en",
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
	// Per AI.md line 14803: "All forms include hidden CSRF token field"
	csrfToken, _ := reqctx.GetValue(r.Context(), "csrf_token")
	if csrfToken == nil {
		csrfToken = ""
	}
	adminImpersonation, _ := reqctx.GetValue(r.Context(), "admin_impersonation")

	// Build the OpenGraph URL through the shared resolver so the trusted proxy,
	// overlay network, configured base URL and request path stay consistent.
	currentURL := BuildURL(r, r.URL.Path)
	if cfg, _ := config.CurrentConfig(); cfg != nil && cfg.Server.SEO.Canonical != "" {
		currentURL = strings.TrimRight(cfg.Server.SEO.Canonical, "/") + OriginRelativePathForRequest(r, r.URL.Path)
	}

	// Compute the per-route robots directive per AI.md PART 16 "Robots Directive"
	// Only explicitly allow-listed public routes are indexable; everything else fails closed
	robots := RobotsMetaForPath(r.URL.Path)
	if cfg, _ := config.CurrentConfig(); cfg != nil && cfg.Server.SEO.Noindex {
		robots = "noindex,nofollow"
	}

	// Get configurable paths per AI.md PART 17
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

	// Get active language from i18n middleware (per AI.md PART 31 fallback chain)
	lang := "en"
	if l, ok := reqctx.GetValue(r.Context(), "lang"); ok {
		if s, ok := l.(string); ok && s != "" {
			lang = s
		}
	}

	// Get available languages for language selector UI (per AI.md PART 31)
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
	onionAddress := ""
	overlayProviderMu.RLock()
	torProvider := torAddressProvider
	overlayProviderMu.RUnlock()
	if torProvider != nil {
		if address, running := torProvider(); running {
			onionAddress = address
		}
	}
	i2pInfo := i2pTemplateInfo()
	i2pAddress, _ := i2pInfo["Address"].(string)
	if show, _ := i2pInfo["Show"].(bool); !show {
		i2pAddress = ""
	}
	operatorVariables := map[string]string{
		"project_version": operatorVersion,
		"build_datetime":  buildDatetime,
		"onion_address":   onionAddress,
		"i2p_address":     i2pAddress,
	}
	enriched := map[string]interface{}{
		"formatTimestamp": func(value time.Time, kind string) string {
			return FormatTimestamp(r, value, kind)
		},
		"timestampRFC3339": func(value time.Time) string {
			return value.UTC().Format(time.RFC3339Nano)
		},
		"server":              serverCtx,
		"user":                userCtx,
		"csrf_token":          csrfToken,
		"admin_impersonation": adminImpersonation == true,
		"current_url":         currentURL,
		"robots":              robots,
		"gpc_opt_out":         r.Header.Get("Sec-GPC") == "1",
		"admin_path":          adminPath,
		"api_path":            apiPath,
		"admin_api_path":      adminAPIPath,
		"lang":                lang,
		"available_languages": availableLangs,
		"i2p":                 i2pInfo,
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

	return enriched
}
