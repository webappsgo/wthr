package service

import (
	"testing"
	"time"
)

func TestValidBreachTrigger(t *testing.T) {
	for _, trigger := range []string{"brute_force", "credential_stuffing", "unusual_access", "mass_export", "privilege_escalation", "api_abuse", "session_anomaly", "database_anomaly", "file_access_anomaly", "config_tampering"} {
		if !validBreachTrigger(trigger) {
			t.Errorf("validBreachTrigger(%q) = false", trigger)
		}
	}
	if validBreachTrigger("unknown") {
		t.Fatal("unknown trigger was accepted")
	}
}

func TestComputeBreachDeadlineUsesStrictestBound(t *testing.T) {
	discovered := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		severity  string
		standards []string
		want      time.Time
	}{
		{"critical", []string{"gdpr"}, discovered},
		{"high", []string{"gdpr"}, discovered.Add(24 * time.Hour)},
		{"low", []string{"gdpr", "hipaa"}, discovered.Add(72 * time.Hour)},
		{"low", nil, discovered.Add(7 * 24 * time.Hour)},
	}
	for _, test := range tests {
		if got := computeBreachDeadline(discovered, test.severity, test.standards); !got.Equal(test.want) {
			t.Errorf("computeBreachDeadline(%q, %v) = %s, want %s", test.severity, test.standards, got, test.want)
		}
	}
}
