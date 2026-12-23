package config

import (
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/privilege"
)

// validateConfig checks every loaded config value and replaces invalid ones
// with their defaults per AI.md requirements ("Config Validation Rule"): warn, do
// not error - the server must always start with sane defaults. It reports
// whether the listen port was replaced, which the caller must persist so the
// generated port survives the next restart.
func validateConfig(cfg *AppConfig) bool {
	validateUserRegistration(cfg)
	portReplaced := validateServerIdentity(cfg)
	validateServerPublicOrigin(cfg)
	validateServerPasswordPolicy(cfg)
	validateServerAdminMFA(cfg)
	validateServerIPBlock(cfg)
	validateServerLimits(cfg)
	validateServerSession(cfg)
	validateServerTrustedProxies(cfg)
	validateServerRateLimit(cfg)
	validateServerNotificationWebUI(cfg)
	validateServerScheduler(cfg)
	validateWebSecurity(cfg)
	validateWebReports(cfg)
	validateServerI18n(cfg)
	validateServerPages(cfg)
	validateServerTracking(cfg)
	validateServerCache(cfg)
	validateServerDatabase(cfg)
	validateServerCluster(cfg)
	validateMaintenanceSelfHealing(cfg)
	validateServerUpdate(cfg)
	validateServerBranding(cfg)
	validateServerSEO(cfg)
	validateServerLogs(cfg)
	validateWebRobots(cfg)
	return portReplaced
}

func validateServerTrustedProxies(cfg *AppConfig) {
	valid := make([]string, 0, len(cfg.Server.TrustedProxies.Additional))
	invalid := false
	for _, entry := range cfg.Server.TrustedProxies.Additional {
		entry = strings.TrimSpace(entry)
		if address, err := netip.ParseAddr(entry); err == nil {
			valid = append(valid, address.Unmap().String())
			continue
		}
		prefix, err := netip.ParsePrefix(entry)
		if err != nil || prefix != prefix.Masked() {
			invalid = true
			continue
		}
		valid = append(valid, prefix.String())
	}
	if invalid {
		warnConfig("invalid proxy.trusted entry; ignoring invalid entries")
	}
	cfg.Server.TrustedProxies.Additional = valid
}

func validateServerAdminMFA(cfg *AppConfig) {
	allowed := map[string]bool{"totp": true, "passkeys": true}
	methods := cfg.Server.Security.MFA.Methods
	seen := make(map[string]bool, len(methods))
	valid := len(methods) > 0
	for _, method := range methods {
		if !allowed[method] || seen[method] {
			valid = false
			break
		}
		seen[method] = true
	}
	if !valid {
		defaults := DefaultAdminMFAConfig()
		warnConfig("invalid security.mfa.methods, using default TOTP method")
		cfg.Server.Security.MFA.Methods = defaults.Methods
	}
}

func validateMaintenanceSelfHealing(cfg *AppConfig) {
	interval := strings.TrimSpace(cfg.Server.Maintenance.SelfHealing.RetryInterval)
	if interval == "" {
		cfg.Server.Maintenance.SelfHealing.RetryInterval = "30s"
	} else if duration, err := ParseDuration(interval); err != nil || duration <= 0 {
		warnConfig("invalid maintenance.self_healing.retry_interval, using default 30s")
		cfg.Server.Maintenance.SelfHealing.RetryInterval = "30s"
	}
	if cfg.Server.Maintenance.SelfHealing.MaxAttempts < 0 {
		warnConfig("invalid maintenance.self_healing.max_attempts, using default 0")
		cfg.Server.Maintenance.SelfHealing.MaxAttempts = 0
	}
}

func validateServerIPBlock(cfg *AppConfig) {
	days := cfg.Server.Security.IPBlock.HistoryRetentionDays
	if days < 1 || days > 3650 {
		defaults := DefaultIPBlockConfig()
		warnConfig("invalid security.ip_block.history_retention_days %d, using default %d", days, defaults.HistoryRetentionDays)
		cfg.Server.Security.IPBlock = defaults
	}
}

func validateServerCluster(cfg *AppConfig) {
	value := strings.TrimSpace(cfg.Server.Cluster.PruneAfter)
	if value == "" {
		cfg.Server.Cluster.PruneAfter = "1h"
		return
	}
	if _, ok := parseClusterPruneAfter(value); !ok {
		warnConfig("invalid cluster.prune_after %q, using 1h", value)
		cfg.Server.Cluster.PruneAfter = "1h"
	}
}

func validateServerPublicOrigin(cfg *AppConfig) {
	origin := strings.TrimSpace(cfg.Server.PublicOrigin)
	if origin != "" && !IsValidPublicOrigin(origin, cfg) {
		warnConfig("invalid server.public_origin %q, treating it as unset", origin)
		cfg.Server.PublicOrigin = ""
		return
	}
	cfg.Server.PublicOrigin = origin
}

