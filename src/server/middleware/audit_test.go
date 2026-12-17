package middleware

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
	_ "modernc.org/sqlite"
)

// openAuditTestDB opens an in-memory SQLite db seeded with the real
// ServerSchema, matching the pattern in src/database/dual_db_test.go
// (unique DSN per test via UnixNano to avoid cross-test collisions on the
// shared-cache in-memory DSN).
func openAuditTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:audit_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply ServerSchema: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close audit database: %v", err)
		}
	})
	return db
}

// TestIsAdminRoute covers the route-matching helper directly. AI.md
// backend-rules.md requires "Audit log every admin action" - this helper
// gates which routes get logged at all.
func TestIsAdminRoute(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/server/administration", true},
		{"/server/administration/users", true},
		{"/api/v1/server/administration", true},
		{"/users/settings", false},
		{"/api/v1/weather/london", false},
		{"/", false},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := isAdminRoute(tt.path); got != tt.want {
				t.Errorf("isAdminRoute(%q) = %v, want %v", tt.path, got, tt.want)
			}
		})
	}
}

// TestIsAdminRoute_ConfiguredAdminPathNotDefault verifies isAdminRoute
// derives the admin prefix from the configured admin.path (via
// config.LoadConfig()/cfg.GetAdminPath(), same pattern as auth.go) instead
// of hardcoding "/server/administration". This is a regression test for a real
// production bug where audit route matching ignored the configured
// server.admin_path. The test installs runtime config directly so it exercises
// the same source of truth used by the middleware.
func TestIsAdminRoute_ConfiguredAdminPathNotDefault(t *testing.T) {
	customAdminPath := "/server/backoffice" // admin.path: backoffice
	setAuditTestConfig(t, "backoffice", "v2")

	if got := isAdminRoute(customAdminPath + "/users"); !got {
		t.Errorf("isAdminRoute(%q) = false, want true - audit.go should derive "+
			"the admin prefix from the configured admin.path (%q) instead of a "+
			"hardcoded \"/server/administration\"", customAdminPath+"/users", customAdminPath)
	}
	if got := isAdminRoute("/api/v2" + customAdminPath + "/users"); !got {
		t.Errorf("isAdminRoute(%q) = false, want true for configured API version", "/api/v2"+customAdminPath+"/users")
	}
	if got := isAdminRoute(customAdminPath + "-other/users"); got {
		t.Errorf("isAdminRoute(%q) = true, want false for a non-boundary prefix", customAdminPath+"-other/users")
	}
}

func setAuditTestConfig(t *testing.T, adminPath, apiVersion string) {
	t.Helper()
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{AdminPath: adminPath, APIVersion: apiVersion}})
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

// TestGetActionFromRequest covers the method-to-action mapping.
func TestGetActionFromRequest(t *testing.T) {
	tests := []struct {
		method string
		path   string
		want   string
	}{
		{"POST", "/server/administration/auth/login", "login"},
		{"POST", "/server/administration/auth/logout", "logout"},
		{"POST", "/server/administration/users", "create"},
		{"PUT", "/server/administration/users/1", "update"},
		{"PATCH", "/server/administration/users/1", "update"},
		{"DELETE", "/server/administration/users/1", "delete"},
		{"HEAD", "/server/administration/users/1", "HEAD"},
	}
	for _, tt := range tests {
		t.Run(tt.method+"_"+tt.path, func(t *testing.T) {
			if got := getActionFromRequest(tt.method, tt.path); got != tt.want {
				t.Errorf("getActionFromRequest(%q, %q) = %q, want %q", tt.method, tt.path, got, tt.want)
			}
		})
	}
}

