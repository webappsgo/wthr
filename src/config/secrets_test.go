package config

import (
	"bytes"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnsureContactWebhookSecrets(t *testing.T) {
	SetSecretGeneratedAuditHook(nil)
	var generated []string
	SetSecretGeneratedAuditHook(func(key string) { generated = append(generated, key) })
	t.Cleanup(func() { SetSecretGeneratedAuditHook(nil) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	cfg := DefaultAppConfig()
	cfg.Server.Contact.General.Webhooks["generic"] = "https://hooks.example.test/contact"

	if err := EnsureContactWebhookSecrets(cfg); err != nil {
		t.Fatalf("EnsureContactWebhookSecrets() error = %v", err)
	}
	key := "contact.general.webhooks_generic_secret"
	first, err := ReadSecret(key)
	if err != nil {
		t.Fatalf("ReadSecret() error = %v", err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(first)
	if err != nil || len(decoded) != 32 {
		t.Fatalf("webhook secret decoded length = %d, error = %v; want 32 random bytes", len(decoded), err)
	}

	cfg.Server.Contact.General.Webhooks["generic"] = "https://hooks.example.test/changed"
	if err := EnsureContactWebhookSecrets(cfg); err != nil {
		t.Fatalf("EnsureContactWebhookSecrets() second call error = %v", err)
	}
	second, err := ReadSecret(key)
	if err != nil {
		t.Fatalf("ReadSecret() second call error = %v", err)
	}
	if second != first {
		t.Fatal("webhook secret changed when only its URL changed")
	}
	if len(generated) != 1 || generated[0] != key {
		t.Errorf("generated-secret audit keys = %v, want only %q", generated, key)
	}
	info, err := os.Stat(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("stat secrets.yml: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("secrets.yml mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestMigrateContactWebhookSecretKeysPreservesExistingCanonicalValue(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	legacy := "legacy-secret"
	if err := os.WriteFile(filepath.Join(configDir, "secrets.yml"), []byte("server:\n  contact:\n    admin:\n      webhooks:\n        slack_secret: "+legacy+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := migrateContactWebhookSecretKeys(); err != nil {
		t.Fatalf("migration: %v", err)
	}
	got, err := ReadSecret("contact.admin.webhooks_slack_secret")
	if err != nil || got != legacy {
		t.Fatalf("canonical value = %q, %v", got, err)
	}
	data, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "server:") || !strings.Contains(string(data), "webhooks_slack_secret") {
		t.Fatalf("secrets migration did not write canonical keys: %s", data)
	}
}

func TestEnsureMetricsTokensGeneratesAndPersistsPerServiceSecrets(t *testing.T) {
	SetSecretGeneratedAuditHook(nil)
	var generated []string
	SetSecretGeneratedAuditHook(func(key string) { generated = append(generated, key) })
	t.Cleanup(func() { SetSecretGeneratedAuditHook(nil) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	cfg := DefaultAppConfig()
	if err := EnsureMetricsTokens(cfg); err != nil {
		t.Fatalf("EnsureMetricsTokens(): %v", err)
	}
	seen := make(map[string]bool)
	for _, service := range []string{"prometheus", "grafana", "loki"} {
		key := "server.metrics.auth.tokens." + service
		token, err := ReadSecret(key)
		if err != nil {
			t.Fatal(err)
		}
		if len(token) != 36 || !strings.HasPrefix(token, "mtr_") {
			t.Errorf("%s token has invalid format %q", service, token)
		}
		if seen[token] {
			t.Errorf("%s shares its token with another metrics service", service)
		}
		seen[token] = true
		if cfg.Server.Metrics.Auth.Tokens[service] != token {
			t.Errorf("loaded %s token does not match secrets.yml", service)
		}
	}
	if len(generated) != 3 {
		t.Fatalf("generated-secret audit keys = %v, want 3 metrics token keys", generated)
	}
	firstPrometheus := cfg.Server.Metrics.Auth.Tokens["prometheus"]
	if err := EnsureMetricsTokens(cfg); err != nil {
		t.Fatalf("EnsureMetricsTokens() second call: %v", err)
	}
	if cfg.Server.Metrics.Auth.Tokens["prometheus"] != firstPrometheus || len(generated) != 3 {
		t.Fatal("metrics token changed or was audited again on a subsequent startup")
	}
	info, err := os.Stat(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatalf("stat secrets.yml: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("secrets.yml mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestEnsureMetricsTokensReplacesInvalidPrefixAndLength(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	for key, token := range map[string]string{
		"server.metrics.auth.tokens.prometheus": "legacy-token",
		"server.metrics.auth.tokens.grafana":    "mtr_short",
	} {
		if err := WriteSecret(key, token); err != nil {
			t.Fatal(err)
		}
	}
	cfg := DefaultAppConfig()
	if err := EnsureMetricsTokens(cfg); err != nil {
		t.Fatalf("EnsureMetricsTokens(): %v", err)
	}
	for _, service := range []string{"prometheus", "grafana", "loki"} {
		token := cfg.Server.Metrics.Auth.Tokens[service]
		if !validMetricsToken(token) {
			t.Errorf("%s token has invalid format %q", service, token)
		}
		stored, err := ReadSecret("server.metrics.auth.tokens." + service)
		if err != nil || stored != token {
			t.Errorf("stored %s token = %q, %v; want generated config token", service, stored, err)
		}
	}
}

func TestRemoveWebhookSecretValues(t *testing.T) {
	contact := ContactConfig{General: ContactRoleConfig{Webhooks: map[string]string{
		"generic": "https://hooks.example.test/contact", "generic_secret": "private",
	}}}
	removeWebhookSecretValues(&contact)
	if len(contact.General.Webhooks) != 1 || contact.General.Webhooks["generic"] == "" {
		t.Fatalf("sanitized webhooks = %#v, want only the URL", contact.General.Webhooks)
	}
}

func TestWriteAndReadSecretUsesPrivateYAMLFile(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)

	if err := WriteSecret("server.backup.encryption_password", "enc:v1:sealed-value"); err != nil {
		t.Fatal(err)
	}
	if err := WriteSecret("security.encryption_key", "key-material"); err != nil {
		t.Fatal(err)
	}

	for key, want := range map[string]string{
		"server.backup.encryption_password": "enc:v1:sealed-value",
		"security.encryption_key":           "key-material",
	} {
		got, err := ReadSecret(key)
		if err != nil {
			t.Fatalf("ReadSecret(%q): %v", key, err)
		}
		if got != want {
			t.Errorf("ReadSecret(%q) = %q, want %q", key, got, want)
		}
	}

	info, err := os.Stat(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("secrets.yml mode = %04o, want 0600", info.Mode().Perm())
	}
}

func TestReadSecretMarksNonRegularSecretsFileUnreadable(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.Mkdir(filepath.Join(configDir, "secrets.yml"), 0700); err != nil {
		t.Fatal(err)
	}
	if value, err := ReadSecret("server.backup.encryption_password"); err != nil || value != "" {
		t.Fatalf("ReadSecret() for a directory = %q, %v; want no available value", value, err)
	}
	if !SecretsFileUnreadable() {
		t.Fatal("SecretsFileUnreadable() = false for a directory")
	}
}

func TestUnreadableSecretsKeepLastGoodValuesAndRefuseWrites(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "secrets.yml")
	good := []byte("server:\n  token: adm_0123456789abcdef0123456789abcdef\n")
	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	value, err := ReadSecret("server.token")
	if err != nil || value != "adm_0123456789abcdef0123456789abcdef" {
		t.Fatalf("initial ReadSecret() = %q, %v", value, err)
	}

	bad := []byte("server:\n  token: [broken\n")
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	value, err = ReadSecret("server.token")
	if err != nil || value != "adm_0123456789abcdef0123456789abcdef" {
		t.Fatalf("ReadSecret() after malformed reload = %q, %v", value, err)
	}
	if !SecretsFileUnreadable() {
		t.Fatal("SecretsFileUnreadable() = false after malformed YAML")
	}
	if err := WriteSecret("server.token", "replacement"); err == nil {
		t.Fatal("WriteSecret() accepted an unreadable secrets.yml")
	}
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != string(bad) {
		t.Fatalf("malformed secrets.yml changed: %q, %v", contents, err)
	}

	if err := os.WriteFile(path, good, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSecret("server.token"); err != nil {
		t.Fatal(err)
	}
	if SecretsFileUnreadable() {
		t.Fatal("SecretsFileUnreadable() remained true after a valid reload")
	}
}

func TestMalformedSecretsWithoutLastGoodCopyExposeNoValues(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "secrets.yml")
	if err := os.WriteFile(path, []byte("server: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	value, err := ReadSecret("server.token")
	if err != nil || value != "" {
		t.Fatalf("ReadSecret() without a last good copy = %q, %v", value, err)
	}
	if !SecretsFileUnreadable() {
		t.Fatal("SecretsFileUnreadable() = false after malformed startup file")
	}
}

func TestUnreadableSecretsLogOneValueFreeError(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "secrets.yml")
	if err := os.WriteFile(path, []byte("server:\n  token: [secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	previousWriter := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousWriter) })
	for range 2 {
		if _, err := ReadSecret("server.token"); err != nil {
			t.Fatal(err)
		}
	}
	message := output.String()
	if strings.Count(message, "ERROR: secrets file") != 1 {
		t.Fatalf("secret file log count = %d, want one: %q", strings.Count(message, "ERROR: secrets file"), message)
	}
	if !strings.Contains(message, path) || !strings.Contains(message, " line ") {
		t.Fatalf("secret file log omitted its path or line: %q", message)
	}
	if strings.Contains(message, "secret-value") {
		t.Fatal("secret file log exposed its value")
	}
}

func TestLoadConfigDoesNotGenerateSecretsWhenSecretsFileIsUnreadable(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "secrets.yml")
	bad := []byte("server: [broken\n")
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	serverConfig := []byte("server:\n  token: adm_0123456789abcdef0123456789abcdef\n  security:\n    encryption_key: old-encryption-key\n  database:\n    password: old-database-password\n")
	serverPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(serverPath, serverConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() = %v", err)
	}
	if cfg.Server.Token != "" {
		t.Fatal("LoadConfig() generated an operator token while secrets.yml was unreadable")
	}
	if cfg.Server.Security.EncryptionKey != "" {
		t.Fatal("LoadConfig() used an encryption key while secrets.yml was unreadable")
	}
	if cfg.Server.Database.Password != "" {
		t.Fatal("LoadConfig() used a database password from another config layer while secrets.yml was unreadable")
	}
	if !SecretsFileUnreadable() {
		t.Fatal("LoadConfig() did not report secrets.yml as unreadable")
	}
	contents, err := os.ReadFile(path)
	if err != nil || string(contents) != string(bad) {
		t.Fatalf("LoadConfig() changed malformed secrets.yml: %q, %v", contents, err)
	}
	contents, err = os.ReadFile(serverPath)
	if err != nil || string(contents) != string(serverConfig) {
		t.Fatalf("LoadConfig() changed the source config during unreadable secrets: %q, %v", contents, err)
	}
}

func TestClusterSharedSecretsIncludesAllLeavesExceptEncryptionKey(t *testing.T) {
	t.Setenv("CONFIG_DIR", t.TempDir())
	canonicalKey := "auth.saml.providers.example.sp_private_key_pem"
	for key, value := range map[string]string{
		canonicalKey: "enc:v1:encrypted-private-key",
		"auth.saml.providers.example.sp_certificate":   "public-certificate",
		"auth.saml.providers.example.sp_private_key":   "legacy-private-key",
		"auth.saml.providers.other.sp_private_key_pem": "enc:v1:other-key",
		"security.encryption_key":                      "never-share-this-key",
		"server.token":                                 "legacy-public-value",
	} {
		if err := WriteSecret(key, value); err != nil {
			t.Fatalf("WriteSecret(%q): %v", key, err)
		}
	}

	shared, err := ReadClusterSharedSecrets()
	if err != nil {
		t.Fatalf("ReadClusterSharedSecrets(): %v", err)
	}
	if len(shared) != 5 || shared[canonicalKey] != "enc:v1:encrypted-private-key" || shared["auth.saml.providers.other.sp_private_key_pem"] != "enc:v1:other-key" || shared["auth.saml.providers.example.sp_certificate"] != "public-certificate" || shared["auth.saml.providers.example.sp_private_key"] != "legacy-private-key" || shared["server.token"] != "legacy-public-value" {
		t.Fatalf("shared SAML secrets = %#v", shared)
	}
	if _, exists := shared["security.encryption_key"]; exists || isClusterSharedSecretKey("security.encryption_key") {
		t.Fatal("server encryption key must not be shared")
	}
}

func TestWriteSecretValuesPreservesCommentsAndSecuresFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	path := filepath.Join(dir, "secrets.yml")
	if err := os.WriteFile(path, []byte("# operator note\nserver:\n  auth:\n    saml:\n      providers: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := WriteSecretValues(map[string]string{
		"server.auth.saml.providers.example.sp_private_key_pem": "private-key",
		"auth.saml.providers.example.sp_certificate":            "certificate",
	}); err != nil {
		t.Fatalf("WriteSecretValues(): %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "# operator note") {
		t.Fatal("WriteSecretValues removed an existing YAML comment")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("secrets.yml mode = %o, want 600", info.Mode().Perm())
	}
}
