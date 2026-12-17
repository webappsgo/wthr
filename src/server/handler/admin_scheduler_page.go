package handler

import (
	"net/http"
	"net/url"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/middleware"
)

// schedulerTimeLayout is how the scheduler page prints a run time: the date, the
// time and the zone abbreviation, in the configured scheduler timezone.
const schedulerTimeLayout = "2006-01-02 15:04:05 MST"

// schedulerPageRow is one line of the task list on the admin scheduler page.
type schedulerPageRow struct {
	Name         string
	Schedule     string
	Enabled      bool
	Critical     bool
	Global       bool
	Status       string
	LastRun      string
	LastDuration string
	NextRun      string
	RunCount     int
	FailCount    int
}

// schedulerPageTimezones are the zones offered as suggestions; any IANA zone is accepted.
var schedulerPageTimezones = []string{
	"America/New_York", "America/Chicago", "America/Denver", "America/Los_Angeles",
	"UTC", "Europe/London", "Europe/Paris", "Europe/Berlin", "Asia/Tokyo",
	"Asia/Shanghai", "Australia/Sydney",
}

// schedulerPageStatus maps a task's live state onto the AI.md requirements legend:
// running, success, failed, pending or disabled.
func schedulerPageStatus(info scheduler.TaskInfo) string {
	switch {
	case info.Running:
		return "running"
	case !info.Enabled:
		return "disabled"
	case info.LastRun == nil:
		return "pending"
	case info.LastRun.Status == "success":
		return "success"
	default:
		return "failed"
	}
}

// schedulerPageRows builds the task list rows in task-name order.
func (h *SchedulerHandler) schedulerPageRows(loc *time.Location) ([]schedulerPageRow, error) {
	infos, err := h.Scheduler.GetAllTaskInfo()
	if err != nil {
		return nil, err
	}

	rows := make([]schedulerPageRow, 0, len(infos))
	for _, info := range infos {
		view := h.buildSchedulerTaskView(info, nil)
		row := schedulerPageRow{
			Name:      info.Name,
			Schedule:  info.Schedule,
			Enabled:   info.Enabled,
			Critical:  view.Critical,
			Global:    view.Global,
			Status:    schedulerPageStatus(info),
			RunCount:  info.RunCount,
			FailCount: info.ErrorCount,
		}
		if info.LastRun != nil {
			row.LastRun = info.LastRun.StartTime.In(loc).Format(schedulerTimeLayout)
			row.LastDuration = (time.Duration(info.LastRun.Duration) * time.Millisecond).String()
		}
		if info.NextRun != nil {
			row.NextRun = info.NextRun.In(loc).Format(schedulerTimeLayout)
		}
		rows = append(rows, row)
	}

	// stable alphabetical order so the list does not reshuffle between loads
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j].Name < rows[j-1].Name; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	return rows, nil
}

// schedulerLocation returns the configured scheduler timezone for display.
func schedulerLocation() *time.Location {
	if cfg := config.GetGlobalConfig(); cfg != nil {
		return cfg.Server.Scheduler.SchedulerLocation()
	}
	return time.UTC
}

// ShowPage renders the admin scheduler page (AI.md requirements "Admin Panel"): the
// task list with status, schedule, last and next run, and the scheduler settings.
func (h *SchedulerHandler) ShowPage(w http.ResponseWriter, r *http.Request) {
	h.renderPage(w, r, http.StatusOK, "", nil)
}

func (h *SchedulerHandler) renderPage(w http.ResponseWriter, r *http.Request, status int, errorKey string, values map[string]string) {
	loc := schedulerLocation()
	rows, err := h.schedulerPageRows(loc)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.scheduler.list_failed"))
		return
	}

	settings := config.DefaultSchedulerConfig()
	if cfg := config.GetGlobalConfig(); cfg != nil {
		settings = cfg.Server.Scheduler
	}
	serverCtx, _ := middleware.GetServerContext(r.Context())

	middleware.RenderHTML(w, r, status, "admin/admin_scheduler.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":         Translate(r, "admin.scheduler.page_title"),
		"page":          "scheduler",
		"breadcrumb":    Translate(r, "admin.scheduler.page_title"),
		"flash":         TakeFlash(w, r),
		"tasks":         rows,
		"timezone":      settings.Timezone,
		"catch_up":      settings.CatchUpWindow,
		"timezones":     schedulerPageTimezones,
		"server":        serverCtx,
		"form_error":    errorKey,
		"form_active":   values != nil,
		"form_timezone": schedulerFormValue(values, "timezone", settings.Timezone),
		"form_catch_up": schedulerFormValue(values, "catch_up_window", settings.CatchUpWindow),
	}))
}

