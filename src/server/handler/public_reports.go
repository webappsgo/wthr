package handler

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/util"
)

const maxPublicReportBytes = 1 << 20

var (
	internalIPv4Pattern   = regexp.MustCompile(`\b(?:10\.(?:[0-9]{1,3}\.){2}[0-9]{1,3}|172\.(?:1[6-9]|2[0-9]|3[01])\.(?:[0-9]{1,3}\.)[0-9]{1,3}|192\.168\.(?:[0-9]{1,3}\.)[0-9]{1,3}|127\.(?:[0-9]{1,3}\.){2}[0-9]{1,3}|169\.254\.(?:[0-9]{1,3}\.)[0-9]{1,3})\b`)
	filesystemPathPattern = regexp.MustCompile(`(^|[\s("'=])(/[^\s:]+)`)
	fileURLPathPattern    = regexp.MustCompile(`(?i)file://(/[^\s:?#]+)`)
	queryStringPattern    = regexp.MustCompile(`\?[^\s"'<>]+`)
)

// ReceivePublicReport accepts browser reporting payloads, sanitizes each
// allow-listed report and appends it to the appropriate operational log.
func ReceivePublicReport(w http.ResponseWriter, r *http.Request) {
	receivePublicReport(chi.URLParam(r, "name"), w, r)
}

func ReceivePublicReportType(name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		receivePublicReport(name, w, r)
	}
}

