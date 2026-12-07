package admin

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/webappsgo/wthr/src/util"
)

// ErrInvalidWeatherSettings identifies rejected weather configuration values.
var ErrInvalidWeatherSettings = errors.New("invalid weather settings")

// WeatherSettings contains the project-specific weather admin settings.
type WeatherSettings struct {
	OpenMeteoEnabled        bool   `json:"openmeteo_enabled"`
	OpenMeteoBaseURL        string `json:"openmeteo_base_url"`
	OpenMeteoTimeout        int    `json:"openmeteo_timeout"`
	OpenMeteoRetryAttempts  int    `json:"openmeteo_retry_attempts"`
	USGSEarthquakeEnabled   bool   `json:"usgs_earthquake_enabled"`
	NHCHurricaneEnabled     bool   `json:"nhc_hurricane_enabled"`
	CacheEnabled            bool   `json:"cache_enabled"`
	CacheTTL                int    `json:"cache_ttl"`
	CacheMaxSize            int    `json:"cache_max_size"`
	ForecastEnabled         bool   `json:"forecast_enabled"`
	CurrentWeatherEnabled   bool   `json:"current_weather_enabled"`
	HistoricalDataEnabled   bool   `json:"historical_data_enabled"`
	AlertsEnabled           bool   `json:"alerts_enabled"`
	AlertsCheckInterval     int    `json:"alerts_check_interval"`
	AlertsSeverityThreshold string `json:"alerts_severity_threshold"`
	APIRateLimit            int    `json:"api_rate_limit"`
	APIMaxForecastDays      int    `json:"api_max_forecast_days"`
	APIMaxHistoricalDays    int    `json:"api_max_historical_days"`
}

var weatherSettingPaths = map[string]string{
	"openmeteo_enabled":         "weather.sources.openmeteo.enabled",
	"openmeteo_base_url":        "weather.sources.openmeteo.base_url",
	"openmeteo_timeout":         "weather.sources.openmeteo.timeout",
	"openmeteo_retry_attempts":  "weather.sources.openmeteo.retry_attempts",
	"usgs_earthquake_enabled":   "weather.sources.usgs_earthquake.enabled",
	"nhc_hurricane_enabled":     "weather.sources.nhc_hurricane.enabled",
	"cache_enabled":             "weather.cache.enabled",
	"cache_ttl":                 "weather.cache.ttl",
	"cache_max_size":            "weather.cache.max_size",
	"forecast_enabled":          "weather.features.forecast",
	"current_weather_enabled":   "weather.features.current_weather",
	"historical_data_enabled":   "weather.features.historical_data",
	"alerts_enabled":            "weather.alerts.enabled",
	"alerts_check_interval":     "weather.alerts.check_interval",
	"alerts_severity_threshold": "weather.alerts.severity_threshold",
	"api_rate_limit":            "weather.api.rate_limit",
	"api_max_forecast_days":     "weather.api.max_forecast_days",
	"api_max_historical_days":   "weather.api.max_historical_days",
}

// DefaultWeatherSettings returns the values shown before weather settings are saved.
func DefaultWeatherSettings() WeatherSettings {
	return WeatherSettings{
		OpenMeteoEnabled:        true,
		OpenMeteoBaseURL:        "https://api.open-meteo.com",
		OpenMeteoTimeout:        30,
		OpenMeteoRetryAttempts:  3,
		CacheEnabled:            true,
		CacheTTL:                900,
		CacheMaxSize:            100,
		ForecastEnabled:         true,
		CurrentWeatherEnabled:   true,
		AlertsCheckInterval:     15,
		AlertsSeverityThreshold: "moderate",
		APIRateLimit:            60,
		APIMaxForecastDays:      16,
		APIMaxHistoricalDays:    365,
	}
}

// LoadWeatherSettings reads project-specific weather settings from the server YAML file.
func LoadWeatherSettings(path string) WeatherSettings {
	settings := DefaultWeatherSettings()
	data, err := os.ReadFile(path)
	if err != nil {
		return settings
	}
	var values map[string]interface{}
	if err := yaml.Unmarshal(data, &values); err != nil || values == nil {
		return settings
	}
	for name, dottedPath := range weatherSettingPaths {
		value, ok := nestedWeatherValue(values, dottedPath)
		if !ok {
			continue
		}
		settings.set(name, value)
	}
	return settings
}

