package route

// AdminMetricsSettings is the masked operator-facing metrics configuration.
type AdminMetricsSettings struct {
	Enabled              bool              `json:"enabled"`
	RootAliasEnabled     bool              `json:"rootAliasEnabled"`
	AllowUnauthenticated bool              `json:"allowUnauthenticated"`
	Tokens               map[string]string `json:"tokens"`
	IncludeSystem        bool              `json:"includeSystem"`
	IncludeRuntime       bool              `json:"includeRuntime"`
	LokiMaxEntries       int               `json:"lokiMaxEntries"`
	LokiMaxAge           string            `json:"lokiMaxAge"`
	LokiPushEnabled      bool              `json:"lokiPushEnabled"`
	LokiDebug            bool              `json:"lokiDebug"`
	LokiURL              string            `json:"lokiURL"`
	LokiTenant           string            `json:"lokiTenant"`
	LokiTokenPush        string            `json:"lokiTokenPush"`
	LokiUsername         string            `json:"lokiUsername"`
	LokiPassword         string            `json:"lokiPassword"`
	LokiEnvironment      string            `json:"lokiEnvironment"`
	DurationBuckets      []float64         `json:"durationBuckets"`
	SizeBuckets          []float64         `json:"sizeBuckets"`
}

// AdminMetricsSettingsUpdateResponse returns the saved configuration.
type AdminMetricsSettingsUpdateResponse struct {
	Message  string               `json:"message"`
	Settings AdminMetricsSettings `json:"settings"`
}

// AdminMetricsStatsResponse summarizes registered Prometheus metric families.
type AdminMetricsStatsResponse struct {
	Families int            `json:"families"`
	Series   int            `json:"series"`
	ByType   map[string]int `json:"byType"`
}

// AdminMetricFamily describes one registered Prometheus metric family.
type AdminMetricFamily struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Help   string `json:"help"`
	Series int    `json:"series"`
}

// AdminMetricsListResponse lists registered metric families.
type AdminMetricsListResponse struct {
	Metrics []AdminMetricFamily `json:"metrics"`
}

// AdminMetricsExportSample contains one Prometheus sample and its labels.
type AdminMetricsExportSample struct {
	Labels map[string]string `json:"labels"`
	Value  float64           `json:"value"`
}

// AdminMetricsExportFamily contains one dynamic metric-name entry.
type AdminMetricsExportFamily struct {
	Type   string                     `json:"type"`
	Help   string                     `json:"help"`
	Values []AdminMetricsExportSample `json:"values"`
}

// AdminMetricsExportResponse maps metric names to their sampled values.
type AdminMetricsExportResponse map[string]AdminMetricsExportFamily

// NotificationMetricsTimePeriod contains counters for one time window.
type NotificationMetricsTimePeriod struct {
	Total     int64            `json:"total"`
	Delivered int64            `json:"delivered"`
	Failed    int64            `json:"failed"`
	Pending   int64            `json:"pending"`
	ByChannel map[string]int64 `json:"by_channel"`
}

// AdminNotificationMetricsSummaryResponse summarizes notification delivery.
type AdminNotificationMetricsSummaryResponse struct {
	TotalNotifications int64                          `json:"total_notifications"`
	ByState            map[string]int64               `json:"by_state"`
	ByChannel          map[string]int64               `json:"by_channel"`
	ByPriority         map[string]int64               `json:"by_priority"`
	QueueDepth         int64                          `json:"queue_depth"`
	AvgDeliveryTime    float64                        `json:"avg_delivery_time_seconds"`
	DeliveryRate       float64                        `json:"delivery_rate_percent"`
	ErrorRate          float64                        `json:"error_rate_percent"`
	Last24Hours        *NotificationMetricsTimePeriod `json:"last_24_hours"`
	Last7Days          *NotificationMetricsTimePeriod `json:"last_7_days"`
}

// AdminNotificationChannelMetricsResponse summarizes one delivery channel.
type AdminNotificationChannelMetricsResponse struct {
	ChannelType     string  `json:"channel_type"`
	Total           int64   `json:"total"`
	Delivered       int64   `json:"delivered"`
	Failed          int64   `json:"failed"`
	Pending         int64   `json:"pending"`
	DeliveryRate    float64 `json:"delivery_rate_percent"`
	AvgDeliveryTime float64 `json:"avg_delivery_time_seconds"`
}

// AdminNotificationMetricError records one failed notification delivery.
type AdminNotificationMetricError struct {
	ID          int    `json:"id"`
	ChannelType string `json:"channel_type"`
	Subject     string `json:"subject"`
	Error       string `json:"error"`
	RetryCount  int    `json:"retry_count"`
	CreatedAt   string `json:"created_at"`
}

// AdminNotificationMetricsErrorsResponse lists recent delivery errors.
type AdminNotificationMetricsErrorsResponse struct {
	Errors []AdminNotificationMetricError `json:"errors"`
	Count  int                            `json:"count"`
}

// AdminNotificationMetricsHealthResponse reports queue health.
type AdminNotificationMetricsHealthResponse struct {
	Healthy            bool   `json:"healthy"`
	Timestamp          string `json:"timestamp"`
	QueueDepth         int64  `json:"queue_depth"`
	QueueDepthError    string `json:"queue_depth_error,omitempty"`
	Warning            string `json:"warning,omitempty"`
	StuckNotifications int64  `json:"stuck_notifications"`
	RecentErrorRate    string `json:"recent_error_rate,omitempty"`
}
