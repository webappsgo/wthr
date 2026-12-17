package config

import (
	"fmt"
	"log"
	"strings"
)

// SaveIPAllowlistArea persists trusted IP entries at the security.allowlist key.
func SaveIPAllowlistArea(entries []IPAllowlistEntry) error {
	if err := WriteSetting("security.allowlist", entries); err != nil {
		return fmt.Errorf("save security allowlist: %w", err)
	}
	return nil
}

// CurrentPasswordPolicy returns the merged policy, including shared settings
// written by the admin API and compliance minimums.
func CurrentPasswordPolicy() PasswordPolicyConfig {
	cfg := GetGlobalConfig()
	policy := DefaultPasswordPolicyConfig()
	var compliance ComplianceConfig
	if cfg != nil {
		policy = cfg.Server.Security.Password
		if policy.MinLength == 0 {
			policy = DefaultPasswordPolicyConfig()
		}
		compliance = cfg.Server.Compliance
	}
	values := []struct {
		key string
		set func(any)
	}{
		{"min_length", func(v any) {
			if n, ok := settingInt(v); ok {
				policy.MinLength = n
			}
		}},
		{"require_uppercase", func(v any) {
			if b, ok := v.(bool); ok {
				policy.RequireUppercase = b
			}
		}},
		{"require_lowercase", func(v any) {
			if b, ok := v.(bool); ok {
				policy.RequireLowercase = b
			}
		}},
		{"require_number", func(v any) {
			if b, ok := v.(bool); ok {
				policy.RequireNumber = b
			}
		}},
		{"require_special", func(v any) {
			if b, ok := v.(bool); ok {
				policy.RequireSpecial = b
			}
		}},
		{"max_age_days", func(v any) {
			if n, ok := settingInt(v); ok {
				policy.MaxAgeDays = n
			}
		}},
		{"history_count", func(v any) {
			if n, ok := settingInt(v); ok {
				policy.HistoryCount = n
			}
		}},
	}
	for _, item := range values {
		value, exists, err := ReadSetting("server.security.password." + item.key)
		if err != nil {
			log.Printf("WARN: unable to read password policy %s", item.key)
			continue
		}
		if exists {
			item.set(value)
		}
	}
	return EffectivePasswordPolicy(policy, compliance)
}

func settingInt(value any) (int, bool) {
	switch n := value.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), uint64(int(n)) == n
	case string:
		var parsed int
		_, err := fmt.Sscanf(strings.TrimSpace(n), "%d", &parsed)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func validateServerPasswordPolicy(cfg *AppConfig) {
	policy := &cfg.Server.Security.Password
	if policy.MinLength < 8 || policy.MinLength > 256 {
		warnConfig("invalid security.password.min_length; using default 8")
		policy.MinLength = 8
	}
	if policy.MaxAgeDays < 0 || policy.MaxAgeDays > 3650 {
		warnConfig("invalid security.password.max_age_days; using default 0")
		policy.MaxAgeDays = 0
	}
	if policy.HistoryCount < 0 || policy.HistoryCount > 100 {
		warnConfig("invalid security.password.history_count; using default 0")
		policy.HistoryCount = 0
	}
	*policy = EffectivePasswordPolicy(*policy, cfg.Server.Compliance)
}
