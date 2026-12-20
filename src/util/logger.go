package util

import (
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/auditlog"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/privilege"
)

// Logger handles application logging to both stdout and files
type Logger struct {
	auditMu       sync.RWMutex
	accessLog     *log.Logger
	serverLog     *log.Logger
	serverFileLog *log.Logger
	warningLog    *log.Logger
	errorLog      *log.Logger
	errorFileLog  *log.Logger
	auditLog      *auditlog.Logger
	auditPath     string
	auditEnabled  bool
	securityLog   *log.Logger
	debugLog      *log.Logger
	debugFileLog  *log.Logger
	logDir        string
	isDebug       bool
	syslogMu      sync.RWMutex
	syslogSink    *remoteSyslogSink
	lokiSink      *lokiSink
}

var consoleOutputMu sync.Mutex
var invalidLogFormatWarnings sync.Map

func globalLogCompression() bool {
	value, exists, err := config.ReadSetting("log.compress")
	if err != nil || !exists {
		return false
	}
	parsed, ok := value.(bool)
	if ok {
		return parsed
	}
	parsed, err = config.ParseBool(fmt.Sprint(value), false)
	return err == nil && parsed
}

type lockedConsoleWriter struct {
	stream *os.File
}

type standardLogWriter struct {
	logger *Logger
}

func (w standardLogWriter) Write(p []byte) (int, error) {
	if w.logger == nil {
		return len(p), nil
	}
	message := strings.TrimSpace(string(p))
	if message == "" {
		return len(p), nil
	}
	upper := strings.ToUpper(message)
	if strings.HasPrefix(upper, "ERROR:") || strings.HasPrefix(upper, "ERROR ") || strings.HasPrefix(upper, "FAILED") {
		w.logger.Error("%s", message)
	} else if strings.HasPrefix(upper, "WARNING:") || strings.HasPrefix(upper, "WARN:") {
		w.logger.Warn("%s", message)
	} else {
		w.logger.Server("%s", message)
	}
	return len(p), nil
}

func (w lockedConsoleWriter) Write(p []byte) (int, error) {
	consoleOutputMu.Lock()
	defer consoleOutputMu.Unlock()
	return w.stream.Write(p)
}

func writeConsole(p []byte) {
	consoleOutputMu.Lock()
	defer consoleOutputMu.Unlock()
	_, _ = os.Stdout.Write(p)
}

// WriteConsole writes one console event under the same lock used by log lines.
func WriteConsole(p []byte) {
	writeConsole(p)
}