func validateUserRegistration(cfg *AppConfig) {
	value := strings.TrimSpace(cfg.Users.Registration.InviteExpiration)
	if value == "" {
		cfg.Users.Registration.InviteExpiration = "7d"
	} else if _, ok := parseUserInviteExpiration(value); !ok {
		warnConfig("invalid user.registration.invite_expiration %q, using 7d", value)
		cfg.Users.Registration.InviteExpiration = "7d"
	} else {
		cfg.Users.Registration.InviteExpiration = value
	}
	emailTTL := strings.TrimSpace(cfg.Users.Registration.EmailVerifyTTL)
	if emailTTL == "" {
		cfg.Users.Registration.EmailVerifyTTL = DefaultEmailVerifyTTL
	} else if ttl, err := time.ParseDuration(emailTTL); err != nil || ttl < time.Hour || ttl > 7*24*time.Hour {
		warnConfig("invalid user.registration.email_verify_ttl %q, using %s", emailTTL, DefaultEmailVerifyTTL)
		cfg.Users.Registration.EmailVerifyTTL = DefaultEmailVerifyTTL
	} else {
		cfg.Users.Registration.EmailVerifyTTL = emailTTL
	}
	passwordResetTTL := strings.TrimSpace(cfg.Users.PasswordResetTTL)
	if passwordResetTTL == "" {
		cfg.Users.PasswordResetTTL = "1h"
	} else if ttl, err := time.ParseDuration(passwordResetTTL); err != nil || ttl <= 0 {
		warnConfig("invalid user.password_reset_ttl %q, using 1h", passwordResetTTL)
		cfg.Users.PasswordResetTTL = "1h"
	} else {
		cfg.Users.PasswordResetTTL = passwordResetTTL
	}
}

func validateServerNotificationWebUI(cfg *AppConfig) {
	webui := &cfg.Server.Notifications.WebUI
	defaults := DefaultNotificationWebUIConfig()
	if webui.Duration < 0 || webui.Duration > 60 {
		warnConfig("invalid server.notifications.webui.duration %d, using default %d", webui.Duration, defaults.Duration)
		webui.Duration = defaults.Duration
	}
	if webui.WarningDuration < 0 || webui.WarningDuration > 60 {
		warnConfig("invalid server.notifications.webui.warning_duration %d, using default %d", webui.WarningDuration, defaults.WarningDuration)
		webui.WarningDuration = defaults.WarningDuration
	}
}

func validateServerLogs(cfg *AppConfig) {
	audit := &cfg.Server.Logs.Audit
	defaults := DefaultLogsConfig().Audit
	if audit.Filename == "" || filepath.Base(audit.Filename) != audit.Filename || audit.Filename == "." || audit.Filename == ".." {
		warnConfig("invalid server.logs.audit.filename, using %s", defaults.Filename)
		audit.Filename = defaults.Filename
	}
	audit.Group = strings.TrimSpace(audit.Group)
	if audit.Group != "" && !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,31}$`).MatchString(audit.Group) {
		warnConfig("invalid server.logs.audit.group, treating it as unset")
		audit.Group = ""
	}
	if audit.Group != "" && !privilege.StartedAsRoot() {
		warnConfig("server.logs.audit.group is ignored outside system mode")
		audit.Group = ""
	} else if audit.Group != "" {
		if _, err := user.LookupGroup(audit.Group); err != nil {
			warnConfig("unknown server.logs.audit.group, treating it as unset")
			audit.Group = ""
		}
	}
	if audit.Format != "json" {
		if audit.Format != "" {
			warnConfig("invalid server.logs.audit.format %q, using json", audit.Format)
		}
		audit.Format = defaults.Format
	}
	if audit.Rotate == "" {
		audit.Rotate = defaults.Rotate
	}
	if !validAuditRetention(audit.Keep) {
		warnConfig("invalid server.logs.audit.keep %q, using %s", audit.Keep, defaults.Keep)
		audit.Keep = defaults.Keep
	}
}

func validAuditRetention(keep string) bool {
	if keep == "none" || keep == "forever" {
		return true
	}
	if keep == "" {
		return false
	}
	unit := keep[len(keep)-1]
	number := keep
	if unit < '0' || unit > '9' {
		number = keep[:len(keep)-1]
		if unit != 'd' && unit != 'w' && unit != 'm' {
			return false
		}
	}
	count, err := strconv.Atoi(number)
	return err == nil && count >= 0
}

// validateServerSEO bounds the sitemap and feed limits (AI.md requirements): an
// out-of-range value is replaced by its default.
func validateServerSEO(cfg *AppConfig) {
	seo := &cfg.Server.SEO
	if utf8StringLength(seo.TitleSeparator) > 8 {
		warnConfig("invalid seo.title_separator (max 8 characters), using default")
		seo.TitleSeparator = " - "
	}
	if seo.Canonical != "" && !validCanonicalBase(seo.Canonical) {
		warnConfig("invalid seo.canonical %q, using default", seo.Canonical)
		seo.Canonical = ""
	}
	seo.MetaTags = validateExtraMetaTags(seo.MetaTags)
	seo.Verification = validateVerification(seo.Verification)
	if seo.OpenGraph.Type == "" {
		seo.OpenGraph.Type = "website"
	}
	if seo.Twitter.Card != "summary" && seo.Twitter.Card != "summary_large_image" {
		if seo.Twitter.Card != "" {
			warnConfig("invalid seo.twitter.card %q, using default summary_large_image", seo.Twitter.Card)
		}
		seo.Twitter.Card = "summary_large_image"
	}
	if seo.TwitterHandle != "" && !validSocialHandle(seo.TwitterHandle) {
		warnConfig("invalid seo.twitter_handle %q, using default", seo.TwitterHandle)
		seo.TwitterHandle = ""
	}
	if seo.Twitter.Creator != "" && !validSocialHandle(seo.Twitter.Creator) {
		warnConfig("invalid seo.twitter.creator %q, using default", seo.Twitter.Creator)
		seo.Twitter.Creator = ""
	}
	seo.Author = strings.TrimSpace(seo.Author)
	if seo.Sitemap.MaxURLs < 1 || seo.Sitemap.MaxURLs > DefaultSitemapMaxURLs {
		if seo.Sitemap.MaxURLs != 0 {
			warnConfig("invalid seo.sitemap.max_urls %d, using default %d", seo.Sitemap.MaxURLs, DefaultSitemapMaxURLs)
		}
		seo.Sitemap.MaxURLs = DefaultSitemapMaxURLs
	}
	if seo.Feed.MaxItems < 1 || seo.Feed.MaxItems > MaxFeedMaxItems {
		if seo.Feed.MaxItems != 0 {
			warnConfig("invalid seo.feed.max_items %d, using default %d", seo.Feed.MaxItems, DefaultFeedMaxItems)
		}
		seo.Feed.MaxItems = DefaultFeedMaxItems
	}
	seo.Feed.Title = strings.TrimSpace(seo.Feed.Title)
}

var (
	seoMetaNamePattern      = regexp.MustCompile(`^[a-z0-9:_.-]+$`)
	socialHandlePattern     = regexp.MustCompile(`^@[A-Za-z0-9_]{1,15}$`)
	verificationNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	accentColorPattern      = regexp.MustCompile(`^#[A-Fa-f0-9]{6}$`)
	verificationFormats     = map[string]struct {
		pattern *regexp.Regexp
		max     int
	}{
		"google":    {regexp.MustCompile(`^[A-Za-z0-9_-]+$`), 43},
		"bing":      {regexp.MustCompile(`^[A-F0-9]+$`), 32},
		"yandex":    {regexp.MustCompile(`^[a-f0-9]+$`), 32},
		"baidu":     {regexp.MustCompile(`^[A-Za-z0-9]+$`), 32},
		"pinterest": {regexp.MustCompile(`^[a-f0-9]+$`), 32},
		"facebook":  {regexp.MustCompile(`^[a-z0-9]+$`), 64},
	}
)

