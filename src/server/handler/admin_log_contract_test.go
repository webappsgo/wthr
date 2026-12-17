package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

func TestValidateCustomLogFormat(t *testing.T) {
	tests := []struct {
		name  string
		value string
		valid bool
	}{
		{name: "known variables", value: "{datetime} {remote_ip} {method} {path} {request_id}", valid: true},
		{name: "literal text", value: "access event", valid: true},
		{name: "unknown variable", value: "{password}", valid: false},
		{name: "unclosed variable", value: "{remote_ip", valid: false},
		{name: "oversized", value: strings.Repeat("x", 4097), valid: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateCustomLogFormat(test.value)
			if (err == nil) != test.valid {
				t.Fatalf("validateCustomLogFormat(%q) error=%v, valid=%t", test.value, err, test.valid)
			}
		})
	}
}

func TestLoggingSettingsPatchValidatesBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  access:\n    type: apache\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	handler := NewLoggingHandler(t.TempDir())
	tests := []struct {
		name   string
		body   string
		status int
	}{
		{name: "valid partial update", body: `{"log":{"access":{"type":"json"}}}`, status: http.StatusOK},
		{name: "custom rejected for non access kind", body: `{"log":{"server":{"type":"custom"}}}`, status: http.StatusUnprocessableEntity},
		{name: "unknown field rejected", body: `{"log":{"unknown":{"type":"text"}}}`, status: http.StatusUnprocessableEntity},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r, w := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/logs/settings", json.RawMessage(test.body))
			handler.UpdateSettings(w, r)
			if w.Code != test.status {
				t.Fatalf("status=%d body=%s, want %d", w.Code, w.Body.String(), test.status)
			}
		})
	}
	value, exists, err := config.ReadSetting("log.access.type")
	if err != nil || !exists || value != "json" {
		t.Fatalf("access type=(%v,%t,%v), want json", value, exists, err)
	}
	value, exists, err = config.ReadSetting("log.server.type")
	if err != nil || exists {
		t.Fatalf("invalid update changed server format=(%v,%t,%v)", value, exists, err)
	}
}

func TestAdminLogSettingsUsesDocumentedNestedShape(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	settings, err := currentAdminLogSettings()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["log"]; !ok {
		t.Fatalf("settings response omitted log: %s", encoded)
	}
	if _, ok := body["allowed_types"]; !ok {
		t.Fatalf("settings response omitted allowed_types: %s", encoded)
	}
	var logSettings map[string]json.RawMessage
	if err := json.Unmarshal(body["log"], &logSettings); err != nil {
		t.Fatal(err)
	}
	if _, ok := logSettings["access"]; !ok {
		t.Fatalf("nested log response omitted access: %s", encoded)
	}
}

