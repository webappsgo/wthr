package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// withGlobalConfig sets the global config for the duration of the test and
// restores whatever was there before, so tests never leak state into each
// other (the package uses a single package-level var).
func withGlobalConfig(t *testing.T, cfg *AppConfig) {
	t.Helper()
	prev := GetGlobalConfig()
	SetGlobalConfig(cfg)
	t.Cleanup(func() {
		SetGlobalConfig(prev)
	})
}

func TestRandomPort(t *testing.T) {
	for i := 0; i < 50; i++ {
		p := randomPort()
		if p < 64000 || p > 64999 {
			t.Fatalf("randomPort() = %d, want value in [64000, 64999]", p)
		}
	}
}

func TestCommandHelpRecognizesSubcommandHelpForms(t *testing.T) {
	commands := []string{"shell", "service", "maintenance", "update"}
	cases := []struct {
		args []string
		want string
		ok   bool
	}{
		{[]string{"--shell", "--help"}, "shell", true},
		{[]string{"--service", "-h"}, "service", true},
		{[]string{"--maintenance", "help"}, "maintenance", true},
		{[]string{"--port", "80", "--update", "help"}, "update", true},
		{[]string{"--help"}, "", false},
		{[]string{"--shell", "completions"}, "", false},
	}
	for _, tc := range cases {
		got, ok := commandHelp(tc.args, commands...)
		if got != tc.want || ok != tc.ok {
			t.Errorf("commandHelp(%v) = %q,%v want %q,%v", tc.args, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLoadExplicitDebugFlagOverridesModeDefault(t *testing.T) {
	for _, test := range []struct {
		name  string
		args  []string
		debug string
	}{
		{"explicit false", []string{"--mode=debug", "--debug=false", "--help"}, "false"},
		{"explicit true", []string{"--mode=production", "--debug", "--help"}, "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("MODE", "")
			t.Setenv("DEBUG", "")
			if _, err := Load(test.args); err != nil {
				t.Fatalf("Load(%v) error = %v", test.args, err)
			}
			if got := os.Getenv("DEBUG"); got != test.debug {
				t.Errorf("DEBUG = %q, want %q", got, test.debug)
			}
		})
	}
}

func TestServerTerminalOutputConfig(t *testing.T) {
	var cfg AppConfig
	if err := yaml.Unmarshal([]byte("server:\n  output:\n    color: no\n    emoji: false\n"), &cfg); err != nil {
		t.Fatalf("unmarshal output preferences: %v", err)
	}
	if cfg.Server.Output.Color != "no" {
		t.Errorf("output.color = %q, want no", cfg.Server.Output.Color)
	}
	if cfg.Server.Output.Emoji == nil || *cfg.Server.Output.Emoji {
		t.Errorf("output.emoji = %v, want false", cfg.Server.Output.Emoji)
	}
}

func TestComplianceConfigEnablesModeForAnyStandard(t *testing.T) {
	if (ComplianceConfig{}).Enabled() {
		t.Fatal("compliance mode enabled with no standards configured")
	}
	standards := []ComplianceConfig{
		{GDPR: true}, {CCPA: true}, {HIPAA: true}, {SOC2: true}, {PCIDSS: true},
		{ISO27001: true}, {FedRAMP: true}, {LGPD: true}, {PIPEDA: true}, {APPI: true}, {PDPA: true},
	}
	for _, standard := range standards {
		if !standard.Enabled() {
			t.Errorf("Enabled() = false for standard %+v", standard)
		}
	}
}

func TestGetDefaultFQDN(t *testing.T) {
	got := getDefaultFQDN()
	if got == "" {
		t.Error("getDefaultFQDN() returned empty string")
	}
}

func TestDefaultEmailAddressForHost(t *testing.T) {
	tests := []struct {
		name      string
		localPart string
		host      string
		want      string
	}{
		{"empty host falls back", "admin", "", "admin@wthr.top"},
		{"localhost falls back", "admin", "localhost", "admin@wthr.top"},
		{"IP address falls back", "admin", "192.168.1.1", "admin@wthr.top"},
		{"no dot falls back", "admin", "myhost", "admin@wthr.top"},
		{"valid FQDN kept", "admin", "example.com", "admin@example.com"},
		{"host with port strips port", "admin", "example.com:8080", "admin@example.com"},
		{"uppercase host lowercased", "admin", "EXAMPLE.COM", "admin@example.com"},
		{"empty local part defaults to admin", "", "example.com", "admin@example.com"},
		{"custom local part kept", "support", "example.com", "support@example.com"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := defaultEmailAddressForHost(tt.localPart, tt.host)
			if got != tt.want {
				t.Errorf("defaultEmailAddressForHost(%q, %q) = %q, want %q", tt.localPart, tt.host, got, tt.want)
			}
		})
	}
}

func TestDefaultEmailAddress(t *testing.T) {
	t.Run("nil config falls back to wthr.top", func(t *testing.T) {
		got := DefaultEmailAddress("admin", nil)
		if got != "admin@wthr.top" {
			t.Errorf("DefaultEmailAddress() = %q, want admin@wthr.top", got)
		}
	})

	t.Run("uses config FQDN", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{FQDN: "weather.example.com"}}
		got := DefaultEmailAddress("admin", cfg)
		if got != "admin@weather.example.com" {
			t.Errorf("DefaultEmailAddress() = %q, want admin@weather.example.com", got)
		}
	})

	t.Run("config with localhost FQDN falls back", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{FQDN: "localhost"}}
		got := DefaultEmailAddress("admin", cfg)
		if got != "admin@wthr.top" {
			t.Errorf("DefaultEmailAddress() = %q, want admin@wthr.top", got)
		}
	})
}

