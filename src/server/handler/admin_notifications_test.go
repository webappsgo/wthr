package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

// newNotificationsTestConfigFile writes a minimal valid server.yml under
// Go's per-test temp dir (t.TempDir(), auto-cleaned) and returns its path
// for AdminNotificationsHandler.ConfigPath, matching the pattern used
// throughout this package's other handler tests.
func newNotificationsTestConfigFile(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "server.yml")
	if err := os.WriteFile(path, []byte("server:\n  notifications:\n    webhook:\n      enabled: false\n"), 0644); err != nil {
		t.Fatalf("failed to write test config: %v", err)
	}
	return path
}

// TestAdminNotificationsHandler_ShowNotificationSettings covers the trivial
// HTML render path. No auth/data gating exists on this handler.
func TestAdminNotificationsHandler_ShowNotificationSettings(t *testing.T) {
	h := &AdminNotificationsHandler{ConfigPath: newNotificationsTestConfigFile(t)}
	c, w := newAPITestContext("/server/administration/notifications")
	defer htmlRenderGuard(t)
	h.ShowNotificationSettings(w, c)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
}

func TestAdminNotificationsHandler_ShowNotificationSettingsProvidesPageData(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	previousRenderer := middleware.RenderHTML
	var renderedName string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedName = name
		renderedData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request, response := newAPITestContext("/server/administration/notifications")
	(&AdminNotificationsHandler{ConfigPath: configPath}).ShowNotificationSettings(response, request)
	if response.Code != http.StatusOK || renderedName != "admin/admin_notifications.tmpl" {
		t.Fatalf("response/template = %d/%q, want 200/admin/admin_notifications.tmpl", response.Code, renderedName)
	}
	settings, ok := renderedData["settings"].(map[string]interface{})
	if !ok || settings["notify.webui.warning_duration"] != 5 || settings["notify.database_error.enabled"] != true {
		t.Fatalf("notification settings = %#v, want operational defaults", renderedData["settings"])
	}
	emailEvents := renderedData["email_events"].([]map[string]interface{})
	if len(emailEvents) == 0 || len(renderedData["notification_preferences"].([]notificationPreferenceRow)) == 0 {
		t.Fatalf("notification page omitted event data: %#v", renderedData)
	}
	for _, event := range emailEvents {
		if label, ok := event["Label"].(string); !ok || label == "" || label == event["Key"] {
			t.Errorf("email event has no translated label: %#v", event)
		}
	}
}

// TestAdminNotificationsHandler_UpdateNotificationSettings_Success verifies
// canonical notify.* keys are persisted and returned by the API.
func TestAdminNotificationsHandler_UpdateNotificationSettings_Success(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	h := &AdminNotificationsHandler{ConfigPath: configPath}

	body := `{"notify.email.events_backup_complete":true,"notify.email.ssl_expiring_days":3,"notify.retention_days":90}`

	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", body)

	h.UpdateNotificationSettings(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}
	var response struct {
		Notifications map[string]interface{} `json:"notifications"`
	}
	decodeNotificationResponseData(t, w.Body.Bytes(), &response)
	if response.Notifications["notify.email.events_backup_complete"] != true || response.Notifications["notify.email.ssl_expiring_days"] != float64(3) {
		t.Errorf("response does not reflect canonical patch: %+v", response.Notifications)
	}
	if value, exists, err := config.ReadSetting("notify.retention_days"); err != nil || !exists || value != 90 {
		t.Errorf("canonical retention setting = %v, exists=%v, err=%v", value, exists, err)
	}
}

func TestAdminNotificationsHandler_UpdateNotificationSettings_RejectsUnlistedKeys(t *testing.T) {
	for _, body := range []string{`{"notify.email.smtp_host":"mail.example"}`, `{"notify.contact.webhook":"https://example.test"}`, `{"email_startup":true}`} {
		h := &AdminNotificationsHandler{}
		c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", body)
		h.UpdateNotificationSettings(w, c)
		if w.Code != http.StatusUnprocessableEntity {
			t.Errorf("body %s status=%d, want 422", body, w.Code)
		}
	}
}

func TestAdminNotificationsHandler_UpdateNotificationSettings_RejectsOutOfRangeValue(t *testing.T) {
	h := &AdminNotificationsHandler{}
	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", `{"notify.retention_days":0}`)
	h.UpdateNotificationSettings(w, c)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status=%d, want 422", w.Code)
	}
}

// TestAdminNotificationsHandler_UpdateNotificationSettings_InvalidJSON
// verifies malformed request bodies are rejected with 400 and never reach
// the config writer.
func TestAdminNotificationsHandler_UpdateNotificationSettings_InvalidJSON(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	before, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read baseline config: %v", err)
	}

	h := &AdminNotificationsHandler{ConfigPath: configPath}

	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", "{not valid json")

	h.UpdateNotificationSettings(w, c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", w.Code)
	}

	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("failed to read config after invalid request: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("expected config to be untouched on invalid JSON, before:\n%s\nafter:\n%s", before, after)
	}
}

// TestAdminNotificationsHandler_UpdateNotificationSettings_ConfigWriteError
// verifies a missing/unreadable config file surfaces as 500, not a panic.
func TestAdminNotificationsHandler_UpdateNotificationSettings_ConfigWriteError(t *testing.T) {
	configDir := t.TempDir()
	if err := os.Mkdir(filepath.Join(configDir, "server.yml"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", configDir)
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	h := &AdminNotificationsHandler{}

	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", `{"notify.email.events_backup_complete":true}`)

	h.UpdateNotificationSettings(w, c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected status 500, got %d: %s", w.Code, w.Body.String())
	}
}

func TestAdminNotificationsHandler_GetNotificationSettingsReturnsDefaults(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	request, response := newTestContext(http.MethodGet, "/api/v1/server/administration/notifications")
	request.Header.Set("Accept", "application/json")
	(&AdminNotificationsHandler{ConfigPath: configPath}).GetNotificationSettings(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var body struct {
		Data struct {
			Notifications map[string]interface{} `json:"notifications"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode notification settings: %v", err)
	}
	if body.Data.Notifications["notify.webui.warning_duration"] != float64(5) || body.Data.Notifications["notify.database_error.enabled"] != true {
		t.Fatalf("notification defaults = %#v", body.Data.Notifications)
	}
}