// IsValidAccentColor reports whether an accent can be emitted by the dynamic stylesheet.
func IsValidAccentColor(value string) bool {
	return accentColorPattern.MatchString(value)
}

func validateServerBranding(cfg *AppConfig) {
	branding := &cfg.Server.Branding
	branding.Title = strings.TrimSpace(branding.Title)
	if branding.Title == "" {
		warnConfig("invalid server.branding.title, using default wthr")
		branding.Title = "wthr"
	}
	branding.Tagline = strings.TrimSpace(branding.Tagline)
	branding.Description = strings.TrimSpace(branding.Description)
	if !validBrandingImageValue(branding.Favicon) {
		warnConfig("invalid server.branding.favicon, using embedded default")
		branding.Favicon = ""
	}
	if !validBrandingImageValue(branding.Logo) {
		warnConfig("invalid server.branding.logo, using embedded default")
		branding.Logo = ""
	}
	if !validBrandingImageValue(cfg.Server.SEO.OGImage) {
		warnConfig("invalid server.seo.og_image, using embedded default")
		cfg.Server.SEO.OGImage = ""
	}
	content := &branding.Content
	for name, page := range map[string]*OperatorPageContentConfig{
		"header": &content.Header, "about": &content.About, "privacy": &content.Privacy,
		"footer": &content.Footer, "terms": &content.Terms,
	} {
		if validateOperatorPageContent(name, page) {
			warnConfig("invalid server.branding.content.%s, using built-in content", name)
		}
	}
	if cfg.Web.UI.Accent != "" && !IsValidAccentColor(cfg.Web.UI.Accent) {
		warnConfig("invalid web.ui.accent %q, using built-in color", cfg.Web.UI.Accent)
		cfg.Web.UI.Accent = ""
	}
}

func validateOperatorPageContent(name string, page *OperatorPageContentConfig) bool {
	page.Format = strings.ToLower(strings.TrimSpace(page.Format))
	if name == "header" || name == "footer" {
		if page.Format == "" {
			page.Format = "html"
		}
		if page.Format != "html" {
			*page = OperatorPageContentConfig{}
			return true
		}
	} else {
		if page.Format == "" {
			page.Format = "md"
		}
		if page.Format != "md" && page.Format != "html" && page.Format != "txt" {
			*page = OperatorPageContentConfig{}
			return true
		}
	}
	if page.Body == nil {
		return false
	}
	valid := true
	switch body := page.Body.(type) {
	case string:
		valid = len(body) <= 256*1024
	case map[string]string:
		for _, text := range body {
			if len(text) > 256*1024 {
				valid = false
				break
			}
		}
	case map[string]interface{}:
		for language, value := range body {
			text, ok := value.(string)
			if !ok || len(text) > 256*1024 || strings.TrimSpace(language) == "" {
				valid = false
				break
			}
		}
	default:
		valid = false
	}
	if !valid {
		*page = OperatorPageContentConfig{}
		return true
	}
	return false
}

func validBrandingImageValue(value string) bool {
	if value == "" {
		return true
	}
	if strings.TrimSpace(value) != value {
		return false
	}
	if strings.HasPrefix(value, "https://") {
		parsed, err := url.Parse(value)
		return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil
	}
	if strings.HasPrefix(value, "data:") {
		return validImageDataURI(value)
	}
	if filepath.Base(value) != value || strings.ContainsAny(value, `/\\`) {
		return false
	}
	switch strings.ToLower(filepath.Ext(value)) {
	case ".svg", ".png", ".ico", ".webp", ".jpg":
		return true
	default:
		return false
	}
}

func validImageDataURI(value string) bool {
	header, data, found := strings.Cut(value, ",")
	if !found {
		return false
	}
	mime := strings.TrimPrefix(header, "data:")
	base64Encoded := strings.HasSuffix(mime, ";base64")
	if base64Encoded {
		mime = strings.TrimSuffix(mime, ";base64")
	}
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/x-icon", "image/svg+xml":
	default:
		return false
	}
	var decoded []byte
	var err error
	if base64Encoded {
		decoded, err = base64.StdEncoding.DecodeString(data)
	} else {
		var unescaped string
		unescaped, err = url.PathUnescape(data)
		decoded = []byte(unescaped)
	}
	return err == nil && len(decoded) > 0 && len(decoded) <= 256*1024
}

