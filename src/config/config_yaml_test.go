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

func TestLegacyLimitAliasesMergeDisjointSettings(t *testing.T) {
	var doc yaml.Node
	data := []byte(`server:
  rate_limit:
    read:
      requests: 44
      window: 30
  limits:
    max_body_size: 20MB
    read_timeout: 15s
`)
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse disjoint legacy limit aliases: %v", err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		t.Fatalf("read root mapping: %v", err)
	}
	if !migrateLegacyServerSections(root) {
		t.Fatal("disjoint legacy limit aliases were not migrated")
	}
	if nodeAtPath(root, []string{"limit", "read", "requests"}) == nil || nodeAtPath(root, []string{"limit", "max_body_size"}) == nil {
		t.Error("disjoint alias values did not merge into canonical limit section")
	}
	if nodeAtPath(root, []string{"server", "rate_limit"}) != nil || nodeAtPath(root, []string{"server", "limits"}) != nil {
		t.Error("migrated legacy limit aliases remain in server section")
	}
}

func TestLegacyClusterSwitchIsRemovedAndIdentityIsPreservedForDatabaseMigration(t *testing.T) {
	var doc yaml.Node
	data := []byte(`cluster:
  enabled: true
  id: cluster-old
  node_id: local-node
  display_name: Local node
  public_url: https://node.example.test
  prune_after: 2h
server:
  cluster:
    enabled: false
    id: another-old-id
`)
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse legacy cluster settings: %v", err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		t.Fatalf("read root mapping: %v", err)
	}
	if !migrateLegacyServerSections(root) {
		t.Fatal("legacy cluster fields were not migrated")
	}
	for _, path := range []string{"cluster.enabled", "server.cluster.enabled"} {
		if nodeAtPath(root, strings.Split(path, ".")) != nil {
			t.Errorf("obsolete cluster setting %q remains", path)
		}
	}
	if node := nodeAtPath(root, []string{"cluster", "id"}); node == nil || node.Value != "cluster-old" {
		t.Errorf("legacy cluster ID = %v, want retained value for database migration", node)
	}
	for path, want := range map[string]string{
		"cluster.node_id": "local-node", "cluster.display_name": "Local node",
		"cluster.public_url": "https://node.example.test", "cluster.prune_after": "2h",
	} {
		node := nodeAtPath(root, strings.Split(path, "."))
		if node == nil || node.Value != want {
			t.Errorf("%s = %v, want %q", path, node, want)
		}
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

func TestLegacyCredentialPathsNormalizeInPlace(t *testing.T) {
	var doc yaml.Node
	data := []byte(`server:
  email:
    smtp:
      port: 2587
  notifications:
    email:
      smtp:
        host: legacy.example.test
        password: smtp-secret
  backup:
    encryption_password: backup-secret
metrics:
  auth:
    tokens:
      loki: pull-secret
  loki:
    token: push-secret
auth:
  email_verify_ttl: 72h
  password_reset_ttl: 2h
server:
  auth:
    email_verify_ttl: 48h
    password_reset_ttl: 3h
user:
  registration:
    email_verify_ttl: 96h
  password_reset_ttl: 4h
notify:
  email:
    smtp_host: canonical.example.test
    smtp:
      password: unlisted-alias
`)
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		t.Fatal(err)
	}
	if !migrateLegacyServerSections(root) {
		t.Fatal("legacy credential keys were not migrated")
	}
	for _, path := range []string{
		"notify.email.smtp_password", "backup.encryption.password",
		"user.registration.email_verify_ttl", "user.password_reset_ttl",
		"metrics.loki.token.pull", "metrics.loki.token.push",
	} {
		if nodeAtPath(root, strings.Split(path, ".")) == nil {
			t.Errorf("canonical key %q missing after migration", path)
		}
	}
	for path, want := range map[string]string{
		"user.registration.email_verify_ttl": "96h",
		"user.password_reset_ttl":            "4h",
	} {
		got := nodeAtPath(root, strings.Split(path, "."))
		if got == nil || got.Value != want {
			t.Errorf("canonical %s = %v, want %s", path, got, want)
		}
	}
	if got := nodeAtPath(root, []string{"notify", "email", "smtp_host"}); got == nil || got.Value != "canonical.example.test" {
		t.Errorf("canonical SMTP host = %v, want canonical.example.test", got)
	}
	if got := nodeAtPath(root, []string{"notify", "email", "smtp_port"}); got == nil || got.Value != "2587" {
		t.Errorf("legacy SMTP port = %v, want 2587", got)
	}
	for _, path := range []string{
		"server.notifications", "backup.encryption_password", "metrics.auth.tokens.loki",
		"auth.email_verify_ttl", "auth.password_reset_ttl",
		"server.auth.email_verify_ttl", "server.auth.password_reset_ttl",
		"server.notifications.email.smtp.host", "server.notifications.email.smtp.password",
	} {
		if nodeAtPath(root, strings.Split(path, ".")) != nil {
			t.Errorf("legacy key %q remains after migration", path)
		}
	}
	legacyToken := nodeAtPath(root, []string{"metrics", "loki", "token"})
	if legacyToken == nil || legacyToken.Kind != yaml.MappingNode || nodeAtPath(root, []string{"metrics", "loki", "token", "push"}) == nil {
		t.Errorf("legacy loki token was not migrated to token.push: %#v", legacyToken)
	}
	if nodeAtPath(root, []string{"notify", "email", "smtp", "password"}) == nil {
		t.Fatal("unlisted notify.email.smtp.password alias was changed")
	}
}

