package config

import (
	cryptorand "crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
)

// WeatherConfig represents weather-specific configuration per AI.md requirements
// DefaultAdminPath is the documented default {admin_path} segment (AI.md requirements).
const DefaultAdminPath = "administration"
const DefaultEmailVerifyTTL = "48h"

type WeatherConfig struct {
	// Number of days for forecast
	ForecastDays int `yaml:"forecast_days"`
	// Weather data update interval (seconds)
	UpdateInterval int `yaml:"update_interval"`
	// Enable location-based weather queries
	LocationSearchEnabled bool `yaml:"location_search_enabled"`
}

// UsersConfig represents user/multi-user settings per AI.md requirements
type UsersConfig struct {
	// Multi-user support enabled
	Enabled bool `yaml:"enabled"`
	// Registration settings
	Registration RegistrationConfig `yaml:"registration"`
	// Additional regular-user names blocked during registration
	UsernameBlocklistExtra []string          `yaml:"username_blocklist_extra"`
	Tokens                 UserTokensConfig  `yaml:"tokens"`
	Profile                UserProfileConfig `yaml:"profile"`
	Auth                   UserAuthConfig    `yaml:"auth"`
	PasswordResetTTL       string            `yaml:"password_reset_ttl"`
}

// UserTokensConfig controls regular-user API token creation and lifetime.
type UserTokensConfig struct {
	Enabled        bool `yaml:"enabled"`
	MaxPerUser     int  `yaml:"max_per_user"`
	ExpirationDays int  `yaml:"expiration_days"`
}

// UserProfileConfig controls the profile fields users may update.
type UserProfileConfig struct {
	AllowAvatar      bool `yaml:"allow_avatar"`
	AllowDisplayName bool `yaml:"allow_display_name"`
	AllowBio         bool `yaml:"allow_bio"`
}

// UserAuthConfig controls regular-user authentication options.
type UserAuthConfig struct {
	Allow2FA *bool `yaml:"allow_2fa"`
}

// RegistrationConfig represents user registration settings per AI.md requirements.
type RegistrationConfig struct {
	// Mode controls whether the public self-registration form is reachable.
	// Per AI.md requirements the only two values are:
	//   open    — public self-register is available (default)
	//   private — no public form; admin invite or direct create still work
	Mode string `yaml:"mode"`
	// RequireEmailVerification requires users to verify email before login.
	RequireEmailVerification bool   `yaml:"require_email_verification"`
	EmailVerifyTTL           string `yaml:"email_verify_ttl"`
	// AllowedDomains restricts public registration to these email domains.
	AllowedDomains []string `yaml:"allowed_domains"`
	// BlockedDomains prevents public registration from these email domains.
	BlockedDomains []string `yaml:"blocked_domains"`
	// InviteExpiration controls the lifetime of administrator-issued user invites.
	InviteExpiration string `yaml:"invite_expiration"`
}

// ServerConfig is the aggregate runtime configuration consumed by the app.
type ServerConfig struct {
	Server ServerSettings `yaml:"server"`
	Web    WebConfig      `yaml:"web"`
	Notify NotifySettings `yaml:"notify"`
	// User/Multi-user settings per AI.md requirements
	Users UsersConfig `yaml:"user"`
	// Weather-specific settings per AI.md requirements
	Weather WeatherConfig `yaml:"weather"`
	Runtime RuntimeConfig `yaml:"-"`
}

// NotifySettings holds the canonical server-wide notification settings.
type NotifySettings struct {
	Email SMTPSettings `yaml:"email"`
}

// SMTPSettings contains the persistent, non-secret SMTP connection settings.
type SMTPSettings struct {
	Host      string `yaml:"smtp_host"`
	Port      int    `yaml:"smtp_port"`
	Username  string `yaml:"smtp_username"`
	Password  string `yaml:"-"`
	TLS       string `yaml:"smtp_tls"`
	FromName  string `yaml:"from_name"`
	FromEmail string `yaml:"from_email"`
}

// RuntimeConfig carries parsed process inputs that are not stored in server.yml.
type RuntimeConfig struct {
	CLI   CLIOptions            `yaml:"-"`
	Paths *paths.AppDirectories `yaml:"-"`
	Build BuildMetadata         `yaml:"-"`
}

// CLIOptions contains flags parsed before server startup.
type CLIOptions struct {
	Help, Version, Status, Debug, I2P, Daemon       bool
	ColorMode, Lang, Mode                           string
	ConfigDir, DataDir, CacheDir, LogDir, BackupDir string
	PIDFile, Address, Port, BaseURL                 string
	Service, Maintenance, Update, Shell             string
	CommandHelp                                     string
	Args                                            []string
	Flags                                           *flag.FlagSet
}

// BuildMetadata is copied from build-time variables into the runtime config.
type BuildMetadata struct {
	Version      string
	CommitID     string
	BuildEpoch   string
	BuildDate    string
	OfficialSite string
}

// AppConfig remains an alias-compatible name for existing callers.
type AppConfig = ServerConfig

// ServerSettings represents the server-specific section of server.yml.
type ServerSettings struct {
	TemplateVersion string               `yaml:"template_version"`
	Output          TerminalOutputConfig `yaml:"output"`
	Update          UpdateConfig         `yaml:"update"`
	// Port: random 64xxx on first run, then persisted
	// int or string (for dual port "8090,8443")
	Port interface{} `yaml:"port"`
	FQDN string      `yaml:"fqdn"`
	// Default: [::]
	Address string `yaml:"address"`
	// production or development
	Mode string `yaml:"mode"`
	// AI.md requirements: operator token is stored in secrets.yml and always uses the adm_ format.
	Token string `yaml:"token"`
	// AI.md requirements: Admin panel URL path (configurable, default: "administration")
	AdminPath string `yaml:"admin_path"`
	// AI.md: API version prefix (default: "v1")
	APIVersion string `yaml:"api_version"`
	// AI.md requirements: URL path prefix for all routes when served under a
	// subpath; reverse-proxy headers take precedence over this value
	BaseURL string `yaml:"baseurl"`
	// PublicOrigin is the trusted origin used to construct activation links.
	PublicOrigin string             `yaml:"public_origin"`
	URLDetection URLDetectionConfig `yaml:"url_detection"`
	// AI.md requirements: optional root /healthz compatibility alias
	Healthz HealthzConfig `yaml:"healthz"`
	// AI.md requirements: server output language ("auto" = detect from LANG/LC_ALL)
	Lang     string         `yaml:"lang"`
	Branding BrandingConfig `yaml:"branding"`
	SEO      SEOConfig      `yaml:"seo"`
	User     string         `yaml:"user"`
	Group    string         `yaml:"group"`
	// bool or string path
	PIDFile       interface{}        `yaml:"pid"`
	Daemonize     bool               `yaml:"daemonize"`
	Admin         AdminConfig        `yaml:"admin"`
	SSL           SSLConfig          `yaml:"ssl"`
	Scheduler     SchedulerConfig    `yaml:"scheduler"`
	RateLimit     RateLimitConfig    `yaml:"rate_limit"`
	Database      DatabaseConfig     `yaml:"database"`
	Cluster       ClusterConfig      `yaml:"cluster"`
	Maintenance   MaintenanceConfig  `yaml:"maintenance"`
	CLI           CLIConfig          `yaml:"cli"`
	Notifications NotificationConfig `yaml:"notifications"`
	Tor           TorConfig          `yaml:"tor"`
	// I2P holds the opt-in I2P eepsite settings per AI.md requirements
	I2P      I2PConfig     `yaml:"i2p"`
	Features FeatureConfig `yaml:"features"`
	GeoIP    GeoIPConfig   `yaml:"geoip"`
	// Security holds project-level at-rest encryption settings per AI.md requirements
	Security SecurityConfig `yaml:"security"`
	// TrustedProxies gates which peers may set forwarded/real-IP headers per AI.md requirements/12
	TrustedProxies TrustedProxiesConfig `yaml:"trusted_proxies"`
	// AI.md requirements: request size and timeout limits
	Limits LimitsConfig `yaml:"limits"`
	// AI.md requirements: response compression
	Compression CompressionConfig `yaml:"compression"`
	// AI.md requirements: admin and user session cookie settings
	Session SessionConfig `yaml:"session"`
	// AI.md requirements: server language settings
	I18n I18nConfig `yaml:"i18n"`
	// AI.md requirements: notification recipient roles
	Contact ContactConfig `yaml:"contact"`
	// AI.md requirements: analytics platform settings
	Tracking TrackingConfig `yaml:"tracking"`
	// AI.md requirements: editable page content and contact-form captcha settings
	Pages PagesConfig `yaml:"pages"`
	// AI.md requirements: privacy disclosure and consent banner settings
	Privacy PrivacyConfig `yaml:"privacy"`
	// AI.md requirements: compliance standards are enabled individually; backup
	// encryption is mandatory whenever any standard is enabled (PART 22).
	Compliance ComplianceConfig `yaml:"compliance"`
	// AI.md requirements: cache backend settings
	Cache CacheConfig `yaml:"cache"`
	// AI.md requirements: Prometheus metrics exposition settings
	Metrics MetricsConfig `yaml:"metrics"`
	// AI.md requirements: audit log rotation and retention policy.
	Logs LogsConfig `yaml:"logs"`
}

type URLDetectionConfig struct {
	Learning     bool   `yaml:"learning" json:"learning"`
	MinSamples   int    `yaml:"min_samples" json:"min_samples"`
	SampleWindow string `yaml:"sample_window" json:"sample_window"`
	LogChanges   bool   `yaml:"log_changes" json:"log_changes"`
	LiveReload   bool   `yaml:"live_reload" json:"live_reload"`
}

func DefaultURLDetectionConfig() URLDetectionConfig {
	return URLDetectionConfig{Learning: true, MinSamples: 3, SampleWindow: "5m", LogChanges: true, LiveReload: true}
}