func validCanonicalBase(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.IsAbs() && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && parsed.RawQuery == "" && parsed.Fragment == ""
}

func validateExtraMetaTags(tags map[string]string) map[string]string {
	if len(tags) > 20 {
		warnConfig("invalid seo.meta_tags: more than 20 entries, using default")
		return map[string]string{}
	}
	reserved := map[string]struct{}{"description": {}, "keywords": {}, "author": {}, "robots": {}, "viewport": {}}
	validated := make(map[string]string, len(tags))
	for name, content := range tags {
		if !seoMetaNamePattern.MatchString(name) {
			warnConfig("invalid seo.meta_tags name %q, ignoring", name)
			continue
		}
		if _, exists := reserved[name]; exists {
			continue
		}
		validated[name] = content
	}
	return validated
}

func validateVerification(verification VerificationConfig) VerificationConfig {
	values := map[string]*string{
		"google": &verification.Google, "bing": &verification.Bing, "yandex": &verification.Yandex,
		"baidu": &verification.Baidu, "pinterest": &verification.Pinterest, "facebook": &verification.Facebook,
	}
	for name, value := range values {
		if *value == "" {
			continue
		}
		format := verificationFormats[name]
		if len(*value) > format.max || !format.pattern.MatchString(*value) {
			warnConfig("invalid seo.verification.%s, ignoring", name)
			*value = ""
		}
	}
	custom := verification.Custom[:0]
	for _, tag := range verification.Custom {
		nameCount := 0
		if tag.Name != "" {
			nameCount++
		}
		if tag.Property != "" {
			nameCount++
		}
		valid := nameCount == 1 && len(tag.Content) > 0 && len(tag.Content) <= 256
		if tag.Name != "" {
			valid = valid && verificationNamePattern.MatchString(tag.Name)
		}
		if tag.Property != "" {
			valid = valid && verificationNamePattern.MatchString(tag.Property)
		}
		if valid {
			custom = append(custom, tag)
		} else {
			warnConfig("invalid seo.verification.custom tag, ignoring")
		}
	}
	verification.Custom = custom
	return verification
}

func validSocialHandle(handle string) bool {
	return socialHandlePattern.MatchString(handle)
}

func utf8StringLength(value string) int {
	return len([]rune(value))
}

// validateWebRobots drops invalid robots paths with a warning and restores the
// defaults when nothing usable is left.
func validateWebRobots(cfg *AppConfig) {
	robots := &cfg.Web.Robots
	allow, allowErrs := NormalizeRobotsPaths(robots.Allow)
	deny, denyErrs := NormalizeRobotsPaths(robots.Deny)
	for _, message := range append(allowErrs, denyErrs...) {
		warnConfig("web.robots: %s", message)
	}
	robots.Allow = allow
	robots.Deny = deny
	if len(robots.Allow) == 0 && len(robots.Deny) == 0 {
		*robots = DefaultRobotsConfig()
	}
}

func validateServerUpdate(cfg *AppConfig) {
	branch := strings.ToLower(strings.TrimSpace(cfg.Server.Update.Branch))
	switch branch {
	case "daily", "rolling", "dev", "development":
		cfg.Server.Update.Branch = "devel"
	case "stable", "beta", "devel":
		cfg.Server.Update.Branch = branch
	default:
		warnConfig("invalid update.branch %q, using default %q", cfg.Server.Update.Branch, "stable")
		cfg.Server.Update.Branch = "stable"
	}
	if cfg.Server.Update.DeferDays < 0 || cfg.Server.Update.DeferDays > 365 {
		warnConfig("invalid update.defer_days %d, using default 0", cfg.Server.Update.DeferDays)
		cfg.Server.Update.DeferDays = 0
	}
}

// warnConfig reports a replaced config value on stderr
func warnConfig(format string, args ...interface{}) {
	message := fmt.Sprintf(format, args...)
	if match := configWarningKey.FindStringSubmatch(message); len(match) == 2 {
		if file, line := ConfigSourceLine(match[1]); line > 0 {
			fmt.Fprintf(os.Stderr, "Warning: %s:%d: %s: %s\n", file, line, match[1], message)
			return
		}
	}
	fmt.Fprintf(os.Stderr, "Warning: %s\n", message)
}

var configWarningKey = regexp.MustCompile(`invalid ([a-zA-Z0-9_.]+)`)

// validateServerIdentity validates port, base URL, mode, and route prefixes.
// It reports whether the port was replaced.
func validateServerIdentity(cfg *AppConfig) bool {
	portReplaced := false
	if !validServerAddress(cfg.Server.Address) {
		warnConfig("invalid server.address %q, using default %q", cfg.Server.Address, "[::]")
		cfg.Server.Address = "[::]"
	}
	if !isValidPortValue(cfg.Server.Port) {
		p := randomPort()
		warnConfig("invalid server.port %v, using random port %d", cfg.Server.Port, p)
		cfg.Server.Port = p
		portReplaced = true
	}

	cfg.Server.BaseURL = normalizeBaseURL(cfg.Server.BaseURL)

	switch strings.ToLower(strings.TrimSpace(cfg.Server.Mode)) {
	case "production", "prod", "development", "devel", "dev", "debug":
	default:
		warnConfig("invalid mode %q, using default %q", cfg.Server.Mode, "production")
		cfg.Server.Mode = "production"
	}

	if !IsValidAdminPath(cfg.Server.AdminPath) {
		warnConfig("invalid admin_path %q, using default %q", cfg.Server.AdminPath, DefaultAdminPath)
		cfg.Server.AdminPath = DefaultAdminPath
	}

	if strings.TrimSpace(cfg.Server.APIVersion) == "" || strings.Contains(cfg.Server.APIVersion, "/") {
		warnConfig("invalid api_version %q, using default %q", cfg.Server.APIVersion, "v1")
		cfg.Server.APIVersion = "v1"
	}

	return portReplaced
}

