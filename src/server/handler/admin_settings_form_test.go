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
	if len(sections) != 1 || sections[0].ID != "general" || sections[0].Title != "general" || len(sections[0].Fields) != len(rows) {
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

func TestSettingsFormSectionsMatchConfiguredFeatureGroups(t *testing.T) {
	sections := buildSettingsSections([]settingsRow{
		{key: "limit.max_body_size", value: "10MB", typ: "string"},
		{key: "limit.read.requests", value: "120", typ: "number"},
		{key: "proxy.trusted", value: "[]", typ: "json"},
		{key: "compression.enabled", value: "true", typ: "boolean"},
		{key: "session.same_site", value: "strict", typ: "string"},
		{key: "i18n.default_language", value: "en", typ: "string"},
		{key: "cache.prefix", value: "wthr:", typ: "string"},
	})
	got := make(map[string][]string)
	for _, section := range sections {
		for _, field := range section.Fields {
			got[section.ID] = append(got[section.ID], field.Key)
		}
	}
	for _, id := range []string{"request-limits", "rate-limiting", "trusted-proxies", "compression", "session", "i18n", "cache"} {
		if len(got[id]) == 0 {
			t.Errorf("settings section %q is missing", id)
		}
	}
	if got["request-limits"][0] != "limit.max_body_size" || got["rate-limiting"][0] != "limit.read.requests" || got["trusted-proxies"][0] != "proxy.trusted" {
		t.Errorf("settings keys assigned to the wrong sections: %#v", got)
	}
}

func TestServerSettingsSeparateGeneralAndProcessSections(t *testing.T) {
	sections := buildSettingsSections([]settingsRow{
		{key: "server.port", value: "64580", typ: "string"},
		{key: "server.mode", value: "production", typ: "string"},
		{key: "server.daemonize", value: "false", typ: "boolean"},
		{key: "server.pid", value: "true", typ: "boolean"},
	})
	if len(sections) != 2 || sections[0].ID != "general" || sections[1].ID != "process" {
		t.Fatalf("server settings sections = %#v", sections)
	}
	if len(sections[0].Fields) != 2 || len(sections[1].Fields) != 2 {
		t.Fatalf("server settings fields are assigned to the wrong section: %#v", sections)
	}
}

func TestServerSettingsUseLocalizedLabelsHelpAndRestartState(t *testing.T) {
	r, _ := newTestContext(http.MethodGet, "/server/administration/settings")
	sections := buildSettingsSections([]settingsRow{
		{key: "server.port", value: "64580", typ: "string"},
		{key: "server.fqdn", value: "", typ: "string"},
	})
	localizeServerSettings(r, sections)
	fields := make(map[string]settingsFormField)
	for _, section := range sections {
		for _, field := range section.Fields {
			fields[field.Key] = field
		}
	}
	if fields["server.port"].Label != Translate(r, "admin.settings.server_port_label") || fields["server.port"].Description == "" || !fields["server.port"].Restart {
		t.Errorf("port field metadata = %#v", fields["server.port"])
	}
	if fields["server.fqdn"].Description == "" || fields["server.fqdn"].Restart {
		t.Errorf("FQDN field metadata = %#v", fields["server.fqdn"])
	}
}

func TestSettingsFormRenderAndSaveUsesPRG(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  mode: production\n  admin_path: administration\n"), 0600); err != nil {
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
	pageRequest, pageResponse := newTestContext(http.MethodGet, "/server/administration/settings?section=general")
	h.ShowSettingsForm(pageResponse, pageRequest)
	sections, ok := renderedData["sections"].([]settingsFormSection)
	if pageResponse.Code != http.StatusOK || renderedTemplate != "admin/admin_settings_form.tmpl" || !ok || renderedData["selected"] != "general" || len(sections) != 2 {
		t.Fatalf("settings form status=%d template=%q data=%#v", pageResponse.Code, renderedTemplate, renderedData)
	}
	if sections[1].ID != "cache" || sections[1].Title == "" {
		t.Fatalf("cache settings section is not reachable: %#v", sections)
	}
	cacheView, ok := renderedData["cache_config"].(map[string]interface{})
	if !ok || cacheView["url_configured"] != false || cacheView["username_configured"] != false || cacheView["password_configured"] != false {
		t.Fatalf("cache view must expose configuration state without credentials: %#v", renderedData["cache_config"])
	}
	templateBytes, err := os.ReadFile(filepath.Join("..", "template", "admin", "admin_settings_form.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	pageTemplate := string(templateBytes)
	for _, expected := range []string{`action="{{path (printf "%s/settings/cache" $ap)}}"`, `name="url" value=""`, `name="username" value=""`, `name="password" value=""`, `name="prefix"`, `name="ttl"`, `name="cluster_nodes"`} {
		if !strings.Contains(pageTemplate, expected) {
			t.Errorf("settings page cache form lacks %q", expected)
		}
	}
	form := url.Values{"section": {"general"}, "server.mode": {"development"}, "server.admin_path": {"ops"}}
	saveRequest := httptest.NewRequest(http.MethodPost, "/server/administration/settings", strings.NewReader(form.Encode()))
	saveRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	saveResponse := httptest.NewRecorder()
	h.SaveSettingsForm(saveResponse, saveRequest)
	if saveResponse.Code != http.StatusSeeOther || saveResponse.Header().Get("Location") != "/server/administration/settings?section=general" {
		t.Fatalf("save response status=%d location=%q", saveResponse.Code, saveResponse.Header().Get("Location"))
	}
	for key, want := range map[string]string{"server.mode": "development", "server.admin_path": "ops"} {
		value, exists, err := config.ReadSetting(key)
		if err != nil || !exists || fmt.Sprint(value) != want {
			t.Errorf("saved setting %q = %v (exists=%t err=%v), want %q", key, value, exists, err, want)
		}
	}
}