// Load parses CLI and environment inputs and resolves the host paths without
// reading server.yml. The app loads file-backed settings after root startup.
func Load(args []string) (*ServerConfig, error) {
	_ = os.Unsetenv("CLI_COMMAND_HANDLED")
	options := CLIOptions{}
	arguments := normalizeUpdateFlagArgs(args)
	options.CommandHelp, _ = commandHelp(arguments, "shell", "service", "maintenance", "update")
	flags := flag.NewFlagSet(filepath.Base(os.Args[0]), flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&options.Help, "help", false, "Show this help message")
	flags.BoolVar(&options.Version, "version", false, "Show version information")
	flags.BoolVar(&options.Status, "status", false, "Show server status and health")
	flags.BoolVar(&options.Debug, "debug", false, "Enable debug mode (verbose logging, debug endpoints)")
	flags.BoolVar(&options.I2P, "i2p", false, "Enable the I2P eepsite (opt-in)")
	flags.StringVar(&options.ColorMode, "color", "auto", "Color output: auto, yes, no (default: auto, respects NO_COLOR)")
	flags.StringVar(&options.Lang, "lang", "", "Language for output: auto or a supported code such as en, es, fr, de, it, ar, ja, zh (default: auto)")
	flags.StringVar(&options.Mode, "mode", "", "Application mode: production or development (aliases: prod, dev, devel, debug)")
	flags.StringVar(&options.ConfigDir, "config", "", "Configuration directory")
	flags.StringVar(&options.DataDir, "data", "", "Data directory")
	flags.StringVar(&options.CacheDir, "cache", "", "Cache directory")
	flags.StringVar(&options.LogDir, "log", "", "Log directory")
	flags.StringVar(&options.BackupDir, "backup", "", "Backup directory")
	flags.StringVar(&options.PIDFile, "pid", "", "PID file path")
	flags.StringVar(&options.Address, "address", "", "Listen address")
	flags.StringVar(&options.Port, "port", "", "Listen port (env: PORT)")
	flags.StringVar(&options.BaseURL, "baseurl", "", "URL path prefix (default: /)")
	flags.BoolVar(&options.Daemon, "daemon", false, "Daemonize (detach from terminal, Unix only)")
	flags.StringVar(&options.Service, "service", "", "Service management: start, stop, restart, --install, --uninstall")
	flags.StringVar(&options.Maintenance, "maintenance", "", "Maintenance: backup, restore, update, mode, setup")
	flags.StringVar(&options.Update, "update", "", "Update: check, yes, branch {stable|beta|devel}")
	flags.StringVar(&options.Shell, "shell", "", "Shell integration: completions, init, --help")
	if options.CommandHelp == "" {
		if err := flags.Parse(normalizeShortCLIFlags(arguments)); err != nil {
			return nil, err
		}
	}
	options.Flags = flags
	options.Args = append([]string(nil), flags.Args()...)
	debugFlagSet := false
	flags.Visit(func(parsed *flag.Flag) {
		if parsed.Name == "debug" {
			debugFlagSet = true
		}
	})

	for _, dir := range []struct {
		name  string
		value *string
	}{{"config", &options.ConfigDir}, {"data", &options.DataDir}, {"cache", &options.CacheDir}, {"log", &options.LogDir}, {"backup", &options.BackupDir}} {
		if *dir.value == "" || options.Help || options.Version {
			continue
		}
		safe, err := paths.SafeDirPath(*dir.value)
		if err != nil {
			return nil, fmt.Errorf("invalid --%s value: %w", dir.name, err)
		}
		*dir.value = safe
	}

	setEnv := func(key, value string) error {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("failed to set %s: %w", key, err)
		}
		return nil
	}
	if options.ConfigDir != "" {
		if err := setEnv("CONFIG_DIR", options.ConfigDir); err != nil {
			return nil, err
		}
	}
	if options.Status {
		if err := setEnv("CLI_STATUS_FLAG", "1"); err != nil {
			return nil, err
		}
	}
	if options.Mode != "" {
		if err := setEnv("MODE", options.Mode); err != nil {
			return nil, err
		}
	}
	if debugFlagSet {
		value := "false"
		if options.Debug {
			value = "true"
		}
		if err := setEnv("DEBUG", value); err != nil {
			return nil, err
		}
	}
	for _, override := range []struct{ key, value string }{
		{"PORT", options.Port}, {"LISTEN", options.Address}, {"DATA_DIR", options.DataDir},
		{"CACHE_DIR", options.CacheDir}, {"LOG_DIR", options.LogDir}, {"BACKUP_DIR", options.BackupDir},
		{"PID_FILE", options.PIDFile}, {"BASE_URL", options.BaseURL},
	} {
		if override.value != "" {
			if err := setEnv(override.key, override.value); err != nil {
				return nil, err
			}
		}
	}
	if options.Daemon {
		if err := setEnv("DAEMON", "true"); err != nil {
			return nil, err
		}
	}
	if options.ColorMode != "" {
		if err := setEnv("CLI_COLOR_MODE", options.ColorMode); err != nil {
			return nil, err
		}
	}
	if options.Lang != "" {
		if err := setEnv("CLI_LANG", options.Lang); err != nil {
			return nil, err
		}
	}
	SetI2PCommandLineFlag(options.I2P)

	cfg := &ServerConfig{Runtime: RuntimeConfig{CLI: options}}
	if !options.Help && !options.Version && options.CommandHelp == "" && options.Shell == "" && options.Service == "" && options.Maintenance == "" && options.Update == "" {
		resolved, err := paths.GetAppDirectories()
		if err != nil {
			return nil, fmt.Errorf("resolve application directories: %w", err)
		}
		cfg.Runtime.Paths = resolved
	}
	return cfg, nil
}

func normalizeUpdateFlagArgs(args []string) []string {
	normalized := make([]string, 0, len(args))
	for index, argument := range args {
		if argument == "--update" && (index+1 == len(args) || strings.HasPrefix(args[index+1], "-") && args[index+1] != "--help") {
			normalized = append(normalized, "--update=yes")
			continue
		}
		normalized = append(normalized, argument)
	}
	return normalized
}

func normalizeShortCLIFlags(args []string) []string {
	parsed := append([]string(nil), args...)
	for index, argument := range parsed {
		switch argument {
		case "-h":
			parsed[index] = "--help"
		case "-v":
			parsed[index] = "--version"
		}
	}
	return parsed
}

func commandHelp(args []string, commands ...string) (string, bool) {
	for index := 0; index+1 < len(args); index++ {
		next := args[index+1]
		if next != "--help" && next != "-h" && next != "help" {
			continue
		}
		for _, command := range commands {
			if args[index] == "--"+command {
				return command, true
			}
		}
	}
	return "", false
}

// TerminalOutputConfig controls ANSI color and emoji output for this process.
type TerminalOutputConfig struct {
	Color string `yaml:"color,omitempty"`
	Emoji *bool  `yaml:"emoji,omitempty"`
}

type UpdateConfig struct {
	Branch          string                   `yaml:"branch"`
	AutoInstall     bool                     `yaml:"auto_install"`
	DeferDays       int                      `yaml:"defer_days"`
	CLIMinVersion   string                   `yaml:"cli_min_version"`
	AgentMinVersion string                   `yaml:"agent_min_version"`
	CLIVersions     map[string]UpdateVersion `yaml:"cli_versions"`
	AgentVersions   map[string]UpdateVersion `yaml:"agent_versions"`
}

type UpdateVersion struct {
	Version string `yaml:"version" json:"version"`
	SHA256  string `yaml:"sha256" json:"sha256"`
}

type CLIConfig struct {
	BinaryDownload CLIBinaryDownloadConfig `yaml:"binary_download"`
}

type CLIBinaryDownloadConfig struct {
	Dir         string `yaml:"dir"`
	RequireAuth bool   `yaml:"require_auth"`
}

// MetricsConfig represents the Prometheus exposition settings per AI.md requirements.
// The endpoint is internal-only: it is never proxied to the public internet, and
// bearer tokens gate each consuming service.
type MetricsConfig struct {
	Enabled bool `yaml:"enabled"`
	// Root aliases /metrics at the root of the route tree, which is what
	// Prometheus scrapers expect by default.
	Root MetricsRootConfig `yaml:"root"`
	Auth MetricsAuthConfig `yaml:"auth"`
	// IncludeSystem enables the CPU, memory, and disk metric families.
	IncludeSystem bool `yaml:"include_system"`
	// IncludeRuntime enables the Go runtime metric family.
	IncludeRuntime bool `yaml:"include_runtime"`
	// Loki bounds how much recent log the loki service returns.
	Loki MetricsLokiConfig `yaml:"loki"`
	// DurationBuckets are the histogram buckets for request duration in seconds.
	DurationBuckets []float64 `yaml:"duration_buckets"`
	// SizeBuckets are the histogram buckets for request and response size in bytes.
	SizeBuckets []float64 `yaml:"size_buckets"`
}

// MetricsLokiConfig bounds the loki service response per AI.md requirements.
type MetricsLokiConfig struct {
	Enabled     bool   `yaml:"enabled"`
	Debug       bool   `yaml:"debug"`
	URL         string `yaml:"url"`
	Tenant      string `yaml:"tenant"`
	Environment string `yaml:"environment"`
	MaxEntries  int    `yaml:"max_entries"`
	MaxAge      string `yaml:"max_age"`
}

// MetricsRootConfig controls the root /metrics alias per AI.md requirements.
type MetricsRootConfig struct {
	Enabled bool `yaml:"enabled"`
}

// MetricsAuthConfig holds the per-service bearer tokens that gate the metrics
// endpoint. An empty token disables that service with a 403; AllowUnauthenticated
// skips the check entirely and is only ever safe on a firewalled network.
type MetricsAuthConfig struct {
	AllowUnauthenticated bool              `yaml:"allow_unauthenticated"`
	Tokens               map[string]string `yaml:"tokens"`
}

// DefaultMetricsConfig returns the AI.md requirements defaults.
func DefaultMetricsConfig() MetricsConfig {
	return MetricsConfig{
		Enabled: true,
		Root:    MetricsRootConfig{Enabled: true},
		Auth: MetricsAuthConfig{
			AllowUnauthenticated: false,
			Tokens: map[string]string{
				"prometheus": "",
				"grafana":    "",
				"loki":       "",
			},
		},
		IncludeSystem:  true,
		IncludeRuntime: true,
		Loki: MetricsLokiConfig{
			MaxEntries: 1000,
			MaxAge:     "1h",
		},
		DurationBuckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		SizeBuckets:     []float64{100, 1000, 10000, 100000, 1000000, 10000000},
	}
}

// TrustedProxiesConfig represents the trusted-proxy allow-list per AI.md requirements.
// Private ranges, link-local addresses, and the same /24 as the listen address
// are always trusted with no config; Additional extends that set with public
// upstream proxy IP addresses and CIDR ranges.
type TrustedProxiesConfig struct {
	Additional []string `yaml:"additional"`
	// ClientIPHeader is "auto" (first present of the known headers) or one pinned
	// header name that is the only header read (AI.md requirements "Client IP Detection").
	ClientIPHeader string `yaml:"client_ip_header"`
}

// SecurityConfig represents the server-wide at-rest encryption settings per
// AI.md requirements ("Cryptographic Keys" -> "Server Encryption Key"). This key is
// distinct from the app_secrets table (installation_secret, cookie_signing_key,
// csrf_token_secret) and is used for AES-256-GCM encryption of 2FA/TOTP
// secrets, security report bodies, and any future at-rest encrypted data.
type SecurityConfig struct {
	// EncryptionKey is a base64-encoded 32-byte AES-256-GCM key, generated
	// once on first run and persisted; never regenerated once present.
	EncryptionKey string `yaml:"encryption_key"`
	// EncryptionKeyVersion increments on manual admin-initiated rotation.
	EncryptionKeyVersion int                   `yaml:"encryption_key_version"`
	MFA                  AdminMFAConfig        `yaml:"mfa"`
	Password             PasswordPolicyConfig  `yaml:"password"`
	IPBlock              IPBlockConfig         `yaml:"ip_block"`
	Allowlist            []IPAllowlistEntry    `yaml:"allowlist"`
	Blocklists           BlocklistConfig       `yaml:"blocklists"`
	BreachDetection      BreachDetectionConfig `yaml:"breach_detection"`
	Tokens               SecurityTokensConfig  `yaml:"tokens"`
}

type SecurityTokensConfig struct {
	DefaultExpiry    string `yaml:"default_expiry"`
	MaxExpiry        string `yaml:"max_expiry"`
	RotationReminder string `yaml:"rotation_reminder"`
}

// AdminMFAConfig controls the administrator-wide second-factor policy.
type AdminMFAConfig struct {
	Enabled bool     `yaml:"enabled"`
	Methods []string `yaml:"methods"`
}

// DefaultAdminMFAConfig returns the administrator MFA defaults from AI.md.
func DefaultAdminMFAConfig() AdminMFAConfig {
	return AdminMFAConfig{Methods: []string{"totp"}}
}

// IPBlockConfig controls retention of released and expired IP-block history.
type IPBlockConfig struct {
	HistoryRetentionDays int `yaml:"history_retention_days"`
}

// DefaultIPBlockConfig returns the AI.md IP-block history retention default.
func DefaultIPBlockConfig() IPBlockConfig {
	return IPBlockConfig{HistoryRetentionDays: 90}
}

// PasswordPolicyConfig controls password creation and replacement requirements.
type PasswordPolicyConfig struct {
	MinLength        int  `yaml:"min_length"`
	RequireUppercase bool `yaml:"require_uppercase"`
	RequireLowercase bool `yaml:"require_lowercase"`
	RequireNumber    bool `yaml:"require_number"`
	RequireSpecial   bool `yaml:"require_special"`
	MaxAgeDays       int  `yaml:"max_age_days"`
	HistoryCount     int  `yaml:"history_count"`
}

// DefaultPasswordPolicyConfig returns the password policy defaults from AI.md.
func DefaultPasswordPolicyConfig() PasswordPolicyConfig {
	return PasswordPolicyConfig{MinLength: 8}
}

