package service

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

// TestTor_NewTorService covers the constructor: directory creation, initial
// field state, and that it tolerates a nil DB (it only stores the pointer,
// never dereferences it during construction).
func TestTor_NewTorService(t *testing.T) {
	t.Run("creates data dir and default state", func(t *testing.T) {
		base := t.TempDir()
		ts := NewTorService(nil, base)
		if ts == nil {
			t.Fatal("NewTorService returned nil")
		}

		wantDir := filepath.Join(base, "tor")
		if ts.dataDir != wantDir {
			t.Errorf("dataDir = %q, want %q", ts.dataDir, wantDir)
		}
		if info, err := os.Stat(wantDir); err != nil || !info.IsDir() {
			t.Errorf("expected tor data dir to exist at %q: %v", wantDir, err)
		}
		if ts.isRunning {
			t.Error("isRunning should default to false")
		}
		if ts.healthStatus != "not_started" {
			t.Errorf("healthStatus = %q, want %q", ts.healthStatus, "not_started")
		}
		if !ts.monitorEnabled {
			t.Error("monitorEnabled should default to true")
		}
		if ts.monitorStop == nil {
			t.Error("monitorStop channel should be initialized")
		}
		if ts.ctx == nil || ts.cancel == nil {
			t.Error("ctx/cancel should be initialized")
		}
	})

	t.Run("nested data dir is created", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "a", "b", "c")
		ts := NewTorService(nil, base)
		if _, err := os.Stat(ts.dataDir); err != nil {
			t.Errorf("expected nested tor dir to be created: %v", err)
		}
	})
}

func TestTorLifecycleStateUsesOnlySafeLifecycleValues(t *testing.T) {
	missing := &TorService{torConfig: config.TorConfig{UseNetwork: true, Binary: "wthr-tor-binary-not-installed"}, lifecycle: torLifecycleStarting}
	if got := missing.LifecycleState(); got != "no_provider" {
		t.Fatalf("missing Tor binary lifecycle = %q, want no_provider", got)
	}
	disabled := &TorService{torConfig: config.TorConfig{UseNetwork: false}, lifecycle: torLifecycleDisabled}
	if got := disabled.LifecycleState(); got != "disabled" {
		t.Fatalf("disabled Tor lifecycle = %q, want disabled", got)
	}
	currentExecutable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for lifecycle, want := range map[string]string{torLifecycleStarting: "starting", torLifecycleBuilding: "building", torLifecycleRunning: "running", torLifecycleFailed: "error"} {
		service := &TorService{torConfig: config.TorConfig{UseNetwork: true, Binary: currentExecutable}, lifecycle: lifecycle}
		if got := service.LifecycleState(); got != want {
			t.Errorf("Tor lifecycle %q = %q, want %q", lifecycle, got, want)
		}
	}
}

// TestTor_GetOnionAddress covers the plain getter, including the empty
// (never-started) boundary case.
func TestTor_GetOnionAddress(t *testing.T) {
	tests := []struct {
		name string
		addr string
	}{
		{"empty when never started", ""},
		{"returns stored address", "abcdefghijklmnop.onion"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := &TorService{onionAddress: tt.addr}
			if got := ts.GetOnionAddress(); got != tt.addr {
				t.Errorf("GetOnionAddress() = %q, want %q", got, tt.addr)
			}
		})
	}
}

// TestTor_IsRunning covers both boolean states of the running flag.
func TestTor_IsRunning(t *testing.T) {
	tests := []struct {
		name      string
		isRunning bool
	}{
		{"not running", false},
		{"running", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ts := &TorService{isRunning: tt.isRunning}
			if got := ts.IsRunning(); got != tt.isRunning {
				t.Errorf("IsRunning() = %v, want %v", got, tt.isRunning)
			}
		})
	}
}

