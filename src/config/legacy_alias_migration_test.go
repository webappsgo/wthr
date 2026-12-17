package config

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/cryptoutil"
	"gopkg.in/yaml.v3"
)

func TestMigrateLegacyEncryptedDNSCredentials(t *testing.T) {
	setLegacyConfigAliasConflict(false)
	setLegacyConfigMigrationDegraded(false)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatal(err)
	}
	key := base64.StdEncoding.EncodeToString(rawKey)
	plaintext := `{"CF_DNS_API_TOKEN":"dns-token-value"}`
	ciphertext, err := cryptoutil.EncryptAtRest(key, plaintext)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(configDir, "server.yml")
	original := []byte("server:\n  security:\n    encryption_key: " + key + "\n  ssl:\n    letsencrypt:\n      provider: cloudflare\n      credentials_encrypted: enc:v1:" + ciphertext + "\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfigFile(path); err != nil {
		t.Fatalf("migrateLegacyConfigFile() error = %v", err)
	}
	configData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(configData, []byte("credentials_encrypted")) || bytes.Contains(configData, []byte("dns-token-value")) {
		t.Fatal("migrated server.yml still contains legacy credentials or plaintext")
	}
	secretData, err := os.ReadFile(filepath.Join(configDir, "secrets.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(secretData, []byte("dns-token-value")) {
		t.Fatal("secrets.yml contains DNS credential plaintext")
	}
	var secrets map[string]any
	if err := yaml.Unmarshal(secretData, &secrets); err != nil {
		t.Fatal(err)
	}
	sealed := secrets["ssl"].(map[string]any)["letsencrypt"].(map[string]any)["dns_credentials"].(map[string]any)["CF_DNS_API_TOKEN"].(string)
	body, ok := strings.CutPrefix(sealed, "enc:v1:")
	if !ok {
		t.Fatalf("stored credential = %q, want enc:v1 ciphertext", sealed)
	}
	got, err := cryptoutil.DecryptAtRest(key, body)
	if err != nil || got != "dns-token-value" {
		t.Fatalf("decrypted stored credential = %q, error %v", got, err)
	}
	backup, err := os.ReadFile(path + ".bak")
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatalf("legacy backup error %v or does not preserve original bytes", err)
	}
}

