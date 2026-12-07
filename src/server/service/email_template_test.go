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
		{"password_reset_admin", map[string]any{"app_name": "Weather", "recipient_username": "user", "expires": "1 hour", "reset_link": "https://example.test/reset"}},
		{"recovery_key_used", map[string]any{"app_name": "Weather", "recipient_username": "user", "timestamp": "now", "remaining_keys": 2}},
		{"recovery_keys_low", map[string]any{"app_name": "Weather", "recipient_username": "user", "remaining_keys": 2, "recovery_link": "https://example.test/settings/security"}},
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
			if strings.Contains(subject+body, "{app_name}") || strings.Contains(subject+body, "{recipient_username}") {
				t.Fatalf("RenderEmailTemplate() left variables unsubstituted: %s", subject+body)
			}
		})
	}
}
