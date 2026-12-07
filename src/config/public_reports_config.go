package config

import "math"

func validateWebReports(cfg *AppConfig) {
	defaults := DefaultAppConfig().Web
	if cfg.Web.Reports.RateLimitPerMinute <= 0 {
		warnConfig("invalid web.reports.rate_limit_per_minute, using default %d", defaults.Reports.RateLimitPerMinute)
		cfg.Web.Reports.RateLimitPerMinute = defaults.Reports.RateLimitPerMinute
	}
	if cfg.Web.Reports.RateLimitPerIPBurst <= 0 {
		warnConfig("invalid web.reports.rate_limit_per_ip_burst, using default %d", defaults.Reports.RateLimitPerIPBurst)
		cfg.Web.Reports.RateLimitPerIPBurst = defaults.Reports.RateLimitPerIPBurst
	}
	if math.IsNaN(cfg.Web.CSP.ReportsSampleRate) || math.IsInf(cfg.Web.CSP.ReportsSampleRate, 0) || cfg.Web.CSP.ReportsSampleRate < 0 || cfg.Web.CSP.ReportsSampleRate > 1 {
		warnConfig("invalid web.csp.reports_sample_rate, using default %g", defaults.CSP.ReportsSampleRate)
		cfg.Web.CSP.ReportsSampleRate = defaults.CSP.ReportsSampleRate
	}
}