func validServerAddress(raw string) bool {
	address := strings.TrimSpace(raw)
	if strings.HasPrefix(address, "[") && strings.HasSuffix(address, "]") {
		address = strings.TrimSuffix(strings.TrimPrefix(address, "["), "]")
	}
	return net.ParseIP(address) != nil
}

// isValidPortValue reports whether a configured port is usable. A port may be
// an int or a "http,https" dual-port string per AI.md requirements.
func isValidPortValue(v interface{}) bool {
	switch p := v.(type) {
	case int:
		return p >= 0 && p <= 65535
	case string:
		parts := strings.Split(p, ",")
		if len(parts) > 2 {
			return false
		}
		for _, part := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			if err != nil || n < 0 || n > 65535 {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// normalizeBaseURL applies the AI.md requirements base URL rules: empty is "/",
// a leading slash is required, and the trailing slash is stripped.
func normalizeBaseURL(raw string) string {
	b := strings.TrimSpace(raw)
	if b == "" {
		return "/"
	}
	if !strings.HasPrefix(b, "/") {
		b = "/" + b
	}
	b = strings.TrimRight(b, "/")
	if b == "" {
		return "/"
	}
	return b
}

// validateServerLimits validates request limits and response compression
func validateServerLimits(cfg *AppConfig) {
	defaults := DefaultLimitsConfig()
	limits := &cfg.Server.Limits
	if limits.MaxActiveRequests != nil {
		if value, ok := parseActiveRequestOverride(limits.MaxActiveRequests); !ok || value < 1 || value > 65536 {
			warnConfig("invalid limit.max_active_requests %v, using CPU-scaled default %d", limits.MaxActiveRequests, defaultMaxActiveRequests())
			limits.MaxActiveRequests = nil
		} else {
			limits.MaxActiveRequests = value
		}
	}

	if _, err := parseRequestBodySize(limits.MaxBodySize); err != nil {
		warnConfig("invalid limit.max_body_size %q, using default %q", limits.MaxBodySize, defaults.MaxBodySize)
		limits.MaxBodySize = defaults.MaxBodySize
	}
	for _, field := range []struct {
		name  string
		value *string
		def   string
	}{
		{"limit.read_timeout", &limits.ReadTimeout, defaults.ReadTimeout},
		{"limit.write_timeout", &limits.WriteTimeout, defaults.WriteTimeout},
		{"limit.idle_timeout", &limits.IdleTimeout, defaults.IdleTimeout},
	} {
		parsed, err := time.ParseDuration(strings.TrimSpace(*field.value))
		if err != nil || parsed <= 0 {
			warnConfig("invalid %s %q, using default %q", field.name, *field.value, field.def)
			*field.value = field.def
		}
	}

	if cfg.Server.Compression.Level < 1 || cfg.Server.Compression.Level > 9 {
		def := DefaultCompressionConfig().Level
		warnConfig("invalid compression.level %d, using default %d", cfg.Server.Compression.Level, def)
		cfg.Server.Compression.Level = def
	}

	if len(cfg.Server.Compression.Types) == 0 {
		cfg.Server.Compression.Types = DefaultCompressionConfig().Types
	}
}

func parseRequestBodySize(raw string) (int64, error) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	units := []struct {
		suffix string
		factor int64
	}{
		{"GIB", 1 << 30}, {"GB", 1_000_000_000}, {"G", 1 << 30},
		{"MIB", 1 << 20}, {"MB", 1 << 20}, {"M", 1 << 20},
		{"KIB", 1 << 10}, {"KB", 1 << 10}, {"K", 1 << 10}, {"B", 1},
	}
	for _, unit := range units {
		if strings.HasSuffix(value, unit.suffix) {
			count, err := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(value, unit.suffix)), 10, 64)
			if err != nil || count < 1 || count > int64((1<<63-1)/unit.factor) {
				return 0, fmt.Errorf("invalid size")
			}
			return count * unit.factor, nil
		}
	}
	return 0, fmt.Errorf("size requires a unit")
}

// validateServerSession validates the admin and user session settings
func validateServerSession(cfg *AppConfig) {
	defaults := DefaultSessionConfig()
	validateSessionRole(&cfg.Server.Session.Admin, defaults.Admin, "admin")
	validateSessionRole(&cfg.Server.Session.User, defaults.User, "user")

	switch strings.ToLower(strings.TrimSpace(cfg.Server.Session.SameSite)) {
	case "strict", "lax", "none":
	default:
		warnConfig("invalid session.same_site %q, using default %q", cfg.Server.Session.SameSite, defaults.SameSite)
		cfg.Server.Session.SameSite = defaults.SameSite
	}

	switch strings.ToLower(strings.TrimSpace(cfg.Server.Session.Secure)) {
	case "auto", "true", "false":
	default:
		warnConfig("invalid session.secure %q, using default %q", cfg.Server.Session.Secure, defaults.Secure)
		cfg.Server.Session.Secure = defaults.Secure
	}

	// AI.md requirements: session cookies are never readable from JavaScript
	cfg.Server.Session.HTTPOnly = true
}