// TestTor_GetStatus covers the disconnected and connected branches of the
// status map, including the fields that only appear when running.
func TestTor_GetStatus(t *testing.T) {
	t.Run("disconnected", func(t *testing.T) {
		ts := &TorService{
			isRunning:    false,
			healthStatus: "not_started",
			dataDir:      "/tmp/x",
		}
		status := ts.GetStatus()
		if status["state"] != "disconnected" {
			t.Errorf("state = %v, want disconnected", status["state"])
		}
		if status["uptime_seconds"] != int64(0) {
			t.Errorf("uptime_seconds = %v, want 0", status["uptime_seconds"])
		}
	})

	t.Run("connected", func(t *testing.T) {
		start := time.Now().Add(-5 * time.Minute)
		ts := &TorService{
			isRunning:       true,
			onionAddress:    "abc.onion",
			dataDir:         "/tmp/x",
			healthStatus:    "healthy",
			restartCount:    2,
			startTime:       start,
			lastHealthCheck: time.Now(),
		}
		status := ts.GetStatus()
		if status["state"] != "connected" {
			t.Errorf("state = %v, want connected", status["state"])
		}
		if status["onion_address"] != "abc.onion" {
			t.Errorf("onion_address = %v, want abc.onion", status["onion_address"])
		}
		if uptime, ok := status["uptime_seconds"].(int64); !ok || uptime <= 0 {
			t.Errorf("uptime_seconds = %v, want a positive integer", status["uptime_seconds"])
		}
	})
}

// TestTor_GetHealthStatus covers the health status snapshot map.
func TestTor_GetHealthStatus(t *testing.T) {
	ts := &TorService{
		healthStatus:   "healthy",
		isRunning:      true,
		restartCount:   3,
		monitorEnabled: true,
		startTime:      time.Now().Add(-1 * time.Minute),
	}
	got := ts.GetHealthStatus()
	if got["status"] != "healthy" {
		t.Errorf("status = %v, want healthy", got["status"])
	}
	if got["is_running"] != true {
		t.Errorf("is_running = %v, want true", got["is_running"])
	}
	if got["restart_count"] != 3 {
		t.Errorf("restart_count = %v, want 3", got["restart_count"])
	}
	if got["monitoring_active"] != true {
		t.Errorf("monitoring_active = %v, want true", got["monitoring_active"])
	}
	if uptime, ok := got["uptime"].(string); !ok || uptime == "" {
		t.Errorf("uptime = %v, want non-empty string", got["uptime"])
	}
}

// TestTor_Stop_NilTor covers the early-return path of Stop() when the
// service was never started, so it must not touch the monitor channel or
// panic on a empty onion service ID/tor.
func TestTor_Stop_NilTor(t *testing.T) {
	ts := &TorService{
		monitorEnabled: true,
		monitorStop:    make(chan struct{}),
		isRunning:      false,
	}
	if err := ts.StopTorService(); err != nil {
		t.Fatalf("Stop() with nil tor = %v, want nil", err)
	}
	// The monitor channel must remain open (Stop returned before closing it).
	select {
	case <-ts.monitorStop:
		t.Error("monitorStop was closed even though Stop() short-circuited")
	default:
	}

	// Idempotent: calling Stop() again is still a no-op, no panic.
	if err := ts.StopTorService(); err != nil {
		t.Fatalf("second Stop() call = %v, want nil", err)
	}
}

// TestTorrcContentUsesDedicatedBackend verifies torrc owns the hidden service
// and only exposes the dedicated loopback backend and app-local listeners.
func TestTorrcContentUsesDedicatedBackend(t *testing.T) {
	cfg := config.DefaultTorConfig()
	cfg.AllowUserPreference = false
	content := torrcContent(cfg, "/data/tor", "/data/tor/site", 12345)
	for _, expected := range []string{
		"ControlPort 127.0.0.1:auto",
		"ControlPortWriteToFile",
		"CookieAuthentication 1",
		"__OwningControllerProcess",
		"PidFile",
		"HiddenServicePort 80 127.0.0.1:12345",
		"SocksPort 0",
		"ORPort 0",
	} {
		if !strings.Contains(content, expected) {
			t.Errorf("torrc missing %q", expected)
		}
	}
	if strings.Contains(strings.ToUpper(content), "ADD_ONION") {
		t.Error("torrc must not configure ADD_ONION")
	}
	if strings.Index(content, "HiddenServiceDir ") > strings.Index(content, "HiddenServiceMaxStreams ") || strings.Index(content, "HiddenServiceDir ") > strings.Index(content, "HiddenServiceMaxStreamsCloseCircuit ") {
		t.Error("hidden-service-specific Tor directives must follow HiddenServiceDir")
	}
	if !strings.Contains(content, "__OwningControllerProcess "+strconv.Itoa(os.Getpid())) {
		t.Error("torrc must bind the Tor child lifetime to this server process")
	}
}

