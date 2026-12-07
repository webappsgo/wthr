package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"gopkg.in/yaml.v3"
)

func TestUpdateRateLimitConfigAPIPartialUpdatePersistsAndPreservesValues(t *testing.T) {
	configureIsolatedRateLimitConfig(t)
	current := config.GetGlobalConfig().Server.RateLimit
	current.Write.Requests = 23
	config.GetGlobalConfig().Server.RateLimit = current

	request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/security/ratelimit", strings.NewReader(`{"read":{"requests":240}}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	UpdateRateLimitConfig(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	updated := config.GetGlobalConfig().Server.RateLimit
	if updated.Read.Requests != 240 || updated.Read.Window != current.Read.Window || updated.Write != current.Write {
		t.Fatalf("updated config = %+v, want only read.requests changed from %+v", updated, current)
	}
	var saved struct {
		Server struct {
			RateLimit config.RateLimitConfig `yaml:"rate_limit"`
		} `yaml:"server"`
	}
	data, err := os.ReadFile(filepath.Join(config.CurrentConfigDir(), "yaml.d", "security.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Server.RateLimit.Read.Requests != 240 || saved.Server.RateLimit.Write != current.Write {
		t.Fatalf("persisted config = %+v, want partial update and preserved write bucket", saved.Server.RateLimit)
	}
	var envelope struct {
		OK   bool `json:"ok"`
		Data struct {
			RateLimit map[string]json.RawMessage `json:"rate_limit"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	var read map[string]int
	if err := json.Unmarshal(envelope.Data.RateLimit["read"], &read); err != nil {
		t.Fatal(err)
	}
	if !envelope.OK || read["requests"] != 240 {
		t.Fatalf("response = %+v, want updated nested rate_limit envelope", envelope)
	}
}

func TestUpdateRateLimitConfigAPIUsesCanonicalErrors(t *testing.T) {
	for _, test := range []struct {
		name   string
		body   string
		status int
		code   string
	}{
		{name: "malformed JSON", body: `{"read":`, status: http.StatusBadRequest, code: "INVALID_JSON"},
		{name: "unknown field", body: `{"unknown":1}`, status: http.StatusBadRequest, code: "UNKNOWN_FIELD"},
		{name: "invalid value", body: `{"read":{"window":0}}`, status: http.StatusUnprocessableEntity, code: "VALIDATION_FAILED"},
	} {
		t.Run(test.name, func(t *testing.T) {
			configureIsolatedRateLimitConfig(t)
			request := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/security/ratelimit", strings.NewReader(test.body))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json")
			response := httptest.NewRecorder()
			UpdateRateLimitConfig(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.status, response.Body.String())
			}
			var envelope struct {
				OK    bool   `json:"ok"`
				Error string `json:"error"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
				t.Fatal(err)
			}
			if envelope.OK || envelope.Error != test.code {
				t.Fatalf("error envelope = %+v, want error %q", envelope, test.code)
			}
		})
	}
}

func configureIsolatedRateLimitConfig(t *testing.T) {
	t.Helper()
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := config.ServerSettings{RateLimit: config.DefaultRateLimitConfig()}
	config.SetGlobalConfig(&config.AppConfig{Server: settings})
}