// validateSessionRole validates one account type's session settings
func validateSessionRole(role *SessionRoleConfig, def SessionRoleConfig, name string) {
	if strings.TrimSpace(role.CookieName) == "" {
		warnConfig("invalid session.%s.cookie_name %q, using default %q", name, role.CookieName, def.CookieName)
		role.CookieName = def.CookieName
	}
	if duration, err := ParseDuration(strings.TrimSpace(role.MaxAge)); err != nil || duration <= 0 {
		warnConfig("invalid session.%s.max_age %q, using default %q", name, role.MaxAge, def.MaxAge)
		role.MaxAge = def.MaxAge
	}
	if duration, err := ParseDuration(strings.TrimSpace(role.IdleTimeout)); err != nil || duration <= 0 {
		warnConfig("invalid session.%s.idle_timeout %q, using default %q", name, role.IdleTimeout, def.IdleTimeout)
		role.IdleTimeout = def.IdleTimeout
	}
}

// validateServerRateLimit validates every rate limit bucket
func validateServerRateLimit(cfg *AppConfig) {
	defaults := DefaultRateLimitConfig()
	rl := &cfg.Server.RateLimit

	validateRateLimitBucket(&rl.Read, defaults.Read, "limit.read")
	validateRateLimitBucket(&rl.Write, defaults.Write, "limit.write")
	validateRateLimitBucket(&rl.Health, defaults.Health, "limit.health")
	validateRateLimitBucket(&rl.Strict, defaults.Strict, "limit.strict")
	validateRateLimitBucket(&rl.AuthFailures.RateLimitBucket, defaults.AuthFailures.RateLimitBucket, "limit.auth_failures")
	validateRateLimitCount(&rl.AuthFailures.PrefixRequests, defaults.AuthFailures.PrefixRequests, "limit.auth_failures.prefix_requests")
	validateRateLimitCount(&rl.AuthFailures.GlobalRequests, defaults.AuthFailures.GlobalRequests, "limit.auth_failures.global_requests")
	validateRateLimitBucket(&rl.FileUpload, defaults.FileUpload, "limit.file_upload")

	if rl.GlobalBurst < 1 || rl.GlobalBurst > 1000000 {
		warnConfig("invalid limit.global_burst %d, using default %d", rl.GlobalBurst, defaults.GlobalBurst)
		rl.GlobalBurst = defaults.GlobalBurst
	}
}

func validateRateLimitCount(value *int, def int, name string) {
	if *value < 1 || *value > 1000000 {
		warnConfig("invalid %s %d, using default %d", name, *value, def)
		*value = def
	}
}

// validateRateLimitBucket validates one sliding-window limit
func validateRateLimitBucket(bucket *RateLimitBucket, def RateLimitBucket, name string) {
	if bucket.Requests < 1 || bucket.Requests > 1000000 {
		warnConfig("invalid %s.requests %d, using default %d", name, bucket.Requests, def.Requests)
		bucket.Requests = def.Requests
	}
	if bucket.Window < 1 || bucket.Window > 86400 {
		warnConfig("invalid %s.window %d, using default %d", name, bucket.Window, def.Window)
		bucket.Window = def.Window
	} else if int64(bucket.Window) > int64((time.Duration(1<<63-1))/time.Second) {
		warnConfig("invalid %s.window %d overflows time.Duration, using default %d", name, bucket.Window, def.Window)
		bucket.Window = def.Window
	}
}

// validateServerI18n validates the language settings
func validateServerI18n(cfg *AppConfig) {
	defaults := DefaultI18nConfig()

	if strings.TrimSpace(cfg.Server.I18n.DefaultLanguage) == "" {
		warnConfig("invalid i18n.default_language %q, using default %q",
			cfg.Server.I18n.DefaultLanguage, defaults.DefaultLanguage)
		cfg.Server.I18n.DefaultLanguage = defaults.DefaultLanguage
	}

	// AI.md requirements: the operator may narrow the list but never below the required six
	enabled := make(map[string]bool, len(cfg.Server.I18n.AvailableLanguages))
	for _, lang := range cfg.Server.I18n.AvailableLanguages {
		enabled[strings.ToLower(strings.TrimSpace(lang))] = true
	}
	for _, lang := range RequiredLanguages {
		if !enabled[lang] {
			warnConfig("i18n.available_languages is missing required language %q, restoring it", lang)
			cfg.Server.I18n.AvailableLanguages = append(cfg.Server.I18n.AvailableLanguages, lang)
		}
	}

	// AI.md requirements: an unsupported default language silently falls back to
	// English rather than erroring
	found := false
	for _, lang := range cfg.Server.I18n.AvailableLanguages {
		if lang == cfg.Server.I18n.DefaultLanguage {
			found = true
			break
		}
	}
	if !found {
		warnConfig("i18n.default_language %q is not in i18n.available_languages, using %q",
			cfg.Server.I18n.DefaultLanguage, defaults.DefaultLanguage)
		cfg.Server.I18n.DefaultLanguage = defaults.DefaultLanguage
	}
}

// validateServerPages validates the contact captcha settings (AI.md requirements "Captcha providers")
func validateServerPages(cfg *AppConfig) {
	c := &cfg.Server.Pages.Contact
	switch c.Captcha {
	case "":
		c.Captcha = CaptchaSimple
	case CaptchaSimple:
	case CaptchaReCaptcha, CaptchaHCaptcha:
		if c.CaptchaSiteKey == "" || c.CaptchaSecretKey == "" {
			warnConfig("pages.contact.captcha %q needs captcha_site_key and captcha_secret_key, using %q", c.Captcha, CaptchaSimple)
			c.Captcha = CaptchaSimple
		}
	default:
		warnConfig("invalid pages.contact.captcha %q, using %q", c.Captcha, CaptchaSimple)
		c.Captcha = CaptchaSimple
	}
}

