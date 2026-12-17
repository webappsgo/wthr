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
			Settings map[string]interface{} `json:"settings"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	read, ok := response.Data.Settings["limit"].(map[string]interface{})["read"].(map[string]interface{})
	authFailures, authOK := response.Data.Settings["limit"].(map[string]interface{})["auth_failures"].(map[string]interface{})
	fileUpload, fileOK := response.Data.Settings["limit"].(map[string]interface{})["file_upload"].(map[string]interface{})
	if !response.OK || response.Data.Settings["limit"].(map[string]interface{})["global_burst"] != float64(321) || !ok || read["requests"] != float64(120) || !authOK || authFailures["prefix_requests"] != float64(20) || authFailures["global_requests"] != float64(1000) || !fileOK || fileUpload["window"] != float64(3600) {
		t.Fatalf("response = %+v, want current global_burst 321", response)
	}
	if _, exists := response.Data.Settings["limit"].(map[string]interface{})["auth"]; exists {
		t.Fatalf("response contains removed auth-specific limits: %+v", response.Data.Settings["limit"].(map[string]interface{})["auth"])
	}
}

func TestUpdateRateLimitConfigUsesLocalizedSafeErrorMessage(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: config.DefaultRateLimitConfig()}})

	w := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/security/ratelimit", strings.NewReader(`{"limit":`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	UpdateRateLimitConfig(w, request)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "Request body must be valid JSON") || strings.Contains(w.Body.String(), "unexpected token") {
		t.Fatalf("response exposed an untranslated parser detail: %s", w.Body.String())
	}
}

func TestApplyRateLimitAPIRequestPreservesOmittedValues(t *testing.T) {
	current := config.DefaultRateLimitConfig()
	current.Write.Requests = 22
	request := httptest.NewRequest(http.MethodPatch, "/", strings.NewReader(`{"limit":{"read":{"requests":240}}}`))
	got, err := applyRateLimitAPIRequest(request, current)
	if err != nil {
		t.Fatal(err)
	}
	if got.Read.Requests != 240 || got.Read.Window != current.Read.Window || got.Write != current.Write {
		t.Fatalf("partial update = %+v, want only read.requests changed from %+v", got, current)
	}
}

func TestApplyRateLimitAPIRequestRejectsUnknownAndInvalidValues(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
	}{
		{name: "unknown top-level key", body: `{"limit":{"enabled":false}}`, status: http.StatusBadRequest},
		{name: "unknown nested key", body: `{"limit":{"read":{"limit":12}}}`, status: http.StatusBadRequest},
		{name: "zero count", body: `{"limit":{"read":{"requests":0}}}`, status: http.StatusUnprocessableEntity},
		{name: "count above maximum", body: `{"limit":{"global_burst":1000001}}`, status: http.StatusUnprocessableEntity},
		{name: "removed auth limits", body: `{"limit":{"auth":{"login":{"window":86401}}}}`, status: http.StatusBadRequest},
		{name: "prefix failure budget above maximum", body: `{"limit":{"auth_failures":{"prefix_requests":1000001}}}`, status: http.StatusUnprocessableEntity},
		{name: "file upload window above maximum", body: `{"limit":{"file_upload":{"window":86401}}}`, status: http.StatusUnprocessableEntity},
		{name: "fractional count", body: `{"limit":{"read":{"requests":1.5}}}`, status: http.StatusUnprocessableEntity},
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
		AuthFailuresPrefixRequests: 20, AuthFailuresGlobalRequests: 1000,
		ReadRequests: 120, ReadWindow: 60,
		WriteRequests: 10, WriteWindow: 60,
		HealthRequests: 120, HealthWindow: 60,
		FileUploadRequests: 10, FileUploadWindow: 3600,
	}
	got, err := applyRateLimitConfigRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Read != (config.RateLimitBucket{Requests: 120, Window: 60}) || got.Strict != (config.RateLimitBucket{Requests: 10, Window: 900}) || got.AuthFailures.RateLimitBucket != (config.RateLimitBucket{Requests: 5, Window: 900}) || got.AuthFailures.PrefixRequests != 20 || got.AuthFailures.GlobalRequests != 1000 || got.FileUpload != (config.RateLimitBucket{Requests: 10, Window: 3600}) {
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
	r := httptest.NewRequest("POST", "/server/administration/security/ratelimit", strings.NewReader("limit.global_burst=240&limit.strict.requests=10&limit.strict.window=900&limit.auth_failures.requests=5&limit.auth_failures.window=900&limit.auth_failures.prefix_requests=20&limit.auth_failures.global_requests=1000&limit.read.requests=120&limit.read.window=60&limit.write.requests=10&limit.write.window=60&limit.health.requests=120&limit.health.window=60&limit.file_upload.requests=10&limit.file_upload.window=3600"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var got rateLimitConfigRequest
	if err := decodeRateLimitConfigForm(r, &got); err != nil {
		t.Fatal(err)
	}
	if got.GlobalBurst != 240 || got.StrictRequests != 10 || got.AuthFailuresRequests != 5 || got.AuthFailuresPrefixRequests != 20 || got.FileUploadWindow != 3600 {
		t.Fatalf("decoded rate limit form = %+v", got)
	}
}

func TestDecodeRateLimitConfigFormRejectsRemovedEnabledField(t *testing.T) {
	body := "enabled=off&limit.global_burst=240&limit.strict.requests=10&limit.strict.window=900&limit.auth_failures.requests=5&limit.auth_failures.window=900&limit.auth_failures.prefix_requests=20&limit.auth_failures.global_requests=1000&limit.read.requests=120&limit.read.window=60&limit.write.requests=10&limit.write.window=60&limit.health.requests=120&limit.health.window=60&limit.file_upload.requests=10&limit.file_upload.window=3600"
	r := httptest.NewRequest("POST", "/server/administration/security/ratelimit", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var request rateLimitConfigRequest
	if err := decodeRateLimitConfigForm(r, &request); err == nil {
		t.Fatal("decodeRateLimitConfigForm() accepted the removed enabled field")
	}
}
