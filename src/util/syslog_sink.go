package util

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/webappsgo/wthr/src/config"
)

const syslogQueueSize = 1024

var (
	syslogDropped = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "wthr_syslog_dropped_events_total",
		Help: "Number of log events dropped because the remote syslog queue was full.",
	})
	syslogMetricOnce sync.Once
)

type syslogSettings struct {
	enabled, forwardDebug bool
	tlsVerifyPeer         bool
	address, transport    string
	appName, facility     string
	caFile, certFile      string
	keyFile               string
}

type syslogEvent struct {
	kind, level, message string
	time                 time.Time
}

type remoteSyslogSink struct {
	settings         syslogSettings
	redactionSecrets []string
	configDir        string
	hostname         string
	queue            chan syslogEvent
	stop             chan struct{}
	done             chan struct{}
	closed           atomic.Bool
	lastWarning      atomic.Int64
}

// ConfigureSyslog reloads the optional remote syslog sink from merged config.
func (l *Logger) ConfigureSyslog() error {
	if l == nil {
		return nil
	}
	settings, err := readSyslogSettings()
	if err != nil {
		return err
	}
	configDir := config.CurrentConfigDir()
	if settings.enabled {
		if err := prepareSyslogTLSFiles(settings, configDir); err != nil {
			return err
		}
	}
	var secrets []string
	if settings.enabled {
		secrets, err = config.SecretValuesForRedaction()
		if err != nil {
			return fmt.Errorf("load configured secrets for log redaction: %w", err)
		}
	}
	var next *remoteSyslogSink
	if settings.enabled {
		next, err = newRemoteSyslogSink(settings, configDir)
		if err != nil {
			return err
		}
		next.redactionSecrets = secrets
	}
	l.syslogMu.Lock()
	previous := l.syslogSink
	l.syslogSink = next
	l.syslogMu.Unlock()
	go previous.close()
	return nil
}

// ReconfigureProcessSyslog reloads the registered logger after an operator
// changes remote syslog settings through the admin API.
func ReconfigureProcessSyslog() error {
	if logger := currentProcessLogger(); logger != nil {
		return logger.ConfigureSyslog()
	}
	return nil
}

func (l *Logger) forwardSyslog(kind, level, message string) {
	if l == nil {
		return
	}
	l.syslogMu.RLock()
	sink := l.syslogSink
	if sink != nil {
		sink.enqueue(syslogEvent{kind: kind, level: level, message: message, time: time.Now()})
	}
	if sink := l.lokiSink; sink != nil {
		sink.enqueue(syslogEvent{kind: kind, level: level, message: message, time: time.Now()})
	}
	l.syslogMu.RUnlock()
}

// ForwardRemoteLogs queues a structured event for each configured remote sink.
func (l *Logger) ForwardRemoteLogs(kind, level, message string) {
	l.forwardSyslog(kind, level, message)
}

// Close stops asynchronous log delivery during orderly process shutdown.
func (l *Logger) Close() {
	if l == nil {
		return
	}
	l.syslogMu.Lock()
	sink := l.syslogSink
	l.syslogSink = nil
	loki := l.lokiSink
	l.lokiSink = nil
	l.syslogMu.Unlock()
	sink.close()
	loki.close()
}

func redactConfiguredSecrets(message string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "xxxxx")
		}
	}
	return redactSyslogMessage(message)
}

