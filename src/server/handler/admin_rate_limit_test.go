package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

func TestGetRateLimitConfigReturnsCurrentSettings(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	want := config.DefaultRateLimitConfig()
	want.GlobalBurst = 321
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: want}})

	w := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/security/ratelimit", nil)
	request.Header.Set("Accept", "application/json")
	GetRateLimitConfig(w, request)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			RateLimit map[string]interface{} `json:"rate_limit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	read, ok := response.Data.RateLimit["read"].(map[string]interface{})
	if !response.OK || response.Data.RateLimit["global_burst"] != float64(321) || !ok || read["requests"] != float64(120) {
		t.Fatalf("response = %+v, want current global_burst 321", response)
	}
}

func TestApplyRateLimitAPIRequestPreservesOmittedValues(t *testing.T) {
	current := config.DefaultRateLimitConfig()
	current.Write.Requests = 22
	request := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"read":{"requests":240}}`))
	got, err := applyRateLimitAPIRequest(request, current)
	if err != nil {
		t.Fatal(err)
	}
	if got.Read.Requests != 240 || got.Read.Window != current.Read.Window || got.Write != current.Write || got.Auth != current.Auth {
		t.Fatalf("partial update = %+v, want only read.requests changed from %+v", got, current)
	}
}

func TestApplyRateLimitAPIRequestRejectsUnknownAndInvalidValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
	}{
		{name: "unknown top-level key", body: `{"enabled":false}`, status: http.StatusBadRequest},
		{name: "unknown nested key", body: `{"read":{"limit":12}}`, status: http.StatusBadRequest},
		{name: "zero count", body: `{"read":{"requests":0}}`, status: http.StatusUnprocessableEntity},
		{name: "count above maximum", body: `{"global_burst":1000001}`, status: http.StatusUnprocessableEntity},
		{name: "window above maximum", body: `{"auth":{"login":{"window":86401}}}`, status: http.StatusUnprocessableEntity},
		{name: "fractional count", body: `{"read":{"requests":1.5}}`, status: http.StatusUnprocessableEntity},
		{name: "malformed JSON", body: `{"read":`, status: http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(test.body))
			_, err := applyRateLimitAPIRequest(request, config.DefaultRateLimitConfig())
			var apiErr *rateLimitAPIError
			if !errors.As(err, &apiErr) || apiErr.status != test.status {
				t.Fatalf("error = %v, want API status %d", err, test.status)
			}
		})
	}
}

func TestApplyRateLimitConfigRequest(t *testing.T) {
	req := rateLimitConfigRequest{
		GlobalBurst:    240,
		StrictRequests: 10, StrictWindow: 900,
		AuthFailuresRequests: 5, AuthFailuresWindow: 900,
		ReadRequests: 120, ReadWindow: 60,
		WriteRequests: 10, WriteWindow: 60,
		HealthRequests: 120, HealthWindow: 60,
		LoginRequests: 5, LoginWindow: 900,
		ResetRequests: 3, ResetWindow: 3600,
		RegisterRequests: 5, RegisterWindow: 3600,
	}
	got, err := applyRateLimitConfigRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Read != (config.RateLimitBucket{Requests: 120, Window: 60}) || got.Auth.PasswordReset != (config.RateLimitBucket{Requests: 3, Window: 3600}) || got.Strict != (config.RateLimitBucket{Requests: 10, Window: 900}) || got.AuthFailures != (config.RateLimitBucket{Requests: 5, Window: 900}) {
		t.Fatalf("mapped rate limit config = %+v", got)
	}

	req.WriteWindow = 0
	if _, err := applyRateLimitConfigRequest(req); err == nil {
		t.Fatal("expected invalid zero window to be rejected")
	}
	maxDurationSeconds := int64((time.Duration(1<<63 - 1)) / time.Second)
	if int64(int(^uint(0)>>1)) > maxDurationSeconds {
		req.WriteWindow = 60
		req.ReadWindow = int(maxDurationSeconds + 1)
		if _, err := applyRateLimitConfigRequest(req); err == nil {
			t.Fatal("expected duration-overflowing window to be rejected")
		}
	}
}

func TestDecodeRateLimitConfigForm(t *testing.T) {
	r := httptest.NewRequest("POST", "/server/administration/security/ratelimit", strings.NewReader("global_burst=240&strict_requests=10&strict_window=900&auth_failures_requests=5&auth_failures_window=900&read_requests=120&read_window=60&write_requests=10&write_window=60&health_requests=120&health_window=60&login_requests=5&login_window=900&password_reset_requests=3&password_reset_window=3600&registration_requests=5&registration_window=3600"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var got rateLimitConfigRequest
	if err := decodeRateLimitConfigForm(r, &got); err != nil {
		t.Fatal(err)
	}
	if got.GlobalBurst != 240 || got.StrictRequests != 10 || got.AuthFailuresRequests != 5 || got.ResetWindow != 3600 || got.RegisterRequests != 5 {
		t.Fatalf("decoded rate limit form = %+v", got)
	}
}

func TestDecodeRateLimitConfigFormRejectsRemovedEnabledField(t *testing.T) {
	body := "enabled=off&global_burst=240&strict_requests=10&strict_window=900&auth_failures_requests=5&auth_failures_window=900&read_requests=120&read_window=60&write_requests=10&write_window=60&health_requests=120&health_window=60&login_requests=5&login_window=900&password_reset_requests=3&password_reset_window=3600&registration_requests=5&registration_window=3600"
	r := httptest.NewRequest("POST", "/server/administration/security/ratelimit", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var request rateLimitConfigRequest
	if err := decodeRateLimitConfigForm(r, &request); err == nil {
		t.Fatal("decodeRateLimitConfigForm() accepted the removed enabled field")
	}
}
