package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func TestSaveAdminPreferencesFormResetRestoresDefaults(t *testing.T) {
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, newTestServerDB(t), usersDB)
	handler := &AdminNotificationsHandler{UsersDB: storeForDB(usersDB)}
	form := url.Values{"reset": {"true"}}
	r := adminFormRequest("/server/administration/admin/notifications/preferences", form)
	w := httptest.NewRecorder()
	r = withAdminID(r, 42)
	handler.SaveAdminPreferencesForm(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	prefs, err := (&model.NotificationPreferencesModel{UserStore: storeForDB(usersDB)}).GetAdminEventPreferences(42)
	if err != nil {
		t.Fatalf("load reset preferences: %v", err)
	}
	if !prefs.WebUI["backup_complete"] || !prefs.Email["backup_failed"] || !prefs.Email["login_alert"] {
		t.Fatalf("reset preferences = %+v, want documented defaults", prefs)
	}
}

func TestSaveAdminPreferencesFormPersistsEventChannels(t *testing.T) {
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, newTestServerDB(t), usersDB)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, data["form_error"])
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	handler := &AdminNotificationsHandler{UsersDB: storeForDB(usersDB)}
	form := url.Values{
		"csrf_token":            {"test-token"},
		"webui_ssl_renewed":     {"true"},
		"email_backup_complete": {"true"},
	}
	r := adminFormRequest("/server/administration/admin/notifications/preferences", form)
	w := httptest.NewRecorder()
	r = withAdminID(r, 42)
	handler.SaveAdminPreferencesForm(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	prefs, err := (&model.NotificationPreferencesModel{UserStore: storeForDB(usersDB)}).GetAdminEventPreferences(42)
	if err != nil {
		t.Fatal(err)
	}
	if !prefs.WebUI["ssl_renewed"] || !prefs.Email["backup_complete"] {
		t.Fatalf("saved preferences = %#v", prefs)
	}
}

func TestUpdateNotificationSettingsFormPersistsValidatedSettings(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	request := adminFormRequest("/server/administration/notifications", url.Values{
		"notify.email.ssl_expiring_days": {"3"}, "notify.retention_days": {"90"},
		"notify.webui.position": {"bottom-left"}, "notify.webui.warning_duration": {"8"},
		"notify.database_error.enabled": {"1"}, "notify.database_error.failures": {"4"},
		"notify.database_error.repeat": {"30m"}, "notify.disk_low.enabled": {"false"},
		"notify.disk_low.threshold_percent": {"80"}, "notify.disk_low.repeat": {"1h"},
	})
	response := httptest.NewRecorder()
	(&AdminNotificationsHandler{}).UpdateNotificationSettingsForm(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("form response = %d %s", response.Code, response.Body.String())
	}
	for key, want := range map[string]interface{}{
		"notify.email.ssl_expiring_days": 3, "notify.retention_days": 90,
		"notify.webui.position": "bottom-left", "notify.webui.warning_duration": 8,
		"notify.database_error.enabled": true, "notify.database_error.failures": 4,
		"notify.database_error.repeat": "30m", "notify.disk_low.enabled": false,
		"notify.disk_low.threshold_percent": 80, "notify.disk_low.repeat": "1h",
	} {
		got, exists, err := config.ReadSetting(key)
		if err != nil || !exists || got != want {
			t.Errorf("setting %s = %v, exists=%v err=%v; want %v", key, got, exists, err, want)
		}
	}
}

func TestUpdateNotificationSettingsFormRejectsInvalidRepeatDuration(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	request := adminFormRequest("/server/administration/notifications", url.Values{"notify.database_error.repeat": {"invalid"}})
	response := httptest.NewRecorder()
	(&AdminNotificationsHandler{}).UpdateNotificationSettingsForm(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid repeat response = %d, want 422", response.Code)
	}
}
