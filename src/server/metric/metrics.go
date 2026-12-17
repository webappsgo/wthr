// Package metric provides Prometheus-compatible metrics for monitoring
// per AI.md requirements: METRICS (NON-NEGOTIABLE)
package metric

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// HTTP metrics
	HTTPRequestsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_http_requests_total",
			Help: "Total number of HTTP requests",
		},
		[]string{"method", "path", "status"},
	)

	HTTPRequestDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "wthr_http_request_duration_seconds",
			Help:    "HTTP request duration in seconds",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		},
		[]string{"method", "path"},
	)

	HTTPRequestSize = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "wthr_http_request_size_bytes",
			Help:    "HTTP request size in bytes",
			Buckets: []float64{100, 1000, 10000, 100000, 1000000, 10000000},
		},
		[]string{"method", "path"},
	)

	HTTPResponseSize = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "wthr_http_response_size_bytes",
			Help:    "HTTP response size in bytes",
			Buckets: []float64{100, 1000, 10000, 100000, 1000000, 10000000},
		},
		[]string{"method", "path"},
	)

	ContactBlockedTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{Name: "contact_blocked_total", Help: "Contact form requests blocked or silently dropped by antispam"},
		[]string{"reason"},
	)

	HTTPActiveRequests = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_http_active_requests",
			Help: "Number of active HTTP requests",
		},
	)

	// Database metrics
	DBQueriesTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_db_queries_total",
			Help: "Total number of database queries",
		},
		[]string{"operation", "table"},
	)

	DBQueryDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "wthr_db_query_duration_seconds",
			Help:    "Database query duration in seconds",
			Buckets: []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1, 0.5, 1},
		},
		[]string{"operation", "table"},
	)

	DBConnectionsOpen = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_db_connections_open",
			Help: "Number of open database connections",
		},
	)

	DBConnectionsInUse = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_db_connections_in_use",
			Help: "Number of database connections in use",
		},
	)

	DBErrors = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_db_errors_total",
			Help: "Total number of database errors",
		},
		[]string{"operation", "error_type"},
	)

	DBBusyTotal = promauto.NewCounter(
		prometheus.CounterOpts{
			Name: "wthr_db_busy_total",
			Help: "SQLite writes that encountered a busy or locked error and were retried",
		},
	)

	DBWriteWaitSeconds = promauto.NewHistogram(
		prometheus.HistogramOpts{
			Name:    "wthr_db_write_wait_seconds",
			Help:    "Time SQLite writes waited for the write handle and file lock",
			Buckets: []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
		},
	)

	// Cache metrics
	CacheHits = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_cache_hits_total",
			Help: "Total number of cache hits",
		},
		[]string{"cache"},
	)

	CacheMisses = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_cache_misses_total",
			Help: "Total number of cache misses",
		},
		[]string{"cache"},
	)

	CacheEvictions = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_cache_evictions_total",
			Help: "Total number of cache evictions",
		},
		[]string{"cache"},
	)

	CacheSize = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "wthr_cache_size",
			Help: "Current cache size (items)",
		},
		[]string{"cache"},
	)

	CacheBytes = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "wthr_cache_bytes",
			Help: "Current cache size (bytes)",
		},
		[]string{"cache"},
	)

	// Scheduler metrics
	SchedulerTasksTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_scheduler_tasks_total",
			Help: "Total number of scheduled tasks executed",
		},
		[]string{"task", "status"},
	)

	SchedulerTaskDuration = promauto.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "wthr_scheduler_task_duration_seconds",
			Help:    "Scheduled task duration in seconds",
			Buckets: []float64{0.1, 0.5, 1, 5, 10, 30, 60, 300, 600},
		},
		[]string{"task"},
	)

	SchedulerTasksRunning = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "wthr_scheduler_tasks_running",
			Help: "Number of currently running scheduled tasks",
		},
		[]string{"task"},
	)

	SchedulerLastRun = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "wthr_scheduler_last_run_timestamp",
			Help: "Timestamp of last task run",
		},
		[]string{"task"},
	)

	// Authentication metrics
	AuthAttempts = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_auth_attempts_total",
			Help: "Total authentication attempts",
		},
		[]string{"method", "status"},
	)

	AuthSessionsActive = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_auth_sessions_active",
			Help: "Number of active sessions",
		},
	)

	// Business metrics
	UsersTotal = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_users_total",
			Help: "Total number of registered users",
		},
	)

	UsersActive = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_users_active",
			Help: "Number of users active in last 24 hours",
		},
	)

	APITokensActive = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_api_tokens_active",
			Help: "Number of active API tokens",
		},
	)

	// Application info
	AppInfo = promauto.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "wthr_app_info",
			Help: "Application information",
		},
		[]string{"version", "commit", "build_date", "go_version"},
	)

	AppUptime = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_app_uptime_seconds",
			Help: "Application uptime in seconds",
		},
	)

	AppStartTime = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_app_start_timestamp",
			Help: "Application start timestamp",
		},
	)

	// Weather-specific business metrics
	WeatherRequestsTotal = promauto.NewCounterVec(
		prometheus.CounterOpts{
			Name: "wthr_api_weather_requests_total",
			Help: "Total weather API requests by location type",
		},
		[]string{"location_type", "status"},
	)

	AlertsActiveTotal = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_alerts_active_total",
			Help: "Number of active weather alerts",
		},
	)

	EarthquakesTracked = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_earthquakes_tracked",
			Help: "Number of earthquakes currently tracked",
		},
	)

	HurricanesTracked = promauto.NewGauge(
		prometheus.GaugeOpts{
			Name: "wthr_hurricanes_tracked",
			Help: "Number of hurricanes currently tracked",
		},
	)
)

