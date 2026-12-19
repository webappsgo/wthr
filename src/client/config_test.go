package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfig(t *testing.T) {
	config := DefaultConfig()

	// Per AI.md requirements: Nested YAML structure
	if config.Server.Primary != "" {
		t.Errorf("Expected no persisted server default, got %q", config.Server.Primary)
	}

	if config.Auth.Token != "" {
		t.Errorf("Expected default token to be empty, got %s", config.Auth.Token)
	}

	if config.Output.Format != "table" {
		t.Errorf("Expected default output format to be table, got %s", config.Output.Format)
	}

	if config.Output.Color != "auto" {
		t.Errorf("Expected default output color to be auto, got %s", config.Output.Color)
	}

	if config.Server.Timeout != "30s" {
		t.Errorf("Expected default timeout to be 30s, got %s", config.Server.Timeout)
	}
}

func TestConfigPath(t *testing.T) {
	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath() failed: %v", err)
	}

	if !filepath.IsAbs(path) {
		t.Errorf("Expected absolute path, got %s", path)
	}

	if filepath.Base(path) != "cli.yml" {
		t.Errorf("Expected filename to be cli.yml, got %s", filepath.Base(path))
	}
}

func TestResolveConfigSelectionMakesEscapingPathsReadOnly(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "outside.yml")
	if err := os.WriteFile(outside, []byte("output:\n  format: plain\n"), 0600); err != nil {
		t.Fatal(err)
	}

	path, readOnly, err := resolveConfigSelection(configDir, "../outside.yml")
	if err != nil {
		t.Fatalf("resolve relative outside config: %v", err)
	}
	if path != outside || !readOnly {
		t.Fatalf("resolved outside config = (%q, readOnly=%t), want (%q, true)", path, readOnly, outside)
	}

	t.Setenv("HOME", root)
	config, err := LoadConfigFromProfile("../../../outside.yml")
	if err != nil {
		t.Fatalf("load existing outside config: %v", err)
	}
	if err := SaveConfig(config); err == nil {
		t.Fatal("SaveConfig accepted an outside configuration path")
	}

	if _, _, err := resolveConfigSelection(configDir, "../missing.yml"); err != nil {
		t.Fatalf("resolve missing outside config: %v", err)
	}
	t.Setenv("HOME", root)
	if _, err := LoadConfigFromProfile("../../../missing.yml"); err == nil {
		t.Fatal("LoadConfigFromProfile accepted a missing outside configuration file")
	}
}

func TestResolveConfigSelectionDetectsSymlinkParentEscape(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	outsideDir := filepath.Join(root, "outside")
	if err := os.Mkdir(configDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(outsideDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "profile.yml"), []byte("output:\n  format: plain\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(configDir, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	path, readOnly, err := resolveConfigSelection(configDir, "linked/profile.yml")
	if err != nil {
		t.Fatalf("resolve symlink-parent config: %v", err)
	}
	if path != filepath.Join(configDir, "linked", "profile.yml") || !readOnly {
		t.Fatalf("resolved symlink-parent config = (%q, readOnly=%t), want outside path read-only", path, readOnly)
	}
}

func TestLoadConfigNonExistent(t *testing.T) {
	// Set a custom config path that doesn't exist
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	t.Setenv("TOKEN", "")

	config, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}

	if config.Server.Primary != "" {
		t.Errorf("Expected no persisted server default, got %q", config.Server.Primary)
	}
}

func TestLoadConfigUsesOnlyListedEnvironmentOverrides(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SERVER_PRIMARY", "https://ignored.example.test")
	t.Setenv("WTHR_SERVER_PRIMARY", "https://weather.example.test")
	t.Setenv("WTHR_SERVER_TIMEOUT", "45s")
	t.Setenv("WTHR_TOKEN", "environment-token")
	t.Setenv("TOKEN", "ignored-generic-token")
	t.Setenv("WTHR_OUTPUT_FORMAT", "json")
	t.Setenv("WTHR_OUTPUT_COLOR", "no")
	t.Setenv("WTHR_OUTPUT_EMOJI", "false")
	t.Setenv("WTHR_DEBUG", "yes")

	config, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}
	if config.Server.Primary != "https://weather.example.test" || config.Server.Timeout != "45s" {
		t.Errorf("server environment overrides = %q, %q", config.Server.Primary, config.Server.Timeout)
	}
	if config.Auth.Token != "environment-token" {
		t.Error("WTHR_TOKEN was not applied to the in-memory auth configuration")
	}
	if config.Output.Format != "json" || config.Output.Color != "no" {
		t.Errorf("output environment overrides = %q, %q", config.Output.Format, config.Output.Color)
	}
	if config.Output.Emoji == nil || *config.Output.Emoji {
		t.Errorf("output emoji environment override = %v, want false", config.Output.Emoji)
	}
	if !config.Debug {
		t.Error("truthy WTHR_DEBUG did not enable debug mode")
	}
}

