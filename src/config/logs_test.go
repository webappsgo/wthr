package config

import (
	"testing"

	"gopkg.in/yaml.v3"
)

func TestDefaultAuditLogSettings(t *testing.T) {
	audit := DefaultAppConfig().Server.Logs.Audit
	if !audit.Enabled || audit.Filename != "audit.log" || audit.Group != "" || audit.Format != "json" || audit.Rotate != "daily" || audit.Keep != "none" || audit.Compress.Set {
		t.Fatalf("default audit settings = %+v", audit)
	}
}

func TestAuditLogConfigLoadsAndValidatesRetention(t *testing.T) {
	cfg := DefaultAppConfig()
	if err := yaml.Unmarshal([]byte("server:\n  logs:\n    audit:\n      enabled: true\n      filename: security-audit.jsonl\n      format: json\n      rotate: daily\n      keep: 90d\n      compress: true\n"), cfg); err != nil {
		t.Fatal(err)
	}
	validateConfig(cfg)
	audit := cfg.Server.Logs.Audit
	if audit.Filename != "security-audit.jsonl" || audit.Keep != "90d" || !audit.Compress.Or(false) || !audit.Compress.Set {
		t.Fatalf("loaded audit settings = %+v", audit)
	}
	for _, keep := range []string{"none", "0", "7", "30d", "12m", "forever"} {
		if !validAuditRetention(keep) {
			t.Errorf("validAuditRetention(%q) = false", keep)
		}
	}
	for _, keep := range []string{"", "-1d", "1y", "daily", "1.5d"} {
		if validAuditRetention(keep) {
			t.Errorf("validAuditRetention(%q) = true", keep)
		}
	}
}

func TestAuditCompressionOverridePreservesUnsetAndExplicitFalse(t *testing.T) {
	for _, test := range []struct {
		name  string
		input string
		set   bool
		value bool
	}{
		{name: "empty inherits", input: "compress: \"\"\n", set: false},
		{name: "explicit false overrides", input: "compress: false\n", set: true, value: false},
		{name: "explicit true overrides", input: "compress: true\n", set: true, value: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var audit AuditLogConfig
			if err := yaml.Unmarshal([]byte(test.input), &audit); err != nil {
				t.Fatal(err)
			}
			if audit.Compress.Set != test.set || audit.Compress.Value != test.value {
				t.Fatalf("compress=%+v, want set=%t value=%t", audit.Compress, test.set, test.value)
			}
			if got := audit.Compress.Or(true); got != (test.value || !test.set) {
				t.Fatalf("effective compression=%t", got)
			}
		})
	}
}

func TestAuditLogConfigLoadsCanonicalFileAndGroupKeys(t *testing.T) {
	cfg := DefaultAppConfig()
	if err := yaml.Unmarshal([]byte("log:\n  audit:\n    filename: security-audit.jsonl\n    group: auditors\n"), cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Logs.Audit.Filename != "security-audit.jsonl" || cfg.Server.Logs.Audit.Group != "auditors" {
		t.Fatalf("canonical audit settings = %+v", cfg.Server.Logs.Audit)
	}
}

func TestInvalidAuditLogSettingsUseDefaults(t *testing.T) {
	cfg := DefaultAppConfig()
	cfg.Server.Logs.Audit.Filename = "../outside.log"
	cfg.Server.Logs.Audit.Format = "text"
	cfg.Server.Logs.Audit.Keep = "forever-ish"
	cfg.Server.Logs.Audit.Group = "bad group"
	validateConfig(cfg)
	audit := cfg.Server.Logs.Audit
	if audit.Filename != "audit.log" || audit.Format != "json" || audit.Keep != "none" || audit.Group != "" {
		t.Fatalf("invalid audit settings were not reset: %+v", audit)
	}
}