// EffectivePasswordPolicy applies compliance minimums without weakening stricter settings.
func EffectivePasswordPolicy(policy PasswordPolicyConfig, compliance ComplianceConfig) PasswordPolicyConfig {
	if policy.MinLength < 8 {
		policy.MinLength = 8
	}
	if compliance.HIPAA || compliance.SOC2 || compliance.PCIDSS {
		if policy.MinLength < 12 {
			policy.MinLength = 12
		}
		policy.RequireUppercase = true
		policy.RequireLowercase = true
		policy.RequireNumber = true
		policy.RequireSpecial = true
		if policy.MaxAgeDays < 90 {
			policy.MaxAgeDays = 90
		}
		if policy.HistoryCount < 12 {
			policy.HistoryCount = 12
		}
	}
	return policy
}

type BreachDetectionConfig struct {
	BruteForce             BruteForceDetectionConfig         `yaml:"brute_force"`
	CredentialStuffing     CredentialStuffingDetectionConfig `yaml:"credential_stuffing"`
	UnusualAccess          UnusualAccessDetectionConfig      `yaml:"unusual_access"`
	MassExport             MassExportDetectionConfig         `yaml:"mass_export"`
	APIAbuse               APIAbuseDetectionConfig           `yaml:"api_abuse"`
	AutoBlockIP            bool                              `yaml:"auto_block_ip"`
	AutoInvalidateSessions bool                              `yaml:"auto_invalidate_sessions"`
	AutoAlertAdmin         bool                              `yaml:"auto_alert_admin"`
	AutoAlertUser          bool                              `yaml:"auto_alert_user"`
}

type BruteForceDetectionConfig struct {
	Attempts      int    `yaml:"attempts"`
	Window        string `yaml:"window"`
	BlockDuration string `yaml:"block_duration"`
}
type CredentialStuffingDetectionConfig struct {
	Attempts int    `yaml:"attempts"`
	Window   string `yaml:"window"`
}
type UnusualAccessDetectionConfig struct {
	NewCountryAlert bool `yaml:"new_country_alert"`
	NewDeviceAlert  bool `yaml:"new_device_alert"`
}
type MassExportDetectionConfig struct {
	Threshold int    `yaml:"threshold"`
	Window    string `yaml:"window"`
}
type APIAbuseDetectionConfig struct {
	Multiplier int `yaml:"multiplier"`
}

func DefaultBreachDetectionConfig() BreachDetectionConfig {
	return BreachDetectionConfig{
		BruteForce:         BruteForceDetectionConfig{Attempts: 10, Window: "5m", BlockDuration: "1h"},
		CredentialStuffing: CredentialStuffingDetectionConfig{Attempts: 50, Window: "10m"},
		UnusualAccess:      UnusualAccessDetectionConfig{NewCountryAlert: true, NewDeviceAlert: true},
		MassExport:         MassExportDetectionConfig{Threshold: 10, Window: "1h"},
		APIAbuse:           APIAbuseDetectionConfig{Multiplier: 10},
		AutoBlockIP:        true, AutoInvalidateSessions: true, AutoAlertAdmin: true, AutoAlertUser: true,
	}
}

// BlocklistConfig controls external IP and domain lists per AI.md requirements.
type BlocklistConfig struct {
	Enabled       bool                    `yaml:"enabled" json:"enabled"`
	AutoUpdate    bool                    `yaml:"auto_update" json:"auto_update"`
	Action        string                  `yaml:"action" json:"action"`
	RejectMessage string                  `yaml:"reject_message,omitempty" json:"reject_message,omitempty"`
	LogBlocked    bool                    `yaml:"log_blocked" json:"log_blocked"`
	ExtraSources  []BlocklistSourceConfig `yaml:"extra_sources" json:"extra_sources"`
}

// BlocklistSourceConfig is one operator-managed list source.
type BlocklistSourceConfig struct {
	ID      string `yaml:"id" json:"id"`
	Type    string `yaml:"type" json:"type"`
	URL     string `yaml:"url" json:"url"`
	Format  string `yaml:"format" json:"format"`
	Enabled bool   `yaml:"enabled" json:"enabled"`
}

// DefaultBlocklistConfig returns the required enforcement defaults.
func DefaultBlocklistConfig() BlocklistConfig {
	return BlocklistConfig{Enabled: true, AutoUpdate: true, Action: "reject", LogBlocked: true, ExtraSources: []BlocklistSourceConfig{}}
}

type IPAllowlistEntry struct {
	CIDR        string `yaml:"cidr"`
	Description string `yaml:"description"`
}

type GeoIPConfig struct {
	DenyCountries       []string            `yaml:"deny_countries"`
	AllowCountries      []string            `yaml:"allow_countries"`
	UnknownBehavior     string              `yaml:"unknown_behavior"`
	TorBehavior         string              `yaml:"tor_behavior"`
	ContentRestrictions map[string][]string `yaml:"content_restrictions"`
	Presets             map[string][]string `yaml:"presets"`
}

func DefaultGeoIPConfig() GeoIPConfig {
	return GeoIPConfig{
		DenyCountries:       []string{},
		AllowCountries:      []string{},
		UnknownBehavior:     "allow",
		TorBehavior:         "allow",
		ContentRestrictions: map[string][]string{},
		Presets:             map[string][]string{},
	}
}

func (c GeoIPConfig) BlocksCountry(country string) bool {
	country = strings.ToUpper(strings.TrimSpace(country))
	if country == "" {
		return false
	}
	if len(c.AllowCountries) > 0 {
		return !containsCountry(c.AllowCountries, country)
	}
	return containsCountry(c.DenyCountries, country)
}

func (c GeoIPConfig) BlocksUnknown() bool {
	return strings.EqualFold(strings.TrimSpace(c.UnknownBehavior), "block")
}

func (c GeoIPConfig) BlocksTor() bool {
	return strings.EqualFold(strings.TrimSpace(c.TorBehavior), "block")
}

func containsCountry(countries []string, country string) bool {
	for _, candidate := range countries {
		if strings.EqualFold(strings.TrimSpace(candidate), country) {
			return true
		}
	}
	return false
}

// AdminConfig represents admin panel configuration per AI.md requirements
type AdminConfig struct {
	Email string `yaml:"email"`
	// Note: username, password, and token stored in database, not config file
}

// SSLConfig represents SSL/TLS configuration per AI.md requirements
type SSLConfig struct {
	Enabled bool `yaml:"enabled"`
	// Manual cert path (optional)
	Cert string `yaml:"cert"`
	// Manual key path (optional)
	Key string `yaml:"key"`
	// TLS1.2, TLS1.3
	MinVersion  string            `yaml:"min_version"`
	LetsEncrypt LetsEncryptConfig `yaml:"letsencrypt"`
}

// LetsEncryptConfig represents Let's Encrypt configuration per AI.md requirements
type LetsEncryptConfig struct {
	Enabled bool     `yaml:"enabled"`
	Email   string   `yaml:"email"`
	Domains []string `yaml:"domains"`
	// http-01, tls-alpn-01, dns-01
	Challenge string `yaml:"challenge"`
	// Use staging server for testing
	Staging bool `yaml:"staging"`
	// DNSProvider is the lego provider name used for the dns-01 challenge, e.g. cloudflare
	DNSProvider string `yaml:"-"`
	// DNSCredentials is one flat map of the provider's lego environment variable names to values;
	// values are stored as enc:v1: AES-256-GCM ciphertext (AI.md requirements)
	DNSCredentials map[string]string `yaml:"-"`
}

func (cfg *LetsEncryptConfig) UnmarshalYAML(node *yaml.Node) error {
	var stored struct {
		Enabled   bool     `yaml:"enabled"`
		Email     string   `yaml:"email"`
		Domains   []string `yaml:"domains"`
		Challenge string   `yaml:"challenge"`
		Staging   bool     `yaml:"staging"`
		DNS       struct {
			Provider    string            `yaml:"provider"`
			Credentials map[string]string `yaml:"credentials"`
		} `yaml:"dns"`
	}
	if err := node.Decode(&stored); err != nil {
		return err
	}
	cfg.Enabled = stored.Enabled
	cfg.Email = stored.Email
	cfg.Domains = stored.Domains
	cfg.Challenge = stored.Challenge
	cfg.Staging = stored.Staging
	cfg.DNSProvider = stored.DNS.Provider
	cfg.DNSCredentials = stored.DNS.Credentials
	return nil
}

func (cfg LetsEncryptConfig) MarshalYAML() (any, error) {
	return struct {
		Enabled   bool     `yaml:"enabled"`
		Email     string   `yaml:"email"`
		Domains   []string `yaml:"domains"`
		Challenge string   `yaml:"challenge"`
		Staging   bool     `yaml:"staging"`
		DNS       struct {
			Provider    string            `yaml:"provider"`
			Credentials map[string]string `yaml:"credentials"`
		} `yaml:"dns"`
	}{
		Enabled: cfg.Enabled, Email: cfg.Email, Domains: cfg.Domains,
		Challenge: cfg.Challenge, Staging: cfg.Staging,
		DNS: struct {
			Provider    string            `yaml:"provider"`
			Credentials map[string]string `yaml:"credentials"`
		}{Provider: cfg.DNSProvider, Credentials: cfg.DNSCredentials},
	}, nil
}

// DatabaseConfig represents database configuration per AI.md requirements
type DatabaseConfig struct {
	// file, sqlite, libsql/turso, postgres, mysql, mariadb, mssql
	Driver string `yaml:"driver"`
	// URL takes precedence over the discrete connection fields.
	URL string `yaml:"url"`
	// For remote databases
	Host string `yaml:"host"`
	// For remote databases
	Port int `yaml:"port"`
	// Database name
	Name string `yaml:"name"`
	// For remote databases
	Username string `yaml:"username"`
	// For remote databases
	Password string `yaml:"password"`
	// For PostgreSQL
	SSLMode string `yaml:"sslmode"`
	// Connection certificates are node-local files under the config ssl directory.
	SSLCA   string `yaml:"ssl_ca"`
	SSLCert string `yaml:"ssl_cert"`
	SSLKey  string `yaml:"ssl_key"`
	// Replicas are node-local copies populated from the shared primary (AI.md requirements/10).
	Replicas []DatabaseReplicaConfig `yaml:"replicas"`
	// Sync configures primary-to-replica change delivery for Mixed Mode.
	Sync DatabaseSyncConfig `yaml:"sync"`
	// Cache configures the always-on local SQLite mirror for remote databases.
	Cache DatabaseMirrorConfig `yaml:"cache"`
}

// DatabaseMirrorConfig controls the local SQLite mirror of a remote primary.
type DatabaseMirrorConfig struct {
	Path         string `yaml:"path"`
	SyncInterval string `yaml:"sync_interval"`
	MaxAge       string `yaml:"max_age"`
}

// DefaultDatabaseMirrorConfig returns the AI.md requirements mirror defaults.
func DefaultDatabaseMirrorConfig() DatabaseMirrorConfig {
	return DatabaseMirrorConfig{
		Path:         "{data_dir}/db/cache.db",
		SyncInterval: "30s",
		MaxAge:       "1h",
	}
}

// DatabaseReplicaConfig describes one node-local Mixed Mode destination.
type DatabaseReplicaConfig struct {
	Name     string `yaml:"name"`
	Driver   string `yaml:"driver"`
	URL      string `yaml:"url"`
	ReadOnly bool   `yaml:"read_only"`
	Sync     *bool  `yaml:"sync,omitempty"`
}

// DatabaseSyncConfig controls change-event delivery from the primary.
type DatabaseSyncConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Interval string `yaml:"interval"`
}

// ClusterConfig stores this node's cluster identity in server.yml.
type ClusterConfig struct {
	NodeID      string `yaml:"node_id,omitempty"`
	DisplayName string `yaml:"display_name,omitempty"`
	PublicURL   string `yaml:"public_url,omitempty"`
	PruneAfter  string `yaml:"prune_after,omitempty"`
}

// ClusterPruneAfter returns the validated shared stale-node retention period.
func ClusterPruneAfter() time.Duration {
	value := "1h"
	if cfg := GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Server.Cluster.PruneAfter) != "" {
		value = strings.TrimSpace(cfg.Server.Cluster.PruneAfter)
	}
	duration, ok := parseClusterPruneAfter(value)
	if !ok {
		return time.Hour
	}
	return duration
}

