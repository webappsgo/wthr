package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestValidateTrackingPageValue(t *testing.T) {
	credentialURL := (&url.URL{Scheme: "https", User: url.UserPassword("user", "pass"), Host: "analytics.example"}).String()
	fileURL := (&url.URL{Scheme: "file", Path: "/tmp/analytics"}).String()
	validURL := (&url.URL{Scheme: "https", Host: "analytics.example"}).String()
	tests := []struct {
		name  string
		value config.TrackingConfig
		want  bool
	}{
		{name: "disabled", value: config.TrackingConfig{}, want: true},
		{name: "google analytics", value: config.TrackingConfig{Type: "google", ID: "G-ABC123"}, want: true},
		{name: "matomo requires URL", value: config.TrackingConfig{Type: "matomo", ID: "1"}},
		{name: "URL rejects credentials", value: config.TrackingConfig{Type: "owa", ID: "site", URL: credentialURL}},
		{name: "URL requires HTTP scheme", value: config.TrackingConfig{Type: "umami", ID: "12345678-1234-1234-1234-123456789abc", URL: fileURL}},
		{name: "valid self-hosted URL", value: config.TrackingConfig{Type: "umami", ID: "12345678-1234-1234-1234-123456789abc", URL: validURL}, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateTrackingPageValue(test.value)
			if (err == nil) != test.want {
				t.Fatalf("validateTrackingPageValue(%+v) error = %v, want success %t", test.value, err, test.want)
			}
		})
	}
}

func TestShowAdminTrackingPageRendersNoJSFormData(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{
		Tracking: config.TrackingConfig{Type: "matomo", ID: "2", URL: "https://analytics.example"},
	}})
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	var templateName string
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		templateName, rendered = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	response := httptest.NewRecorder()
	ShowAdminTrackingPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/tracking", nil))
	tracking, ok := rendered["Tracking"].(trackingPageData)
	if response.Code != http.StatusOK || templateName != "admin/admin_tracking.tmpl" || !ok || tracking.Type != "matomo" || tracking.ID != "2" || tracking.URL != "https://analytics.example" {
		t.Fatalf("tracking render status=%d template=%q data=%#v", response.Code, templateName, rendered)
	}
	options, ok := rendered["ProviderOptions"].([]trackingProviderOption)
	if !ok || len(options) != len(config.ValidTrackingTypes) {
		t.Fatalf("tracking provider options = %#v", rendered["ProviderOptions"])
	}
}
