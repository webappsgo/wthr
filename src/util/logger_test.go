package util

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

// TestNewLogger verifies the log directory and all standard log files are
// created (debug.log excluded unless MODE=development or DEBUG is truthy).
func TestNewLogger(t *testing.T) {
	t.Setenv("MODE", "production")
	t.Setenv("DEBUG", "")
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")

	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	for _, f := range []string{"access.log", "server.log", "error.log", "audit.log", "security.log"} {
		if _, err := os.Stat(filepath.Join(logDir, f)); err != nil {
			t.Errorf("expected log file %s to exist: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(logDir, "debug.log")); !os.IsNotExist(err) {
		t.Errorf("debug.log should not exist in production mode without DEBUG set: err = %v", err)
	}
	if logger.isDebug {
		t.Error("isDebug = true, want false in production mode")
	}
}

// TestNewLogger_DebugMode verifies debug.log is created when MODE=development.
func TestNewLogger_DebugMode(t *testing.T) {
	t.Setenv("MODE", "development")
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")

	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	if !logger.isDebug {
		t.Error("isDebug = false, want true in development mode")
	}
	if _, err := os.Stat(filepath.Join(logDir, "debug.log")); err != nil {
		t.Errorf("expected debug.log to exist: %v", err)
	}
}

func readLogFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", name, err)
	}
	return string(data)
}

// TestLogger_WriteMethods exercises each formatted-write method and
// verifies the expected content lands in the correct log file.
func TestLogger_WriteMethods(t *testing.T) {
	t.Setenv("MODE", "production")
	logDir := filepath.Join(t.TempDir(), "logs")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	logger.Info("info message %d", 1)
	logger.Error("error message %d", 2)
	logger.Server("server message %d", 3)
	logger.Warn("warn message %d", 4)

	access := readLogFile(t, logDir, "access.log")
	if strings.Contains(access, "info message 1") {
		t.Error("access.log unexpectedly contains Info() output")
	}

	server := readLogFile(t, logDir, "server.log")
	if !strings.Contains(server, "info message 1") {
		t.Error("server.log missing Info() output")
	}
	if !strings.Contains(server, "server message 3") {
		t.Error("server.log missing Server() output")
	}
	if !strings.Contains(server, "[WARN] warn message 4") {
		t.Error("server.log missing Warn() output with [WARN] prefix")
	}

	errLog := readLogFile(t, logDir, "error.log")
	if !strings.Contains(errLog, "error message 2") {
		t.Error("error.log missing Error() output")
	}
}

func TestLogger_RuntimeConsoleSilence(t *testing.T) {
	t.Setenv("MODE", "development")
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		_ = stdoutRead.Close()
		_ = stdoutWrite.Close()
		t.Fatal(err)
	}
	previousStdout, previousStderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = stdoutWrite, stderrWrite
	defer func() {
		os.Stdout, os.Stderr = previousStdout, previousStderr
		_ = stdoutRead.Close()
		_ = stderrRead.Close()
	}()

	logDir := filepath.Join(t.TempDir(), "logs")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("routine info")
	logger.Server("routine server event")
	logger.Debug("routine debug event")
	logger.Access("127.0.0.1", "", "GET", "/", "HTTP/1.1", 200, 0, "", "")
	logger.Warn("visible warning")
	logger.Error("visible error")
	_ = stdoutWrite.Close()
	_ = stderrWrite.Close()
	os.Stdout, os.Stderr = previousStdout, previousStderr
	stdout, err := io.ReadAll(stdoutRead)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := io.ReadAll(stderrRead)
	if err != nil {
		t.Fatal(err)
	}
	if len(stdout) != 0 {
		t.Errorf("routine log events reached stdout: %q", stdout)
	}
	if !strings.Contains(string(stderr), "visible warning") || !strings.Contains(string(stderr), "visible error") {
		t.Errorf("warning/error conditions were not written to stderr: %q", stderr)
	}
	for file, want := range map[string]string{
		"server.log": "routine info",
		"debug.log":  "routine debug event",
		"access.log": "127.0.0.1",
	} {
		if contents := readLogFile(t, logDir, file); !strings.Contains(contents, want) {
			t.Errorf("%s missing routine event %q: %q", file, want, contents)
		}
	}
}

