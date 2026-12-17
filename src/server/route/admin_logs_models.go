package route

// AdminLogFile describes a downloadable log file without exposing its path.
type AdminLogFile struct {
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	ModifiedAt string `json:"modified_at"`
}

// AdminLogsResponse lists the configured log files.
type AdminLogsResponse struct {
	Files []AdminLogFile `json:"files"`
}

// AdminLogEntry contains only the fields safe for the authenticated log viewer.
type AdminLogEntry struct {
	Timestamp string `json:"timestamp"`
	Level     string `json:"level"`
	Source    string `json:"source"`
	Message   string `json:"message"`
}

// AdminLogEntriesResponse is one bounded, newest-first page of log entries.
type AdminLogEntriesResponse struct {
	Entries    []AdminLogEntry `json:"entries"`
	NextCursor *string         `json:"next_cursor"`
}

// AdminLogDeleteResponse confirms truncation of one log file.
type AdminLogDeleteResponse struct {
	Type    string `json:"type"`
	Deleted bool   `json:"deleted"`
}

// AdminAuditActor identifies the actor on one immutable audit event.
type AdminAuditActor struct {
	Type      string `json:"type"`
	ID        string `json:"id,omitempty"`
	IP        string `json:"ip,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
}

// AdminAuditTarget identifies the object affected by an audit event.
type AdminAuditTarget struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// AdminAuditEvent is a secret-safe representation of one audit record.
type AdminAuditEvent struct {
	ID        string                 `json:"id"`
	RequestID string                 `json:"request_id,omitempty"`
	Time      string                 `json:"time"`
	Event     string                 `json:"event"`
	Category  string                 `json:"category"`
	Severity  string                 `json:"severity"`
	Actor     AdminAuditActor        `json:"actor"`
	Target    *AdminAuditTarget      `json:"target,omitempty"`
	Details   map[string]interface{} `json:"details,omitempty"`
	Result    string                 `json:"result"`
	Prev      string                 `json:"prev"`
	NodeID    string                 `json:"node_id,omitempty"`
	Reason    string                 `json:"reason,omitempty"`
	Source    string                 `json:"source,omitempty"`
}

// AdminAuditLogsData is a bounded page of audit events.
type AdminAuditLogsData struct {
	Events []AdminAuditEvent `json:"events"`
	Total  int               `json:"total"`
	Limit  int               `json:"limit"`
	Offset int               `json:"offset"`
}

// AdminAuditLogsResponse is the audit listing response envelope.
type AdminAuditLogsResponse struct {
	OK   bool               `json:"ok"`
	Data AdminAuditLogsData `json:"data"`
}

// AdminAuditSearchRequest carries the supported audit search filters.
type AdminAuditSearchRequest struct {
	EventType string `json:"event_type"`
	Username  string `json:"username"`
	IP        string `json:"ip"`
	StartDate string `json:"start_date"`
	EndDate   string `json:"end_date"`
	Success   *bool  `json:"success"`
	Limit     int    `json:"limit"`
	Offset    int    `json:"offset"`
}

// AdminAuditStatsData summarizes event counts and recent activity.
type AdminAuditStatsData struct {
	Total          int                      `json:"total"`
	Successful     int                      `json:"successful"`
	Failed         int                      `json:"failed"`
	EventTypes     map[string]int           `json:"event_types"`
	Users          map[string]int           `json:"users"`
	RecentEvents   []AdminAuditEvent        `json:"recent_events"`
	RecentFailures []AdminAuditEvent        `json:"recent_failures"`
	TopEventTypes  []map[string]interface{} `json:"top_event_types"`
	HourlyActivity map[string]int           `json:"hourly_activity"`
}

// AdminAuditStatsResponse is the audit statistics response envelope.
type AdminAuditStatsResponse struct {
	OK   bool                `json:"ok"`
	Data AdminAuditStatsData `json:"data"`
}