func readSyslogSettings() (syslogSettings, error) {
	settings := syslogSettings{transport: "udp", appName: ProjectName, facility: "user", tlsVerifyPeer: true}
	fields := []struct {
		key string
		set func(any)
	}{
		{"log.syslog.enabled", func(v any) { settings.enabled, _ = v.(bool) }},
		{"log.syslog.forward_debug", func(v any) { settings.forwardDebug, _ = v.(bool) }},
		{"log.syslog.address", func(v any) { settings.address, _ = v.(string) }},
		{"log.syslog.transport", func(v any) { settings.transport, _ = v.(string) }},
		{"log.syslog.app_name", func(v any) { settings.appName, _ = v.(string) }},
		{"log.syslog.facility", func(v any) { settings.facility, _ = v.(string) }},
		{"log.syslog.tls_verify_peer", func(v any) { settings.tlsVerifyPeer, _ = v.(bool) }},
		{"log.syslog.tls_ca_file", func(v any) { settings.caFile, _ = v.(string) }},
		{"log.syslog.tls_client_cert_file", func(v any) { settings.certFile, _ = v.(string) }},
		{"log.syslog.tls_client_key_file", func(v any) { settings.keyFile, _ = v.(string) }},
	}
	for _, field := range fields {
		value, exists, err := config.ReadSetting(field.key)
		if err != nil {
			return settings, err
		}
		if exists {
			field.set(value)
		}
	}
	if settings.transport == "" {
		settings.transport = "udp"
	}
	if settings.appName == "" {
		settings.appName = ProjectName
	}
	if settings.facility == "" {
		settings.facility = "user"
	}
	return settings, nil
}

func newRemoteSyslogSink(settings syslogSettings, configDir string) (*remoteSyslogSink, error) {
	if !settings.enabled {
		return nil, nil
	}
	if strings.TrimSpace(settings.address) == "" {
		return nil, fmt.Errorf("enabled syslog requires an address")
	}
	if settings.transport != "udp" && settings.transport != "tcp" && settings.transport != "tls" {
		return nil, fmt.Errorf("syslog transport must be udp, tcp, or tls")
	}
	if !validSyslogAppName(settings.appName) {
		return nil, fmt.Errorf("syslog app_name is invalid")
	}
	if _, ok := syslogFacility[settings.facility]; !ok {
		return nil, fmt.Errorf("syslog facility is invalid")
	}
	if (settings.certFile == "") != (settings.keyFile == "") {
		return nil, fmt.Errorf("syslog client certificate and key must be configured together")
	}
	if settings.transport == "tls" {
		if _, err := buildSyslogTLSConfig(settings, configDir); err != nil {
			return nil, err
		}
	}
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "-"
	}
	sink := &remoteSyslogSink{
		settings:  settings,
		configDir: configDir,
		hostname:  sanitizeHeader(hostname),
		queue:     make(chan syslogEvent, syslogQueueSize),
		stop:      make(chan struct{}),
		done:      make(chan struct{}),
	}
	syslogMetricOnce.Do(func() { _ = prometheus.Register(syslogDropped) })
	go sink.run()
	return sink, nil
}

func prepareSyslogTLSFiles(settings syslogSettings, configDir string) error {
	for _, name := range []string{settings.caFile, settings.certFile, settings.keyFile} {
		if name == "" {
			continue
		}
		if _, err := syslogTLSPath(configDir, name); err != nil {
			return err
		}
	}
	if settings.keyFile != "" {
		path, err := syslogTLSPath(configDir, settings.keyFile)
		if err != nil {
			return err
		}
		if err := os.Chmod(path, 0600); err != nil {
			return fmt.Errorf("set syslog client key permissions: %w", err)
		}
	}
	return nil
}

func (s *remoteSyslogSink) enqueue(event syslogEvent) {
	if s == nil || s.closed.Load() {
		return
	}
	if event.kind == "debug" && !s.settings.forwardDebug {
		return
	}
	switch event.kind {
	case "access", "server", "error", "audit", "security", "debug":
	default:
		return
	}
	select {
	case s.queue <- event:
	default:
		syslogDropped.Inc()
		s.warnQueueFull()
	}
}

func (s *remoteSyslogSink) warnQueueFull() {
	s.warnLocal("remote syslog queue is full; newest event dropped")
}

func (s *remoteSyslogSink) warnLocal(message string, args ...any) {
	now := time.Now().Unix()
	previous := s.lastWarning.Load()
	if now-previous < 60 || !s.lastWarning.CompareAndSwap(previous, now) {
		return
	}
	if logger := currentProcessLogger(); logger != nil {
		logger.localWarning(message, args...)
	}
}

