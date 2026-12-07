package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"

	"github.com/webappsgo/wthr/src/util"
)

// AdminNotificationsHandler handles notification preferences
type AdminNotificationsHandler struct {
	ConfigPath string
	UsersDB    *database.Store
}

// ShowNotificationSettings displays notification settings page
func (h *AdminNotificationsHandler) ShowNotificationSettings(w http.ResponseWriter, r *http.Request) {
	c := readAdminConfig(h.ConfigPath)
	settings := map[string]interface{}{"webui_position": "top-right", "webui_duration": 5, "webui_max_stored": 100, "webui_retention_days": 30}
	paths := map[string]string{"email_startup": "server.notifications.email.events.startup", "email_shutdown": "server.notifications.email.events.shutdown", "email_backup_complete": "server.notifications.email.events.backup_complete", "email_backup_failed": "server.notifications.email.events.backup_failed", "email_cert_renewal": "server.notifications.email.events.cert_renewal", "webhook_enabled": "server.notifications.webhook.enabled", "webhook_url": "server.notifications.webhook.url", "webui_position": "server.notifications.webui.position", "webui_duration": "server.notifications.webui.duration", "webui_max_stored": "server.notifications.webui.max_stored", "webui_retention_days": "server.notifications.webui.retention_days"}
	for key, path := range paths {
		if v := adminConfigValue(c, path); v != nil {
			settings[key] = v
		}
	}
	events := []string{}
	if v, ok := adminConfigValue(c, "server.notifications.webhook.events").([]interface{}); ok {
		for _, item := range v {
			if text, ok := item.(string); ok {
				events = append(events, text)
			}
		}
	}
	settings["webhook_events"] = strings.Join(events, ",")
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
		"settings": settings, "notification_preferences": notificationPreferenceRows(r, eventPrefs, true),
		"show_email_preferences": notificationEmailAvailable(),
		"csrf_token":             reqctx.GetString(r.Context(), "csrf_token"),
		"page":                   "notifications", "flash": TakeFlash(w, r),
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_notifications.tmpl", AdminTemplateData(r, data))
}