func TestLegacyPageContentMigratesToBrandingContent(t *testing.T) {
	var doc yaml.Node
	data := []byte(`server:
  pages:
    about:
      content: Legacy about text
    privacy:
      content: Legacy privacy text
    terms:
      content: Legacy terms text
branding:
  content:
    about:
      body: Canonical about text
      format: html
`)
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		t.Fatal(err)
	}
	if !migrateLegacyServerSections(root) {
		t.Fatal("legacy page content was not migrated")
	}
	for page, want := range map[string]string{
		"about":   "Canonical about text",
		"privacy": "Legacy privacy text",
		"terms":   "Legacy terms text",
	} {
		body := nodeAtPath(root, []string{"branding", "content", page, "body"})
		if body == nil || body.Value != want {
			t.Errorf("%s body = %#v, want %q", page, body, want)
		}
		format := nodeAtPath(root, []string{"branding", "content", page, "format"})
		if format == nil || (page == "about" && format.Value != "html") || (page != "about" && format.Value != "md") {
			t.Errorf("%s format = %#v", page, format)
		}
	}
	for _, page := range []string{"about", "privacy", "terms"} {
		if nodeAtPath(root, []string{"server", "pages", page, "content"}) != nil {
			t.Errorf("legacy server.pages.%s.content remains", page)
		}
	}
}

func TestConflictingLegacyLimitAliasesArePreserved(t *testing.T) {
	var doc yaml.Node
	data := []byte(`server:
  rate_limit:
    read:
      requests: 5
  limits:
    read:
      requests: 9
    max_body_size: 20MB
`)
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	root, err := rootMapping(&doc)
	if err != nil {
		t.Fatal(err)
	}
	server, _ := mappingValue(root, "server")
	conflicts := conflictingLegacyAliases(root, server, true)
	if len(conflicts) != 2 {
		t.Fatalf("legacy alias conflicts = %v, want both aliases", conflicts)
	}
	if !migrateLegacyServerSections(root) {
		t.Fatal("non-conflicting values from legacy aliases were not migrated")
	}
	for _, alias := range []string{"rate_limit", "limits"} {
		if nodeAtPath(root, []string{"server", alias, "read", "requests"}) == nil {
			t.Errorf("conflicting value was not preserved under server.%s", alias)
		}
	}
	if nodeAtPath(root, []string{"limit", "max_body_size"}) == nil {
		t.Fatal("non-conflicting value was not migrated to canonical limit section")
	}
	removeLegacyLimitConflictValues(root)
	if nodeAtPath(root, []string{"server", "rate_limit"}) != nil || nodeAtPath(root, []string{"server", "limits"}) != nil {
		t.Fatal("runtime config retained conflicting legacy aliases")
	}
	cfg := DefaultAppConfig()
	if err := applyLayers(cfg, root); err != nil {
		t.Fatalf("apply conflicted config: %v", err)
	}
	if got, want := cfg.Server.RateLimit.Read, DefaultRateLimitConfig().Read; got != want {
		t.Errorf("conflicting read limit = %+v, want built-in default %+v", got, want)
	}
}