func TestTorShouldUseTorPreferencePrecedence(t *testing.T) {
	falseValue, trueValue := false, true
	for _, tc := range []struct {
		name       string
		server     bool
		allow      bool
		preference *bool
		want       bool
	}{
		{name: "server default", server: true, allow: false, preference: &falseValue, want: true},
		{name: "inherit server false", server: false, allow: true, want: false},
		{name: "user enables", server: false, allow: true, preference: &trueValue, want: true},
		{name: "user disables", server: true, allow: true, preference: &falseValue, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := &TorService{torConfig: config.TorConfig{UseNetwork: tc.server, AllowUserPreference: tc.allow}}
			if got := ts.ShouldUseTor(tc.preference); got != tc.want {
				t.Errorf("ShouldUseTor() = %t, want %t", got, tc.want)
			}
		})
	}
}

// TestTor_EnableDisableMonitoring covers toggling monitoring, including
// idempotency (repeated enable/disable calls must not panic on a
// double-close of the stop channel or spawn duplicate goroutines).
func TestTor_EnableDisableMonitoring(t *testing.T) {
	ts := NewTorService(nil, t.TempDir())

	// Constructor already enables monitoring; disable it first.
	ts.DisableMonitoring()
	if ts.monitorEnabled {
		t.Fatal("expected monitoring disabled")
	}

	// Idempotent: disabling again must not panic (no double-close).
	ts.DisableMonitoring()
	if ts.monitorEnabled {
		t.Fatal("expected monitoring to remain disabled")
	}

	ts.EnableMonitoring()
	if !ts.monitorEnabled {
		t.Fatal("expected monitoring enabled")
	}

	// Idempotent: enabling again must not panic or replace the channel improperly.
	ch := ts.monitorStop
	ts.EnableMonitoring()
	if ts.monitorStop != ch {
		t.Error("re-enabling an already-enabled monitor should not replace the channel")
	}

	// Clean up: disable so the test does not leak state (no goroutine was
	// started since isRunning is false).
	ts.DisableMonitoring()
}

// TestTor_MonitorHealth_StopsOnSignal covers the monitor loop's shutdown
// path: closing monitorStop must cause monitorHealth to return promptly
// rather than waiting on its 30s ticker.
func TestTor_MonitorHealth_StopsOnSignal(t *testing.T) {
	ts := &TorService{
		monitorStop:  make(chan struct{}),
		healthStatus: "healthy",
	}
	close(ts.monitorStop)

	done := make(chan struct{})
	go func() {
		ts.monitorHealth()
		close(done)
	}()

	select {
	case <-done:
		// success
	case <-time.After(2 * time.Second):
		t.Fatal("monitorHealth did not return after monitorStop was closed")
	}
}

func TestTor_StopMonitorLockedIsIdempotent(t *testing.T) {
	ts := &TorService{monitorStop: make(chan struct{})}

	ts.mu.Lock()
	ts.stopMonitorLocked()
	ts.stopMonitorLocked()
	ts.mu.Unlock()

	select {
	case <-ts.monitorStop:
	default:
		t.Fatal("monitor stop signal remains open")
	}
	if !ts.monitorStopClosed {
		t.Fatal("monitorStopClosed = false after stopping monitor")
	}
}