func TestLoadConfigUsesGenericTokenOnlyWhenProjectTokenIsUnset(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTHR_TOKEN", "")
	t.Setenv("TOKEN", "generic-environment-token")
	config, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}
	if config.Auth.Token != "generic-environment-token" {
		t.Fatalf("generic TOKEN = %q, want generic environment token", config.Auth.Token)
	}
	if got, err := GetToken("", "", config); err != nil || got != "generic-environment-token" {
		t.Fatalf("GetToken() = %q, want generic environment token", got)
	}
	if err := SaveConfig(config); err != nil {
		t.Fatalf("SaveConfig() failed: %v", err)
	}
	path, err := ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "generic-environment-token") {
		t.Fatal("generic TOKEN was saved to cli.yml")
	}
}

func TestLoadConfigIgnoresUnlistedGenericServerAlias(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	t.Setenv("SERVER_PRIMARY", "https://ignored.example.test")
	config, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}
	if config.Server.Primary != "" {
		t.Fatalf("unlisted SERVER_PRIMARY changed the configured server to %q", config.Server.Primary)
	}
}

func TestLoadConfigParsesDebugEnvironmentBoolean(t *testing.T) {
	for _, test := range []struct {
		value string
		want  bool
	}{{"true", true}, {"false", false}} {
		t.Run(test.value, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("WTHR_DEBUG", test.value)
			config, err := LoadConfig()
			if err != nil {
				t.Fatalf("LoadConfig() failed: %v", err)
			}
			if config.Debug != test.want {
				t.Errorf("Debug = %t, want %t", config.Debug, test.want)
			}
		})
	}
}

func TestSaveConfigDoesNotPersistEnvironmentToken(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("WTHR_SERVER_PRIMARY", "")
	t.Setenv("WTHR_SERVER_TIMEOUT", "")
	t.Setenv("WTHR_OUTPUT_FORMAT", "")
	t.Setenv("WTHR_OUTPUT_COLOR", "")
	t.Setenv("WTHR_DEBUG", "")
	t.Setenv("WTHR_TOKEN", "environment-only-token")
	t.Setenv("TOKEN", "")

	config, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}
	if err := SaveConfig(config); err != nil {
		t.Fatalf("SaveConfig() failed: %v", err)
	}
	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath() failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved configuration: %v", err)
	}
	if strings.Contains(string(data), "environment-only-token") {
		t.Fatal("WTHR_TOKEN value was persisted to cli.yml")
	}
}

func TestSaveAndLoadConfig(t *testing.T) {
	// Set up temporary directory for config
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	// Create config with nested structure per AI.md requirements
	config := &CLIConfig{
		Server: ServerConfig{
			Primary:    "http://test.example.com",
			APIVersion: "v1",
			Timeout:    "60s",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
		Output: OutputConfig{
			Format: "json",
			Color:  "no",
		},
	}

	// Save config
	if err := SaveConfig(config); err != nil {
		t.Fatalf("SaveConfig() failed: %v", err)
	}

	// Load config
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}

	// Verify all fields
	if loaded.Server.Primary != config.Server.Primary {
		t.Errorf("Expected server %s, got %s", config.Server.Primary, loaded.Server.Primary)
	}
	if loaded.Auth.Token != config.Auth.Token {
		t.Errorf("Expected token %s, got %s", config.Auth.Token, loaded.Auth.Token)
	}
	if loaded.Output.Format != config.Output.Format {
		t.Errorf("Expected output format %s, got %s", config.Output.Format, loaded.Output.Format)
	}
	if loaded.Output.Color != config.Output.Color {
		t.Errorf("Expected output color %s, got %s", config.Output.Color, loaded.Output.Color)
	}
}