func TestAppConfig_GetAdminPath(t *testing.T) {
	tests := []struct {
		name string
		cfg  *AppConfig
		want string
	}{
		{"nil receiver defaults", nil, "administration"},
		{"empty admin path defaults", &AppConfig{}, "administration"},
		{"custom admin path kept", &AppConfig{Server: ServerSettings{AdminPath: "backoffice"}}, "backoffice"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.GetAdminPath(); got != tt.want {
				t.Errorf("GetAdminPath() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppConfig_GetAPIVersion(t *testing.T) {
	tests := []struct {
		name string
		cfg  *AppConfig
		want string
	}{
		{"nil receiver defaults", nil, "v1"},
		{"empty api version defaults", &AppConfig{}, "v1"},
		{"custom api version kept", &AppConfig{Server: ServerSettings{APIVersion: "v2"}}, "v2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.GetAPIVersion(); got != tt.want {
				t.Errorf("GetAPIVersion() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppConfig_GetAPIPath(t *testing.T) {
	cfg := &AppConfig{Server: ServerSettings{APIVersion: "v3"}}
	if got := cfg.GetAPIPath(); got != "/api/v3" {
		t.Errorf("GetAPIPath() = %q, want /api/v3", got)
	}

	cfg = &AppConfig{}
	if got := cfg.GetAPIPath(); got != "/api/v1" {
		t.Errorf("GetAPIPath() = %q, want /api/v1 (default)", got)
	}
}

func TestAppConfig_GetAdminAPIPath(t *testing.T) {
	cfg := &AppConfig{Server: ServerSettings{APIVersion: "v1", AdminPath: "backoffice"}}
	if got := cfg.GetAdminAPIPath(); got != "/api/v1/server/backoffice" {
		t.Errorf("GetAdminAPIPath() = %q, want /api/v1/server/backoffice", got)
	}

	cfg = &AppConfig{}
	if got := cfg.GetAdminAPIPath(); got != "/api/v1/server/administration" {
		t.Errorf("GetAdminAPIPath() = %q, want /api/v1/server/administration (defaults)", got)
	}
}

func TestValidateServerUpdate(t *testing.T) {
	t.Run("normalizes legacy channels", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{Update: UpdateConfig{Branch: "daily"}}}
		validateServerUpdate(cfg)
		if cfg.Server.Update.Branch != "devel" {
			t.Fatalf("branch = %q, want devel", cfg.Server.Update.Branch)
		}
	})
	t.Run("resets invalid values", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{Update: UpdateConfig{Branch: "unknown", DeferDays: 366}}}
		validateServerUpdate(cfg)
		if cfg.Server.Update.Branch != "stable" || cfg.Server.Update.DeferDays != 0 {
			t.Fatalf("update config = %#v, want stable with zero defer days", cfg.Server.Update)
		}
	})
}

func TestGetConfigPath(t *testing.T) {
	got := getConfigPath()
	if os.Geteuid() == 0 {
		if got != "/etc/webappsgo/wthr/server.yml" {
			t.Errorf("getConfigPath() as root = %q, want /etc/webappsgo/wthr/server.yml", got)
		}
		return
	}

	home, err := os.UserHomeDir()
	if err != nil {
		if got != "server.yml" {
			t.Errorf("getConfigPath() without home = %q, want server.yml", got)
		}
		return
	}

	want := filepath.Join(home, ".config", "webappsgo", "wthr", "server.yml")
	if got != want {
		t.Errorf("getConfigPath() = %q, want %q", got, want)
	}
}

func TestFindConfigFile(t *testing.T) {
	t.Run("finds file via CONFIG_DIR", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "server.yml")
		if err := os.WriteFile(path, []byte("server:\n  fqdn: example.com\n"), 0644); err != nil {
			t.Fatalf("failed to write test config: %v", err)
		}

		t.Setenv("CONFIG_DIR", dir)

		got := findConfigFile()
		if got != path {
			t.Errorf("findConfigFile() = %q, want %q", got, path)
		}
	})

	t.Run("CONFIG_DIR locates a first-run file that is not created yet", func(t *testing.T) {
		dir := t.TempDir()

		t.Setenv("CONFIG_DIR", dir)

		got := findConfigFile()
		missing := filepath.Join(dir, "server.yml")
		if got != missing {
			t.Errorf("findConfigFile() = %q, want configured first-run path %q", got, missing)
		}
	})

	t.Run("migrates server.yaml to server.yml via standard path", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root: standard path is /etc/webappsgo/wthr, skipping to avoid host side effects")
		}

		dir := t.TempDir()
		stdDir := filepath.Join(dir, ".config", "webappsgo", "wthr")
		if err := os.MkdirAll(stdDir, 0755); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		yamlPath := filepath.Join(stdDir, "server.yaml")
		if err := os.WriteFile(yamlPath, []byte("server:\n  fqdn: legacy.example.com\n"), 0644); err != nil {
			t.Fatalf("failed to write legacy config: %v", err)
		}

		t.Setenv("HOME", dir)
		t.Setenv("CONFIG_DIR", "")

		got := findConfigFile()
		want := filepath.Join(stdDir, "server.yml")
		if got != want {
			t.Errorf("findConfigFile() = %q, want %q (migrated)", got, want)
		}
		if _, err := os.Stat(want); err != nil {
			t.Errorf("expected server.yml to exist after migration: %v", err)
		}
		if _, err := os.Stat(yamlPath); !os.IsNotExist(err) {
			t.Errorf("expected server.yaml to be removed after migration, stat err = %v", err)
		}
	})
}

