package util

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/webappsgo/wthr/src/config"
)

const lokiQueueSize = 10000

var (
	lokiDropped    = prometheus.NewCounter(prometheus.CounterOpts{Name: "wthr_loki_dropped_events_total", Help: "Number of log events dropped because the Loki queue was full."})
	lokiMetricOnce sync.Once
)

type lokiSettings struct {
	enabled, debug                                      bool
	url, tenant, token, username, password, environment string
}

type lokiSink struct {
	settings         lokiSettings
	redactionSecrets []string
	client           *http.Client
	queue            chan syslogEvent
	stop             chan struct{}
	done             chan struct{}
	closed           atomic.Bool
	lastWarning      atomic.Int64
	statusMu         sync.RWMutex
	sending          bool
	lastSuccessAt    *time.Time
	lastFailureCode  string
	batchDepth       atomic.Int64
}

// LokiDeliveryStatus exposes only local, non-sensitive outbound sink state.
type LokiDeliveryStatus struct {
	Enabled         bool       `json:"enabled"`
	State           string     `json:"state"`
	QueueDepth      int        `json:"queue_depth"`
	LastSuccessAt   *time.Time `json:"last_success_at"`
	LastFailureCode *string    `json:"last_failure_code"`
}

// ProcessLokiDeliveryStatus returns the local status for the configured sink.
func ProcessLokiDeliveryStatus() LokiDeliveryStatus {
	logger := currentProcessLogger()
	if logger == nil {
		return LokiDeliveryStatus{State: "disabled"}
	}
	logger.syslogMu.RLock()
	sink := logger.lokiSink
	logger.syslogMu.RUnlock()
	if sink == nil {
		return LokiDeliveryStatus{State: "disabled"}
	}
	return sink.deliveryStatus()
}

func (s *lokiSink) deliveryStatus() LokiDeliveryStatus {
	s.statusMu.RLock()
	defer s.statusMu.RUnlock()
	state := "idle"
	if s.sending {
		state = "sending"
	} else if s.lastFailureCode != "" {
		state = "error"
	}
	var failure *string
	if s.lastFailureCode != "" {
		value := s.lastFailureCode
		failure = &value
	}
	return LokiDeliveryStatus{Enabled: true, State: state, QueueDepth: len(s.queue) + int(s.batchDepth.Load()), LastSuccessAt: s.lastSuccessAt, LastFailureCode: failure}
}

func (l *Logger) ConfigureLoki() error {
	if l == nil {
		return nil
	}
	s, err := readLokiSettings()
	if err != nil {
		return err
	}
	var next *lokiSink
	if s.enabled {
		client, err := newLokiHTTPClient(s.url)
		if err != nil {
			return err
		}
		secrets, err := config.SecretValuesForRedaction()
		if err != nil {
			return fmt.Errorf("load configured secrets for Loki redaction: %w", err)
		}
		next = &lokiSink{settings: s, redactionSecrets: secrets, client: client, queue: make(chan syslogEvent, lokiQueueSize), stop: make(chan struct{}), done: make(chan struct{})}
		lokiMetricOnce.Do(func() { _ = prometheus.Register(lokiDropped) })
		go next.run()
	}
	l.syslogMu.Lock()
	previous := l.lokiSink
	l.lokiSink = next
	l.syslogMu.Unlock()
	go previous.close()
	return nil
}

func ReconfigureProcessLoki() error {
	if logger := currentProcessLogger(); logger != nil {
		return logger.ConfigureLoki()
	}
	return nil
}

