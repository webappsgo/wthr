package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/webappsgo/wthr/src/admin"
	"github.com/webappsgo/wthr/src/server/middleware"
)

// AdminWeatherHandler handles weather-specific settings.
type AdminWeatherHandler struct {
	ConfigPath string
}

// ShowWeatherSettings displays weather settings page.
func (h *AdminWeatherHandler) ShowWeatherSettings(w http.ResponseWriter, r *http.Request) {
	data := map[string]interface{}{
		"title":    Translate(r, "admin.weather.weather_settings"),
		"settings": admin.LoadWeatherSettings(h.ConfigPath).TemplateData(),
		"flash":    TakeFlash(w, r),
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_weather.tmpl", AdminTemplateData(r, data))
}

// UpdateWeatherSettingsForm handles session-authenticated HTML form submissions.
func (h *AdminWeatherHandler) UpdateWeatherSettingsForm(w http.ResponseWriter, r *http.Request) {
	target := adminPagePath(r, "/settings/weather")
	if err := r.ParseForm(); err != nil {
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	settings, err := admin.WeatherSettingsFromForm(r.PostForm)
	if err != nil {
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", errInvalidAdminForm)
		return
	}
	err = admin.SaveWeatherSettings(h.ConfigPath, settings)
	redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
}

// UpdateWeatherSettings updates weather settings in server.yml.
func (h *AdminWeatherHandler) UpdateWeatherSettings(w http.ResponseWriter, r *http.Request) {
	var settings admin.WeatherSettings
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	if err := admin.SaveWeatherSettings(h.ConfigPath, settings); err != nil {
		if errors.Is(err, admin.ErrInvalidWeatherSettings) {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.invalid_request"))
			return
		}
		InternalErrorCause(w, r, "save admin weather settings", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}
