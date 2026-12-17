package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/util"
)

func TestReceivePublicReport(t *testing.T) {
	tests := []struct {
		name        string
		reportName  string
		contentType string
		body        string
		status      int
	}{
		{"legacy csp", "csp", "application/csp-report", `{"csp-report":{"blocked-uri":"https://bad.example"}}`, http.StatusNoContent},
		{"modern csp", "csp", "application/reports+json", `[{"type":"csp-violation"}]`, http.StatusNoContent},
		{"nel", "nel", "application/reports+json", `[{"type":"network-error"}]`, http.StatusNoContent},
		{"javascript error", "error", "application/json", `{"message":"private text"}`, http.StatusNoContent},
		{"unsupported media", "csp", "text/plain", `report`, http.StatusUnsupportedMediaType},
		{"malformed json", "error", "application/json", `not-json`, http.StatusNoContent},
		{"oversized body", "error", "application/json", strings.Repeat(" ", maxPublicReportBytes+1), http.StatusNoContent},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			router := chi.NewRouter()
			router.Post("/api/v1/server/reports/{name}", ReceivePublicReport)
			request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/"+test.reportName, strings.NewReader(test.body))
			request.Header.Set("Content-Type", test.contentType)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status = %d, want %d; body=%s", response.Code, test.status, response.Body.String())
			}
			if response.Code == http.StatusNoContent && response.Body.Len() != 0 {
				t.Fatalf("successful report response body = %q, want empty", response.Body.String())
			}
			if strings.Contains(response.Body.String(), "private text") || strings.Contains(response.Body.String(), "bad.example") {
				t.Fatalf("response leaked report content: %q", response.Body.String())
			}
		})
	}
}

func TestSanitizePublicReportPayloadAllowListsAndRedacts(t *testing.T) {
	payload := []byte(`{"message":"failed at /srv/private/app.js?key=secret","source":"https://example.test/assets/app.js?token=secret","lineno":8,"colno":3,"stack":"Error at /srv/private/app.js:8:3","extra":"must not survive"}`)
	reports := sanitizePublicReportPayload("error", payload, "verbatim-agent")
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	report := reports[0]
	if _, exists := report["extra"]; exists {
		t.Fatal("unapproved error field survived sanitization")
	}
	if report["message"] != "failed at app.js[redacted]" {
		t.Fatalf("message = %q", report["message"])
	}
	if report["source"] != "https://example.test/assets/app.js" {
		t.Fatalf("source = %q", report["source"])
	}
	if report["user_agent"] != "verbatim-agent" {
		t.Fatalf("user agent changed: %q", report["user_agent"])
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "/srv/private") || strings.Contains(string(encoded), "token=secret") {
		t.Fatalf("sanitized report retained sensitive path or query: %s", encoded)
	}
}

func TestSanitizeErrorStackRemovesFileURLPaths(t *testing.T) {
	got := sanitizeStack("Error at file:///srv/private/app.js:8:3")
	if got != "Error at app.js:8:3" {
		t.Fatalf("sanitized stack = %q", got)
	}
}

func TestSanitizeReportingAPIKeepsHeaderUserAgent(t *testing.T) {
	payload := []byte(`[{"type":"deprecation","age":12,"url":"https://example.test/page?token=secret","user_agent":"forged-agent","body":{"message":"notice"}}]`)
	reports := sanitizePublicReportPayload("deprecation", payload, "actual-agent")
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	if reports[0]["user_agent"] != "actual-agent" {
		t.Fatalf("user_agent = %q, want request header", reports[0]["user_agent"])
	}
	if reports[0]["url"] != "https://example.test/page" {
		t.Fatalf("url = %q, want query-free URL", reports[0]["url"])
	}
}

func TestSanitizeDefaultCSPReportUsesCSPAllowList(t *testing.T) {
	payload := []byte(`[{"type":"csp-violation","age":12,"url":"https://example.test/page?token=secret","body":{"blockedURL":"https://blocked.test/script.js?secret=value","violatedDirective":"script-src","operator_secret":"drop"}}]`)
	reports := sanitizePublicReportPayload("default", payload, "browser-agent")
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	body, ok := reports[0]["body"].(map[string]interface{})
	if !ok {
		t.Fatalf("body = %#v, want sanitized map", reports[0]["body"])
	}
	if body["blockedURL"] != "https://blocked.test/script.js" {
		t.Fatalf("blockedURL = %q", body["blockedURL"])
	}
	if _, exists := body["operator_secret"]; exists {
		t.Fatal("unapproved CSP field survived default-group sanitization")
	}
}

