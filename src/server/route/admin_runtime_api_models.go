package route

// AdminServerStatusResponse is the privacy-safe administrator status view.
type AdminServerStatusResponse struct {
	Version       string                   `json:"version"`
	StartedAt     string                   `json:"started_at"`
	UptimeSeconds int64                    `json:"uptime_seconds"`
	Health        string                   `json:"health"`
	Checks        []AdminServerStatusCheck `json:"checks"`
}

// AdminServerStatusCheck exposes only a stable check code and its status.
type AdminServerStatusCheck struct {
	Status string `json:"status"`
	Code   string `json:"code"`
}

// AdminServerStatsResponse contains interval and aggregate runtime metrics.
type AdminServerStatsResponse struct {
	IntervalTimestamp   string   `json:"interval_timestamp"`
	RequestsTotal       *uint64  `json:"requests_total"`
	RequestsPerSecond   *float64 `json:"requests_per_second"`
	ActiveRequests      float64  `json:"active_requests"`
	Goroutines          int      `json:"goroutines"`
	MemoryBytes         uint64   `json:"memory_bytes"`
	DatabaseConnections *int64   `json:"database_connections"`
	Users               *int64   `json:"users"`
	Resources           *int64   `json:"resources"`
}

// AdminServerRestartRequest requires an explicit typed restart confirmation.
type AdminServerRestartRequest struct {
	Confirm string `json:"confirm"`
}

// AdminServerRestartResponse confirms an accepted graceful restart request.
type AdminServerRestartResponse struct {
	Restarting bool `json:"restarting"`
}
