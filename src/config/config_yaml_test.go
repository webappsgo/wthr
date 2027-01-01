package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCanonicalRootSectionsDecodeIntoRuntimeSettings(t *testing.T) {
	var cfg AppConfig
	data := []byte("geoip:\n  deny_countries: [CN]\nsecurity:\n  allowlist:\n    - cidr: 10.0.0.0/8\n      description: office\n")
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("decode canonical sections: %v", err)
	}
	if len(cfg.Server.GeoIP.DenyCountries) != 1 || cfg.Server.GeoIP.DenyCountries[0] != "CN" {
		t.Fatalf("GeoIP config = %+v", cfg.Server.GeoIP)
	}
	if len(cfg.Server.Security.Allowlist) != 1 || cfg.Server.Security.Allowlist[0].CIDR != "10.0.0.0/8" {
		t.Fatalf("security config = %+v", cfg.Server.Security)
	}
}

func TestMaintenanceSelfHealingRetryIntervalUsesDurationYAML(t *testing.T) {
	var cfg AppConfig
	if err := yaml.Unmarshal([]byte("maintenance:\n  self_healing:\n    retry_interval: 45s\n"), &cfg); err != nil {
		t.Fatalf("decode maintenance recovery interval: %v", err)
	}
	if got := cfg.Server.Maintenance.SelfHealing.RetryInterval; got != "45s" {
		t.Fatalf("retry_interval = %q, want 45s", got)
	}

	cfg.Server.Maintenance.SelfHealing.RetryInterval = "invalid"
	validateMaintenanceSelfHealing(&cfg)
	if got := cfg.Server.Maintenance.SelfHealing.RetryInterval; got != "30s" {
		t.Fatalf("invalid retry_interval fallback = %q, want 30s", got)
	}
}

func TestSchedulerTasksUseDirectCanonicalYAMLShape(t *testing.T) {
	var cfg AppConfig
	data := []byte(`scheduler:
  timezone: UTC
  catch_up_window: 2h
  backup_daily:
    enabled: false
    schedule: "0 4 * * *"
  backup_hourly:
    enabled: true
    schedule: "@hourly"
`)
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("decode scheduler config: %v", err)
	}
	if got := cfg.Server.Scheduler.Tasks["backup_daily"]; got.Enabled || got.Schedule != "0 4 * * *" {
		t.Fatalf("daily backup task = %+v, want disabled at 04:00", got)
	}
	if got := cfg.Server.Scheduler.Tasks["backup_hourly"]; !got.Enabled || got.Schedule != "@hourly" {
		t.Fatalf("hourly backup task = %+v, want enabled hourly", got)
	}
	encoded, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode scheduler config: %v", err)
	}
	text := string(encoded)
	if strings.Contains(text, "tasks:") || !strings.Contains(text, "  backup_daily:") || !strings.Contains(text, "  backup_hourly:") {
		t.Fatalf("scheduler tasks were not serialized directly under scheduler:\n%s", text)
	}
}

func TestCanonicalLimitSectionDecodesRateAndRequestLimits(t *testing.T) {
	var cfg AppConfig
	data := []byte(`limit:
  read:
    requests: 44
    window: 30
  max_body_size: 20MB
  max_active_requests: 128
  read_timeout: 15s
  auth_failures:
    requests: 6
    window: 600
    prefix_requests: 21
    global_requests: 1001
  file_upload:
    requests: 12
    window: 1800
`)
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		t.Fatalf("decode canonical limits: %v", err)
	}
	if cfg.Server.RateLimit.Read != (RateLimitBucket{Requests: 44, Window: 30}) {
		t.Fatalf("limit.read = %+v", cfg.Server.RateLimit.Read)
	}
	if cfg.Server.Limits.MaxBodySize != "20MB" || cfg.Server.Limits.ReadTimeout != "15s" {
		t.Fatalf("limit request settings = %+v", cfg.Server.Limits)
	}
	if cfg.Server.Limits.EffectiveMaxActiveRequests() != 128 {
		t.Fatalf("limit.max_active_requests = %d, want 128", cfg.Server.Limits.EffectiveMaxActiveRequests())
	}
	if cfg.Server.RateLimit.AuthFailures.PrefixRequests != 21 || cfg.Server.RateLimit.AuthFailures.GlobalRequests != 1001 {
		t.Fatalf("limit.auth_failures budgets = %+v", cfg.Server.RateLimit.AuthFailures)
	}
	if cfg.Server.RateLimit.FileUpload != (RateLimitBucket{Requests: 12, Window: 1800}) {
		t.Fatalf("limit.file_upload = %+v", cfg.Server.RateLimit.FileUpload)
	}
}

func TestConfigMarshalMergesRateAndRequestLimits(t *testing.T) {
	cfg := DefaultAppConfig()
	cfg.Server.RateLimit.Read = RateLimitBucket{Requests: 44, Window: 30}
	cfg.Server.Limits.ReadTimeout = "15s"
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "limit:\n") || strings.Contains(text, "rate_limit:") || strings.Contains(text, "limits:") {
		t.Fatalf("expected one canonical limit section:\n%s", text)
	}
	var decoded AppConfig
	if err := yaml.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("decode marshaled config: %v", err)
	}
	if decoded.Server.RateLimit.Read != cfg.Server.RateLimit.Read || decoded.Server.Limits.ReadTimeout != cfg.Server.Limits.ReadTimeout {
		t.Fatalf("limit round trip lost values: rate=%+v request=%+v", decoded.Server.RateLimit.Read, decoded.Server.Limits)
	}
}

func TestConfigMarshalUsesCanonicalRootSections(t *testing.T) {
	cfg := DefaultAppConfig()
	cfg.Server.GeoIP.DenyCountries = []string{"CN"}
	cfg.Server.Security.Allowlist = []IPAllowlistEntry{{CIDR: "10.0.0.0/8"}}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal config: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, "geoip:\n") || !strings.Contains(text, "security:\n") {
		t.Fatalf("canonical sections missing:\n%s", text)
	}
	if strings.Contains(text, "server:\n  geoip:") || strings.Contains(text, "server:\n  security:") {
		t.Fatalf("noncanonical nested sections emitted:\n%s", text)
	}
}

func TestDatabaseCacheUsesCanonicalNestedYAML(t *testing.T) {
	var cfg AppConfig
	if err := yaml.Unmarshal([]byte("db:\n  driver: sqlite\n  cache:\n    type: valkey\n    url: valkey://cache.example.test/0\n"), &cfg); err != nil {
		t.Fatalf("decode canonical database cache settings: %v", err)
	}
	if cfg.Server.Database.Driver != "sqlite" || cfg.Server.Cache.Type != "valkey" || cfg.Server.Cache.URL != "valkey://cache.example.test/0" {
		t.Fatalf("database/cache settings = db:%+v cache:%+v", cfg.Server.Database, cfg.Server.Cache)
	}
	encoded, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatalf("encode canonical database cache settings: %v", err)
	}
	text := string(encoded)
	if !strings.Contains(text, "db:\n") || !strings.Contains(text, "  cache:\n") || strings.Contains(text, "server:\n  cache:") {
		t.Fatalf("database cache settings were not serialized canonically:\n%s", text)
	}
}
