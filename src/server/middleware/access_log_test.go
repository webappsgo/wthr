package middleware

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	utils "github.com/webappsgo/wthr/src/util"
)

// TestAccessLogger_WritesRequestLine verifies AccessLogger produces an
// access.log entry containing the method, path, and status code for a
// completed request.
func TestAccessLogger_WritesRequestLine(t *testing.T) {
	logDir := t.TempDir()
	logger, err := utils.NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := AccessLogger(logger)(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	data, err := os.ReadFile(filepath.Join(logDir, "access.log"))
	if err != nil {
		t.Fatalf("read access.log: %v", err)
	}
	got := string(data)
	if got == "" {
		t.Fatal("access.log is empty, want a logged request line")
	}
	for _, want := range []string{"GET", "/api/v1/weather", "200"} {
		if !strings.Contains(got, want) {
			t.Errorf("access.log = %q, want it to contain %q", got, want)
		}
	}
}

func TestRedactOneShotTokenPath(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{"/server/auth/verify/secret-token", "/server/auth/verify/[redacted]"},
		{"/server/auth/activate/secret-token", "/server/auth/activate/[redacted]"},
		{"/server/auth/invite/user/secret-token", "/server/auth/invite/user/[redacted]"},
		{"/server/auth/invite/server/secret-token", "/server/auth/invite/server/[redacted]"},
		{"/server/auth/login", "/server/auth/login"},
	}
	for _, test := range tests {
		if got := RedactOneShotTokenPath(test.path); got != test.want {
			t.Errorf("RedactOneShotTokenPath(%q) = %q, want %q", test.path, got, test.want)
		}
	}
}

// TestAccessLoggerRecordsAuthenticatedUsername verifies the access log
// includes the username from the authenticated request context.
func TestAccessLoggerRecordsAuthenticatedUsername(t *testing.T) {
	logDir := t.TempDir()
	logger, err := utils.NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	accessLogger := AccessLogger(logger)(next)

	// Mirrors exactly what auth.go / token_auth.go set: a *model.User,
	// not a map[string]interface{}.
	setUser := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := reqctx.SetValue(r.Context(), UserContextKey, &model.User{ID: 1, Username: "alice"})
		r = r.WithContext(ctx)
		accessLogger.ServeHTTP(w, r)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	setUser.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	data, err := os.ReadFile(filepath.Join(logDir, "access.log"))
	if err != nil {
		t.Fatalf("read access.log: %v", err)
	}
	got := string(data)
	if !strings.Contains(got, "alice") {
		t.Errorf("access.log = %q, want it to contain username %q", got, "alice")
	}
}

// TestAccessLoggerWithFormat_WritesFormattedLine verifies the
// format-configurable variant also produces output via the formatter and
// logger.Write path, for a representative format.
func TestAccessLoggerWithFormat_WritesFormattedLine(t *testing.T) {
	logDir := t.TempDir()
	logger, err := utils.NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	formatter := service.NewLogFormatter(service.LogFormatText)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := AccessLoggerWithFormat(logger, formatter)(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}

	// AccessLoggerWithFormat writes through logger.Write, which appends to
	// access.log per utils.Logger's Write implementation.
	data, err := os.ReadFile(filepath.Join(logDir, "access.log"))
	if err != nil {
		t.Fatalf("read access.log: %v", err)
	}
	if len(data) == 0 {
		t.Error("access.log is empty, want a formatted access log line written via logger.Write")
	}
}

func TestAccessLoggerSuppressesSuccessfulHealthAndRecordsFailures(t *testing.T) {
	logDir := t.TempDir()
	logger, err := utils.NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	handler := AccessLoggerWithFormat(logger, service.NewLogFormatter(service.LogFormatApache))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	for _, tc := range []struct {
		path   string
		status int
	}{{"/server/healthz", http.StatusOK}, {"/api/v1/server/healthz", http.StatusOK}, {"/api/healthz", http.StatusOK}, {"/healthz", http.StatusServiceUnavailable}} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if recorder.Code != tc.status {
			t.Fatalf("%s status = %d, want %d", tc.path, recorder.Code, tc.status)
		}
	}
	access, err := os.ReadFile(filepath.Join(logDir, "access.log"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(access), "/server/healthz") || strings.Contains(string(access), "/api/v1/server/healthz") || strings.Contains(string(access), "/api/healthz") {
		t.Errorf("successful health checks were logged: %q", access)
	}
	if !strings.Contains(string(access), "/healthz") {
		t.Errorf("failed health check was not logged: %q", access)
	}
	errorLog, err := os.ReadFile(filepath.Join(logDir, "error.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(errorLog), "Health check failed") {
		t.Errorf("failed health check was not recorded as an error: %q", errorLog)
	}
}