func receivePublicReport(name string, w http.ResponseWriter, r *http.Request) {
	requiredType, supported := publicReportContentType(name)
	if !supported {
		RespondError(w, r, http.StatusNotFound, ErrNotFound, Translate(r, "errors.not_found"))
		return
	}

	rate, burst, cspEnabled, cspSampleRate := publicReportConfig()
	clientIP := util.TrustedGetClientIP(r)
	allowed, retryAfter := publicReportRateLimiter.allow(clientIP, time.Now(), rate, burst)
	if !allowed {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
		RespondError(w, r, http.StatusTooManyRequests, "RATE_LIMITED", Translate(r, "errors.rate_limit.too_many_requests"))
		return
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !allowedPublicReportType(name, mediaType, requiredType) {
		RespondError(w, r, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", Translate(r, "errors.validation_failed"))
		return
	}
	if name == "csp" && (!cspEnabled || !samplePublicReport(cspSampleRate)) {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPublicReportBytes))
	if err != nil || !json.Valid(body) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	reports := sanitizePublicReportPayload(name, body, r.UserAgent())
	for _, report := range reports {
		logPublicReport(name, report, clientIP)
	}
	w.WriteHeader(http.StatusNoContent)
}

func publicReportContentType(name string) (string, bool) {
	switch name {
	case "csp":
		return "application/csp-report", true
	case "nel", "default", "deprecation", "intervention", "crash":
		return "application/reports+json", true
	case "error":
		return "application/json", true
	default:
		return "", false
	}
}

func allowedPublicReportType(name, mediaType, requiredType string) bool {
	if name == "csp" && mediaType == "application/reports+json" {
		return true
	}
	return mediaType == requiredType
}

func publicReportConfig() (ratePerMinute, burst int, cspEnabled bool, cspSampleRate float64) {
	ratePerMinute, burst, cspEnabled, cspSampleRate = 60, 10, true, 1
	if cfg := config.GetGlobalConfig(); cfg != nil {
		if cfg.Web.Reports.RateLimitPerMinute > 0 {
			ratePerMinute = cfg.Web.Reports.RateLimitPerMinute
		}
		if cfg.Web.Reports.RateLimitPerIPBurst > 0 {
			burst = cfg.Web.Reports.RateLimitPerIPBurst
		}
		cspEnabled = cfg.Web.CSP.ReportsEnabled
		if !math.IsNaN(cfg.Web.CSP.ReportsSampleRate) && cfg.Web.CSP.ReportsSampleRate >= 0 && cfg.Web.CSP.ReportsSampleRate <= 1 {
			cspSampleRate = cfg.Web.CSP.ReportsSampleRate
		}
	}
	return ratePerMinute, burst, cspEnabled, cspSampleRate
}

func samplePublicReport(sampleRate float64) bool {
	if sampleRate <= 0 || math.IsNaN(sampleRate) {
		return false
	}
	if sampleRate >= 1 {
		return true
	}
	var sample [8]byte
	if _, err := rand.Read(sample[:]); err != nil {
		return false
	}
	value := binary.BigEndian.Uint64(sample[:])
	return float64(value)/float64(math.MaxUint64) < sampleRate
}

type publicReportBucket struct {
	tokens   float64
	updated  time.Time
	lastSeen time.Time
}

type publicReportLimiter struct {
	mu      sync.Mutex
	buckets map[string]publicReportBucket
	checks  uint64
}

func (l *publicReportLimiter) allow(ip string, now time.Time, ratePerMinute, burst int) (bool, int) {
	if ratePerMinute < 1 {
		ratePerMinute = 60
	}
	if burst < 1 {
		burst = 10
	}
	if ip == "" {
		ip = "unknown"
	}
	refillPerSecond := float64(ratePerMinute) / 60
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.buckets == nil {
		l.buckets = make(map[string]publicReportBucket)
	}
	bucket, exists := l.buckets[ip]
	if !exists {
		bucket = publicReportBucket{tokens: float64(burst), updated: now}
	}
	if elapsed := now.Sub(bucket.updated); elapsed > 0 {
		bucket.tokens += elapsed.Seconds() * refillPerSecond
		bucket.updated = now
	}
	bucket.tokens = math.Min(float64(burst), bucket.tokens)
	bucket.lastSeen = now
	if bucket.tokens < 1 {
		l.buckets[ip] = bucket
		missing := 1 - bucket.tokens
		seconds := int(math.Ceil(missing / refillPerSecond))
		if seconds < 1 {
			seconds = 1
		}
		l.prune(now, burst, ratePerMinute)
		return false, seconds
	}
	bucket.tokens--
	l.buckets[ip] = bucket
	l.prune(now, burst, ratePerMinute)
	return true, 0
}

func (l *publicReportLimiter) prune(now time.Time, burst, ratePerMinute int) {
	l.checks++
	if l.checks%256 != 0 {
		return
	}
	ttlSeconds := math.Max(600, 2*float64(burst)*60/float64(ratePerMinute))
	ttl := time.Duration(ttlSeconds * float64(time.Second))
	for ip, bucket := range l.buckets {
		if now.Sub(bucket.lastSeen) > ttl {
			delete(l.buckets, ip)
		}
	}
	if len(l.buckets) <= 100000 {
		return
	}
	oldestIP := ""
	var oldest time.Time
	for ip, bucket := range l.buckets {
		if oldestIP == "" || bucket.lastSeen.Before(oldest) {
			oldestIP, oldest = ip, bucket.lastSeen
		}
	}
	delete(l.buckets, oldestIP)
}

var publicReportRateLimiter publicReportLimiter

func sanitizePublicReportPayload(name string, body []byte, userAgent string) []map[string]interface{} {
	var decoded interface{}
	if err := json.Unmarshal(body, &decoded); err != nil {
		return nil
	}
	if name == "error" {
		object, ok := decoded.(map[string]interface{})
		if !ok {
			return nil
		}
		return []map[string]interface{}{sanitizeErrorReport(object, userAgent)}
	}
	if name == "csp" {
		if object, ok := decoded.(map[string]interface{}); ok {
			legacy, ok := object["csp-report"].(map[string]interface{})
			if !ok {
				return nil
			}
			return []map[string]interface{}{map[string]interface{}{
				"type":       "csp",
				"user_agent": userAgent,
				"body":       sanitizeReportBody("csp", legacy),
			}}
		}
	}
	var entries []interface{}
	switch value := decoded.(type) {
	case []interface{}:
		entries = value
	case map[string]interface{}:
		entries = []interface{}{value}
	default:
		return nil
	}
	reports := make([]map[string]interface{}, 0, len(entries))
	for _, value := range entries {
		object, ok := value.(map[string]interface{})
		if !ok {
			continue
		}
		record := sanitizeReportingAPIRecord(name, object, userAgent)
		if len(record) > 1 {
			reports = append(reports, record)
		}
	}
	return reports
}

func sanitizeErrorReport(input map[string]interface{}, userAgent string) map[string]interface{} {
	report := map[string]interface{}{"type": "error", "user_agent": userAgent}
	for _, field := range []string{"message", "source", "lineno", "colno", "stack"} {
		value, ok := input[field]
		if !ok {
			continue
		}
		if field == "source" {
			if source, ok := value.(string); ok {
				report[field] = sanitizeReportURL(source)
			}
			continue
		}
		if sanitized, keep := sanitizeReportValue(field, value); keep {
			report[field] = sanitized
		}
	}
	return report
}

func sanitizeReportingAPIRecord(name string, input map[string]interface{}, userAgent string) map[string]interface{} {
	report := map[string]interface{}{"type": name, "user_agent": userAgent}
	reportType := ""
	if value, ok := input["type"]; ok {
		if sanitized, keep := sanitizeReportValue("type", value); keep {
			report["report_type"] = sanitized
			if typed, ok := sanitized.(string); ok {
				reportType = typed
			}
		}
	}
	for _, field := range []string{"age", "url"} {
		if value, ok := input[field]; ok {
			if sanitized, keep := sanitizeReportValue(field, value); keep {
				report[field] = sanitized
			}
		}
	}
	if value, ok := input["body"].(map[string]interface{}); ok {
		if body := sanitizeReportBody(reportBodySchema(name, reportType), value); len(body) > 0 {
			report["body"] = body
		}
	}
	return report
}

func reportBodySchema(name, reportType string) string {
	if name != "default" {
		return name
	}
	switch reportType {
	case "csp-violation":
		return "csp"
	case "network-error":
		return "nel"
	case "deprecation":
		return "deprecation"
	case "intervention":
		return "intervention"
	case "crash":
		return "crash"
	default:
		return "default"
	}
}

func sanitizeReportBody(name string, input map[string]interface{}) map[string]interface{} {
	var allowed map[string]struct{}
	switch name {
	case "csp":
		allowed = reportFields("document-uri", "referrer", "blocked-uri", "effective-directive", "violated-directive", "original-policy", "disposition", "status-code", "script-sample", "source-file", "line-number", "column-number", "documentURL", "referrer", "blockedURL", "effectiveDirective", "violatedDirective", "originalPolicy", "statusCode", "sample", "sourceFile", "lineNumber", "columnNumber")
	case "nel":
		allowed = reportFields("elapsed_time", "method", "phase", "protocol", "referrer", "sampling_fraction", "server_ip", "status_code", "type")
	case "deprecation":
		allowed = reportFields("id", "anticipatedRemoval", "message", "sourceFile", "lineNumber", "columnNumber")
	case "intervention":
		allowed = reportFields("id", "message", "sourceFile", "lineNumber", "columnNumber")
	case "crash":
		allowed = reportFields("crashId", "message", "stack", "sourceFile", "lineNumber", "columnNumber")
	default:
		allowed = reportFields("id", "message", "sourceFile", "lineNumber", "columnNumber", "anticipatedRemoval", "stack")
	}
	result := make(map[string]interface{})
	for field, value := range input {
		if _, ok := allowed[field]; !ok {
			continue
		}
		if sanitized, keep := sanitizeReportValue(field, value); keep {
			result[field] = sanitized
		}
	}
	return result
}

func reportFields(fields ...string) map[string]struct{} {
	result := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		result[field] = struct{}{}
	}
	return result
}

