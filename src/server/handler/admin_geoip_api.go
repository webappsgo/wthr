package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"github.com/oschwald/maxminddb-golang"
	"github.com/webappsgo/wthr/src/config"
)

var geoIPPresetNamePattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

// GetGeoIPSettingsAPI returns the current GeoIP policy and database status.
func (h *AdminGeoIPHandler) GetGeoIPSettingsAPI(w http.ResponseWriter, r *http.Request) {
	defaults := config.DefaultGeoIPConfig()
	geoip := defaults
	if current := config.GetGlobalConfig(); current != nil {
		geoip = current.Server.GeoIP
	}
	if geoip.UnknownBehavior == "" {
		geoip.UnknownBehavior = defaults.UnknownBehavior
	}
	if geoip.TorBehavior == "" {
		geoip.TorBehavior = defaults.TorBehavior
	}
	if geoip.DenyCountries == nil {
		geoip.DenyCountries = []string{}
	}
	if geoip.AllowCountries == nil {
		geoip.AllowCountries = []string{}
	}
	if geoip.ContentRestrictions == nil {
		geoip.ContentRestrictions = map[string][]string{}
	}
	if geoip.Presets == nil {
		geoip.Presets = map[string][]string{}
	}
	RespondSuccess(w, r, "", map[string]interface{}{
		"deny_countries":       geoip.DenyCountries,
		"allow_countries":      geoip.AllowCountries,
		"unknown_behavior":     geoip.UnknownBehavior,
		"tor_behavior":         geoip.TorBehavior,
		"content_restrictions": geoip.ContentRestrictions,
		"presets":              geoip.Presets,
		"databases":            geoIPDatabaseStates(h.DataDir),
	})
}

type geoIPDatabaseState struct {
	File         string `json:"file"`
	DatabaseType string `json:"database_type"`
	BuildEpoch   uint64 `json:"build_epoch"`
	Size         int64  `json:"size"`
}

func geoIPDatabaseStates(dataDir string) []geoIPDatabaseState {
	files := []string{
		"origin-asn.mmdb",
		"user-country.mmdb",
		"dbip-city-ipv4.mmdb",
		"dbip-city-ipv6.mmdb",
	}
	states := make([]geoIPDatabaseState, 0, len(files))
	for _, name := range files {
		state := geoIPDatabaseState{File: name}
		if dataDir != "" {
			path := filepath.Join(dataDir, "security", "geoip", name)
			info, err := os.Lstat(path)
			if err == nil && info.Mode().IsRegular() {
				state.Size = info.Size()
				reader, openErr := maxminddb.Open(path)
				if openErr == nil {
					state.DatabaseType = reader.Metadata.DatabaseType
					state.BuildEpoch = uint64(reader.Metadata.BuildEpoch)
					_ = reader.Close()
				}
			}
		}
		states = append(states, state)
	}
	return states
}

type geoIPPolicyPatch struct {
	DenyCountries       *[]string            `json:"deny_countries"`
	AllowCountries      *[]string            `json:"allow_countries"`
	UnknownBehavior     *string              `json:"unknown_behavior"`
	TorBehavior         *string              `json:"tor_behavior"`
	ContentRestrictions *map[string][]string `json:"content_restrictions"`
	Presets             *map[string][]string `json:"presets"`
}

// PatchGeoIPSettingsAPI applies only the documented GeoIP policy fields.
func (h *AdminGeoIPHandler) PatchGeoIPSettingsAPI(w http.ResponseWriter, r *http.Request) {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	var patch geoIPPolicyPatch
	if err := decoder.Decode(&patch); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "Invalid GeoIP policy body")
		return
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "GeoIP policy body must contain one JSON object")
		return
	}

	current := config.DefaultGeoIPConfig()
	if app := config.GetGlobalConfig(); app != nil {
		current = app.Server.GeoIP
	}
	if err := applyGeoIPPolicyPatch(&current, patch); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, err.Error())
		return
	}
	if err := config.SaveGeoIPArea(current); err != nil {
		InternalError(w, r, "Could not save GeoIP policy")
		return
	}
	if app := config.GetGlobalConfig(); app != nil {
		app.Server.GeoIP = current
		config.SetGlobalConfig(app)
	}
	RespondSuccess(w, r, "GeoIP policy updated", map[string]interface{}{
		"deny_countries":       current.DenyCountries,
		"allow_countries":      current.AllowCountries,
		"unknown_behavior":     current.UnknownBehavior,
		"tor_behavior":         current.TorBehavior,
		"content_restrictions": current.ContentRestrictions,
		"presets":              current.Presets,
	})
}

