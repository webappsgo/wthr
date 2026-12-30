package handler

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// newLogsTestRequest builds a bare request/recorder pair for handlers that
// take (http.ResponseWriter, *http.Request) directly.
func newLogsTestRequest(method, target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, nil)
	return r, w
}

func chiRouteParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

func writeLogFile(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func TestLogsHandler_GetLogs(t *testing.T) {
	dir := t.TempDir()
	writeLogFile(t, dir, "server.log", "2025-12-13T10:30:45Z [INFO] [server] first\n2025-12-13T10:30:46Z [ERROR] [db] password=hidden\n2025-12-13T10:30:47Z [INFO] [server] newest\n")
	h := NewLogsHandler(dir)
	r, w := newLogsTestRequest(http.MethodGet, "/logs/server?limit=2")
	r = chiRouteParam(r, "type", "server")
	h.GetLogs(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Data struct {
			Entries    []route.AdminLogEntry `json:"entries"`
			NextCursor *string               `json:"next_cursor"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Data.Entries) != 2 || resp.Data.Entries[0].Message != "newest" || resp.Data.NextCursor == nil {
		t.Fatalf("unexpected first page: %+v", resp)
	}
	if strings.Contains(resp.Data.Entries[1].Message, "hidden") {
		t.Fatalf("secret was not redacted: %+v", resp.Data.Entries[1])
	}
	r, w = newLogsTestRequest(http.MethodGet, "/logs/server?limit=2&cursor="+*resp.Data.NextCursor)
	r = chiRouteParam(r, "type", "server")
	h.GetLogs(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("second page status = %d, body = %s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal second page: %v", err)
	}
	if len(resp.Data.Entries) != 1 || resp.Data.Entries[0].Message != "first" || resp.Data.NextCursor != nil {
		t.Fatalf("unexpected second page: %+v", resp)
	}
}

func TestLogsHandler_ListLogFiles(t *testing.T) {
	dir := t.TempDir()
	writeLogFile(t, dir, "server.log", "entry\n")
	writeLogFile(t, dir, "notes.txt", "ignored\n")
	r, w := newLogsTestRequest(http.MethodGet, "/logs")
	NewLogsHandler(dir).ListLogFiles(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var response struct {
		Data route.AdminLogsResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(response.Data.Files) != 1 || response.Data.Files[0].Type != "server" {
		t.Fatalf("files = %+v", response.Data.Files)
	}
}

func TestLogsHandler_GetLogsRejectsInvalidFilters(t *testing.T) {
	dir := t.TempDir()
	writeLogFile(t, dir, "server.log", "2025-12-13T10:30:45Z [INFO] [server] ready\n")
	for _, target := range []string{"/logs/server?limit=501", "/logs/server?since=2025-12-13T10:30:45-05:00", "/logs/server?cursor=%%%"} {
		r, w := newLogsTestRequest(http.MethodGet, target)
		r = chiRouteParam(r, "type", "server")
		NewLogsHandler(dir).GetLogs(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want %d", target, w.Code, http.StatusBadRequest)
		}
	}
}

func TestLogViewerRedactsStructuredCredentials(t *testing.T) {
	for _, input := range []string{
		`{"password":"json-secret"}`,
		`Authorization: Bearer bearer-secret`,
		`token=plain-secret`,
	} {
		got := redactLogLine(input)
		for _, secret := range []string{"json-secret", "bearer-secret", "plain-secret"} {
			if strings.Contains(got, secret) {
				t.Errorf("redacted %q still contains %q", got, secret)
			}
		}
	}
}

func TestAuditEventMaskingCoversNestedSecretsEmailsAndTokenIDs(t *testing.T) {
	event := service.AuditEvent{
		Actor:   service.Actor{ID: "alice@example.test", UserAgent: "client alice@example.test"},
		Target:  &service.Target{Type: "token", ID: "token_1234567890"},
		Details: map[string]interface{}{"items": []interface{}{map[string]interface{}{"password": "secret-value"}}, "token_id": "token_abcdefghijk"},
	}
	maskAuditEvent(&event)
	encoded, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	for _, sensitive := range []string{"alice@example.test", "secret-value", "token_1234567890", "token_abcdefghijk"} {
		if strings.Contains(string(encoded), sensitive) {
			t.Errorf("masked audit event contains %q: %s", sensitive, encoded)
		}
	}
	if !strings.Contains(string(encoded), "token_ab...") {
		t.Errorf("token ID was not partially masked: %s", encoded)
	}
}

func TestLogsHandler_ParseLine(t *testing.T) {
	h := NewLogsHandler(t.TempDir())

	t.Run("structured line", func(t *testing.T) {
		entry := h.parseLine("[2025-12-13 10:30:45] [INFO] [server] Message here")
		if entry.Timestamp != "2025-12-13 10:30:45" {
			t.Errorf("timestamp = %q", entry.Timestamp)
		}
		if entry.Level != "INFO" {
			t.Errorf("level = %q", entry.Level)
		}
		if entry.Source != "server" {
			t.Errorf("source = %q", entry.Source)
		}
		if entry.Message != "Message here" {
			t.Errorf("message = %q", entry.Message)
		}
	})

	t.Run("unstructured line falls back to defaults", func(t *testing.T) {
		entry := h.parseLine("plain log line without brackets")
		if entry.Level != "INFO" {
			t.Errorf("level = %q, want INFO", entry.Level)
		}
		if entry.Source != "unknown" {
			t.Errorf("source = %q, want unknown", entry.Source)
		}
		if entry.Message != "plain log line without brackets" {
			t.Errorf("message = %q", entry.Message)
		}
	})

	t.Run("malformed bracketed line falls back to defaults", func(t *testing.T) {
		entry := h.parseLine("[incomplete")
		if entry.Message != "[incomplete" {
			t.Errorf("message = %q", entry.Message)
		}
	})
}

func TestLogsHandler_DownloadLogs(t *testing.T) {
	t.Run("missing file returns 404", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("GET", "/logs/server/download")
		r = chiRouteParam(r, "type", "server")
		h.DownloadLogs(w, r)
		if w.Code != 404 {
			t.Fatalf("status = %d, want 404", w.Code)
		}
	})

	t.Run("existing file downloads", func(t *testing.T) {
		dir := t.TempDir()
		writeLogFile(t, dir, "server.log", "hello world\n")
		h := NewLogsHandler(dir)
		r, w := newLogsTestRequest("GET", "/logs/server/download")
		r = chiRouteParam(r, "type", "server")
		h.DownloadLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		if w.Body.String() != "hello world\n" {
			t.Fatalf("body = %q", w.Body.String())
		}
		if w.Header().Get("Content-Type") != "text/plain" {
			t.Errorf("content-type = %q", w.Header().Get("Content-Type"))
		}
	})
}

func TestLogsHandler_ClearLogs(t *testing.T) {
	t.Run("truncates existing file", func(t *testing.T) {
		dir := t.TempDir()
		writeLogFile(t, dir, "server.log", "some content\n")
		h := NewLogsHandler(dir)
		r, w := newLogsTestRequest("POST", "/logs/clear")
		h.ClearLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		data, err := os.ReadFile(h.logFile)
		if err != nil {
			t.Fatalf("read after clear: %v", err)
		}
		if len(data) != 0 {
			t.Fatalf("expected empty file, got %q", data)
		}
	})

	t.Run("missing file returns 500", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("POST", "/logs/clear")
		h.ClearLogs(w, r)
		if w.Code != 500 {
			t.Fatalf("status = %d, want 500", w.Code)
		}
	})
}

func TestLogsHandler_GetLogStats(t *testing.T) {
	dir := t.TempDir()
	content := "" +
		"[2025-12-13 10:00:00] [DEBUG] [db] d\n" +
		"[2025-12-13 10:00:01] [INFO] [server] i\n" +
		"[2025-12-13 10:00:02] [WARN] [server] w\n" +
		"[2025-12-13 10:00:03] [ERROR] [db] e\n" +
		"[2025-12-13 10:00:04] [FATAL] [server] f\n" +
		"[2025-12-13 10:00:05] [INFO] [server] i2\n"
	writeLogFile(t, dir, "server.log", content)
	h := NewLogsHandler(dir)

	r, w := newLogsTestRequest("GET", "/logs/stats")
	h.GetLogStats(w, r)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var response struct {
		Data map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	stats := response.Data
	if stats["total"].(float64) != 6 {
		t.Errorf("total = %v, want 6", stats["total"])
	}
	if stats["info"].(float64) != 2 {
		t.Errorf("info = %v, want 2", stats["info"])
	}
	if stats["debug"].(float64) != 1 {
		t.Errorf("debug = %v, want 1", stats["debug"])
	}
	if stats["error"].(float64) != 1 {
		t.Errorf("error = %v, want 1", stats["error"])
	}
	if stats["fatal"].(float64) != 1 {
		t.Errorf("fatal = %v, want 1", stats["fatal"])
	}
}

func TestLogsHandler_RotateLogs(t *testing.T) {
	t.Run("archives and truncates", func(t *testing.T) {
		dir := t.TempDir()
		writeLogFile(t, dir, "server.log", "log content\n")
		h := NewLogsHandler(dir)

		r, w := newLogsTestRequest("POST", "/logs/rotate")
		h.RotateLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}

		data, err := os.ReadFile(h.logFile)
		if err != nil {
			t.Fatalf("read log file: %v", err)
		}
		if len(data) != 0 {
			t.Errorf("expected truncated log file, got %q", data)
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir: %v", err)
		}
		found := false
		for _, e := range entries {
			if filepath.Ext(e.Name()) == ".log" && e.Name() != "server.log" {
				found = true
			}
		}
		if !found {
			t.Error("expected an archived log file to exist")
		}
	})

	t.Run("missing source file fails", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("POST", "/logs/rotate")
		h.RotateLogs(w, r)
		if w.Code != 500 {
			t.Fatalf("status = %d, want 500", w.Code)
		}
	})
}

func TestLogsHandler_ListArchivedLogs(t *testing.T) {
	dir := t.TempDir()
	writeLogFile(t, dir, "server.log", "current\n")
	writeLogFile(t, dir, "weather_2025-01-01_00-00-00.log", "archived\n")
	writeLogFile(t, dir, "audit.log", "not an archive\n")
	h := NewLogsHandler(dir)

	r, w := newLogsTestRequest("GET", "/logs/archives")
	h.ListArchivedLogs(w, r)
	if w.Code != 200 {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	var resp struct {
		Data struct {
			Archives []map[string]interface{} `json:"archives"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(resp.Data.Archives) != 1 {
		t.Fatalf("archives count = %d, want 1", len(resp.Data.Archives))
	}
	if resp.Data.Archives[0]["name"] != "weather_2025-01-01_00-00-00.log" {
		t.Errorf("archive name = %v", resp.Data.Archives[0]["name"])
	}
}

func writeAuditEvent(t *testing.T, path string, ev service.AuditEvent) {
	t.Helper()
	data, err := json.Marshal(ev)
	if err != nil {
		t.Fatalf("marshal audit event: %v", err)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatalf("open audit log: %v", err)
	}
	defer func() {
		if err := f.Close(); err != nil {
			t.Errorf("close audit fixture: %v", err)
		}
	}()
	if _, err := f.Write(append(data, '\n')); err != nil {
		t.Fatalf("write audit event: %v", err)
	}
}

func sampleAuditEvents(now time.Time) []service.AuditEvent {
	return []service.AuditEvent{
		{
			ID:     "1",
			Time:   now.Add(-2 * time.Hour),
			Event:  "admin.login",
			Actor:  service.Actor{Type: "admin", ID: "alice", IP: "1.2.3.4"},
			Result: "success",
		},
		{
			ID:     "2",
			Time:   now.Add(-1 * time.Hour),
			Event:  "admin.login",
			Actor:  service.Actor{Type: "admin", ID: "bob", IP: "5.6.7.8"},
			Result: "failure",
		},
		{
			ID:     "3",
			Time:   now,
			Event:  "user.delete",
			Actor:  service.Actor{Type: "admin", ID: "alice", IP: "1.2.3.4"},
			Result: "success",
		},
	}
}

func TestFilterAuditEventsSearchesTargetForIP(t *testing.T) {
	now := time.Now().UTC().AddDate(0, 0, -45)
	events := []service.AuditEvent{{
		ID: "1", Time: now, Event: "security.ip_blocked", Category: "security",
		Actor:  service.Actor{Type: "admin", ID: "alice"},
		Target: &service.Target{Type: "ip", ID: "203.0.113.9"},
	}}
	r := httptest.NewRequest(http.MethodGet, "/server/admin/logs/audit?q=203.0.113.9", nil)
	filtered := filterAuditEvents(events, r)
	if len(filtered) != 1 || filtered[0].ID != "1" {
		t.Fatalf("q filter returned %#v, want the matching IP target", filtered)
	}
}

func TestLogsHandler_GetAuditLogs(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("no audit file returns empty", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("GET", "/audit")
		h.GetAuditLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d", w.Code)
		}
		var resp struct {
			Data struct {
				Events []service.AuditEvent `json:"events"`
				Total  int                  `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 0 || len(resp.Data.Events) != 0 {
			t.Fatalf("expected empty events, got %+v", resp.Data)
		}
	})

	t.Run("filters by event type and username", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		for _, ev := range sampleAuditEvents(now) {
			writeAuditEvent(t, auditPath, ev)
		}
		h := NewLogsHandler(dir)

		r, w := newLogsTestRequest("GET", "/audit?event_type=admin.login&username=alice")
		h.GetAuditLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d", w.Code)
		}
		var resp struct {
			Data struct {
				Events []service.AuditEvent `json:"events"`
				Total  int                  `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 1 {
			t.Fatalf("total = %d, want 1", resp.Data.Total)
		}
		if len(resp.Data.Events) != 1 || resp.Data.Events[0].ID != "1" {
			t.Fatalf("unexpected events: %+v", resp.Data.Events)
		}
	})

	t.Run("pagination with limit and offset", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		for _, ev := range sampleAuditEvents(now) {
			writeAuditEvent(t, auditPath, ev)
		}
		h := NewLogsHandler(dir)

		r, w := newLogsTestRequest("GET", "/audit?limit=1&offset=1")
		h.GetAuditLogs(w, r)
		var resp struct {
			Data struct {
				Events []service.AuditEvent `json:"events"`
				Total  int                  `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 3 {
			t.Fatalf("total = %d, want 3", resp.Data.Total)
		}
		if len(resp.Data.Events) != 1 {
			t.Fatalf("events len = %d, want 1", len(resp.Data.Events))
		}
	})

	t.Run("invalid json lines are skipped", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		writeLogFile(t, dir, "audit.log", "not json\n")
		writeAuditEvent(t, auditPath, sampleAuditEvents(now)[0])
		h := NewLogsHandler(dir)

		r, w := newLogsTestRequest("GET", "/audit")
		h.GetAuditLogs(w, r)
		var resp struct {
			Data struct {
				Total int `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 1 {
			t.Fatalf("total = %d, want 1", resp.Data.Total)
		}
	})
}

func TestLogsHandler_DownloadAuditLogs(t *testing.T) {
	t.Run("missing file returns 404", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("GET", "/audit/download")
		h.DownloadAuditLogs(w, r)
		if w.Code != 404 {
			t.Fatalf("status = %d, want 404", w.Code)
		}
	})

	t.Run("existing file downloads", func(t *testing.T) {
		dir := t.TempDir()
		writeLogFile(t, dir, "audit.log", `{"id":"1"}`+"\n")
		h := NewLogsHandler(dir)
		r, w := newLogsTestRequest("GET", "/audit/download")
		h.DownloadAuditLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})
}

func TestLogsHandler_SearchAuditLogs(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	newSearchRequest := func(t *testing.T, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
		return newTestContextJSON(t, "POST", "/audit/search", body)
	}

	t.Run("malformed json returns 400", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newSearchRequest(t, "{not json")
		h.SearchAuditLogs(w, r)
		if w.Code != 400 {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	})

	t.Run("filters by success flag", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		for _, ev := range sampleAuditEvents(now) {
			writeAuditEvent(t, auditPath, ev)
		}
		h := NewLogsHandler(dir)

		successFalse := false
		r, w := newSearchRequest(t, map[string]interface{}{"success": &successFalse})
		h.SearchAuditLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
		var resp struct {
			Data struct {
				Events []service.AuditEvent `json:"events"`
				Total  int                  `json:"total"`
				Limit  int                  `json:"limit"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 1 || resp.Data.Events[0].ID != "2" {
			t.Fatalf("unexpected result: %+v", resp.Data)
		}
		if resp.Data.Limit != 100 {
			t.Fatalf("default limit = %d, want 100", resp.Data.Limit)
		}
	})

	t.Run("filters by ip", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		for _, ev := range sampleAuditEvents(now) {
			writeAuditEvent(t, auditPath, ev)
		}
		h := NewLogsHandler(dir)

		r, w := newSearchRequest(t, map[string]interface{}{"ip": "5.6.7.8"})
		h.SearchAuditLogs(w, r)
		var resp struct {
			Data struct {
				Events []service.AuditEvent `json:"events"`
				Total  int                  `json:"total"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data.Total != 1 || resp.Data.Events[0].ID != "2" {
			t.Fatalf("unexpected result: %+v", resp.Data)
		}
	})

	t.Run("no matches returns empty", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newSearchRequest(t, map[string]interface{}{"event_type": "nonexistent"})
		h.SearchAuditLogs(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})
}

func TestLogsHandler_GetAuditStats(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)

	t.Run("computes aggregate stats", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, "audit.log")
		for _, ev := range sampleAuditEvents(now) {
			writeAuditEvent(t, auditPath, ev)
		}
		h := NewLogsHandler(dir)

		r, w := newLogsTestRequest("GET", "/audit/stats")
		h.GetAuditStats(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}

		var resp struct {
			Data map[string]interface{} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Data["total"].(float64) != 3 {
			t.Errorf("total = %v, want 3", resp.Data["total"])
		}
		if resp.Data["successful"].(float64) != 2 {
			t.Errorf("successful = %v, want 2", resp.Data["successful"])
		}
		if resp.Data["failed"].(float64) != 1 {
			t.Errorf("failed = %v, want 1", resp.Data["failed"])
		}
	})

	t.Run("no audit file returns zeroed stats", func(t *testing.T) {
		h := NewLogsHandler(t.TempDir())
		r, w := newLogsTestRequest("GET", "/audit/stats")
		h.GetAuditStats(w, r)
		if w.Code != 200 {
			t.Fatalf("status = %d, want 200", w.Code)
		}
	})
}

func TestLogsPageFilteringAndLogTypeDeletion(t *testing.T) {
	dir := t.TempDir()
	writeLogFile(t, dir, "server.log", "2025-12-13T10:30:45Z [ERROR] [server] failed request\n2025-12-13T10:30:46Z [WARN] [worker] retrying request\n")
	h := NewLogsHandler(dir)
	previousRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		if template != "admin/admin_logs.tmpl" {
			t.Errorf("template = %q", template)
		}
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	request, response := newLogsTestRequest(http.MethodGet, "/server/administration/logs/server?q=failed")
	request = setURLParam(request, "type", "server")
	h.ShowLogsPage(response, request)
	entries, ok := rendered["entries"].([]logPageEntry)
	if response.Code != http.StatusOK || !ok || len(entries) != 1 || entries[0].Message != "failed request" {
		t.Fatalf("page status=%d data=%#v", response.Code, rendered)
	}
	if refresh := response.Header().Get("Refresh"); refresh != "" {
		t.Fatalf("log page unexpectedly sets an automatic refresh header: %q", refresh)
	}
	refreshURL, ok := rendered["refresh_url"].(string)
	if !ok || !strings.Contains(refreshURL, "q=failed") || !strings.Contains(refreshURL, "refresh=30") || strings.Contains(refreshURL, "cursor=") {
		t.Fatalf("auto-refresh URL does not preserve filters on the first page: %q", refreshURL)
	}
	if rendered["auto_refresh_enabled"] != false || rendered["meta_refresh"] != false {
		t.Fatalf("auto-refresh should be off by default: %#v", rendered)
	}

	request, response = newLogsTestRequest(http.MethodGet, "/server/administration/logs/server?limit=50&q=request&since=2025-12-13T10%3A30%3A44Z&until=2025-12-13T10%3A30%3A47Z&refresh=30&cursor=invalid")
	request = setURLParam(request, "type", "server")
	h.ShowLogsPage(response, request)
	entries, ok = rendered["entries"].([]logPageEntry)
	if response.Code != http.StatusOK || !ok || len(entries) != 2 || entries[0].Message != "retrying request" {
		t.Fatalf("auto-refresh did not render the newest first page: status=%d data=%#v", response.Code, rendered)
	}
	if rendered["auto_refresh_enabled"] != true || rendered["meta_refresh"] != true {
		t.Fatalf("auto-refresh state was not enabled: %#v", rendered)
	}
	refreshURL, ok = rendered["refresh_url"].(string)
	if !ok || !strings.Contains(refreshURL, "limit=50") || !strings.Contains(refreshURL, "q=request") || !strings.Contains(refreshURL, "since=") || !strings.Contains(refreshURL, "until=") || strings.Contains(refreshURL, "refresh=") || strings.Contains(refreshURL, "cursor=") {
		t.Fatalf("disable auto-refresh URL did not preserve filters and clear paging/state: %q", refreshURL)
	}

	writeLogFile(t, dir, "application.log", "preserve this line\n")
	deleteRequest, deleteResponse := newLogsTestRequest(http.MethodDelete, "/api/v1/server/administration/logs/application")
	deleteRequest.Header.Set("Accept", "application/json")
	deleteRequest = setURLParam(deleteRequest, "type", "application.log")
	h.DeleteLogType(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("delete log type status=%d body=%s", deleteResponse.Code, deleteResponse.Body.String())
	}
	if info, err := os.Stat(filepath.Join(dir, "application.log")); err != nil || info.Size() != 0 {
		t.Fatalf("log file after deletion: info=%v err=%v", info, err)
	}

	for _, blockedType := range []string{"audit", "../wthr.log", "missing.log"} {
		request, response := newLogsTestRequest(http.MethodDelete, "/api/v1/server/administration/logs/"+blockedType)
		request.Header.Set("Accept", "application/json")
		request = setURLParam(request, "type", blockedType)
		h.DeleteLogType(response, request)
		if response.Code != http.StatusForbidden && response.Code != http.StatusNotFound {
			t.Errorf("delete %q status=%d body=%s", blockedType, response.Code, response.Body.String())
		}
	}
}

func TestAuditPageRendersFilteredEventsAndMaskedExports(t *testing.T) {
	dir := t.TempDir()
	h := NewLogsHandler(dir)
	event := service.AuditEvent{
		ID: "01JHZQ8M3K5N7P9R2T4V6W8X0Y", Time: time.Date(2025, 1, 15, 10, 30, 0, 0, time.UTC),
		Event: "admin.login", Category: "authentication", Severity: "info", Result: "success",
		Actor:   service.Actor{Type: "admin", ID: "alice@example.test", IP: "192.0.2.5"},
		Details: map[string]interface{}{"password": "hidden-secret", "email": "alice@example.test", "safe": "ok"},
	}
	line, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	writeLogFile(t, dir, h.auditFile, string(line)+"\n")
	previousRenderer := middleware.RenderHTML
	var rendered map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		if template != "admin/logs.tmpl" {
			t.Errorf("template = %q", template)
		}
		rendered = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	r, w := newLogsTestRequest(http.MethodGet, "/server/administration/logs/audit?date=all")
	h.ShowAuditPage(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	rows, ok := rendered["entries"].([]service.AuditEvent)
	if !ok || len(rows) != 1 {
		t.Fatalf("entries = %#v", rendered["entries"])
	}
	if rows[0].Actor.ID == "alice@example.test" || rows[0].Details["password"] != "[redacted]" {
		t.Fatalf("sensitive fields were not masked: %+v", rows[0])
	}
	r, w = newLogsTestRequest(http.MethodGet, "/server/administration/logs/audit?date=all&export=json&range=full")
	h.ShowAuditPage(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Disposition"), "audit-logs.json") {
		t.Fatalf("export status=%d disposition=%q", w.Code, w.Header().Get("Content-Disposition"))
	}
	for _, secret := range []string{"hidden-secret", "alice@example.test"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("export contains unmasked value %q", secret)
		}
	}
}

func TestWriteSSEEvent(t *testing.T) {
	response := httptest.NewRecorder()
	if err := writeSSEEvent(response, "update", map[string]string{"status": "ready"}); err != nil {
		t.Fatalf("write event: %v", err)
	}
	if got, want := response.Body.String(), "event: update\ndata: {\"status\":\"ready\"}\n\n"; got != want {
		t.Fatalf("event body = %q, want %q", got, want)
	}
	if err := writeSSEEvent(httptest.NewRecorder(), "update", make(chan int)); err == nil {
		t.Fatal("expected unsupported event data to fail JSON encoding")
	}
}

func TestAuditCSVExportNeutralizesSpreadsheetFormulas(t *testing.T) {
	logs := NewLogsHandler(t.TempDir())
	event := service.AuditEvent{
		Time:   time.Date(2025, 1, 15, 10, 30, 0, 0, time.UTC),
		Event:  "=HYPERLINK(\"https://example.invalid\")",
		Actor:  service.Actor{Type: "user", ID: "@SUM(1,1)", IP: " +1+1"},
		Result: "success",
	}
	response := httptest.NewRecorder()
	logs.exportAuditEvents(response, httptest.NewRequest(http.MethodGet, "/?format=csv", nil), []service.AuditEvent{event}, "csv")
	rows, err := csv.NewReader(strings.NewReader(response.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv export: %v", err)
	}
	if got, want := rows[1][1], "'=HYPERLINK(\"https://example.invalid\")"; got != want {
		t.Errorf("event cell = %q, want %q", got, want)
	}
	if got, want := rows[1][2], "user @********"; got != want {
		t.Errorf("actor cell = %q, want %q", got, want)
	}
	if got, want := rows[1][4], "' +1+1"; got != want {
		t.Errorf("IP cell = %q, want %q", got, want)
	}
}
