package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/middleware"
)

var countryCodePattern = regexp.MustCompile(`^[A-Z]{2}$`)
var contentResourceTypePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// AdminGeoIPHandler handles GeoIP settings.
type AdminGeoIPHandler struct {
	DataDir   string
	Scheduler *scheduler.Scheduler
}

// ShowGeoIPSettings displays the configured country policy and saved presets.
func (h *AdminGeoIPHandler) ShowGeoIPSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	geoip := config.GeoIPConfig{}
	if cfg != nil {
		geoip = cfg.Server.GeoIP
	}
	if geoip.UnknownBehavior == "" {
		geoip.UnknownBehavior = "allow"
	}
	if geoip.TorBehavior == "" {
		geoip.TorBehavior = "allow"
	}
	if geoip.ContentRestrictions == nil {
		geoip.ContentRestrictions = map[string][]string{}
	}
	selectedPreset := r.URL.Query().Get("preset")
	selectedMode := r.URL.Query().Get("mode")
	if selectedMode != "allow" {
		selectedMode = "deny"
	}
	if selectedPreset != "" {
		if countries, ok := geoip.Presets[selectedPreset]; ok {
			if selectedMode == "allow" {
				geoip.AllowCountries = countries
			} else {
				geoip.DenyCountries = countries
			}
		}
	}
	presetNames := make([]string, 0, len(geoip.Presets))
	for name := range geoip.Presets {
		presetNames = append(presetNames, name)
	}
	sort.Strings(presetNames)
	presetLines := make([]string, 0, len(presetNames))
	for _, name := range presetNames {
		presetLines = append(presetLines, name+": "+strings.Join(geoip.Presets[name], ","))
	}
	updateSchedule := ""
	if h.Scheduler != nil {
		for _, task := range h.Scheduler.GetTaskStatus() {
			if task["name"] == "geoip_update" {
				updateSchedule, _ = task["schedule"].(string)
				break
			}
		}
	}
	lastUpdate, databaseSize, databasesPresent := geoIPDatabaseStatus(h.DataDir)
	contentRestrictions, _ := json.MarshalIndent(geoip.ContentRestrictions, "", "  ")
	if len(contentRestrictions) == 0 {
		contentRestrictions = []byte("{}")
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_geoip.tmpl", AdminTemplateData(r, map[string]interface{}{
		"Title":                 Translate(r, "admin.geoip.geoip_settings"),
		"DenyCountries":         strings.Join(geoip.DenyCountries, ", "),
		"AllowCountries":        strings.Join(geoip.AllowCountries, ", "),
		"UnknownBehavior":       geoip.UnknownBehavior,
		"TorBehavior":           geoip.TorBehavior,
		"ContentRestrictions":   string(contentRestrictions),
		"Presets":               geoip.Presets,
		"PresetsText":           strings.Join(presetLines, "\n"),
		"PresetNames":           presetNames,
		"SelectedPreset":        selectedPreset,
		"SelectedMode":          selectedMode,
		"GeoIPUpdateSchedule":   updateSchedule,
		"GeoIPLastUpdate":       lastUpdate,
		"GeoIPDatabaseSize":     databaseSize,
		"GeoIPDatabasesPresent": databasesPresent,
		"flash":                 TakeFlash(w, r),
	}))
}

func geoIPDatabaseStatus(dataDir string) (string, int64, int) {
	if dataDir == "" {
		return "", 0, 0
	}
	files := []string{"dbip-city-ipv4.mmdb", "dbip-city-ipv6.mmdb", "user-country.mmdb", "origin-asn.mmdb"}
	var lastUpdate string
	var oldest time.Time
	var totalSize int64
	present := 0
	for _, name := range files {
		info, err := os.Lstat(filepath.Join(dataDir, "security", "geoip", name))
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		present++
		totalSize += info.Size()
		markerID := map[string]string{
			"dbip-city-ipv4.mmdb": "city_ipv4",
			"dbip-city-ipv6.mmdb": "city_ipv6",
			"user-country.mmdb":   "country",
			"origin-asn.mmdb":     "asn",
		}[name]
		marker, err := os.ReadFile(filepath.Join(dataDir, "security", "geoip", markerID+".last_updated"))
		if err != nil {
			continue
		}
		modified, err := time.Parse(time.RFC3339, strings.TrimSpace(string(marker)))
		if err != nil {
			continue
		}
		if oldest.IsZero() || modified.Before(oldest) {
			oldest = modified
		}
	}
	if !oldest.IsZero() {
		lastUpdate = oldest.Local().Format("2006-01-02 15:04:05 MST")
	}
	return lastUpdate, totalSize, present
}

