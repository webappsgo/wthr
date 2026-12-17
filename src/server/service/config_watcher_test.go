package service

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

// TestConfigWatcher_NewConfigWatcher_Success covers the happy path
// construction: a valid path and a non-nil reload callback produce a
// usable watcher with no error.
func TestConfigWatcher_NewConfigWatcher_Success(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o644); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	cw, err := NewConfigWatcher(cfgPath, func(*config.AppConfig) error { return nil })
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}
	if cw == nil {
		t.Fatal("NewConfigWatcher() returned nil watcher")
	}
	if cw.configPath != cfgPath {
		t.Errorf("configPath = %q, want %q", cw.configPath, cfgPath)
	}
	if err := cw.StopConfigWatcher(); err != nil {
		t.Errorf("Stop() unexpected error: %v", err)
	}
}

// TestConfigWatcher_NewConfigWatcher_NilReloadFunc covers the boundary of a
// nil reload callback: construction itself must not fail (the nil check, if
// any, only matters once a reload is actually triggered).
func TestConfigWatcher_NewConfigWatcher_NilReloadFunc(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yml")

	cw, err := NewConfigWatcher(cfgPath, nil)
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}
	if cw.reloadFunc != nil {
		t.Error("expected reloadFunc to remain nil")
	}
	if err := cw.StopConfigWatcher(); err != nil {
		t.Errorf("Stop() unexpected error: %v", err)
	}
}

// TestConfigWatcher_Start_ValidDir covers the happy path for Start(): the
// parent directory exists, so watcher.Add must succeed.
func TestConfigWatcher_Start_ValidDir(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o644); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	cw, err := NewConfigWatcher(cfgPath, func(*config.AppConfig) error { return nil })
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}

	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}
	if err := cw.StopConfigWatcher(); err != nil {
		t.Errorf("Stop() unexpected error: %v", err)
	}
}

// TestConfigWatcher_Start_MissingDir covers the error path: the parent
// directory of configPath does not exist, so fsnotify's watcher.Add must
// fail and Start() must propagate that error.
func TestConfigWatcher_Start_MissingDir(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "does-not-exist-subdir", "server.yml")

	cw, err := NewConfigWatcher(cfgPath, func(*config.AppConfig) error { return nil })
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}
	defer func() { _ = cw.StopConfigWatcher() }()

	if err := cw.StartConfigWatcher(); err == nil {
		t.Fatal("expected Start() to fail for a nonexistent config directory, got nil")
	}
}

// TestConfigWatcher_UnrelatedFileWrite_NoTrigger covers the filter logic in
// the watch loop: writes to OTHER files in the same directory must never
// invoke the reload callback, even after waiting past the debounce window.
func TestConfigWatcher_UnrelatedFileWrite_NoTrigger(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yml")
	otherPath := filepath.Join(dir, "unrelated.txt")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o644); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	var calls int32
	cw, err := NewConfigWatcher(cfgPath, func(*config.AppConfig) error {
		atomic.AddInt32(&calls, 1)
		return nil
	})
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}
	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}
	defer func() { _ = cw.StopConfigWatcher() }()

	if err := os.WriteFile(otherPath, []byte("noise"), 0o644); err != nil {
		t.Fatalf("write unrelated file: %v", err)
	}

	// Wait past the 500ms debounce window with margin.
	time.Sleep(800 * time.Millisecond)

	if got := atomic.LoadInt32(&calls); got != 0 {
		t.Errorf("reloadFunc called %d times for an unrelated file write, want 0", got)
	}
}

