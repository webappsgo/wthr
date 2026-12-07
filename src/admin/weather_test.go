package admin

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadWeatherSettingsUsesDefaultsAndStoredValues(t *testing.T) {
	settings := LoadWeatherSettings(filepath.Join(t.TempDir(), "missing.yml"))
	if settings.OpenMeteoBaseURL != "https://api.open-meteo.com" || settings.APIMaxForecastDays != 16 {
		t.Fatalf("unexpected defaults: %+v", settings)
	}

	path := filepath.Join(t.TempDir(), "server.yml")
	data := []byte("weather:\n  sources:\n    openmeteo:\n      enabled: false\n      timeout: 45\n  alerts:\n    severity_threshold: severe\n")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	settings = LoadWeatherSettings(path)
	if settings.OpenMeteoEnabled || settings.OpenMeteoTimeout != 45 || settings.AlertsSeverityThreshold != "severe" {
		t.Fatalf("stored values were not applied: %+v", settings)
	}
}

func TestWeatherSettingsFromFormValidatesValues(t *testing.T) {
	values := url.Values{
		"openmeteo_enabled":         {"true"},
		"openmeteo_base_url":        {"https://api.open-meteo.com"},
		"openmeteo_timeout":         {"30"},
		"openmeteo_retry_attempts":  {"3"},
		"cache_ttl":                 {"900"},
		"cache_max_size":            {"100"},
		"alerts_check_interval":     {"15"},
		"api_rate_limit":            {"60"},
		"api_max_forecast_days":     {"16"},
		"api_max_historical_days":   {"365"},
		"alerts_severity_threshold": {"moderate"},
	}
	settings, err := WeatherSettingsFromForm(values)
	if err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if !settings.OpenMeteoEnabled || settings.APIMaxHistoricalDays != 365 {
		t.Fatalf("form settings were not parsed: %+v", settings)
	}

	values.Set("cache_ttl", "-1")
	if _, err := WeatherSettingsFromForm(values); !errors.Is(err, ErrInvalidWeatherSettings) {
		t.Fatalf("negative setting error = %v, want ErrInvalidWeatherSettings", err)
	}
	values.Set("cache_ttl", "900")
	values.Set("alerts_severity_threshold", "urgent")
	if _, err := WeatherSettingsFromForm(values); !errors.Is(err, ErrInvalidWeatherSettings) {
		t.Fatalf("severity error = %v, want ErrInvalidWeatherSettings", err)
	}
}

func TestSaveWeatherSettingsPersistsMappedValues(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("weather: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := WeatherSettings{
		OpenMeteoEnabled: true, OpenMeteoBaseURL: "https://api.open-meteo.com",
		OpenMeteoTimeout: 20, OpenMeteoRetryAttempts: 2, USGSEarthquakeEnabled: true,
		NHCHurricaneEnabled: true, CacheEnabled: true, CacheTTL: 600, CacheMaxSize: 50,
		ForecastEnabled: true, CurrentWeatherEnabled: true, HistoricalDataEnabled: true,
		AlertsEnabled: true, AlertsCheckInterval: 10, AlertsSeverityThreshold: "severe",
		APIRateLimit: 30, APIMaxForecastDays: 10, APIMaxHistoricalDays: 90,
	}
	if err := SaveWeatherSettings(path, settings); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded := LoadWeatherSettings(path)
	if loaded != settings {
		t.Fatalf("loaded settings = %+v, want %+v; YAML = %s", loaded, settings, data)
	}
}

func TestSaveWeatherSettingsRejectsInvalidBeforeWriting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.yml")
	before := []byte("weather: {}\n")
	if err := os.WriteFile(path, before, 0600); err != nil {
		t.Fatal(err)
	}
	settings := DefaultWeatherSettings()
	settings.CacheTTL = -1
	if err := SaveWeatherSettings(path, settings); !errors.Is(err, ErrInvalidWeatherSettings) {
		t.Fatalf("error = %v, want ErrInvalidWeatherSettings", err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(before) {
		t.Fatalf("invalid update modified config: before %q, after %q", before, after)
	}
}
