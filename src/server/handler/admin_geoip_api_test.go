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
)

func TestAdminGeoIPSettingsAPIIncludesPolicyAndStatus(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP = config.GeoIPConfig{
		DenyCountries:   []string{"CN"},
		UnknownBehavior: "allow",
		TorBehavior:     "block",
	}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	dataDir := t.TempDir()
	geoIPDir := filepath.Join(dataDir, "security", "geoip")
	if err := os.MkdirAll(geoIPDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(geoIPDir, "user-country.mmdb"), []byte("invalid mmdb"), 0600); err != nil {
		t.Fatal(err)
	}
	request, response := newAPITestContext("/api/v1/server/administration/network/geoip")
	request.Header.Set("Accept", "application/json")
	(&AdminGeoIPHandler{DataDir: dataDir}).GetGeoIPSettingsAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	var result struct {
		OK   bool                       `json:"ok"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	wantKeys := []string{"deny_countries", "allow_countries", "unknown_behavior", "tor_behavior", "content_restrictions", "presets", "databases"}
	if !result.OK || len(result.Data) != len(wantKeys) {
		t.Fatalf("data keys = %v, want exactly %v", result.Data, wantKeys)
	}
	for _, key := range wantKeys {
		if _, exists := result.Data[key]; !exists {
			t.Errorf("missing data key %q", key)
		}
	}
	var deny []string
	var unknown, tor string
	if err := json.Unmarshal(result.Data["deny_countries"], &deny); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(result.Data["unknown_behavior"], &unknown); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(result.Data["tor_behavior"], &tor); err != nil {
		t.Fatal(err)
	}
	if len(deny) != 1 || deny[0] != "CN" || unknown != "allow" || tor != "block" {
		t.Fatalf("response did not include the configured policy: deny=%v unknown=%q tor=%q", deny, unknown, tor)
	}
	var databases []map[string]json.RawMessage
	if err := json.Unmarshal(result.Data["databases"], &databases); err != nil {
		t.Fatal(err)
	}
	if len(databases) != 4 {
		t.Fatalf("database states = %d, want four", len(databases))
	}
	for i, database := range databases {
		if len(database) != 4 {
			t.Errorf("database state %d has keys %v, want exactly file, database_type, build_epoch and size", i, database)
		}
		for _, key := range []string{"file", "database_type", "build_epoch", "size"} {
			if _, exists := database[key]; !exists {
				t.Errorf("database state %d is missing %q", i, key)
			}
		}
	}
}

func TestPatchGeoIPSettingsAPIPreservesOmittedFields(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP = config.GeoIPConfig{
		DenyCountries:       []string{"RU"},
		AllowCountries:      []string{"US"},
		UnknownBehavior:     "block",
		TorBehavior:         "allow",
		ContentRestrictions: map[string][]string{"US": {"earthquake:us-1"}},
		Presets:             map[string][]string{"existing": {"US"}},
	}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("CONFIG_DIR", t.TempDir())

	request, response := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/network/geoip", map[string]interface{}{
		"deny_countries": []string{"CN"},
	})
	(&AdminGeoIPHandler{}).PatchGeoIPSettingsAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	updated := config.GetGlobalConfig().Server.GeoIP
	if len(updated.DenyCountries) != 1 || updated.DenyCountries[0] != "CN" || len(updated.AllowCountries) != 1 || updated.AllowCountries[0] != "US" || updated.UnknownBehavior != "block" || updated.TorBehavior != "allow" {
		t.Fatalf("omitted policy fields changed: %+v", updated)
	}
	if len(updated.ContentRestrictions["US"]) != 1 || len(updated.Presets["existing"]) != 1 {
		t.Fatalf("omitted map fields changed: %+v", updated)
	}
}

func TestPatchGeoIPSettingsAPIRejectsUnknownAndInvalidFields(t *testing.T) {
	for _, test := range []struct {
		name string
		body map[string]interface{}
		want int
	}{
		{name: "unknown field", body: map[string]interface{}{"action": "block"}, want: http.StatusBadRequest},
		{name: "lowercase country", body: map[string]interface{}{"deny_countries": []string{"us"}}, want: http.StatusUnprocessableEntity},
		{name: "invalid behavior", body: map[string]interface{}{"unknown_behavior": "deny"}, want: http.StatusUnprocessableEntity},
		{name: "invalid preset name", body: map[string]interface{}{"presets": map[string][]string{"Bad Name": {"US"}}}, want: http.StatusUnprocessableEntity},
		{name: "oversized preset", body: map[string]interface{}{"presets": map[string][]string{"ok": make([]string, 251)}}, want: http.StatusUnprocessableEntity},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, response := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/network/geoip", test.body)
			(&AdminGeoIPHandler{}).PatchGeoIPSettingsAPI(response, request)
			if response.Code != test.want {
				t.Fatalf("status = %d, want %d; body = %s", response.Code, test.want, response.Body.String())
			}
			if test.name == "unknown field" && (!strings.Contains(response.Body.String(), `"error": "BAD_REQUEST"`) || !strings.Contains(response.Body.String(), "Invalid request body") || strings.Contains(response.Body.String(), "GeoIP policy body")) {
				t.Fatalf("malformed body error was not safely translated: %s", response.Body.String())
			}
			if test.name != "unknown field" && (!strings.Contains(response.Body.String(), `"message": "Validation failed"`) || strings.Contains(response.Body.String(), "unknown_behavior must") || strings.Contains(response.Body.String(), "preset names must")) {
				t.Fatalf("validation error exposed raw details: %s", response.Body.String())
			}
		})
	}
}

func TestTriggerGeoIPUpdateAPIRequiresScheduler(t *testing.T) {
	request, response := newAPITestContext("/api/v1/server/administration/network/geoip/update")
	(&AdminGeoIPHandler{}).TriggerGeoIPUpdateAPI(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d; body = %s", response.Code, http.StatusInternalServerError, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), `"message": "Internal server error"`) || strings.Contains(response.Body.String(), "scheduler is unavailable") {
		t.Fatalf("missing scheduler error was not safely translated: %s", response.Body.String())
	}
}

func TestGeoIPUpdateAcceptedResponseUsesDocumentedDTO(t *testing.T) {
	response := httptest.NewRecorder()
	respondGeoIPUpdateAccepted(response)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
	}
	var envelope struct {
		OK   bool                       `json:"ok"`
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode update response: %v", err)
	}
	if len(envelope.Data) != 1 || string(envelope.Data["started"]) != "true" {
		t.Fatalf("update data = %v, want only started:true", envelope.Data)
	}
}
