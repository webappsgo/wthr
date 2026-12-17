package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestExportAdminSystemInfoProvidesSafeRuntimeDocument(t *testing.T) {
	w := httptest.NewRecorder()
	ExportAdminSystemInfo(w, httptest.NewRequest(http.MethodGet, "/system-info", nil))
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Content-Disposition") == "" {
		t.Fatalf("export response headers/status = %d %v", w.Code, w.Header())
	}
	var data map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	for _, key := range []string{"version", "go_version", "hostname", "uptime", "memory_alloc"} {
		if _, ok := data[key]; !ok {
			t.Errorf("system info missing %q", key)
		}
	}
}

func TestAdminPagesRenderSystemMetricsRateLimitsTrackingAndScheduler(t *testing.T) {
	setupAdminContentConfig(t)
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	tests := []struct {
		name string
		call func(http.ResponseWriter, *http.Request)
		want string
	}{
		{"system", ShowAdminSystemInfo, "admin/admin_system.tmpl"},
		{"metrics", ShowAdminMetricsPage, "admin/admin_metrics.tmpl"},
		{"rate limits", ShowAdminRateLimitPage, "admin/admin_ratelimit.tmpl"},
		{"tracking", ShowAdminTrackingPage, "admin/admin_tracking.tmpl"},
		{"backup", ShowBackupAdminPage, "admin/admin_backup_enhanced.tmpl"},
		{"i2p", NewI2PAdminHandler(nil, nil, "").ShowI2PSettings, "admin/admin_i2p.tmpl"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			test.call(response, httptest.NewRequest(http.MethodGet, "/server/administration", nil))
			if response.Code != http.StatusOK || renderedTemplate != test.want {
				t.Fatalf("page response = %d %q, want 200 %q", response.Code, renderedTemplate, test.want)
			}
		})
	}

	schedulerHandler := NewSchedulerHandler(scheduler.NewScheduler(nil))
	response := httptest.NewRecorder()
	schedulerHandler.ShowPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/scheduler", nil))
	if response.Code != http.StatusOK || renderedTemplate != "admin/admin_scheduler.tmpl" {
		t.Fatalf("scheduler page response = %d %q", response.Code, renderedTemplate)
	}
}