func readLokiSettings() (lokiSettings, error) {
	s := lokiSettings{}
	fields := []struct {
		key string
		set func(any)
	}{
		{"metrics.loki.enabled", func(v any) { s.enabled, _ = v.(bool) }}, {"metrics.loki.debug", func(v any) { s.debug, _ = v.(bool) }},
		{"metrics.loki.url", func(v any) { s.url, _ = v.(string) }}, {"metrics.loki.tenant", func(v any) { s.tenant, _ = v.(string) }},
		{"metrics.loki.token.push", func(v any) { s.token, _ = v.(string) }}, {"metrics.loki.username", func(v any) { s.username, _ = v.(string) }},
		{"metrics.loki.password", func(v any) { s.password, _ = v.(string) }}, {"metrics.loki.environment", func(v any) { s.environment, _ = v.(string) }},
	}
	for _, f := range fields {
		v, _, err := config.ReadSetting(f.key)
		if err != nil {
			return s, fmt.Errorf("read Loki setting %s: %w", f.key, err)
		}
		f.set(v)
	}
	if s.enabled {
		if _, err := validateLokiURL(s.url); err != nil {
			return s, err
		}
		if err := ValidateLokiCredentials(s.token, s.username, s.password); err != nil {
			return s, err
		}
		if len(s.tenant) > 256 || hasHeaderControl(s.tenant) || len(s.environment) > 128 {
			return s, fmt.Errorf("loki tenant or environment setting is invalid")
		}
	}
	return s, nil
}

func newLokiHTTPClient(raw string) (*http.Client, error) {
	u, err := parseLokiURL(raw)
	if err != nil {
		return nil, err
	}
	addresses, err := resolveLokiAddresses(u)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	transport := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 4, MaxIdleConnsPerHost: 2}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		if !strings.EqualFold(host, u.Hostname()) {
			return nil, fmt.Errorf("loki client refused an unexpected destination")
		}
		var last error
		for _, ip := range addresses {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
	return &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, nil
}

func validateLokiURL(raw string) (*url.URL, error) {
	u, err := parseLokiURL(raw)
	if err != nil {
		return nil, err
	}
	if _, err := resolveLokiAddresses(u); err != nil {
		return nil, err
	}
	return u, nil
}

func parseLokiURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, fmt.Errorf("invalid Loki push URL")
	}
	if len(raw) > 2048 || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Host == "" || !strings.HasSuffix(u.Path, "/loki/api/v1/push") {
		return nil, fmt.Errorf("loki URL must be a full push endpoint ending in /loki/api/v1/push without embedded credentials or query values")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, fmt.Errorf("loki URL scheme must be HTTPS or private-network HTTP")
	}
	return u, nil
}

func resolveLokiAddresses(u *url.URL) ([]net.IPAddr, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	host := u.Hostname()
	addresses := make([]net.IPAddr, 0, 2)
	if ip := net.ParseIP(host); ip != nil {
		addresses = append(addresses, net.IPAddr{IP: ip})
	} else {
		var err error
		addresses, err = net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("resolve Loki destination")
		}
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("loki destination has no addresses")
	}
	for _, address := range addresses {
		ip := address.IP
		if v4 := ip.To4(); v4 != nil {
			ip = v4
		}
		private := ip.IsPrivate() || ip.IsLoopback()
		blocked := ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || isLokiCGNAT(ip) || (!private && !ip.IsGlobalUnicast())
		if blocked || (u.Scheme == "http" && !private) {
			return nil, fmt.Errorf("loki destination resolves outside the permitted network")
		}
	}
	return addresses, nil
}

func isLokiCGNAT(ip net.IP) bool {
	_, network, _ := net.ParseCIDR("100.64.0.0/10")
	return network.Contains(ip)
}

// ValidateLokiPushURL checks the operator-configured outbound Loki endpoint.
func ValidateLokiPushURL(raw string) error { _, err := validateLokiURL(raw); return err }

// ValidateLokiCredentials enforces a single supported auth mode and bounded values.
func ValidateLokiCredentials(token, username, password string) error {
	if len(token) > 4096 || len(username) > 4096 || len(password) > 4096 || hasHeaderControl(token) || hasHeaderControl(username) || hasHeaderControl(password) {
		return fmt.Errorf("loki credentials are invalid")
	}
	if (username == "") != (password == "") {
		return fmt.Errorf("loki Basic authentication requires both username and password")
	}
	if token != "" && username != "" {
		return fmt.Errorf("configure either Loki bearer or Basic authentication")
	}
	return nil
}

func hasHeaderControl(value string) bool {
	for _, r := range value {
		if r < ' ' || r == 0x7f {
			return true
		}
	}
	return false
}

