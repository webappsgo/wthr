package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestSettingsFormControlsGroupAndHideSecrets(t *testing.T) {
	rows := []settingsRow{
		{key: "server.mode", value: "debug", typ: "string"},
		{key: "server.enabled", value: "true", typ: "boolean"},
		{key: "server.secret_token", value: "never-show", typ: "string"},
		{key: "server.limit", value: "5", typ: "number"},
		{key: "server.policy_text", value: "policy", typ: "string"},
	}
	sections := buildSettingsSections(rows)
	if len(sections) != 1 || sections[0].ID != "server" || sections[0].Title != "Server" || len(sections[0].Fields) != len(rows) {
		t.Fatalf("settings sections = %#v", sections)
	}
	controls := map[string]settingsFormField{}
	for _, field := range sections[0].Fields {
		controls[field.Key] = field
	}
	if controls["server.mode"].Control != "select" || controls["server.mode"].Options[2] != "debug" {
		t.Errorf("mode field = %#v", controls["server.mode"])
	}
	if controls["server.enabled"].Control != "toggle" || !controls["server.enabled"].Checked {
		t.Errorf("enabled field = %#v", controls["server.enabled"])
	}
	if controls["server.secret_token"].Control != "password" || !controls["server.secret_token"].Secret || controls["server.secret_token"].Value != "" {
		t.Errorf("secret field = %#v", controls["server.secret_token"])
	}
	if controls["server.limit"].Control != "number" || controls["server.policy_text"].Control != "textarea" {
		t.Errorf("number/textarea controls = %#v / %#v", controls["server.limit"], controls["server.policy_text"])
	}
}

func TestSettingsFormRenderAndSaveUsesPRG(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  mode: production\n  admin_path: administration\n  enabled: true\n  secret_token: original-secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedTemplate, renderedData = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	h := &AdminHandler{}
	pageRequest, pageResponse := newTestContext(http.MethodGet, "/server/administration/settings?section=server")
	h.ShowSettingsForm(pageResponse, pageRequest)
	sections, ok := renderedData["sections"].([]settingsFormSection)
	if pageResponse.Code != http.StatusOK || renderedTemplate != "admin/admin_settings_form.tmpl" || !ok || renderedData["selected"] != "server" || len(sections) != 1 {
		t.Fatalf("settings form status=%d template=%q data=%#v", pageResponse.Code, renderedTemplate, renderedData)
	}
	for _, field := range sections[0].Fields {
		if field.Key == "server.secret_token" && (field.Value != "" || !field.Secret) {
			t.Fatalf("settings page exposed a secret: %#v", field)
		}
	}

	form := url.Values{"section": {"server"}, "server.mode": {"development"}, "server.enabled": {"false"}, "server.secret_token": {""}}
	saveRequest := httptest.NewRequest(http.MethodPost, "/server/administration/settings", strings.NewReader(form.Encode()))
	saveRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveResponse := httptest.NewRecorder()
	h.SaveSettingsForm(saveResponse, saveRequest)
	if saveResponse.Code != http.StatusSeeOther || saveResponse.Header().Get("Location") != "/server/administration/settings?section=server" {
		t.Fatalf("save response status=%d location=%q", saveResponse.Code, saveResponse.Header().Get("Location"))
	}
	for key, want := range map[string]string{"server.mode": "development", "server.enabled": "false", "server.secret_token": "original-secret"} {
		value, exists, err := config.ReadSetting(key)
		if err != nil || !exists || fmt.Sprint(value) != want {
			t.Errorf("saved setting %q = %v (exists=%t err=%v), want %q", key, value, exists, err, want)
		}
	}
}
