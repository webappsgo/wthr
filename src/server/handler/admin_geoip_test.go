package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

func setGeoIPTestConfig(t *testing.T, cfg *config.AppConfig) {
	t.Helper()
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

func TestAdminGeoIPHandlerShowSettings(t *testing.T) {
	setGeoIPTestConfig(t, &config.AppConfig{})
	request, response := newAPITestContext("/server/administration/network/geoip")
	defer htmlRenderGuard(t)
	(&AdminGeoIPHandler{}).ShowGeoIPSettings(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
}

func TestGeoIPDatabaseStatus(t *testing.T) {
	dataDir := t.TempDir()
	geoipDir := filepath.Join(dataDir, "security", "geoip")
	if err := os.MkdirAll(geoipDir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"dbip-city-ipv4.mmdb": "city-v4",
		"dbip-city-ipv6.mmdb": "city-v6",
		"user-country.mmdb":   "country",
	} {
		if err := os.WriteFile(filepath.Join(geoipDir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"city_ipv4", "city_ipv6", "country"} {
		if err := os.WriteFile(filepath.Join(geoipDir, name+".last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	updated, size, present := geoIPDatabaseStatus(dataDir)
	if updated == "" || size != int64(len("city-v4city-v6country")) || present != 3 {
		t.Fatalf("geoIPDatabaseStatus() = (%q, %d, %d), want non-empty time, size 21 and 3 files", updated, size, present)
	}
	if updated, size, present := geoIPDatabaseStatus(""); updated != "" || size != 0 || present != 0 {
		t.Fatalf("empty data directory status = (%q, %d, %d), want empty status", updated, size, present)
	}
}

func TestAdminGeoIPHandlerUpdateSettingsWritesAreaFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.AppConfig{}
	setGeoIPTestConfig(t, cfg)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/network/geoip", strings.NewReader(`{"deny_countries":["cn","RU"],"allow_countries":[],"unknown_behavior":"block","tor_behavior":"allow","content_restrictions":{"us":["earthquake:us123"],"TOR":["earthquake:us456"]}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	(&AdminGeoIPHandler{}).UpdateGeoIPSettings(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", response.Code, response.Body.String())
	}
	if got := config.GetGlobalConfig().Server.GeoIP.DenyCountries; !reflect.DeepEqual(got, []string{"CN", "RU"}) {
		t.Fatalf("deny countries = %v", got)
	}
	geoip := config.GetGlobalConfig().Server.GeoIP
	if geoip.UnknownBehavior != "block" || geoip.TorBehavior != "allow" || !reflect.DeepEqual(geoip.ContentRestrictions, map[string][]string{"US": {"earthquake:us123"}, "TOR": {"earthquake:us456"}}) {
		t.Fatalf("saved GeoIP policy = %+v", geoip)
	}
	if _, err := os.Stat(filepath.Join(dir, "server.yml")); err != nil {
		t.Fatalf("server.yml was not written: %v", err)
	}
	if value, exists, err := config.ReadSetting("geoip.deny_countries"); err != nil || !exists || !reflect.DeepEqual(value, []interface{}{"CN", "RU"}) {
		t.Fatalf("persisted deny countries = %#v (exists=%t, err=%v)", value, exists, err)
	}
}

func TestAdminGeoIPHandlerRejectsMalformedAndInvalidSettings(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	setGeoIPTestConfig(t, &config.AppConfig{})
	for _, body := range []string{
		"{invalid",
		`{"deny_countries":["USA"]}`,
		`{"unknown_behavior":"ignore"}`,
		`{"content_restrictions":{"US":["https://example.com"]}}`,
		`{"content_restrictions":{"US":["article:post-2"]}}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/network/geoip", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		(&AdminGeoIPHandler{}).UpdateGeoIPSettings(response, request)
		if response.Code != http.StatusBadRequest {
			t.Errorf("body %q: status = %d, want %d", body, response.Code, http.StatusBadRequest)
		}
		for _, untrustedValue := range []string{"USA", "example.com", "article:post-2"} {
			if strings.Contains(response.Body.String(), untrustedValue) {
				t.Errorf("response for %q echoed untrusted value %q: %s", body, untrustedValue, response.Body.String())
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "server.yml")); !os.IsNotExist(err) {
		t.Fatalf("invalid request created server.yml: %v", err)
	}
}

func TestAdminGeoIPHandlerReportsAreaWriteFailure(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	if err := os.Mkdir(filepath.Join(dir, "server.yml"), 0700); err != nil {
		t.Fatal(err)
	}
	setGeoIPTestConfig(t, &config.AppConfig{})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/network/geoip", strings.NewReader(`{"deny_countries":["US"]}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	(&AdminGeoIPHandler{}).UpdateGeoIPSettings(response, request)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusInternalServerError)
	}
}

func TestParseCountryCodes(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
		bad   bool
	}{
		{name: "empty", input: "", want: []string{}},
		{name: "split and normalize", input: "us, ca\nUS", want: []string{"US", "CA"}},
		{name: "reject invalid code", input: "USA", bad: true},
		{name: "reject punctuation", input: "U!", bad: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseCountryCodes(tt.input)
			if (err != nil) != tt.bad {
				t.Fatalf("parseCountryCodes() error = %v, want error %v", err, tt.bad)
			}
			if err == nil && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseCountryCodes() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestParseGeoIPPresetLinesValidatesNamesAndCodes(t *testing.T) {
	presets, err := parseGeoIPPresetLines("north_america: US,CA\nregional-1: gb\n")
	if err != nil {
		t.Fatalf("parseGeoIPPresetLines() error = %v", err)
	}
	if !reflect.DeepEqual(presets, map[string][]string{"north_america": {"US", "CA"}, "regional-1": {"GB"}}) {
		t.Fatalf("parsed presets = %v", presets)
	}
	for _, input := range []string{
		"bad name: US",
		"Bad: US",
		"missing delimiter",
		"duplicate: US\nduplicate: CA",
		"invalid_code: USA",
	} {
		if _, err := parseGeoIPPresetLines(input); err == nil {
			t.Errorf("parseGeoIPPresetLines(%q) unexpectedly succeeded", input)
		}
	}
}

func TestAdminGeoIPFormUsesDocumentedPresetFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.UnknownBehavior = "block"
	cfg.Server.GeoIP.Presets = map[string][]string{"old": {"US"}}
	setGeoIPTestConfig(t, cfg)
	body := "deny_countries=CN&allow_countries=US&unknown_behavior=block&tor_behavior=allow&presets=old%3A+US%0Awest_coast%3A+US%2CCA&preset_name=north_america&preset_source=allow"
	request := httptest.NewRequest(http.MethodPost, "/server/administration/network/geoip", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	(&AdminGeoIPHandler{}).UpdateGeoIPSettings(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("form response status = %d, want 303; body = %s", response.Code, response.Body.String())
	}
	got := config.GetGlobalConfig().Server.GeoIP
	want := map[string][]string{"old": {"US"}, "west_coast": {"US", "CA"}, "north_america": {"US"}}
	if !reflect.DeepEqual(got.Presets, want) {
		t.Fatalf("saved presets = %v, want %v", got.Presets, want)
	}
	if got.UnknownBehavior != "block" {
		t.Fatalf("form save reset omitted policy: unknown_behavior = %q", got.UnknownBehavior)
	}
}

func TestAdminGeoIPFormRejectsInvalidPresetNameWithoutSaving(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.Presets = map[string][]string{"old": {"US"}}
	setGeoIPTestConfig(t, cfg)
	request := httptest.NewRequest(http.MethodPost, "/server/administration/network/geoip", strings.NewReader("deny_countries=&allow_countries=&preset_name=Bad+Name&preset_source=deny"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	(&AdminGeoIPHandler{}).UpdateGeoIPSettings(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("form response status = %d, want 303", response.Code)
	}
	if got := config.GetGlobalConfig().Server.GeoIP.Presets; !reflect.DeepEqual(got, map[string][]string{"old": {"US"}}) {
		t.Fatalf("invalid preset name changed saved presets: %v", got)
	}
}
