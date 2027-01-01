package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/mode"
	"github.com/webappsgo/wthr/src/server/lifecycle"
	"github.com/webappsgo/wthr/src/util"
)

func TestRunServerWithHooksStartsAndShutsDown(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	port := listener.Addr().(*net.TCPAddr).Port

	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	cacheDir := filepath.Join(root, "cache")
	logDir := filepath.Join(root, "log")
	databaseDir := filepath.Join(dataDir, "db")
	backupDir := filepath.Join(dataDir, "backups")
	for _, dir := range []string{configDir, filepath.Join(dataDir, "db"), cacheDir, logDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	currentVersion := requiredSpecVersion(time.Now())
	settings := fmt.Sprintf("server:\n  address: 127.0.0.1\n  port: %d\n  spec_version: %s\n  daemonize: false\n  pidfile: false\n  ssl:\n    enabled: false\n  tor:\n    enabled: false\n  i2p:\n    enabled: false\ndb:\n  driver: sqlite\n  cache:\n    type: memory\n", port, currentVersion)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}
	serverStore, err := database.OpenSQLite(filepath.Join(databaseDir, "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := serverStore.DB().Exec(`CREATE TABLE server_state (id TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)`); err != nil {
		_ = serverStore.Close()
		t.Fatal(err)
	}
	if _, err := serverStore.DB().Exec(`INSERT INTO server_state (id, value, updated_at) VALUES ('server.spec_version', ?, 0)`, currentVersion); err != nil {
		_ = serverStore.Close()
		t.Fatal(err)
	}
	if err := serverStore.Close(); err != nil {
		t.Fatal(err)
	}
	configAreaDir := filepath.Join(configDir, "server.d")
	if err := os.MkdirAll(configAreaDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configAreaDir, "notifications.yml"), []byte("server:\n  notifications:\n    email:\n      smtp:\n        host: 127.0.0.1\n        port: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	geoIPDir := filepath.Join(dataDir, "security", "geoip")
	if err := os.MkdirAll(geoIPDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dbip-city-ipv4.mmdb", "dbip-city-ipv6.mmdb", "user-country.mmdb", "origin-asn.mmdb"} {
		if err := os.WriteFile(filepath.Join(geoIPDir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stdoutReader, stdoutWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stdout capture pipe: %v", err)
	}
	previousStdout := os.Stdout
	os.Stdout = stdoutWriter
	t.Cleanup(func() {
		os.Stdout = previousStdout
		_ = stdoutReader.Close()
		_ = stdoutWriter.Close()
	})

	for key, value := range map[string]string{
		"CONFIG_DIR": configDir, "DATA_DIR": dataDir, "CACHE_DIR": cacheDir,
		"LOG_DIR": logDir, "DATABASE_DIR": databaseDir, "BACKUP_DIR": backupDir,
		"MODE": "production", "DEBUG": "false", "PORT": "", "LISTEN": "",
		"SERVER_ADDRESS": "", "CLI_COMMAND_HANDLED": "", "CLI_HEALTHCHECK_FLAG": "",
		"CLI_STATUS_FLAG": "",
		"SMTP_HOST":       "", "SMTP_PORT": "", "SMTP_USERNAME": "", "SMTP_PASSWORD": "",
		"SMTP_FROM_EMAIL": "", "SMTP_FROM_NAME": "", "SMTP_TLS": "",
		"DAEMON": "", "_DAEMON_CHILD": "", "REVERSE_PROXY": "", "NO_COLOR": "1",
	} {
		t.Setenv(key, value)
	}
	originalArgs := os.Args
	os.Args = []string{originalArgs[0]}
	t.Cleanup(func() { os.Args = originalArgs })

	previousConfig := config.GetGlobalConfig()
	previousDB := database.GetGlobalDualDB()
	previousMode := mode.GetCurrentAppMode()
	previousDebug := mode.IsDebugEnabled()
	previousRootPhase := runRootPhase
	runRootPhase = func(*util.DirectoryPaths, util.StartupPorts, string) {}
	previousRestart := restartPending.Swap(false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := make(chan struct{})
	lifecycle.Reset()
	config.SetGlobalConfig(nil)
	database.SetGlobalDualDB(nil)
	config.SetSecretGeneratedAuditHook(nil)
	t.Cleanup(func() {
		restartPending.Store(previousRestart)
		lifecycle.Reset()
		config.SetGlobalConfig(previousConfig)
		database.SetGlobalDualDB(previousDB)
		mode.SetAppMode(previousMode.String())
		mode.SetDebugEnabled(previousDebug)
		runRootPhase = previousRootPhase
		config.SetSecretGeneratedAuditHook(nil)
	})

	cfg, err := config.Load(nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, cfg, listener, ready)
	}()
	select {
	case <-ready:
	case <-time.After(20 * time.Second):
		cancel()
		t.Fatal("server did not become ready")
	}
	client := http.Client{Timeout: 5 * time.Second}
	response, err := client.Get("http://" + listener.Addr().String() + "/server/healthz")
	if err != nil {
		cancel()
		t.Fatalf("health request failed: %v", err)
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		cancel()
		t.Fatalf("health status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	_ = response.Body.Close()
	cancel()
	select {
	case runErr := <-done:
		if runErr != nil {
			t.Fatalf("run() error: %v", runErr)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("server did not stop after context cancellation")
	}
	if err := stdoutWriter.Close(); err != nil {
		t.Fatalf("close stdout capture: %v", err)
	}
	startupOutput, err := io.ReadAll(stdoutReader)
	if err != nil {
		t.Fatalf("read startup output: %v", err)
	}
	output := string(startupOutput)
	bannerAt := strings.Index(output, "started on ")
	listeningAt := strings.Index(output, "Listening on 127.0.0.1:")
	modeAt := strings.Index(output, "Mode: production")
	if bannerAt < 0 || listeningAt <= bannerAt || modeAt <= bannerAt {
		t.Fatalf("startup output order is wrong (banner=%d listening=%d mode=%d):\n%s", bannerAt, listeningAt, modeAt, output)
	}
	if strings.Count(output, "mode: production") != 1 || strings.Count(output, "Mode: production") != 1 {
		t.Fatalf("expected the banner and post-banner mode lines exactly once:\n%s", output)
	}
	if !lifecycle.IsShuttingDown() {
		t.Fatal("graceful stop did not enter the shutdown state")
	}
}

func TestRunServerWiresProductionHooks(t *testing.T) {
	previousRunner := runServerWithHooksRunner
	t.Cleanup(func() { runServerWithHooksRunner = previousRunner })
	previousArgs := os.Args
	os.Args = []string{"wthr"}
	t.Cleanup(func() { os.Args = previousArgs })
	called := false
	var got serverRunHooks
	runServerWithHooksRunner = func(hooks serverRunHooks) {
		called = true
		got = hooks
	}

	runServer()

	if !called {
		t.Fatal("runServer did not invoke the server runner")
	}
	if got.exitProcess == nil || got.runRootPhase == nil || got.serviceStop != serviceStopRequested || !got.installSignals {
		t.Fatalf("runServer hooks = %#v, want production exit, root phase, stop channel, and signal handling", got)
	}
}

func TestRunServerWithHooksRequestsSupervisorRestart(t *testing.T) {
	t.Setenv("INVOCATION_ID", "startup-test")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	previousArgs := os.Args
	os.Args = []string{previousArgs[0], "--shell", "init"}
	t.Cleanup(func() { os.Args = previousArgs })
	previousRestart := restartPending.Swap(true)
	t.Cleanup(func() { restartPending.Store(previousRestart) })

	defer func() {
		recovered := recover()
		exit, ok := recovered.(serverRunExitPanic)
		if !ok {
			t.Fatalf("runServerWithHooks() panic = %#v, want supervisor restart exit", recovered)
		}
		if exit.code != exitRestart {
			t.Fatalf("supervisor restart exit code = %d, want %d", exit.code, exitRestart)
		}
	}()
	runServerWithHooks(serverRunHooks{
		exitProcess: func(code int) { panic(serverRunExitPanic{code: code}) },
	})
	t.Fatal("runServerWithHooks() returned without requesting restart")
}