func TestCreateDefaultConfig(t *testing.T) {
	t.Run("creates config file with header", func(t *testing.T) {
		t.Setenv("DOMAIN", "")
		t.Setenv("HOSTNAME", "")
		dir := t.TempDir()
		path := filepath.Join(dir, "nested", "server.yml")

		cfg := &AppConfig{Server: ServerSettings{FQDN: "example.com", Mode: "production"}}
		if err := createDefaultConfig(cfg, path); err != nil {
			t.Fatalf("createDefaultConfig() unexpected error: %v", err)
		}

		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("failed to read created config: %v", err)
		}
		if len(data) == 0 {
			t.Error("created config file is empty")
		}
		if !containsBytes(data, []byte("Base configuration. Files in server.d/ override it")) {
			t.Error("created config file missing header comment")
		}
		if !containsBytes(data, []byte("example.com")) {
			t.Error("created config file missing marshalled fqdn value")
		}
	})

	t.Run("fails when path is unwritable directory", func(t *testing.T) {
		dir := t.TempDir()
		// Create a file where a directory is expected so MkdirAll fails.
		blocker := filepath.Join(dir, "blocker")
		if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		badPath := filepath.Join(blocker, "sub", "server.yml")

		cfg := &AppConfig{}
		if err := createDefaultConfig(cfg, badPath); err == nil {
			t.Error("createDefaultConfig() expected error for unwritable path, got nil")
		}
	})
}

func TestDefaultUserConfig(t *testing.T) {
	cfg := DefaultAppConfig()
	if cfg.Users.Enabled {
		t.Fatal("multi-user mode defaults to enabled, want admin-only mode")
	}
	if cfg.Users.Registration.Mode != "open" {
		t.Fatalf("registration mode default = %q, want open when multi-user is enabled", cfg.Users.Registration.Mode)
	}
	if len(cfg.Users.UsernameBlocklistExtra) != 0 {
		t.Fatalf("extra username blocklist default = %#v, want empty", cfg.Users.UsernameBlocklistExtra)
	}
	if len(cfg.Users.Registration.AllowedDomains) != 0 || len(cfg.Users.Registration.BlockedDomains) != 0 {
		t.Fatalf("registration domain defaults = allowed %#v, blocked %#v; want empty lists", cfg.Users.Registration.AllowedDomains, cfg.Users.Registration.BlockedDomains)
	}
}

func TestInfrastructureNotificationDefaults(t *testing.T) {
	cfg := DefaultAppConfig()
	if got := cfg.Server.Notifications.WebUI; got.Duration != 3 || got.WarningDuration != 5 {
		t.Errorf("web UI notification defaults = %+v, want duration 3 and warning duration 5", got)
	}
	if got := cfg.Server.Notifications.DatabaseError; !got.Enabled || got.Failures != 3 || got.CheckInterval != "1m" || got.Repeat != "24h" {
		t.Errorf("database error defaults = %+v", got)
	}
	if got := cfg.Server.Notifications.DiskLow; !got.Enabled || got.ThresholdPercent != 85 || got.CheckInterval != "5m" || got.Repeat != "24h" {
		t.Errorf("disk low defaults = %+v", got)
	}
}

func containsBytes(haystack, needle []byte) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && indexBytes(haystack, needle) >= 0)
}

