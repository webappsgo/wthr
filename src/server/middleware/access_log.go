package middleware

import (
	"net/http"
	"strings"
	"sync"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

var accessFormatWarnings sync.Map

// AccessLogger creates middleware for logging HTTP requests
// AI.md requirements: Supports 7 log formats
func AccessLogger(logger *util.Logger) func(http.Handler) http.Handler {
	return AccessLoggerWithFormat(logger, service.NewLogFormatter(service.LogFormatApache))
}

// AccessLoggerWithFormat creates middleware for logging HTTP requests with configurable format
// AI.md requirements: Support 7 log formats (apache, nginx, json, fail2ban, syslog, cef, text)
func AccessLoggerWithFormat(logger *util.Logger, formatter *service.LogFormatter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			entry := service.ExtractLogEntry(r, start, ww.Status(), ww.BytesWritten())
			entry.Path = sanitizePublicString(RedactOneShotTokenPath(entry.Path), "url")
			if successfulHealthRequest(r, entry.StatusCode) {
				return
			}

			if user, exists := reqctx.GetValue(r.Context(), UserContextKey); exists {
				if u, ok := user.(*model.User); ok && u != nil {
					entry.Username = u.Username
				}
			}

			logLine := formatter.Format(entry)
			logger.Write(logLine)
			if isHealthRequest(r) && (entry.StatusCode < 200 || entry.StatusCode >= 300) {
				logger.Error("Health check failed: %s %s status=%d request_id=%s", entry.Method, entry.Path, entry.StatusCode, entry.RequestID)
			}

			if entry.RequestTime > 1.0 {
				logger.Error("Slow request: %s %s took %.3fs", entry.Method, entry.Path, entry.RequestTime)
			}
		})
	}
}

// ConfiguredAccessLogger selects the access format from the merged server settings.
func ConfiguredAccessLogger(logger *util.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			format := "apache"
			if value, exists, err := config.ReadSetting("log.access.type"); err != nil {
				warnAccessFormatOnce(logger, "read:log.access.type", "Unable to read log.access.type; using apache access logs: %v", err)
			} else if exists {
				if configured, ok := value.(string); ok && configured != "" {
					format = configured
				}
			}
			var formatter *service.LogFormatter
			switch format {
			case "apache":
				formatter = service.NewLogFormatter(service.LogFormatApache)
			case "nginx":
				formatter = service.NewLogFormatter(service.LogFormatNginx)
			case "json":
				formatter = service.NewLogFormatter(service.LogFormatJSON)
			case "custom":
				custom := readLogFormatSetting(logger, "log.access.custom")
				if custom == "" {
					custom = readLogFormatSetting(logger, "log.custom")
				}
				if custom == "" {
					warnAccessFormatOnce(logger, "empty:custom", "Custom access log format is empty; using apache layout")
					formatter = service.NewLogFormatter(service.LogFormatApache)
				} else {
					formatter = service.NewCustomLogFormatter(custom)
				}
			default:
				warnAccessFormatOnce(logger, "unsupported:"+format, "Unsupported access log format %q; using apache layout", format)
				formatter = service.NewLogFormatter(service.LogFormatApache)
			}
			AccessLoggerWithFormat(logger, formatter)(next).ServeHTTP(w, r)
		})
	}
}

func readLogFormatSetting(logger *util.Logger, key string) string {
	value, exists, err := config.ReadSetting(key)
	if err != nil {
		warnAccessFormatOnce(logger, "read:"+key, "Unable to read %s: %v", key, err)
		return ""
	}
	if !exists {
		return ""
	}
	configured, _ := value.(string)
	return configured
}

func warnAccessFormatOnce(logger *util.Logger, key, format string, args ...any) {
	if _, loaded := accessFormatWarnings.LoadOrStore(key, struct{}{}); !loaded {
		logger.Warn(format, args...)
	}
}

func isHealthRequest(r *http.Request) bool {
	path := r.URL.Path
	if path == "/server/healthz" || path == "/healthz" || path == "/api/healthz" {
		return r.Method == http.MethodGet
	}
	if strings.HasPrefix(path, "/api/v") && strings.HasSuffix(path, "/server/healthz") {
		return r.Method == http.MethodGet
	}
	return false
}

func successfulHealthRequest(r *http.Request, status int) bool {
	return isHealthRequest(r) && status >= 200 && status < 300
}

// RedactOneShotTokenPath hides emailed one-shot credentials from logs.
func RedactOneShotTokenPath(requestPath string) string {
	for _, prefix := range []string{
		"/server/auth/verify/",
		"/server/auth/activate/",
		"/server/auth/invite/user/",
		"/server/auth/invite/server/",
	} {
		if strings.HasPrefix(requestPath, prefix) {
			return prefix + "[redacted]"
		}
	}
	return requestPath
}
