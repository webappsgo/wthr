package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/common/urlutil"
	appconfig "github.com/webappsgo/wthr/src/config"
	"gopkg.in/yaml.v3"
)

var invalidClientColorEnvironment sync.Once

// CLIConfig represents the CLI client configuration
// Per AI.md requirements: Nested YAML structure
type CLIConfig struct {
	// Server connection settings
	Server ServerConfig `yaml:"server,omitempty"`
	// Authentication
	Auth AuthConfig `yaml:"auth,omitempty"`
	// Output preferences
	Output                       OutputConfig `yaml:"output,omitempty"`
	emojiFromEnvironment         bool         `yaml:"-"`
	serverPrimaryFromEnvironment bool         `yaml:"-"`
	resolvedServer               string       `yaml:"-"`
	configPath                   string       `yaml:"-"`
	configReadOnly               bool         `yaml:"-"`
	tokenOrigin                  string       `yaml:"-"`
	cachedConfigToken            string       `yaml:"-"`
	draftInput                   string       `yaml:"-"`
	draftLabel                   string       `yaml:"-"`
	draftView                    int          `yaml:"-"`
	// Display mode override; this binary currently includes the TUI but not the optional GUI.
	Display DisplayConfig `yaml:"display,omitempty"`
	// TUI preferences
	TUI TUIConfig `yaml:"tui,omitempty"`
	// Logging
	Log LoggingConfig `yaml:"log,omitempty"`
	// Cache
	Cache CacheConfig `yaml:"cache,omitempty"`
	// Update controls per-invocation CLI release checks.
	Update ClientUpdateConfig `yaml:"update,omitempty"`
	// Debug mode
	Debug bool `yaml:"debug,omitempty"`
	// Default location for weather queries
	Location string `yaml:"location,omitempty"`
	// Client defaults.
	Defaults      ClientDefaultsConfig `yaml:"defaults,omitempty"`
	configProfile string
}

type DisplayConfig struct {
	Mode string `yaml:"mode,omitempty"`
}

type ClientUpdateConfig struct {
	Auto bool `yaml:"auto,omitempty"`
}

type ClientDefaultsConfig struct {
	Language string `yaml:"lang,omitempty"`
}

// ServerConfig holds server connection settings
// Per AI.md requirements
type ServerConfig struct {
	Primary    string   `yaml:"primary,omitempty"`
	Cluster    []string `yaml:"cluster,omitempty"`
	APIVersion string   `yaml:"api_version,omitempty"`
	AdminPath  string   `yaml:"admin_path,omitempty"`
	Timeout    string   `yaml:"timeout,omitempty"`
	Retry      int      `yaml:"retry,omitempty"`
	RetryDelay string   `yaml:"retry_delay,omitempty"`
}

// AuthConfig holds authentication settings
// Per AI.md requirements
type AuthConfig struct {
	Token     string `yaml:"token,omitempty"`
	TokenFile string `yaml:"token_file,omitempty"`
}

// OutputConfig holds output preferences
// Per AI.md requirements
type OutputConfig struct {
	Format  string `yaml:"format,omitempty"`
	Color   string `yaml:"color,omitempty"`
	Emoji   *bool  `yaml:"emoji,omitempty"`
	Pager   string `yaml:"pager,omitempty"`
	Quiet   bool   `yaml:"quiet,omitempty"`
	Verbose bool   `yaml:"verbose,omitempty"`
}

// TUIConfig holds TUI preferences
// Per AI.md requirements
type TUIConfig struct {
	Enabled bool   `yaml:"enabled,omitempty"`
	Theme   string `yaml:"theme,omitempty"`
	Mouse   bool   `yaml:"mouse,omitempty"`
	Unicode bool   `yaml:"unicode,omitempty"`
}

// LoggingConfig holds logging settings
// Per AI.md requirements
type LoggingConfig struct {
	Level  string `yaml:"level,omitempty"`
	File   string `yaml:"file,omitempty"`
	Rotate string `yaml:"rotate,omitempty"`
	Keep   string `yaml:"keep,omitempty"`
}

