package service

import (
	"strings"
	"testing"
)

func TestRequiredEmailTemplatesRenderLocalizedDefaults(t *testing.T) {
	templates := []struct {
		name string
		data map[string]any
	}{
		{"weather_alert", map[string]any{"severity_emoji": "!", "event": "Storm", "area": "Region", "severity": "Severe", "urgency": "Immediate", "source": "Agency", "effective": "now", "expires": "later", "description": "Details", "instructions": "Stay safe", "recipient_email": "user@example.test", "recipient_username": "user", "app_name": "Weather", "fqdn": "weather.example.test", "app_url": "https://example.test", "alert_id": "alert-1", "unsubscribe_token": "token"}},
		{"weather_alert_expired", map[string]any{"event": "Storm", "area": "Region", "source": "Agency", "expires": "now", "recipient_email": "user@example.test", "recipient_username": "user", "app_name": "Weather", "fqdn": "weather.example.test", "app_url": "https://example.test", "unsubscribe_token": "token"}},
		{"weather_alert_update", map[string]any{"severity_emoji": "!", "event": "Storm", "area": "Region", "severity": "Severe", "urgency": "Immediate", "source": "Agency", "effective": "now", "expires": "later", "description": "Details", "instructions": "Stay safe", "recipient_email": "user@example.test", "recipient_username": "user", "app_name": "Weather", "fqdn": "weather.example.test", "app_url": "https://example.test", "alert_id": "alert-1", "unsubscribe_token": "token"}},
		{"password_reset_admin", map[string]any{"app_name": "Weather", "recipient_username": "user", "expires": "1 hour", "reset_link": "https://example.test/reset", "app_url": "https://example.test"}},
		{"recovery_key_used", map[string]any{"app_name": "Weather", "recipient_username": "user", "timestamp": "now", "remaining_keys": 2, "app_url": "https://example.test"}},
		{"recovery_keys_low", map[string]any{"app_name": "Weather", "recipient_username": "user", "remaining_keys": 2, "recovery_link": "https://example.test/settings/security", "app_url": "https://example.test"}},
		{"update_staged", map[string]any{"app_name": "Weather", "current_version": "1.0.0", "staged_version": "1.1.0", "app_url": "https://example.test"}},
		{"maintenance_recovered", map[string]any{"app_name": "Weather", "recovery_cause": "operator_restart", "recovered_at": "now", "status": "healthy", "app_url": "https://example.test"}},
	}

	for _, tc := range templates {
		t.Run(tc.name, func(t *testing.T) {
			subject, body, err := RenderEmailTemplate(tc.name, "es", tc.data)
			if err != nil {
				t.Fatalf("RenderEmailTemplate() error = %v", err)
			}
			if subject == "" || body == "" {
				t.Fatalf("RenderEmailTemplate() returned an empty subject or body")
			}
			if strings.Contains(subject+body, "{") {
				t.Fatalf("RenderEmailTemplate() left variables unsubstituted: %s", subject+body)
			}
		})
	}
}