// TestGetResourceFromPath covers resource-name extraction for both the web
// and API-prefixed admin paths, plus the dashboard-root fallback.
func TestGetResourceFromPath(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/server/administration", "dashboard"},
		{"/server/administration/users", "users"},
		{"/server/administration/users/42", "users"},
		{"/api/v1/server/administration/settings", "settings"},
		{"/api/v1/server/administration", "dashboard"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := getResourceFromPath(tt.path); got != tt.want {
				t.Errorf("getResourceFromPath(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

// TestGetResourceFromPath_ConfiguredAdminPathNotDefault is a regression test
// for the companion half of the hardcoded-prefix bug covered by
// TestIsAdminRoute_ConfiguredAdminPathNotDefault. isAdminRoute was fixed to
// resolve the configured admin.path, but getResourceFromPath still compared
// path[:20]/path[:13] against literal "/api/v1/server/administration" and
// "/server/administration". With a non-default admin.path those literals never matched,
// so nothing was stripped and every audit row recorded the resource as "server"
// - the same value for every admin action, making the audit trail useless for
// telling one action apart from another.
//
// Both helpers share adminRoutePrefixes, and this test configures that runtime
// source directly so the resource parser follows the active server settings.
func TestGetResourceFromPath_ConfiguredAdminPathNotDefault(t *testing.T) {
	setAuditTestConfig(t, "backoffice", "v2")

	tests := []struct {
		path string
		want string
	}{
		{"/server/backoffice", "dashboard"},
		{"/server/backoffice/users", "users"},
		{"/server/backoffice/users/42", "users"},
		{"/api/v2/server/backoffice/settings", "settings"},
		{"/api/v2/server/backoffice", "dashboard"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			if got := getResourceFromPath(tt.path); got != tt.want {
				t.Errorf("getResourceFromPath(%q) = %q, want %q - the admin prefix must "+
					"come from the configured admin.path; a fixed-length strip of the "+
					"default prefix leaves the resource name mangled", tt.path, got, tt.want)
			}
		})
	}
}

// TestAuditLogger_SkipsNonAdminAndSafeMethods verifies the middleware is a
// pure no-op (no error surfaced, handler runs normally) for non-admin routes
// and for GET/OPTIONS on admin routes - it must not attempt to write for
// read-only traffic.
func TestAuditLogger_SkipsNonAdminAndSafeMethods(t *testing.T) {
	db := openAuditTestDB(t)

	tests := []struct {
		name   string
		method string
		path   string
	}{
		{"non-admin route", http.MethodPost, "/api/v1/weather/london"},
		{"admin route but GET", http.MethodGet, "/server/administration/users"},
		{"admin route but OPTIONS", http.MethodOptions, "/server/administration/users"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			})
			handler := AuditLogger(storeForDB(db))(next)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			handler.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", w.Code)
			}
			if h := w.Result().Header.Get("X-Test-Errors"); h != "" {
				t.Errorf("unexpected error header: %s", h)
			}
		})
	}
}

// TestAuditLogger_WritesRowForMutatingAdminRequest is the core behavioral
// test: a mutating request to an admin route should result in a row being
// written to the real audit-log table defined by database.ServerSchema
// (audit_log).
func TestAuditLogger_WritesRowForMutatingAdminRequest(t *testing.T) {
	db := openAuditTestDB(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	})
	handler := AuditLogger(storeForDB(db))(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/server/administration/users", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}

	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM audit_log WHERE action = 'create'").Scan(&count)
	if err != nil {
		t.Fatalf("query audit_log: %v", err)
	}
	if count != 1 {
		t.Errorf("audit_log rows for this request = %d, want 1", count)
	}
}

func TestAuditLogger_AttributesClusterAPIKey(t *testing.T) {
	db := openAuditTestDB(t)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/server/administration/nodes/api-key", nil)
	req = req.WithContext(reqctx.SetValue(req.Context(), "actor", "cluster_api_key"))
	handler := AuditLogger(storeForDB(db))(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)
	var actor string
	if err := db.QueryRow(`SELECT actor_type FROM audit_log WHERE resource_type = 'nodes'`).Scan(&actor); err != nil {
		t.Fatalf("query cluster API key audit actor: %v", err)
	}
	if actor != "cluster_api_key" {
		t.Fatalf("actor_type = %q, want cluster_api_key", actor)
	}
}

// TestAuditLogger_ReportsFailedWrite verifies a failed audit insert is loud in
// the log rather than silent.
//
// The middleware must never fail the request over a broken audit table, but a
// missing or broken audit_log must never drop every admin action with
// no operator-visible signal at all. PART 11 makes recording security-relevant
// actions non-negotiable, which makes a failure to record one a security event
// in its own right.
func TestAuditLogger_ReportsFailedWrite(t *testing.T) {
	// A database with no schema at all, so the insert cannot succeed.
	db, err := sql.Open("sqlite", fmt.Sprintf("file:audit_noschema_%d?mode=memory&cache=shared", time.Now().UnixNano()))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close audit database: %v", err)
		}
	})

	var logged bytes.Buffer
	previousOutput := log.Writer()
	previousFlags := log.Flags()
	log.SetOutput(&logged)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(previousOutput)
		log.SetFlags(previousFlags)
	})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	})
	handler := AuditLogger(storeForDB(db))(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/server/administration/users", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Errorf("status = %d, want 201 - a failed audit write must not fail the request", w.Code)
	}
	if got := logged.String(); !strings.Contains(got, "audit:") {
		t.Errorf("log output = %q, want an \"audit:\" failure line - a dropped audit "+
			"record must be visible to the operator", got)
	}
}

