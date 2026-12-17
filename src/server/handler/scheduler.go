package handler

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/route"
)

// SchedulerHandler handles scheduler-related requests
type SchedulerHandler struct {
	Scheduler *scheduler.Scheduler
}

// NewSchedulerHandler creates a new scheduler handler
func NewSchedulerHandler(s *scheduler.Scheduler) *SchedulerHandler {
	return &SchedulerHandler{Scheduler: s}
}

func schedulerTaskID(r *http.Request) string {
	if id := chi.URLParam(r, "id"); id != "" {
		return id
	}
	return chi.URLParam(r, "name")
}

// GetAllTasks returns all tasks with their status and history
func (h *SchedulerHandler) GetAllTasks(w http.ResponseWriter, r *http.Request) {
	tasks, err := h.Scheduler.GetAllTaskInfo()
	if err != nil {
		log.Printf("scheduler: list tasks failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.scheduler.list_failed"))
		return
	}

	response := make(route.AdminSchedulerTasksResponse, 0, len(tasks))
	for _, task := range tasks {
		response = append(response, schedulerTaskResponse(task))
	}
	RespondPaginated(w, r, response, 1, len(response), len(response))
}

// schedulerLimit reads the ?limit query value, defaulting to 50 and capped at 100 per AI.md requirements.
func schedulerLimit(r *http.Request) int {
	limit, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || limit <= 0 {
		return 50
	}
	if limit > 100 {
		return 100
	}
	return limit
}

// schedulerTaskResponse converts live scheduler state to its API response DTO.
func schedulerTaskResponse(info scheduler.TaskInfo) route.AdminSchedulerTaskResponse {
	var lastRun *route.AdminSchedulerTaskRun
	if info.LastRun != nil {
		run := schedulerRunResponse(*info.LastRun)
		lastRun = &run
	}
	return route.AdminSchedulerTaskResponse{
		Name: info.Name, Schedule: info.Schedule, Enabled: info.Enabled,
		Running: info.Running, NextRun: info.NextRun, LastRun: lastRun,
		RunCount: info.RunCount, SuccessCount: info.SuccessCount,
		ErrorCount: info.ErrorCount,
	}
}

func schedulerRunResponse(run scheduler.TaskRun) route.AdminSchedulerTaskRun {
	return route.AdminSchedulerTaskRun{
		ID: run.ID, TaskName: run.TaskName, StartTime: run.StartTime,
		EndTime: run.EndTime, Duration: run.Duration, Status: run.Status,
		Error: run.Error,
	}
}

func schedulerHistoryResponse(runs []scheduler.TaskRun) route.AdminSchedulerTaskHistoryResponse {
	response := make(route.AdminSchedulerTaskHistoryResponse, 0, len(runs))
	for _, run := range runs {
		response = append(response, schedulerRunResponse(run))
	}
	return response
}

// buildSchedulerTaskView joins the scheduler's live task info with the task's
// built-in definition and its configured settings.
func (h *SchedulerHandler) buildSchedulerTaskView(info scheduler.TaskInfo, history []scheduler.TaskRun) route.AdminSchedulerTaskDetailResponse {
	view := route.AdminSchedulerTaskDetailResponse{
		AdminSchedulerTaskResponse: schedulerTaskResponse(info),
		Title:                      info.Name,
		History:                    schedulerHistoryResponse(history),
	}
	if def, ok := config.SchedulerTaskDefFor(info.Name); ok {
		view.Critical = def.Critical
		view.Global = def.Global
	}
	if cfg := config.GetGlobalConfig(); cfg != nil {
		settings := cfg.Server.Scheduler.SchedulerTaskSettings(info.Name)
		view.Settings = route.AdminSchedulerTaskSettings{
			Enabled: settings.Enabled, Schedule: settings.Schedule,
			RetryOnFail: settings.RetryOnFail, RetryDelay: settings.RetryDelay,
			Timeout: settings.Timeout,
		}
	}
	return view
}

// GetTask returns one task with its settings and recent history (GET .../scheduler/{id}).
func (h *SchedulerHandler) GetTask(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	infos, err := h.Scheduler.GetAllTaskInfo()
	if err != nil {
		log.Printf("scheduler: task detail failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.scheduler.list_failed"))
		return
	}
	for _, info := range infos {
		if info.Name != taskName {
			continue
		}
		history, err := h.Scheduler.GetTaskHistory(taskName, schedulerLimit(r))
		if err != nil {
			log.Printf("scheduler: task history failed: %v", err)
			RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.scheduler.history_failed"))
			return
		}
		RespondData(w, r, h.buildSchedulerTaskView(info, history))
		return
	}

	RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
}