func TestInitConfig(t *testing.T) {
	// Set up temporary directory for config
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	// Initialize config
	if err := InitConfig(); err != nil {
		t.Fatalf("InitConfig() failed: %v", err)
	}

	// Verify config file exists
	configPath, _ := ConfigPath()
	if _, err := os.Stat(configPath); os.IsNotExist(err) {
		t.Error("CLIConfig file was not created")
	}

	// Try to init again (should fail)
	err := InitConfig()
	if err == nil {
		t.Error("Expected error when initializing existing config")
	}
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitConfigError {
			t.Errorf("Expected ExitConfigError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type")
	}
}

func TestGetConfigValue(t *testing.T) {
	// Set up temporary directory for config
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	// Save test config with nested structure
	config := &CLIConfig{
		Server: ServerConfig{
			Primary:    "http://test.example.com",
			APIVersion: "v1",
			Timeout:    "45s",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
		Output: OutputConfig{
			Format: "json",
			Color:  "no",
		},
		Debug: true,
	}
	_ = SaveConfig(config)

	tests := []struct {
		key      string
		expected string
	}{
		{"server.primary", "http://test.example.com"},
		{"auth.token", "test-token"},
		{"output.format", "json"},
		{"output.color", "no"},
		{"output.emoji", "auto"},
		{"debug", "true"},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			value, err := GetConfigValue(tt.key)
			if err != nil {
				t.Fatalf("GetConfigValue(%s) failed: %v", tt.key, err)
			}
			if value != tt.expected {
				t.Errorf("Expected %s, got %s", tt.expected, value)
			}
		})
	}

	// Test invalid key
	_, err := GetConfigValue("invalid_key")
	if err == nil {
		t.Error("Expected error for invalid key")
	}
}

func TestOutputEmojiEnvironmentOverrideIsNotPersisted(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := InitConfig(); err != nil {
		t.Fatalf("InitConfig() failed: %v", err)
	}
	if err := SetConfigValue("output.emoji", "true"); err != nil {
		t.Fatalf("SetConfigValue(output.emoji) failed: %v", err)
	}
	t.Setenv("WTHR_OUTPUT_EMOJI", "false")
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() failed: %v", err)
	}
	if loaded.Output.Emoji == nil || *loaded.Output.Emoji || !loaded.emojiFromEnvironment {
		t.Fatalf("environment override state = %v/%t, want false/environment", loaded.Output.Emoji, loaded.emojiFromEnvironment)
	}
	if err := SaveConfig(loaded); err != nil {
		t.Fatalf("SaveConfig() failed: %v", err)
	}
	path, err := ConfigPath()
	if err != nil {
		t.Fatalf("ConfigPath() failed: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(data), "emoji: true") {
		t.Fatalf("environment override replaced the saved output preference: %s", data)
	}
}

func TestSetConfigValue(t *testing.T) {
	// Set up temporary directory for config
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	// Initialize config
	_ = InitConfig()

	tests := []struct {
		key   string
		value string
	}{
		{"server.primary", "http://new.example.com"},
		{"auth.token", "new-token"},
		{"output.format", "json"},
		{"output.color", "no"},
		{"debug", "true"},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			if err := SetConfigValue(tt.key, tt.value); err != nil {
				t.Fatalf("SetConfigValue(%s, %s) failed: %v", tt.key, tt.value, err)
			}

			// Verify the value was set
			value, err := GetConfigValue(tt.key)
			if err != nil {
				t.Fatalf("GetConfigValue(%s) failed: %v", tt.key, err)
			}
			if value != tt.value {
				t.Errorf("Expected %s, got %s", tt.value, value)
			}
		})
	}
}

func TestSetConfigValueValidation(t *testing.T) {
	// Set up temporary directory for config
	tempDir := t.TempDir()
	t.Setenv("HOME", tempDir)

	// Initialize config
	_ = InitConfig()

	// Test invalid output format
	err := SetConfigValue("output.format", "invalid")
	if err == nil {
		t.Error("Expected error for invalid output format")
	}

	// Test invalid output color
	err = SetConfigValue("output.color", "invalid")
	if err == nil {
		t.Error("Expected error for invalid output color")
	}

	// Test invalid tui theme
	err = SetConfigValue("tui.theme", "invalid")
	if err == nil {
		t.Error("Expected error for invalid tui theme")
	}

	// Test invalid key
	err = SetConfigValue("invalid_key", "value")
	if err == nil {
		t.Error("Expected error for invalid key")
	}
}