// validateServerTracking validates the analytics platform settings
func validateServerTracking(cfg *AppConfig) {
	t := &cfg.Server.Tracking

	kind := strings.ToLower(strings.TrimSpace(t.Type))
	if kind == "" || kind == "none" {
		t.Type = ""
		return
	}

	valid := false
	for _, known := range ValidTrackingTypes {
		if kind == known {
			valid = true
			break
		}
	}
	if !valid {
		warnConfig("unknown tracking.type %q, analytics disabled", t.Type)
		t.Type = ""
		return
	}
	t.Type = kind

	if t.ID == "" {
		warnConfig("tracking.type %q has no tracking.id, analytics disabled", t.Type)
		t.Type = ""
		return
	}

	if trackingTypesRequiringURL[t.Type] && strings.TrimSpace(t.URL) == "" {
		warnConfig("tracking.type %q requires tracking.url, analytics disabled", t.Type)
		t.Type = ""
	}
}

// validateServerCache validates the cache backend settings
func validateServerCache(cfg *AppConfig) {
	defaults := DefaultCacheConfig()
	c := &cfg.Server.Cache

	switch strings.ToLower(strings.TrimSpace(c.Type)) {
	case "none", "memory", "valkey", "redis":
		c.Type = strings.ToLower(strings.TrimSpace(c.Type))
	default:
		warnConfig("invalid cache.type %q, using default %q", c.Type, defaults.Type)
		c.Type = defaults.Type
	}

	if c.Port < 1 || c.Port > 65535 {
		warnConfig("invalid cache.port %d, using default %d", c.Port, defaults.Port)
		c.Port = defaults.Port
	}

	if c.PoolSize < 1 {
		warnConfig("invalid cache.pool_size %d, using default %d", c.PoolSize, defaults.PoolSize)
		c.PoolSize = defaults.PoolSize
	}

	if c.MinIdle < 0 || c.MinIdle > c.PoolSize {
		warnConfig("invalid cache.min_idle %d, using default %d", c.MinIdle, defaults.MinIdle)
		c.MinIdle = defaults.MinIdle
	}

	if strings.TrimSpace(c.Timeout) == "" {
		c.Timeout = defaults.Timeout
	} else if d, err := time.ParseDuration(strings.TrimSpace(c.Timeout)); err != nil || d <= 0 {
		warnConfig("invalid cache.timeout, using default %q", defaults.Timeout)
		c.Timeout = defaults.Timeout
	}

	if strings.TrimSpace(c.TTL) == "" {
		c.TTL = defaults.TTL
	} else if d, err := time.ParseDuration(strings.TrimSpace(c.TTL)); err != nil || d <= 0 {
		warnConfig("invalid cache.ttl, using default %q", defaults.TTL)
		c.TTL = defaults.TTL
	}

	if strings.TrimSpace(c.Prefix) == "" {
		c.Prefix = defaults.Prefix
	}

	if rawURL := strings.TrimSpace(c.URL); rawURL != "" {
		u, err := url.Parse(rawURL)
		validScheme := err == nil && (u.Scheme == "redis" || u.Scheme == "rediss" || u.Scheme == "valkey" || u.Scheme == "valkeys" || u.Scheme == "unix")
		validEndpoint := err == nil && (u.Scheme == "unix" && strings.HasPrefix(u.Path, "/") || u.Scheme != "unix" && u.Hostname() != "")
		if !validScheme || !validEndpoint {
			warnConfig("invalid cache.url, using host and port settings")
			c.URL = defaults.URL
		} else {
			c.Type = cacheTypeFromURL(rawURL)
		}
	}

	if c.DB < 0 {
		warnConfig("invalid cache.db %d, using default %d", c.DB, defaults.DB)
		c.DB = defaults.DB
	}
	if c.Cluster {
		validNodes := len(c.ClusterNodes) > 0
		for _, node := range c.ClusterNodes {
			if _, _, err := net.SplitHostPort(strings.TrimSpace(node)); err != nil {
				validNodes = false
				break
			}
		}
		if !validNodes {
			warnConfig("invalid cache.cluster_nodes, disabling cache cluster mode")
			c.Cluster = defaults.Cluster
			c.ClusterNodes = defaults.ClusterNodes
		}
	}
}