func indexBytes(haystack, needle []byte) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func TestLoadConfig_ExistingValidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	yamlContent := `
server:
  fqdn: weather.example.com
  mode: production
user:
  enabled: true
  username_blocklist_extra:
    - custom-name
    - project-test
  registration:
    mode: open
    allowed_domains:
      - example.com
    blocked_domains:
      - blocked.example
`
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	t.Setenv("CONFIG_DIR", dir)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if cfg.Server.FQDN != "weather.example.com" {
		t.Errorf("LoadConfig() FQDN = %q, want weather.example.com", cfg.Server.FQDN)
	}
	if cfg.Users.Registration.Mode != "open" {
		t.Errorf("LoadConfig() registration mode = %q, want open", cfg.Users.Registration.Mode)
	}
	if len(cfg.Users.UsernameBlocklistExtra) != 2 || cfg.Users.UsernameBlocklistExtra[0] != "custom-name" || cfg.Users.UsernameBlocklistExtra[1] != "project-test" {
		t.Errorf("LoadConfig() username blocklist extras = %#v", cfg.Users.UsernameBlocklistExtra)
	}
	if len(cfg.Users.Registration.AllowedDomains) != 1 || cfg.Users.Registration.AllowedDomains[0] != "example.com" || len(cfg.Users.Registration.BlockedDomains) != 1 || cfg.Users.Registration.BlockedDomains[0] != "blocked.example" {
		t.Errorf("LoadConfig() registration domains = allowed %#v, blocked %#v", cfg.Users.Registration.AllowedDomains, cfg.Users.Registration.BlockedDomains)
	}
}

func TestRegistrationEmailDomainAllowed(t *testing.T) {
	cases := []struct {
		name    string
		allowed []string
		blocked []string
		email   string
		want    bool
	}{
		{name: "empty lists allow any valid domain", email: "user@example.com", want: true},
		{name: "allowed domains are case insensitive", allowed: []string{"EXAMPLE.COM"}, email: "user@example.com", want: true},
		{name: "allowed list rejects other domains", allowed: []string{"example.com"}, email: "user@other.com", want: false},
		{name: "blocked list rejects matching domain", blocked: []string{"EXAMPLE.COM"}, email: "user@example.com", want: false},
		{name: "blocked domain takes precedence", allowed: []string{"example.com"}, blocked: []string{"example.com"}, email: "user@example.com", want: false},
		{name: "subdomains do not match exact entries", allowed: []string{"example.com"}, email: "user@sub.example.com", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			withGlobalConfig(t, &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{AllowedDomains: tc.allowed, BlockedDomains: tc.blocked}}})
			if got := IsRegistrationEmailDomainAllowed(tc.email); got != tc.want {
				t.Errorf("IsRegistrationEmailDomainAllowed(%q) = %v, want %v", tc.email, got, tc.want)
			}
		})
	}
}

// AI.md requirements: an unknown key is not a startup failure - the known keys
// still apply and the rest of the config falls back to its defaults.
func TestLoadConfig_UnknownFieldIgnored(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	yamlContent := `
server:
  fqdn: weather.example.com
not_a_real_field: true
`
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	t.Setenv("CONFIG_DIR", dir)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if cfg.Server.FQDN != "weather.example.com" {
		t.Errorf("LoadConfig() FQDN = %q, want weather.example.com", cfg.Server.FQDN)
	}
}

// AI.md requirements: "Never crash on config - server must start with sane
// defaults." A file that cannot be parsed warns and yields the defaults.
func TestLoadConfig_MalformedYAMLFallsBackToDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	// Invalid YAML: mismatched indentation / broken mapping.
	yamlContent := "server:\n  fqdn: [unterminated\n"
	if err := os.WriteFile(path, []byte(yamlContent), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}

	t.Setenv("CONFIG_DIR", dir)

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() must not fail on malformed YAML, got: %v", err)
	}
	if cfg.Server.AdminPath != "administration" {
		t.Errorf("LoadConfig() admin_path = %q, want the default administration", cfg.Server.AdminPath)
	}
	if cfg.Server.Cache.Type != "memory" {
		t.Errorf("LoadConfig() cache.type = %q, want the default memory", cfg.Server.Cache.Type)
	}
}

func TestLoadConfig_DefaultsWhenNoFileFound(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: LoadConfig() would write to /etc/webappsgo/wthr, skipping to avoid host side effects")
	}

	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CONFIG_DIR", "")

	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() unexpected error: %v", err)
	}
	if cfg.Server.AdminPath != "administration" {
		t.Errorf("LoadConfig() default AdminPath = %q, want administration", cfg.Server.AdminPath)
	}
	if cfg.Users.Registration.Mode != "open" {
		t.Errorf("LoadConfig() default registration mode = %q, want open", cfg.Users.Registration.Mode)
	}

	created := filepath.Join(dir, ".config", "webappsgo", "wthr", "server.yml")
	if _, err := os.Stat(created); err != nil {
		t.Errorf("expected default config to be created at %q: %v", created, err)
	}
}

