package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

// LogFormat represents supported log format types
// AI.md requirements: Support 7 log formats
type LogFormat string

const (
	// Apache Combined Log Format
	LogFormatApache LogFormat = "apache"
	// Nginx access log format
	LogFormatNginx LogFormat = "nginx"
	// JSON structured logs
	LogFormatJSON LogFormat = "json"
	// fail2ban-compatible format
	LogFormatFail2ban LogFormat = "fail2ban"
	// RFC 5424 Syslog
	LogFormatSyslog LogFormat = "syslog"
	// Common Event Format (ArcSight)
	LogFormatCEF LogFormat = "cef"
	// Custom text format
	LogFormatText   LogFormat = "text"
	LogFormatCustom LogFormat = "custom"
)

// LogEntry represents a single log entry with all fields
type LogEntry struct {
	Timestamp  time.Time
	RemoteAddr string
	Method     string
	Path       string
	Protocol   string
	StatusCode int
	BytesSent  int
	Referer    string
	UserAgent  string
	// in seconds
	RequestTime float64
	RequestID   string
	// For authenticated requests
	Username   string
	Query      string
	FQDN       string
	TLSVersion string
	Country    string
	ASN        string
	// For error logs
	ErrorMessage string
	// For syslog
	Facility string
	// For syslog/CEF
	Severity string
	// For CEF
	DeviceVendor string
	// For CEF
	DeviceProduct string
	// For CEF
	DeviceVersion string
	// For CEF
	SignatureID string
	// For CEF
	Name string
}

// LogFormatter handles different log output formats
type LogFormatter struct {
	format        LogFormat
	deviceVendor  string
	deviceProduct string
	deviceVersion string
	customFormat  string
}

// NewCustomLogFormatter creates an access formatter from the configured template.
func NewCustomLogFormatter(format string) *LogFormatter {
	formatter := NewLogFormatter(LogFormatCustom)
	formatter.customFormat = format
	return formatter
}

// NewLogFormatter creates a new log formatter
func NewLogFormatter(format LogFormat) *LogFormatter {
	return &LogFormatter{
		format:        format,
		deviceVendor:  "webappsgo",
		deviceProduct: "wthr",
		deviceVersion: "1.0",
	}
}

// Format formats a log entry according to the configured format
func (f *LogFormatter) Format(entry *LogEntry) string {
	switch f.format {
	case LogFormatApache:
		return f.formatApache(entry)
	case LogFormatNginx:
		return f.formatNginx(entry)
	case LogFormatJSON:
		return f.formatJSON(entry)
	case LogFormatFail2ban:
		return f.formatFail2ban(entry)
	case LogFormatSyslog:
		return f.formatSyslog(entry)
	case LogFormatCEF:
		return f.formatCEF(entry)
	case LogFormatText:
		return f.formatText(entry)
	case LogFormatCustom:
		return f.formatCustom(entry)
	default:
		// Default to Apache
		return f.formatApache(entry)
	}
}

// formatApache formats in Apache Combined Log Format
// AI.md requirements: Apache Combined format
// Format: %h %l %u %t "%r" %>s %b "%{Referer}i" "%{User-agent}i"
func (f *LogFormatter) formatApache(entry *LogEntry) string {
	username := "-"
	if entry.Username != "" {
		username = entry.Username
	}
	referer := entry.Referer
	if referer == "" {
		referer = "-"
	}
	userAgent := entry.UserAgent
	if userAgent == "" {
		userAgent = "-"
	}

	timestamp := entry.Timestamp.Format("02/Jan/2006:15:04:05 -0700")

	return fmt.Sprintf("%s - %s [%s] \"%s %s %s\" %d %d \"%s\" \"%s\" \"%s\"",
		entry.RemoteAddr,
		username,
		timestamp,
		entry.Method,
		entry.Path,
		entry.Protocol,
		entry.StatusCode,
		entry.BytesSent,
		referer,
		userAgent,
		entry.RequestID,
	)
}

// formatNginx formats in Nginx access log format
// AI.md requirements: Nginx format
func (f *LogFormatter) formatNginx(entry *LogEntry) string {
	username := "-"
	if entry.Username != "" {
		username = entry.Username
	}

	timestamp := entry.Timestamp.Format("02/Jan/2006:15:04:05 -0700")

	return fmt.Sprintf("%s - %s [%s] \"%s %s %s\" %d %d \"%s\"",
		entry.RemoteAddr,
		username,
		timestamp,
		entry.Method,
		entry.Path,
		entry.Protocol,
		entry.StatusCode,
		entry.BytesSent,
		entry.RequestID,
	)
}

// formatJSON formats as JSON structured log
// AI.md requirements: JSON format
func (f *LogFormatter) formatJSON(entry *LogEntry) string {
	logData := map[string]interface{}{
		"ip":         entry.RemoteAddr,
		"time":       entry.Timestamp.Format(time.RFC3339Nano),
		"method":     entry.Method,
		"path":       entry.Path,
		"status":     entry.StatusCode,
		"size":       entry.BytesSent,
		"request_id": entry.RequestID,
	}

	if entry.Username != "" {
		logData["username"] = entry.Username
	}

	if entry.Referer != "" {
		logData["referer"] = entry.Referer
	}

	if entry.UserAgent != "" {
		logData["ua"] = entry.UserAgent
	}

	if entry.ErrorMessage != "" {
		logData["error"] = entry.ErrorMessage
	}

	jsonBytes, _ := json.Marshal(logData)
	return string(jsonBytes)
}

