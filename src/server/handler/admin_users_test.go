package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/middleware"
)

// TestAdminUsersHandler_ShowUserSettings covers the trivial HTML render
// path. No auth/data gating exists on this handler.
func TestAdminUsersHandler_ShowUserSettings(t *testing.T) {
	h := &AdminUsersHandler{}
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	c, w := newTestContext(http.MethodGet, "/server/administration/users/settings")
	h.ShowUserSettings(w, c)
	if w.Code != http.StatusOK || renderedTemplate != "admin/admin_users.tmpl" {
		t.Fatalf("status/template = %d/%q, want 200/admin/admin_users.tmpl", w.Code, renderedTemplate)
	}
}

func TestAdminUsersHandler_ShowUserSettingsIncludesUsernameBlocklistExtra(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	if err := os.WriteFile(h.ConfigPath, []byte("user:\n  username_blocklist_extra:\n    - custom-name\n    - foo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previousRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	c, w := newTestContext(http.MethodGet, "/server/administration/users/settings")
	h.ShowUserSettings(w, c)
	settings, ok := rendered["settings"].(map[string]interface{})
	if w.Code != http.StatusOK || !ok || settings["username_blocklist_extra"] != "custom-name\nfoo" {
		t.Fatalf("settings render = %#v, want normalized extra username blocklist", rendered)
	}
}

// newAdminUsersTestHandler writes a minimal valid server.yml to a scratch
// temp dir (never the project tree, per testing-rules.md) and returns a
// handler pointed at it.
func newAdminUsersTestHandler(t *testing.T) *AdminUsersHandler {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(path, []byte("user:\n  enabled: false\n"), 0644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return &AdminUsersHandler{ConfigPath: path}
}

// TestAdminUsersHandler_UpdateUserSettings_Success covers the accepted
// registration-mode value "private" and verifies the YAML file is actually
// updated on disk.
func TestAdminUsersHandler_UpdateUserSettings_Success(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	body := map[string]interface{}{
		"enabled":           true,
		"registration_mode": "private",
		"registration_require_email_verification": true,
		"username_blocklist_extra":                []string{" @Custom-Name ", "custom-name", "Ｆｏｏ"},
	}
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", body)
	h.UpdateUserSettings(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	data, err := os.ReadFile(h.ConfigPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if !strings.Contains(string(data), "enabled: true") {
		t.Errorf("config not updated on disk: %s", data)
	}
	if !strings.Contains(string(data), "username_blocklist_extra:") || !strings.Contains(string(data), "- custom-name") || !strings.Contains(string(data), "- foo") {
		t.Errorf("normalized username blocklist extras were not persisted: %s", data)
	}
}

// TestAdminUsersHandler_UpdateUserSettings_InvalidMode covers the
// validation-error path for a garbage registration mode.
func TestAdminUsersHandler_UpdateUserSettings_InvalidMode(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	body := map[string]interface{}{"registration_mode": "nonsense"}
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", body)
	h.UpdateUserSettings(w, c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

// TestAdminUsersHandler_UpdateUserSettings_MalformedJSON covers the empty
// / malformed request body edge case.
func TestAdminUsersHandler_UpdateUserSettings_MalformedJSON(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", "not json")
	h.UpdateUserSettings(w, c)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminUsersHandler_UpdateUserSettingsRejectsUnknownFields(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", map[string]interface{}{
		"registration_mode": "private",
		"password":          "must-not-be-accepted",
	})
	h.UpdateUserSettings(w, c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

func TestAdminUsersHandler_UpdateUserSettingsRejectsMultipleJSONValues(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", `{"registration_mode":"private"} {}`)
	h.UpdateUserSettings(w, c)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
	}
}

// TestAdminUsersHandler_UpdateUserSettings_MissingConfigFile covers the
// DB/IO-error path: ConfigPath points at a nonexistent file.
func TestAdminUsersHandler_UpdateUserSettings_MissingConfigFile(t *testing.T) {
	h := &AdminUsersHandler{ConfigPath: filepath.Join(t.TempDir(), "does-not-exist.yml")}
	body := map[string]interface{}{"registration_mode": "open"}
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", body)
	h.UpdateUserSettings(w, c)

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
	}
}

// TestAdminUsersHandler_UpdateUserSettings_OpenModeAccepted verifies the
// AI.md requirements default registration mode "open" is accepted and persisted.
func TestAdminUsersHandler_UpdateUserSettings_OpenModeAccepted(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	body := map[string]interface{}{"registration_mode": "open"}
	c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", body)
	h.UpdateUserSettings(w, c)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for registration_mode=\"open\"; body=%s", w.Code, w.Body.String())
	}
}

// TestAdminUsersHandler_UpdateUserSettings_LegacyModesRejected verifies the
// modes AI.md requirements does not define (invite, admin_only, disabled) are
// rejected with 400 rather than silently persisted.
func TestAdminUsersHandler_UpdateUserSettings_LegacyModesRejected(t *testing.T) {
	for _, mode := range []string{"invite", "admin_only", "disabled"} {
		t.Run(mode, func(t *testing.T) {
			h := newAdminUsersTestHandler(t)
			body := map[string]interface{}{"registration_mode": mode}
			c, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users/settings", body)
			h.UpdateUserSettings(w, c)

			if w.Code != http.StatusBadRequest {
				t.Errorf("status = %d, want 400 for undefined mode %q; body=%s", w.Code, mode, w.Body.String())
			}
		})
	}
}

func TestAdminUsersHandler_UpdateUserSettingsFormReadsHiddenCheckboxValues(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	form := url.Values{
		"enabled":           {"0", "1"},
		"registration_mode": {"private"},
		"registration_require_email_verification": {"0", "1"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/users/settings", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.UpdateUserSettingsForm(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	data, err := os.ReadFile(h.ConfigPath)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	for _, expected := range []string{"enabled: true", "require_email_verification: true", "mode: private"} {
		if !strings.Contains(string(data), expected) {
			t.Errorf("config does not contain %q: %s", expected, data)
		}
	}
}

func TestAdminUsersHandler_UpdateUserSettingsFormSavesUsernameBlocklistExtra(t *testing.T) {
	h := newAdminUsersTestHandler(t)
	form := url.Values{
		"registration_mode":        {"private"},
		"username_blocklist_extra": {" @Custom-Name \ncustom-name\nＦｏｏ"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/users/settings", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.UpdateUserSettingsForm(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	data, err := os.ReadFile(h.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(data), "- custom-name") != 1 || !strings.Contains(string(data), "- foo") {
		t.Fatalf("normalized username blocklist extras were not saved once: %s", data)
	}
}