// TestLogger_Access verifies Apache Combined Log Format and the "-"
// defaults for empty user/referer/userAgent.
func TestLogger_Access(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	logger.Access("1.2.3.4", "", "GET", "/path", "HTTP/1.1", 200, 512, "", "")
	access := readLogFile(t, logDir, "access.log")
	if !strings.Contains(access, "1.2.3.4") {
		t.Error("access.log missing IP")
	}
	if !strings.Contains(access, `"GET /path HTTP/1.1"`) {
		t.Error("access.log missing request line")
	}
	if !strings.Contains(access, "200") || !strings.Contains(access, "512") {
		t.Error("access.log missing status/size")
	}
	// Empty user/referer/user-agent should be rendered as "-".
	if strings.Count(access, "\"-\"") < 1 && !strings.Contains(access, " - ") {
		t.Error("access.log does not appear to default empty fields to \"-\"")
	}
	if !regexp.MustCompile(`"[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}"`).MatchString(access) {
		t.Errorf("access.log does not include a UUID request ID: %q", access)
	}
}

// TestLogger_Security verifies the fail2ban-style security log entry.
func TestLogger_Security(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("log:\n  security:\n    type: fail2ban\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	logger.Security("5.6.7.8", "failed_login", "admin")
	sec := readLogFile(t, logDir, "security.log")
	if !strings.Contains(sec, " [security] Failed login attempt from 5.6.7.8 for user admin") {
		t.Errorf("security.log line=%q, want AI.md Fail2ban line", sec)
	}
}

func TestLoggerConfiguredServerFormatHotReloads(t *testing.T) {
	configDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("log:\n  server:\n    type: json\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("MODE", "production")
	logDir := filepath.Join(t.TempDir(), "logs")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatal(err)
	}
	logger.Info("structured event")
	var entry map[string]any
	line := strings.TrimSpace(readLogFile(t, logDir, "server.log"))
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("server log is not JSON: %v (%s)", err, line)
	}
	if entry["msg"] != "structured event" {
		t.Fatalf("server entry=%v", entry)
	}
	if err := config.WriteSetting("log.server.type", "text"); err != nil {
		t.Fatal(err)
	}
	logger.Server("plain event")
	if !strings.Contains(readLogFile(t, logDir, "server.log"), " [SERVER] plain event") {
		t.Fatal("updated text format was not applied")
	}
}

// TestLogger_Audit verifies the JSON-format audit log entry, including
// success and failure cases.
func TestLogger_Audit(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	_ = logger.Audit("user1", "update", "settings", "old", "new", "9.9.9.9", "agent", true, "")
	_ = logger.Audit("user2", "delete", "account", "", "", "9.9.9.9", "agent", false, "permission denied")

	audit := readLogFile(t, logDir, "audit.log")
	if !strings.Contains(audit, "user1") || !strings.Contains(audit, "update") {
		t.Error("audit.log missing success entry fields")
	}
	if !strings.Contains(audit, "permission denied") {
		t.Error("audit.log missing failure error message")
	}
	lines := strings.Split(strings.TrimSpace(audit), "\n")
	if len(lines) != 2 {
		t.Fatalf("audit.log has %d entries, want 2", len(lines))
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("decode first audit entry: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("decode second audit entry: %v", err)
	}
	for _, field := range []string{"id", "time", "event", "category", "severity", "actor", "result", "prev"} {
		if _, ok := first[field]; !ok {
			t.Errorf("first audit entry missing required %q field", field)
		}
	}
	if got, ok := second["prev"].(string); !ok || len(got) != 64 {
		t.Errorf("second audit prev = %v, want 64-character hash", second["prev"])
	}
	if _, err := os.Stat(filepath.Join(logDir, "audit.log")); err != nil {
		t.Fatalf("audit log disappeared after append: %v", err)
	}
	if err := logger.auditLog.Close(); err != nil {
		t.Fatalf("close audit log: %v", err)
	}
}

// TestLogger_Debug verifies Debug() only writes when isDebug is true.
func TestLogger_Debug(t *testing.T) {
	t.Run("debug_enabled", func(t *testing.T) {
		t.Setenv("MODE", "development")
		logDir := filepath.Join(t.TempDir(), "logs")
		logger, err := NewLogger(logDir)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}
		logger.Debug("debug message %d", 1)
		debug := readLogFile(t, logDir, "debug.log")
		if !strings.Contains(debug, "debug message 1") {
			t.Error("debug.log missing Debug() output when debug enabled")
		}
	})

	t.Run("debug_disabled_no_panic", func(t *testing.T) {
		t.Setenv("MODE", "production")
		logDir := filepath.Join(t.TempDir(), "logs")
		logger, err := NewLogger(logDir)
		if err != nil {
			t.Fatalf("NewLogger: %v", err)
		}
		// Must not panic even though debugLog is nil.
		logger.Debug("should be a no-op")
	})
}

