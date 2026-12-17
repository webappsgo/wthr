package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestDNSProviderNamesAreKnownToLego(t *testing.T) {
	names := DNSProviderNames()
	if len(names) < 100 {
		t.Fatalf("only %d providers listed", len(names))
	}
	for _, name := range names {
		_, err := NewDNSProvider(name, nil)
		var providerErr *DNSProviderError
		if err != nil && !errors.As(err, &providerErr) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestResolveDNSUpdateTSIGFileIsPrivateAndConfinedToSSLDirectory(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	sslDir := filepath.Join(configDir, "ssl")
	if err := os.MkdirAll(sslDir, 0o700); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(sslDir, "acme.key")
	if err := os.WriteFile(keyPath, []byte("key \"acme\" { secret \"value\"; };\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := resolveDNSUpdateTSIGFile("acme.key"); err != nil || got != keyPath {
		t.Errorf("resolveDNSUpdateTSIGFile() = %q, %v; want %q", got, err, keyPath)
	}
	for _, name := range []string{"../acme.key", filepath.Join("nested", "acme.key"), "/etc/passwd"} {
		if _, err := resolveDNSUpdateTSIGFile(name); err == nil {
			t.Errorf("unsafe TSIG filename %q was accepted", name)
		}
	}
	if err := os.Chmod(keyPath, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveDNSUpdateTSIGFile("acme.key"); err == nil {
		t.Error("group-readable TSIG key file was accepted")
	}
}

func TestNewDNSProviderNamesTheMissingVariableOnly(t *testing.T) {
	_, err := NewDNSProvider("cloudflare", nil)
	var providerErr *DNSProviderError
	if !errors.As(err, &providerErr) {
		t.Fatalf("expected a DNSProviderError, got %v", err)
	}
	if !strings.Contains(strings.Join(providerErr.Variables, ","), "CLOUDFLARE_DNS_API_TOKEN") {
		t.Errorf("variables = %v", providerErr.Variables)
	}
}

func TestNewDNSProviderNeverEchoesAValue(t *testing.T) {
	secret := "SECRET_VALUE_THAT_MUST_NOT_LEAK"
	_, err := NewDNSProvider("cloudflare", map[string]string{"CF_API_EMAIL": secret})
	if err == nil {
		t.Fatal("an email without a key is incomplete")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the error leaks a value: %v", err)
	}
}

func TestNewDNSProviderBuildsFromCredentialsAndRestoresTheEnvironment(t *testing.T) {
	t.Setenv("CF_DNS_API_TOKEN", "previous")
	if _, err := NewDNSProvider("cloudflare", map[string]string{"CF_DNS_API_TOKEN": "token-value"}); err != nil {
		t.Fatalf("a complete credential map builds the provider: %v", err)
	}
	if got := os.Getenv("CF_DNS_API_TOKEN"); got != "previous" {
		t.Errorf("the environment was not restored: %q", got)
	}

	if _, err := NewDNSProvider("digitalocean", map[string]string{"DO_AUTH_TOKEN": "t"}); err != nil {
		t.Fatal(err)
	}
	if _, set := os.LookupEnv("DO_AUTH_TOKEN"); set {
		t.Error("a variable that was not set before must be unset again")
	}
}

func TestNewDNSProviderRefusesUnsafeInput(t *testing.T) {
	if _, err := NewDNSProvider("manual", nil); err == nil {
		t.Error("manual waits on stdin and is not offered")
	}
	if _, err := NewDNSProvider("exec", nil); err == nil {
		t.Error("exec runs a program and is not offered")
	}
	for _, name := range []string{"PATH", "LD_PRELOAD", "lower_case", "BAD NAME", "HOME"} {
		if _, err := NewDNSProvider("cloudflare", map[string]string{name: "x"}); err == nil {
			t.Errorf("credential name %q must be refused", name)
		}
	}
}

func TestConfiguredRFC2136SolverAcceptsLegacyNamesWithoutPersistingAliases(t *testing.T) {
	settings := config.LetsEncryptConfig{
		DNSProvider: "rfc2136",
		DNSCredentials: map[string]string{
			"RFC2136_NAMESERVER": "127.0.0.1:53",
		},
	}
	if _, err := ConfiguredDNSSolver(settings, "unused-key"); err != nil {
		t.Fatalf("legacy RFC2136 variable name was rejected: %v", err)
	}
	settings.DNSCredentials["DNSUPDATE_NAMESERVER"] = "127.0.0.2:53"
	if _, err := ConfiguredDNSSolver(settings, "unused-key"); err == nil || strings.Contains(err.Error(), "127.0.0.") {
		t.Fatalf("conflicting aliases must fail without echoing their values: %v", err)
	}
}