// WeatherSettingsFromForm parses and validates the weather settings form fields.
func WeatherSettingsFromForm(values url.Values) (WeatherSettings, error) {
	settings := DefaultWeatherSettings()
	settings.OpenMeteoEnabled = values.Get("openmeteo_enabled") == "true"
	settings.OpenMeteoBaseURL = values.Get("openmeteo_base_url")
	settings.USGSEarthquakeEnabled = values.Get("usgs_earthquake_enabled") == "true"
	settings.NHCHurricaneEnabled = values.Get("nhc_hurricane_enabled") == "true"
	settings.CacheEnabled = values.Get("cache_enabled") == "true"
	settings.ForecastEnabled = values.Get("forecast_enabled") == "true"
	settings.CurrentWeatherEnabled = values.Get("current_weather_enabled") == "true"
	settings.HistoricalDataEnabled = values.Get("historical_data_enabled") == "true"
	settings.AlertsEnabled = values.Get("alerts_enabled") == "true"
	settings.AlertsSeverityThreshold = values.Get("alerts_severity_threshold")
	for name, target := range map[string]*int{
		"openmeteo_timeout":        &settings.OpenMeteoTimeout,
		"openmeteo_retry_attempts": &settings.OpenMeteoRetryAttempts,
		"cache_ttl":                &settings.CacheTTL,
		"cache_max_size":           &settings.CacheMaxSize,
		"alerts_check_interval":    &settings.AlertsCheckInterval,
		"api_rate_limit":           &settings.APIRateLimit,
		"api_max_forecast_days":    &settings.APIMaxForecastDays,
		"api_max_historical_days":  &settings.APIMaxHistoricalDays,
	} {
		parsed, err := strconv.Atoi(values.Get(name))
		if err != nil || parsed < 0 {
			return WeatherSettings{}, fmt.Errorf("%w: %s must be a non-negative integer", ErrInvalidWeatherSettings, name)
		}
		*target = parsed
	}
	if err := settings.Validate(); err != nil {
		return WeatherSettings{}, err
	}
	return settings, nil
}

// Validate checks the weather settings before they are persisted.
func (settings WeatherSettings) Validate() error {
	for name, value := range map[string]int{
		"openmeteo_timeout":        settings.OpenMeteoTimeout,
		"openmeteo_retry_attempts": settings.OpenMeteoRetryAttempts,
		"cache_ttl":                settings.CacheTTL,
		"cache_max_size":           settings.CacheMaxSize,
		"alerts_check_interval":    settings.AlertsCheckInterval,
		"api_rate_limit":           settings.APIRateLimit,
		"api_max_forecast_days":    settings.APIMaxForecastDays,
		"api_max_historical_days":  settings.APIMaxHistoricalDays,
	} {
		if value < 0 {
			return fmt.Errorf("%w: %s must be a non-negative integer", ErrInvalidWeatherSettings, name)
		}
	}
	switch settings.AlertsSeverityThreshold {
	case "minor", "moderate", "severe", "extreme":
		return nil
	default:
		return fmt.Errorf("%w: alerts_severity_threshold is invalid", ErrInvalidWeatherSettings)
	}
}

// SaveWeatherSettings validates and persists weather settings to the server YAML file.
func SaveWeatherSettings(path string, settings WeatherSettings) error {
	if err := settings.Validate(); err != nil {
		return err
	}
	if err := util.UpdateYAMLConfig(path, settings.ConfigUpdates()); err != nil {
		return fmt.Errorf("save weather settings: %w", err)
	}
	return nil
}

// ConfigUpdates maps settings to their YAML paths.
func (settings WeatherSettings) ConfigUpdates() map[string]interface{} {
	return map[string]interface{}{
		weatherSettingPaths["openmeteo_enabled"]:         settings.OpenMeteoEnabled,
		weatherSettingPaths["openmeteo_base_url"]:        settings.OpenMeteoBaseURL,
		weatherSettingPaths["openmeteo_timeout"]:         settings.OpenMeteoTimeout,
		weatherSettingPaths["openmeteo_retry_attempts"]:  settings.OpenMeteoRetryAttempts,
		weatherSettingPaths["usgs_earthquake_enabled"]:   settings.USGSEarthquakeEnabled,
		weatherSettingPaths["nhc_hurricane_enabled"]:     settings.NHCHurricaneEnabled,
		weatherSettingPaths["cache_enabled"]:             settings.CacheEnabled,
		weatherSettingPaths["cache_ttl"]:                 settings.CacheTTL,
		weatherSettingPaths["cache_max_size"]:            settings.CacheMaxSize,
		weatherSettingPaths["forecast_enabled"]:          settings.ForecastEnabled,
		weatherSettingPaths["current_weather_enabled"]:   settings.CurrentWeatherEnabled,
		weatherSettingPaths["historical_data_enabled"]:   settings.HistoricalDataEnabled,
		weatherSettingPaths["alerts_enabled"]:            settings.AlertsEnabled,
		weatherSettingPaths["alerts_check_interval"]:     settings.AlertsCheckInterval,
		weatherSettingPaths["alerts_severity_threshold"]: settings.AlertsSeverityThreshold,
		weatherSettingPaths["api_rate_limit"]:            settings.APIRateLimit,
		weatherSettingPaths["api_max_forecast_days"]:     settings.APIMaxForecastDays,
		weatherSettingPaths["api_max_historical_days"]:   settings.APIMaxHistoricalDays,
	}
}