func TestSaveConfig(t *testing.T) {
	t.Setenv("DOMAIN", "")
	t.Setenv("HOSTNAME", "")
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  fqdn: placeholder.example.com\n"), 0644); err != nil {
		t.Fatalf("setup failed: %v", err)
	}

	t.Setenv("CONFIG_DIR", dir)

	cfg := &AppConfig{Server: ServerSettings{FQDN: "saved.example.com"}}
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig() unexpected error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("failed to read saved config: %v", err)
	}
	if !containsBytes(data, []byte("saved.example.com")) {
		t.Error("SaveConfig() did not persist the fqdn value")
	}
}

func TestSetGlobalConfig_GetGlobalConfig(t *testing.T) {
	cfg := &AppConfig{Server: ServerSettings{FQDN: "global.example.com"}}
	withGlobalConfig(t, cfg)

	got := GetGlobalConfig()
	if got != cfg {
		t.Error("GetGlobalConfig() did not return the config set by SetGlobalConfig()")
	}
}

func TestUpdateWebRobots(t *testing.T) {
	t.Run("errors when global config not initialized", func(t *testing.T) {
		withGlobalConfig(t, nil)
		if errs := UpdateWebRobots([]string{"/"}, nil); len(errs) == 0 {
			t.Error("UpdateWebRobots() expected an error when global config is nil")
		}
	})

	t.Run("rejects an invalid path without saving", func(t *testing.T) {
		cfg := &AppConfig{}
		withGlobalConfig(t, cfg)
		if errs := UpdateWebRobots([]string{"/"}, []string{"private"}); len(errs) != 1 || errs[0].Field != "web.robots.deny" {
			t.Fatalf("UpdateWebRobots() errors = %v, want one for web.robots.deny", errs)
		}
		if len(cfg.Web.Robots.Deny) != 0 {
			t.Errorf("Web.Robots.Deny = %v, invalid input must not be applied", cfg.Web.Robots.Deny)
		}
	})

	t.Run("updates and persists the allow and deny paths", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "server.yml")
		if err := os.WriteFile(path, []byte("server:\n  fqdn: example.com\n"), 0644); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		t.Setenv("CONFIG_DIR", dir)

		cfg := &AppConfig{}
		withGlobalConfig(t, cfg)

		if errs := UpdateWebRobots([]string{"/", "/api", "/health"}, []string{"/private"}); len(errs) != 0 {
			t.Fatalf("UpdateWebRobots() unexpected errors: %v", errs)
		}
		if len(cfg.Web.Robots.Allow) != 3 || len(cfg.Web.Robots.Deny) != 1 || cfg.Web.Robots.Deny[0] != "/private" {
			t.Errorf("Web.Robots = %+v, not updated", cfg.Web.Robots)
		}
		saved, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read saved web area config: %v", err)
		}
		if !strings.Contains(string(saved), "/private") || !strings.Contains(string(saved), "/health") {
			t.Errorf("server.yml does not hold the saved allow and deny paths:\n%s", saved)
		}
	})
}

func TestUpdateWebSecurityTxt(t *testing.T) {
	t.Run("errors when global config not initialized", func(t *testing.T) {
		withGlobalConfig(t, nil)
		if err := UpdateWebSecurityTxt("Contact: mailto:security@example.com"); err == nil {
			t.Error("UpdateWebSecurityTxt() expected error when global config is nil")
		}
	})

	t.Run("updates and persists security.txt", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "server.yml")
		if err := os.WriteFile(path, []byte("server:\n  fqdn: example.com\n"), 0644); err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		t.Setenv("CONFIG_DIR", dir)

		cfg := &AppConfig{}
		withGlobalConfig(t, cfg)

		content := "Contact: mailto:security@example.com"
		if err := UpdateWebSecurityTxt(content); err != nil {
			t.Fatalf("UpdateWebSecurityTxt() unexpected error: %v", err)
		}
		if cfg.Web.SecurityTxt != content {
			t.Errorf("Web.SecurityTxt = %q, not updated", cfg.Web.SecurityTxt)
		}
	})
}

func TestIsMultiUserEnabled(t *testing.T) {
	t.Run("nil global config defaults to admin-only", func(t *testing.T) {
		withGlobalConfig(t, nil)
		if IsMultiUserEnabled() {
			t.Error("IsMultiUserEnabled() = true, want false when global config is nil")
		}
	})

	t.Run("respects configured value true", func(t *testing.T) {
		withGlobalConfig(t, &AppConfig{Users: UsersConfig{Enabled: true}})
		if !IsMultiUserEnabled() {
			t.Error("IsMultiUserEnabled() = false, want true")
		}
	})

	t.Run("respects configured value false", func(t *testing.T) {
		withGlobalConfig(t, &AppConfig{Users: UsersConfig{Enabled: false}})
		if IsMultiUserEnabled() {
			t.Error("IsMultiUserEnabled() = true, want false")
		}
	})
}