// CacheConfig holds cache settings
// Per AI.md requirements
type CacheConfig struct {
	Enabled bool   `yaml:"enabled,omitempty"`
	TTL     string `yaml:"ttl,omitempty"`
	MaxSize string `yaml:"max_size,omitempty"`
}

// GetAPIPath returns the API base path (default: /api/v1)
func (c *CLIConfig) GetAPIPath() string {
	version := c.Server.APIVersion
	if version == "" {
		version = "v1"
	}
	return urlutil.BuildAPIURL("", "/api/{api_version}", map[string]string{"api_version": version}, nil)
}

// GetPrimaryServer returns the primary server URL
// Per AI.md requirements: Priority order for server resolution
func (c *CLIConfig) GetPrimaryServer() string {
	if c.resolvedServer != "" {
		return c.resolvedServer
	}
	return c.Server.Primary
}

// GetAllServers returns all available servers (primary + cluster) for failover
// Per AI.md requirements: CLI cluster failover support
func (c *CLIConfig) GetAllServers() []string {
	servers := []string{}

	primary := c.GetPrimaryServer()
	if primary != "" {
		servers = append(servers, primary)
	}

	for _, node := range c.Server.Cluster {
		if node != "" && node != primary {
			servers = append(servers, node)
		}
	}

	return servers
}

// GetDefaultLocation returns the configured default location.
func (c *CLIConfig) GetDefaultLocation() string {
	return c.Location
}

// projectName is defined in paths.go

// DefaultConfig returns the default configuration
// Per AI.md requirements
func DefaultConfig() *CLIConfig {
	return &CLIConfig{
		Server: ServerConfig{
			APIVersion: "v1",
			AdminPath:  "administration",
			Timeout:    "30s",
			Retry:      3,
			RetryDelay: "1s",
		},
		Output: OutputConfig{
			Format: "table",
			Color:  "auto",
			Pager:  "auto",
		},
		Display: DisplayConfig{Mode: "auto"},
		TUI: TUIConfig{
			Enabled: true,
			Theme:   "dark",
			Mouse:   true,
			Unicode: true,
		},
		Log: LoggingConfig{
			Level:  "warn",
			Rotate: "weekly,50MB",
			Keep:   "none",
		},
		Cache: CacheConfig{
			Enabled: true,
			TTL:     "5m",
			MaxSize: "100MB",
		},
		Defaults: ClientDefaultsConfig{Language: "auto"},
	}
}

// ConfigDir returns the config directory path
func ConfigDir() (string, error) {
	return CLIConfigDir(), nil
}

// ConfigPath returns the path to the config file
func ConfigPath() (string, error) {
	return CLIConfigFile(), nil
}

// TokenPath returns the path to the token file
func TokenPath() (string, error) {
	return CLITokenFile(), nil
}

// checkSensitiveFilePerms checks that a file containing credentials is not
// world- or group-readable. Per AI.md requirements: if perms are too loose, warn
// on stderr and return an error so the caller skips using the token.
// On Windows the mode bits are not meaningful; ACL inheritance handles access.
func checkSensitiveFilePerms(path string) error {
	if runtime.GOOS == "windows" {
		if err := checkWindowsSensitiveACL(path); err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s has an insecure Windows ACL; token will not be loaded\n", path)
			return fmt.Errorf("insecure file ACL on %s", path)
		}
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(os.Stderr, "warning: %s has insecure permissions (%v); "+
			"token will not be loaded. Run: chmod 0600 %s\n",
			path, info.Mode().Perm(), path)
		return fmt.Errorf("insecure file permissions on %s", path)
	}
	return nil
}

// LoadConfig loads the configuration from the default config file
func LoadConfig() (*CLIConfig, error) {
	return LoadConfigFromProfile("")
}

