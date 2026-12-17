package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestShowBlocklistsRendersValidAndInvalidIPChecks(t *testing.T) {
	handler := &AdminBlocklistHandler{Manager: service.NewBlocklistManager(t.TempDir(), config.BlocklistConfig{Enabled: true})}
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedTemplate = name
		renderedData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, test := range []struct {
		name    string
		address string
		valid   bool
	}{
		{name: "valid IP", address: "198.51.100.7", valid: true},
		{name: "invalid IP", address: "not-an-ip"},
	} {
		t.Run(test.name, func(t *testing.T) {
			renderedTemplate = ""
			renderedData = nil
			request := httptest.NewRequest(http.MethodGet, "/server/admin/network/blocklists?ip="+test.address, nil)
			response := httptest.NewRecorder()
			handler.ShowBlocklists(response, request)
			if response.Code != http.StatusOK || renderedTemplate != "admin/admin_blocklists.tmpl" {
				t.Fatalf("response = %d %q, want 200 admin/admin_blocklists.tmpl", response.Code, renderedTemplate)
			}
			if test.valid {
				checked, ok := renderedData["Checked"].(map[string]interface{})
				if !ok || checked["IP"] != test.address || checked["Blocked"] != false {
					t.Errorf("valid checked result = %#v", renderedData["Checked"])
				}
			} else {
				checked, ok := renderedData["Checked"].(map[string]string)
				if !ok || checked["Error"] != "invalid" {
					t.Errorf("invalid checked result = %#v", renderedData["Checked"])
				}
			}
		})
	}
}