func (s *remoteSyslogSink) run() {
	defer close(s.done)
	for {
		select {
		case event := <-s.queue:
			event.message = redactConfiguredSecrets(event.message, s.redactionSecrets)
			if err := s.sendWithRetry(event); err != nil {
				s.warnLocal("remote syslog delivery failed after retries: %v", err)
			}
		case <-s.stop:
			return
		}
	}
}

func (s *remoteSyslogSink) sendWithRetry(event syslogEvent) error {
	delay := time.Second
	var lastErr error
	for attempt := 0; attempt < 8; attempt++ {
		if err := s.send(event); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt == 7 {
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-s.stop:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return fmt.Errorf("remote syslog stopped during retry")
		}
		delay *= 2
		if delay > 30*time.Second {
			delay = 30 * time.Second
		}
	}
	return lastErr
}

func (s *remoteSyslogSink) send(event syslogEvent) error {
	message := formatRemoteSyslog(s.settings, s.hostname, os.Getpid(), event)
	address, network, err := syslogNetworkAddress(s.settings.address, s.settings.transport)
	if err != nil {
		return err
	}
	dialer := net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	if s.settings.transport == "tls" {
		tlsConfig, err := buildSyslogTLSConfig(s.settings, s.configDir)
		if err != nil {
			return err
		}
		conn, err = tls.DialWithDialer(&dialer, network, address, tlsConfig)
		if err != nil {
			return err
		}
	} else {
		conn, err = dialer.Dial(network, address)
		if err != nil {
			return err
		}
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if s.settings.transport == "udp" {
		_, err = conn.Write([]byte(message))
		return err
	}
	framed := strconv.Itoa(len([]byte(message))) + " " + message
	_, err = conn.Write([]byte(framed))
	return err
}

func (s *remoteSyslogSink) close() {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	close(s.stop)
	<-s.done
}

func syslogNetworkAddress(address, transport string) (string, string, error) {
	if strings.HasPrefix(address, "/") {
		if transport == "tls" {
			return "", "", fmt.Errorf("TLS syslog requires a TCP host")
		}
		if transport == "udp" {
			return address, "unixgram", nil
		}
		return address, "unix", nil
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		if !strings.Contains(err.Error(), "missing port in address") {
			if parsedIP := net.ParseIP(address); parsedIP == nil || parsedIP.To4() != nil {
				return "", "", fmt.Errorf("invalid syslog address")
			}
		}
		host = address
		port = ""
	}
	if strings.TrimSpace(host) == "" {
		return "", "", fmt.Errorf("syslog address host is empty")
	}
	if port == "" {
		port = "514"
		if transport == "tls" {
			port = "6514"
		}
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		return "", "", fmt.Errorf("syslog port is invalid")
	}
	network := transport
	if transport == "tls" {
		network = "tcp"
	}
	return net.JoinHostPort(host, port), network, nil
}

func buildSyslogTLSConfig(settings syslogSettings, configDir string) (*tls.Config, error) {
	// Peer and hostname verification follow the explicit operator setting.
	result := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: syslogServerName(settings.address), InsecureSkipVerify: !settings.tlsVerifyPeer}
	if settings.caFile != "" {
		path, err := syslogTLSPath(configDir, settings.caFile)
		if err != nil {
			return nil, err
		}
		pem, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read syslog CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("syslog CA file contains no certificates")
		}
		result.RootCAs = pool
	}
	if settings.certFile != "" {
		certPath, err := syslogTLSPath(configDir, settings.certFile)
		if err != nil {
			return nil, err
		}
		keyPath, err := syslogTLSPath(configDir, settings.keyFile)
		if err != nil {
			return nil, err
		}
		if err := os.Chmod(keyPath, 0600); err != nil {
			return nil, fmt.Errorf("set syslog client key permissions: %w", err)
		}
		certificate, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return nil, fmt.Errorf("load syslog client certificate: %w", err)
		}
		result.Certificates = []tls.Certificate{certificate}
	}
	return result, nil
}