// formatFail2ban formats for fail2ban compatibility
// AI.md requirements: fail2ban-compatible format
func (f *LogFormatter) formatFail2ban(entry *LogEntry) string {
	timestamp := entry.Timestamp.Format("2006-01-02 15:04:05")

	// fail2ban looks for patterns like:
	// "Failed login from <IP>" or "Authentication failure from <IP>"
	action := "access"
	if entry.StatusCode >= 400 {
		action = "failed"
	}
	if entry.StatusCode == 401 || entry.StatusCode == 403 {
		action = "auth_failed"
	}

	return fmt.Sprintf("[%s] %s: %s %s %s from %s - status=%d",
		timestamp,
		action,
		entry.Method,
		entry.Path,
		entry.Protocol,
		entry.RemoteAddr,
		entry.StatusCode,
	)
}

// formatSyslog formats according to RFC 5424 Syslog
// AI.md requirements: RFC 5424 Syslog format
func (f *LogFormatter) formatSyslog(entry *LogEntry) string {
	// RFC 5424 format: <PRI>VERSION TIMESTAMP HOSTNAME APP-NAME PROCID MSGID STRUCTURED-DATA MSG

	// Calculate priority: facility * 8 + severity
	// local0
	facility := 16
	// informational
	severity := 6
	if entry.StatusCode >= 500 {
		// error
		severity = 3
	} else if entry.StatusCode >= 400 {
		// warning
		severity = 4
	}
	priority := facility*8 + severity

	timestamp := entry.Timestamp.Format(time.RFC3339)
	hostname := "-"
	appName := "wthr"
	procID := "-"
	msgID := entry.RequestID
	if msgID == "" {
		msgID = "-"
	}

	// Structured data
	structuredData := fmt.Sprintf("[request@48577 method=\"%s\" path=\"%s\" status=\"%d\" ip=\"%s\"]",
		entry.Method,
		entry.Path,
		entry.StatusCode,
		entry.RemoteAddr,
	)

	msg := fmt.Sprintf("%s %s %s %d bytes %.3fs",
		entry.Method,
		entry.Path,
		entry.Protocol,
		entry.BytesSent,
		entry.RequestTime,
	)

	return fmt.Sprintf("<%d>1 %s %s %s %s %s %s %s",
		priority,
		timestamp,
		hostname,
		appName,
		procID,
		msgID,
		structuredData,
		msg,
	)
}

// formatCEF formats as Common Event Format (ArcSight)
// AI.md requirements: CEF format
func (f *LogFormatter) formatCEF(entry *LogEntry) string {
	// CEF format:
	// CEF:Version|Device Vendor|Device Product|Device Version|Signature ID|Name|Severity|Extension

	version := "0"
	signatureID := fmt.Sprintf("HTTP_%d", entry.StatusCode)
	name := fmt.Sprintf("HTTP %s", entry.Method)

	// Medium
	severity := "3"
	if entry.StatusCode >= 500 {
		// High
		severity = "8"
	} else if entry.StatusCode >= 400 {
		// Medium-High
		severity = "5"
	} else if entry.StatusCode >= 300 {
		// Low
		severity = "2"
	} else if entry.StatusCode >= 200 {
		// Very Low
		severity = "1"
	}

	// Extension fields (key=value pairs)
	extensions := []string{
		// milliseconds
		fmt.Sprintf("rt=%d", entry.Timestamp.Unix()*1000),
		fmt.Sprintf("src=%s", entry.RemoteAddr),
		fmt.Sprintf("request=%s %s", entry.Method, entry.Path),
		fmt.Sprintf("requestMethod=%s", entry.Method),
		fmt.Sprintf("requestUrl=%s", entry.Path),
		"cs1Label=Protocol",
		fmt.Sprintf("cs1=%s", entry.Protocol),
		"cs2Label=StatusCode",
		fmt.Sprintf("cs2=%d", entry.StatusCode),
		"cn1Label=BytesSent",
		fmt.Sprintf("cn1=%d", entry.BytesSent),
		"cn2Label=RequestTime",
		fmt.Sprintf("cn2=%.3f", entry.RequestTime),
	}

	if entry.UserAgent != "" {
		extensions = append(extensions, fmt.Sprintf("requestClientApplication=%s", escapeCEF(entry.UserAgent)))
	}

	if entry.Username != "" {
		extensions = append(extensions, fmt.Sprintf("suser=%s", entry.Username))
	}

	extensionStr := strings.Join(extensions, " ")

	return fmt.Sprintf("CEF:%s|%s|%s|%s|%s|%s|%s|%s",
		version,
		f.deviceVendor,
		f.deviceProduct,
		f.deviceVersion,
		signatureID,
		name,
		severity,
		extensionStr,
	)
}