// TestAuditLogger_WritesCanonicalTimestampText is a regression test for the
// mixed-layout bug in audit_log.timestamp.
//
// The column has three producers: this middleware, src/scheduler/scheduler.go
// and src/server/handler/admin_passkey.go. The latter two write canonical
// "YYYY-MM-DD HH:MM:SS" UTC text. AuditLogger used to bind a raw time.Time,
// which modernc.org/sqlite serializes with time.Time.String() - the
// host-LOCAL "2006-01-02 15:04:05.999999999 -0700 MST" form, plus a
// monotonic-clock suffix for values from time.Now(). The single column then
// held two incomparable encodings, which is why the GraphQL request-stats
// reader has to carry an oversized skew prefilter.
//
// The strict time.Parse below is what catches the old code: a
// time.Time.String() value never parses against dbtime.SQLTimestampLayout, in
// any host timezone (a UTC host still yields the "+0000 UTC" zone suffix), so
// this test fails against the raw-time.Time bind and passes only once the
// write goes through dbtime.FormatSQLTimestamp.
func TestAuditLogger_WritesCanonicalTimestampText(t *testing.T) {
	db := openAuditTestDB(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
	})
	handler := AuditLogger(storeForDB(db))(next)

	before := time.Now().UTC().Truncate(time.Second)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/server/administration/users", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}

	after := time.Now().UTC()

	// Scanned untyped, and CAST to TEXT in SQL, so the driver hands back
	// exactly what is on disk. A plain "SELECT timestamp" would trigger
	// modernc.org/sqlite's decltype-driven DATETIME auto-parsing (the
	// declared column type is DATETIME) and hand back a time.Time no matter
	// which text layout was actually stored, hiding the bug this test exists
	// to catch. CAST(... AS TEXT) makes the result an expression with no
	// column decltype, so the driver returns the raw stored bytes.
	var stored interface{}
	if err := db.QueryRow("SELECT CAST(timestamp AS TEXT) FROM audit_log WHERE action = 'create'").Scan(&stored); err != nil {
		t.Fatalf("query audit_log.timestamp: %v", err)
	}

	var text string
	switch value := stored.(type) {
	case string:
		text = value
	case []byte:
		text = string(value)
	default:
		t.Fatalf("audit_log.timestamp scanned as %T (%v), want text - the "+
			"column must hold canonical text written by dbtime.FormatSQLTimestamp", stored, stored)
	}

	parsed, err := time.Parse(dbtime.SQLTimestampLayout, text)
	if err != nil {
		t.Fatalf("audit_log.timestamp = %q does not parse with "+
			"dbtime.SQLTimestampLayout (%q): %v - AuditLogger must bind "+
			"dbtime.FormatSQLTimestamp(now), not a raw time.Time (which "+
			"modernc.org/sqlite stores in the host-local time.Time.String() form)",
			text, dbtime.SQLTimestampLayout, err)
	}

	// Round-trip: the canonical text must denote the same absolute instant the
	// request happened at, so a UTC value was written rather than a local
	// wall-clock reading formatted without its offset.
	parsed = parsed.UTC()
	if parsed.Before(before) || parsed.After(after) {
		t.Errorf("audit_log.timestamp = %q parses to %s, want an instant "+
			"within [%s, %s] - the stored text must be UTC, not local wall-clock",
			text, parsed.Format(time.RFC3339), before.Format(time.RFC3339), after.Format(time.RFC3339))
	}

	// The shared reader path must agree with the strict parse above; any
	// disagreement means the value only survives via a legacy-tolerance layout.
	viaDBTime, ok := dbtime.ParseStoredTimestamp(stored)
	if !ok {
		t.Fatalf("dbtime.ParseStoredTimestamp(%q) reported false for a value this project just wrote", text)
	}
	if !viaDBTime.Equal(parsed) {
		t.Errorf("dbtime.ParseStoredTimestamp(%q) = %s, want %s - the stored value "+
			"must round-trip identically through both parse paths",
			text, viaDBTime.Format(time.RFC3339), parsed.Format(time.RFC3339))
	}
}