func TestGetRegistrationMode(t *testing.T) {
	tests := []struct {
		name string
		cfg  *AppConfig
		want string
	}{
		{"nil config defaults to open", nil, "open"},
		{"unset mode defaults to open", &AppConfig{}, "open"},
		{"unknown value defaults to open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "bogus"}}}, "open"},
		{"canonical open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "open"}}}, "open"},
		{"canonical private", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "private"}}}, "private"},
		{"undefined invite falls back to open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "invite"}}}, "open"},
		{"undefined disabled falls back to open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "disabled"}}}, "open"},
		{"undefined admin_only falls back to open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "admin_only"}}}, "open"},
		{"legacy public falls back to open", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: "public"}}}, "open"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withGlobalConfig(t, tt.cfg)
			if got := GetRegistrationMode(); got != tt.want {
				t.Errorf("GetRegistrationMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGetUserInviteExpiration(t *testing.T) {
	tests := []struct {
		name string
		cfg  *AppConfig
		want time.Duration
	}{
		{"nil config defaults to 7d", nil, 7 * 24 * time.Hour},
		{"empty value defaults to 7d", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{}}}, 7 * 24 * time.Hour},
		{"1h", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "1h"}}}, time.Hour},
		{"6h", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "6h"}}}, 6 * time.Hour},
		{"24h", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "24h"}}}, 24 * time.Hour},
		{"48h", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "48h"}}}, 48 * time.Hour},
		{"7d", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "7d"}}}, 7 * 24 * time.Hour},
		{"unsupported duration defaults to 7d", &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{InviteExpiration: "2d"}}}, 7 * 24 * time.Hour},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withGlobalConfig(t, tt.cfg)
			if got := GetUserInviteExpiration(); got != tt.want {
				t.Errorf("GetUserInviteExpiration() = %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRegistrationModeQueries(t *testing.T) {
	tests := []struct {
		mode        string
		wantOpen    bool
		wantPrivate bool
	}{
		{"open", true, false},
		{"private", false, true},
		{"invite", true, false},
		{"admin_only", true, false},
		{"disabled", true, false},
		{"public", true, false},
		{"", true, false},
	}

	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			withGlobalConfig(t, &AppConfig{Users: UsersConfig{Registration: RegistrationConfig{Mode: tt.mode}}})

			if got := IsRegistrationOpen(); got != tt.wantOpen {
				t.Errorf("IsRegistrationOpen() = %v, want %v", got, tt.wantOpen)
			}
			if got := IsRegistrationPrivate(); got != tt.wantPrivate {
				t.Errorf("IsRegistrationPrivate() = %v, want %v", got, tt.wantPrivate)
			}
		})
	}
}

// TestDefaultI2PConfig verifies the opt-in defaults per AI.md requirements
func TestDefaultI2PConfig(t *testing.T) {
	cfg := DefaultI2PConfig()
	if cfg.Enabled {
		t.Error("DefaultI2PConfig().Enabled must be false: I2P is strictly opt-in")
	}
	if cfg.Expose {
		t.Error("DefaultI2PConfig().Expose must be false: overlay addresses are private by default")
	}
	if cfg.SAMAddress != "127.0.0.1:7656" {
		t.Errorf("SAMAddress = %q, want 127.0.0.1:7656", cfg.SAMAddress)
	}
	if cfg.VirtualPort != 80 || cfg.SignatureType != 7 || cfg.BootstrapTimeout != 300 {
		t.Errorf("unexpected defaults: %+v", cfg)
	}
	if cfg.InboundLength != 3 || cfg.OutboundLength != 3 {
		t.Errorf("tunnel lengths = %d/%d, want 3/3", cfg.InboundLength, cfg.OutboundLength)
	}
	if cfg.InboundQuantity != 5 || cfg.OutboundQuantity != 5 {
		t.Errorf("tunnel quantities = %d/%d, want 5/5", cfg.InboundQuantity, cfg.OutboundQuantity)
	}
	if errs := ValidateI2PConfig(&cfg); len(errs) != 0 {
		t.Errorf("ValidateI2PConfig(defaults) = %v, want no errors", errs)
	}
}