// LoadConfigFromProfile loads configuration from a named profile or default
// Per AI.md requirements: --config NAME resolves to {config_dir}/{name}.yml
func LoadConfigFromProfile(profile string) (*CLIConfig, error) {
	defaultPath, err := ConfigPath()
	if err != nil {
		return nil, NewConfigError(fmt.Sprintf("failed to get config path: %v", err))
	}
	configPath, readOnly, err := resolveConfigSelection(filepath.Dir(defaultPath), profile)
	if err != nil {
		return nil, err
	}

	// Start with defaults
	config := DefaultConfig()
	config.configProfile = profile
	config.configPath = configPath
	config.configReadOnly = readOnly

	// Load non-sensitive preferences even when credential permissions are unsafe.
	var rejectConfigToken bool
	if info, statErr := os.Stat(configPath); statErr == nil {
		if !readOnly && info.Mode().Perm()&0o022 != 0 {
			return nil, NewConfigError("config file is writable by group or others; restrict its permissions and retry")
		}
		if permErr := checkSensitiveFilePerms(configPath); permErr != nil {
			rejectConfigToken = true
		}
		data, err := os.ReadFile(configPath)
		if err != nil {
			return nil, NewConfigError(fmt.Sprintf("failed to read config: %v", err))
		}
		if err := yaml.Unmarshal(data, config); err != nil {
			return nil, NewConfigError(fmt.Sprintf("failed to parse config: %v", err))
		}
		config.cachedConfigToken = config.Auth.Token
		if config.Auth.Token != "" {
			config.tokenOrigin = "config"
		}
		if rejectConfigToken {
			config.Auth.Token = ""
			config.cachedConfigToken = ""
			config.tokenOrigin = ""
		}
	} else if !os.IsNotExist(statErr) {
		return nil, NewConfigError(fmt.Sprintf("failed to inspect config file: %v", statErr))
	} else if readOnly {
		return nil, NewConfigError("user-selected config file does not exist")
	} else if err := writeConfigFile(configPath, config); err != nil {
		return nil, err
	}

	// Apply only the client environment variables listed in AI.md requirements.
	if v := os.Getenv("WTHR_SERVER_PRIMARY"); v != "" {
		config.Server.Primary = v
		config.serverPrimaryFromEnvironment = true
	}
	if v := os.Getenv("WTHR_SERVER_TIMEOUT"); v != "" {
		config.Server.Timeout = v
	}
	if v := os.Getenv("WTHR_TOKEN"); v != "" {
		config.Auth.Token = v
		config.tokenOrigin = "environment"
	} else if v := os.Getenv("TOKEN"); v != "" {
		config.Auth.Token = v
		config.tokenOrigin = "environment"
	}
	if v := os.Getenv("WTHR_OUTPUT_FORMAT"); v != "" {
		config.Output.Format = v
	}
	if !validOutputFormat(config.Output.Format) {
		return nil, NewConfigError("output.format must be table, json, or plain")
	}
	if v := os.Getenv("WTHR_OUTPUT_COLOR"); v != "" {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == display.ColorModeAuto {
			config.Output.Color = v
		} else if enabled, err := appconfig.ParseBool(v, false); err == nil {
			if enabled {
				config.Output.Color = display.ColorModeYes
			} else {
				config.Output.Color = display.ColorModeNo
			}
		} else {
			invalidClientColorEnvironment.Do(func() {
				slog.Warn("invalid color mode, using configured output policy", "setting", "WTHR_OUTPUT_COLOR")
			})
		}
	}
	if v, ok := os.LookupEnv("WTHR_OUTPUT_EMOJI"); ok && strings.TrimSpace(v) != "" {
		if enabled, err := appconfig.ParseBool(v, false); err == nil {
			config.Output.Emoji = &enabled
			config.emojiFromEnvironment = true
		}
	}
	config.Debug = appconfig.ParseBoolOrDefault("client.debug", os.Getenv("WTHR_DEBUG"), config.Debug)
	if config.Defaults.Language == "" {
		config.Defaults.Language = "auto"
	}
	var colorPreference *bool
	if enabled, err := appconfig.ParseBool(config.Output.Color, false); err == nil && config.Output.Color != display.ColorModeAuto {
		colorPreference = &enabled
	}
	display.SetClientColorPreference(colorPreference)
	display.SetClientEmojiPreference(config.Output.Emoji)

	return config, nil
}

