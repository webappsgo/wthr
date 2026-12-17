package config

import "fmt"

// SaveGeoIPArea persists GeoIP controls at their documented geoip.* keys.
func SaveGeoIPArea(geoip GeoIPConfig) error {
	values := map[string]any{
		"geoip.deny_countries":       geoip.DenyCountries,
		"geoip.allow_countries":      geoip.AllowCountries,
		"geoip.unknown_behavior":     geoip.UnknownBehavior,
		"geoip.tor_behavior":         geoip.TorBehavior,
		"geoip.content_restrictions": geoip.ContentRestrictions,
		"geoip.presets":              geoip.Presets,
	}
	for key, value := range values {
		if err := WriteSetting(key, value); err != nil {
			return fmt.Errorf("save %s: %w", key, err)
		}
	}
	return nil
}
