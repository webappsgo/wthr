package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/util"
)

func TestValidChannelVersion(t *testing.T) {
	for _, test := range []struct {
		branch  string
		version string
		valid   bool
	}{
		{branch: "stable", version: "1.2.3", valid: true},
		{branch: "stable", version: "01.2.3"},
		{branch: "stable", version: "20261206120000-beta"},
		{branch: "beta", version: "20261206120000-beta", valid: true},
		{branch: "beta", version: "20261306120000-beta"},
		{branch: "devel", version: "20261206120000-beta", valid: true},
		{branch: "unknown", version: "1.2.3"},
	} {
		t.Run(test.branch+"/"+test.version, func(t *testing.T) {
			if got := validChannelVersion(test.branch, test.version); got != test.valid {
				t.Fatalf("validChannelVersion(%q, %q) = %t, want %t", test.branch, test.version, got, test.valid)
			}
		})
	}
}

func TestUpdateSettingsFormPersistsCanonicalFields(t *testing.T) {
	setupAdminContentConfig(t)
	form := url.Values{
		"update.branch":            {"beta"},
		"update.auto_install":      {"true"},
		"update.defer_days":        {"7"},
		"update.cli_min_version":   {"20261206120000-beta"},
		"update.agent_min_version": {"20261206120000-beta"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/updates", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	UpdateSettings(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/administration/updates" {
		t.Fatalf("UpdateSettings() = %d location %q", w.Code, w.Header().Get("Location"))
	}
	got := config.GetGlobalConfig().Server.Update
	if got.Branch != "beta" || !got.AutoInstall || got.DeferDays != 7 || got.CLIMinVersion != "20261206120000-beta" || got.AgentMinVersion != "20261206120000-beta" {
		t.Fatalf("saved update settings = %#v", got)
	}
}

func TestUpdateSettingsFormRejectsInvalidOrDuplicateFields(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		w.WriteHeader(status)
		if data["form_error"] != nil {
			_, _ = w.Write([]byte(`<div class="alert-error">refused</div>`))
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	for name, values := range map[string]url.Values{
		"invalid checkbox": {
			"update.branch": {"stable"}, "update.auto_install": {"yes"}, "update.defer_days": {"0"},
			"update.cli_min_version": {""}, "update.agent_min_version": {""},
		},
		"duplicate channel": {
			"update.branch": {"stable", "beta"}, "update.auto_install": {"false"}, "update.defer_days": {"0"},
			"update.cli_min_version": {""}, "update.agent_min_version": {""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			setupAdminContentConfig(t)
			r := httptest.NewRequest(http.MethodPost, "/server/administration/updates", strings.NewReader(values.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			UpdateSettings(w, r)
			if (w.Code != http.StatusBadRequest && w.Code != http.StatusUnprocessableEntity) || config.GetGlobalConfig().Server.Update.Branch != "stable" {
				t.Fatalf("invalid settings response=%d config=%#v", w.Code, config.GetGlobalConfig().Server.Update)
			}
			if !strings.Contains(w.Body.String(), "alert-error") {
				t.Fatalf("refusal did not render an inline error: %s", w.Body.String())
			}
		})
	}
}

func TestRestartServerAPIRequiresTypedConfirmationAndSupervisor(t *testing.T) {
	previousContainerCheck := util.IsContainer
	util.IsContainer = func() bool { return true }
	t.Cleanup(func() { util.IsContainer = previousContainerCheck })
	previousRestartHandler := updateRestartHandler
	requested := false
	updateRestartHandler = func() { requested = true }
	t.Cleanup(func() { updateRestartHandler = previousRestartHandler })

	r, w := adminContentJSONRequest(t, http.MethodPost, "/api/v1/server/administration/restart", map[string]string{"confirm": "no"})
	RestartServerAPI(w, r)
	if w.Code != http.StatusUnprocessableEntity || requested {
		t.Fatalf("invalid confirmation status=%d requested=%t body=%s", w.Code, requested, w.Body.String())
	}

	r, w = adminContentJSONRequest(t, http.MethodPost, "/api/v1/server/administration/restart", map[string]string{"confirm": "RESTART"})
	RestartServerAPI(w, r)
	if w.Code != http.StatusAccepted || !requested || !strings.Contains(w.Body.String(), `"restarting": true`) {
		t.Fatalf("valid restart status=%d requested=%t body=%s", w.Code, requested, w.Body.String())
	}
}

func TestPatchUpdateSettingsValidatesAndPersists(t *testing.T) {
	setupAdminContentConfig(t)
	r, w := adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/updates", map[string]any{"update": map[string]any{
		"branch":            "beta",
		"auto_install":      true,
		"defer_days":        7,
		"cli_min_version":   "20261206120000-beta",
		"agent_min_version": "20261206120000-beta",
	}})
	PatchUpdateSettings(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PatchUpdateSettings() = %d %s", w.Code, w.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Settings struct {
				Update struct {
					Branch string `json:"branch"`
				} `json:"update"`
			} `json:"settings"`
			Current string `json:"current"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("PatchUpdateSettings() returned invalid JSON: %v", err)
	}
	if !response.OK || response.Data.Settings.Update.Branch != "beta" || response.Data.Current != "" {
		t.Fatalf("PatchUpdateSettings() data = %#v, want only updated settings", response.Data)
	}
	update := config.GetGlobalConfig().Server.Update
	if update.Branch != "beta" || !update.AutoInstall || update.DeferDays != 7 || update.CLIMinVersion != "20261206120000-beta" || update.AgentMinVersion != "20261206120000-beta" {
		t.Fatalf("update settings = %#v, want the requested update policy", update)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/updates", map[string]any{"update": map[string]any{"unknown": true}})
	PatchUpdateSettings(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown update setting status = %d, want 400", w.Code)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/updates", map[string]any{"update": map[string]any{"branch": "stable", "cli_min_version": "20261206120000-beta"}})
	PatchUpdateSettings(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid stable version status = %d, want 400", w.Code)
	}
}

func TestPersistUpdateCheckRequiresStore(t *testing.T) {
	if err := PersistUpdateCheck(nil, "stable", "1.0.0", "1.0.1", true, time.Now()); err == nil {
		t.Fatal("PersistUpdateCheck accepted a missing server store")
	}
}