func applyGeoIPPolicyPatch(current *config.GeoIPConfig, patch geoIPPolicyPatch) error {
	if patch.DenyCountries != nil {
		if err := validateGeoIPCountryList(*patch.DenyCountries, "deny_countries"); err != nil {
			return err
		}
		current.DenyCountries = append([]string{}, (*patch.DenyCountries)...)
	}
	if patch.AllowCountries != nil {
		if err := validateGeoIPCountryList(*patch.AllowCountries, "allow_countries"); err != nil {
			return err
		}
		current.AllowCountries = append([]string{}, (*patch.AllowCountries)...)
	}
	if patch.UnknownBehavior != nil {
		if *patch.UnknownBehavior != "allow" && *patch.UnknownBehavior != "block" {
			return errors.New("unknown_behavior must be allow or block")
		}
		current.UnknownBehavior = *patch.UnknownBehavior
	}
	if patch.TorBehavior != nil {
		if *patch.TorBehavior != "allow" && *patch.TorBehavior != "block" {
			return errors.New("tor_behavior must be allow or block")
		}
		current.TorBehavior = *patch.TorBehavior
	}
	if patch.ContentRestrictions != nil {
		normalized, err := normalizeGeoIPContentRestrictions(*patch.ContentRestrictions)
		if err != nil {
			return err
		}
		current.ContentRestrictions = normalized
	}
	if patch.Presets != nil {
		if err := validateGeoIPPresetMap(*patch.Presets); err != nil {
			return err
		}
		current.Presets = cloneGeoIPPresetMap(*patch.Presets)
	}
	return nil
}

func validateGeoIPCountryList(codes []string, field string) error {
	seen := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		if !countryCodePattern.MatchString(code) {
			return errors.New(field + " entries must be uppercase ISO 3166-1 alpha-2 codes")
		}
		if _, exists := seen[code]; exists {
			return errors.New(field + " must not contain duplicate codes")
		}
		seen[code] = struct{}{}
	}
	return nil
}

func validateGeoIPPresetMap(presets map[string][]string) error {
	for name, codes := range presets {
		if err := validateGeoIPPresetName(name); err != nil {
			return err
		}
		if len(codes) > 250 {
			return errors.New("each preset may contain at most 250 country codes")
		}
		if err := validateGeoIPCountryList(codes, "presets."+name); err != nil {
			return err
		}
	}
	return nil
}

func validateGeoIPPresetName(name string) error {
	if !geoIPPresetNamePattern.MatchString(name) {
		return errors.New("preset names must match [a-z0-9_-]{1,64}")
	}
	return nil
}

func cloneGeoIPPresetMap(presets map[string][]string) map[string][]string {
	clone := make(map[string][]string, len(presets))
	for name, codes := range presets {
		clone[name] = append([]string{}, codes...)
	}
	return clone
}

// TriggerGeoIPUpdateAPI schedules an immediate refresh of the GeoIP databases.
func (h *AdminGeoIPHandler) TriggerGeoIPUpdateAPI(w http.ResponseWriter, r *http.Request) {
	if h.Scheduler == nil {
		InternalError(w, r, "GeoIP scheduler is unavailable")
		return
	}
	if h.Scheduler.GetTask("geoip_update") == nil {
		InternalError(w, r, "GeoIP update task is unavailable")
		return
	}
	if err := h.Scheduler.TriggerTask("geoip_update"); err != nil {
		InternalError(w, r, "Could not start the GeoIP update")
		return
	}
	writeJSON(w, http.StatusAccepted, APIResponse{OK: true, Data: map[string]interface{}{"started": true}})
}

// TriggerGeoIPUpdateForm starts a GeoIP refresh from the no-JavaScript admin page.
func (h *AdminGeoIPHandler) TriggerGeoIPUpdateForm(w http.ResponseWriter, r *http.Request) {
	if h.Scheduler == nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.geoip_update_started", "flash.settings_save_failed", errors.New("GeoIP scheduler is unavailable"))
		return
	}
	if h.Scheduler.GetTask("geoip_update") == nil {
		redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.geoip_update_started", "flash.settings_save_failed", errors.New("GeoIP update task is unavailable"))
		return
	}
	err := h.Scheduler.TriggerTask("geoip_update")
	redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.geoip_update_started", "flash.settings_save_failed", err)
}