// TestValidateI2PConfig covers every documented boundary per AI.md requirements
func TestValidateI2PConfig(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*I2PConfig)
		wantField string
	}{
		{"virtual port zero", func(c *I2PConfig) { c.VirtualPort = 0 }, "virtual_port"},
		{"virtual port too high", func(c *I2PConfig) { c.VirtualPort = 65536 }, "virtual_port"},
		{"inbound length too high", func(c *I2PConfig) { c.InboundLength = 8 }, "inbound_length"},
		{"inbound length negative", func(c *I2PConfig) { c.InboundLength = -1 }, "inbound_length"},
		{"outbound length too high", func(c *I2PConfig) { c.OutboundLength = 8 }, "outbound_length"},
		{"inbound quantity zero", func(c *I2PConfig) { c.InboundQuantity = 0 }, "inbound_quantity"},
		{"outbound quantity too high", func(c *I2PConfig) { c.OutboundQuantity = 17 }, "outbound_quantity"},
		{"signature type unsupported", func(c *I2PConfig) { c.SignatureType = 3 }, "signature_type"},
		{"bootstrap timeout too low", func(c *I2PConfig) { c.BootstrapTimeout = 29 }, "bootstrap_timeout"},
		{"bootstrap timeout too high", func(c *I2PConfig) { c.BootstrapTimeout = 601 }, "bootstrap_timeout"},
		{"sam address missing port", func(c *I2PConfig) { c.SAMAddress = "127.0.0.1" }, "sam_address"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := DefaultI2PConfig()
			tt.mutate(&cfg)
			errs := ValidateI2PConfig(&cfg)
			if len(errs) == 0 {
				t.Fatalf("ValidateI2PConfig() accepted an invalid %s", tt.wantField)
			}
			found := false
			for _, e := range errs {
				if e.Field == tt.wantField {
					found = true
				}
				if e.Error() == "" {
					t.Error("ValidationError.Error() returned an empty string")
				}
			}
			if !found {
				t.Errorf("ValidateI2PConfig() = %v, want an error on field %q", errs, tt.wantField)
			}
		})
	}

	// Signature type 0 is the documented legacy alternative and must pass
	legacy := DefaultI2PConfig()
	legacy.SignatureType = 0
	if errs := ValidateI2PConfig(&legacy); len(errs) != 0 {
		t.Errorf("ValidateI2PConfig(signature_type=0) = %v, want no errors", errs)
	}

	if errs := ValidateI2PConfig(nil); len(errs) == 0 {
		t.Error("ValidateI2PConfig(nil) must report an error")
	}
}

// TestNormalizeI2PConfig verifies AI.md requirements's warn-and-default behavior:
// a bad value is replaced, never a startup failure
func TestNormalizeI2PConfig(t *testing.T) {
	cfg := I2PConfig{
		Enabled:          true,
		SAMAddress:       "   ",
		VirtualPort:      0,
		InboundLength:    99,
		OutboundLength:   -4,
		InboundQuantity:  0,
		OutboundQuantity: 900,
		SignatureType:    42,
		BootstrapTimeout: 5,
	}
	NormalizeI2PConfig(&cfg)

	defaults := DefaultI2PConfig()
	if !cfg.Enabled {
		t.Error("NormalizeI2PConfig() must not clear an explicitly enabled flag")
	}
	if cfg.SAMAddress != defaults.SAMAddress {
		t.Errorf("SAMAddress = %q, want %q", cfg.SAMAddress, defaults.SAMAddress)
	}
	if errs := ValidateI2PConfig(&cfg); len(errs) != 0 {
		t.Errorf("normalized config still invalid: %v", errs)
	}

	// A nil pointer must be a no-op rather than a panic
	NormalizeI2PConfig(nil)
}

// TestUpdateI2PConfigRejectsInvalid verifies invalid updates never reach disk
func TestUpdateI2PConfigRejectsInvalid(t *testing.T) {
	seeded := &AppConfig{}
	seeded.Server.I2P = DefaultI2PConfig()
	withGlobalConfig(t, seeded)
	want := DefaultI2PConfig().VirtualPort
	bad := DefaultI2PConfig()
	bad.VirtualPort = 0
	errs := UpdateI2PConfig(bad)
	if len(errs) == 0 {
		t.Fatal("UpdateI2PConfig() accepted an invalid virtual_port")
	}
	if GetGlobalConfig().Server.I2P.VirtualPort != want {
		t.Error("UpdateI2PConfig() mutated the global config despite rejecting the update")
	}
}

func TestI2PInitEnvironmentSeedsOnlyFirstRun(t *testing.T) {
	t.Setenv("I2P_ENABLED", "yes")
	cfg := &AppConfig{}
	if seeded, err := SeedInitOnlyEnvironment(cfg, false); err != nil || seeded {
		t.Fatalf("later-start I2P_ENABLED seed = (%v, %v), want (false, nil)", seeded, err)
	}
	if cfg.Server.I2P.Enabled {
		t.Fatal("later-start I2P_ENABLED changed the saved setting")
	}
	if seeded, err := SeedInitOnlyEnvironment(cfg, true); err != nil || !seeded {
		t.Fatalf("first-run I2P_ENABLED seed = (%v, %v), want (true, nil)", seeded, err)
	}
	if !cfg.Server.I2P.Enabled || !cfg.Server.Features.I2P {
		t.Fatal("first-run I2P_ENABLED=yes did not enable both I2P settings")
	}
}