func TestLoggingHandlerTestFormatIsStableAndDoesNotPersist(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	handler := NewLoggingHandler(t.TempDir())
	request := route.AdminLogFormatTestRequest{Kind: "access", Type: "json"}
	r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/logs/test-format", request)
	handler.TestFormat(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var envelope struct {
		Data route.AdminLogFormatTestResponse `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(envelope.Data.Line, "192.0.2.1") {
		t.Fatalf("sample line=%q", envelope.Data.Line)
	}
	if envelope.Data.Kind != "access" || envelope.Data.Type != "json" {
		t.Fatalf("test-format result=%+v", envelope.Data)
	}
	if value, exists, err := config.ReadSetting("log.access.type"); err != nil || exists {
		t.Fatalf("format test persisted a setting: (%v,%t,%v)", value, exists, err)
	}
}

func TestClearLogsFormRejectsProtectedFilesAndClearsOnlyConfirmedLog(t *testing.T) {
	dir := t.TempDir()
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Web.CSRF.Enabled = false
	cfg.Server.Logs.Audit.Filename = "audit.log"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, _ map[string]interface{}) {
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	logsDir := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(logsDir, "server.log")
	if err := os.WriteFile(logFile, []byte("one\ntwo\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	handler := NewLogsHandler(logsDir)
	auditType := strings.TrimSuffix(handler.auditFile, filepath.Ext(handler.auditFile))
	for _, test := range []struct {
		name   string
		typ    string
		form   string
		status int
	}{
		{name: "confirmation required", typ: "server", form: "confirm=no", status: http.StatusUnprocessableEntity},
		{name: "audit log protected", typ: auditType, form: "confirm=CLEAR", status: http.StatusForbidden},
		{name: "unknown log rejected", typ: "missing", form: "confirm=CLEAR", status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/server/administration/logs/"+test.typ+"/clear", strings.NewReader(test.form))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r = setURLParam(r, "type", test.typ)
			w := httptest.NewRecorder()
			handler.ClearLogsForm(w, r)
			if w.Code != test.status {
				t.Fatalf("ClearLogsForm(%s) = %d %s", test.typ, w.Code, w.Body.String())
			}
		})
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/logs/server/clear", strings.NewReader("confirm=CLEAR"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = setURLParam(r, "type", "server")
	w := httptest.NewRecorder()
	handler.ClearLogsForm(w, r)
	data, err := os.ReadFile(logFile)
	if w.Code != http.StatusSeeOther || err != nil || len(data) != 0 {
		t.Fatalf("confirmed clear = %d, file=%q, err=%v", w.Code, data, err)
	}
}

func TestLoggingHandlerTestFormatCoversEveryDocumentedKindAndFormat(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	handler := NewLoggingHandler(t.TempDir())
	for kind, formats := range logFormatChoices {
		for _, format := range formats {
			t.Run(kind+"/"+format, func(t *testing.T) {
				request := route.AdminLogFormatTestRequest{Kind: kind, Type: format}
				if format == "custom" {
					request.Custom = "{time} {remote_ip} {method} {path} {status} {bytes} {latency} {latency_ms} {request_id}"
				}
				r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/logs/test-format", request)
				handler.TestFormat(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("test-format %s/%s = %d %s", kind, format, w.Code, w.Body.String())
				}
				var envelope struct {
					Data route.AdminLogFormatTestResponse `json:"data"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
					t.Fatal(err)
				}
				if envelope.Data.Kind != kind || envelope.Data.Type != format || envelope.Data.Line == "" {
					t.Fatalf("test-format %s/%s response = %+v", kind, format, envelope.Data)
				}
				if (kind == "access" || kind == "security") && !strings.Contains(envelope.Data.Line, "192.0.2.1") {
					t.Fatalf("test-format %s/%s omitted the documentation address: %q", kind, format, envelope.Data.Line)
				}
			})
		}
	}
}

func TestFail2banFilesUseOnlyGeneratedPathsAndNames(t *testing.T) {
	files := buildFail2banFiles(filepath.Join("/var", "log", "wthr"))
	if files.Filter.File != "wthr.conf" || files.Filter.InstallTo != "/etc/fail2ban/filter.d/" {
		t.Fatalf("filter metadata=%+v", files.Filter)
	}
	if files.Jail.File != "wthr.local" || files.Jail.InstallTo != "/etc/fail2ban/jail.d/" {
		t.Fatalf("jail metadata=%+v", files.Jail)
	}
	if !strings.Contains(files.Jail.Content, "logpath  = /var/log/wthr/security.log") {
		t.Fatalf("jail content=%q", files.Jail.Content)
	}
}

func TestEncodeLogExportKeepsRawLinesAndWrapsJSON(t *testing.T) {
	stamp := mustParseLogTime(t, "2024-01-01T00:00:00Z")
	raw := `127.0.0.1 - - [01/Jan/2024:00:00:00 +0000] "GET /healthz HTTP/1.1" 200 10 "-" "agent" "request-id" token=preserve-this`
	entries := []exportLine{{raw: raw, stamp: stamp}}
	textData, err := encodeLogExport(entries, "access", "text")
	if err != nil || string(textData) != raw+"\n" {
		t.Fatalf("text export=%q, err=%v", textData, err)
	}
	cefData, err := encodeLogExport(entries, "security", "cef")
	if err != nil || string(cefData) != raw+"\n" {
		t.Fatalf("CEF export=%q, err=%v", cefData, err)
	}
	jsonData, err := encodeLogExport(entries, "access", "json")
	if err != nil {
		t.Fatal(err)
	}
	var wrapped struct {
		Time string `json:"time"`
		Line string `json:"line"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(jsonData), &wrapped); err != nil {
		t.Fatal(err)
	}
	if wrapped.Time != stamp.Format(time.RFC3339Nano) || wrapped.Line != raw {
		t.Fatalf("NDJSON export=%+v", wrapped)
	}
}

func TestWalkExportLinesFiltersRFC5424Timestamps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "security.log")
	content := "<134>1 2024-01-01T00:00:00Z host app 42 ID47 [event@48577 action=old] old event\n" +
		"<134>1 2024-01-01T00:01:00Z host app 42 ID47 [event@48577 action=current] current event\n" +
		"<134>1 2024-01-01T00:02:00Z host app 42 ID47 [event@48577 action=new] new event\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	since := mustParseLogTime(t, "2024-01-01T00:01:00Z")
	until := mustParseLogTime(t, "2024-01-01T00:01:00Z")
	var got []exportLine
	count, err := walkExportLines(file, info.Size(), since, until, "current", 10, func(entry exportLine) error {
		got = append(got, entry)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || len(got) != 1 || !strings.Contains(got[0].raw, "current event") || !got[0].stamp.Equal(since) {
		t.Fatalf("RFC 5424 export filter count=%d entries=%+v", count, got)
	}
}

func TestEncodeLogExportPreservesStoredJSONEntry(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  server:\n    type: json\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	raw := `{"time":"2024-01-01T00:00:00Z","level":"INFO","msg":"ready"}`
	data, err := encodeLogExport([]exportLine{{raw: raw, stamp: mustParseLogTime(t, "2024-01-01T00:00:00Z")}}, "server", "json")
	if err != nil {
		t.Fatal(err)
	}
	var wrapped struct {
		Time  string         `json:"time"`
		Entry map[string]any `json:"entry"`
		Line  string         `json:"line"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(data), &wrapped); err != nil {
		t.Fatal(err)
	}
	if wrapped.Entry["msg"] != "ready" || wrapped.Line != "" {
		t.Fatalf("stored JSON export=%+v", wrapped)
	}
}

