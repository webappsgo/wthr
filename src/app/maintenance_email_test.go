package app

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

type maintenanceEmailMailer struct {
	enabled bool
	to      string
	subject string
	body    string
	err     error
}

func (m *maintenanceEmailMailer) IsEnabled() bool { return m.enabled }

func (m *maintenanceEmailMailer) SendEmail(to, subject, body string) error {
	m.to, m.subject, m.body = to, subject, body
	return m.err
}

func TestSendMaintenanceContactEmail(t *testing.T) {
	t.Run("disabled or missing mailer is a no-op", func(t *testing.T) {
		if err := sendMaintenanceContactEmail(nil, "admin@example.test", "startup", nil); err != nil {
			t.Fatalf("nil mailer error = %v", err)
		}
		mailer := &maintenanceEmailMailer{}
		if err := sendMaintenanceContactEmail(mailer, "admin@example.test", "startup", nil); err != nil {
			t.Fatalf("disabled mailer error = %v", err)
		}
		if mailer.to != "" {
			t.Fatalf("disabled mailer sent to %q", mailer.to)
		}
	})

	t.Run("blank recipient is a no-op", func(t *testing.T) {
		mailer := &maintenanceEmailMailer{enabled: true}
		if err := sendMaintenanceContactEmail(mailer, " \t", "startup", nil); err != nil {
			t.Fatalf("blank recipient error = %v", err)
		}
		if mailer.to != "" {
			t.Fatalf("blank recipient sent to %q", mailer.to)
		}
	})

	t.Run("renders and sends to trimmed recipient", func(t *testing.T) {
		mailer := &maintenanceEmailMailer{enabled: true}
		err := sendMaintenanceContactEmail(mailer, " admin@example.test ", "startup", map[string]any{
			"app_name": "Weather", "app_url": "https://weather.example.test/", "version": "1.0.0",
		})
		if err != nil {
			t.Fatalf("sendMaintenanceContactEmail() error = %v", err)
		}
		if mailer.to != "admin@example.test" || mailer.subject == "" || mailer.body == "" {
			t.Fatalf("sent mail = %#v, want trimmed recipient and rendered content", mailer)
		}
	})

	t.Run("returns render and delivery errors", func(t *testing.T) {
		mailer := &maintenanceEmailMailer{enabled: true}
		if err := sendMaintenanceContactEmail(mailer, "admin@example.test", "missing-template", nil); err == nil {
			t.Fatal("missing template returned no error")
		}
		wantErr := errors.New("delivery failed")
		mailer.err = wantErr
		if err := sendMaintenanceContactEmail(mailer, "admin@example.test", "startup", map[string]any{
			"app_name": "Weather", "app_url": "https://weather.example.test/", "version": "1.0.0",
		}); !errors.Is(err, wantErr) {
			t.Fatalf("delivery error = %v, want %v", err, wantErr)
		}
	})
}

func TestWriteMinimalTemplateErrorNegotiatesSafeResponse(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	tests := []struct {
		name        string
		path        string
		accept      string
		contentType string
		body        string
	}{
		{name: "API path", path: cfg.GetAPIPath() + "/health", contentType: "application/problem+json; charset=utf-8", body: `"status":500`},
		{name: "JSON accept", path: "/page", accept: "application/json", contentType: "application/problem+json; charset=utf-8", body: `"status":500`},
		{name: "plain text accept", path: "/page", accept: "text/plain", contentType: "text/plain; charset=utf-8", body: "Internal Server Error"},
		{name: "HTML default", path: "/page", accept: "text/html", contentType: "text/html; charset=utf-8", body: "The page could not be rendered."},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			request.Header.Set("Accept", test.accept)
			response := httptest.NewRecorder()
			writeMinimalTemplateError(response, request)
			if response.Code != http.StatusInternalServerError {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
			}
			if got := response.Header().Get("Content-Type"); got != test.contentType {
				t.Errorf("Content-Type = %q, want %q", got, test.contentType)
			}
			if !strings.Contains(response.Body.String(), test.body) {
				t.Errorf("body %q does not contain %q", response.Body.String(), test.body)
			}
			if response.Header().Get("Vary") != "Accept, User-Agent" {
				t.Errorf("Vary = %q, want Accept, User-Agent", response.Header().Get("Vary"))
			}
		})
	}
}