func parseClusterPruneAfter(value string) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "0" {
		return 0, true
	}
	if value == "" {
		return 0, false
	}
	unit := value[len(value)-1]
	if unit == 'd' || unit == 'D' {
		number, err := strconv.ParseFloat(strings.TrimSpace(value[:len(value)-1]), 64)
		if err != nil || number <= 0 {
			return 0, false
		}
		duration := time.Duration(number * float64(24*time.Hour))
		return duration, duration >= time.Minute
	}
	if unit >= '0' && unit <= '9' {
		number, err := strconv.ParseFloat(value, 64)
		if err != nil || number <= 0 {
			return 0, false
		}
		duration := time.Duration(number * float64(time.Hour))
		return duration, duration >= time.Minute
	}
	duration, err := time.ParseDuration(value)
	return duration, err == nil && duration >= time.Minute
}

// MaintenanceConfig represents maintenance mode configuration per AI.md requirements
type MaintenanceConfig struct {
	SelfHealing SelfHealingConfig `yaml:"self_healing"`
	Cleanup     CleanupConfig     `yaml:"cleanup"`
	Notify      NotifyConfig      `yaml:"notify"`
	Backup      BackupConfig      `yaml:"backup"`
}

// SelfHealingConfig represents self-healing settings per AI.md requirements
type SelfHealingConfig struct {
	// RetryInterval is the delay between recovery attempts.
	RetryInterval string `yaml:"retry_interval"`
	// 0 = unlimited
	MaxAttempts int `yaml:"max_attempts"`
}

// CleanupConfig represents auto-cleanup thresholds per AI.md requirements
type CleanupConfig struct {
	// Start cleanup when disk > X% full
	DiskThreshold int `yaml:"disk_threshold"`
	// Delete logs older than X days
	LogRetentionDays int `yaml:"log_retention_days"`
	// Keep last X backups
	BackupKeepCount int `yaml:"backup_keep_count"`
}

// NotifyConfig represents maintenance notification settings per AI.md requirements
type NotifyConfig struct {
	// Notify when entering maintenance mode
	OnEnter bool `yaml:"on_enter"`
	// Notify when exiting maintenance mode
	OnExit bool `yaml:"on_exit"`
}

// BackupConfig represents backup settings per AI.md requirements
type BackupConfig struct {
	Encryption BackupEncryptionConfig `yaml:"encryption"`
}

// BackupEncryptionConfig represents backup encryption settings per AI.md requirements
type BackupEncryptionConfig struct {
	// true if password was set during setup
	Enabled bool `yaml:"enabled"`
	// Optional password hint (e.g., "First pet's name + year")
	Hint string `yaml:"hint"`
	// Password is NEVER stored - derived on-demand
}

// HealthzConfig represents health endpoint configuration per AI.md requirements
type HealthzConfig struct {
	// Optional root /healthz compatibility alias
	Root HealthzRootConfig `yaml:"root"`
}

// HealthzRootConfig controls the optional root /healthz alias per AI.md requirements
type HealthzRootConfig struct {
	// When true the same handler as /server/healthz is also mounted at /healthz
	Enabled bool `yaml:"enabled"`
}

// BrandingConfig represents branding configuration per AI.md requirements
type BrandingConfig struct {
	Title       string                `yaml:"title"`
	Tagline     string                `yaml:"tagline"`
	Description string                `yaml:"description"`
	Favicon     string                `yaml:"favicon"`
	Logo        string                `yaml:"logo"`
	Content     BrandingContentConfig `yaml:"content"`
}

// BrandingContentConfig holds operator-authored public-page fragments.
type BrandingContentConfig struct {
	Header  OperatorPageContentConfig `yaml:"header"`
	About   OperatorPageContentConfig `yaml:"about"`
	Privacy OperatorPageContentConfig `yaml:"privacy"`
	Footer  OperatorPageContentConfig `yaml:"footer"`
	Terms   OperatorPageContentConfig `yaml:"terms"`
}

// OperatorPageContentConfig stores one sanitized operator-authored page entry.
// Body accepts either one string or a map of language codes to strings.
type OperatorPageContentConfig struct {
	Format string      `yaml:"format" json:"format"`
	Body   interface{} `yaml:"body" json:"body"`
}

// SEOConfig represents SEO configuration per AI.md requirements
type SEOConfig struct {
	// Array of keywords
	Keywords []string `yaml:"keywords"`
	// Author/organization name
	Author string `yaml:"author"`
	// OpenGraph image URL for social sharing
	OGImage string `yaml:"og_image"`
	// Twitter @handle for cards
	TwitterHandle  string            `yaml:"twitter_handle"`
	TitleSeparator string            `yaml:"title_separator"`
	MetaTags       map[string]string `yaml:"meta_tags"`
	Canonical      string            `yaml:"canonical"`
	Noindex        bool              `yaml:"noindex"`
	OpenGraph      OpenGraphConfig   `yaml:"opengraph"`
	Twitter        TwitterCardConfig `yaml:"twitter"`
	// Site verification codes per AI.md requirements
	Verification VerificationConfig `yaml:"verification"`
	// Sitemap protocol limits per AI.md requirements
	Sitemap SitemapConfig `yaml:"sitemap"`
	// Syndication feeds (/feed.xml and /rss.xml) per AI.md requirements
	Feed FeedConfig `yaml:"feed"`
}

// OpenGraphConfig controls generated OpenGraph metadata.
type OpenGraphConfig struct {
	Enabled  bool   `yaml:"enabled"`
	Type     string `yaml:"type"`
	SiteName string `yaml:"site_name"`
}

// TwitterCardConfig controls generated Twitter card metadata.
type TwitterCardConfig struct {
	Enabled bool   `yaml:"enabled"`
	Card    string `yaml:"card"`
	Creator string `yaml:"creator"`
}

// SitemapConfig holds the sitemap.xml limits per AI.md requirements. The sitemap
// itself is always served; there is no setting that turns it off.
type SitemapConfig struct {
	// Sitemap protocol limit
	MaxURLs int `yaml:"max_urls"`
	// Include image URLs
	IncludeImages bool `yaml:"include_images"`
}

// FeedConfig holds the /feed.xml and /rss.xml settings per AI.md requirements.
// The feeds are always served; there is no setting that turns them off.
type FeedConfig struct {
	// Entries per feed; range 1-200
	MaxItems int `yaml:"max_items"`
	// Channel/feed title; default is the application name
	Title string `yaml:"title"`
}

// VerificationConfig holds site verification codes per AI.md requirements
type VerificationConfig struct {
	Google    string                `yaml:"google"`
	Bing      string                `yaml:"bing"`
	Yandex    string                `yaml:"yandex"`
	Baidu     string                `yaml:"baidu"`
	Pinterest string                `yaml:"pinterest"`
	Facebook  string                `yaml:"facebook"`
	Custom    []VerificationMetaTag `yaml:"custom"`
}

// VerificationMetaTag is a validated custom site-verification meta tag.
type VerificationMetaTag struct {
	Name     string `yaml:"name"`
	Property string `yaml:"property"`
	Content  string `yaml:"content"`
}

// NotificationConfig represents notification settings per AI.md requirements
type NotificationConfig struct {
	Enabled          bool                            `yaml:"enabled"`
	EmailEnabled     bool                            `yaml:"email_enabled"`
	WebhookEnabled   bool                            `yaml:"webhook_enabled"`
	BackupSuccess    bool                            `yaml:"backup_success"`
	BackupFailure    bool                            `yaml:"backup_failure"`
	SSLExpiring      bool                            `yaml:"ssl_expiring"`
	SSLExpiringDays  int                             `yaml:"ssl_expiring_days"`
	SSLRenewalFailed bool                            `yaml:"ssl_renewal_failed"`
	SecurityAlerts   bool                            `yaml:"security_alerts"`
	UpdateAvailable  bool                            `yaml:"update_available"`
	WebUI            NotificationWebUIConfig         `yaml:"webui"`
	DatabaseError    DatabaseErrorNotificationConfig `yaml:"database_error"`
	DiskLow          DiskLowNotificationConfig       `yaml:"disk_low"`
}

// NotificationWebUIConfig controls site-wide Web UI notification presentation.
type NotificationWebUIConfig struct {
	Duration        int `yaml:"duration"`
	WarningDuration int `yaml:"warning_duration"`
}

// DefaultNotificationWebUIConfig returns the documented toast timing defaults.
func DefaultNotificationWebUIConfig() NotificationWebUIConfig {
	return NotificationWebUIConfig{Duration: 3, WarningDuration: 5}
}

// DatabaseErrorNotificationConfig controls the scheduled database health alert.
type DatabaseErrorNotificationConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Failures      int    `yaml:"failures"`
	CheckInterval string `yaml:"check_interval"`
	Repeat        string `yaml:"repeat"`
}

// DiskLowNotificationConfig controls the scheduled low disk space alert.
type DiskLowNotificationConfig struct {
	Enabled          bool   `yaml:"enabled"`
	ThresholdPercent int    `yaml:"threshold_percent"`
	CheckInterval    string `yaml:"check_interval"`
	Repeat           string `yaml:"repeat"`
}

// WebConfig represents web-specific configuration per AI.md requirements
// WebConfig represents web interface configuration
type WebConfig struct {
	UI            UIConfig            `yaml:"ui"`
	Headers       WebHeadersConfig    `yaml:"headers"`
	LLMS          LLMSConfig          `yaml:"llms"`
	Reports       WebReportsConfig    `yaml:"reports"`
	Announcements AnnouncementsConfig `yaml:"announcements"`
	Security      WebSecurityConfig   `yaml:"security"`
	CSP           WebCSPConfig        `yaml:"csp"`
	// CORS setting: "*" (unset, resolution continues), "" (off), or comma-separated origins
	CORS string `yaml:"cors"`
	// CSRF protection for the frontend (AI.md requirements)
	CSRF CSRFConfig `yaml:"csrf"`
	// robots.txt allow and deny paths per AI.md requirements
	Robots RobotsConfig `yaml:"robots"`
	// Custom security.txt content
	SecurityTxt string `yaml:"security_txt"`
	// Custom favicon URL (empty = use embedded default)
	FaviconURL string `yaml:"favicon_url"`
}

// WebHeadersConfig controls browser data clearing after account and consent changes.
type WebHeadersConfig struct {
	ClearSiteDataOnLogout            bool    `yaml:"clear_site_data_on_logout"`
	ClearSiteDataOnAccountDelete     bool    `yaml:"clear_site_data_on_account_delete"`
	ClearSiteDataOnConsentWithdrawal bool    `yaml:"clear_site_data_on_consent_withdrawal"`
	ClearSiteDataExecutionContexts   bool    `yaml:"clear_site_data_execution_contexts"`
	NELEnabled                       bool    `yaml:"nel_enabled"`
	NELMaxAgeSeconds                 int     `yaml:"nel_max_age_seconds"`
	NELIncludeSubdomains             bool    `yaml:"nel_include_subdomains"`
	NELSampleRate                    float64 `yaml:"nel_sample_rate"`
}

// WebSecurityConfig stores generated security discovery inputs.
type WebSecurityConfig struct {
	ReportURL  string   `yaml:"report_url"`
	Keyservers []string `yaml:"keyservers"`
	Expires    string   `yaml:"expires"`
}

// AnnouncementsConfig contains operator-authored banners shown across the UI.
type AnnouncementsConfig struct {
	Enabled  bool                 `yaml:"enabled" json:"enabled"`
	Messages []AnnouncementConfig `yaml:"messages" json:"messages"`
}

// AnnouncementConfig is one time-bounded operator announcement.
type AnnouncementConfig struct {
	ID          string `yaml:"id" json:"id"`
	Type        string `yaml:"type" json:"type"`
	Title       string `yaml:"title" json:"title"`
	Message     string `yaml:"message" json:"message"`
	Start       string `yaml:"start" json:"start"`
	End         string `yaml:"end" json:"end"`
	Dismissible bool   `yaml:"dismissible" json:"dismissible"`
}