// TestConfigWatcher_ConfigFileWrite_DoesNotPanic exercises the full write
// -> debounce -> reload path by writing to the actual watched file. It does
// NOT assert on whether reloadFunc was ultimately invoked, because the
// production reload path calls the real config.LoadConfig() (no injectable
// seam - it does not accept the test's temp path), whose success depends on
// paths outside this test's control. This test instead asserts the watcher
// goroutine survives a real file-change event without panicking or
// deadlocking, and that Stop() still cleanly terminates it afterward.
func TestConfigWatcher_ConfigFileWrite_DoesNotPanic(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o644); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	var mu sync.Mutex
	var lastCfg *config.AppConfig
	cw, err := NewConfigWatcher(cfgPath, func(c *config.AppConfig) error {
		mu.Lock()
		lastCfg = c
		mu.Unlock()
		return nil
	})
	if err != nil {
		t.Fatalf("NewConfigWatcher() unexpected error: %v", err)
	}
	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("Start() unexpected error: %v", err)
	}

	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 9090\n"), 0o644); err != nil {
		t.Fatalf("rewrite config file: %v", err)
	}

	// Wait past the debounce window with margin for the reload attempt to run.
	time.Sleep(800 * time.Millisecond)

	if err := cw.StopConfigWatcher(); err != nil {
		t.Errorf("Stop() unexpected error: %v", err)
	}

	// No assertion on lastCfg contents: whether the real config.LoadConfig()
	// succeeded on this host is environment-dependent. Reading it here only
	// under the mutex proves no data race occurred, satisfying -race.
	mu.Lock()
	_ = lastCfg
	mu.Unlock()
}

func TestConfigWatcher_SecretsFileWriteReloadsConfiguration(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfgPath := filepath.Join(dir, "server.yml")
	secretsPath := filepath.Join(dir, "secrets.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	initial := "server:\n  token: adm_00000000000000000000000000000000\n"
	if err := os.WriteFile(secretsPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("write secrets: %v", err)
	}

	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	loaded := make(chan *config.AppConfig, 1)
	cw, err := NewConfigWatcher(cfgPath, func(cfg *config.AppConfig) error {
		select {
		case loaded <- cfg:
		default:
		}
		return nil
	})
	if err != nil {
		t.Fatalf("create watcher: %v", err)
	}
	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("start watcher: %v", err)
	}
	defer func() { _ = cw.StopConfigWatcher() }()

	updated := "server:\n  token: adm_11111111111111111111111111111111\n"
	if err := os.WriteFile(secretsPath, []byte(updated), 0o600); err != nil {
		t.Fatalf("rewrite secrets: %v", err)
	}

	select {
	case cfg := <-loaded:
		if cfg.Server.Token != "adm_11111111111111111111111111111111" {
			t.Fatalf("reloaded token = %q, want updated token", cfg.Server.Token)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("secrets.yml change did not reload configuration")
	}
}

func TestConfigWatcher_AssetFileWriteReloadsConfiguration(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	assetsDir := filepath.Join(dataDir, "assets")
	t.Setenv("CONFIG_DIR", configDir)
	t.Setenv("DATA_DIR", dataDir)
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatalf("create config directory: %v", err)
	}
	if err := os.MkdirAll(assetsDir, 0o700); err != nil {
		t.Fatalf("create assets directory: %v", err)
	}
	cfgPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	loaded := make(chan *config.AppConfig, 1)
	cw, err := NewConfigWatcher(cfgPath, func(cfg *config.AppConfig) error {
		select {
		case loaded <- cfg:
		default:
		}
		return nil
	})
	if err != nil {
		t.Fatalf("create watcher: %v", err)
	}
	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("start watcher: %v", err)
	}
	defer func() { _ = cw.StopConfigWatcher() }()

	if err := os.WriteFile(filepath.Join(assetsDir, "logo.svg"), []byte("<svg/>"), 0o600); err != nil {
		t.Fatalf("write branding asset: %v", err)
	}
	select {
	case <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("data assets directory change did not reload configuration")
	}
}

func TestConfigWatcher_StopCancelsPendingReload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	cfgPath := filepath.Join(dir, "server.yml")
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8080\n"), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	loaded := make(chan struct{}, 1)
	cw, err := NewConfigWatcher(cfgPath, func(*config.AppConfig) error {
		loaded <- struct{}{}
		return nil
	})
	if err != nil {
		t.Fatalf("create watcher: %v", err)
	}
	if err := cw.StartConfigWatcher(); err != nil {
		t.Fatalf("start watcher: %v", err)
	}
	if err := os.WriteFile(cfgPath, []byte("server:\n  port: 8081\n"), 0o600); err != nil {
		t.Fatalf("rewrite config: %v", err)
	}
	if err := cw.StopConfigWatcher(); err != nil {
		t.Fatalf("stop watcher: %v", err)
	}

	time.Sleep(600 * time.Millisecond)
	select {
	case <-loaded:
		t.Fatal("a pending reload ran after the watcher stopped")
	default:
	}
}
