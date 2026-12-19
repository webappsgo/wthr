package handler

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
)

func newAdminSettingsTestHandler(t *testing.T) (*AdminSettingsHandler, *sql.DB) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	return &AdminSettingsHandler{DB: storeForDB(serverDB)}, serverDB
}

func TestAdminSettingsHandler_GetAllSettings(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	if err := (&model.SettingsModel{}).SetString("notify.email.smtp_host", "smtp.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := (&model.SettingsModel{}).SetBool("smtp.enabled", true); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("GET", "/api/v1/server/administration/settings")
	h.GetAllSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_GetAllSettingsRedactsSecretValues(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	const secret = "must-not-appear-in-api-output"
	if err := (&model.SettingsModel{}).SetString("notify.email.smtp_password", secret); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("GET", "/api/v1/server/administration/settings/all")
	h.GetAllSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var body struct {
		Data route.AdminSettingsAllResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if strings.Contains(w.Body.String(), secret) {
		t.Fatal("response contains the secret value")
	}
	if got, exists := body.Data.Settings["notify.email.smtp_password"]; exists && got != "********" {
		t.Fatalf("settings notify.email.smtp_password = %#v, want omitted or redacted", got)
	}
}

func TestAdminSettingsHandler_UpdateSettings(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	body := map[string]any{"settings": map[string]any{"notify.email.smtp_host": "new.example.com", "new.setting": true}}
	c, w := newTestContextJSON(t, "PUT", "/api/v1/server/administration/settings", body)
	h.UpdateSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := (&model.SettingsModel{}).GetString("notify.email.smtp_host", ""); got != "new.example.com" {
		t.Errorf("notify.email.smtp_host = %q, want new value", got)
	}
	if got := (&model.SettingsModel{}).GetBool("new.setting", false); !got {
		t.Error("new.setting was not written as a boolean")
	}
}

func TestAdminSettingsHandlerRejectsRemovedGeoIPToggles(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	body := map[string]any{"settings": map[string]any{"geoip.enabled": false, "geoip.update_interval": 3600}}
	c, w := newTestContextJSON(t, "PUT", "/api/v1/server/administration/settings", body)
	h.UpdateSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200 with per-key rejection; body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "setting is not supported") {
		t.Fatalf("response does not report removed GeoIP settings: %s", w.Body.String())
	}
	settings := &model.SettingsModel{}
	for _, key := range []string{"geoip.enabled", "geoip.update_interval"} {
		if _, err := settings.GetSetting(key); err == nil {
			t.Errorf("removed setting %q was stored", key)
		}
	}
}

func TestAdminSettingsHandler_UpdateSettingsRejectsMalformedJSON(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	c, w := newTestContextJSON(t, "PUT", "/api/v1/server/administration/settings", "not json")
	h.UpdateSettings(w, c)
	if w.Code != 400 {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_UpdateSettingsRejectsUnknownRequestFields(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	c, w := newTestContextJSON(t, "PUT", "/api/v1/server/administration/settings", map[string]any{
		"settings":   map[string]any{"notify.email.smtp_host": "new.example.com"},
		"unexpected": true,
	})
	h.UpdateSettings(w, c)
	if w.Code != 400 {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_ImportRejectsUnknownRequestFields(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	c, w := newTestContextJSON(t, "POST", "/api/v1/server/administration/settings/import", map[string]any{
		"settings":   map[string]any{"notify.email.smtp_host": "imported.example.com"},
		"unexpected": true,
	})
	h.ImportSettings(w, c)
	if w.Code != 400 {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_UpdateSettingsRejectsMultipleJSONValues(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	c, w := newTestContextJSON(t, "PUT", "/api/v1/server/administration/settings", `{"settings":{}} {}`)
	h.UpdateSettings(w, c)
	if w.Code != 400 {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_ResetSettings(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	settings := &model.SettingsModel{}
	if err := settings.SetString("branding.title", "custom.value"); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("POST", "/api/v1/server/administration/settings/reset")
	h.ResetSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Branding.Title != "wthr" {
		t.Errorf("branding.title after reset = %q, want default %q", cfg.Server.Branding.Title, "wthr")
	}
}

func TestAdminSettingsHandler_ExportSettings(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	if err := (&model.SettingsModel{}).SetString("notify.email.smtp_host", "smtp.example.com"); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("GET", "/api/v1/server/administration/settings/export")
	h.ExportSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Disposition") == "" {
		t.Error("Content-Disposition header not set")
	}
}

func TestAdminSettingsHandler_ExportSettingsOmitsSecrets(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	const secret = "must-not-appear-in-export"
	if err := (&model.SettingsModel{}).SetString("db.password", secret); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("GET", "/api/v1/server/administration/settings/export")
	h.ExportSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var response route.AdminSettingsExportResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal export: %v", err)
	}
	if _, exists := response.Settings["db.password"]; exists {
		t.Fatal("export contains a secrets.yml-owned key")
	}
	if strings.Contains(w.Body.String(), secret) {
		t.Fatal("export contains the secret value")
	}
}

func TestAdminSettingsHandler_ImportSettings(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	body := map[string]any{"settings": map[string]any{"notify.email.smtp_host": "imported.example.com", "smtp.enabled": true}}
	c, w := newTestContextJSON(t, "POST", "/api/v1/server/administration/settings/import", body)
	h.ImportSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if got := (&model.SettingsModel{}).GetString("notify.email.smtp_host", ""); got != "imported.example.com" {
		t.Errorf("notify.email.smtp_host = %q, want imported value", got)
	}
}

func TestAdminSettingsHandler_ReloadConfig(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	c, w := newTestContext("POST", "/api/v1/server/administration/settings/reload")
	h.ReloadConfig(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminSettingsHandler_ResetUsesTypedDefaults(t *testing.T) {
	h, _ := newAdminSettingsTestHandler(t)
	settings := &model.SettingsModel{}
	if err := settings.SetJSON("geoip.deny_countries", []string{"US"}); err != nil {
		t.Fatal(err)
	}
	c, w := newTestContext("POST", "/api/v1/server/administration/settings/reset")
	h.ResetSettings(w, c)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	cfg, err := config.CurrentConfig()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Server.GeoIP.DenyCountries) != 0 {
		t.Errorf("reset retained custom typed GeoIP defaults: %v", cfg.Server.GeoIP.DenyCountries)
	}
}
