package config

import "testing"

func TestDefaultDatabaseSyncIsDisabledForSingleInstance(t *testing.T) {
	if DefaultAppConfig().Server.Database.Sync.Enabled {
		t.Fatal("database sync must be disabled for a local single-instance database")
	}
}

func TestDefaultDatabaseMirrorConfig(t *testing.T) {
	want := DatabaseMirrorConfig{Path: "{data_dir}/db/cache.db", SyncInterval: "30s", MaxAge: "1h"}
	if got := DefaultDatabaseMirrorConfig(); got != want {
		t.Fatalf("DefaultDatabaseMirrorConfig() = %+v, want %+v", got, want)
	}
	if got := DefaultAppConfig().Server.Database.Cache; got != want {
		t.Fatalf("default database.cache = %+v, want %+v", got, want)
	}
}

func TestValidateDatabaseMirrorConfig(t *testing.T) {
	t.Run("empty values receive defaults", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{Database: DatabaseConfig{Cache: DatabaseMirrorConfig{
			Path: "  ", SyncInterval: "  ", MaxAge: "  ",
		}}}}
		validateServerDatabase(cfg)
		if got, want := cfg.Server.Database.Cache, DefaultDatabaseMirrorConfig(); got != want {
			t.Fatalf("validated database.cache = %+v, want %+v", got, want)
		}
	})

	t.Run("invalid durations receive defaults", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{Database: DatabaseConfig{Cache: DatabaseMirrorConfig{
			Path: "/data/custom-cache.db", SyncInterval: "0s", MaxAge: "not-a-duration",
		}}}}
		validateServerDatabase(cfg)
		if got := cfg.Server.Database.Cache; got.Path != "/data/custom-cache.db" || got.SyncInterval != "30s" || got.MaxAge != "1h" {
			t.Fatalf("validated database.cache = %+v, want valid path and default durations", got)
		}
	})

	t.Run("valid values are trimmed and retained", func(t *testing.T) {
		cfg := &AppConfig{Server: ServerSettings{Database: DatabaseConfig{Cache: DatabaseMirrorConfig{
			Path: " /data/mirror.db ", SyncInterval: " 45s ", MaxAge: " 2h ",
		}}}}
		validateServerDatabase(cfg)
		if got := cfg.Server.Database.Cache; got.Path != "/data/mirror.db" || got.SyncInterval != "45s" || got.MaxAge != "2h" {
			t.Fatalf("validated database.cache = %+v, want trimmed valid values", got)
		}
	})
}

func TestDefaultLimitsConfig(t *testing.T) {
	got := DefaultLimitsConfig()
	want := LimitsConfig{
		MaxBodySize:  "10MB",
		ReadTimeout:  "30s",
		WriteTimeout: "30s",
		IdleTimeout:  "120s",
	}
	if got != want {
		t.Errorf("DefaultLimitsConfig() = %+v, want %+v", got, want)
	}
}

func TestReplicaDatabasesRequireSharedCache(t *testing.T) {
	cfg := &AppConfig{Server: ServerSettings{Database: DatabaseConfig{
		Driver:   "sqlite",
		Replicas: []DatabaseReplicaConfig{{Name: "remote", Driver: "mysql", URL: "mysql://db.example.com/wthr"}},
	}}}
	if !RequiresSharedCache(cfg, false) {
		t.Fatal("database replicas must require a shared Valkey/Redis cache")
	}
}

func TestDefaultCompressionConfig(t *testing.T) {
	got := DefaultCompressionConfig()
	if !got.Enabled {
		t.Error("compression must be enabled by default")
	}
	if got.Level != 5 {
		t.Errorf("level = %d, want 5", got.Level)
	}
	want := []string{"text/html", "text/css", "text/javascript", "application/json", "application/xml"}
	if len(got.Types) != len(want) {
		t.Fatalf("types = %v, want %v", got.Types, want)
	}
	for i := range want {
		if got.Types[i] != want[i] {
			t.Errorf("types[%d] = %q, want %q", i, got.Types[i], want[i])
		}
	}
}

