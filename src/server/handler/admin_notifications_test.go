package handler

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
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

// TestAdminNotificationsHandler_UpdateNotificationSettings_Success verifies
// a valid settings patch is persisted to the canonical application config.
func TestAdminNotificationsHandler_UpdateNotificationSettings_Success(t *testing.T) {
	configPath := newNotificationsTestConfigFile(t)
	t.Setenv("CONFIG_DIR", filepath.Dir(configPath))
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	h := &AdminNotificationsHandler{ConfigPath: configPath}

	body := `{"backup_success":true,"backup_failure":false,"ssl_expiring":true,"ssl_expiring_days":3,"ssl_renewal_failed":true,"security_alerts":false,"update_available":true}`

	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", body)

	h.UpdateNotificationSettings(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}

	updated := config.GetGlobalConfig().Server.Notifications
	if !updated.BackupSuccess || updated.BackupFailure || !updated.SSLExpiring || updated.SSLExpiringDays != 3 || !updated.SSLRenewalFailed || updated.SecurityAlerts || !updated.UpdateAvailable {
		t.Errorf("unexpected notification settings after patch: %+v", updated)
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

	c, w := newTestContextJSON(t, http.MethodPatch, "/admin/notifications", `{"backup_success":true}`)

	h.UpdateNotificationSettings(w, c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected status 500, got %d: %s", w.Code, w.Body.String())
	}
}