// WebReportsConfig controls the shared per-IP public browser report bucket.
type WebReportsConfig struct {
	RateLimitPerMinute  int `yaml:"rate_limit_per_minute"`
	RateLimitPerIPBurst int `yaml:"rate_limit_per_ip_burst"`
}

// WebCSPConfig controls CSP report submission and sampling.
type WebCSPConfig struct {
	ReportsEnabled    bool    `yaml:"reports_enabled"`
	ReportsSampleRate float64 `yaml:"reports_sample_rate"`
}

type LLMSConfig struct {
	Enabled          bool     `yaml:"enabled"`
	IncludeEndpoints bool     `yaml:"include_endpoints"`
	IncludeSchemas   bool     `yaml:"include_schemas"`
	CustomSections   []string `yaml:"custom_sections"`
}

// UIConfig represents UI configuration per AI.md requirements
type UIConfig struct {
	// dark, light, auto
	Theme  string `yaml:"theme"`
	Accent string `yaml:"accent"`
}

// TorConfig represents Tor hidden service configuration per AI.md requirements
type TorConfig struct {
	Enabled                   bool   `yaml:"enabled" json:"enabled"`
	OnionAddr                 string `yaml:"onion_addr" json:"onion_addr"`
	Binary                    string `yaml:"binary" json:"binary"`
	Expose                    bool   `yaml:"expose" json:"expose"`
	ContactEmail              string `yaml:"contact_email" json:"contact_email"`
	UseNetwork                bool   `yaml:"use_network" json:"use_network"`
	AllowUserPreference       bool   `yaml:"allow_user_preference" json:"allow_user_preference"`
	MaxCircuits               int    `yaml:"max_circuits" json:"max_circuits"`
	StartupTimeout            int    `yaml:"startup_timeout" json:"startup_timeout"`
	CircuitTimeout            int    `yaml:"circuit_timeout" json:"circuit_timeout"`
	BootstrapTimeout          int    `yaml:"bootstrap_timeout" json:"bootstrap_timeout"`
	SafeLogging               bool   `yaml:"safe_logging" json:"safe_logging"`
	MaxStreamsPerCircuit      int    `yaml:"max_streams_per_circuit" json:"max_streams_per_circuit"`
	CloseCircuitOnStreamLimit bool   `yaml:"close_circuit_on_stream_limit" json:"close_circuit_on_stream_limit"`
	BandwidthRate             string `yaml:"bandwidth_rate" json:"bandwidth_rate"`
	BandwidthBurst            string `yaml:"bandwidth_burst" json:"bandwidth_burst"`
	MaxMonthlyBandwidth       string `yaml:"max_monthly_bandwidth" json:"max_monthly_bandwidth"`
	NumIntroPoints            int    `yaml:"num_intro_points" json:"num_intro_points"`
	VirtualPort               int    `yaml:"virtual_port" json:"virtual_port"`
}

// DefaultTorConfig returns the documented Tor daemon settings.
func DefaultTorConfig() TorConfig {
	return TorConfig{
		Enabled: true, Expose: false, AllowUserPreference: true, MaxCircuits: 32, StartupTimeout: 60,
		CircuitTimeout: 60, BootstrapTimeout: 180, SafeLogging: true,
		MaxStreamsPerCircuit: 100, CloseCircuitOnStreamLimit: true,
		BandwidthRate: "1 MB", BandwidthBurst: "2 MB", MaxMonthlyBandwidth: "100 GB",
		NumIntroPoints: 3, VirtualPort: 80,
	}
}

// FeatureConfig represents feature toggles per AI.md requirements
type FeatureConfig struct {
	Earthquakes   bool `yaml:"earthquakes"`
	Hurricanes    bool `yaml:"hurricanes"`
	MoonPhases    bool `yaml:"moon_phases"`
	SevereWeather bool `yaml:"severe_weather"`
	AuditLog      bool `yaml:"audit_log"`
	// I2P mirrors server.i2p.enabled so feature-list surfaces can gate on it
	// without reaching into the transport config per AI.md requirements
	I2P bool `yaml:"i2p"`
}

// I2PConfig holds I2P eepsite configuration per AI.md requirements.
// Unlike Tor (auto-enabled when the binary is found), I2P is strictly opt-in:
// no provider is contacted and no port is allocated unless Enabled is true.
type I2PConfig struct {
	// OPT-IN: I2P eepsite is created only when Enabled is true
	Enabled bool `yaml:"enabled" json:"enabled"`
	// Publish the .b32.i2p address on public surfaces; defaults to false.
	Expose bool `yaml:"expose" json:"expose"`
	// i2pd binary path (empty = auto-detect); a found binary selects Model A
	Binary string `yaml:"binary" json:"binary"`
	// SAM bridge address for Model B, used only when no i2pd binary is found
	SAMAddress string `yaml:"sam_address" json:"sam_address"`
	// Virtual port the eepsite listens on, 1-65535, default 80
	VirtualPort int `yaml:"virtual_port" json:"virtual_port"`
	// Inbound tunnel hop count, 0-7, default 3
	InboundLength int `yaml:"inbound_length" json:"inbound_length"`
	// Outbound tunnel hop count, 0-7, default 3
	OutboundLength int `yaml:"outbound_length" json:"outbound_length"`
	// Parallel inbound tunnels, 1-16, default 5
	InboundQuantity int `yaml:"inbound_quantity" json:"inbound_quantity"`
	// Parallel outbound tunnels, 1-16, default 5
	OutboundQuantity int `yaml:"outbound_quantity" json:"outbound_quantity"`
	// SAM/destination signature type, 7 = EdDSA-SHA512-Ed25519
	SignatureType int `yaml:"signature_type" json:"signature_type"`
	// Seconds to wait for the destination and tunnels to become ready, 30-600
	BootstrapTimeout int `yaml:"bootstrap_timeout" json:"bootstrap_timeout"`
}

// DefaultI2PConfig returns the default (disabled) I2P configuration per AI.md requirements
func DefaultI2PConfig() I2PConfig {
	return I2PConfig{
		Enabled:          false,
		Expose:           false,
		Binary:           "",
		SAMAddress:       "127.0.0.1:7656",
		VirtualPort:      80,
		InboundLength:    3,
		OutboundLength:   3,
		InboundQuantity:  5,
		OutboundQuantity: 5,
		SignatureType:    7,
		BootstrapTimeout: 300,
	}
}

// ValidationError describes a single rejected configuration field
type ValidationError struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// Error implements the error interface so a single ValidationError can be
// returned directly from update handlers
func (e ValidationError) Error() string {
	return e.Field + ": " + e.Message
}

// i2pSignatureTypes lists the destination signature types the eepsite accepts
// per AI.md requirements (0 = DSA-SHA1 legacy, 7 = EdDSA-SHA512-Ed25519)
var i2pSignatureTypes = []int{0, 7}

// ValidateI2PConfig validates all I2P settings before saving per AI.md requirements
func ValidateI2PConfig(cfg *I2PConfig) []ValidationError {
	var errs []ValidationError
	if cfg == nil {
		return []ValidationError{{Field: "i2p", Message: "configuration is missing"}}
	}
	if cfg.VirtualPort < 1 || cfg.VirtualPort > 65535 {
		errs = append(errs, ValidationError{Field: "virtual_port", Message: "must be between 1 and 65535"})
	}
	if cfg.InboundLength < 0 || cfg.InboundLength > 7 {
		errs = append(errs, ValidationError{Field: "inbound_length", Message: "must be between 0 and 7"})
	}
	if cfg.OutboundLength < 0 || cfg.OutboundLength > 7 {
		errs = append(errs, ValidationError{Field: "outbound_length", Message: "must be between 0 and 7"})
	}
	if cfg.InboundQuantity < 1 || cfg.InboundQuantity > 16 {
		errs = append(errs, ValidationError{Field: "inbound_quantity", Message: "must be between 1 and 16"})
	}
	if cfg.OutboundQuantity < 1 || cfg.OutboundQuantity > 16 {
		errs = append(errs, ValidationError{Field: "outbound_quantity", Message: "must be between 1 and 16"})
	}
	validSignature := false
	for _, allowed := range i2pSignatureTypes {
		if cfg.SignatureType == allowed {
			validSignature = true
			break
		}
	}
	if !validSignature {
		errs = append(errs, ValidationError{Field: "signature_type", Message: "must be 0 or 7"})
	}
	if cfg.BootstrapTimeout < 30 || cfg.BootstrapTimeout > 600 {
		errs = append(errs, ValidationError{Field: "bootstrap_timeout", Message: "must be between 30 and 600 seconds"})
	}
	if strings.TrimSpace(cfg.SAMAddress) != "" {
		if _, _, err := net.SplitHostPort(strings.TrimSpace(cfg.SAMAddress)); err != nil {
			errs = append(errs, ValidationError{Field: "sam_address", Message: "must be a host:port address"})
		}
	}
	return errs
}

// NormalizeI2PConfig replaces out-of-range or empty I2P values with their
// defaults. AI.md requirements forbids failing startup on a bad config value, so
// every rejected field silently falls back instead of erroring.
func NormalizeI2PConfig(cfg *I2PConfig) {
	if cfg == nil {
		return
	}
	defaults := DefaultI2PConfig()
	if strings.TrimSpace(cfg.SAMAddress) == "" {
		cfg.SAMAddress = defaults.SAMAddress
	}
	if cfg.VirtualPort < 1 || cfg.VirtualPort > 65535 {
		cfg.VirtualPort = defaults.VirtualPort
	}
	if cfg.InboundLength < 0 || cfg.InboundLength > 7 {
		cfg.InboundLength = defaults.InboundLength
	}
	if cfg.OutboundLength < 0 || cfg.OutboundLength > 7 {
		cfg.OutboundLength = defaults.OutboundLength
	}
	if cfg.InboundQuantity < 1 || cfg.InboundQuantity > 16 {
		cfg.InboundQuantity = defaults.InboundQuantity
	}
	if cfg.OutboundQuantity < 1 || cfg.OutboundQuantity > 16 {
		cfg.OutboundQuantity = defaults.OutboundQuantity
	}
	validSignature := false
	for _, allowed := range i2pSignatureTypes {
		if cfg.SignatureType == allowed {
			validSignature = true
			break
		}
	}
	if !validSignature {
		cfg.SignatureType = defaults.SignatureType
	}
	if cfg.BootstrapTimeout < 30 || cfg.BootstrapTimeout > 600 {
		cfg.BootstrapTimeout = defaults.BootstrapTimeout
	}
}

// randomPort returns a random port in the 64000-64999 range per AI.md requirements
func randomPort() int {
	var b [4]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return 64000 + int(binary.BigEndian.Uint32(b[:]))%1000
}

// generateEncryptionKey returns a base64-encoded 32-byte AES-256-GCM key per
// AI.md requirements ("Cryptographic Keys" -> "Server Encryption Key"). Generated
// once on first run (or once on upgrade if missing from an existing
// server.yml) and persisted — never regenerated once present, since a new
// key would make previously-encrypted at-rest data undecryptable.
func generateEncryptionKey() string {
	key := make([]byte, 32)
	if _, err := cryptorand.Read(key); err != nil {
		panic("crypto/rand unavailable: " + err.Error())
	}
	return base64.StdEncoding.EncodeToString(key)
}

// getDefaultFQDN returns the default FQDN (hostname) per AI.md requirements
func getDefaultFQDN() string {
	hostname, err := os.Hostname()
	if err != nil {
		return ""
	}
	return hostname
}

func defaultEmailAddressForHost(localPart, host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	if host == "" || host == "localhost" || net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		host = "wthr.top"
	}
	if localPart == "" {
		localPart = "admin"
	}
	return fmt.Sprintf("%s@%s", localPart, host)
}

// DefaultEmailAddress returns a valid default email address for the current config.
func DefaultEmailAddress(localPart string, cfg *AppConfig) string {
	if cfg == nil {
		return defaultEmailAddressForHost(localPart, "")
	}
	return defaultEmailAddressForHost(localPart, cfg.Server.FQDN)
}