func syslogTLSPath(configDir, name string) (string, error) {
	if name == "" || !filepath.IsLocal(name) {
		return "", fmt.Errorf("syslog TLS file path must be relative to config ssl directory")
	}
	root := filepath.Join(configDir, "ssl")
	path := filepath.Join(root, name)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("resolve syslog TLS directory: %w", err)
	}
	resolvedPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("resolve syslog TLS file: %w", err)
	}
	relative, err := filepath.Rel(resolvedRoot, resolvedPath)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("syslog TLS file resolves outside config ssl directory")
	}
	info, err := os.Stat(resolvedPath)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("syslog TLS path is not a regular file")
	}
	return resolvedPath, nil
}

func syslogServerName(address string) string {
	if strings.HasPrefix(address, "/") {
		return ""
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return strings.Trim(address, "[]")
	}
	return strings.Trim(host, "[]")
}

var syslogFacility = map[string]int{
	"kern": 0, "user": 1, "mail": 2, "daemon": 3, "auth": 4, "syslog": 5,
	"lpr": 6, "news": 7, "uucp": 8, "cron": 9, "authpriv": 10,
	"ftp": 11, "ntp": 12, "audit": 13, "alert": 14, "clock": 15,
	"local0": 16, "local1": 17, "local2": 18, "local3": 19,
	"local4": 20, "local5": 21, "local6": 22, "local7": 23,
}

func formatRemoteSyslog(settings syslogSettings, hostname string, pid int, event syslogEvent) string {
	severity := syslogSeverity(event.kind, event.level)
	pri := syslogFacility[settings.facility]*8 + severity
	stamp := event.time.UTC().Format(time.RFC3339Nano)
	if event.time.IsZero() {
		stamp = "-"
	}
	msgID := strings.ToUpper(event.kind)
	structured := fmt.Sprintf(`[wthr@32473 category="%s" level="%s"]`, escapeSyslogSD(event.kind), escapeSyslogSD(event.level))
	message := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == 0 || (r < 0x20 && r != '\t') || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(event.message, "�"))
	return fmt.Sprintf("<%d>1 %s %s %s %d %s %s %s", pri, stamp, sanitizeHeader(hostname), sanitizeHeader(settings.appName), pid, msgID, structured, message)
}

func syslogSeverity(kind, level string) int {
	switch strings.ToLower(level) {
	case "emerg", "emergency":
		return 0
	case "alert":
		return 1
	case "critical", "fatal":
		return 2
	case "error":
		return 3
	case "warn", "warning":
		return 4
	case "debug", "trace":
		return 7
	default:
		if kind == "security" {
			return 4
		}
		return 6
	}
}

func escapeSyslogSD(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return strings.ReplaceAll(value, "]", `\]`)
}

func sanitizeHeader(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Map(func(r rune) rune {
		if r <= 0x20 || r > 0x7e {
			return '_'
		}
		return r
	}, value)
	if value == "" {
		return "-"
	}
	return value
}

func validSyslogAppName(value string) bool {
	if value == "" || len(value) > 48 {
		return false
	}
	for _, r := range value {
		if r < 33 || r > 126 || strings.ContainsRune(`"[]`, r) {
			return false
		}
	}
	return true
}

func redactSyslogMessage(message string) string {
	message = syslogBearerPattern.ReplaceAllString(message, "Bearer xxxxx")
	message = syslogCredentialPattern.ReplaceAllStringFunc(message, func(match string) string {
		separator := strings.LastIndexAny(match, ":=")
		if separator < 0 {
			return match
		}
		return match[:separator+1] + "xxxxx"
	})
	return message
}

var syslogBearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]+=*`)
var syslogCredentialPattern = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api[_-]?key|authorization|bearer)\b["']?\s*[:=]\s*["']?(?:bearer\s+)?[^,"'\s}\]]+["']?`)