func sanitizeReportValue(field string, value interface{}) (interface{}, bool) {
	switch typed := value.(type) {
	case string:
		if isReportURLField(field) {
			return sanitizeReportURL(typed), true
		}
		if field == "stack" {
			return sanitizeStack(typed), true
		}
		limit := 256
		if field == "message" || field == "script-sample" || field == "sample" {
			limit = 200
		}
		return truncateReportString(sanitizeReportText(typed), limit), true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return nil, false
		}
		return typed, true
	case json.Number:
		if _, err := typed.Float64(); err != nil {
			return nil, false
		}
		return typed, true
	case bool:
		return typed, true
	default:
		return nil, false
	}
}

func isReportURLField(field string) bool {
	switch strings.ToLower(field) {
	case "url", "source", "document-uri", "documenturl", "referrer", "blocked-uri", "blockedurl", "source-file", "sourcefile":
		return true
	default:
		return false
	}
}

func sanitizeReportURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil {
		return truncateReportString(sanitizeReportText(value), 256)
	}
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	parsed.Path = middleware.RedactOneShotTokenPath(parsed.Path)
	parsed.RawPath = ""
	value = strings.ReplaceAll(parsed.String(), "%5Bredacted%5D", "[redacted]")
	return truncateReportString(sanitizeReportText(value), 256)
}

func sanitizeStack(value string) string {
	sanitized := stripAbsolutePaths(value)
	return truncateReportString(sanitizeReportText(sanitized), 2*1024)
}

func sanitizeReportText(value string) string {
	value = strings.ToValidUTF8(value, "�")
	value = queryStringPattern.ReplaceAllString(value, "[redacted]")
	value = internalIPv4Pattern.ReplaceAllString(value, "[redacted]")
	value = strings.ReplaceAll(value, "::1", "[redacted]")
	return stripAbsolutePaths(value)
}

func stripAbsolutePaths(value string) string {
	value = fileURLPathPattern.ReplaceAllStringFunc(value, func(match string) string {
		path := match[strings.Index(match, "://")+3:]
		base := path
		if index := strings.LastIndex(base, "/"); index >= 0 {
			base = base[index+1:]
		}
		return base
	})
	return filesystemPathPattern.ReplaceAllStringFunc(value, func(match string) string {
		parts := filesystemPathPattern.FindStringSubmatch(match)
		if len(parts) != 3 {
			return match
		}
		prefix, path := parts[1], parts[2]
		base := path
		if index := strings.LastIndex(base, "/"); index >= 0 {
			base = base[index+1:]
		}
		if index := strings.IndexAny(base, "?#"); index >= 0 {
			base = base[:index]
		}
		return prefix + base
	})
}

func truncateReportString(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit])
}

func logPublicReport(name string, report map[string]interface{}, clientIP string) {
	if securityLogger == nil {
		return
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		return
	}
	logType, _ := report["report_type"].(string)
	securityLog := name == "csp" || name == "nel" || name == "error" || name == "default" && logType == "csp-violation"
	event := "security.browser_report"
	if name == "csp" || name == "default" && logType == "csp-violation" {
		event = "security.csp_violation"
	}
	if securityLog {
		securityLogger.Security(clientIP, event, string(encoded))
		return
	}
	securityLogger.Server("%s from %s: %s", event, clientIP, encoded)
}
