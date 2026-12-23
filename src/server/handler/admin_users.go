package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// AdminUsersHandler handles user management settings
type AdminUsersHandler struct {
	ConfigPath string
}

// ShowUserSettings displays user management settings page
func (h *AdminUsersHandler) ShowUserSettings(w http.ResponseWriter, r *http.Request) {
	h.renderUserSettings(w, r, http.StatusOK, "")
}

func (h *AdminUsersHandler) renderUserSettings(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	config := readAdminConfig(h.ConfigPath)
	registrationMode := adminConfigString(config, "user.registration.mode")
	if registrationMode == "" {
		registrationMode = "open"
	}
	data := map[string]interface{}{
		"title": Translate(r, "admin.users.user_management_settings"),
		"settings": map[string]interface{}{
			"enabled":                    adminConfigBool(config, "user.enabled"),
			"registration_mode":          registrationMode,
			"require_email_verification": adminConfigBool(config, "user.registration.require_email_verification"),
			"username_blocklist_extra":   strings.Join(util.NormalizeUsernameBlocklistExtra(adminConfigStrings(config, "user.username_blocklist_extra")), "\n"),
		},
		"flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["settings_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_users.tmpl", AdminTemplateData(r, data))
}

// UpdateUserSettingsForm handles a session-authenticated HTML form submission.
func (h *AdminUsersHandler) UpdateUserSettingsForm(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
		h.renderUserSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if err := r.ParseForm(); err != nil {
		h.renderUserSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	mode := r.FormValue("registration_mode")
	if mode != "open" && mode != "private" {
		h.renderUserSettings(w, r, http.StatusUnprocessableEntity, "errors.admin.users.invalid_registration_mode")
		return
	}
	updates := map[string]interface{}{
		"user.enabled":           adminCheckboxValue(r.PostForm["enabled"]),
		"user.registration.mode": mode,
		"user.registration.require_email_verification": adminCheckboxValue(r.PostForm["registration_require_email_verification"]),
		"user.username_blocklist_extra":                util.NormalizeUsernameBlocklistExtra(strings.Split(r.FormValue("username_blocklist_extra"), "\n")),
	}
	err := util.UpdateYAMLConfig(h.ConfigPath, updates)
	if err != nil {
		h.renderUserSettings(w, r, http.StatusInternalServerError, "errors.common.internal_error")
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/users/settings"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func adminCheckboxValue(values []string) bool {
	for _, value := range values {
		if value == "1" || value == "true" {
			return true
		}
	}
	return false
}

// UpdateUserSettings updates user management settings in server.yml
func (h *AdminUsersHandler) UpdateUserSettings(w http.ResponseWriter, r *http.Request) {
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/json" {
		BadRequest(w, r, "expected JSON body")
		return
	}
	var req route.AdminUserSettingsRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request_body"))
		return
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		BadRequest(w, r, "request body must contain one JSON object")
		return
	}

	// Registration modes per AI.md requirements: "open" (default) and "private".
	// Any other value is rejected so an unsupported mode is never persisted.
	switch req.RegistrationMode {
	case "open", "private":
	default:
		BadRequest(w, r, Translate(r, "errors.admin.users.invalid_registration_mode"))
		return
	}

	// Update server.yml
	updates := map[string]interface{}{
		"user.enabled":           req.Enabled,
		"user.registration.mode": req.RegistrationMode,
		"user.registration.require_email_verification": req.RegistrationRequireEmailVerification,
		"user.username_blocklist_extra":                util.NormalizeUsernameBlocklistExtra(req.UsernameBlocklistExtra),
	}

	if err := util.UpdateYAMLConfig(h.ConfigPath, updates); err != nil {
		InternalErrorCause(w, r, "save admin user settings", err)
		return
	}

	writeJSON(w, http.StatusOK, route.AdminUserSettingsResponse{OK: true})
}