// NewLogger creates a new logger instance
func NewLogger(logDir string) (*Logger, error) {
	// Ensure log directory exists
	// AI.md requirements: Permissions - root: 0755, user: 0700
	dirPerm := os.FileMode(0700)
	if privilege.StartedAsRoot() {
		dirPerm = 0755
	}
	if err := os.MkdirAll(logDir, dirPerm); err != nil {
		return nil, fmt.Errorf("failed to create log directory: %w", err)
	}

	// Check if debug mode per AI.md requirements: Boolean Handling
	debugEnabled := config.ParseBoolOrDefault("DEBUG", os.Getenv("DEBUG"), false)
	isDebug := os.Getenv("MODE") == "development" || debugEnabled

	l := &Logger{logDir: logDir, isDebug: isDebug}

	// Open log files
	accessFile, err := os.OpenFile(
		filepath.Join(logDir, "access.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		0644,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to open access.log: %w", err)
	}

	serverFile, err := os.OpenFile(
		filepath.Join(logDir, "server.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		0644,
	)
	if err != nil {
		_ = accessFile.Close()
		return nil, fmt.Errorf("failed to open server.log: %w", err)
	}

	errorFile, err := os.OpenFile(
		filepath.Join(logDir, "error.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		0644,
	)
	if err != nil {
		_ = accessFile.Close()
		_ = serverFile.Close()
		return nil, fmt.Errorf("failed to open error.log: %w", err)
	}

	auditSettings := config.DefaultLogsConfig().Audit
	if cfg := config.GetGlobalConfig(); cfg != nil {
		auditSettings = cfg.Server.Logs.Audit
	}
	if auditSettings.Filename == "" {
		auditSettings.Filename = "audit.log"
	}
	if filepath.Base(auditSettings.Filename) != auditSettings.Filename || auditSettings.Filename == "." || auditSettings.Filename == ".." {
		_ = accessFile.Close()
		_ = serverFile.Close()
		_ = errorFile.Close()
		return nil, fmt.Errorf("invalid audit log filename %q", auditSettings.Filename)
	}
	auditPath := filepath.Join(logDir, auditSettings.Filename)
	var auditFile *auditlog.Logger
	if auditSettings.Enabled {
		auditFile, err = auditlog.Open(auditPath, auditlog.Options{Keep: auditSettings.Keep, Compress: auditSettings.Compress.Or(globalLogCompression())})
		if err != nil {
			_ = accessFile.Close()
			_ = serverFile.Close()
			_ = errorFile.Close()
			return nil, fmt.Errorf("failed to open audit log: %w", err)
		}
	}

	securityFile, err := os.OpenFile(
		filepath.Join(logDir, "security.log"),
		os.O_APPEND|os.O_CREATE|os.O_WRONLY,
		0644,
	)
	if err != nil {
		_ = accessFile.Close()
		_ = serverFile.Close()
		_ = errorFile.Close()
		if auditFile != nil {
			_ = auditFile.Close()
		}
		return nil, fmt.Errorf("failed to open security.log: %w", err)
	}

	// Access records are file-only; routine HTTP requests must not pollute the console.
	l.accessLog = log.New(accessFile, "", 0)

	l.serverLog = log.New(serverFile, "", 0)
	l.serverFileLog = log.New(serverFile, "", 0)
	l.warningLog = log.New(io.MultiWriter(serverFile, lockedConsoleWriter{stream: os.Stderr}), "", 0)

	l.errorLog = log.New(
		io.MultiWriter(errorFile, lockedConsoleWriter{stream: os.Stderr}),
		"",
		0,
	)
	l.errorFileLog = log.New(errorFile, "", 0)

	l.auditLog = auditFile
	l.auditPath = auditPath
	l.auditEnabled = auditSettings.Enabled

	l.securityLog = log.New(
		// Security only to file, not stdout
		securityFile,
		"",
		0,
	)

	// Debug log only in debug mode
	if isDebug {
		debugFile, err := os.OpenFile(
			filepath.Join(logDir, "debug.log"),
			os.O_APPEND|os.O_CREATE|os.O_WRONLY,
			0644,
		)
		if err == nil {
			l.debugLog = log.New(debugFile, "", 0)
			l.debugFileLog = log.New(debugFile, "", 0)
		}
	}

	return l, nil
}

// StandardLogWriter routes stdlib log output through the application logger
// after startup logging is available.
func (l *Logger) StandardLogWriter() io.Writer {
	return standardLogWriter{logger: l}
}

// Info logs an informational message
func (l *Logger) Info(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.writeConfiguredLog("server", "INFO", msg, "")
	l.forwardSyslog("server", "info", msg)
}

// Error logs an error message
func (l *Logger) Error(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.writeConfiguredLog("error", "ERROR", msg, msg)
	l.forwardSyslog("error", "error", msg)
}

// Fatal logs a fatal error and exits
func (l *Logger) Fatal(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.writeConfiguredLog("error", "FATAL", msg, msg)
	l.forwardSyslog("error", "critical", msg)
	os.Exit(1)
}

// Access logs an access entry (Apache Combined Log Format)
func (l *Logger) Access(ip, user, method, path, protocol string, status int, size int64, referer, userAgent string) {
	if user == "" {
		user = "-"
	}
	if referer == "" {
		referer = "-"
	}
	if userAgent == "" {
		userAgent = "-"
	}

	entry := formatConfiguredAccess(ip, user, method, path, protocol, status, size, referer, userAgent, uuid.NewString(), time.Now())
	l.accessLog.Println(asciiLogText(entry))
	l.forwardSyslog("access", "info", entry)
}

// Server logs a server event
func (l *Logger) Server(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	l.writeConfiguredLog("server", "SERVER", msg, "")
	l.forwardSyslog("server", "info", msg)
}

// Security logs a security event (fail2ban format)
func (l *Logger) Security(ip, event, details string) {
	if value, exists, err := config.ReadSetting("log.security.type"); err == nil && exists {
		format, _ := value.(string)
		if !containsLogFormat([]string{"fail2ban", "syslog", "cef", "json", "text"}, format) {
			if _, loaded := invalidLogFormatWarnings.LoadOrStore("security", struct{}{}); !loaded {
				l.localWarning("Unsupported format for log.security.type; using fail2ban")
			}
		}
	}
	details = redactSyslogMessage(details)
	entry := formatConfiguredSecurity(ip, event, details, time.Now())
	l.securityLog.Println(asciiLogText(entry))
	l.forwardSyslog("security", "warning", entry)
}

func containsLogFormat(allowed []string, value string) bool {
	for _, candidate := range allowed {
		if candidate == value {
			return true
		}
	}
	return false
}

// Debug logs a debug message (only in development mode)
func (l *Logger) Debug(format string, v ...interface{}) {
	if l.isDebug && l.debugLog != nil {
		msg := fmt.Sprintf(format, v...)
		l.writeConfiguredLog("debug", "DEBUG", msg, "")
		l.forwardSyslog("debug", "debug", msg)
	}
}

// ConfigureDebug enables or disables debug logging after the effective mode is resolved.
func (l *Logger) ConfigureDebug(enabled bool) error {
	if l == nil {
		return nil
	}
	l.isDebug = enabled
	if !enabled || l.debugLog != nil {
		return nil
	}
	debugFile, err := os.OpenFile(filepath.Join(l.logDir, "debug.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open debug.log: %w", err)
	}
	l.debugLog = log.New(debugFile, "", 0)
	l.debugFileLog = log.New(debugFile, "", 0)
	return nil
}

// SchedulerLog writes scheduler events to log files without writing to the console.
func (l *Logger) SchedulerLog(level, format string, v ...interface{}) {
	if l == nil {
		return
	}
	msg := fmt.Sprintf(format, v...)
	switch strings.ToUpper(level) {
	case "DEBUG":
		if l.isDebug && l.debugFileLog != nil {
			l.writeConfiguredLogTo("debug", "DEBUG", msg, "", l.debugFileLog)
			l.forwardSyslog("debug", "debug", msg)
		}
	case "ERROR", "CRITICAL":
		if l.errorFileLog != nil {
			l.writeConfiguredLogTo("error", strings.ToUpper(level), msg, msg, l.errorFileLog)
			l.forwardSyslog("error", "error", msg)
		}
	default:
		if l.serverFileLog != nil {
			l.writeConfiguredLogTo("server", strings.ToUpper(level), msg, "", l.serverFileLog)
			l.forwardSyslog("server", strings.ToLower(level), msg)
		}
	}
}

// Audit logs an audit entry (JSON format)
func (l *Logger) Audit(userID, action, resource, oldValue, newValue, ip, userAgent string, success bool, errorMsg string) error {
	if l == nil {
		return errors.New("audit logger is unavailable")
	}
	l.auditMu.RLock()
	defer l.auditMu.RUnlock()
	if !l.auditEnabled || l.auditLog == nil {
		return errors.New("audit logging is disabled")
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	result, severity := "failure", "warn"
	if success {
		result, severity = "success", "info"
	}
	details := map[string]any{"old_value": oldValue, "new_value": newValue}
	if errorMsg != "" {
		details["error"] = errorMsg
	}
	entry := map[string]any{
		"id":       ulid.MustNew(ulid.Timestamp(now), rand.Reader).String(),
		"time":     now.Format("2006-01-02T15:04:05.000Z"),
		"event":    action,
		"category": "administration",
		"severity": severity,
		"actor":    map[string]string{"type": "user", "id": userID, "ip": ip, "user_agent": userAgent},
		"target":   map[string]string{"type": "resource", "id": resource},
		"details":  details,
		"result":   result,
		"source":   "web",
	}
	if _, err := l.auditLog.AppendJSON(entry); err != nil {
		l.Error("Failed to append audit event: %v", err)
		return err
	}
	if encoded, err := json.Marshal(entry); err == nil {
		l.forwardSyslog("audit", severity, string(encoded))
	}
	return nil
}

// Print is a helper for general output (goes to access log)
func (l *Logger) Print(v ...interface{}) {
	msg := fmt.Sprint(v...)
	writeConsole([]byte(msg + "\n"))
}

// Printf is a helper for formatted general output
func (l *Logger) Printf(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	writeConsole([]byte(msg + "\n"))
}

// Write writes a pre-formatted log line to the access log (for LogFormatter)
func (l *Logger) Write(line string) {
	if l.accessLog != nil {
		l.accessLog.Print(asciiLogText(line))
		l.forwardSyslog("access", "info", line)
	}
}

// Warn logs a warning message (alias for Server with prefix)
func (l *Logger) Warn(format string, v ...interface{}) {
	msg := fmt.Sprintf(format, v...)
	if l.warningLog != nil {
		l.writeConfiguredLogTo("server", "WARN", msg, "", l.warningLog)
		l.forwardSyslog("server", "warning", msg)
		return
	}
	l.Server("[WARN] %s", msg)
}

func (l *Logger) localWarning(format string, v ...interface{}) {
	if l == nil || l.warningLog == nil {
		return
	}
	l.writeConfiguredLogTo("server", "WARN", fmt.Sprintf(format, v...), "", l.warningLog)
}

func (l *Logger) writeConfiguredLog(kind, level, message, errorMessage string) {
	if l == nil {
		return
	}
	var target *log.Logger
	switch kind {
	case "error":
		target = l.errorLog
	case "debug":
		target = l.debugLog
	default:
		target = l.serverLog
	}
	l.writeConfiguredLogTo(kind, level, message, errorMessage, target)
}

func (l *Logger) writeConfiguredLogTo(kind, level, message, errorMessage string, target *log.Logger) {
	if l == nil {
		return
	}
	if target == nil {
		return
	}
	format := l.configuredLogFormat(kind)
	timestamp := time.Now().UTC()
	var line string
	if format == "json" {
		entry := map[string]any{"time": timestamp.Format(time.RFC3339Nano), "level": level, "msg": message}
		if errorMessage != "" {
			entry["error"] = errorMessage
		}
		if encoded, err := json.Marshal(entry); err == nil {
			line = string(encoded)
		}
	}
	if line == "" {
		line = timestamp.Format(time.RFC3339) + " [" + level + "] " + message
	}
	target.Print(asciiLogText(line))
}

func (l *Logger) configuredLogFormat(kind string) string {
	allowed := map[string]map[string]bool{
		"server": {"text": true, "json": true}, "error": {"text": true, "json": true},
		"debug": {"text": true, "json": true},
	}
	value, exists, err := config.ReadSetting("log." + kind + ".type")
	if err == nil && exists {
		if format, ok := value.(string); ok && allowed[kind][format] {
			return format
		}
		if format, ok := value.(string); ok && format == "custom" {
			if _, loaded := invalidLogFormatWarnings.LoadOrStore(kind, struct{}{}); !loaded {
				l.localWarning("Unsupported custom format for log.%s.type; using the default format", kind)
			}
		}
	}
	return "text"
}

func formatConfiguredAccess(ip, user, method, path, protocol string, status int, size int64, referer, userAgent, requestID string, timestamp time.Time) string {
	formatValue, exists, err := config.ReadSetting("log.access.type")
	format, _ := formatValue.(string)
	if err != nil || !exists || format == "" {
		format = "apache"
	}
	if format == "json" {
		entry := map[string]any{"ip": ip, "time": timestamp.UTC().Format(time.RFC3339Nano), "method": method, "path": path, "status": status, "size": size, "request_id": requestID}
		if userAgent != "-" {
			entry["ua"] = userAgent
		}
		if user != "-" {
			entry["username"] = user
		}
		encoded, _ := json.Marshal(entry)
		return string(encoded)
	}
	if format == "custom" {
		value, exists, err := config.ReadSetting("log.access.custom")
		custom, _ := value.(string)
		if err != nil || !exists || custom == "" {
			value, _, _ = config.ReadSetting("log.custom")
			custom, _ = value.(string)
		}
		if custom == "" {
			format = "apache"
		} else {
			replacer := strings.NewReplacer("{datetime}", timestamp.Format(time.RFC3339), "{time}", timestamp.Format("15:04:05"), "{date}", timestamp.Format("2006-01-02"), "{remote_ip}", ip, "{method}", method, "{path}", path, "{status}", fmt.Sprint(status), "{bytes}", fmt.Sprint(size), "{user_agent}", userAgent, "{referer}", referer, "{protocol}", protocol, "{request_id}", requestID, "{query}", "", "{latency}", "0s", "{latency_ms}", "0", "{fqdn}", "-", "{tls_version}", "-", "{country}", "-", "{asn}", "-")
			line := replacer.Replace(custom)
			if !strings.Contains(custom, "{request_id}") {
				line += " request_id=" + requestID
			}
			return line
		}
	}
	if user == "" {
		user = "-"
	}
	if referer == "" {
		referer = "-"
	}
	if userAgent == "" {
		userAgent = "-"
	}
	timestampFormat := timestamp.Format("02/Jan/2006:15:04:05 -0700")
	if format == "nginx" {
		return fmt.Sprintf("%s - %s [%s] \"%s %s %s\" %d %d \"%s\"", ip, user, timestampFormat, method, path, protocol, status, size, requestID)
	}
	return fmt.Sprintf("%s - %s [%s] \"%s %s %s\" %d %d \"%s\" \"%s\" \"%s\"", ip, user, timestampFormat, method, path, protocol, status, size, referer, userAgent, requestID)
}

func formatConfiguredSecurity(ip, event, details string, timestamp time.Time) string {
	formatValue, exists, err := config.ReadSetting("log.security.type")
	format, _ := formatValue.(string)
	if err != nil || !exists || format == "" {
		format = "fail2ban"
	}
	line := timestamp.Format(time.RFC3339) + " [security] "
	lowerEvent := strings.ToLower(strings.ReplaceAll(event, "_", " "))
	switch format {
	case "json":
		entry := map[string]any{"time": timestamp.UTC().Format(time.RFC3339Nano), "level": "warn", "event": event, "ip": ip, "msg": details}
		encoded, _ := json.Marshal(entry)
		return string(encoded)
	case "syslog":
		settings, settingsErr := readSyslogSettings()
		if settingsErr != nil {
			settings = syslogSettings{appName: ProjectName, facility: "user"}
		}
		hostname, hostErr := os.Hostname()
		if hostErr != nil || hostname == "" {
			hostname = "-"
		}
		return formatRemoteSyslog(settings, hostname, os.Getpid(), syslogEvent{kind: "security", level: "warning", time: timestamp, message: event + " from " + ip + ": " + details})
	case "cef":
		return fmt.Sprintf("CEF:0|webappsgo|wthr|1|security.event|%s|5|src=%s msg=%s", escapeCEFLog(event), escapeCEFLog(ip), escapeCEFLog(details))
	case "text":
		return line + event + " from " + ip + ": " + details
	default:
		if strings.Contains(lowerEvent, "rate limit") || strings.Contains(lowerEvent, "rate limited") {
			return line + "Rate limit exceeded from " + ip
		}
		if strings.Contains(lowerEvent, "login") && (strings.Contains(lowerEvent, "fail") || strings.Contains(lowerEvent, "invalid")) {
			user := "unknown"
			if value := strings.TrimSpace(details); value != "" {
				user = value
			}
			return line + "Failed login attempt from " + ip + " for user " + user
		}
		return line + "Security event from " + ip + ": " + event + " " + details
	}
}

func escapeCEFLog(value string) string {
	return strings.NewReplacer("\\", "\\\\", "|", "\\|", "=", "\\=").Replace(value)
}

func asciiLogText(value string) string {
	var output strings.Builder
	for _, char := range value {
		switch {
		case char == '\n':
			output.WriteString(`\n`)
		case char == '\r':
			output.WriteString(`\r`)
		case char == '\t':
			output.WriteString(`\t`)
		case char < 0x20 || char > 0x7e:
			if char <= 0xffff {
				fmt.Fprintf(&output, `\u%04x`, char)
			} else {
				value := char - 0x10000
				fmt.Fprintf(&output, `\u%04x\u%04x`, 0xd800+(value>>10), 0xdc00+(value&0x3ff))
			}
		default:
			output.WriteRune(char)
		}
	}
	return output.String()
}

// RotateLogs rotates log files (called by scheduler)
func (l *Logger) RotateLogs() error {
	for _, kind := range []string{"access", "server", "error", "security", "debug"} {
		name := kind + ".log"
		if kind == "server" {
			name = "server.log"
		}
		currentPath := filepath.Join(l.logDir, name)
		info, err := os.Stat(currentPath)
		if err != nil || info.Size() == 0 {
			continue
		}
		policy := settingString("log.rotate", "weekly,50MB")
		if kind == "access" {
			policy = settingString("log.access.rotate", "monthly")
		}
		policy = settingString("log."+kind+".rotate", policy)
		if !rotationDue(currentPath, info, policy, time.Now()) {
			continue
		}
		keep := settingString("log."+kind+".keep", settingString("log.keep", "none"))
		compressed := globalLogCompression()
		if err := rotateLogFile(currentPath, keep, compressed, policy, time.Now()); err != nil {
			return fmt.Errorf("failed to rotate %s: %w", name, err)
		}
		if err := pruneRotatedLogs(l.logDir, name, keep, time.Now()); err != nil {
			return err
		}
	}
	l.auditMu.RLock()
	if l.auditLog != nil {
		if err := l.auditLog.Rotate(); err != nil {
			l.auditMu.RUnlock()
			return fmt.Errorf("failed to rotate audit log: %w", err)
		}
	}
	l.auditMu.RUnlock()

	return nil
}

func settingString(key, fallback string) string {
	value, exists, err := config.ReadSetting(key)
	if err != nil || !exists || value == nil || fmt.Sprint(value) == "" {
		return fallback
	}
	return fmt.Sprint(value)
}

func rotationDue(path string, info os.FileInfo, policy string, now time.Time) bool {
	parts := strings.Split(policy, ",")
	for _, part := range parts {
		part = strings.TrimSpace(strings.ToLower(part))
		if part == "never" {
			continue
		}
		if threshold := parseLogSize(part); threshold > 0 && info.Size() >= threshold {
			return true
		}
		period := rotationPeriod(part, now)
		if period != "" {
			pattern := path + ".*"
			archives, _ := filepath.Glob(pattern)
			already := false
			for _, archive := range archives {
				if strings.Contains(filepath.Base(archive), period) {
					already = true
					break
				}
			}
			if !already {
				return true
			}
		}
	}
	return false
}

func rotationPeriod(policy string, now time.Time) string {
	switch policy {
	case "daily":
		return now.Format("2006-01-02")
	case "weekly":
		year, week := now.ISOWeek()
		return fmt.Sprintf("%04d-W%02d", year, week)
	case "monthly":
		return now.Format("2006-01")
	case "yearly":
		return now.Format("2006")
	default:
		return ""
	}
}

func parseLogSize(value string) int64 {
	value = strings.TrimSpace(strings.ToUpper(value))
	multiplier := int64(1 << 20)
	if strings.HasSuffix(value, "GB") {
		multiplier = 1 << 30
		value = strings.TrimSuffix(value, "GB")
	} else if strings.HasSuffix(value, "MB") {
		value = strings.TrimSuffix(value, "MB")
	} else {
		return 0
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil || amount <= 0 {
		return 0
	}
	return amount * multiplier
}

func rotateLogFile(path, keep string, compress bool, policy string, now time.Time) error {
	if keep == "none" {
		return os.Truncate(path, 0)
	}
	tag := ""
	for _, part := range strings.Split(policy, ",") {
		if period := rotationPeriod(strings.TrimSpace(strings.ToLower(part)), now); period != "" {
			tag = period
			break
		}
	}
	if tag == "" {
		tag = now.Format("2006-01-02T150405")
	}
	archive := path + "." + tag + "-" + now.Format("150405")
	if compress {
		archive += ".gz"
	}
	if err := copyFile(path, archive); err != nil {
		return err
	}
	if compress {
		source, err := os.Open(archive)
		if err != nil {
			return err
		}
		defer func() { _ = source.Close() }()
		temporary := archive + ".tmp"
		destination, err := os.Create(temporary)
		if err != nil {
			return err
		}
		writer := gzip.NewWriter(destination)
		_, copyErr := io.Copy(writer, source)
		closeErr := writer.Close()
		fileErr := destination.Close()
		if copyErr != nil || closeErr != nil || fileErr != nil {
			_ = os.Remove(temporary)
			return errors.Join(copyErr, closeErr, fileErr)
		}
		if err := os.Rename(temporary, archive); err != nil {
			return err
		}
	}
	if err := os.Truncate(path, 0); err != nil {
		return err
	}
	return nil
}

func pruneRotatedLogs(dir, name, keep string, now time.Time) error {
	archives, err := filepath.Glob(filepath.Join(dir, name) + ".*")
	if err != nil {
		return err
	}
	if keep == "forever" || keep == "none" {
		return nil
	}
	if count, err := strconv.Atoi(keep); err == nil && count >= 0 {
		sort.Slice(archives, func(i, j int) bool {
			a, _ := os.Stat(archives[i])
			b, _ := os.Stat(archives[j])
			return a.ModTime().After(b.ModTime())
		})
		for _, archive := range archives[count:] {
			if err := os.Remove(archive); err != nil {
				return err
			}
		}
		return nil
	}
	cutoff, ok := retentionCutoff(keep, now)
	if !ok {
		return nil
	}
	for _, archive := range archives {
		info, err := os.Stat(archive)
		if err == nil && info.ModTime().Before(cutoff) {
			if err := os.Remove(archive); err != nil {
				return err
			}
		}
	}
	return nil
}

func retentionCutoff(value string, now time.Time) (time.Time, bool) {
	if len(value) < 2 {
		return time.Time{}, false
	}
	count, err := strconv.Atoi(value[:len(value)-1])
	if err != nil || count < 0 {
		return time.Time{}, false
	}
	switch value[len(value)-1] {
	case 'd':
		return now.AddDate(0, 0, -count), true
	case 'w':
		return now.AddDate(0, 0, -7*count), true
	case 'm':
		return now.AddDate(0, -count, 0), true
	}
	return time.Time{}, false
}

// ConfigureAudit applies the audit settings loaded at startup or by a config reload.
func (l *Logger) ConfigureAudit(settings config.AuditLogConfig) error {
	if l == nil {
		return nil
	}
	l.auditMu.Lock()
	defer l.auditMu.Unlock()
	if settings.Filename == "" {
		settings.Filename = "audit.log"
	}
	if filepath.Base(settings.Filename) != settings.Filename || settings.Filename == "." || settings.Filename == ".." {
		return fmt.Errorf("invalid audit log filename %q", settings.Filename)
	}
	fileMode := os.FileMode(0o600)
	if settings.Group != "" && privilege.StartedAsRoot() {
		fileMode = 0o640
	}
	nextPath := filepath.Join(l.logDir, settings.Filename)
	if !settings.Enabled {
		if l.auditLog != nil {
			if err := l.auditLog.Close(); err != nil {
				return err
			}
			l.auditLog = nil
		}
		l.auditPath = nextPath
		l.auditEnabled = false
		return nil
	}
	if l.auditLog != nil && l.auditPath == nextPath {
		if err := l.auditLog.Configure(auditlog.Options{Keep: settings.Keep, Compress: settings.Compress.Or(globalLogCompression()), FileMode: fileMode}); err != nil {
			return err
		}
	} else {
		if l.auditLog != nil {
			if err := l.auditLog.Close(); err != nil {
				return err
			}
		}
		opened, err := auditlog.Open(nextPath, auditlog.Options{Keep: settings.Keep, Compress: settings.Compress.Or(globalLogCompression()), FileMode: fileMode})
		if err != nil {
			return err
		}
		l.auditLog = opened
	}
	l.auditPath = nextPath
	l.auditEnabled = true
	return nil
}

// cleanOldLogs removes logs older than retention period
func (l *Logger) cleanOldLogs() error {
	for _, name := range []string{"access.log", "server.log", "error.log", "security.log", "debug.log"} {
		if err := pruneRotatedLogs(l.logDir, name, settingString("log.keep", "none"), time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies a file from src to dst
func copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = sourceFile.Close() }()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer func() { _ = destFile.Close() }()

	_, err = io.Copy(destFile, sourceFile)
	return err
}