func schedulerFormValue(values map[string]string, key, fallback string) string {
	if value, exists := values[key]; exists {
		return value
	}
	return fallback
}

// ShowTaskPage renders one task's settings and execution history (AI.md requirements "Task Detail").
func (h *SchedulerHandler) ShowTaskPage(w http.ResponseWriter, r *http.Request) {
	h.renderTaskPage(w, r, http.StatusOK, "", nil)
}

func (h *SchedulerHandler) renderTaskPage(w http.ResponseWriter, r *http.Request, status int, errorKey string, values map[string]string) {
	taskName := schedulerTaskID(r)
	loc := schedulerLocation()

	infos, err := h.Scheduler.GetAllTaskInfo()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.scheduler.list_failed"))
		return
	}
	for _, info := range infos {
		if info.Name != taskName {
			continue
		}
		history, err := h.Scheduler.GetTaskHistory(taskName, 100)
		if err != nil {
			if status < http.StatusBadRequest || status >= http.StatusInternalServerError {
				InternalError(w, r, Translate(r, "errors.scheduler.history_failed"))
				return
			}
			history = nil
		}

		type historyRow struct {
			Started  string
			Duration string
			Status   string
			Error    string
		}
		runs := make([]historyRow, 0, len(history))
		for _, run := range history {
			runs = append(runs, historyRow{
				Started:  run.StartTime.In(loc).Format(schedulerTimeLayout),
				Duration: (time.Duration(run.Duration) * time.Millisecond).String(),
				Status:   run.Status,
				Error:    run.Error,
			})
		}

		view := h.buildSchedulerTaskView(info, history)
		row := schedulerPageRow{
			Name: info.Name, Schedule: info.Schedule, Enabled: info.Enabled,
			Critical: view.Critical, Global: view.Global, Status: schedulerPageStatus(info),
			RunCount: info.RunCount, FailCount: info.ErrorCount,
		}
		if info.NextRun != nil {
			row.NextRun = info.NextRun.In(loc).Format(schedulerTimeLayout)
		}
		if info.LastRun != nil {
			row.LastRun = info.LastRun.StartTime.In(loc).Format(schedulerTimeLayout)
		}
		serverCtx, _ := middleware.GetServerContext(r.Context())

		middleware.RenderHTML(w, r, status, "admin/admin_scheduler_task.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title":         Translate(r, "admin.scheduler.detail_title"),
			"page":          "scheduler",
			"breadcrumb":    Translate(r, "admin.scheduler.detail_title"),
			"flash":         TakeFlash(w, r),
			"task":          row,
			"settings":      view.Settings,
			"history":       runs,
			"server":        serverCtx,
			"form_error":    errorKey,
			"form_active":   values != nil,
			"form_schedule": schedulerFormValue(values, "schedule", row.Schedule),
		}))
		return
	}

	middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title": Translate(r, "error.not_found"),
		"error": Translate(r, "error.not_found"),
	}))
}

// SubmitPage handles the scheduler settings form and uses POST/redirect on success.
func (h *SchedulerHandler) SubmitPage(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		h.renderPage(w, r, http.StatusBadRequest, "errors.admin.scheduler.invalid_request_body", nil)
		return
	}
	values := map[string]string{"timezone": r.PostFormValue("timezone"), "catch_up_window": r.PostFormValue("catch_up_window")}
	for key := range r.PostForm {
		if key != "csrf_token" && key != "action" && key != "timezone" && key != "catch_up_window" {
			h.renderPage(w, r, http.StatusUnprocessableEntity, "errors.scheduler.update_failed", values)
			return
		}
	}
	if r.PostFormValue("action") != "settings" {
		h.renderPage(w, r, http.StatusBadRequest, "errors.scheduler.update_failed", values)
		return
	}
	errs := config.UpdateSchedulerSettings(r.PostFormValue("timezone"), r.PostFormValue("catch_up_window"))
	h.finishSchedulerForm(w, r, errs, "flash.scheduler_settings_saved", values)
}

