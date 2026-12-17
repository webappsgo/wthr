package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/middleware"
)

func TestSchedulerPageStatus(t *testing.T) {
	success := &scheduler.TaskRun{Status: "success"}
	failed := &scheduler.TaskRun{Status: "failed"}
	cases := []struct {
		name string
		info scheduler.TaskInfo
		want string
	}{
		{"running wins over everything", scheduler.TaskInfo{Running: true, Enabled: false}, "running"},
		{"disabled", scheduler.TaskInfo{Enabled: false, LastRun: success}, "disabled"},
		{"pending before the first run", scheduler.TaskInfo{Enabled: true}, "pending"},
		{"success", scheduler.TaskInfo{Enabled: true, LastRun: success}, "success"},
		{"failed", scheduler.TaskInfo{Enabled: true, LastRun: failed}, "failed"},
	}
	for _, c := range cases {
		if got := schedulerPageStatus(c.info); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestSchedulerLocationFallsBackToUTC(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	if got := schedulerLocation(); got != time.UTC {
		t.Errorf("without a config the zone must be UTC, got %s", got)
	}

	cfg := &config.AppConfig{}
	cfg.Server.Scheduler = config.DefaultSchedulerConfig()
	cfg.Server.Scheduler.Timezone = "Asia/Tokyo"
	config.SetGlobalConfig(cfg)
	if got := schedulerLocation(); got.String() != "Asia/Tokyo" {
		t.Errorf("configured zone not used, got %s", got)
	}
}

func TestSchedulerPageRowsEmpty(t *testing.T) {
	h := NewSchedulerHandler(scheduler.NewScheduler(nil))
	rows, err := h.schedulerPageRows(time.UTC)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rows) != 0 {
		t.Errorf("expected no rows, got %d", len(rows))
	}
}

// schedulerFormRequest builds a POST to the scheduler page with form values.
func schedulerFormRequest(values url.Values) (*http.Request, *httptest.ResponseRecorder) {
	req := httptest.NewRequest(http.MethodPost, "/server/administration/scheduler", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req, httptest.NewRecorder()
}

func withSchedulerConfig(t *testing.T) {
	t.Helper()
	t.Setenv("CONFIG_DIR", t.TempDir())
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Scheduler = config.DefaultSchedulerConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

func TestSchedulerSubmitPageRendersRefusalsAndRedirectsOnSuccess(t *testing.T) {
	withSchedulerConfig(t)
	h := NewSchedulerHandler(scheduler.NewScheduler(nil))
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedTemplate, renderedData = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	cases := []struct {
		name   string
		values url.Values
		status int
	}{
		{"unknown action", url.Values{"action": {"explode"}}, http.StatusBadRequest},
		{"unlisted task action rejected", url.Values{"action": {"run"}, "task": {"nope"}}, http.StatusUnprocessableEntity},
		{"unlisted fields rejected", url.Values{"action": {"settings"}, "timezone": {"UTC"}, "catch_up_window": {"1h"}, "extra": {"value"}}, http.StatusUnprocessableEntity},
		{"invalid settings", url.Values{"action": {"settings"}, "timezone": {"Not/AZone"}, "catch_up_window": {"1h"}}, http.StatusBadRequest},
		{"valid settings", url.Values{"action": {"settings"}, "timezone": {"UTC"}, "catch_up_window": {"2h"}}, http.StatusSeeOther},
	}
	for _, c := range cases {
		req, w := schedulerFormRequest(c.values)
		h.SubmitPage(w, req)

		if w.Code != c.status {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.status)
		}
		if c.status == http.StatusSeeOther {
			if loc := w.Header().Get("Location"); loc != "/server/administration/scheduler" {
				t.Errorf("%s: success redirected to %q", c.name, loc)
			}
		} else if w.Header().Get("Location") != "" {
			t.Errorf("%s: refusal redirected to %q", c.name, w.Header().Get("Location"))
		}
		if c.name == "invalid settings" && (renderedTemplate != "admin/admin_scheduler.tmpl" || renderedData["form_timezone"] != "Not/AZone" || renderedData["form_catch_up"] != "1h" || renderedData["form_error"] == "") {
			t.Errorf("refusal did not preserve safe settings in same page: template=%q data=%#v", renderedTemplate, renderedData)
		}
	}

	if got := config.GetGlobalConfig().Server.Scheduler.Timezone; got != "UTC" {
		t.Errorf("valid settings must be applied, timezone = %q", got)
	}
}

func TestSchedulerSubmitTaskFormOnlyAcceptsSchedule(t *testing.T) {
	withSchedulerConfig(t)
	setGlobalTestDualDB(t, newTestServerDB(t), newTestUsersDB(t))
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	s := scheduler.NewScheduler(nil)
	if err := s.AddTask("geoip_update", "0 3 * * 0", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	h := NewSchedulerHandler(s)

	req, w := schedulerFormRequest(url.Values{"schedule": {"0 4 * * 1"}})
	req = setURLParam(req, "id", "geoip_update")
	h.SubmitTaskForm(w, req)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/administration/scheduler/geoip_update" {
		t.Fatalf("schedule update response=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	if got := config.GetGlobalConfig().Server.Scheduler.Tasks["geoip_update"].Schedule; got != "0 4 * * 1" {
		t.Fatalf("saved schedule = %q, want 0 4 * * 1", got)
	}

	bad, response := schedulerFormRequest(url.Values{"schedule": {"0 4 * * 1"}, "enabled": {"true"}})
	bad = setURLParam(bad, "id", "geoip_update")
	h.SubmitTaskForm(response, bad)
	if response.Code != http.StatusBadRequest || response.Header().Get("Location") != "" || config.GetGlobalConfig().Server.Scheduler.Tasks["geoip_update"].Schedule != "0 4 * * 1" {
		t.Fatalf("extra task form field response=%d", response.Code)
	}
}

func TestSchedulerTemplatesUseOnlyRegisteredActionPaths(t *testing.T) {
	overview, err := os.ReadFile(filepath.Join("..", "template", "admin", "admin_scheduler.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	detail, err := os.ReadFile(filepath.Join("..", "template", "admin", "admin_scheduler_task.tmpl"))
	if err != nil {
		t.Fatal(err)
	}
	for _, template := range []string{string(overview), string(detail)} {
		for _, action := range []string{"/run", "/enable", "/disable"} {
			if !strings.Contains(template, "scheduler/%s"+action) {
				t.Errorf("scheduler template lacks registered action %s", action)
			}
		}
	}
	if !strings.Contains(string(detail), `name="schedule"`) || strings.Contains(string(detail), `name="retry_on_fail"`) || strings.Contains(string(detail), `name="timeout"`) {
		t.Fatal("task detail form does not match the schedule-only HTML action contract")
	}
}