func TestDefaultSessionConfig(t *testing.T) {
	got := DefaultSessionConfig()

	if got.Admin.MaxAge != "30d" {
		t.Errorf("admin.max_age = %q, want 30d", got.Admin.MaxAge)
	}
	if got.User.MaxAge != "7d" {
		t.Errorf("user.max_age = %q, want 7d", got.User.MaxAge)
	}
	if got.Admin.IdleTimeout != "24h" || got.User.IdleTimeout != "24h" {
		t.Errorf("idle timeouts = %q/%q, want 24h/24h", got.Admin.IdleTimeout, got.User.IdleTimeout)
	}
	if got.SameSite != "strict" {
		t.Errorf("same_site = %q, want strict", got.SameSite)
	}
	if got.Secure != "auto" {
		t.Errorf("secure = %q, want auto", got.Secure)
	}
	if !got.HTTPOnly {
		t.Error("http_only must default to true")
	}
}

func TestDefaultI18nConfig(t *testing.T) {
	got := DefaultI18nConfig()
	if got.DefaultLanguage != "en" {
		t.Errorf("default_language = %q, want en", got.DefaultLanguage)
	}
	if len(got.AvailableLanguages) != len(EmbeddedLanguages) || got.AvailableLanguages[0] != "en" {
		t.Errorf("available_languages = %v, want every embedded language", got.AvailableLanguages)
	}
	for _, req := range RequiredLanguages {
		found := false
		for _, l := range got.AvailableLanguages {
			found = found || l == req
		}
		if !found {
			t.Errorf("required language %q missing from defaults", req)
		}
	}
}

func TestDefaultRateLimitConfigMatchesSpec(t *testing.T) {
	got := DefaultRateLimitConfig()

	tests := []struct {
		name   string
		bucket RateLimitBucket
		want   RateLimitBucket
	}{
		{"read", got.Read, RateLimitBucket{Requests: 120, Window: 60}},
		{"write", got.Write, RateLimitBucket{Requests: 10, Window: 60}},
		{"health", got.Health, RateLimitBucket{Requests: 120, Window: 60}},
		{"strict", got.Strict, RateLimitBucket{Requests: 10, Window: 900}},
		{"auth_failures", got.AuthFailures, RateLimitBucket{Requests: 5, Window: 900}},
		{"login", got.Auth.Login, RateLimitBucket{Requests: 5, Window: 900}},
		{"password_reset", got.Auth.PasswordReset, RateLimitBucket{Requests: 3, Window: 3600}},
		{"registration", got.Auth.Registration, RateLimitBucket{Requests: 5, Window: 3600}},
	}

	for _, tt := range tests {
		if tt.bucket != tt.want {
			t.Errorf("%s = %+v, want %+v", tt.name, tt.bucket, tt.want)
		}
	}

	if got.GlobalBurst != 240 {
		t.Errorf("global_burst = %d, want 240", got.GlobalBurst)
	}
}

func TestDefaultCacheConfigIsMemory(t *testing.T) {
	got := DefaultCacheConfig()
	if got.Type != "memory" {
		t.Errorf("type = %q, want memory - memory must work standalone", got.Type)
	}
	if got.Port != 6379 {
		t.Errorf("port = %d, want 6379", got.Port)
	}
	if got.Prefix == "" {
		t.Error("prefix must be set so keys are unique per app")
	}
}

func TestDefaultContactConfigUsesFQDN(t *testing.T) {
	got := DefaultContactConfig("example.com")

	if got.Admin.Email != "admin@example.com" {
		t.Errorf("admin.email = %q, want admin@example.com", got.Admin.Email)
	}
	if got.Security.Email != "security@example.com" {
		t.Errorf("security.email = %q, want security@example.com", got.Security.Email)
	}
	// AI.md PART 12: abuse@ must be opt-in, never defaulted
	if got.Abuse.Email != "" {
		t.Errorf("abuse.email = %q, want empty - the operator must opt in", got.Abuse.Email)
	}
	if got.General.Email != "" {
		t.Errorf("general.email = %q, want empty", got.General.Email)
	}
}