func validateServerDatabase(cfg *AppConfig) {
	database := &cfg.Server.Database
	driver := strings.ToLower(strings.TrimSpace(database.Driver))
	if driver == "turso" {
		database.Driver = "libsql"
		driver = "libsql"
	}
	if driver == "" {
		if parsed, err := url.Parse(strings.TrimSpace(database.URL)); err == nil && (strings.EqualFold(parsed.Scheme, "libsql") || strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https")) {
			database.Driver = "libsql"
			driver = "libsql"
		}
	}
	if driver == "libsql" {
		if database.URL != "" && !validLibSQLURL(database.URL) {
			warnConfig("invalid server.database.url for libSQL; use libsql://, https://, or private-network http://")
		}
		if len(database.Replicas) > 0 {
			warnConfig("libSQL supports Single Instance mode only; server.database.replicas are ignored")
			database.Replicas = nil
		}
		if database.Sync.Enabled {
			warnConfig("libSQL supports Single Instance mode only; server.database.sync is disabled")
			database.Sync.Enabled = false
		}
	}
	if len(database.Replicas) > 0 {
		cacheType := strings.ToLower(strings.TrimSpace(cfg.Server.Cache.Type))
		if cacheType != "valkey" && cacheType != "redis" {
			warnConfig("server.database.replicas require a shared Valkey/Redis cache; using valkey")
			cfg.Server.Cache.Type = "valkey"
		}
		seen := make(map[string]struct{}, len(database.Replicas))
		valid := database.Replicas[:0]
		for _, replica := range database.Replicas {
			name := strings.TrimSpace(replica.Name)
			driver := strings.ToLower(strings.TrimSpace(replica.Driver))
			connectionURL := strings.TrimSpace(replica.URL)
			if name == "" || !regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`).MatchString(name) {
				warnConfig("invalid server.database.replicas entry name, skipping entry")
				continue
			}
			if _, duplicate := seen[name]; duplicate {
				warnConfig("duplicate server.database.replicas entry %q, skipping entry", name)
				continue
			}
			if driver != "sqlite" && driver != "postgres" && driver != "postgresql" && driver != "pgsql" && driver != "mysql" && driver != "mariadb" && driver != "mssql" {
				warnConfig("unsupported driver for server.database.replicas entry %q, skipping entry", name)
				continue
			}
			if connectionURL == "" {
				warnConfig("missing URL for server.database.replicas entry %q, skipping entry", name)
				continue
			}
			parsed, err := url.Parse(connectionURL)
			expectedSchemes := map[string]map[string]bool{
				"postgres":   {"postgres": true, "postgresql": true},
				"postgresql": {"postgres": true, "postgresql": true},
				"pgsql":      {"postgres": true, "postgresql": true},
				"mysql":      {"mysql": true, "mariadb": true},
				"mariadb":    {"mysql": true, "mariadb": true},
				"sqlite":     {"sqlite": true},
				"mssql":      {"sqlserver": true, "mssql": true},
			}
			validURL := err == nil && expectedSchemes[driver][strings.ToLower(parsed.Scheme)]
			if validURL && driver == "sqlite" {
				validURL = strings.TrimSpace(parsed.Path) != "" || strings.TrimSpace(parsed.Opaque) != ""
			} else if validURL {
				validURL = parsed.Hostname() != ""
			}
			if !validURL {
				warnConfig("invalid URL for server.database.replicas entry %q, skipping entry", name)
				continue
			}
			seen[name] = struct{}{}
			replica.Name = name
			replica.Driver = driver
			replica.URL = connectionURL
			valid = append(valid, replica)
		}
		database.Replicas = valid
	}
	if strings.TrimSpace(database.Sync.Interval) == "" {
		database.Sync.Interval = "5s"
	} else if interval, err := time.ParseDuration(strings.TrimSpace(database.Sync.Interval)); err != nil || interval <= 0 {
		warnConfig("invalid server.database.sync.interval, using default 5s")
		database.Sync.Interval = "5s"
	}
	mirrorDefaults := DefaultDatabaseMirrorConfig()
	database.Cache.Path = strings.TrimSpace(database.Cache.Path)
	if database.Cache.Path == "" {
		database.Cache.Path = mirrorDefaults.Path
	}
	if interval := strings.TrimSpace(database.Cache.SyncInterval); interval == "" {
		database.Cache.SyncInterval = mirrorDefaults.SyncInterval
	} else if parsed, err := time.ParseDuration(interval); err != nil || parsed <= 0 {
		warnConfig("invalid server.database.cache.sync_interval, using default %s", mirrorDefaults.SyncInterval)
		database.Cache.SyncInterval = mirrorDefaults.SyncInterval
	} else {
		database.Cache.SyncInterval = interval
	}
	if age := strings.TrimSpace(database.Cache.MaxAge); age == "" {
		database.Cache.MaxAge = mirrorDefaults.MaxAge
	} else if parsed, err := time.ParseDuration(age); err != nil || parsed <= 0 {
		warnConfig("invalid server.database.cache.max_age, using default %s", mirrorDefaults.MaxAge)
		database.Cache.MaxAge = mirrorDefaults.MaxAge
	} else {
		database.Cache.MaxAge = age
	}
}

func validLibSQLURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "libsql" && scheme != "https" && scheme != "http" {
		return false
	}
	for key := range u.Query() {
		if strings.EqualFold(key, "tls") {
			return false
		}
	}
	if scheme != "http" {
		return true
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil {
		return ip.IsPrivate() || ip.IsLoopback()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
	if err != nil || len(addresses) == 0 {
		return false
	}
	for _, address := range addresses {
		if address.IP == nil || (!address.IP.IsPrivate() && !address.IP.IsLoopback()) {
			return false
		}
	}
	return true
}

// reservedAdminPaths are route segments an admin_path may never take (AI.md requirements).
// DefaultAdminPath is deliberately absent: the revert-on-error fallback depends on it.
var reservedAdminPaths = map[string]bool{
	"api": true, "health": true, "healthz": true, "metrics": true, "version": true,
	".well-known": true, "about": true, "privacy": true, "contact": true, "help": true,
	"terms": true, "preferences": true, "docs": true, "auth": true, "security": true,
	"static": true, "assets": true,
}

// IsValidAdminPath reports whether v is an acceptable admin_path: one segment of
// [a-z0-9-], 2-32 characters, no leading or trailing hyphen, not reserved.
func IsValidAdminPath(v string) bool {
	if len(v) < 2 || len(v) > 32 || reservedAdminPaths[v] {
		return false
	}
	if v[0] == '-' || v[len(v)-1] == '-' {
		return false
	}
	for _, r := range v {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}