func TestLogSettingsFormsAndFormatHelpers(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	previousConfig := config.GetGlobalConfig()
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Web.CSRF.Enabled = false
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	handler := NewLoggingHandler(t.TempDir())
	previousRenderer := middleware.RenderHTML
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, _ string, data map[string]interface{}) {
		renderedData = data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	form := strings.Join([]string{
		"log.access.type=apache", "log.server.type=text", "log.error.type=text", "log.audit.type=json",
		"log.security.type=fail2ban", "log.debug.type=text", "log.syslog.enabled=false", "log.syslog.transport=udp",
		"log.syslog.app_name=wthr", "log.syslog.facility=local0",
	}, "&")
	request := httptest.NewRequest(http.MethodPost, "/server/administration/logs/settings", strings.NewReader(form))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response := httptest.NewRecorder()
	handler.SaveSettingsForm(response, request)
	if response.Code != http.StatusSeeOther || !strings.HasSuffix(response.Header().Get("Location"), "/settings") {
		t.Fatalf("settings form = %d location=%q", response.Code, response.Header().Get("Location"))
	}

	config.SetGlobalConfig(cfg)
	request = httptest.NewRequest(http.MethodPost, "/server/administration/logs/settings", strings.NewReader("kind=security&type=fail2ban"))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response = httptest.NewRecorder()
	handler.TestFormatForm(response, request)
	if response.Code != http.StatusOK || renderedData["sample_line"] == "" {
		t.Fatalf("format test form = %d data=%#v", response.Code, renderedData)
	}

	entry := &service.LogEntry{Timestamp: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), RemoteAddr: "192.0.2.2", Method: "GET", Path: "/", StatusCode: 200, DeviceVendor: "vendor", DeviceProduct: "product", DeviceVersion: "1", SignatureID: "signature", Name: "event"}
	for _, test := range []struct{ kind, format string }{
		{"access", "custom"}, {"security", "syslog"}, {"security", "cef"}, {"security", "json"},
		{"security", "text"}, {"audit", "json"}, {"server", "json"}, {"error", "json"}, {"debug", "text"},
	} {
		if got := formatLogSample(test.kind, test.format, "{method} {path}", entry); got == "" {
			t.Errorf("formatLogSample(%s,%s) returned empty", test.kind, test.format)
		}
	}

	patch := route.AdminSyslogSettingsPatch{Enabled: logTestBoolPointer(true), Address: logTestStringPointer("logs.example.test:514"), Transport: logTestStringPointer("tcp"), AppName: logTestStringPointer("wthr"), Facility: logTestStringPointer("local0"), TLSCAFile: logTestStringPointer("/etc/ssl/ca.pem")}
	configuration := route.AdminSyslogConfiguration{}
	applySyslogPatch(&configuration, &patch)
	if !configuration.Enabled || configuration.Address != "logs.example.test:514" || configuration.TLSCAFile != "/etc/ssl/ca.pem" {
		t.Fatalf("syslog patch = %+v", configuration)
	}
	updates := make(map[string]any)
	appendSyslogUpdates(updates, patch)
	if updates["log.syslog.address"] != "logs.example.test:514" || updates["log.syslog.tls_ca_file"] != "ca.pem" {
		t.Fatalf("syslog updates = %#v", updates)
	}

	if err := config.WriteSetting("log.access.type", "json"); err != nil {
		t.Fatal(err)
	}
	if err := config.WriteSetting("log.custom", "temporary"); err != nil {
		t.Fatal(err)
	}
	rollbackLogSettings(map[string]logSettingSnapshot{
		"log.access.type": {value: "apache", exists: true},
		"log.custom":      {exists: false},
	}, []string{"log.access.type", "log.custom"})
	if value, _, err := config.ReadSetting("log.access.type"); err != nil || value != "apache" {
		t.Fatalf("rolled-back access format=(%v,%v)", value, err)
	}
	if _, exists, err := config.ReadSetting("log.custom"); err != nil || exists {
		t.Fatalf("rolled-back custom format exists=%t err=%v", exists, err)
	}
}