// GetTaskHistory returns execution history for a specific task (GET .../scheduler/{id}/history)
func (h *SchedulerHandler) GetTaskHistory(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	if h.Scheduler.GetTask(taskName) == nil {
		RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
		return
	}

	history, err := h.Scheduler.GetTaskHistory(taskName, schedulerLimit(r))
	if err != nil {
		log.Printf("scheduler: task history failed: %v", err)
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.scheduler.history_failed"))
		return
	}

	response := schedulerHistoryResponse(history)
	RespondPaginated(w, r, response, 1, len(response), len(response))
}

// setTaskEnabled persists a task's enabled flag in server.yml and applies it to the running scheduler.
func (h *SchedulerHandler) setTaskEnabled(taskName string, enabled bool) []config.ValidationError {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return []config.ValidationError{{Field: "scheduler", Message: "errors.scheduler.config_unavailable"}}
	}
	task := cfg.Server.Scheduler.SchedulerTaskSettings(taskName)
	task.Enabled = enabled
	if errs := config.UpdateSchedulerTask(taskName, task, scheduler.ValidSchedule); len(errs) > 0 {
		return errs
	}
	if updated := config.GetGlobalConfig(); updated != nil {
		h.Scheduler.Configure(updated.Server.Scheduler)
	}
	return nil
}

// EnableTask enables a specific task
func (h *SchedulerHandler) EnableTask(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	if h.Scheduler.GetTask(taskName) == nil {
		RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
		return
	}
	if errs := h.setTaskEnabled(taskName, true); len(errs) > 0 {
		log.Printf("scheduler: enabling task failed: %v", errs[0])
		RespondError(w, r, http.StatusInternalServerError, "UPDATE_FAILED", Translate(r, "errors.scheduler.update_failed"))
		return
	}

	RespondSuccessData(w, r, route.AdminSchedulerTaskActionResponse{
		TaskName: taskName, Message: Translate(r, "success.scheduler.task_enabled"),
	})
}

// DisableTask disables a specific task
func (h *SchedulerHandler) DisableTask(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	if h.Scheduler.GetTask(taskName) == nil {
		RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
		return
	}
	if errs := h.setTaskEnabled(taskName, false); len(errs) > 0 {
		RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", Translate(r, "errors.scheduler.update_failed"))
		return
	}

	RespondSuccessData(w, r, route.AdminSchedulerTaskActionResponse{
		TaskName: taskName, Message: Translate(r, "success.scheduler.task_disabled"),
	})
}

// UpdateTask updates a task's settings (PATCH .../scheduler/{id}). Only the
// fields present in the body change; the result is written to server.yml and
// applied to the running scheduler without a restart.
func (h *SchedulerHandler) UpdateTask(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	if h.Scheduler.GetTask(taskName) == nil {
		RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
		return
	}

	var req route.AdminSchedulerTaskUpdateRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}

	cfg := config.GetGlobalConfig()
	if cfg == nil {
		RespondError(w, r, http.StatusInternalServerError, "UPDATE_FAILED", Translate(r, "errors.scheduler.update_failed"))
		return
	}
	task := cfg.Server.Scheduler.SchedulerTaskSettings(taskName)
	if req.Enabled != nil {
		task.Enabled = *req.Enabled
	}
	if req.Schedule != nil {
		task.Schedule = *req.Schedule
	}
	if req.RetryOnFail != nil {
		task.RetryOnFail = *req.RetryOnFail
	}
	if req.RetryDelay != nil {
		task.RetryDelay = *req.RetryDelay
	}
	if req.Timeout != nil {
		task.Timeout = *req.Timeout
	}
	if errs := config.UpdateSchedulerTask(taskName, task, scheduler.ValidSchedule); len(errs) > 0 {
		details := make(map[string]string, len(errs))
		for _, e := range errs {
			details[e.Field] = Translate(r, e.Message)
		}
		RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", Translate(r, "errors.scheduler.update_failed"), map[string]interface{}{"fields": details})
		return
	}
	if updated := config.GetGlobalConfig(); updated != nil {
		h.Scheduler.Configure(updated.Server.Scheduler)
	}

	RespondSuccessData(w, r, route.AdminSchedulerTaskActionResponse{
		TaskName: taskName, Message: Translate(r, "success.scheduler.task_updated"),
	})
}

// TriggerTask manually triggers a task to run immediately
func (h *SchedulerHandler) TriggerTask(w http.ResponseWriter, r *http.Request) {
	taskName := schedulerTaskID(r)

	err := h.Scheduler.TriggerTask(taskName)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "TASK_NOT_FOUND", TranslateFormat(r, "errors.scheduler.task_not_found", map[string]string{"task": taskName}))
		return
	}

	RespondSuccessData(w, r, route.AdminSchedulerTaskActionResponse{
		TaskName: taskName, Message: Translate(r, "success.scheduler.task_triggered"),
	})
}
