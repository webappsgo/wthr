package route

import "time"

// AdminSchedulerTaskResponse is the operator API view of one scheduled task.
type AdminSchedulerTaskResponse struct {
	Name         string                 `json:"name"`
	Schedule     string                 `json:"schedule"`
	Enabled      bool                   `json:"enabled"`
	Running      bool                   `json:"running"`
	NextRun      *time.Time             `json:"next_run,omitempty"`
	LastRun      *AdminSchedulerTaskRun `json:"last_run,omitempty"`
	RunCount     int                    `json:"run_count"`
	SuccessCount int                    `json:"success_count"`
	ErrorCount   int                    `json:"error_count"`
}

// AdminSchedulerTasksResponse preserves the scheduler list's JSON array shape.
type AdminSchedulerTasksResponse []AdminSchedulerTaskResponse

// AdminSchedulerTaskSettings contains the effective settings for a task.
type AdminSchedulerTaskSettings struct {
	Enabled     bool   `json:"enabled"`
	Schedule    string `json:"schedule"`
	RetryOnFail bool   `json:"retry_on_fail"`
	RetryDelay  string `json:"retry_delay"`
	Timeout     string `json:"timeout"`
}

// AdminSchedulerTaskRun is one execution in scheduler history.
type AdminSchedulerTaskRun struct {
	ID        int64     `json:"id"`
	TaskName  string    `json:"task_name"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Duration  int64     `json:"duration_ms"`
	Status    string    `json:"status"`
	Error     string    `json:"error,omitempty"`
}

// AdminSchedulerTaskDetailResponse includes effective settings and recent runs.
type AdminSchedulerTaskDetailResponse struct {
	AdminSchedulerTaskResponse
	Title    string                     `json:"title"`
	Critical bool                       `json:"critical"`
	Global   bool                       `json:"global"`
	Settings AdminSchedulerTaskSettings `json:"settings"`
	History  []AdminSchedulerTaskRun    `json:"history"`
}

// AdminSchedulerTaskHistoryResponse preserves the history endpoint's JSON array shape.
type AdminSchedulerTaskHistoryResponse []AdminSchedulerTaskRun

// AdminSchedulerTaskUpdateRequest updates only fields present in the request.
type AdminSchedulerTaskUpdateRequest struct {
	Enabled     *bool   `json:"enabled"`
	Schedule    *string `json:"schedule"`
	RetryOnFail *bool   `json:"retry_on_fail"`
	RetryDelay  *string `json:"retry_delay"`
	Timeout     *string `json:"timeout"`
}

// AdminSchedulerTaskActionResponse confirms the task affected by an action.
type AdminSchedulerTaskActionResponse struct {
	TaskName string `json:"task_name"`
	Message  string `json:"message"`
}
