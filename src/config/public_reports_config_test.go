package config

import "testing"

func TestValidateWebReportsUsesSafeDefaults(t *testing.T) {
	cfg := DefaultAppConfig()
	cfg.Web.Reports.RateLimitPerMinute = 0
	cfg.Web.Reports.RateLimitPerIPBurst = -1
	cfg.Web.CSP.ReportsSampleRate = 2

	validateWebReports(cfg)

	if cfg.Web.Reports.RateLimitPerMinute != 60 {
		t.Fatalf("rate limit = %d, want 60", cfg.Web.Reports.RateLimitPerMinute)
	}
	if cfg.Web.Reports.RateLimitPerIPBurst != 10 {
		t.Fatalf("burst = %d, want 10", cfg.Web.Reports.RateLimitPerIPBurst)
	}
	if cfg.Web.CSP.ReportsSampleRate != 1 {
		t.Fatalf("sample rate = %g, want 1", cfg.Web.CSP.ReportsSampleRate)
	}
}