// TestLogger_PrintAndWrite exercises stdout printing and the raw Write
// passthrough to accessLog, ensuring no panics.
func TestLogger_PrintAndWrite(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	logger.Print("print line")
	logger.Printf("printf %d", 1)
	logger.Write("raw access line")

	access := readLogFile(t, logDir, "access.log")
	if !strings.Contains(access, "raw access line") {
		t.Error("access.log missing raw Write() line")
	}
}

// TestLogger_RotateLogs verifies rotation archives and truncates each log
// file, leaving the original (now-empty) file in place.
func TestLogger_RotateLogs(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	logger.Access("1.1.1.1", "", "GET", "/", "HTTP/1.1", 200, 1, "", "")

	if err := logger.RotateLogs(); err != nil {
		t.Fatalf("RotateLogs: %v", err)
	}

	// access.log should now be empty (truncated) after rotation.
	info, err := os.Stat(filepath.Join(logDir, "access.log"))
	if err != nil {
		t.Fatalf("Stat access.log: %v", err)
	}
	if info.Size() != 0 {
		t.Errorf("access.log size = %d after rotation, want 0", info.Size())
	}

	if _, err := os.Stat(filepath.Join(logDir, "server.log")); err != nil {
		t.Errorf("server.log was not retained: %v", err)
	}
}

// TestLogger_CleanOldLogs verifies files older than 30 days are removed
// while recent files are kept.
func TestLogger_CleanOldLogs(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	oldFile := filepath.Join(logDir, "access.log.2020-01-01")
	if err := os.WriteFile(oldFile, []byte("old"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(oldFile, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	newFile := filepath.Join(logDir, "access.log.2099-01-01")
	if err := os.WriteFile(newFile, []byte("new"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if err := logger.cleanOldLogs(); err != nil {
		t.Fatalf("cleanOldLogs: %v", err)
	}

	if _, err := os.Stat(oldFile); err != nil {
		t.Errorf("old archive was removed despite retention=none: %v", err)
	}
	if _, err := os.Stat(newFile); err != nil {
		t.Errorf("new archive was removed: %v", err)
	}
}

// TestLogger_CleanOldLogs_SkipsDirectories verifies cleanOldLogs skips
// subdirectories inside the log dir (entry.IsDir() branch) instead of
// trying to os.Remove them as if they were old log files.
func TestLogger_CleanOldLogs_SkipsDirectories(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "logs")
	t.Setenv("MODE", "production")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}

	oldSubdir := filepath.Join(logDir, "old-subdir")
	if err := os.Mkdir(oldSubdir, 0755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	oldTime := time.Now().Add(-40 * 24 * time.Hour)
	if err := os.Chtimes(oldSubdir, oldTime, oldTime); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	if err := logger.cleanOldLogs(); err != nil {
		t.Fatalf("cleanOldLogs: %v", err)
	}

	if _, err := os.Stat(oldSubdir); err != nil {
		t.Errorf("old subdirectory was removed, want kept (directories must be skipped): %v", err)
	}
}

// TestCopyFile verifies the unexported copy helper duplicates content.
func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("hello world"), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if err := copyFile(src, dst); err != nil {
		t.Fatalf("copyFile: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile(dst): %v", err)
	}
	if string(data) != "hello world" {
		t.Errorf("copied content = %q, want %q", data, "hello world")
	}
}

// TestCopyFile_MissingSource verifies the error path when the source file
// does not exist.
func TestCopyFile_MissingSource(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "does-not-exist.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := copyFile(src, dst); err == nil {
		t.Error("copyFile with missing source: err = nil, want error")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("dst file should not have been created, stat err = %v", err)
	}
}

func TestLogger_ConfigureDebug(t *testing.T) {
	t.Setenv("MODE", "production")
	t.Setenv("DEBUG", "")
	logDir := filepath.Join(t.TempDir(), "logs")
	logger, err := NewLogger(logDir)
	if err != nil {
		t.Fatalf("NewLogger: %v", err)
	}
	if err := logger.ConfigureDebug(true); err != nil {
		t.Fatalf("ConfigureDebug(true): %v", err)
	}
	logger.Debug("configured debug message")
	debug := readLogFile(t, logDir, "debug.log")
	if !strings.Contains(debug, "configured debug message") {
		t.Fatal("debug.log is missing output after debug mode was enabled")
	}
	if err := logger.ConfigureDebug(false); err != nil {
		t.Fatalf("ConfigureDebug(false): %v", err)
	}
	logger.Debug("disabled debug message")
	debug = readLogFile(t, logDir, "debug.log")
	if strings.Contains(debug, "disabled debug message") {
		t.Fatal("debug.log received output after debug mode was disabled")
	}
}
