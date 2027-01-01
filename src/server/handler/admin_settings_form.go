// Server-rendered admin settings form per AI.md requirements (plain HTML form POST, PRG + flash, no JavaScript required)
package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

// settingsFormField is one rendered control on the settings page.
type settingsFormField struct {
	Key         string
	Label       string
	Description string
	Control     string
	Value       string
	Checked     bool
	Options     []string
	Restart     bool
	Secret      bool
}

// settingsFormSection groups the fields that share a key prefix.
type settingsFormSection struct {
	ID     string
	Title  string
	Fields []settingsFormField
}

// settingsSelectOptions lists the fixed choices of the string settings that are dropdowns.
var settingsSelectOptions = map[string][]string{
	"server.mode":        {"production", "development", "debug"},
	"server.date_format": {"US", "EU", "ISO"},
	"server.time_format": {"12-hour", "24-hour"},
}

// settingsTextareaSuffixes marks long free-text settings that render as a textarea.
var settingsTextareaSuffixes = []string{"description", "policy_text", "keywords"}

// settingsSecretSuffixes marks settings whose value is never echoed back to the form.
var settingsSecretSuffixes = []string{"password", "secret", "token", "private_key"}

// settingsRow is one file-backed setting.
type settingsRow struct {
	key, value, typ, description string
}

// loadSettingsRows reads the merged configuration without exposing secrets.
func loadSettingsRows(context.Context) ([]settingsRow, error) {
	listed, err := (&model.SettingsModel{}).List()
	if err != nil {
		return nil, err
	}
	result := make([]settingsRow, 0, len(listed))
	for _, setting := range listed {
		result = append(result, settingsRow{
			key: setting.Key, value: setting.Value, typ: setting.Type, description: setting.Description,
		})
	}
	return result, nil
}

func settingsKeyHasSuffix(key string, suffixes []string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

// settingsFieldFor builds the form control for one row.
func settingsFieldFor(row settingsRow) settingsFormField {
	field := settingsFormField{
		Key:         row.key,
		Label:       humanizeSettingKey(row.key),
		Description: row.description,
		Value:       row.value,
		Restart:     strings.Contains(strings.ToLower(row.description), "requires restart"),
	}

	switch {
	case row.typ == "boolean":
		field.Control = "toggle"
		field.Checked = config.IsTruthy(row.value)
	case settingsKeyHasSuffix(row.key, settingsSecretSuffixes):
		field.Control = "password"
		field.Secret = true
		field.Value = ""
	case settingsSelectOptions[row.key] != nil:
		field.Control = "select"
		field.Options = settingsSelectOptions[row.key]
	case row.typ == "number":
		field.Control = "number"
	case row.typ == "json" || settingsKeyHasSuffix(row.key, settingsTextareaSuffixes):
		field.Control = "textarea"
	default:
		field.Control = "text"
	}
	return field
}

func localizeServerSettings(r *http.Request, sections []settingsFormSection) {
	labels := map[string]string{
		"server.address":   "admin.settings.server_address_label",
		"server.daemonize": "admin.settings.daemonize_toggle",
		"server.fqdn":      "admin.settings.server_fqdn_label",
		"server.mode":      "admin.settings.server_mode_label",
		"server.pid":       "admin.settings.pidfile_toggle",
		"server.port":      "admin.settings.server_port_label",
	}
	help := map[string]string{
		"server.address":   "admin.settings.server_address_help",
		"server.daemonize": "admin.settings.daemonize_help",
		"server.fqdn":      "admin.settings.server_fqdn_help",
		"server.mode":      "admin.settings.server_mode_help",
		"server.pid":       "admin.settings.pidfile_help",
		"server.port":      "admin.settings.server_port_help",
	}
	for i := range sections {
		for j := range sections[i].Fields {
			field := &sections[i].Fields[j]
			if labelKey := labels[field.Key]; labelKey != "" {
				field.Label = Translate(r, labelKey)
				field.Description = Translate(r, help[field.Key])
				field.Restart = field.Key != "server.fqdn"
			}
		}
	}
}

// humanizeSettingKey formats a flattened configuration key for display.
func humanizeSettingKey(key string) string {
	name := key
	if idx := strings.Index(key, "."); idx >= 0 {
		name = key[idx+1:]
	}
	name = strings.NewReplacer("_", " ", ".", " ").Replace(name)
	if name == "" {
		return key
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// buildSettingsSections groups rows by their key prefix, in stable order.
func buildSettingsSections(rows []settingsRow) []settingsFormSection {
	byID := make(map[string]*settingsFormSection)
	for _, row := range rows {
		id := settingsSectionIDForKey(row.key)
		section, ok := byID[id]
		if !ok {
			section = &settingsFormSection{ID: id, Title: id}
			byID[id] = section
		}
		section.Fields = append(section.Fields, settingsFieldFor(row))
	}

	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	sections := make([]settingsFormSection, 0, len(ids))
	for _, id := range ids {
		sections = append(sections, *byID[id])
	}
	return sections
}

func settingsSectionIDForKey(key string) string {
	root, _, _ := strings.Cut(key, ".")
	switch {
	case key == "server.daemonize" || key == "server.pid":
		return "process"
	case root == "server":
		return "general"
	case root == "limit" && (strings.HasPrefix(key, "limit.read.") || strings.HasPrefix(key, "limit.write.") || strings.HasPrefix(key, "limit.health.") || strings.HasPrefix(key, "limit.strict.") || strings.HasPrefix(key, "limit.auth_failures.") || strings.HasPrefix(key, "limit.file_upload.") || key == "limit.global_burst"):
		return "rate-limiting"
	case root == "limit":
		return "request-limits"
	case root == "proxy":
		return "trusted-proxies"
	case strings.HasPrefix(key, "db.cache."):
		return "cache"
	default:
		return root
	}
}

func settingsSectionTitle(r *http.Request, id string) string {
	keys := map[string]string{
		"general":         "admin.settings.general_heading",
		"process":         "admin.settings.process_heading",
		"request-limits":  "admin.settings.request_limits_heading",
		"rate-limiting":   "admin.settings.rate_limit_heading",
		"trusted-proxies": "admin.settings.trusted_proxies_heading",
		"cache":           "admin.settings.tab_cache_label",
	}
	if key := keys[id]; key != "" {
		return Translate(r, key)
	}
	return humanizeSettingKey("." + id)
}

// ShowSettingsForm renders /{admin_path}/settings with one section per key prefix.
func (h *AdminHandler) ShowSettingsForm(w http.ResponseWriter, r *http.Request) {
	rows, err := loadSettingsRows(r.Context())
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.settings.load_failed"))
		return
	}

	sections := buildSettingsSections(rows)
	localizeServerSettings(r, sections)
	hasCacheSection := false
	for i := range sections {
		sections[i].Title = settingsSectionTitle(r, sections[i].ID)
		if sections[i].ID == "cache" {
			hasCacheSection = true
		}
	}
	if !hasCacheSection {
		sections = append(sections, settingsFormSection{ID: "cache", Title: settingsSectionTitle(r, "cache")})
	}
	selected := r.URL.Query().Get("section")
	known := false
	for _, section := range sections {
		if section.ID == selected {
			known = true
			break
		}
	}
	if !known && len(sections) > 0 {
		selected = sections[0].ID
	}

	cache := config.DefaultCacheConfig()
	if current := config.GetGlobalConfig(); current != nil {
		cache = current.Server.Cache
	} else if current, configErr := config.CurrentConfig(); configErr == nil {
		cache = current.Server.Cache
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_settings_form.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":        Translate(r, "admin.settings_form.title"),
		"sections":     sections,
		"selected":     selected,
		"cache_config": cacheConfigView(cache),
		"flash":        TakeFlash(w, r),
	}))
}