// GetToken returns the API token using priority order per AI.md requirements
// Priority: 1. explicit flag, 2. token-file flag, 3. project/generic env var, 4. config, 5. token file
func GetToken(flagToken, flagTokenFile string, config *CLIConfig) (string, error) {
	// 1. Explicit --token flag
	if flagToken != "" {
		config.tokenOrigin = "flag"
		return flagToken, nil
	}

	// 2. --token-file flag
	if flagTokenFile != "" {
		config.tokenOrigin = "flag-file"
		token, err := readClientToken(flagTokenFile, true)
		if err != nil {
			return "", NewConfigError(fmt.Sprintf("failed to read token file: %v", err))
		}
		return token, nil
	}

	// 3. Environment variables: WTHR_TOKEN, then TOKEN
	if token := os.Getenv("WTHR_TOKEN"); token != "" {
		config.tokenOrigin = "environment"
		return token, nil
	}
	if token := os.Getenv("TOKEN"); token != "" {
		config.tokenOrigin = "environment"
		return token, nil
	}

	// 4. Config file auth.token
	if config.Auth.Token != "" {
		config.tokenOrigin = "config"
		return config.Auth.Token, nil
	}

	if config.Auth.TokenFile != "" {
		path := config.Auth.TokenFile
		if !filepath.IsAbs(path) {
			path = filepath.Join(CLIConfigDir(), path)
		}
		token, err := readClientToken(path, true)
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		if token != "" {
			config.tokenOrigin = "config-file"
			return token, nil
		}
	}

	// 5. Default token file: {config_dir}/token (check perms per AI.md requirements)
	tokenPath, err := TokenPath()
	if err == nil {
		if token, err := readClientToken(tokenPath, true); err == nil {
			config.tokenOrigin = "token-file"
			return token, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
	}

	return "", nil // No token (anonymous access if allowed)
}

func readClientToken(path string, requirePrivate bool) (string, error) {
	if requirePrivate {
		if err := checkSensitiveFilePerms(path); err != nil {
			return "", err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// SaveConfig saves the configuration to the config file
func SaveConfig(config *CLIConfig) error {
	if config.configReadOnly {
		return NewConfigError("user-selected config files are read-only")
	}
	configPath := config.configPath
	if configPath == "" {
		var err error
		configPath, err = ConfigPath()
		if err != nil {
			return NewConfigError(fmt.Sprintf("failed to get config path: %v", err))
		}
	}
	return writeConfigFile(configPath, config)
}

func SaveConfigToProfile(config *CLIConfig, profile string) error {
	defaultPath, err := ConfigPath()
	if err != nil {
		return NewConfigError(fmt.Sprintf("failed to get config path: %v", err))
	}
	configPath, readOnly, err := resolveConfigSelection(filepath.Dir(defaultPath), profile)
	if err != nil {
		return err
	}
	if readOnly || config.configReadOnly {
		return NewConfigError("user-selected config files are read-only")
	}
	config.configPath = configPath
	return writeConfigFile(configPath, config)
}

func resolveConfigSelection(configDir, selection string) (string, bool, error) {
	if selection == "" {
		return filepath.Join(configDir, "cli.yml"), false, nil
	}
	readOnly := filepath.IsAbs(selection) || strings.HasPrefix(selection, "~")
	path := selection
	if strings.HasPrefix(path, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", false, NewConfigError("cannot resolve home directory in --config path")
		}
		if path == "~" {
			path = home
		} else if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, "~\\") {
			path = filepath.Join(home, path[2:])
		} else {
			return "", false, NewUsageError("--config supports only the current user's ~/ path")
		}
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(configDir, path)
	}
	if filepath.Ext(path) == "" {
		if _, err := os.Stat(path + ".yml"); err == nil {
			path += ".yml"
		} else if _, err := os.Stat(path + ".yaml"); err == nil {
			path += ".yaml"
		} else {
			path += ".yml"
		}
	}
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".yml" && ext != ".yaml" {
		return "", false, NewUsageError("--config file must use .yml or .yaml")
	}
	path = filepath.Clean(path)
	configRoot, err := filepath.Abs(configDir)
	if err != nil {
		return "", false, NewConfigError("cannot resolve config directory")
	}
	configRoot, err = filepath.EvalSymlinks(configRoot)
	if err != nil && !os.IsNotExist(err) {
		return "", false, NewConfigError("cannot resolve config directory")
	}
	if err != nil { // A not-yet-created default config directory still has a stable absolute path.
		configRoot, _ = filepath.Abs(configDir)
	}
	inside, err := resolvedPathWithin(configRoot, path)
	if err != nil {
		return "", false, NewConfigError(fmt.Sprintf("failed to resolve config selection: %v", err))
	}
	if !inside {
		readOnly = true
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", false, NewConfigError("config file must not be a symbolic link")
	} else if err != nil && !os.IsNotExist(err) {
		return "", false, NewConfigError(fmt.Sprintf("failed to inspect config path: %v", err))
	}
	return path, readOnly, nil
}

func resolvedPathWithin(root, path string) (bool, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	rootAbs, err = resolveThroughExistingParent(rootAbs)
	if err != nil {
		return false, err
	}
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	pathAbs, err = resolveThroughExistingParent(pathAbs)
	if err != nil {
		return false, err
	}
	return pathIsWithin(rootAbs, pathAbs), nil
}

func resolveThroughExistingParent(path string) (string, error) {
	probe := filepath.Clean(path)
	var suffix []string
	for {
		resolved, evalErr := filepath.EvalSymlinks(probe)
		if evalErr == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !os.IsNotExist(evalErr) {
			return "", evalErr
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", evalErr
		}
		suffix = append(suffix, filepath.Base(probe))
		probe = parent
	}
}

func pathIsWithin(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func configProfilePath(configDir, profile string) (string, error) {
	path, _, err := resolveConfigSelection(configDir, profile)
	return path, err
}

func normalizeConfigProfile(profile string) (string, error) {
	if profile == "" || filepath.Base(profile) != profile || strings.ContainsAny(profile, "/\\\x00") {
		return "", NewConfigError("config profile must be a file name")
	}
	if !strings.HasSuffix(profile, ".yml") && !strings.HasSuffix(profile, ".yaml") {
		profile += ".yml"
	}
	return profile, nil
}

func writeConfigFile(configPath string, config *CLIConfig) error {
	configDir := filepath.Dir(configPath)
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return NewConfigError(fmt.Sprintf("failed to create config directory: %v", err))
	}
	if err := os.Chmod(configDir, 0700); err != nil {
		return NewConfigError(fmt.Sprintf("failed to protect config directory permissions: %v", err))
	}

	configToWrite := *config
	if config.serverPrimaryFromEnvironment {
		var saved CLIConfig
		if data, err := os.ReadFile(configPath); err == nil && yaml.Unmarshal(data, &saved) == nil {
			configToWrite.Server.Primary = saved.Server.Primary
		} else {
			configToWrite.Server.Primary = ""
		}
		configToWrite.serverPrimaryFromEnvironment = false
	}
	if config.emojiFromEnvironment {
		var saved CLIConfig
		if data, err := os.ReadFile(configPath); err == nil && yaml.Unmarshal(data, &saved) == nil {
			configToWrite.Output.Emoji = saved.Output.Emoji
		} else {
			configToWrite.Output.Emoji = nil
		}
		configToWrite.emojiFromEnvironment = false
	}
	environmentToken := os.Getenv("WTHR_TOKEN")
	if environmentToken == "" {
		environmentToken = os.Getenv("TOKEN")
	}
	if environmentToken != "" && configToWrite.Auth.Token == environmentToken {
		configToWrite.Auth.Token = ""
	}
	data, err := yaml.Marshal(&configToWrite)
	if err != nil {
		return NewConfigError(fmt.Sprintf("failed to marshal config: %v", err))
	}

	if err := os.WriteFile(configPath, data, 0600); err != nil {
		return NewConfigError(fmt.Sprintf("failed to write config: %v", err))
	}
	if err := os.Chmod(configPath, 0600); err != nil {
		return NewConfigError(fmt.Sprintf("failed to protect config file permissions: %v", err))
	}

	return nil
}

// SaveToken saves the token to the token file
func SaveToken(token string) error {
	tokenPath, err := TokenPath()
	if err != nil {
		return NewConfigError(fmt.Sprintf("failed to get token path: %v", err))
	}

	configDir := filepath.Dir(tokenPath)
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return NewConfigError(fmt.Sprintf("failed to create config directory: %v", err))
	}

	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0600); err != nil {
		return NewConfigError(fmt.Sprintf("failed to write token: %v", err))
	}
	if err := os.Chmod(tokenPath, 0600); err != nil {
		return NewConfigError(fmt.Sprintf("failed to protect token file permissions: %v", err))
	}

	return nil
}