func TestMigrateLegacySchedulerLogRotationPolicies(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "server.yml")
	original := []byte(`scheduler:
  log_rotation:
    enabled: true
    schedule: "0 0 * * *"
    max_age: 30d
    max_size: 100MB
    compress: true
log:
  rotate: weekly
  audit:
    compress: false
`)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfigFile(path); err != nil {
		t.Fatalf("migrateLegacyConfigFile() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	scheduler := document["scheduler"].(map[string]any)["log_rotation"].(map[string]any)
	if _, exists := scheduler["max_age"]; exists {
		t.Fatal("legacy max_age remained in the scheduler task")
	}
	if _, exists := scheduler["max_size"]; exists {
		t.Fatal("legacy max_size remained in the scheduler task")
	}
	if _, exists := scheduler["compress"]; exists {
		t.Fatal("legacy compress remained in the scheduler task")
	}
	logs := document["log"].(map[string]any)
	if logs["keep"] != "30d" || logs["rotate"] != "weekly" {
		t.Fatalf("migrated log policies = %#v, want keep 30d and preserve canonical weekly rotation", logs)
	}
	if logs["audit"].(map[string]any)["compress"] != false {
		t.Fatal("migration overwrote the canonical audit compression policy")
	}
}

func TestMigrateLegacySchedulerLogRotationPoliciesWhenCanonicalValuesAreMissing(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	path := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(path, []byte("scheduler:\n  log_rotation:\n    max_age: 14d\n    max_size: 50MB\n    compress: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfigFile(path); err != nil {
		t.Fatalf("migrateLegacyConfigFile() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := yaml.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	logs := document["log"].(map[string]any)
	if logs["keep"] != "14d" || logs["rotate"] != "50MB" {
		t.Fatalf("migrated log policies = %#v, want keep 14d and rotate 50MB", logs)
	}
	if logs["compress"] != true {
		t.Fatalf("migrated global compression = %#v, want true", logs["compress"])
	}
}

func TestFailedLegacyEncryptedDNSCredentialMigrationPreservesSource(t *testing.T) {
	setLegacyConfigAliasConflict(false)
	setLegacyConfigMigrationDegraded(false)
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	path := filepath.Join(configDir, "server.yml")
	original := []byte("server:\n  security:\n    encryption_key: " + key + "\n  ssl:\n    letsencrypt:\n      provider: unknown-provider\n      credentials_encrypted: enc:v1:invalid\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrateLegacyConfigFile(path); err != nil {
		t.Fatalf("migrateLegacyConfigFile() error = %v", err)
	}
	for _, target := range []string{path, path + ".bak"} {
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(data, []byte("credentials_encrypted")) || !bytes.Contains(data, []byte("enc:v1:invalid")) {
			t.Errorf("%s lost the invalid encrypted credential", filepath.Base(target))
		}
		if bytes.Contains(data, []byte("plaintext")) {
			t.Errorf("%s contains plaintext credential data", filepath.Base(target))
		}
	}
	if !LegacyConfigMigrationFailed() {
		t.Error("failed DNS credential migration did not mark configuration degraded")
	}
}

func TestLegacyEncryptedDNSCredentialValidationFailuresArePreserved(t *testing.T) {
	tests := []struct {
		name        string
		provider    string
		plaintext   string
		credentials string
	}{
		{name: "invalid JSON", provider: "cloudflare", plaintext: `[]`},
		{name: "unsupported provider", provider: "unknown-provider", plaintext: `{"CF_DNS_API_TOKEN":"secret"}`},
		{name: "credential collision", provider: "cloudflare", plaintext: `{"CF_DNS_API_TOKEN":"secret"}`, credentials: "      dns_credentials:\n        CF_DNS_API_TOKEN: existing\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setLegacyConfigAliasConflict(false)
			configDir := t.TempDir()
			t.Setenv("CONFIG_DIR", configDir)
			rawKey := make([]byte, 32)
			if _, err := rand.Read(rawKey); err != nil {
				t.Fatal(err)
			}
			key := base64.StdEncoding.EncodeToString(rawKey)
			ciphertext, err := cryptoutil.EncryptAtRest(key, tt.plaintext)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(configDir, "server.yml")
			original := []byte("server:\n  security:\n    encryption_key: " + key + "\n  ssl:\n    letsencrypt:\n      provider: " + tt.provider + "\n" + tt.credentials + "      credentials_encrypted: enc:v1:" + ciphertext + "\n")
			if err := os.WriteFile(path, original, 0o600); err != nil {
				t.Fatal(err)
			}
			setLegacyConfigMigrationDegraded(false)
			if err := migrateLegacyConfigFile(path); err != nil {
				t.Fatalf("migrateLegacyConfigFile() error = %v", err)
			}
			for _, target := range []string{path, path + ".bak"} {
				data, err := os.ReadFile(target)
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Contains(data, []byte("credentials_encrypted")) {
					t.Errorf("%s lost failed legacy credential", filepath.Base(target))
				}
			}
			if !LegacyConfigMigrationFailed() {
				t.Error("failed credential validation did not degrade configuration health")
			}
		})
	}
}

func TestMigrateLegacyDNSProviderAliases(t *testing.T) {
	tests := []struct {
		name              string
		config            string
		wantCanonical     string
		wantFirstAlias    bool
		wantSecondAlias   bool
		wantHealthDegrade bool
	}{
		{
			name:          "one alias",
			config:        "server:\n  ssl:\n    dns01:\n      provider: cloudflare\n",
			wantCanonical: "cloudflare",
		},
		{
			name:          "equal aliases migrate once",
			config:        "server:\n  ssl:\n    dns01:\n      provider: cloudflare\n    letsencrypt:\n      provider: cloudflare\n",
			wantCanonical: "cloudflare",
		},
		{
			name:          "canonical value wins",
			config:        "ssl:\n  letsencrypt:\n    dns_provider: route53\n    provider: cloudflare\n  dns01:\n    provider: digitalocean\n",
			wantCanonical: "route53",
		},
		{
			name:              "conflicting aliases stay in source and backup",
			config:            "server:\n  ssl:\n    dns01:\n      provider: cloudflare\n    letsencrypt:\n      provider: route53\n",
			wantFirstAlias:    true,
			wantSecondAlias:   true,
			wantHealthDegrade: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			configDir := t.TempDir()
			path := filepath.Join(configDir, "server.yml")
			original := []byte(tt.config)
			writeLayerFile(t, path, tt.config, 0o600)
			if err := migrateLegacyConfigFile(path); err != nil {
				t.Fatalf("migrateLegacyConfigFile() error = %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read migrated config: %v", err)
			}
			var doc yaml.Node
			if err := yaml.Unmarshal(data, &doc); err != nil {
				t.Fatalf("parse migrated config: %v", err)
			}
			root, err := rootMapping(&doc)
			if err != nil {
				t.Fatalf("read migrated config root: %v", err)
			}
			first := nodeAtPath(root, []string{"ssl", "dns01", "provider"})
			second := nodeAtPath(root, []string{"ssl", "letsencrypt", "provider"})
			canonical := nodeAtPath(root, []string{"ssl", "letsencrypt", "dns_provider"})
			if tt.wantCanonical == "" {
				if canonical != nil {
					t.Errorf("canonical provider = %q, want absent", canonical.Value)
				}
			} else if canonical == nil || canonical.Value != tt.wantCanonical {
				t.Errorf("canonical provider = %v, want %q", canonical, tt.wantCanonical)
			}
			if (first != nil) != tt.wantFirstAlias {
				t.Errorf("first alias present = %t, want %t", first != nil, tt.wantFirstAlias)
			}
			if (second != nil) != tt.wantSecondAlias {
				t.Errorf("second alias present = %t, want %t", second != nil, tt.wantSecondAlias)
			}
			if tt.wantHealthDegrade {
				backup, err := os.ReadFile(path + ".bak")
				if err != nil {
					t.Fatalf("read conflict backup: %v", err)
				}
				if !bytes.Equal(backup, original) {
					t.Fatal("conflict backup does not match the original config bytes")
				}
				if _, _, err := loadLayers(path, true); err != nil {
					t.Fatalf("load conflicting config: %v", err)
				}
				if !LegacyConfigAliasConflict() {
					t.Error("conflicting provider aliases did not degrade configuration health")
				}
			}
		})
	}
}

func TestMigrateLegacyRateLimitConflictBacksUpSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	original := []byte("server:\n  rate_limit:\n    read:\n      requests: 10\n  limits:\n    read:\n      requests: 20\n")
	writeLayerFile(t, path, string(original), 0o600)
	if err := migrateLegacyConfigFile(path); err != nil {
		t.Fatalf("migrateLegacyConfigFile() error = %v", err)
	}
	for _, target := range []string{path, path + ".bak"} {
		data, err := os.ReadFile(target)
		if err != nil {
			t.Fatalf("read %s: %v", filepath.Base(target), err)
		}
		if !bytes.Equal(data, original) {
			t.Errorf("%s does not preserve the original conflict bytes", filepath.Base(target))
		}
	}
	info, err := os.Stat(path + ".bak")
	if err != nil {
		t.Fatalf("stat conflict backup: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("conflict backup mode = %04o, want 0600", info.Mode().Perm())
	}
}