// SaveSettingsForm applies one posted section, then redirects back (PRG).
func (h *AdminHandler) SaveSettingsForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, adminPagePath(r, "/settings"), http.StatusSeeOther)
		return
	}

	section := strings.TrimSpace(r.PostForm.Get("section"))
	target := adminPagePath(r, "/settings")
	if section != "" {
		target += "?section=" + url.QueryEscape(section)
	}

	rows, err := loadSettingsRows(r.Context())
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}

	updates := make(map[string]string)
	for _, row := range rows {
		if section == "" || settingsSectionIDForKey(row.key) != section {
			continue
		}
		values, posted := r.PostForm[row.key]
		if !posted {
			continue
		}
		value := strings.TrimSpace(values[len(values)-1])

		switch row.typ {
		case "boolean":
			parsed, parseErr := config.ParseBool(value, false)
			if parseErr != nil {
				SetFlash(w, r, "error", "flash.settings_save_failed")
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			}
			value = strconv.FormatBool(parsed)
		case "number":
			if _, parseErr := strconv.ParseFloat(value, 64); parseErr != nil {
				SetFlash(w, r, "error", "flash.settings_save_failed")
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			}
		case "json":
			if !json.Valid([]byte(value)) {
				SetFlash(w, r, "error", "flash.settings_save_failed")
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			}
		}

		if settingsKeyHasSuffix(row.key, settingsSecretSuffixes) && value == "" {
			continue
		}
		if value != row.value {
			updates[row.key] = value
		}
	}

	settingsModel := &model.SettingsModel{}
	for key, value := range updates {
		if saveErr := settingsModel.SetSetting(key, value, settingsTypeForRows(rows, key)); saveErr != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, target, http.StatusSeeOther)
			return
		}
	}

	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func settingsTypeForRows(rows []settingsRow, key string) string {
	for _, row := range rows {
		if row.key == key {
			return row.typ
		}
	}
	return "string"
}
