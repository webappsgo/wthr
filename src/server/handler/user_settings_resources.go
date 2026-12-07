package handler

import (
	"encoding/json"
	"net/http"

	"github.com/webappsgo/wthr/src/server"
	"github.com/webappsgo/wthr/src/server/middleware"
)

type privacySettingsResource struct {
	Visibility    string `json:"visibility"`
	ShowEmail     bool   `json:"show_email"`
	UseTorNetwork *bool  `json:"use_tor_network"`
}

// GetPrivacySettingsAPI returns the authenticated user's privacy settings.
// @Summary Get privacy settings
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} privacySettingsResource
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/users/settings/privacy [get]
func (h *UserSettingsHandler) GetPrivacySettingsAPI(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	settings, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	writeJSON(w, http.StatusOK, privacySettingsResource{Visibility: settings.Privacy.Visibility, ShowEmail: settings.Privacy.ShowEmail, UseTorNetwork: settings.Privacy.UseTorNetwork})
}

// PatchPrivacySettingsAPI applies a partial privacy settings update.
// @Summary Update privacy settings
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body privacySettingsResource true "Privacy settings fields to update"
// @Success 200 {object} privacySettingsResource
// @Failure 400 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Failure 422 {object} map[string]interface{}
// @Router /api/v1/users/settings/privacy [patch]
func (h *UserSettingsHandler) PatchPrivacySettingsAPI(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	fields, ok := decodeSettingsPatch(w, r, "visibility", "show_email", "use_tor_network")
	if !ok {
		return
	}
	settings, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	updated := privacySettingsResource{Visibility: settings.Privacy.Visibility, ShowEmail: settings.Privacy.ShowEmail, UseTorNetwork: settings.Privacy.UseTorNetwork}
	for key, raw := range fields {
		switch key {
		case "visibility":
			if err := json.Unmarshal(raw, &updated.Visibility); err != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
				return
			}
		case "show_email":
			if err := json.Unmarshal(raw, &updated.ShowEmail); err != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
				return
			}
		case "use_tor_network":
			if err := json.Unmarshal(raw, &updated.UseTorNetwork); err != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
				return
			}
		}
	}
	if updated.Visibility != "public" && updated.Visibility != "private" {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	if err := h.updatePrivacySettings(user.ID, &PrivacySettings{
		Visibility:       updated.Visibility,
		ShowEmail:        updated.ShowEmail,
		UseTorNetwork:    updated.UseTorNetwork,
		useTorNetworkSet: fieldsContain(fields, "use_tor_network"),
	}); err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_update_settings"))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func fieldsContain(fields map[string]json.RawMessage, key string) bool {
	_, ok := fields[key]
	return ok
}

// GetAppearanceSettingsAPI returns the authenticated user's appearance settings.
// @Summary Get appearance settings
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} AppearanceSettings
// @Failure 401 {object} map[string]interface{}
// @Router /api/v1/users/settings/appearance [get]
func (h *UserSettingsHandler) GetAppearanceSettingsAPI(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	settings, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	writeJSON(w, http.StatusOK, settings.Appearance)
}

// PatchAppearanceSettingsAPI applies a partial appearance settings update.
// @Summary Update appearance settings
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body AppearanceSettings true "Appearance settings fields to update"
// @Success 200 {object} AppearanceSettings
// @Failure 400 {object} map[string]interface{}
// @Failure 401 {object} map[string]interface{}
// @Failure 422 {object} map[string]interface{}
// @Router /api/v1/users/settings/appearance [patch]
func (h *UserSettingsHandler) PatchAppearanceSettingsAPI(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	fields, ok := decodeSettingsPatch(w, r, "theme", "font_size", "date_format", "time_format", "reduce_motion")
	if !ok {
		return
	}
	settings, err := h.loadSettings(user.ID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.user.settings.failed_to_get_preferences"))
		return
	}
	updated := settings.Appearance
	for key, raw := range fields {
		var decodeErr error
		switch key {
		case "theme":
			decodeErr = json.Unmarshal(raw, &updated.Theme)
		case "font_size":
			decodeErr = json.Unmarshal(raw, &updated.FontSize)
		case "date_format":
			decodeErr = json.Unmarshal(raw, &updated.DateFormat)
		case "time_format":
			decodeErr = json.Unmarshal(raw, &updated.TimeFormat)
		case "reduce_motion":
			var value bool
			decodeErr = json.Unmarshal(raw, &value)
			if decodeErr == nil {
				updated.ReduceMotion = &value
			}
		}
		if decodeErr != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
			return
		}
	}
	if err := h.updateAppearanceSettings(user.ID, &updated); err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return
	}
	server.SetThemeCookie(w, r, updated.Theme)
	writeJSON(w, http.StatusOK, updated)
}

func decodeSettingsPatch(w http.ResponseWriter, r *http.Request, allowed ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&fields); err != nil || fields == nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"))
		return nil, false
	}
	valid := make(map[string]struct{}, len(allowed))
	for _, key := range allowed {
		valid[key] = struct{}{}
	}
	for key := range fields {
		if _, exists := valid[key]; !exists {
			RespondError(w, r, http.StatusBadRequest, "INVALID_FIELD", Translate(r, "errors.validation_failed"))
			return nil, false
		}
	}
	return fields, true
}