func (s *lokiSink) enqueue(e syslogEvent) {
	if s == nil || s.closed.Load() {
		return
	}
	if e.kind == "debug" && !s.settings.debug {
		return
	}
	switch e.kind {
	case "access", "server", "error", "audit", "security", "debug":
	default:
		return
	}
	select {
	case s.queue <- e:
	default:
		lokiDropped.Inc()
		last := s.lastWarning.Load()
		now := time.Now().UnixNano()
		if (last == 0 || now-last > int64(time.Minute)) && s.lastWarning.CompareAndSwap(last, now) {
			if l := currentProcessLogger(); l != nil {
				l.localWarning("Loki queue is full; newest event dropped")
			}
		}
	}
}
func (s *lokiSink) run() {
	defer close(s.done)
	batch := make([]syslogEvent, 0, 1000)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	flush := func() {
		if len(batch) == 0 {
			return
		}
		s.statusMu.Lock()
		s.sending = true
		s.statusMu.Unlock()
		err := s.push(batch)
		s.statusMu.Lock()
		s.sending = false
		if err == nil {
			now := time.Now().UTC()
			s.lastSuccessAt = &now
			s.lastFailureCode = ""
		} else {
			s.lastFailureCode = "delivery_failed"
		}
		s.statusMu.Unlock()
		s.batchDepth.Add(-int64(len(batch)))
		if err != nil {
			if l := currentProcessLogger(); l != nil {
				l.localWarning("Loki delivery failed after retries: %v", err)
			}
		}
		batch = batch[:0]
	}
	for {
		select {
		case e := <-s.queue:
			batch = append(batch, e)
			s.batchDepth.Add(1)
			if len(batch) >= 1000 {
				flush()
			}
		case <-ticker.C:
			flush()
		case <-s.stop:
			dropped := len(batch) + len(s.queue)
			if dropped > 0 {
				if l := currentProcessLogger(); l != nil {
					l.localWarning("loki sink stopped during reconfiguration; %d queued events were dropped", dropped)
				}
			}
			return
		}
	}
}

func (s *lokiSink) push(events []syslogEvent) error {
	streams := make(map[string]*lokiStream)
	for _, e := range events {
		if e.kind == "debug" && !s.settings.debug {
			continue
		}
		level := strings.ToLower(e.level)
		if level == "critical" {
			level = "error"
		}
		if level != "error" && level != "warning" && level != "debug" {
			level = "info"
		}
		key := level
		if streams[key] == nil {
			labels := map[string]string{"service": ProjectName, "level": level}
			if s.settings.environment != "" {
				labels["environment"] = s.settings.environment
			}
			streams[key] = &lokiStream{Stream: labels}
		}
		line := redactConfiguredSecrets(e.message, s.redactionSecrets)
		streams[key].Values = append(streams[key].Values, [2]string{fmt.Sprintf("%d", e.time.UnixNano()), line})
	}
	if len(streams) == 0 {
		return nil
	}
	payload := lokiPushRequest{Streams: make([]*lokiStream, 0, len(streams))}
	for _, stream := range streams {
		payload.Streams = append(payload.Streams, stream)
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	var last error
	for attempt := 0; attempt < 8; attempt++ {
		req, err := http.NewRequest(http.MethodPost, s.settings.url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if s.settings.tenant != "" {
			req.Header.Set("X-Scope-OrgID", s.settings.tenant)
		}
		if s.settings.token != "" {
			req.Header.Set("Authorization", "Bearer "+s.settings.token)
		} else if s.settings.username != "" {
			req.SetBasicAuth(s.settings.username, s.settings.password)
		}
		resp, err := s.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			last = fmt.Errorf("loki returned HTTP %d", resp.StatusCode)
			if resp.StatusCode < 500 && resp.StatusCode != 429 {
				return last
			}
		} else {
			last = err
		}
		if attempt < 7 {
			timer := time.NewTimer(time.Duration(1<<min(attempt, 5)) * 250 * time.Millisecond)
			select {
			case <-timer.C:
			case <-s.stop:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				return fmt.Errorf("loki sink stopped during retry")
			}
		}
	}
	return last
}

type lokiPushRequest struct {
	Streams []*lokiStream `json:"streams"`
}
type lokiStream struct {
	Stream map[string]string `json:"stream"`
	Values [][2]string       `json:"values"`
}

func (s *lokiSink) close() {
	if s == nil || !s.closed.CompareAndSwap(false, true) {
		return
	}
	close(s.stop)
	<-s.done
	s.client.CloseIdleConnections()
}