// TemplateData converts settings to the keys expected by the admin weather template.
func (settings WeatherSettings) TemplateData() map[string]interface{} {
	return map[string]interface{}{
		"openmeteo_enabled":         settings.OpenMeteoEnabled,
		"openmeteo_base_url":        settings.OpenMeteoBaseURL,
		"openmeteo_timeout":         settings.OpenMeteoTimeout,
		"openmeteo_retry_attempts":  settings.OpenMeteoRetryAttempts,
		"usgs_earthquake_enabled":   settings.USGSEarthquakeEnabled,
		"nhc_hurricane_enabled":     settings.NHCHurricaneEnabled,
		"cache_enabled":             settings.CacheEnabled,
		"cache_ttl":                 settings.CacheTTL,
		"cache_max_size":            settings.CacheMaxSize,
		"forecast_enabled":          settings.ForecastEnabled,
		"current_weather_enabled":   settings.CurrentWeatherEnabled,
		"historical_data_enabled":   settings.HistoricalDataEnabled,
		"alerts_enabled":            settings.AlertsEnabled,
		"alerts_check_interval":     settings.AlertsCheckInterval,
		"alerts_severity_threshold": settings.AlertsSeverityThreshold,
		"api_rate_limit":            settings.APIRateLimit,
		"api_max_forecast_days":     settings.APIMaxForecastDays,
		"api_max_historical_days":   settings.APIMaxHistoricalDays,
	}
}

func (settings *WeatherSettings) set(name string, value interface{}) {
	switch name {
	case "openmeteo_enabled":
		setWeatherBool(value, &settings.OpenMeteoEnabled)
	case "openmeteo_base_url":
		setWeatherString(value, &settings.OpenMeteoBaseURL)
	case "openmeteo_timeout":
		setWeatherInt(value, &settings.OpenMeteoTimeout)
	case "openmeteo_retry_attempts":
		setWeatherInt(value, &settings.OpenMeteoRetryAttempts)
	case "usgs_earthquake_enabled":
		setWeatherBool(value, &settings.USGSEarthquakeEnabled)
	case "nhc_hurricane_enabled":
		setWeatherBool(value, &settings.NHCHurricaneEnabled)
	case "cache_enabled":
		setWeatherBool(value, &settings.CacheEnabled)
	case "cache_ttl":
		setWeatherInt(value, &settings.CacheTTL)
	case "cache_max_size":
		setWeatherInt(value, &settings.CacheMaxSize)
	case "forecast_enabled":
		setWeatherBool(value, &settings.ForecastEnabled)
	case "current_weather_enabled":
		setWeatherBool(value, &settings.CurrentWeatherEnabled)
	case "historical_data_enabled":
		setWeatherBool(value, &settings.HistoricalDataEnabled)
	case "alerts_enabled":
		setWeatherBool(value, &settings.AlertsEnabled)
	case "alerts_check_interval":
		setWeatherInt(value, &settings.AlertsCheckInterval)
	case "alerts_severity_threshold":
		setWeatherString(value, &settings.AlertsSeverityThreshold)
	case "api_rate_limit":
		setWeatherInt(value, &settings.APIRateLimit)
	case "api_max_forecast_days":
		setWeatherInt(value, &settings.APIMaxForecastDays)
	case "api_max_historical_days":
		setWeatherInt(value, &settings.APIMaxHistoricalDays)
	}
}

func setWeatherBool(value interface{}, target *bool) {
	if parsed, ok := value.(bool); ok {
		*target = parsed
	}
}

func setWeatherString(value interface{}, target *string) {
	if parsed, ok := value.(string); ok {
		*target = parsed
	}
}

func setWeatherInt(value interface{}, target *int) {
	if parsed, ok := weatherInt(value); ok {
		*target = parsed
	}
}

func nestedWeatherValue(root map[string]interface{}, path string) (interface{}, bool) {
	var current interface{} = root
	for _, part := range strings.Split(path, ".") {
		values, ok := current.(map[string]interface{})
		if !ok {
			return nil, false
		}
		var exists bool
		current, exists = values[part]
		if !exists {
			return nil, false
		}
	}
	return current, true
}

func weatherInt(value interface{}) (int, bool) {
	switch parsed := value.(type) {
	case int:
		return parsed, true
	case int64:
		return int(parsed), true
	case uint64:
		return int(parsed), uint64(int(parsed)) == parsed
	case float64:
		return int(parsed), parsed == float64(int(parsed))
	default:
		return 0, false
	}
}