func TestResolveContactEmailFallbackChain(t *testing.T) {
	cfg := ContactConfig{
		Admin: ContactRoleConfig{Email: "admin@example.com"},
	}

	tests := []struct {
		role string
		want string
	}{
		{"admin", "admin@example.com"},
		{"security", "admin@example.com"},
		{"abuse", "admin@example.com"},
		{"general", "admin@example.com"},
		{"unknown", "admin@example.com"},
	}

	for _, tt := range tests {
		if got := cfg.ResolveContactEmail(tt.role); got != tt.want {
			t.Errorf("ResolveContactEmail(%q) = %q, want %q", tt.role, got, tt.want)
		}
	}

	cfg.General.Email = "hello@example.com"
	if got := cfg.ResolveContactEmail("abuse"); got != "hello@example.com" {
		t.Errorf("abuse should fall back to general, got %q", got)
	}

	cfg.Abuse.Email = "abuse@example.com"
	if got := cfg.ResolveContactEmail("abuse"); got != "abuse@example.com" {
		t.Errorf("abuse should use its own address, got %q", got)
	}

	cfg.Security.Email = "security@example.com"
	if got := cfg.ResolveContactEmail("security"); got != "security@example.com" {
		t.Errorf("security should use its own address, got %q", got)
	}
}

func TestResolveContactWebhookFallbackChain(t *testing.T) {
	cfg := ContactConfig{
		Admin: ContactRoleConfig{Webhooks: map[string]string{"slack": "https://admin.example.com/hook"}},
	}

	if got := cfg.ResolveContactWebhook("security", "slack"); got != "https://admin.example.com/hook" {
		t.Errorf("security slack webhook = %q, want the admin fallback", got)
	}

	cfg.Security = ContactRoleConfig{Webhooks: map[string]string{"slack": "https://sec.example.com/hook"}}
	if got := cfg.ResolveContactWebhook("security", "slack"); got != "https://sec.example.com/hook" {
		t.Errorf("security slack webhook = %q, want its own hook", got)
	}

	if got := cfg.ResolveContactWebhook("security", "discord"); got != "" {
		t.Errorf("unset transport = %q, want empty", got)
	}
}

func TestDefaultPrivacyConfig(t *testing.T) {
	got := DefaultPrivacyConfig()

	if got.Data.Sold {
		t.Error("privacy.data.sold must default to false")
	}
	if len(got.Data.Sharing) == 0 {
		t.Error("privacy.data.sharing must document the disclosure rows")
	}
	if got.Content.DataCollection == "" || got.Content.DataSecurity == "" {
		t.Error("privacy content prose must have working defaults")
	}
}

func TestTrackingTypesRequiringURL(t *testing.T) {
	for _, kind := range []string{"matomo", "piwik", "owa", "umami"} {
		if !trackingTypesRequiringURL[kind] {
			t.Errorf("%s must require tracking.url", kind)
		}
	}
	for _, kind := range []string{"google", "plausible", "fathom", "simple", "cloudflare"} {
		if trackingTypesRequiringURL[kind] {
			t.Errorf("%s must not require tracking.url", kind)
		}
	}
}

func TestResolveDPOEmail(t *testing.T) {
	c := ContactConfig{Admin: ContactRoleConfig{Email: "admin@x"}, General: ContactRoleConfig{Email: "gen@x"}}
	if got := c.ResolveDPOEmail(); got != "gen@x" {
		t.Errorf("fallback to general = %q", got)
	}
	c.DPO.Email = " dpo@x "
	if got := c.ResolveDPOEmail(); got != "dpo@x" {
		t.Errorf("dpo email = %q", got)
	}
	c = ContactConfig{Admin: ContactRoleConfig{Email: "admin@x"}}
	if got := c.ResolveDPOEmail(); got != "" {
		t.Errorf("admin address must never be shown, got %q", got)
	}
}

func TestEffectiveCaptcha(t *testing.T) {
	cases := []struct {
		name    string
		cfg     PagesContactConfig
		overlay bool
		want    string
	}{
		{"default", PagesContactConfig{}, false, CaptchaSimple},
		{"recaptcha with keys", PagesContactConfig{Captcha: CaptchaReCaptcha, CaptchaSiteKey: "s", CaptchaSecretKey: "k"}, false, CaptchaReCaptcha},
		{"recaptcha without keys", PagesContactConfig{Captcha: CaptchaReCaptcha}, false, CaptchaSimple},
		{"hcaptcha on overlay", PagesContactConfig{Captcha: CaptchaHCaptcha, CaptchaSiteKey: "s", CaptchaSecretKey: "k"}, true, CaptchaSimple},
	}
	for _, c := range cases {
		if got := c.cfg.EffectiveCaptcha(c.overlay); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
