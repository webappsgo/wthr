package handler

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

// AdminNotificationsHandler handles notification preferences
type AdminNotificationsHandler struct {
	ConfigPath string
	UsersDB    *database.Store
}

// ShowNotificationSettings displays notification settings page
func (h *AdminNotificationsHandler) ShowNotificationSettings(w http.ResponseWriter, r *http.Request) {
	h.renderNotificationSettings(w, r, http.StatusOK, "")
}

func (h *AdminNotificationsHandler) renderNotificationSettings(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	settings, err := readServerNotificationSettings()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	events := make([]map[string]interface{}, 0, 17)
	for key, value := range settings {
		if strings.HasPrefix(key, "notify.email.events_") {
			events = append(events, map[string]interface{}{"Key": key, "Label": notificationEmailEventLabel(r, key), "Value": value})
		}
	}
	sort.Slice(events, func(i, j int) bool { return events[i]["Key"].(string) < events[j]["Key"].(string) })
	var eventPrefs *model.NotificationEventPreferences
	if id := AdminID(r); id > 0 {
		var err error
		eventPrefs, err = (&model.NotificationPreferencesModel{UserStore: h.UsersDB}).GetAdminEventPreferences(int(id))
		if err != nil {
			InternalError(w, r, Translate(r, "errors.notifications.core.failed_to_fetch_notifications"))
			return
		}
	}
	data := map[string]interface{}{
		"title":    Translate(r, "admin.notifications.notification_settings"),
		"settings": settings, "email_events": events, "notification_preferences": notificationPreferenceRows(r, eventPrefs, true),
		"show_email_preferences": notificationEmailAvailable(),
		"csrf_token":             reqctx.GetString(r.Context(), "csrf_token"),
		"page":                   "notifications", "flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_notifications.tmpl", AdminTemplateData(r, data))
}

func notificationEmailEventLabel(r *http.Request, settingKey string) string {
	event := strings.TrimPrefix(settingKey, "notify.email.events_")
	translationKey := "notifications.preferences.event." + event
	switch event {
	case "startup":
		translationKey = "admin.notifications.event_startup"
	case "shutdown":
		translationKey = "admin.notifications.event_shutdown"
	}
	return Translate(r, translationKey)
}

var serverNotificationDefaults = map[string]interface{}{
	"notify.email.events_startup": false, "notify.email.events_shutdown": false,
	"notify.email.events_backup_complete": false, "notify.email.events_backup_failed": true,
	"notify.email.events_ssl_expiring": true, "notify.email.events_ssl_renewed": false,
	"notify.email.events_ssl_renewal_failed": true, "notify.email.events_login_alert": true,
	"notify.email.events_security_alert": true, "notify.email.events_scheduler_error": true,
	"notify.email.events_password_changed": true, "notify.email.events_token_regenerated": true,
	"notify.email.events_update_available": false, "notify.email.events_update_installed": true,
	"notify.email.events_update_failed": true, "notify.email.events_update_staged": true,
	"notify.email.events_welcome": true, "notify.email.ssl_expiring_days": 7,
	"notify.retention_days": 30, "notify.webui.position": "top-right",
	"notify.webui.duration": 3, "notify.webui.warning_duration": 5,
	"notify.database_error.enabled": true, "notify.database_error.failures": 3,
	"notify.database_error.repeat": "24h", "notify.disk_low.enabled": true,
	"notify.disk_low.threshold_percent": 85, "notify.disk_low.repeat": "24h",
}

func readServerNotificationSettings() (map[string]interface{}, error) {
	settings := make(map[string]interface{}, len(serverNotificationDefaults))
	for key, fallback := range serverNotificationDefaults {
		value, exists, err := config.ReadSetting(key)
		if err != nil {
			return nil, err
		}
		if !exists {
			value = fallback
		}
		settings[key] = value
	}
	return settings, nil
}

