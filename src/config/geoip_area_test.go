package config

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestSaveGeoIPAreaPreservesOtherSecuritySettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	configPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	dropinDir := filepath.Join(dir, DropinDirName)
	if err := os.MkdirAll(dropinDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dropinDir, "security.yml")
	if err := os.WriteFile(path, []byte("security:\n  allowlist:\n    - cidr: 10.0.0.0/8\n      description: office\n"), 0600); err != nil {
		t.Fatal(err)
	}
	want := DefaultGeoIPConfig()
	want.DenyCountries = []string{"CN"}
	want.Presets = map[string][]string{"custom": {"CN"}}
	if err := SaveGeoIPArea(want); err != nil {
		t.Fatalf("SaveGeoIPArea: %v", err)
	}
	allowlist := []IPAllowlistEntry{{CIDR: "203.0.113.0/24", Description: "office"}}
	if err := SaveIPAllowlistArea(allowlist); err != nil {
		t.Fatalf("SaveIPAllowlistArea: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]interface{}
	if err := yaml.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if _, ok := saved["security"]; !ok {
		t.Fatal("existing canonical security configuration was removed")
	}
	merged, _, err := loadLayers(configPath, true)
	if err != nil {
		t.Fatal(err)
	}
	got := DefaultAppConfig()
	if err := applyLayers(got, merged); err != nil {
		t.Fatal(err)
	}
	if len(got.Server.GeoIP.DenyCountries) != 1 || got.Server.GeoIP.DenyCountries[0] != "CN" || got.Server.GeoIP.Presets["custom"][0] != "CN" {
		t.Fatalf("saved GeoIP settings = %#v", got.Server.GeoIP)
	}
	if len(got.Server.Security.Allowlist) != 1 || got.Server.Security.Allowlist[0] != allowlist[0] {
		t.Fatalf("saved allowlist = %#v, want %#v", got.Server.Security.Allowlist, allowlist)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("security.yml mode = %o, want 600", info.Mode().Perm())
	}
}