// InitConfig initializes a new configuration file
func InitConfig() error {
	configPath, err := ConfigPath()
	if err != nil {
		return NewConfigError(fmt.Sprintf("failed to get config path: %v", err))
	}

	if _, err := os.Stat(configPath); err == nil {
		return NewConfigError("config file already exists")
	}

	config := DefaultConfig()
	if err := SaveConfig(config); err != nil {
		return err
	}

	fmt.Printf("Configuration file created at: %s\n", configPath)
	return nil
}

// GetConfigValue returns a specific configuration value
// Supports dot notation: server.primary, output.format, etc.
func GetConfigValue(key string) (string, error) {
	config, err := LoadConfig()
	if err != nil {
		return "", err
	}

	switch key {
	case "server.primary":
		return config.Server.Primary, nil
	case "server.api_version":
		return config.Server.APIVersion, nil
	case "server.timeout":
		return config.Server.Timeout, nil
	case "auth.token":
		return config.Auth.Token, nil
	case "output.format":
		return config.Output.Format, nil
	case "output.color":
		return config.Output.Color, nil
	case "output.emoji":
		if config.Output.Emoji == nil {
			return "auto", nil
		}
		return fmt.Sprintf("%t", *config.Output.Emoji), nil
	case "tui.theme":
		return config.TUI.Theme, nil
	case "location":
		return config.Location, nil
	case "debug":
		return fmt.Sprintf("%t", config.Debug), nil
	default:
		return "", NewConfigError(fmt.Sprintf("unknown config key: %s", key))
	}
}