// formatText formats as custom text format
// AI.md requirements: Custom text format
func (f *LogFormatter) formatText(entry *LogEntry) string {
	timestamp := entry.Timestamp.Format("2006-01-02 15:04:05.000")

	var status string
	if entry.StatusCode >= 500 {
		status = fmt.Sprintf("ERROR %d", entry.StatusCode)
	} else if entry.StatusCode >= 400 {
		status = fmt.Sprintf("WARN %d", entry.StatusCode)
	} else if entry.StatusCode >= 300 {
		status = fmt.Sprintf("REDIR %d", entry.StatusCode)
	} else {
		status = fmt.Sprintf("OK %d", entry.StatusCode)
	}

	parts := []string{
		fmt.Sprintf("[%s]", timestamp),
		fmt.Sprintf("[%s]", entry.RemoteAddr),
		fmt.Sprintf("[%s]", status),
		fmt.Sprintf("%s %s", entry.Method, entry.Path),
		fmt.Sprintf("%.0fms", entry.RequestTime*1000),
		fmt.Sprintf("%dB", entry.BytesSent),
	}

	if entry.RequestID != "" {
		parts = append(parts, fmt.Sprintf("id=%s", entry.RequestID))
	}

	if entry.Username != "" {
		parts = append(parts, fmt.Sprintf("user=%s", entry.Username))
	}

	return strings.Join(parts, " ")
}

func (f *LogFormatter) formatCustom(entry *LogEntry) string {
	values := []struct{ key, value string }{
		{"{datetime}", entry.Timestamp.Format(time.RFC3339)},
		{"{latency_ms}", fmt.Sprintf("%.3f", entry.RequestTime*1000)},
		{"{remote_ip}", entry.RemoteAddr},
		{"{user_agent}", entry.UserAgent},
		{"{request_id}", entry.RequestID}, {"{tls_version}", entry.TLSVersion},
		{"{protocol}", entry.Protocol}, {"{referer}", entry.Referer},
		{"{country}", entry.Country}, {"{method}", entry.Method},
		{"{status}", fmt.Sprint(entry.StatusCode)}, {"{latency}", time.Duration(entry.RequestTime * float64(time.Second)).String()},
		{"{path}", entry.Path},
		{"{query}", entry.Query}, {"{bytes}", fmt.Sprint(entry.BytesSent)},
		{"{fqdn}", entry.FQDN}, {"{asn}", entry.ASN},
		{"{time}", entry.Timestamp.Format("15:04:05")}, {"{date}", entry.Timestamp.Format("2006-01-02")},
	}
	format := f.customFormat
	if format == "" {
		format = "{datetime} {remote_ip} {method} {path} {status} {latency_ms}ms"
	}
	var out strings.Builder
	for i := 0; i < len(format); {
		matched := false
		for _, item := range values {
			if strings.HasPrefix(format[i:], item.key) {
				value := strings.NewReplacer("\\", "\\\\", "\r", "\\r", "\n", "\\n").Replace(item.value)
				out.WriteString(value)
				i += len(item.key)
				matched = true
				break
			}
		}
		if !matched {
			out.WriteByte(format[i])
			i++
		}
	}
	result := out.String()
	if !strings.Contains(f.customFormat, "{request_id}") {
		result += " request_id=" + entry.RequestID
	}
	return result
}

// escapeCSF escapes special characters for CEF format
func escapeCEF(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "=", "\\=")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, "\r", "\\r")
	return s
}

// ExtractLogEntry extracts log entry data from an http.Request
func ExtractLogEntry(r *http.Request, startTime time.Time, statusCode int, bytesWritten int) *LogEntry {
	entry := &LogEntry{
		Timestamp:   startTime,
		RemoteAddr:  util.TrustedGetClientIP(r),
		Method:      r.Method,
		Path:        r.URL.Path,
		Query:       redactQuery(r.URL.RawQuery),
		FQDN:        r.Host,
		Protocol:    r.Proto,
		StatusCode:  statusCode,
		BytesSent:   bytesWritten,
		Referer:     r.Referer(),
		UserAgent:   r.UserAgent(),
		RequestTime: time.Since(startTime).Seconds(),
	}
	if r.TLS != nil {
		entry.TLSVersion = fmt.Sprintf("0x%04x", r.TLS.Version)
	}
	entry.Country = reqctx.GetString(r.Context(), "geoip_country")
	entry.ASN = reqctx.GetString(r.Context(), "geoip_asn")

	// Extract request ID if available
	if requestID, exists := reqctx.GetValue(r.Context(), "request_id"); exists {
		if rid, ok := requestID.(string); ok {
			entry.RequestID = rid
		}
	}

	// Extract username if authenticated
	if username, exists := reqctx.GetValue(r.Context(), "username"); exists {
		if uname, ok := username.(string); ok {
			entry.Username = uname
		}
	}

	return entry
}

func redactQuery(raw string) string {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "[redacted]"
	}
	for key := range values {
		switch strings.ToLower(key) {
		case "token", "key", "password", "code", "secret", "auth", "access_token", "api_key":
			values.Set(key, "[redacted]")
		}
	}
	return values.Encode()
}