// GetAdminPath returns the admin panel URL path with default fallback
// AI.md requirements: {admin_path} is configurable, default: "administration"
func (c *AppConfig) GetAdminPath() string {
	if c == nil || c.Server.AdminPath == "" {
		return DefaultAdminPath
	}
	return c.Server.AdminPath
}

// GetAPIVersion returns the API version prefix with default fallback
// AI.md: {api_version} is configurable, default: "v1"
func (c *AppConfig) GetAPIVersion() string {
	if c == nil || c.Server.APIVersion == "" {
		return "v1"
	}
	return c.Server.APIVersion
}

// GetAPIPath returns the full API path prefix (e.g., "/api/v1")
// AI.md: Routes use /api/{api_version}/ format
func (c *AppConfig) GetAPIPath() string {
	return "/api/" + c.GetAPIVersion()
}

// GetAdminAPIPath returns the full admin API path prefix (e.g., "/api/v1/server/administration")
// AI.md: Admin API routes use /api/{api_version}/server/{admin_path}/ format
func (c *AppConfig) GetAdminAPIPath() string {
	return c.GetAPIPath() + "/server/" + c.GetAdminPath()
}

// IsHealthzRootAliasEnabled reports whether the optional root /healthz alias is mounted
// AI.md requirements: canonical route is /server/healthz, default for the alias is false
func (c *AppConfig) IsHealthzRootAliasEnabled() bool {
	if c == nil {
		return false
	}
	return c.Server.Healthz.Root.Enabled
}

// ResolveLanguage returns the requested output language code per AI.md requirements
// Priority: --lang flag (CLI_LANG) > server.yml lang > LC_ALL > LANG > "en"
// The caller validates the result against the supported languages and falls back to English
func ResolveLanguage(cfg *AppConfig) string {
	if lang := normalizeLanguageCode(os.Getenv("CLI_LANG")); lang != "" {
		return lang
	}
	if cfg != nil {
		if lang := normalizeLanguageCode(cfg.Server.Lang); lang != "" {
			return lang
		}
	}
	if lang := normalizeLanguageCode(os.Getenv("LC_ALL")); lang != "" {
		return lang
	}
	if lang := normalizeLanguageCode(os.Getenv("LANG")); lang != "" {
		return lang
	}
	return "en"
}

// normalizeLanguageCode reduces a locale string ("es_ES.UTF-8", "en-US") to its base code
// Values that carry no language preference ("", "auto", "c", "posix") return an empty string
func normalizeLanguageCode(value string) string {
	lang := strings.ToLower(strings.TrimSpace(value))
	if idx := strings.IndexAny(lang, "._@"); idx > 0 {
		lang = lang[:idx]
	}
	if idx := strings.IndexAny(lang, "-_"); idx > 0 {
		lang = lang[:idx]
	}
	switch lang {
	case "", "auto", "c", "posix":
		return ""
	}
	return lang
}

// LoadConfig loads configuration from server.yml per AI.md requirements
func LoadConfig() (*AppConfig, error) {
	return loadConfig(false)
}

// LoadConfigStrict loads the same layers as LoadConfig but reports an invalid
// server.yml or drop-in as an error instead of falling back to defaults, so a
// reload can keep the last good configuration (AI.md requirements, drop-in "Reload").
func LoadConfigStrict() (*AppConfig, error) {
	return loadConfig(true)
}

func DefaultAppConfig() *AppConfig {
	// Get hostname for defaults
	hostname := getDefaultFQDN()
	adminEmail := defaultEmailAddressForHost("admin", hostname)
	allowUser2FA := true

	// Default config with sane defaults per AI.md requirements
	cfg := &AppConfig{
		Notify: NotifySettings{Email: SMTPSettings{Port: 587, TLS: "auto"}},
		// User/Multi-user defaults per AI.md requirements
		Users: UsersConfig{
			Enabled:                false,
			UsernameBlocklistExtra: []string{},
			Tokens:                 UserTokensConfig{Enabled: true, MaxPerUser: 5, ExpirationDays: 0},
			Profile:                UserProfileConfig{AllowAvatar: true, AllowDisplayName: true, AllowBio: true},
			Auth:                   UserAuthConfig{Allow2FA: &allowUser2FA},
			PasswordResetTTL:       "1h",
			Registration: RegistrationConfig{
				// Open registration is the default when multi-user mode is enabled.
				Mode:                     "open",
				RequireEmailVerification: true,
				EmailVerifyTTL:           DefaultEmailVerifyTTL,
				AllowedDomains:           []string{},
				BlockedDomains:           []string{},
				InviteExpiration:         "7d",
			},
		},
		// Weather-specific defaults per AI.md requirements
		Weather: WeatherConfig{
			// 7-day forecast by default
			ForecastDays: 7,
			// 3600 seconds (1 hour) update interval
			UpdateInterval: 3600,
			// Location search enabled by default
			LocationSearchEnabled: true,
		},
		Server: ServerSettings{
			TemplateVersion: "202612310719",
			Output:          TerminalOutputConfig{Color: "auto"},
			URLDetection:    DefaultURLDetectionConfig(),
			Update:          UpdateConfig{Branch: "stable", CLIVersions: map[string]UpdateVersion{}, AgentVersions: map[string]UpdateVersion{}},
			CLI:             CLIConfig{BinaryDownload: CLIBinaryDownloadConfig{Dir: "{data_dir}/cli"}},
			// Random 64xxx on first run
			Port: randomPort(),
			FQDN: hostname,
			// All interfaces IPv4/IPv6
			Address: "[::]",
			Mode:    "production",
			// AI.md: Admin panel URL path (configurable, default: "administration")
			AdminPath: DefaultAdminPath,
			// AI.md: API version prefix (default: "v1")
			APIVersion: "v1",
			// AI.md requirements: serve from root unless a reverse proxy says otherwise
			BaseURL: "/",
			// AI.md requirements: "auto" resolves from LC_ALL/LANG, falling back to English
			Lang:      "auto",
			User:      "{auto}",
			Group:     "{auto}",
			PIDFile:   true,
			Daemonize: false,
			Branding: BrandingConfig{
				Title:       "wthr",
				Tagline:     "",
				Description: "",
				Favicon:     "",
				Logo:        "",
			},
			SEO: SEOConfig{
				Keywords:       []string{},
				TitleSeparator: " - ",
				MetaTags:       map[string]string{},
				OpenGraph:      OpenGraphConfig{Enabled: true, Type: "website"},
				Twitter:        TwitterCardConfig{Enabled: true, Card: "summary_large_image"},
				Sitemap:        SitemapConfig{MaxURLs: DefaultSitemapMaxURLs},
				Feed:           FeedConfig{MaxItems: DefaultFeedMaxItems},
			},
			Admin: AdminConfig{
				Email: adminEmail,
			},
			SSL: SSLConfig{
				Enabled:    false,
				Cert:       "",
				Key:        "",
				MinVersion: "TLS1.2",
				LetsEncrypt: LetsEncryptConfig{
					Enabled:   false,
					Email:     adminEmail,
					Domains:   []string{},
					Challenge: "http-01",
					Staging:   false,
				},
			},
			Scheduler:   DefaultSchedulerConfig(),
			RateLimit:   DefaultRateLimitConfig(),
			Metrics:     DefaultMetricsConfig(),
			Logs:        DefaultLogsConfig(),
			Limits:      DefaultLimitsConfig(),
			Compression: DefaultCompressionConfig(),
			Session:     DefaultSessionConfig(),
			I18n:        DefaultI18nConfig(),
			Contact:     DefaultContactConfig(hostname),
			Pages:       DefaultPagesConfig(),
			Privacy:     DefaultPrivacyConfig(),
			Security:    SecurityConfig{MFA: DefaultAdminMFAConfig(), Password: DefaultPasswordPolicyConfig(), IPBlock: DefaultIPBlockConfig(), Blocklists: DefaultBlocklistConfig(), BreachDetection: DefaultBreachDetectionConfig(), Tokens: SecurityTokensConfig{DefaultExpiry: "0", MaxExpiry: "365d", RotationReminder: "90d"}},
			Cache:       DefaultCacheConfig(),
			Database: DatabaseConfig{
				Driver:  "file",
				SSLCA:   "",
				SSLCert: "",
				SSLKey:  "",
				Sync:    DatabaseSyncConfig{Enabled: false, Interval: "5s"},
				Cache:   DefaultDatabaseMirrorConfig(),
			},
			Cluster: ClusterConfig{PruneAfter: "1h"},
			Maintenance: MaintenanceConfig{
				SelfHealing: SelfHealingConfig{
					RetryInterval: "30s",
					// Unlimited
					MaxAttempts: 0,
				},
				Cleanup: CleanupConfig{
					DiskThreshold:    90,
					LogRetentionDays: 7,
					// AI.md requirements: Keep max 4 backups (storage management)
					BackupKeepCount: 4,
				},
				Notify: NotifyConfig{
					OnEnter: true,
					OnExit:  true,
				},
				Backup: BackupConfig{
					Encryption: BackupEncryptionConfig{
						// Set to true during setup wizard if password provided
						Enabled: false,
						// Optional password hint
						Hint: "",
					},
				},
			},
			Notifications: NotificationConfig{
				Enabled:          true,
				EmailEnabled:     true,
				BackupSuccess:    false,
				BackupFailure:    true,
				SSLExpiring:      true,
				SSLExpiringDays:  7,
				SSLRenewalFailed: true,
				SecurityAlerts:   true,
				UpdateAvailable:  false,
				WebUI:            DefaultNotificationWebUIConfig(),
				DatabaseError:    DatabaseErrorNotificationConfig{Enabled: true, Failures: 3, CheckInterval: "1m", Repeat: "24h"},
				DiskLow:          DiskLowNotificationConfig{Enabled: true, ThresholdPercent: 85, CheckInterval: "5m", Repeat: "24h"},
			},
			Tor: DefaultTorConfig(),
			I2P: DefaultI2PConfig(),
			Features: FeatureConfig{
				Earthquakes:   true,
				Hurricanes:    true,
				MoonPhases:    true,
				SevereWeather: true,
				AuditLog:      true,
				I2P:           false,
			},
			GeoIP: DefaultGeoIPConfig(),
			// AI.md requirements: left empty here so the load path below can tell
			// "missing from server.yml" apart from "explicitly present" and
			// generate-once-and-persist accordingly (see LoadConfig).
		},
		Web: WebConfig{
			Headers: WebHeadersConfig{
				ClearSiteDataOnLogout: true, ClearSiteDataOnAccountDelete: true, ClearSiteDataOnConsentWithdrawal: true,
				ClearSiteDataExecutionContexts: false,
				NELEnabled:                     true, NELMaxAgeSeconds: 2592000, NELIncludeSubdomains: true, NELSampleRate: 1.0,
			},
			LLMS:     LLMSConfig{Enabled: true, IncludeEndpoints: true},
			Security: WebSecurityConfig{ReportURL: "https://github.com/webappsgo/wthr/security/advisories/new", Keyservers: []string{"keys.openpgp.org"}},
			Reports:  WebReportsConfig{RateLimitPerMinute: 60, RateLimitPerIPBurst: 10},
			CSP:      WebCSPConfig{ReportsEnabled: true, ReportsSampleRate: 1.0},
			UI: UIConfig{
				Theme: "dark",
			},
			CORS:   DefaultCORSSetting,
			CSRF:   DefaultCSRFConfig(),
			Robots: DefaultRobotsConfig(),
		},
	}

	return cfg
}