// SetConfigValue sets a specific configuration value
// Supports dot notation: server.primary, output.format, etc.
func SetConfigValue(key, value string) error {
	config, err := LoadConfig()
	if err != nil {
		return err
	}

	switch key {
	case "server.primary":
		config.Server.Primary = value
	case "server.api_version":
		config.Server.APIVersion = value
	case "server.timeout":
		config.Server.Timeout = value
	case "auth.token":
		config.Auth.Token = value
	case "output.format":
		if !validOutputFormat(value) {
			return NewConfigError("output.format must be table, json, or plain")
		}
		config.Output.Format = value
	case "output.color":
		if value != "auto" && value != "yes" && value != "no" {
			enabled, err := appconfig.ParseBool(value, false)
			if err != nil {
				return NewConfigError("output.color must be auto or a boolean value")
			}
			if enabled {
				value = display.ColorModeYes
			} else {
				value = display.ColorModeNo
			}
		}
		config.Output.Color = value
	case "output.emoji":
		if value == "auto" {
			config.Output.Emoji = nil
			break
		}
		enabled, err := appconfig.ParseBool(value, false)
		if err != nil {
			return NewConfigError("output.emoji must be true, false, or auto")
		}
		config.Output.Emoji = &enabled
	case "tui.theme":
		if value != "dark" && value != "light" && value != "system" {
			return NewConfigError("tui.theme must be dark, light, or system")
		}
		config.TUI.Theme = value
	case "location":
		config.Location = value
	case "debug":
		config.Debug = parseBoolValue(value)
	default:
		return NewConfigError(fmt.Sprintf("unknown config key: %s", key))
	}

	return SaveConfig(config)
}

// parseBoolValue parses a boolean string value
// Supports: true/false, yes/no, 1/0, on/off, enable/disable per AI.md requirements
func parseBoolValue(value string) bool {
	v := strings.ToLower(strings.TrimSpace(value))
	switch v {
	case "true", "yes", "1", "on", "enable", "enabled", "yep", "yup", "yeah", "aye", "si", "oui", "da", "hai", "affirmative":
		return true
	default:
		return false
	}
}
