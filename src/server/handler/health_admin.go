package handler

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"
)

// AdminServerStatus handles admin API server status/health requests with JSON-only output.
func AdminServerStatus(db *database.Store, httpPort string, httpsPort int, sslManager interface{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		RespondData(w, r, buildAdminRuntimeStatusResponse())
	}
}

// Helper functions

// readVersion returns the application version resolved at build time via
// ldflags (-X main.Version), propagated into this package by
// handler.SetBuildInfo at startup. It never reads a file at runtime, keeping
// the binary self-contained per AI.md requirements/8; the package-level Version
// defaults to "dev" when no ldflags value was injected.
func readVersion() string {
	return Version
}

// Global variables to store directory paths
var (
	globalDataDir string
	globalLogDir  string
)

// SetDirectoryPaths sets the global directory paths for health checks
func SetDirectoryPaths(dataDir, logDir string) {
	globalDataDir = dataDir
	globalLogDir = logDir
}

func getDataDir() string {
	if globalDataDir != "" {
		return globalDataDir
	}
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "./data"
	}
	return dir
}

func getLogDir() string {
	if globalLogDir != "" {
		return globalLogDir
	}
	dir := os.Getenv("LOG_DIR")
	if dir == "" {
		dir = "./logs"
	}
	return dir
}

type DiskUsage struct {
	Path        string
	UsedBytes   int64
	FreeBytes   int64
	TotalBytes  int64
	UsedPercent int
}

// getDiskUsage is implemented in disk_unix.go and disk_windows.go

func getSSLStatus(sslManager interface{}) map[string]interface{} {
	// Check if SSL manager is provided and has GetCertInfo method
	if sslManager == nil {
		return map[string]interface{}{
			"enabled":        false,
			"status":         "none",
			"expires_at":     nil,
			"days_remaining": 0,
			"issuer":         "Unknown",
		}
	}

	// Use type assertion to get cert info
	type certInfoGetter interface {
		GetCertInfo() map[string]interface{}
	}

	if manager, ok := sslManager.(certInfoGetter); ok {
		return manager.GetCertInfo()
	}

	// Fallback if type assertion fails
	return map[string]interface{}{
		"enabled":        false,
		"status":         "none",
		"expires_at":     nil,
		"days_remaining": 0,
		"issuer":         "Unknown",
	}
}

func getSchedulerStatus() map[string]interface{} {
	db := database.GetServerStore()
	if db == nil {
		return map[string]interface{}{
			"status":        "unknown",
			"tasks_total":   0,
			"tasks_enabled": 0,
			"next_run":      nil,
		}
	}

	// Count total tasks
	var totalTasks int
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks").Scan(&totalTasks)
	if err != nil {
		totalTasks = 0
	}

	// Count enabled tasks
	var enabledTasks int
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks WHERE enabled = 1").Scan(&enabledTasks)
	if err != nil {
		enabledTasks = 0
	}

	// Get next scheduled run
	var nextRun *string
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT MIN(next_run) FROM scheduler_tasks WHERE enabled = 1 AND next_run IS NOT NULL").Scan(&nextRun)
	if err != nil {
		nextRun = nil
	}

	// Count running tasks (locked)
	var runningTasks int
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks WHERE locked_by IS NOT NULL").Scan(&runningTasks)
	if err != nil {
		runningTasks = 0
	}

	// Determine scheduler status
	status := "running"
	if totalTasks == 0 {
		status = "no_tasks"
	} else if enabledTasks == 0 {
		status = "all_disabled"
	}

	result := map[string]interface{}{
		"status":        status,
		"tasks_total":   totalTasks,
		"tasks_enabled": enabledTasks,
		"tasks_running": runningTasks,
	}

	if nextRun != nil && *nextRun != "" {
		result["next_run"] = *nextRun
	}

	return result
}

func getRequestStats() map[string]interface{} {
	db := database.GetServerStore()
	if db == nil {
		return map[string]interface{}{
			"total_today":     0,
			"rate_per_minute": 0,
			"errors_today":    0,
			"error_rate":      0.0,
			"source":          "unavailable",
		}
	}

	// Today's audit-log activity, today's errors and the last minute's rate are
	// counted in one pass with the cutoffs applied in Go. SQLite's
	// date('now', 'start of day') and datetime('now', '-1 minute') return NULL
	// for the local-zone layout the driver writes for a bound time.Time, so
	// every such row silently dropped out of all three counts, and neither
	// function exists on PostgreSQL or MySQL.
	var totalToday, errorsToday, lastMinute int

	startOfDay := time.Now().UTC().Truncate(24 * time.Hour)
	lastMinuteCutoff := time.Now().UTC().Add(-time.Minute)

	rows, err := database.QueryContext(context.Background(), db, database.TimeoutSimpleSelect, `
		SELECT status, timestamp
		FROM audit_log
		WHERE timestamp IS NOT NULL
	`)
	if err == nil {
		defer func() {
			if err := rows.Close(); err != nil {
				log.Printf("WARNING: failed to close admin audit health rows: %v", err)
			}
		}()

		for rows.Next() {
			var status string
			var storedTimestamp interface{}
			if scanErr := rows.Scan(&status, &storedTimestamp); scanErr != nil {
				break
			}

			entryTime, ok := dbtime.ParseStoredTimestamp(storedTimestamp)
			if !ok {
				continue
			}

			if !entryTime.Before(startOfDay) {
				totalToday++
				if status == "error" {
					errorsToday++
				}
			}

			if !entryTime.Before(lastMinuteCutoff) {
				lastMinute++
			}
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			totalToday, errorsToday, lastMinute = 0, 0, 0
		}
	}

	// Calculate error rate
	errorRate := 0.0
	if totalToday > 0 {
		errorRate = float64(errorsToday) / float64(totalToday) * 100
	}

	return map[string]interface{}{
		"total_today":     totalToday,
		"rate_per_minute": lastMinute,
		"errors_today":    errorsToday,
		"error_rate":      errorRate,
		"source":          "audit_log",
	}
}

func getServerInfo(r *http.Request, httpPort string, httpsPort int, sslManager interface{}) map[string]interface{} {
	hostInfo := util.GetHostInfo(r)

	httpsEnabled := false
	if sslManager != nil {
		type httpsChecker interface {
			IsHTTPSEnabled() bool
		}
		if manager, ok := sslManager.(httpsChecker); ok {
			httpsEnabled = manager.IsHTTPSEnabled()
		}
	}

	return map[string]interface{}{
		"address":       hostInfo.Hostname,
		"http_port":     httpPort,
		"https_port":    httpsPort,
		"https_enabled": httpsEnabled,
		"pid":           os.Getpid(),
		"started_at":    GetInitStatus().Started.Format(time.RFC3339),
	}
}