// UpdateGeoIPSettings accepts a server-rendered form or the admin JSON API.
func (h *AdminGeoIPHandler) UpdateGeoIPSettings(w http.ResponseWriter, r *http.Request) {
	var deny, allow, presetName, presetSource, presetLines string
	var unknownBehavior, torBehavior, contentRestrictionsJSON string
	var contentRestrictions map[string][]string
	var presets map[string][]string
	var presetsProvided bool
	var err error
	var removePreset bool
	var saveFailed bool
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var request struct {
			Deny                []string            `json:"deny_countries"`
			Allow               []string            `json:"allow_countries"`
			UnknownBehavior     string              `json:"unknown_behavior"`
			TorBehavior         string              `json:"tor_behavior"`
			ContentRestrictions map[string][]string `json:"content_restrictions"`
			Preset              string              `json:"preset_name"`
			PresetSource        string              `json:"preset_source"`
			Presets             map[string][]string `json:"presets"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			BadRequest(w, r, "Invalid GeoIP settings request data.")
			return
		}
		deny = strings.Join(request.Deny, ",")
		allow = strings.Join(request.Allow, ",")
		unknownBehavior, torBehavior = request.UnknownBehavior, request.TorBehavior
		contentRestrictions = request.ContentRestrictions
		presetName, presetSource = request.Preset, request.PresetSource
		presets, presetsProvided = request.Presets, request.Presets != nil
	} else {
		if err := r.ParseForm(); err != nil {
			redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		deny, allow = r.PostForm.Get("deny_countries"), r.PostForm.Get("allow_countries")
		unknownBehavior, torBehavior = r.PostForm.Get("unknown_behavior"), r.PostForm.Get("tor_behavior")
		contentRestrictionsJSON = r.PostForm.Get("content_restrictions")
		if contentRestrictionsJSON != "" {
			if err := json.Unmarshal([]byte(contentRestrictionsJSON), &contentRestrictions); err != nil {
				BadRequest(w, r, "Content restrictions must be a JSON object of rule keys to content ID lists")
				return
			}
		}
		presetName, presetSource = r.PostForm.Get("preset_name"), r.PostForm.Get("preset_source")
		presetLines, presetsProvided = r.PostForm.Get("presets"), r.PostForm.Has("presets")
		if presetsProvided {
			presets, err = parseGeoIPPresetLines(presetLines)
			if err != nil {
				redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.settings_saved", "flash.settings_save_failed", err)
				return
			}
		}
		removePreset = r.PostForm.Get("remove_preset") == "1"
	}
	denyCountries, err := parseCountryCodes(deny)
	if err == nil {
		var allowCountries []string
		allowCountries, err = parseCountryCodes(allow)
		if err == nil {
			geoip := config.DefaultGeoIPConfig()
			geoip.DenyCountries = denyCountries
			geoip.AllowCountries = allowCountries
			geoip.UnknownBehavior = strings.ToLower(strings.TrimSpace(unknownBehavior))
			geoip.TorBehavior = strings.ToLower(strings.TrimSpace(torBehavior))
			if geoip.UnknownBehavior == "" {
				geoip.UnknownBehavior = "allow"
			}
			if geoip.TorBehavior == "" {
				geoip.TorBehavior = "allow"
			}
			geoip.ContentRestrictions = contentRestrictions
			if geoip.ContentRestrictions == nil {
				geoip.ContentRestrictions = map[string][]string{}
			}
			if geoip.UnknownBehavior != "allow" && geoip.UnknownBehavior != "block" {
				err = fmt.Errorf("unknown-location behavior must be allow or block")
			} else if geoip.TorBehavior != "allow" && geoip.TorBehavior != "block" {
				err = fmt.Errorf("tor behavior must be allow or block")
			} else {
				restrictions, normalizeErr := normalizeGeoIPContentRestrictions(geoip.ContentRestrictions)
				if normalizeErr != nil {
					err = normalizeErr
				} else {
					geoip.ContentRestrictions = restrictions
				}
			}
			if current := config.GetGlobalConfig(); current != nil {
				geoip.Presets = current.Server.GeoIP.Presets
				if unknownBehavior == "" && current.Server.GeoIP.UnknownBehavior != "" {
					geoip.UnknownBehavior = current.Server.GeoIP.UnknownBehavior
				}
				if torBehavior == "" && current.Server.GeoIP.TorBehavior != "" {
					geoip.TorBehavior = current.Server.GeoIP.TorBehavior
				}
				if contentRestrictionsJSON == "" && contentRestrictions == nil && current.Server.GeoIP.ContentRestrictions != nil {
					geoip.ContentRestrictions = current.Server.GeoIP.ContentRestrictions
				}
			}
			if geoip.Presets == nil {
				geoip.Presets = make(map[string][]string)
			}
			if presetsProvided {
				if err = validateGeoIPPresetMap(presets); err == nil {
					geoip.Presets = cloneGeoIPPresetMap(presets)
				}
			}
			if geoip.ContentRestrictions == nil {
				geoip.ContentRestrictions = make(map[string][]string)
			}
			presetName = strings.TrimSpace(presetName)
			if err == nil && presetName != "" {
				err = validateGeoIPPresetName(presetName)
			}
			if err == nil && removePreset && presetName != "" {
				delete(geoip.Presets, presetName)
			} else if err == nil && presetName != "" {
				if presetSource != "deny" && presetSource != "allow" {
					err = fmt.Errorf("choose whether the preset contains the deny or allow list")
				} else if presetSource == "allow" {
					geoip.Presets[presetName] = append([]string(nil), allowCountries...)
				} else {
					geoip.Presets[presetName] = append([]string(nil), denyCountries...)
				}
			}
			if err == nil {
				err = config.SaveGeoIPArea(geoip)
				saveFailed = err != nil
				if err == nil {
					if current := config.GetGlobalConfig(); current != nil {
						current.Server.GeoIP = geoip
						config.SetGlobalConfig(current)
					}
				}
			}
		}
	}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		if err != nil {
			if saveFailed {
				InternalErrorCause(w, r, "save admin GeoIP settings", err)
			} else {
				BadRequest(w, r, "GeoIP settings contain an invalid country, preset, behavior, or content restriction.")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/network/geoip"), "flash.settings_saved", "flash.settings_save_failed", err)
}

func parseCountryCodes(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return []string{}, nil
	}
	seen := make(map[string]bool)
	var countries []string
	for _, code := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' || r == ' ' || r == '\t' }) {
		code = strings.ToUpper(strings.TrimSpace(code))
		if !countryCodePattern.MatchString(code) {
			return nil, fmt.Errorf("invalid ISO 3166-1 alpha-2 country code: %q", code)
		}
		if !seen[code] {
			countries = append(countries, code)
			seen[code] = true
		}
	}
	return countries, nil
}

func parseGeoIPPresetLines(value string) (map[string][]string, error) {
	presets := make(map[string][]string)
	for index, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		name, codesText, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if !ok {
			return nil, fmt.Errorf("preset line %d must use name: CODE,CODE format", index+1)
		}
		if err := validateGeoIPPresetName(name); err != nil {
			return nil, fmt.Errorf("preset line %d: %w", index+1, err)
		}
		if _, exists := presets[name]; exists {
			return nil, fmt.Errorf("preset line %d duplicates name %q", index+1, name)
		}
		codes, err := parseCountryCodes(codesText)
		if err != nil {
			return nil, fmt.Errorf("preset line %d: %w", index+1, err)
		}
		presets[name] = codes
	}
	if err := validateGeoIPPresetMap(presets); err != nil {
		return nil, err
	}
	return presets, nil
}

func normalizeGeoIPContentRestrictions(restrictions map[string][]string) (map[string][]string, error) {
	normalized := make(map[string][]string, len(restrictions))
	for key, contentIDs := range restrictions {
		key = strings.ToUpper(strings.TrimSpace(key))
		if key != "UNKNOWN" && key != "TOR" && !countryCodePattern.MatchString(key) {
			return nil, fmt.Errorf("invalid content restriction key %q", key)
		}
		if _, exists := normalized[key]; exists {
			return nil, fmt.Errorf("duplicate content restriction key %q", key)
		}
		for _, contentID := range contentIDs {
			resourceType, canonicalID, ok := strings.Cut(contentID, ":")
			if !ok || !contentResourceTypePattern.MatchString(resourceType) || !middleware.IsRegisteredGeoIPResourceType(resourceType) || canonicalID == "" ||
				strings.TrimSpace(contentID) != contentID || strings.ContainsAny(canonicalID, " \t\r\n/?#") {
				return nil, fmt.Errorf("invalid canonical content ID %q", contentID)
			}
		}
		normalized[key] = append([]string(nil), contentIDs...)
	}
	return normalized, nil
}
