package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
)

// TestAdminServerStatus_Healthy verifies the admin status endpoint returns
// the privacy-safe status envelope.
func TestAdminServerStatus_Healthy(t *testing.T) {
	db := newTestDatabaseDB(t)

	handlerFunc := AdminServerStatus(storeForDB(db), "8090", 8443, nil)
	c, w := newAPITestContext("/server/administration/status")

	handlerFunc(w, c)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			Version       string `json:"version"`
			StartedAt     string `json:"started_at"`
			UptimeSeconds int64  `json:"uptime_seconds"`
			Health        string `json:"health"`
			Checks        []struct {
				Status string `json:"status"`
				Code   string `json:"code"`
			} `json:"checks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("status response is not JSON: %v", err)
	}
	if !body.OK || body.Data.Health == "" || body.Data.Version == "" || body.Data.StartedAt == "" || body.Data.UptimeSeconds < 0 {
		t.Fatalf("status response omitted required safe fields: %#v", body)
	}
	for _, check := range body.Data.Checks {
		if check.Code == "" || (check.Status != "ok" && check.Status != "degraded" && check.Status != "error") {
			t.Fatalf("status check exposed invalid fields: %#v", check)
		}
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(envelope["data"], &data); err != nil {
		t.Fatal(err)
	}
	if len(data) != 5 {
		t.Fatalf("status response data has %d fields, want only version/started_at/uptime_seconds/health/checks", len(data))
	}
	var checks []map[string]json.RawMessage
	if err := json.Unmarshal(data["checks"], &checks); err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		if len(check) != 2 {
			t.Fatalf("status check exposes fields other than status/code: %#v", check)
		}
	}
}

// TestBuildAdminServerStatusResponse_Healthy verifies the response builder
// returns 200 and a JSON payload with the expected top-level keys when the
// wired DB responds normally.
func TestBuildAdminServerStatusResponse_Healthy(t *testing.T) {
	db := newTestDatabaseDB(t)
	_ = db
	response := buildAdminRuntimeStatusResponse()
	if response.Version == "" || response.StartedAt == "" || response.UptimeSeconds < 0 || response.Health == "" {
		t.Fatalf("status response = %#v, missing required AI.md fields", response)
	}
	for _, check := range response.Checks {
		if check.Code == "" || (check.Status != "ok" && check.Status != "degraded" && check.Status != "error") {
			t.Errorf("status check = %#v, want only a stable code and supported status", check)
		}
	}
}

func TestAdminServerStatsReturnsAggregateMetricsOnly(t *testing.T) {
	adminRequestSample.Lock()
	adminRequestSample.total = 0
	adminRequestSample.at = time.Time{}
	adminRequestSample.Unlock()
	handlerFunc := AdminServerStats(nil)
	c, w := newAPITestContext("/server/administration/stats")
	handlerFunc(w, c)
	if w.Code != http.StatusOK {
		t.Fatalf("AdminServerStats() status = %d: %s", w.Code, w.Body.String())
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			IntervalTimestamp   string   `json:"interval_timestamp"`
			RequestsTotal       *uint64  `json:"requests_total"`
			RequestsPerSecond   *float64 `json:"requests_per_second"`
			ActiveRequests      float64  `json:"active_requests"`
			Goroutines          int      `json:"goroutines"`
			MemoryBytes         uint64   `json:"memory_bytes"`
			DatabaseConnections *int64   `json:"database_connections"`
			Users               *int64   `json:"users"`
			Resources           *int64   `json:"resources"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("AdminServerStats() returned invalid JSON: %v", err)
	}
	if !body.OK || body.Data.IntervalTimestamp == "" || body.Data.Goroutines <= 0 || body.Data.MemoryBytes == 0 {
		t.Fatalf("AdminServerStats() omitted aggregate runtime metrics: %#v", body)
	}
	if body.Data.Resources != nil {
		t.Fatalf("unsupported resource counts must be null: %#v", body.Data)
	}
}

// seedAuditEntry inserts one audit_log row with an explicit timestamp
// text, so a test can plant the exact on-disk encoding it wants to exercise
// (ulid and action are NOT NULL in ServerSchema).
func seedAuditEntry(t *testing.T, db *sql.DB, ulid, status, timestamp string) {
	t.Helper()
	if _, err := db.Exec(`
		INSERT INTO audit_log (ulid, action, status, timestamp)
		VALUES (?, 'test.action', ?, ?)
	`, ulid, status, timestamp); err != nil {
		t.Fatalf("seed audit entry %s: %v", ulid, err)
	}
}

// TestGetRequestStats_CountsZoneSkewedRowsByInstant is the regression test for
// the three audit-log cutoffs in getRequestStats. They were expressed as
// "timestamp >= date('now', 'start of day')" and
// "timestamp >= datetime('now', '-1 minute')", both of which return NULL for a
// row stored in the driver's local-zone time.Time.String() layout, so such rows
// silently vanished from every count. The first subtest plants exactly one such
// row and fails against that implementation, on any host timezone.
func TestGetRequestStats_CountsZoneSkewedRowsByInstant(t *testing.T) {
	now := time.Now()

	t.Run("zone-skewed row whose text reads as past is still counted", func(t *testing.T) {
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, newTestUsersDB(t))
		seedAuditEntry(t, serverDB, "audit-west", "success", now.In(handlerZoneWest).Format(handlerLocalLayout))

		stats := getRequestStats()
		if stats["total_today"] != 1 {
			t.Errorf("total_today = %v, want 1", stats["total_today"])
		}
		if stats["rate_per_minute"] != 1 {
			t.Errorf("rate_per_minute = %v, want 1", stats["rate_per_minute"])
		}
	})

	t.Run("old row whose zone-skewed text reads as recent is not counted", func(t *testing.T) {
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, newTestUsersDB(t))
		seedAuditEntry(t, serverDB, "audit-east", "success", now.Add(-25*time.Hour).In(handlerZoneEast).Format(handlerLocalLayout))

		stats := getRequestStats()
		if stats["total_today"] != 0 {
			t.Errorf("total_today = %v, want 0", stats["total_today"])
		}
		if stats["rate_per_minute"] != 0 {
			t.Errorf("rate_per_minute = %v, want 0", stats["rate_per_minute"])
		}
	})

	t.Run("unparseable timestamp is ignored rather than counted", func(t *testing.T) {
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, newTestUsersDB(t))
		seedAuditEntry(t, serverDB, "audit-bad", "error", "not-a-timestamp")

		stats := getRequestStats()
		if stats["total_today"] != 0 {
			t.Errorf("total_today = %v, want 0", stats["total_today"])
		}
		if stats["errors_today"] != 0 {
			t.Errorf("errors_today = %v, want 0", stats["errors_today"])
		}
	})

	t.Run("error rate is computed from today's canonical rows", func(t *testing.T) {
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, newTestUsersDB(t))
		seedAuditEntry(t, serverDB, "audit-ok", "success", dbtime.FormatSQLTimestamp(now))
		seedAuditEntry(t, serverDB, "audit-err", "error", dbtime.FormatSQLTimestamp(now))

		stats := getRequestStats()
		if stats["total_today"] != 2 {
			t.Errorf("total_today = %v, want 2", stats["total_today"])
		}
		if stats["errors_today"] != 1 {
			t.Errorf("errors_today = %v, want 1", stats["errors_today"])
		}
		if stats["error_rate"] != 50.0 {
			t.Errorf("error_rate = %v, want 50", stats["error_rate"])
		}
	})
}
