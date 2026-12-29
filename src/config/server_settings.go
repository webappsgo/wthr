package config

import (
	"fmt"
	"runtime"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// LogsConfig contains shared log settings from AI.md requirements.
type LogsConfig struct {
	Audit AuditLogConfig `yaml:"audit"`
}

// AuditLogConfig controls structured audit history retention.
type AuditLogConfig struct {
	Enabled  bool         `yaml:"enabled"`
	Filename string       `yaml:"filename"`
	Group    string       `yaml:"group"`
	Format   string       `yaml:"format"`
	Rotate   string       `yaml:"rotate"`
	Keep     string       `yaml:"keep"`
	Compress OptionalBool `yaml:"compress"`
}

// OptionalBool distinguishes an omitted audit compression override from an explicit false value.
type OptionalBool struct {
	Value bool
	Set   bool
}

func (value *OptionalBool) UnmarshalYAML(node *yaml.Node) error {
	if node.Tag == "!!null" || (node.Tag == "!!str" && node.Value == "") {
		value.Value = false
		value.Set = false
		return nil
	}
	var parsed bool
	if err := node.Decode(&parsed); err != nil {
		return fmt.Errorf("expected a boolean or empty value: %w", err)
	}
	value.Value = parsed
	value.Set = true
	return nil
}

func (value OptionalBool) MarshalYAML() (any, error) {
	if !value.Set {
		return "", nil
	}
	return value.Value, nil
}

func (value OptionalBool) Or(fallback bool) bool {
	if value.Set {
		return value.Value
	}
	return fallback
}

// DefaultLogsConfig returns AI.md requirements audit log defaults.
func DefaultLogsConfig() LogsConfig {
	return LogsConfig{Audit: AuditLogConfig{
		Enabled:  true,
		Filename: "audit.log",
		Format:   "json",
		Rotate:   "daily",
		Keep:     "none",
	}}
}

// This file holds the server.yml settings trees defined by AI.md requirements:
// base URL, request limits, response compression, session, rate limiting,
// i18n, contact roles, analytics tracking, privacy/consent, and cache.

// LimitsConfig represents request limits per AI.md requirements
type LimitsConfig struct {
	// Maximum request body size
	MaxBodySize       string `yaml:"max_body_size"`
	MaxActiveRequests any    `yaml:"max_active_requests,omitempty"`
	// Read timeout
	ReadTimeout string `yaml:"read_timeout"`
	// Write timeout
	WriteTimeout string `yaml:"write_timeout"`
	// Idle connection timeout
	IdleTimeout string `yaml:"idle_timeout"`
}

// EffectiveMaxActiveRequests returns the validated override or the CPU-scaled default.
func (c LimitsConfig) EffectiveMaxActiveRequests() int {
	if value, ok := parseActiveRequestOverride(c.MaxActiveRequests); ok && value >= 1 && value <= 65536 {
		return value
	}
	return defaultMaxActiveRequests()
}

// EffectiveMaxBodyBytes returns the configured body size or the documented 10 MiB default.
func (c LimitsConfig) EffectiveMaxBodyBytes() int64 {
	if value, err := parseRequestBodySize(c.MaxBodySize); err == nil {
		return value
	}
	return 10 << 20
}

func defaultMaxActiveRequests() int {
	return min(4096, max(32, runtime.NumCPU()*64))
}

func parseActiveRequestOverride(raw any) (int, bool) {
	if raw == nil {
		return 0, false
	}
	value, err := strconv.Atoi(strings.TrimSpace(fmt.Sprint(raw)))
	return value, err == nil
}

// DefaultLimitsConfig returns the AI.md requirements request limit defaults
func DefaultLimitsConfig() LimitsConfig {
	return LimitsConfig{
		MaxBodySize:  "10MB",
		ReadTimeout:  "30s",
		WriteTimeout: "30s",
		IdleTimeout:  "120s",
	}
}

// CompressionConfig represents response compression per AI.md requirements
type CompressionConfig struct {
	Enabled bool `yaml:"enabled"`
	// Compression level 1-9
	Level int `yaml:"level"`
	// MIME types to compress
	Types []string `yaml:"types"`
}

// DefaultCompressionConfig returns the AI.md requirements compression defaults
func DefaultCompressionConfig() CompressionConfig {
	return CompressionConfig{
		Enabled: true,
		Level:   5,
		Types: []string{
			"text/html",
			"text/css",
			"text/javascript",
			"application/json",
			"application/xml",
		},
	}
}

// SessionConfig represents session cookie settings per AI.md requirements.
// Admin and user sessions are separate cookies with separate lifetimes; the
// remaining fields are shared by both.
type SessionConfig struct {
	Admin SessionRoleConfig `yaml:"admin"`
	User  SessionRoleConfig `yaml:"user"`
	// Refresh the session expiry on each request
	ExtendOnActivity bool `yaml:"extend_on_activity"`
	// auto = secure only when serving over HTTPS
	Secure string `yaml:"secure"`
	// Always true - never readable from JavaScript
	HTTPOnly bool `yaml:"http_only"`
	// strict, lax, or none
	SameSite string `yaml:"same_site"`
}

// SessionRoleConfig represents the per-account-type session settings
type SessionRoleConfig struct {
	CookieName string `yaml:"cookie_name"`
	// Absolute session lifetime
	MaxAge string `yaml:"max_age"`
	// Lifetime with no activity
	IdleTimeout string `yaml:"idle_timeout"`
}

// DefaultSessionConfig returns the AI.md requirements session defaults
func DefaultSessionConfig() SessionConfig {
	return SessionConfig{
		Admin: SessionRoleConfig{
			CookieName:  "admin_session",
			MaxAge:      "30d",
			IdleTimeout: "24h",
		},
		User: SessionRoleConfig{
			CookieName:  "user_session",
			MaxAge:      "7d",
			IdleTimeout: "24h",
		},
		ExtendOnActivity: true,
		Secure:           "auto",
		HTTPOnly:         true,
		SameSite:         "strict",
	}
}

// I18nConfig represents server language settings per AI.md requirements
type I18nConfig struct {
	DefaultLanguage string `yaml:"default_language"`
	// Enabled languages; never fewer than RequiredLanguages (AI.md requirements)
	AvailableLanguages []string `yaml:"available_languages"`
}

// RequiredLanguages is the AI.md requirements minimum: every project supports at least these six.
var RequiredLanguages = []string{"en", "es", "fr", "de", "it", "ar"}

// EmbeddedLanguages is the full set of locale files shipped in the binary (the required
// minimum plus the languages this project chose to add); it must equal the files in
// src/common/i18n/locales.
var EmbeddedLanguages = []string{"en", "es", "fr", "de", "it", "ar", "zh", "ja"}

// DefaultI18nConfig returns the AI.md requirements i18n defaults
func DefaultI18nConfig() I18nConfig {
	return I18nConfig{
		DefaultLanguage:    "en",
		AvailableLanguages: append([]string(nil), EmbeddedLanguages...),
	}
}

// ContactConfig represents the notification recipient roles per AI.md requirements.
// Empty role-specific values fall back through the documented chain, resolved
// per dispatch by ResolveContactEmail - never cached across requests.
type ContactConfig struct {
	Admin    ContactRoleConfig `yaml:"admin"`
	Security ContactRoleConfig `yaml:"security"`
	Abuse    ContactRoleConfig `yaml:"abuse"`
	General  ContactRoleConfig `yaml:"general"`
	DPO      ContactDPOConfig  `yaml:"dpo"`
}

// ContactDPOConfig is the data protection officer contact shown on /server/dpo (AI.md requirements).
// Both fields default to empty: the server never invents a DPO address.
type ContactDPOConfig struct {
	Name  string `yaml:"name"`
	Email string `yaml:"email"`
}

// ResolveDPOEmail returns the address /server/dpo shows: dpo.email, else general.email, else
// empty. The admin address is never shown.
func (c ContactConfig) ResolveDPOEmail() string {
	if e := strings.TrimSpace(c.DPO.Email); e != "" {
		return e
	}
	return strings.TrimSpace(c.General.Email)
}

// PagesConfig holds editable public page content and the contact-form captcha (AI.md requirements).
type PagesConfig struct {
	Help    PagesHelpConfig    `yaml:"help"`
	Contact PagesContactConfig `yaml:"contact"`
}

// PagesHelpConfig holds the project expansion of the help pages as Markdown.
type PagesHelpConfig struct {
	// Project section of /server/help/mcp
	MCP     string      `yaml:"mcp"`
	Content string      `yaml:"content"`
	Format  string      `yaml:"format"`
	Body    interface{} `yaml:"body"`
}

// PagesContactConfig holds the contact form captcha settings (AI.md requirements "Captcha providers").
type PagesContactConfig struct {
	Enabled        bool   `yaml:"enabled"`
	SuccessMessage string `yaml:"success_message"`
	// simple (built-in, default), recaptcha, hcaptcha
	Captcha string `yaml:"captcha"`
	// Public provider key, rendered in the page; ignored for simple
	CaptchaSiteKey string `yaml:"captcha_site_key"`
	// Server-side provider secret; never returned in a response or logged; ignored for simple
	CaptchaSecretKey string                `yaml:"captcha_secret_key"`
	Antispam         ContactAntispamConfig `yaml:"antispam"`
}

// ContactAntispamConfig controls the server-side contact form defenses in AI.md requirements.
type ContactAntispamConfig struct {
	Honeypot             *bool    `yaml:"honeypot"`
	MinFillSeconds       int      `yaml:"min_fill_seconds"`
	MaxAgeSeconds        int      `yaml:"max_age_seconds"`
	PerIP                int      `yaml:"per_ip"`
	PerEmail             int      `yaml:"per_email"`
	Global               int      `yaml:"global"`
	Window               string   `yaml:"window"`
	MaxLinks             int      `yaml:"max_links"`
	RejectMarkup         *bool    `yaml:"reject_markup"`
	BlockedWords         []string `yaml:"blocked_words"`
	BlockedEmailDomains  []string `yaml:"blocked_email_domains"`
	Strikes              int      `yaml:"strikes"`
	BanHours             int      `yaml:"ban_hours"`
	ReviewMinSeconds     int      `yaml:"review_min_seconds"`
	ReviewMaxSeconds     int      `yaml:"review_max_seconds"`
	DuplicateWindowHours int      `yaml:"duplicate_window_hours"`
}

// Captcha provider names (AI.md requirements).
const (
	CaptchaSimple    = "simple"
	CaptchaReCaptcha = "recaptcha"
	CaptchaHCaptcha  = "hcaptcha"
)

// DefaultPagesConfig returns the AI.md requirements page defaults.
func DefaultPagesConfig() PagesConfig {
	return PagesConfig{Contact: PagesContactConfig{Enabled: true, SuccessMessage: "Thank you for your message. We'll respond soon.", Captcha: CaptchaSimple, Antispam: DefaultContactAntispamConfig()}}
}

// DefaultContactAntispamConfig returns the documented AI.md requirements defaults.
func DefaultContactAntispamConfig() ContactAntispamConfig {
	honeypot, rejectMarkup := true, true
	return ContactAntispamConfig{Honeypot: &honeypot, MinFillSeconds: 3, MaxAgeSeconds: 43200,
		PerIP: 5, PerEmail: 3, Global: 60, Window: "1h", MaxLinks: 10, RejectMarkup: &rejectMarkup,
		Strikes: 3, BanHours: 24, ReviewMinSeconds: 2, ReviewMaxSeconds: 900, DuplicateWindowHours: 24}
}

// EffectiveAntispam returns the loaded settings. DefaultAppConfig seeds the
// defaults before yaml overlays are applied, so explicit zero values remain
// meaningful as documented.
func (p PagesContactConfig) EffectiveAntispam() ContactAntispamConfig {
	return p.Antispam
}

// EffectiveCaptcha returns the provider in force: simple unless a valid hcaptcha/recaptcha choice
// has both keys set, and always simple on overlay-network requests.
func (p PagesContactConfig) EffectiveCaptcha(overlay bool) string {
	if overlay {
		return CaptchaSimple
	}
	switch p.Captcha {
	case CaptchaReCaptcha, CaptchaHCaptcha:
		if p.CaptchaSiteKey != "" && p.CaptchaSecretKey != "" {
			return p.Captcha
		}
	}
	return CaptchaSimple
}

// ContactRoleConfig represents one contact role per AI.md requirements.
// The webhooks map is open - any key is treated as a transport name.
type ContactRoleConfig struct {
	Email    string            `yaml:"email"`
	Webhooks map[string]string `yaml:"-"`
}

// UnmarshalYAML accepts canonical flat webhook keys and the legacy nested map.
func (c *ContactRoleConfig) UnmarshalYAML(node *yaml.Node) error {
	var values map[string]yaml.Node
	if err := node.Decode(&values); err != nil {
		return err
	}
	c.Webhooks = make(map[string]string)
	for key, value := range values {
		if key == "email" {
			if err := value.Decode(&c.Email); err != nil {
				return err
			}
			continue
		}
		if key == "webhooks" {
			var legacy map[string]string
			if err := value.Decode(&legacy); err != nil {
				return err
			}
			for transport, endpoint := range legacy {
				c.Webhooks[transport] = endpoint
			}
			continue
		}
		if strings.HasPrefix(key, "webhooks_") {
			var endpoint string
			if err := value.Decode(&endpoint); err != nil {
				return err
			}
			c.Webhooks[strings.TrimPrefix(key, "webhooks_")] = endpoint
		}
	}
	return nil
}

// MarshalYAML writes each transport under its canonical contact key.
func (c ContactRoleConfig) MarshalYAML() (interface{}, error) {
	values := map[string]string{"email": c.Email}
	for transport, endpoint := range c.Webhooks {
		values["webhooks_"+transport] = endpoint
	}
	return values, nil
}

func removeWebhookSecretValues(contact *ContactConfig) {
	roles := []*ContactRoleConfig{&contact.Admin, &contact.Security, &contact.Abuse, &contact.General}
	for _, role := range roles {
		for key := range role.Webhooks {
			if strings.HasSuffix(key, "_secret") {
				delete(role.Webhooks, key)
			}
		}
	}
}

// DefaultContactConfig returns the AI.md requirements contact defaults for a given
// FQDN. Only admin and security get an auto-populated address; abuse and
// general stay empty so an unprovisioned mailbox is never advertised.
func DefaultContactConfig(fqdn string) ContactConfig {
	return ContactConfig{
		Admin:    ContactRoleConfig{Email: "webmaster@" + fqdn, Webhooks: map[string]string{}},
		Security: ContactRoleConfig{Email: "security@" + fqdn, Webhooks: map[string]string{}},
		Abuse:    ContactRoleConfig{Email: "", Webhooks: map[string]string{}},
		General:  ContactRoleConfig{Email: "", Webhooks: map[string]string{}},
	}
}

// ResolveContactEmail returns the effective recipient for a role per the
// AI.md requirements resolution table. Computed per dispatch, never cached.
func (c ContactConfig) ResolveContactEmail(role string) string {
	switch role {
	case "security":
		if c.Security.Email != "" {
			return c.Security.Email
		}
	case "abuse":
		if c.Abuse.Email != "" {
			return c.Abuse.Email
		}
		if c.General.Email != "" {
			return c.General.Email
		}
	case "general":
		if c.General.Email != "" {
			return c.General.Email
		}
	}
	return c.Admin.Email
}

// ResolveContactWebhook returns the effective webhook URL for a role and
// transport, following the same fallback chain as ResolveContactEmail.
func (c ContactConfig) ResolveContactWebhook(role, transport string) string {
	switch role {
	case "security":
		if u := c.Security.Webhooks[transport]; u != "" {
			return u
		}
	case "abuse":
		if u := c.Abuse.Webhooks[transport]; u != "" {
			return u
		}
		if u := c.General.Webhooks[transport]; u != "" {
			return u
		}
	case "general":
		if u := c.General.Webhooks[transport]; u != "" {
			return u
		}
	}
	return c.Admin.Webhooks[transport]
}

// TrackingConfig represents analytics tracking settings per AI.md requirements
type TrackingConfig struct {
	// google, matomo, piwik, owa, fathom, plausible, umami, simple,
	// cloudflare, or empty for none
	Type string `yaml:"type"`
	// Site/property identifier for the selected platform
	ID string `yaml:"id"`
	// Self-hosted instance URL - required for matomo, piwik, owa, umami
	URL string `yaml:"url"`
}

// ValidTrackingTypes lists the analytics platforms AI.md requirements recognizes
var ValidTrackingTypes = []string{
	"google", "matomo", "piwik", "owa", "fathom",
	"plausible", "umami", "simple", "cloudflare",
}

// trackingTypesRequiringURL are the self-hosted platforms that cannot render a
// tracking snippet without an instance URL
var trackingTypesRequiringURL = map[string]bool{
	"matomo": true,
	"piwik":  true,
	"owa":    true,
	"umami":  true,
}

// PrivacyConfig represents the privacy and consent settings per AI.md requirements
type PrivacyConfig struct {
	Data       PrivacyDataConfig       `yaml:"data" json:"data"`
	Retention  PrivacyRetentionConfig  `yaml:"retention" json:"retention"`
	Consent    PrivacyConsentConfig    `yaml:"consent" json:"consent"`
	Cookies    PrivacyCookiesConfig    `yaml:"cookies" json:"cookies"`
	ThirdParty PrivacyThirdPartyConfig `yaml:"third_party" json:"third_party"`
}

// PrivacyContent contains the project-owned privacy policy text.
type PrivacyContent struct {
	DataCollection  string
	DataUsage       string
	DataUsageIfSold string
	DataSecurity    string
}

var builtinPrivacy = PrivacyContent{
	DataCollection:  textDataCollection,
	DataUsage:       textDataUsage,
	DataUsageIfSold: textDataUsageIfSold,
	DataSecurity:    textDataSecurity,
}

// BuiltinPrivacyContent returns the project-owned privacy policy text.
func BuiltinPrivacyContent() PrivacyContent {
	return builtinPrivacy
}

// GetDataUsageContent returns the project-owned usage text for the current
// data-sale policy.
func (p *PrivacyConfig) GetDataUsageContent() string {
	if p.Data.Sold {
		return builtinPrivacy.DataUsageIfSold
	}
	return builtinPrivacy.DataUsage
}

// ComplianceConfig exposes the individual server.compliance standards
// documented in AI.md requirements. Backup encryption is mandatory when any
// standard is enabled (PART 22).
type ComplianceConfig struct {
	GDPR     bool `yaml:"gdpr"`
	CCPA     bool `yaml:"ccpa"`
	HIPAA    bool `yaml:"hipaa"`
	SOC2     bool `yaml:"soc2"`
	PCIDSS   bool `yaml:"pci_dss"`
	ISO27001 bool `yaml:"iso27001"`
	FedRAMP  bool `yaml:"fedramp"`
	LGPD     bool `yaml:"lgpd"`
	PIPEDA   bool `yaml:"pipeda"`
	APPI     bool `yaml:"appi"`
	PDPA     bool `yaml:"pdpa"`
}

// Enabled reports whether any compliance standard is active.
func (c ComplianceConfig) Enabled() bool {
	return c.GDPR || c.CCPA || c.HIPAA || c.SOC2 || c.PCIDSS || c.ISO27001 ||
		c.FedRAMP || c.LGPD || c.PIPEDA || c.APPI || c.PDPA
}

// PrivacyDataConfig represents the data-handling disclosure per AI.md requirements
type PrivacyDataConfig struct {
	// Whether user data is sold or shared for value - drives the dynamic
	// consent and privacy page messaging
	Sold bool `yaml:"sold" json:"sold"`
	// Whether data is stored on this server rather than a third party
	StoredOnServer bool                 `yaml:"stored_on_server" json:"stored_on_server"`
	Sharing        []PrivacySharingItem `yaml:"sharing" json:"sharing"`
}

// PrivacySharingItem represents one row of the data-sharing disclosure table
type PrivacySharingItem struct {
	Condition string `yaml:"condition" json:"condition"`
	When      string `yaml:"when" json:"when"`
	Data      string `yaml:"data" json:"data"`
}

// PrivacyRetentionConfig represents the retention statement per AI.md requirements
type PrivacyRetentionConfig struct {
	Period            string `yaml:"period" json:"period"`
	ExportAvailable   bool   `yaml:"export_available" json:"export_available"`
	DeletionAvailable bool   `yaml:"deletion_available" json:"deletion_available"`
}

// PrivacyConsentConfig represents the consent banner per AI.md requirements
type PrivacyConsentConfig struct {
	ShowUntilAcknowledged bool                       `yaml:"show_until_acknowledged" json:"show_until_acknowledged"`
	Message               string                     `yaml:"message" json:"message"`
	MessageIfSold         string                     `yaml:"message_if_sold" json:"message_if_sold"`
	Policy                PrivacyConsentPolicyConfig `yaml:"policy" json:"policy"`
	Buttons               PrivacyConsentButtonConfig `yaml:"buttons" json:"buttons"`
	// top or bottom
	Position        string `yaml:"position" json:"-"`
	ShowPreferences bool   `yaml:"show_preferences" json:"show_preferences"`
	PreferencesText string `yaml:"preferences_text" json:"preferences_text"`
}

// PrivacyConsentPolicyConfig represents the policy link in the consent banner
type PrivacyConsentPolicyConfig struct {
	Text    string `yaml:"text" json:"text"`
	URL     string `yaml:"url" json:"url"`
	Version string `yaml:"version" json:"version"`
}

// PrivacyConsentButtonConfig represents the consent banner button labels
type PrivacyConsentButtonConfig struct {
	Decline string `yaml:"decline" json:"decline"`
	Accept  string `yaml:"accept" json:"accept"`
}

// PrivacyCookiesConfig represents the per-category cookie disclosure
type PrivacyCookiesConfig struct {
	Essential   PrivacyCookieCategory `yaml:"-" json:"-"`
	Preferences PrivacyCookieCategory `yaml:"preferences" json:"preferences"`
	Analytics   PrivacyCookieCategory `yaml:"analytics" json:"analytics"`
}

// PrivacyCookieCategory represents one cookie category disclosure.
// The analytics category additionally varies its description by data.sold.
type PrivacyCookieCategory struct {
	Enabled     bool   `yaml:"enabled" json:"enabled"`
	Description string `yaml:"description" json:"description"`
	// Analytics only - appended when data.sold is false
	DescriptionSuffixNotSold string `yaml:"description_suffix_not_sold,omitempty" json:"description_suffix_not_sold,omitempty"`
	// Analytics only - appended when data.sold is true
	DescriptionSuffixSold string `yaml:"description_suffix_sold,omitempty" json:"description_suffix_sold,omitempty"`
}

// PrivacyThirdPartyConfig lists third-party services that receive user data
type PrivacyThirdPartyConfig struct {
	Services []PrivacyThirdPartyService `yaml:"services" json:"services"`
}

// PrivacyThirdPartyService represents one third-party data recipient
type PrivacyThirdPartyService struct {
	Name    string `yaml:"name" json:"name"`
	Purpose string `yaml:"purpose" json:"purpose"`
	Data    string `yaml:"data_sent" json:"data_sent"`
	URL     string `yaml:"policy_url" json:"policy_url"`
}

// DefaultPrivacyConfig returns the AI.md requirements privacy defaults
func DefaultPrivacyConfig() PrivacyConfig {
	return PrivacyConfig{
		Data: PrivacyDataConfig{
			Sold:           false,
			StoredOnServer: true,
			Sharing: []PrivacySharingItem{
				{
					Condition: "Legal requirement",
					When:      "Court order, subpoena, or law enforcement request",
					Data:      "Only what is legally compelled",
				},
				{
					Condition: "Service providers",
					When:      "Email delivery, error reporting, or hosting",
					Data:      "Only what the provider needs to perform the service",
				},
				{
					Condition: "With your consent",
					When:      "You explicitly authorize the transfer",
					Data:      "Only what you authorize",
				},
			},
		},
		Retention: PrivacyRetentionConfig{
			Period:            "Account data is retained while the account is active and deleted within 30 days of account deletion.",
			ExportAvailable:   true,
			DeletionAvailable: true,
		},
		Consent: PrivacyConsentConfig{
			ShowUntilAcknowledged: true,
			Message:               "We use cookies for essential functionality and, with your consent, analytics. Your data is never sold.",
			MessageIfSold:         "We use cookies for essential functionality and, with your consent, analytics. Your data may be shared with or sold to third parties.",
			Policy: PrivacyConsentPolicyConfig{
				Text:    "Privacy Policy",
				URL:     "/server/privacy",
				Version: "1",
			},
			Buttons: PrivacyConsentButtonConfig{
				Decline: "Decline",
				Accept:  "I Agree",
			},
			Position:        "bottom",
			ShowPreferences: true,
			PreferencesText: "Manage Preferences",
		},
		Cookies: PrivacyCookiesConfig{
			Essential: PrivacyCookieCategory{
				Enabled:     true,
				Description: "Required for login sessions, security, and core functionality. Cannot be disabled.",
			},
			Preferences: PrivacyCookieCategory{
				Enabled:     true,
				Description: "Remembers your theme, language, and display preferences.",
			},
			Analytics: PrivacyCookieCategory{
				Enabled:                  true,
				Description:              "Helps us understand how the service is used.",
				DescriptionSuffixNotSold: " This data is never sold.",
				DescriptionSuffixSold:    " This data may be shared with or sold to third parties.",
			},
		},
		ThirdParty: PrivacyThirdPartyConfig{
			Services: []PrivacyThirdPartyService{},
		},
	}
}

// Built-in privacy policy text. Projects may replace these values in source.
const (
	textDataCollection = `**We collect only what is necessary to provide our service:**

**Account Information:**
- Email address (for account recovery and notifications)
- Username (for identification)
- Password (stored securely hashed, never in plain text)

**Usage Information (with consent):**
- Pages visited and features used
- Browser type and device information
- Approximate location (country/region from IP, not precise)

**Technical Information:**
- IP address (for security and abuse prevention)
- Session data (for keeping you logged in)

**We do NOT collect:**
- Payment information (unless explicitly required by the service)
- Precise location data
- Data from other websites or apps
`

	textDataUsage = `**Your data is used solely to:**

- **Provide the service:** Account management, authentication, core functionality
- **Improve the experience:** Performance optimization, bug fixes, feature improvements
- **Ensure security:** Prevent abuse, detect fraud, protect your account
- **Communicate:** Service updates, security alerts, and (with consent) product news

**Your data is NEVER:**
- Sold to third parties
- Used for targeted advertising
- Shared without your explicit consent (except as required by law)
`

	textDataUsageIfSold = `**Your data may be used to:**

- **Provide the service:** Account management, authentication, core functionality
- **Improve the experience:** Performance optimization, bug fixes, feature improvements
- **Ensure security:** Prevent abuse, detect fraud, protect your account
- **Communicate:** Service updates, security alerts, and (with consent) product news
- **Third-party sharing:** Your data may be shared with or sold to third parties for analytics, advertising, or other purposes as described below

**Your rights:**
- You can opt out of data sales via your account privacy settings
- You can request deletion of your data at any time
- See "Your Rights" section below for details
`

	textDataSecurity = `**How we protect your data:**

- All data is stored on our servers (not third-party cloud services unless specified)
- Passwords are hashed using Argon2id (industry-standard, memory-hard algorithm)
- All connections are encrypted (HTTPS/TLS)
- Regular security audits and updates
- Access controls and audit logging for admin actions
`
)

// CacheConfig represents the cache backend settings per AI.md requirements.
// memory works standalone for single-instance mode; valkey/redis is required
// for cluster mode. URL takes precedence over the discrete fields.
type CacheConfig struct {
	// none, memory, valkey, or redis
	Type string `yaml:"type"`
	// Connection URL - takes precedence over host/port/username/password/db
	URL      string `yaml:"url"`
	Host     string `yaml:"host"`
	Port     int    `yaml:"port"`
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	DB       int    `yaml:"db"`
	// Connect over TLS
	TLS bool `yaml:"tls"`
	// Skip TLS certificate verification
	TLSSkipVerify bool `yaml:"tls_skip_verify"`
	// Connection certificates are node-local files under the config ssl directory.
	TLSCA    string `yaml:"tls_ca"`
	TLSCert  string `yaml:"tls_cert"`
	TLSKey   string `yaml:"tls_key"`
	PoolSize int    `yaml:"pool_size"`
	MinIdle  int    `yaml:"min_idle"`
	// Connection timeout
	Timeout string `yaml:"timeout"`
	// Key prefix - must be unique per app
	Prefix string `yaml:"prefix"`
	// Default entry lifetime
	TTL string `yaml:"ttl"`
	// Native Valkey/Redis cluster mode
	Cluster      bool     `yaml:"cluster"`
	ClusterNodes []string `yaml:"cluster_nodes"`
}

// DefaultCacheConfig returns the AI.md requirements cache defaults
func DefaultCacheConfig() CacheConfig {
	return CacheConfig{
		Type:          "memory",
		URL:           "",
		Host:          "localhost",
		Port:          6379,
		Username:      "",
		Password:      "",
		DB:            0,
		TLS:           false,
		TLSSkipVerify: true,
		TLSCA:         "",
		TLSCert:       "",
		TLSKey:        "",
		PoolSize:      10,
		MinIdle:       2,
		Timeout:       "5s",
		Prefix:        "wthr:",
		TTL:           "1h",
		Cluster:       false,
		ClusterNodes:  []string{},
	}
}

// RequiresSharedCache reports whether the configured database or cluster state
// requires a Valkey/Redis backend per AI.md requirements.
func RequiresSharedCache(cfg *AppConfig, clusterEnabled bool) bool {
	if clusterEnabled {
		return true
	}
	if cfg == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Server.Database.Driver)) {
	case "postgres", "mysql", "mariadb", "mssql":
		return true
	default:
		return false
	}
}