// SubmitTaskForm saves the one field defined for the no-JavaScript task form.
func (h *SchedulerHandler) SubmitTaskForm(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)
	if err := r.ParseForm(); err != nil {
		h.renderTaskPage(w, r, http.StatusBadRequest, "errors.admin.scheduler.invalid_request_body", nil)
		return
	}
	values := map[string]string{"schedule": r.PostFormValue("schedule")}
	for key := range r.PostForm {
		if key != "csrf_token" && key != "schedule" {
			h.renderTaskPage(w, r, http.StatusBadRequest, "errors.scheduler.update_failed", values)
			return
		}
	}
	if h.Scheduler.GetTask(taskName) == nil {
		h.renderPage(w, r, http.StatusNotFound, "errors.scheduler.task_not_found", nil)
		return
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		h.renderTaskPage(w, r, http.StatusInternalServerError, "errors.scheduler.update_failed", values)
		return
	}
	task := cfg.Server.Scheduler.SchedulerTaskSettings(taskName)
	task.Schedule = r.PostFormValue("schedule")
	errs := config.UpdateSchedulerTask(taskName, task, scheduler.ValidSchedule)
	h.finishTaskForm(w, r, errs, "flash.scheduler_task_saved", values)
}

func (h *SchedulerHandler) SubmitTaskAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if action != "run" && action != "enable" && action != "disable" {
			BadRequest(w, r, Translate(r, "errors.admin.scheduler.invalid_request_body"))
			return
		}
		if err := r.ParseForm(); err != nil {
			h.renderTaskPage(w, r, http.StatusBadRequest, "errors.admin.scheduler.invalid_request_body", nil)
			return
		}
		for key := range r.PostForm {
			if key != "csrf_token" {
				h.renderTaskPage(w, r, http.StatusUnprocessableEntity, "errors.scheduler.update_failed", nil)
				return
			}
		}
		taskName := schedulerTaskID(r)
		if h.Scheduler.GetTask(taskName) == nil {
			h.renderPage(w, r, http.StatusNotFound, "errors.scheduler.task_not_found", nil)
			return
		}
		switch action {
		case "run":
			if err := h.Scheduler.TriggerTask(taskName); err != nil {
				h.renderTaskPage(w, r, http.StatusInternalServerError, "errors.scheduler.update_failed", nil)
				return
			}
			SetFlash(w, r, "success", "flash.scheduler_run_started")
		case "enable", "disable":
			enabled := action == "enable"
			errs := h.setTaskEnabled(taskName, enabled)
			if len(errs) != 0 {
				status := http.StatusInternalServerError
				if action == "disable" {
					status = http.StatusBadRequest
				}
				h.renderTaskPage(w, r, status, "errors.scheduler.update_failed", nil)
				return
			}
			key := "flash.scheduler_task_disabled"
			if enabled {
				key = "flash.scheduler_task_enabled"
			}
			SetFlash(w, r, "success", key)
		}
		http.Redirect(w, r, adminPagePath(r, "/scheduler/"+url.PathEscape(schedulerTaskID(r))), http.StatusSeeOther)
	}
}

// finishSchedulerForm applies a validated settings update and redirects only on success.
func (h *SchedulerHandler) finishSchedulerForm(w http.ResponseWriter, r *http.Request, errs []config.ValidationError, successKey string, values map[string]string) {
	if len(errs) > 0 {
		status := http.StatusBadRequest
		if errs[0].Field == "scheduler" {
			status = http.StatusInternalServerError
		}
		h.renderPage(w, r, status, "errors.scheduler.update_failed", values)
		return
	}
	if updated := config.GetGlobalConfig(); updated != nil {
		h.Scheduler.Configure(updated.Server.Scheduler)
	}
	SetFlash(w, r, "success", successKey)
	http.Redirect(w, r, adminPagePath(r, "/scheduler"), http.StatusSeeOther)
}

func (h *SchedulerHandler) finishTaskForm(w http.ResponseWriter, r *http.Request, errs []config.ValidationError, successKey string, values map[string]string) {
	if len(errs) > 0 {
		status := http.StatusBadRequest
		if errs[0].Field == "scheduler" {
			status = http.StatusInternalServerError
		}
		h.renderTaskPage(w, r, status, "errors.scheduler.update_failed", values)
		return
	}
	if updated := config.GetGlobalConfig(); updated != nil {
		h.Scheduler.Configure(updated.Server.Scheduler)
	}
	SetFlash(w, r, "success", successKey)
	http.Redirect(w, r, adminPagePath(r, "/scheduler/"+url.PathEscape(schedulerTaskID(r))), http.StatusSeeOther)
}