// SaveAdminPreferencesForm stores the logged-in admin's per-event preferences.
func (h *AdminNotificationsHandler) SaveAdminPreferencesForm(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSuffix(r.URL.Path, "/notifications/preferences") + "/notifications"
	if err := r.ParseForm(); err != nil {
		h.renderNotificationSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		h.renderNotificationSettings(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	adminID := AdminID(r)
	if adminID <= 0 {
		h.renderNotificationSettings(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	if r.PostForm.Get("reset") == "true" {
		if len(r.PostForm) != 2 || len(r.PostForm["reset"]) != 1 {
			h.renderNotificationSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
		err := (&model.NotificationPreferencesModel{UserStore: h.UsersDB}).UpdateAdminEventPreferences(int(adminID), model.DefaultNotificationEventPreferences(true))
		if err != nil {
			h.renderNotificationSettings(w, r, http.StatusInternalServerError, "errors.notifications.core.failed_to_fetch_notifications")
			return
		}
		SetFlash(w, r, "success", "flash.settings_saved")
		http.Redirect(w, r, target, http.StatusSeeOther)
		return
	}
	allowed := map[string]bool{"csrf_token": true}
	for _, event := range model.NotificationPreferenceEvents(true) {
		if event.Required {
			continue
		}
		allowed["webui_"+event.Key] = true
		if event.HasEmail {
			allowed["email_"+event.Key] = true
		}
	}
	for name, values := range r.PostForm {
		if !allowed[name] {
			h.renderNotificationSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
		if name == "csrf_token" {
			continue
		}
		for _, value := range values {
			if value != "true" {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
		}
	}
	prefs := notificationPreferenceForm(r, true)
	err := (&model.NotificationPreferencesModel{UserStore: h.UsersDB}).UpdateAdminEventPreferences(int(adminID), prefs)
	if err != nil {
		h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// UpdateNotificationSettingsForm handles server-wide notification settings.
func (h *AdminNotificationsHandler) UpdateNotificationSettingsForm(w http.ResponseWriter, r *http.Request) {
	target := adminPagePath(r, "/notifications")
	if err := r.ParseForm(); err != nil {
		h.renderNotificationSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		h.renderNotificationSettings(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	allowed := map[string]bool{"csrf_token": true}
	for key := range serverNotificationDefaults {
		allowed[key] = true
	}
	for name := range r.PostForm {
		if !allowed[name] {
			h.renderNotificationSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
	}
	updates := make(map[string]interface{}, len(serverNotificationDefaults))
	for key, fallback := range serverNotificationDefaults {
		values := r.PostForm[key]
		if strings.HasPrefix(key, "notify.email.events_") || key == "notify.database_error.enabled" || key == "notify.disk_low.enabled" {
			value := "false"
			if len(values) > 0 {
				value = values[len(values)-1]
			}
			if value != "true" && value != "false" && value != "1" && value != "0" {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			updates[key] = value == "true" || value == "1"
			continue
		}
		value := r.PostForm.Get(key)
		if value == "" {
			value = fmt.Sprint(fallback)
		}
		switch key {
		case "notify.email.ssl_expiring_days":
			n, err := strconv.Atoi(value)
			if err != nil || n != 7 && n != 3 && n != 1 {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			updates[key] = n
		case "notify.retention_days", "notify.webui.duration", "notify.webui.warning_duration", "notify.database_error.failures", "notify.disk_low.threshold_percent":
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || key == "notify.retention_days" && (n < 1 || n > 3650) || key == "notify.disk_low.threshold_percent" && (n < 1 || n > 100) {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			updates[key] = n
		case "notify.webui.position":
			if value != "top-right" && value != "top-left" && value != "bottom-right" && value != "bottom-left" {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			updates[key] = value
		case "notify.database_error.repeat", "notify.disk_low.repeat":
			duration, err := time.ParseDuration(value)
			if err != nil || duration <= 0 {
				h.renderNotificationSettings(w, r, http.StatusUnprocessableEntity, "errors.validation_failed")
				return
			}
			updates[key] = value
		}
	}
	for key, value := range updates {
		if err := config.WriteSetting(key, value); err != nil {
			h.renderNotificationSettings(w, r, http.StatusInternalServerError, "errors.common.internal_error")
			return
		}
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// UpdateNotificationSettings updates notification settings
func (h *AdminNotificationsHandler) UpdateNotificationSettings(w http.ResponseWriter, r *http.Request) {
	var req serverroute.AdminNotificationSettingsPatch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	if err := decoder.Decode(&req); err != nil || req == nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
		return
	}
	if err := decoder.Decode(new(interface{})); err != io.EOF {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
		return
	}
	if len(req) == 0 {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.validation_failed"))
		return
	}
	updates := make(map[string]interface{}, len(req))
	for key, raw := range req {
		fallback, ok := serverNotificationDefaults[key]
		if !ok {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
			return
		}
		value, err := parseNotificationSetting(key, raw, fallback)
		if err != nil {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
			return
		}
		updates[key] = value
	}
	for key, value := range updates {
		if err := config.WriteSetting(key, value); err != nil {
			InternalErrorCause(w, r, "save notification setting", err)
			return
		}
	}
	settings, err := readServerNotificationSettings()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	auditConfigUpdated(r, "notify")
	RespondData(w, r, serverroute.AdminNotificationSettingsResponse{Notifications: settings})
}

// GetNotificationSettings returns the server-wide notification policy.
func (h *AdminNotificationsHandler) GetNotificationSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := readServerNotificationSettings()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.common.internal_error"))
		return
	}
	RespondData(w, r, serverroute.AdminNotificationSettingsResponse{Notifications: settings})
}

func parseNotificationSetting(key string, raw json.RawMessage, fallback interface{}) (interface{}, error) {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, fmt.Errorf("null is not a setting value")
	}
	switch fallback.(type) {
	case bool:
		var value bool
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return value, nil
	case int:
		var value int
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		switch key {
		case "notify.email.ssl_expiring_days":
			if value != 7 && value != 3 && value != 1 {
				return nil, fmt.Errorf("invalid expiry days")
			}
		case "notify.retention_days":
			if value < 1 || value > 3650 {
				return nil, fmt.Errorf("invalid retention days")
			}
		case "notify.webui.duration", "notify.webui.warning_duration":
			if value < 0 || value > 60 {
				return nil, fmt.Errorf("invalid toast duration")
			}
		case "notify.database_error.failures":
			if value < 1 || value > 100 {
				return nil, fmt.Errorf("invalid failure count")
			}
		case "notify.disk_low.threshold_percent":
			if value < 1 || value > 100 {
				return nil, fmt.Errorf("invalid disk threshold")
			}
		}
		return value, nil
	case string:
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		if key == "notify.webui.position" && value != "top-right" && value != "top-left" && value != "bottom-right" && value != "bottom-left" {
			return nil, fmt.Errorf("invalid toast position")
		}
		if key == "notify.database_error.repeat" || key == "notify.disk_low.repeat" {
			duration, err := time.ParseDuration(value)
			if err != nil || duration <= 0 {
				return nil, fmt.Errorf("invalid repeat duration")
			}
		}
		return value, nil
	default:
		return nil, fmt.Errorf("unsupported notification setting")
	}
}
