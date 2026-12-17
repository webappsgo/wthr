package handler

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestClearSiteDataSwitchesDefaultOnAndCanBeDisabled(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	if !cfg.Web.Headers.ClearSiteDataOnLogout || !cfg.Web.Headers.ClearSiteDataOnAccountDelete || !cfg.Web.Headers.ClearSiteDataOnConsentWithdrawal {
		t.Fatal("Clear-Site-Data switches must default to true")
	}
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	checks := []struct {
		name string
		set  func(bool)
		emit func(http.ResponseWriter)
	}{
		{name: "logout", set: func(enabled bool) { cfg.Web.Headers.ClearSiteDataOnLogout = enabled }, emit: clearSiteDataOnLogout},
		{name: "account deletion", set: func(enabled bool) { cfg.Web.Headers.ClearSiteDataOnAccountDelete = enabled }, emit: clearSiteDataOnAccountDelete},
		{name: "consent withdrawal", set: func(enabled bool) { cfg.Web.Headers.ClearSiteDataOnConsentWithdrawal = enabled }, emit: clearSiteDataOnConsentWithdrawal},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			check.set(true)
			response := httptest.NewRecorder()
			check.emit(response)
			if got := response.Header().Get("Clear-Site-Data"); got != `"cache", "storage"` {
				t.Fatalf("enabled header = %q", got)
			}
			check.set(false)
			key := map[string]string{
				"logout":             "web.headers.clear_site_data_on_logout",
				"account deletion":   "web.headers.clear_site_data_on_account_delete",
				"consent withdrawal": "web.headers.clear_site_data_on_consent_withdrawal",
			}[check.name]
			if err := config.WriteSetting(key, false); err != nil {
				t.Fatalf("persist false switch: %v", err)
			}
			response = httptest.NewRecorder()
			check.emit(response)
			if got := response.Header().Get("Clear-Site-Data"); got != "" {
				t.Fatalf("disabled header = %q", got)
			}
		})
	}
}

func TestTokenRevocationExecutionContextSwitchDefaultsOff(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	clearSiteDataOnTokenRevocation(response)
	if got := response.Header().Get("Clear-Site-Data"); got != "" {
		t.Fatalf("default header = %q, want omitted", got)
	}
	if err := config.WriteSetting("web.headers.clear_site_data_execution_contexts", true); err != nil {
		t.Fatalf("enable execution context clearing: %v", err)
	}
	response = httptest.NewRecorder()
	clearSiteDataOnTokenRevocation(response)
	if got := response.Header().Get("Clear-Site-Data"); got != `"cache", "storage", "executionContexts"` {
		t.Fatalf("enabled header = %q", got)
	}
}