func loadConfig(strict bool) (*AppConfig, error) {
	cfg := DefaultAppConfig()
	_, secretsErr := readSecretsFile()
	if strict && errors.Is(secretsErr, errUnsafePrivateConfig) {
		return cfg, fmt.Errorf("secrets.yml: %w", secretsErr)
	}

	// Try to load from server.yml, creating it at an explicitly configured
	// CONFIG_DIR on first run when that file does not exist yet.
	configPath := findConfigFile()
	configExists := false
	if configPath != "" {
		if _, err := os.Stat(configPath); err == nil {
			configExists = true
		} else if !errors.Is(err, os.ErrNotExist) {
			return cfg, fmt.Errorf("inspect configuration file %s: %w", configPath, err)
		}
	}
	if !configExists {
		// First run generates the at-rest encryption key before persisting defaults.
		cfg.Server.Security = SecurityConfig{
			MFA:             DefaultAdminMFAConfig(),
			Blocklists:      DefaultBlocklistConfig(),
			BreachDetection: DefaultBreachDetectionConfig(),
			Tokens:          SecurityTokensConfig{DefaultExpiry: "0", MaxExpiry: "365d", RotationReminder: "90d"},
		}
		if !SecretsFileUnreadable() {
			if value, exists, err := ReadSecretValue("security.encryption_key"); err == nil && exists {
				if key, ok := value.(string); ok && key != "" {
					cfg.Server.Security.EncryptionKey = key
					cfg.Server.Security.EncryptionKeyVersion = 1
					if version, found, versionErr := ReadSecretValue("security.encryption_key_version"); versionErr == nil && found {
						switch typed := version.(type) {
						case int:
							if typed > 0 {
								cfg.Server.Security.EncryptionKeyVersion = typed
							}
						case int64:
							if typed > 0 {
								cfg.Server.Security.EncryptionKeyVersion = int(typed)
							}
						case string:
							if parsed, parseErr := strconv.Atoi(typed); parseErr == nil && parsed > 0 {
								cfg.Server.Security.EncryptionKeyVersion = parsed
							}
						}
					}
				}
			}
			if cfg.Server.Security.EncryptionKey == "" {
				cfg.Server.Security.EncryptionKey = generateEncryptionKey()
				cfg.Server.Security.EncryptionKeyVersion = 1
			}
		}
		if configPath == "" {
			configPath = getConfigPath()
		}
		if err := createDefaultConfig(cfg, configPath); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not create config file: %v\n", err)
		}
		return cfg, nil
	}

	// AI.md PART 5: server.yml and server.d drop-ins merge into one document.
	merged, report, err := loadLayers(configPath, strict)
	if err != nil {
		if strict {
			return cfg, err
		}
		if _, statErr := os.Stat(configPath); statErr != nil {
			return cfg, statErr
		}
		// AI.md requirements: a malformed config file warns and falls back to the
		// defaults rather than failing startup.
		fmt.Fprintf(os.Stderr, "Warning: could not parse %s: %v (using defaults)\n", configPath, err)
	} else {
		if nodeAtPath(merged, []string{"privacy", "cookies", "essential"}) != nil {
			warnConfig("invalid privacy.cookies.essential, ignoring non-configurable cookie category")
			removeNodePath(merged, []string{"privacy", "cookies", "essential"})
		}
		if SecretsFileUnreadable() {
			removeSecretConfigValues(merged)
		}
		if err := mergeSecretsIntoConfig(merged); err != nil {
			return cfg, fmt.Errorf("load secrets config: %w", err)
		}
		// decoding targets a copy that is only adopted once the whole merged
		// document decodes cleanly
		parsed := *cfg
		if err := applyLayers(&parsed, merged); err != nil {
			if strict {
				return cfg, fmt.Errorf("%s: %w", configPath, err)
			}
			fmt.Fprintf(os.Stderr, "Warning: could not parse %s: %v (using defaults)\n", configPath, err)
		} else {
			*cfg = parsed
			setLayerReport(report)
			for _, warning := range report.Warnings {
				fmt.Fprintf(os.Stderr, "Warning: %s\n", warning)
			}
		}
	}

	// AI.md requirements: an invalid config value warns and falls back to the
	// default rather than failing startup, so I2P settings are normalized
	// in place immediately after decoding.
	NormalizeI2PConfig(&cfg.Server.I2P)

	// AI.md requirements: every remaining value is validated the same way — an
	// invalid setting is warned about and replaced with its default so the
	// server always starts.
	if validateConfig(cfg) && !SecretsFileUnreadable() {
		// AI.md requirements: the random 64xxx port is chosen once and persisted; a
		// substituted port must be written back or the server would listen on a
		// different port after every restart.
		if err := SaveConfig(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "Warning: Could not persist replaced port: %v\n", err)
		}
	}

	// AI.md requirements: an existing server.yml from before this key existed
	// (or one with the field blanked) must get a key generated ONCE and
	// persisted immediately — unlike Port, silently regenerating this value
	// every restart would make previously-encrypted at-rest data (2FA
	// secrets, security reports) permanently undecryptable.
	if cfg.Server.Security.EncryptionKey == "" && !SecretsFileUnreadable() {
		cfg.Server.Security.EncryptionKey = generateEncryptionKey()
		if cfg.Server.Security.EncryptionKeyVersion == 0 {
			cfg.Server.Security.EncryptionKeyVersion = 1
		}
		if err := SaveConfig(cfg); err != nil {
			// Log error but continue with the in-memory key so the process still
			// starts; the key will simply be regenerated again next restart until
			// the underlying write failure (e.g. read-only filesystem) is fixed.

			fmt.Fprintf(os.Stderr, "Warning: Could not persist generated encryption key: %v\n", err)
		}
	}

	ApplyCommandLineOverrides(cfg)
	removeWebhookSecretValues(&cfg.Server.Contact)
	if !SecretsFileUnreadable() {
		if err := EnsureContactWebhookSecrets(cfg); err != nil {
			return cfg, fmt.Errorf("initialize contact webhook secrets: %w", err)
		}
	}
	return cfg, nil
}

var i2pCommandLineEnabled atomic.Bool

// SetI2PCommandLineFlag records the per-start --i2p flag without persisting it.
func SetI2PCommandLineFlag(enabled bool) {
	i2pCommandLineEnabled.Store(enabled)
}

// ApplyCommandLineOverrides applies transient command-line settings to a config snapshot.
func ApplyCommandLineOverrides(cfg *AppConfig) {
	if cfg == nil || !i2pCommandLineEnabled.Load() {
		return
	}
	cfg.Server.I2P.Enabled = true
	cfg.Server.Features.I2P = true
}

// SeedInitOnlyEnvironment applies first-run environment values that become saved
// configuration. Init-only values are intentionally ignored on later starts.
func SeedInitOnlyEnvironment(cfg *AppConfig, firstRun bool) (bool, error) {
	if cfg == nil || !firstRun {
		return false, nil
	}
	seeded := false
	smtp := &cfg.Notify.Email
	for _, item := range []struct {
		name string
		dst  *string
	}{{"SMTP_HOST", &smtp.Host}, {"SMTP_USERNAME", &smtp.Username}, {"SMTP_FROM_NAME", &smtp.FromName}, {"SMTP_FROM_EMAIL", &smtp.FromEmail}} {
		if value := strings.TrimSpace(os.Getenv(item.name)); value != "" {
			*item.dst = value
			seeded = true
		}
	}
	if value := strings.TrimSpace(os.Getenv("SMTP_PORT")); value != "" {
		port, err := strconv.Atoi(value)
		if err != nil || port < 1 || port > 65535 {
			return false, fmt.Errorf("invalid SMTP_PORT")
		}
		smtp.Port = port
		seeded = true
	}
	if value := strings.TrimSpace(strings.ToLower(os.Getenv("SMTP_TLS"))); value != "" {
		switch value {
		case "auto", "starttls", "tls", "none":
			smtp.TLS = value
		default:
			return false, fmt.Errorf("invalid SMTP_TLS")
		}
		seeded = true
	}
	if os.Getenv("SMTP_PASSWORD") != "" {
		seeded = true
	}
	raw := strings.TrimSpace(os.Getenv("I2P_ENABLED"))
	if raw != "" {
		enabled, err := ParseBool(raw, cfg.Server.I2P.Enabled)
		if err != nil {
			return false, fmt.Errorf("invalid I2P_ENABLED boolean")
		}
		cfg.Server.I2P.Enabled = enabled
		cfg.Server.Features.I2P = enabled
		seeded = true
	}
	cacheVars := []string{"CACHE_TYPE", "CACHE_HOST", "CACHE_PORT", "CACHE_DB", "CACHE_USER", "CACHE_PASSWORD"}
	cacheSet := false
	for _, name := range cacheVars {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			cacheSet = true
		}
	}
	if cacheSet && strings.TrimSpace(os.Getenv("CACHE_URL")) != "" {
		log.Printf("WARNING: CACHE_URL takes precedence; ignored variables: %s", strings.Join(setEnvironmentNames(cacheVars), ", "))
	}
	if strings.TrimSpace(os.Getenv("CACHE_URL")) != "" {
		cfg.Server.Cache.URL = strings.TrimSpace(os.Getenv("CACHE_URL"))
		cfg.Server.Cache.Type = cacheTypeFromURL(cfg.Server.Cache.URL)
		seeded = true
	} else if cacheSet {
		cache := &cfg.Server.Cache
		if value := strings.TrimSpace(os.Getenv("CACHE_TYPE")); value != "" {
			cache.Type = strings.ToLower(value)
		} else if strings.TrimSpace(os.Getenv("CACHE_HOST")) != "" {
			cache.Type = "valkey"
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_HOST")); value != "" {
			cache.Host = value
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_PORT")); value != "" {
			port, err := strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 {
				return false, fmt.Errorf("invalid CACHE_PORT")
			}
			cache.Port = port
		}
		if value := strings.TrimSpace(os.Getenv("CACHE_DB")); value != "" {
			db, err := strconv.Atoi(value)
			if err != nil || db < 0 {
				return false, fmt.Errorf("invalid CACHE_DB")
			}
			cache.DB = db
		}
		if value := os.Getenv("CACHE_USER"); value != "" {
			cache.Username = value
		}
		if value := os.Getenv("CACHE_PASSWORD"); value != "" {
			cache.Password = value
		}
		seeded = true
	}
	return seeded, nil
}

func setEnvironmentNames(names []string) []string {
	set := make([]string, 0, len(names))
	for _, name := range names {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			set = append(set, name)
		}
	}
	return set
}

func cacheTypeFromURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "valkey"
	}
	switch strings.ToLower(u.Scheme) {
	case "redis", "rediss":
		return "redis"
	case "valkey", "valkeys", "unix":
		return "valkey"
	default:
		return "valkey"
	}
}

// getConfigPath returns the config file path based on user privileges per AI.md requirements
func getConfigPath() string {
	// Check if running as root
	if privilege.StartedAsRoot() {
		// Root user: /etc/webappsgo/wthr/server.yml

		return "/etc/webappsgo/wthr/server.yml"
	}

	// Regular user: ~/.config/webappsgo/wthr/server.yml
	home, err := os.UserHomeDir()
	if err != nil {
		// Fallback to current directory if home not found

		return "server.yml"
	}
	return filepath.Join(home, ".config", "webappsgo", "wthr", "server.yml")
}

// findConfigFile searches for server.yml in common locations per AI.md requirements
func findConfigFile() string {
	// Priority 1: Environment variable CONFIG_DIR
	if configDir := os.Getenv("CONFIG_DIR"); configDir != "" {
		return filepath.Join(configDir, "server.yml")
	}

	// Priority 2: Standard location based on user
	standardPath := getConfigPath()
	if _, err := os.Stat(standardPath); err == nil {
		return standardPath
	}

	return ""
}

// createDefaultConfig creates a default server.yml file per AI.md requirements
func createDefaultConfig(cfg *AppConfig, path string) error {
	dir := filepath.Dir(path)
	if err := GenerateDefaultServerYML(dir, fmt.Sprint(cfg.Server.Port)); err != nil {
		return fmt.Errorf("generate default server.yml: %w", err)
	}
	if err := saveConfigAtPath(cfg, path); err != nil {
		return fmt.Errorf("persist first-run configuration: %w", err)
	}

	fmt.Printf("Created default configuration: %s\n", path)
	return nil
}

// Global config instance for handler access
var globalConfig atomic.Pointer[AppConfig]

// SetGlobalConfig sets the global config instance
func SetGlobalConfig(cfg *AppConfig) {
	globalConfig.Store(cfg)
}