func TestI2PInitEnvironmentRejectsInvalidValueAndHonorsFalse(t *testing.T) {
	t.Setenv("I2P_ENABLED", "off")
	cfg := &AppConfig{}
	if seeded, err := SeedInitOnlyEnvironment(cfg, true); err != nil || !seeded {
		t.Fatalf("false I2P_ENABLED seed = (%v, %v), want (true, nil)", seeded, err)
	}
	if cfg.Server.I2P.Enabled || cfg.Server.Features.I2P {
		t.Fatal("I2P_ENABLED=off did not disable both I2P settings")
	}
	t.Setenv("I2P_ENABLED", "sometimes")
	if seeded, err := SeedInitOnlyEnvironment(cfg, true); err == nil || seeded {
		t.Fatalf("invalid I2P_ENABLED seed = (%v, %v), want (false, error)", seeded, err)
	}
}

func TestSMTPInitEnvironmentSeedsCanonicalFieldsOnlyOnFirstRun(t *testing.T) {
	for name, value := range map[string]string{
		"SMTP_HOST": "mail.example.test", "SMTP_PORT": "465", "SMTP_USERNAME": "mailer",
		"SMTP_PASSWORD": "smtp-init-secret", "SMTP_TLS": "tls", "SMTP_FROM_NAME": "Weather",
		"SMTP_FROM_EMAIL": "weather@example.test", "I2P_ENABLED": "", "CACHE_URL": "",
		"CACHE_TYPE": "", "CACHE_HOST": "", "CACHE_PORT": "", "CACHE_DB": "",
		"CACHE_USER": "", "CACHE_PASSWORD": "",
	} {
		t.Setenv(name, value)
	}
	cfg := DefaultAppConfig()
	if seeded, err := SeedInitOnlyEnvironment(cfg, false); err != nil || seeded {
		t.Fatalf("later-start SMTP seed = (%v, %v), want (false, nil)", seeded, err)
	}
	if seeded, err := SeedInitOnlyEnvironment(cfg, true); err != nil || !seeded {
		t.Fatalf("first-run SMTP seed = (%v, %v), want (true, nil)", seeded, err)
	}
	got := cfg.Notify.Email
	if got.Host != "mail.example.test" || got.Port != 465 || got.Username != "mailer" || got.TLS != "tls" || got.FromName != "Weather" || got.FromEmail != "weather@example.test" {
		t.Fatalf("SMTP config seed = %#v", got)
	}
	if got.Password != "" {
		t.Fatal("SMTP password was placed in ordinary configuration instead of secrets.yml")
	}
}

func TestCacheConnectionEnvironmentSeedsOnceAndStoresPasswordAsSecret(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("CACHE_URL", "")
	t.Setenv("CACHE_TYPE", "REDIS")
	t.Setenv("CACHE_HOST", "cache.internal")
	t.Setenv("CACHE_PORT", "6380")
	t.Setenv("CACHE_DB", "4")
	t.Setenv("CACHE_USER", "operator")
	t.Setenv("CACHE_PASSWORD", "private-cache-value")
	cfg := DefaultAppConfig()
	if seeded, err := SeedInitOnlyEnvironment(cfg, false); err != nil || seeded {
		t.Fatalf("later-start seed = (%v, %v), want (false, nil)", seeded, err)
	}
	if seeded, err := SeedInitOnlyEnvironment(cfg, true); err != nil || !seeded {
		t.Fatalf("first-run seed = (%v, %v), want (true, nil)", seeded, err)
	}
	if cfg.Server.Cache.Type != "redis" || cfg.Server.Cache.Host != "cache.internal" || cfg.Server.Cache.Port != 6380 || cfg.Server.Cache.DB != 4 || cfg.Server.Cache.Username != "operator" || cfg.Server.Cache.Password != "private-cache-value" {
		t.Fatalf("seeded cache settings = %#v", cfg.Server.Cache)
	}
	if err := SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig(): %v", err)
	}
	secretData, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("read secrets.yml: %v", err)
	}
	if !strings.Contains(string(secretData), "private-cache-value") {
		t.Fatal("cache password was not persisted to secrets.yml")
	}
	serverData, err := os.ReadFile(filepath.Join(configDir, "server.yml"))
	if err != nil {
		t.Fatalf("read server.yml: %v", err)
	}
	if strings.Contains(string(serverData), "private-cache-value") {
		t.Fatal("cache password leaked into server.yml")
	}
}

func TestCacheURLPrecedesSeparateEnvironmentSettings(t *testing.T) {
	t.Setenv("CACHE_URL", "valkeys://cache.example:6380/2")
	t.Setenv("CACHE_TYPE", "redis")
	t.Setenv("CACHE_HOST", "ignored.example")
	cfg := DefaultAppConfig()
	seeded, err := SeedInitOnlyEnvironment(cfg, true)
	if err != nil || !seeded {
		t.Fatalf("first-run seed = (%v, %v), want (true, nil)", seeded, err)
	}
	if cfg.Server.Cache.URL != "valkeys://cache.example:6380/2" || cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.Host == "ignored.example" {
		t.Fatalf("CACHE_URL did not take precedence: %#v", cfg.Server.Cache)
	}
}
