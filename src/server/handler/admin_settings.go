package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"

	"github.com/webappsgo/wthr/src/config"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

const redactedSecretSettingValue = "********"

// AdminSettingsHandler handles admin settings API
type AdminSettingsHandler struct {
	DB                  *database.Store
	NotificationService *service.NotificationService
}

// GetAllSettings returns all settings
func (h *AdminSettingsHandler) GetAllSettings(w http.ResponseWriter, r *http.Request) {
	listed, err := (&models.SettingsModel{}).List()
	if err != nil {
		InternalError(w, r, "Failed to fetch settings")
		return
	}

	settings := make(map[string]interface{})
	categories := make(map[string][]route.AdminSettingsCategoryItem)
	for _, setting := range listed {
		if isRemovedGeoIPSetting(setting.Key) {
			continue
		}
		parsedValue := adminSettingValue(setting)
		settings[setting.Key] = parsedValue
		category := setting.Category
		if category == "" {
			category = "other"
		}
		if categories[category] == nil {
			categories[category] = make([]route.AdminSettingsCategoryItem, 0)
		}
		categories[category] = append(categories[category], route.AdminSettingsCategoryItem{
			Key:         setting.Key,
			Value:       parsedValue,
			Type:        setting.Type,
			Description: setting.Description,
		})
	}

	RespondSuccessData(w, r, route.AdminSettingsAllResponse{
		Settings:   settings,
		Categories: categories,
	})
}

// UpdateSettings updates multiple settings at once
func (h *AdminSettingsHandler) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req route.AdminSettingsBulkRequest
	if err := decodeAdminSettingsJSON(w, r, &req); err != nil {
		BadRequest(w, r, "Invalid request body")
		return
	}

	applied := make([]string, 0)
	failed := make(map[string]string)

	for key, value := range req.Settings {
		if isRemovedGeoIPSetting(key) {
			failed[key] = "setting is not supported"
			continue
		}
		// A blank secret means "keep the stored value"; secrets are never echoed to the form
		if value == "" && config.CanonicalConfigOwner(key) == "secrets.yml" {
			continue
		}
		if textValue, ok := value.(string); ok {
			if err := (&models.SettingsModel{}).SetString(key, textValue); err != nil {
				failed[key] = "update failed"
				continue
			}
			applied = append(applied, key)
			continue
		}
		encoded, err := json.Marshal(value)
		if err != nil {
			failed[key] = "invalid setting value"
			continue
		}
		settingType := "json"
		switch value.(type) {
		case bool:
			settingType = "boolean"
		case float64, int, int64:
			settingType = "number"
		}
		if err := (&models.SettingsModel{}).SetSetting(key, string(encoded), settingType); err != nil {
			failed[key] = "update failed"
			continue
		}
		applied = append(applied, key)
	}

	// Send success notification to admin (AI.md requirements - WebUI Notifications)
	if h.NotificationService != nil && len(applied) > 0 {
		adminIDInterface, exists := reqctx.GetValue(r.Context(), "admin_id")
		if exists {
			adminID, ok := adminIDInterface.(int)
			if ok {
				// Send success toast notification
				message := fmt.Sprintf("Successfully updated %d setting(s)", len(applied))
				if len(failed) > 0 {
					message += fmt.Sprintf(", %d failed", len(failed))
				}

				_, _ = h.NotificationService.SendAdminNotification(
					adminID,
					models.NotificationTypeSuccess,
					models.NotificationDisplayToast,
					"Settings Updated",
					message,
					nil,
				)
			}
		}
	}

	RespondSuccessData(w, r, route.AdminSettingsBulkResponse{
		Message:         "Settings applied successfully. Changes are live.",
		Applied:         applied,
		Failed:          failed,
		RequiresRestart: []string{},
	})
}

// ResetSettings resets all settings to defaults
func (h *AdminSettingsHandler) ResetSettings(w http.ResponseWriter, r *http.Request) {
	if err := config.ResetAreaSettings(); err != nil {
		InternalError(w, r, "Failed to restore default settings")
		return
	}

	RespondSuccessData(w, r, route.AdminSettingsResetResponse{Message: "Settings reset to defaults"})
}

// ExportSettings exports configuration as JSON
func (h *AdminSettingsHandler) ExportSettings(w http.ResponseWriter, r *http.Request) {
	listed, err := (&models.SettingsModel{}).List()
	if err != nil {
		InternalError(w, r, "Failed to export settings")
		return
	}
	settings := make(map[string]interface{}, len(listed))
	for _, setting := range listed {
		if isRemovedGeoIPSetting(setting.Key) || config.CanonicalConfigOwner(setting.Key) == "secrets.yml" {
			continue
		}
		settings[setting.Key] = adminSettingValue(setting)
	}

	w.Header().Set("Content-Disposition", "attachment; filename=weather-settings.json")
	writeJSON(w, http.StatusOK, route.AdminSettingsExportResponse{
		Version:    readVersion(),
		ExportedAt: time.Now().UTC().Format(time.RFC3339),
		Settings:   settings,
	})
}

// ImportSettings imports configuration from JSON
func (h *AdminSettingsHandler) ImportSettings(w http.ResponseWriter, r *http.Request) {
	var req route.AdminSettingsImportRequest
	if err := decodeAdminSettingsJSON(w, r, &req); err != nil {
		BadRequest(w, r, "Invalid request body")
		return
	}

	imported := 0
	model := &models.SettingsModel{}
	for key, value := range req.Settings {
		if isRemovedGeoIPSetting(key) {
			continue
		}
		var setErr error
		if textValue, ok := value.(string); ok {
			setErr = model.SetString(key, textValue)
		} else {
			encoded, encodeErr := json.Marshal(value)
			if encodeErr != nil {
				continue
			}
			settingType := "json"
			switch value.(type) {
			case bool:
				settingType = "boolean"
			case float64, int, int64:
				settingType = "number"
			}
			setErr = model.SetSetting(key, string(encoded), settingType)
		}
		if setErr == nil {
			imported++
		}
	}

	RespondSuccessData(w, r, route.AdminSettingsImportResponse{
		Message:  "Settings imported successfully",
		Imported: imported,
		Total:    len(req.Settings),
	})
}

func decodeAdminSettingsJSON(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

func isRemovedGeoIPSetting(key string) bool {
	key = strings.TrimPrefix(strings.TrimSpace(key), "server.")
	switch key {
	case "geoip.enabled", "geoip.update_interval":
		return true
	default:
		return false
	}
}

// ReloadConfig triggers a server configuration reload (similar to SIGHUP)
func (h *AdminSettingsHandler) ReloadConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadConfigStrict()
	if err != nil {
		InternalError(w, r, "Failed to reload configuration")
		return
	}
	config.SetGlobalConfig(cfg)

	RespondSuccessData(w, r, route.AdminSettingsReloadResponse{
		Message: "Configuration reload triggered",
		Note:    "Settings are reloaded from the configuration files",
	})
}

func adminSettingValue(setting *models.Setting) any {
	if config.CanonicalConfigOwner(setting.Key) == "secrets.yml" {
		return redactedSecretSettingValue
	}
	switch setting.Type {
	case "boolean":
		return config.IsTruthy(setting.Value)
	case "number", "json":
		var value any
		if json.Unmarshal([]byte(setting.Value), &value) == nil {
			return value
		}
	}
	return setting.Value
}