// GetGlobalConfig returns the global config instance
func GetGlobalConfig() *AppConfig {
	return globalConfig.Load()
}

// EmailVerificationTTL returns the validated email-verification lifetime.
func EmailVerificationTTL() time.Duration {
	value := DefaultEmailVerifyTTL
	if cfg := GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Users.Registration.EmailVerifyTTL) != "" {
		value = strings.TrimSpace(cfg.Users.Registration.EmailVerifyTTL)
	}
	ttl, err := time.ParseDuration(value)
	if err != nil || ttl <= 0 {
		return 48 * time.Hour
	}
	return ttl
}

func PasswordResetTTL() time.Duration {
	value := "1h"
	if cfg := GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Users.PasswordResetTTL) != "" {
		value = strings.TrimSpace(cfg.Users.PasswordResetTTL)
	}
	ttl, err := time.ParseDuration(value)
	if err != nil || ttl <= 0 {
		return time.Hour
	}
	return ttl
}

// AssetsDir returns the private branding asset directory under the data directory.
func AssetsDir() string {
	if cfg := GetGlobalConfig(); cfg != nil && cfg.Runtime.Paths != nil && cfg.Runtime.Paths.Data != "" {
		return filepath.Join(cfg.Runtime.Paths.Data, "assets")
	}
	if dataDir := os.Getenv("DATA_DIR"); dataDir != "" {
		return filepath.Join(dataDir, "assets")
	}
	if dirs, err := paths.GetAppDirectories(); err == nil && dirs.Data != "" {
		return filepath.Join(dirs.Data, "assets")
	}
	return filepath.Join(paths.GetDataDir(), "assets")
}

// CurrentConfig returns the live configuration: the global config that startup and every
// reload keep current, so request handlers never re-read server.yml and the drop-ins
// (AI.md requirements). Only before any config was installed (tests, early startup) does it
// fall back to loading the layers once.
func CurrentConfig() (*AppConfig, error) {
	if cfg := GetGlobalConfig(); cfg != nil {
		return cfg, nil
	}
	return LoadConfig()
}

// SaveConfig writes changed settings to their current source file, defaulting
// to server.yml when no operator drop-in supplies the setting.
func SaveConfig(cfg *AppConfig) error {
	configPath := findConfigFile()
	if configPath == "" {
		configPath = getConfigPath()
	}
	return saveConfigAtPath(cfg, configPath)
}

func saveConfigAtPath(cfg *AppConfig, configPath string) error {
	if cfg == nil {
		return fmt.Errorf("save config: nil config")
	}

	if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
		if err := GenerateDefaultServerYML(filepath.Dir(configPath), fmt.Sprint(cfg.Server.Port)); err != nil {
			return fmt.Errorf("generate default server.yml: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("inspect server.yml: %w", err)
	}
	current := DefaultAppConfig()
	merged, report, err := loadLayers(configPath, false)
	if err != nil {
		return fmt.Errorf("load current configuration before save: %w", err)
	}
	if !SecretsFileUnreadable() {
		if err := mergeSecretsIntoConfig(merged); err != nil {
			return fmt.Errorf("load current secrets before save: %w", err)
		}
	}
	if err := applyLayers(current, merged); err != nil {
		return fmt.Errorf("decode current configuration before save: %w", err)
	}
	setLayerReport(report)
	currentData, err := yaml.Marshal(current)
	if err != nil {
		return fmt.Errorf("encode current configuration: %w", err)
	}
	updatedData, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("encode updated configuration: %w", err)
	}
	var currentDoc, updatedDoc yaml.Node
	if err := yaml.Unmarshal(currentData, &currentDoc); err != nil {
		return fmt.Errorf("parse current configuration: %w", err)
	}
	if err := yaml.Unmarshal(updatedData, &updatedDoc); err != nil {
		return fmt.Errorf("parse updated configuration: %w", err)
	}
	currentRoot, err := rootMapping(&currentDoc)
	if err != nil {
		return fmt.Errorf("read current configuration: %w", err)
	}
	updatedRoot, err := rootMapping(&updatedDoc)
	if err != nil {
		return fmt.Errorf("read updated configuration: %w", err)
	}
	changes := newMappingNode()
	var changeErr error
	walkConfigValues(updatedRoot, "", func(key string, value *yaml.Node) {
		if changeErr != nil || isTransientConfigValue(key) || configNodesEqual(value, nodeAtPath(currentRoot, strings.Split(key, "."))) {
			return
		}
		if err := setNodePath(changes, strings.Split(key, "."), cloneYAMLNode(value)); err != nil {
			changeErr = err
		}
	})
	if changeErr != nil {
		return fmt.Errorf("prepare changed settings: %w", changeErr)
	}
	if len(changes.Content) == 0 {
		return nil
	}
	data, err := marshalYAMLNode(&yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{changes}})
	if err != nil {
		return fmt.Errorf("encode changed settings: %w", err)
	}
	if err := saveConfigFiles(configPath, data); err != nil {
		return err
	}
	refreshGlobalConfig()
	return nil
}

// SaveComplianceConfig persists compliance toggles through the current source
// file for each changed setting.
func SaveComplianceConfig(cfg *AppConfig) error {
	if cfg == nil {
		return fmt.Errorf("save compliance config: nil config")
	}
	return SaveConfig(cfg)
}

func isTransientConfigValue(key string) bool {
	environmentKeys := map[string][]string{
		"server.port":         {"PORT"},
		"server.address":      {"LISTEN"},
		"server.mode":         {"MODE"},
		"server.fqdn":         {"DOMAIN", "HOSTNAME"},
		"server.baseurl":      {"BASE_URL"},
		"data.dir":            {"DATA_DIR"},
		"cache.dir":           {"CACHE_DIR"},
		"log.dir":             {"LOG_DIR"},
		"backup.dir":          {"BACKUP_DIR"},
		"server.output.color": {"WTHR_OUTPUT_COLOR", "NO_COLOR"},
		"server.output.emoji": {"WTHR_OUTPUT_EMOJI"},
	}
	for _, name := range environmentKeys[key] {
		if os.Getenv(name) != "" {
			return true
		}
	}
	if key == "server.output.color" && os.Getenv("TERM") == "dumb" {
		return true
	}
	return false
}

func configNodesEqual(left, right *yaml.Node) bool {
	if left == nil || right == nil {
		return left == right
	}
	var leftValue, rightValue any
	if left.Decode(&leftValue) != nil || right.Decode(&rightValue) != nil {
		return false
	}
	return reflect.DeepEqual(leftValue, rightValue)
}

// UpdateI2PConfig validates and persists the I2P eepsite settings per AI.md requirements.
// It also mirrors the enabled flag into server.features.i2p so feature-list
// surfaces can gate on a single value.
func UpdateI2PConfig(next I2PConfig) []ValidationError {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return []ValidationError{{Field: "i2p", Message: "global config not initialized"}}
	}

	next.SAMAddress = strings.TrimSpace(next.SAMAddress)
	next.Binary = strings.TrimSpace(next.Binary)
	if errs := ValidateI2PConfig(&next); len(errs) > 0 {
		return errs
	}

	cfg.Server.I2P = next
	cfg.Server.Features.I2P = next.Enabled
	if err := SaveConfig(cfg); err != nil {
		return []ValidationError{{Field: "i2p", Message: err.Error()}}
	}
	return nil
}

// UpdateMetricsConfig validates and persists the metrics settings per AI.md requirements.
// Invalid values are replaced with the documented defaults rather than rejected,
// so an admin submission can never leave the metrics subsystem unconfigurable.
func UpdateMetricsConfig(next MetricsConfig) []ValidationError {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return []ValidationError{{Field: "metrics", Message: "global config not initialized"}}
	}

	defaults := DefaultMetricsConfig()

	if next.Loki.MaxEntries <= 0 {
		next.Loki.MaxEntries = defaults.Loki.MaxEntries
	}

	next.Loki.MaxAge = strings.TrimSpace(next.Loki.MaxAge)
	if next.Loki.MaxAge == "" {
		next.Loki.MaxAge = defaults.Loki.MaxAge
	} else if _, err := time.ParseDuration(next.Loki.MaxAge); err != nil {
		return []ValidationError{{Field: "loki.max_age", Message: "must be a duration such as 1h or 30m"}}
	}

	if len(next.DurationBuckets) == 0 {
		next.DurationBuckets = defaults.DurationBuckets
	}
	if len(next.SizeBuckets) == 0 {
		next.SizeBuckets = defaults.SizeBuckets
	}

	if next.Auth.Tokens == nil {
		next.Auth.Tokens = map[string]string{}
	}
	for service := range defaults.Auth.Tokens {
		if _, present := next.Auth.Tokens[service]; !present {
			next.Auth.Tokens[service] = ""
		}
	}

	cfg.Server.Metrics = next
	if err := SaveConfig(cfg); err != nil {
		return []ValidationError{{Field: "metrics", Message: err.Error()}}
	}

	return nil
}

// UpdateWebSecurityTxt updates the security.txt content in server.yml
func UpdateWebSecurityTxt(content string) error {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return fmt.Errorf("global config not initialized")
	}

	cfg.Web.SecurityTxt = content
	return SaveConfig(cfg)
}

// IsMultiUserEnabled returns true if multi-user mode is enabled
// Per AI.md requirements: check user.enabled
func IsMultiUserEnabled() bool {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return false
	}
	return cfg.Users.Enabled
}

// GetRegistrationMode returns the registration mode per AI.md requirements.
// The only two values are "open" (default) and "private"; the mode controls
// solely whether the public self-registration form is reachable. Any other
// configured value falls back to the default.
func GetRegistrationMode() string {
	cfg := GetGlobalConfig()
	var mode string
	if cfg != nil {
		mode = cfg.Users.Registration.Mode
	}
	switch mode {
	case "open", "private":
		return mode
	default:
		return "open"
	}
}

// GetUserInviteExpiration returns the configured user invite lifetime.
func GetUserInviteExpiration() time.Duration {
	cfg := GetGlobalConfig()
	if cfg == nil {
		return 7 * 24 * time.Hour
	}
	if duration, ok := parseUserInviteExpiration(cfg.Users.Registration.InviteExpiration); ok {
		return duration
	}
	return 7 * 24 * time.Hour
}

func parseUserInviteExpiration(value string) (time.Duration, bool) {
	switch strings.TrimSpace(value) {
	case "1h":
		return time.Hour, true
	case "6h":
		return 6 * time.Hour, true
	case "24h":
		return 24 * time.Hour, true
	case "48h":
		return 48 * time.Hour, true
	case "7d":
		return 7 * 24 * time.Hour, true
	default:
		return 0, false
	}
}

// IsRegistrationOpen returns true when anyone can self-register (mode "open").
// Per AI.md requirements: open mode = anyone can register.
func IsRegistrationOpen() bool {
	return GetRegistrationMode() == "open"
}

// IsRegistrationEmailDomainAllowed applies the configured exact-domain lists
// to public self-registration. A blocked domain always takes precedence.
func IsRegistrationEmailDomainAllowed(email string) bool {
	parts := strings.Split(strings.TrimSpace(email), "@")
	if len(parts) != 2 || parts[1] == "" {
		return false
	}
	domain := strings.ToLower(strings.TrimSpace(parts[1]))
	cfg := GetGlobalConfig()
	if cfg == nil {
		return true
	}
	for _, blocked := range cfg.Users.Registration.BlockedDomains {
		if strings.ToLower(strings.TrimSpace(blocked)) == domain {
			return false
		}
	}
	allowed := cfg.Users.Registration.AllowedDomains
	allowedCount := 0
	for _, candidate := range allowed {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		if candidate == "" {
			continue
		}
		allowedCount++
		if candidate == domain {
			return true
		}
	}
	return allowedCount == 0
}

// IsRegistrationPrivate returns true when the public registration form is
// unreachable (mode "private"). Per AI.md requirements the admin can still invite
// or directly create users in this mode.
func IsRegistrationPrivate() bool {
	return GetRegistrationMode() == "private"
}