// SaveAdminPreferencesForm stores the logged-in admin's per-event preferences.
func (h *AdminNotificationsHandler) SaveAdminPreferencesForm(w http.ResponseWriter, r *http.Request) {
	target := strings.TrimSuffix(r.URL.Path, "/notifications/preferences") + "/notifications"
	if err := r.ParseForm(); err != nil {
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	adminID := AdminID(r)
	if adminID <= 0 {
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", errInvalidAdminForm)
		return
	}
	if r.PostForm.Get("reset") == "true" {
		err := (&model.NotificationPreferencesModel{UserStore: h.UsersDB}).UpdateAdminEventPreferences(int(adminID), model.DefaultNotificationEventPreferences(true))
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	prefs := notificationPreferenceForm(r, true)
	err := (&model.NotificationPreferencesModel{UserStore: h.UsersDB}).UpdateAdminEventPreferences(int(adminID), prefs)
	redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
}

// UpdateNotificationSettingsForm handles server-wide notification settings.
func (h *AdminNotificationsHandler) UpdateNotificationSettingsForm(w http.ResponseWriter, r *http.Request) {
	target := adminPagePath(r, "/notifications")
	if err := r.ParseForm(); err != nil {
		redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
		return
	}
	ints := map[string]int{}
	for _, name := range []string{"webui_duration", "webui_max_stored", "webui_retention_days"} {
		v, err := strconv.Atoi(r.FormValue(name))
		if err != nil || v < 0 {
			redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", errInvalidAdminForm)
			return
		}
		ints[name] = v
	}
	updates := map[string]interface{}{"server.notifications.email.events.startup": r.FormValue("email_startup") == "true", "server.notifications.email.events.shutdown": r.FormValue("email_shutdown") == "true", "server.notifications.email.events.backup_complete": r.FormValue("email_backup_complete") == "true", "server.notifications.email.events.backup_failed": r.FormValue("email_backup_failed") == "true", "server.notifications.email.events.cert_renewal": r.FormValue("email_cert_renewal") == "true", "server.notifications.webhook.enabled": r.FormValue("webhook_enabled") == "true", "server.notifications.webhook.url": r.FormValue("webhook_url"), "server.notifications.webhook.events": strings.FieldsFunc(r.FormValue("webhook_events"), func(r rune) bool { return r == ',' || r == ' ' }), "server.notifications.webui.duration": ints["webui_duration"], "server.notifications.webui.max_stored": ints["webui_max_stored"], "server.notifications.webui.retention_days": ints["webui_retention_days"]}
	err := util.UpdateYAMLConfig(h.ConfigPath, updates)
	redirectAdminForm(w, r, target, "flash.settings_saved", "flash.settings_save_failed", err)
}

// UpdateNotificationSettings updates notification settings
func (h *AdminNotificationsHandler) UpdateNotificationSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		BackupSuccess    *bool `json:"backup_success"`
		BackupFailure    *bool `json:"backup_failure"`
		SSLExpiring      *bool `json:"ssl_expiring"`
		SSLExpiringDays  *int  `json:"ssl_expiring_days"`
		SSLRenewalFailed *bool `json:"ssl_renewal_failed"`
		SecurityAlerts   *bool `json:"security_alerts"`
		UpdateAvailable  *bool `json:"update_available"`
	}
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	updatedConfig := *cfg
	cfg = &updatedConfig
	updates := 0
	for _, item := range []struct {
		target *bool
		value  *bool
	}{
		{&cfg.Server.Notifications.BackupSuccess, req.BackupSuccess},
		{&cfg.Server.Notifications.BackupFailure, req.BackupFailure},
		{&cfg.Server.Notifications.SSLExpiring, req.SSLExpiring},
		{&cfg.Server.Notifications.SSLRenewalFailed, req.SSLRenewalFailed},
		{&cfg.Server.Notifications.SecurityAlerts, req.SecurityAlerts},
		{&cfg.Server.Notifications.UpdateAvailable, req.UpdateAvailable},
	} {
		if item.value != nil {
			*item.target = *item.value
			updates++
		}
	}
	if req.SSLExpiringDays != nil {
		if *req.SSLExpiringDays != 7 && *req.SSLExpiringDays != 3 && *req.SSLExpiringDays != 1 {
			ValidationFailed(w, r, "invalid ssl_expiring_days", map[string]interface{}{"field": "ssl_expiring_days"})
			return
		}
		cfg.Server.Notifications.SSLExpiringDays = *req.SSLExpiringDays
		updates++
	}
	if updates == 0 {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, "no notification settings supplied")
		return
	}
	if err := config.SaveConfig(cfg); err != nil {
		InternalError(w, r, "notification settings could not be saved")
		return
	}
	config.SetGlobalConfig(cfg)
	auditConfigUpdated(r, "server.notifications")
	h.GetNotificationSettings(w, r)
}

// GetNotificationSettings returns the server-wide notification policy.
func (h *AdminNotificationsHandler) GetNotificationSettings(w http.ResponseWriter, r *http.Request) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		InternalError(w, r, "configuration is unavailable")
		return
	}
	settings := map[string]interface{}{"backup_success": cfg.Server.Notifications.BackupSuccess, "backup_failure": cfg.Server.Notifications.BackupFailure, "ssl_expiring": cfg.Server.Notifications.SSLExpiring, "ssl_expiring_days": cfg.Server.Notifications.SSLExpiringDays, "ssl_renewal_failed": cfg.Server.Notifications.SSLRenewalFailed, "security_alerts": cfg.Server.Notifications.SecurityAlerts, "update_available": cfg.Server.Notifications.UpdateAvailable}
	RespondData(w, r, map[string]interface{}{"notifications": settings})
}
