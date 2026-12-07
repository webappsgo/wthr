package handler

import (
	"net/http"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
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

func TestPatchUpdateSettingsValidatesAndPersists(t *testing.T) {
	setupAdminContentConfig(t)
	r, w := adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/update", map[string]any{"update": map[string]any{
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
	update := config.GetGlobalConfig().Server.Update
	if update.Branch != "beta" || !update.AutoInstall || update.DeferDays != 7 || update.CLIMinVersion != "20261206120000-beta" || update.AgentMinVersion != "20261206120000-beta" {
		t.Fatalf("update settings = %#v, want the requested update policy", update)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/update", map[string]any{"update": map[string]any{"unknown": true}})
	PatchUpdateSettings(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown update setting status = %d, want 400", w.Code)
	}

	r, w = adminContentJSONRequest(t, http.MethodPatch, "/api/v1/server/administration/update", map[string]any{"update": map[string]any{"branch": "stable", "cli_min_version": "20261206120000-beta"}})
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