func TestSanitizeNELUsesNELFieldNames(t *testing.T) {
	payload := []byte(`[{"type":"network-error","body":{"server_ip":"203.0.113.5","phase":"connection","status_code":0,"private_field":"drop"}}]`)
	reports := sanitizePublicReportPayload("nel", payload, "browser-agent")
	if len(reports) != 1 {
		t.Fatalf("reports = %d, want 1", len(reports))
	}
	body, ok := reports[0]["body"].(map[string]interface{})
	if !ok {
		t.Fatalf("body = %#v, want sanitized map", reports[0]["body"])
	}
	if body["server_ip"] != "203.0.113.5" {
		t.Fatalf("server_ip = %q", body["server_ip"])
	}
	if _, exists := body["private_field"]; exists {
		t.Fatal("unapproved NEL field survived sanitization")
	}
}

func TestPrivacyPatchRejectsRemovedReportIPHashSetting(t *testing.T) {
	err := validatePrivacyPatchKeys(map[string]json.RawMessage{"hash_report_ips": json.RawMessage("true")}, "")
	if err == nil || !strings.Contains(err.Error(), "unknown privacy setting hash_report_ips") {
		t.Fatalf("validatePrivacyPatchKeys error = %v, want removed key rejection", err)
	}
}

func TestPublicReportLogKeepsTheRealClientAddress(t *testing.T) {
	logDir := t.TempDir()
	logger, err := util.NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	previous := securityLogger
	SetSecurityLogger(logger)
	t.Cleanup(func() { SetSecurityLogger(previous) })

	logPublicReport("csp", map[string]interface{}{"blocked-uri": "https://example.test"}, "203.0.113.8")
	logPublicReport("nel", map[string]interface{}{"type": "network-error"}, "203.0.113.8")
	logPublicReport("deprecation", map[string]interface{}{"type": "deprecation", "id": "legacy-api"}, "203.0.113.8")
	contents, err := os.ReadFile(filepath.Join(logDir, "security.log"))
	if err != nil {
		t.Fatalf("read security.log: %v", err)
	}
	if !strings.Contains(string(contents), "from 203.0.113.8:") {
		t.Fatalf("security report log did not preserve the client address: %s", contents)
	}
	if !strings.Contains(string(contents), "security.csp_violation") || !strings.Contains(string(contents), "security.browser_report") {
		t.Fatalf("security report log did not use the specified security event name: %s", contents)
	}
	serverContents, err := os.ReadFile(filepath.Join(logDir, "server.log"))
	if err != nil {
		t.Fatalf("read server.log: %v", err)
	}
	if !strings.Contains(string(serverContents), "security.browser_report") {
		t.Fatalf("server report log did not use the specified browser-report event name: %s", serverContents)
	}
}

func TestSanitizePublicReportURLRedactsOneShotPathAndQuery(t *testing.T) {
	got := sanitizeReportURL("https://example.test/server/auth/verify/secret-token?next=/private#fragment")
	if got != "https://example.test/server/auth/verify/[redacted]" {
		t.Fatalf("sanitized URL = %q", got)
	}
}

func TestPublicReportLimiterSharesBucketByIP(t *testing.T) {
	var limiter publicReportLimiter
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if ok, _ := limiter.allow("192.0.2.1", now, 60, 2); !ok {
		t.Fatal("first report was unexpectedly limited")
	}
	if ok, _ := limiter.allow("192.0.2.1", now, 60, 2); !ok {
		t.Fatal("second report was unexpectedly limited")
	}
	if ok, retry := limiter.allow("192.0.2.1", now, 60, 2); ok || retry != 1 {
		t.Fatalf("third report = (%v, %d), want limited with 1 second retry", ok, retry)
	}
	if ok, _ := limiter.allow("192.0.2.2", now, 60, 2); !ok {
		t.Fatal("separate IP shared another IP's bucket")
	}
}

func TestPublicReportLimiterAppliesReducedBurstImmediately(t *testing.T) {
	var limiter publicReportLimiter
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for range 5 {
		if ok, _ := limiter.allow("192.0.2.1", now, 60, 10); !ok {
			t.Fatal("initial burst was unexpectedly limited")
		}
	}
	if ok, _ := limiter.allow("192.0.2.1", now, 60, 2); !ok {
		t.Fatal("reduced burst should clamp existing tokens to its new capacity")
	}
	if ok, _ := limiter.allow("192.0.2.1", now, 60, 2); !ok {
		t.Fatal("second reduced-burst token was unexpectedly limited")
	}
	if ok, _ := limiter.allow("192.0.2.1", now, 60, 2); ok {
		t.Fatal("bucket exceeded newly configured burst")
	}
}

func TestReceivePublicReportRejectsUnknownNames(t *testing.T) {
	router := chi.NewRouter()
	router.Post("/api/v1/server/reports/{name}", ReceivePublicReport)
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/reports/unknown", strings.NewReader(`{}`))
	request.Header.Set("Content-Type", "application/reports+json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", response.Code)
	}
}