func logTestBoolPointer(value bool) *bool { return &value }

func logTestStringPointer(value string) *string { return &value }

func TestLogExportQueryMatchesRawLineCaseSensitively(t *testing.T) {
	path := filepath.Join(t.TempDir(), "server.log")
	content := "2024-01-01T00:00:00Z [INFO] Event\n2024-01-01T00:00:01Z [INFO] event\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	count, err := walkExportLines(file, info.Size(), time.Time{}, time.Time{}, "Event", 10, func(entry exportLine) error {
		got = append(got, entry.raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || len(got) != 1 || !strings.HasSuffix(got[0], "Event") {
		t.Fatalf("query result count=%d entries=%q", count, got)
	}
}

func TestLoggingPagesFail2banDownloadsAndExportRoutes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.yml"), []byte("log:\n  security:\n    type: fail2ban\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", dir)
	logsDir := t.TempDir()
	logLine := "2024-01-01T00:00:00Z [security] Failed login attempt from 192.0.2.1 for user sample\n"
	if err := os.WriteFile(filepath.Join(logsDir, "security.log"), []byte(logLine), 0600); err != nil {
		t.Fatal(err)
	}
	handler := NewLoggingHandler(logsDir)
	settingsResponse := httptest.NewRecorder()
	handler.GetSettings(settingsResponse, httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/logs/settings", nil))
	if settingsResponse.Code != http.StatusOK {
		t.Fatalf("get settings status=%d body=%s", settingsResponse.Code, settingsResponse.Body.String())
	}
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	for _, test := range []struct {
		name string
		call func(http.ResponseWriter, *http.Request)
		want string
	}{
		{"settings", handler.ShowSettingsPage, "admin/admin_log_settings.tmpl"},
		{"fail2ban", handler.ShowFail2banPage, "admin/admin_logs_fail2ban.tmpl"},
	} {
		response := httptest.NewRecorder()
		test.call(response, httptest.NewRequest(http.MethodGet, "/server/administration/logs/settings", nil))
		if response.Code != http.StatusOK || renderedTemplate != test.want {
			t.Fatalf("%s page = %d %q", test.name, response.Code, renderedTemplate)
		}
	}

	for _, part := range []string{"", "filter", "jail"} {
		target := "/api/v1/server/administration/logs/fail2ban"
		if part != "" {
			target += "?part=" + part
		}
		response := httptest.NewRecorder()
		handler.GenerateFail2ban(response, httptest.NewRequest(http.MethodGet, target, nil))
		if response.Code != http.StatusOK {
			t.Fatalf("fail2ban %q status = %d body=%s", part, response.Code, response.Body.String())
		}
		if part != "" {
			if response.Header().Get("Content-Type") != "text/plain; charset=utf-8" || !strings.Contains(response.Header().Get("Content-Disposition"), "attachment") {
				t.Fatalf("fail2ban %q download headers = %#v", part, response.Header())
			}
			if !strings.Contains(response.Body.String(), "[Definition]") && part == "filter" {
				t.Fatalf("filter download lacks generated rules: %s", response.Body.String())
			}
			if !strings.Contains(response.Body.String(), "logpath") && part == "jail" {
				t.Fatalf("jail download lacks generated log path: %s", response.Body.String())
			}
		} else {
			var envelope struct {
				OK   bool `json:"ok"`
				Data struct {
					Filter struct {
						File      string `json:"file"`
						InstallTo string `json:"install_to"`
						Content   string `json:"content"`
					} `json:"filter"`
					Jail struct {
						File      string `json:"file"`
						InstallTo string `json:"install_to"`
						Content   string `json:"content"`
					} `json:"jail"`
				} `json:"data"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil || !envelope.OK {
				t.Fatalf("fail2ban generated response = %s, decode error = %v", response.Body.String(), err)
			}
			if envelope.Data.Filter.InstallTo != "/etc/fail2ban/filter.d/" || !strings.HasSuffix(envelope.Data.Filter.File, ".conf") || !strings.Contains(envelope.Data.Filter.Content, "<HOST>") {
				t.Errorf("filter response = %+v", envelope.Data.Filter)
			}
			if envelope.Data.Jail.InstallTo != "/etc/fail2ban/jail.d/" || !strings.HasSuffix(envelope.Data.Jail.File, ".local") || !strings.Contains(envelope.Data.Jail.Content, filepath.Join(logsDir, "security.log")) {
				t.Errorf("jail response = %+v", envelope.Data.Jail)
			}
		}
	}
	response := httptest.NewRecorder()
	handler.GenerateFail2ban(response, httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/logs/fail2ban?part=unknown", nil))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid fail2ban part status = %d", response.Code)
	}
	if err := config.WriteSetting("log.security.type", "text"); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.GenerateFail2ban(response, httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/logs/fail2ban", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("disabled fail2ban status = %d", response.Code)
	}
	response = httptest.NewRecorder()
	handler.ShowFail2banPage(response, httptest.NewRequest(http.MethodGet, "/server/administration/logs/fail2ban", nil))
	if response.Code != http.StatusConflict {
		t.Fatalf("disabled fail2ban page status = %d", response.Code)
	}
	if err := config.WriteSetting("log.security.type", "fail2ban"); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name   string
		query  string
		status int
	}{
		{"valid", "?limit=1", http.StatusOK},
		{"valid json", "?format=json", http.StatusOK},
		{"invalid type", "?limit=0", http.StatusUnprocessableEntity},
		{"invalid format", "?format=cef", http.StatusUnprocessableEntity},
		{"invalid time", "?since=not-a-time", http.StatusBadRequest},
		{"reversed time range", "?since=2024-01-02T00:00:00Z&until=2024-01-01T00:00:00Z", http.StatusBadRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/logs/export/security"+test.query, nil)
			withLogExportRouteParam(r, "security")
			w := httptest.NewRecorder()
			handler.ExportLog(w, r)
			if w.Code != test.status {
				t.Fatalf("export status = %d, body=%s, want %d", w.Code, w.Body.String(), test.status)
			}
			if test.name == "valid" && w.Body.String() != logLine {
				t.Fatalf("export body = %q, want %q", w.Body.String(), logLine)
			}
			if test.name == "valid json" {
				if w.Header().Get("Content-Type") != "application/x-ndjson" || !strings.Contains(w.Header().Get("Content-Disposition"), ".ndjson") || w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("JSON export headers = %#v", w.Header())
				}
				var entry struct {
					Time string `json:"time"`
					Line string `json:"line"`
				}
				if err := json.Unmarshal(bytes.TrimSpace(w.Body.Bytes()), &entry); err != nil || entry.Time != "2024-01-01T00:00:00Z" || entry.Line != logLine[:len(logLine)-1] {
					t.Fatalf("JSON export entry = %+v, error = %v", entry, err)
				}
			}
		})
	}
	missingRequest := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/logs/export/debug", nil)
	withLogExportRouteParam(missingRequest, "debug")
	missingResponse := httptest.NewRecorder()
	handler.ExportLog(missingResponse, missingRequest)
	if missingResponse.Code != http.StatusNotFound {
		t.Fatalf("missing log export status = %d", missingResponse.Code)
	}

	for _, call := range []func(http.ResponseWriter, *http.Request){handler.SaveSettingsForm, handler.TestFormatForm} {
		response := httptest.NewRecorder()
		call(response, httptest.NewRequest(http.MethodPost, "/server/administration/logs/settings", strings.NewReader("type=json")))
		if response.Code != http.StatusForbidden || renderedTemplate != "admin/admin_log_settings.tmpl" {
			t.Fatalf("CSRF refusal = %d %q", response.Code, renderedTemplate)
		}
	}
}

func withLogExportRouteParam(r *http.Request, value string) {
	routeContext := chi.NewRouteContext()
	routeContext.URLParams.Add("type", value)
	*r = *r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, routeContext))
}

func mustParseLogTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