var (
	initOnce  sync.Once
	startTime time.Time
)

// InitMetricsAppInfo initializes application info metrics
func InitMetricsAppInfo(version, commit, buildDate string) {
	initOnce.Do(func() {
		startTime = time.Now()
		AppInfo.WithLabelValues(version, commit, buildDate, runtime.Version()).Set(1)
		AppStartTime.SetToCurrentTime()

		go updateUptime()
	})
}

// updateUptime periodically refreshes the uptime gauge. System and Go runtime
// metrics are collected separately by SystemCollector (system.go).
func updateUptime() {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		AppUptime.Set(time.Since(startTime).Seconds())
	}
}

// RecordDBQuery records database query metrics
func RecordDBQuery(operation, table string, duration time.Duration, err error) {
	DBQueriesTotal.WithLabelValues(operation, table).Inc()
	DBQueryDuration.WithLabelValues(operation, table).Observe(duration.Seconds())
	if err != nil {
		DBErrors.WithLabelValues(operation, ClassifyDBError(err)).Inc()
	}
}

// RecordDBBusy records one SQLite busy/locked write failure that is retried.
func RecordDBBusy() { DBBusyTotal.Inc() }

// RecordDBWriteWait records the time spent waiting for SQLite write access.
func RecordDBWriteWait(duration time.Duration) { DBWriteWaitSeconds.Observe(duration.Seconds()) }

// ClassifyDBError maps a database error onto the fixed error_type label set
// AI.md requirements defines for wthr_db_errors_total: connection, timeout,
// constraint, duplicate, other. Drivers report these as free-form text, so the
// message is matched rather than the concrete error type.
func ClassifyDBError(err error) string {
	if err == nil {
		return ""
	}

	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, sql.ErrConnDone) || errors.Is(err, driver.ErrBadConn) {
		return "connection"
	}

	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "duplicate") || strings.Contains(msg, "unique constraint") || strings.Contains(msg, "unique index"):
		return "duplicate"
	case strings.Contains(msg, "constraint"):
		return "constraint"
	case strings.Contains(msg, "timeout") || strings.Contains(msg, "deadline exceeded") || strings.Contains(msg, "context canceled"):
		return "timeout"
	case strings.Contains(msg, "connection") || strings.Contains(msg, "no such host") || strings.Contains(msg, "dial ") || strings.Contains(msg, "broken pipe") || strings.Contains(msg, "database is closed"):
		return "connection"
	default:
		return "other"
	}
}

// RecordCacheHit records a cache hit
func RecordCacheHit(cache string) {
	CacheHits.WithLabelValues(cache).Inc()
}

// RecordCacheMiss records a cache miss
func RecordCacheMiss(cache string) {
	CacheMisses.WithLabelValues(cache).Inc()
}

// RecordCacheEviction records a cache eviction
func RecordCacheEviction(cache string) {
	CacheEvictions.WithLabelValues(cache).Inc()
}

// UpdateCacheSize updates cache size metrics
func UpdateCacheSize(cache string, items int, bytes int64) {
	CacheSize.WithLabelValues(cache).Set(float64(items))
	CacheBytes.WithLabelValues(cache).Set(float64(bytes))
}

// RecordSchedulerTask records scheduler task execution
func RecordSchedulerTask(task, status string, duration time.Duration) {
	SchedulerTasksTotal.WithLabelValues(task, status).Inc()
	SchedulerTaskDuration.WithLabelValues(task).Observe(duration.Seconds())
	SchedulerLastRun.WithLabelValues(task).SetToCurrentTime()
}

// RecordAuthAttempt records an authentication attempt
func RecordAuthAttempt(method, status string) {
	AuthAttempts.WithLabelValues(method, status).Inc()
}

// RecordWeatherRequest records a weather API request
func RecordWeatherRequest(locationType, status string) {
	WeatherRequestsTotal.WithLabelValues(locationType, status).Inc()
}