// RateLimitConfig represents rate limiting configuration per AI.md requirements.
// Limits are enforced as a sliding window per client IP.
type RateLimitConfig struct {
	// GET and other safe methods
	Read RateLimitBucket `yaml:"read"`
	// POST, PUT, PATCH, DELETE
	Write RateLimitBucket `yaml:"write"`
	// Health endpoints
	Health RateLimitBucket `yaml:"health"`
	// Maximum requests per minute across all buckets
	GlobalBurst int `yaml:"global_burst"`
	// Token reveal, rotation, and restore actions; per IP or authenticated owner.
	Strict RateLimitBucket `yaml:"strict"`
	// Invalid, revoked, or expired Bearer tokens; per IP.
	AuthFailures AuthFailuresConfig `yaml:"auth_failures"`
	FileUpload   RateLimitBucket    `yaml:"file_upload"`
}

// AuthFailuresConfig holds the per-IP, per-token-prefix and server-wide failure budgets.
type AuthFailuresConfig struct {
	RateLimitBucket `yaml:",inline"`
	PrefixRequests  int `yaml:"prefix_requests"`
	GlobalRequests  int `yaml:"global_requests"`
}

// RateLimitBucket represents one sliding-window limit per AI.md requirements
type RateLimitBucket struct {
	Requests int `yaml:"requests"`
	// Window in seconds
	Window int `yaml:"window"`
}

// DefaultRateLimitConfig returns the AI.md requirements rate limit defaults
func DefaultRateLimitConfig() RateLimitConfig {
	return RateLimitConfig{
		Read:        RateLimitBucket{Requests: 120, Window: 60},
		Write:       RateLimitBucket{Requests: 10, Window: 60},
		Health:      RateLimitBucket{Requests: 120, Window: 60},
		GlobalBurst: 240,
		Strict:      RateLimitBucket{Requests: 10, Window: 900},
		AuthFailures: AuthFailuresConfig{
			RateLimitBucket: RateLimitBucket{Requests: 5, Window: 900},
			PrefixRequests:  20,
			GlobalRequests:  1000,
		},
		FileUpload: RateLimitBucket{Requests: 10, Window: 3600},
	}
}
