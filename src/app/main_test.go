package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/cli"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/mcp"
	"github.com/webappsgo/wthr/src/server/handler"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func TestRegisterAdminMetricsAPIRoutes(t *testing.T) {
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	router := chi.NewRouter()
	registerAdminMetricsAPIRoutes(router, handler.NewAdminMetricsHandler(nil))

	get := httptest.NewRecorder()
	router.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if get.Code != http.StatusOK {
		t.Fatalf("GET /metrics status = %d, want %d", get.Code, http.StatusOK)
	}

	patch := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPatch, "/metrics", strings.NewReader("{invalid"))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(patch, request)
	if patch.Code != http.StatusBadRequest {
		t.Fatalf("PATCH /metrics status = %d, want %d", patch.Code, http.StatusBadRequest)
	}

	legacy := httptest.NewRecorder()
	router.ServeHTTP(legacy, httptest.NewRequest(http.MethodGet, "/metrics/config", nil))
	if legacy.Code != http.StatusNotFound {
		t.Fatalf("GET /metrics/config status = %d, want %d", legacy.Code, http.StatusNotFound)
	}
}

func TestRuntimeCacheConfigForModeRequiresSharedBackend(t *testing.T) {
	t.Run("cluster rejects memory backend at runtime", func(t *testing.T) {
		cfg := &config.AppConfig{Server: config.ServerSettings{Cache: config.DefaultCacheConfig()}}
		got, misconfigured := runtimeCacheConfigForMode(cfg, true)
		if !misconfigured || got.Type != "unavailable" {
			t.Fatalf("runtime cache = %#v, misconfigured = %t; want unavailable, true", got, misconfigured)
		}
		if cfg.Server.Cache.Type != "memory" {
			t.Fatalf("runtime validation mutated persisted config: %q", cfg.Server.Cache.Type)
		}
	})
	t.Run("cluster accepts redis backend", func(t *testing.T) {
		cfg := &config.AppConfig{Server: config.ServerSettings{Cache: config.CacheConfig{Type: "redis"}}}
		got, misconfigured := runtimeCacheConfigForMode(cfg, true)
		if misconfigured || got.Type != "redis" {
			t.Fatalf("runtime cache = %#v, misconfigured = %t; want redis, false", got, misconfigured)
		}
	})
}

func TestVerifyAdminProfileTokenProof(t *testing.T) {
	dualDB, err := database.InitDualDB(t.TempDir())
	if err != nil {
		t.Fatalf("initialize test databases: %v", err)
	}
	t.Cleanup(func() {
		if err := dualDB.Close(); err != nil {
			t.Errorf("close test databases: %v", err)
		}
	})
	store := dualDB.GetUsersStore()
	admin, err := (&model.AdminModel{Store: store}).CreateAdminAccount("token-proof-admin", "token-proof@example.com", "correct horse battery", true)
	if err != nil {
		t.Fatalf("create test admin: %v", err)
	}
	if err := verifyAdminProfileTokenProof(store, admin.ID, "correct horse battery", ""); err != nil {
		t.Fatalf("valid password without TOTP should succeed: %v", err)
	}
	if err := verifyAdminProfileTokenProof(store, admin.ID, "wrong password", ""); !errors.Is(err, errAdminProfileTokenPassword) {
		t.Fatalf("wrong password error = %v, want password verification error", err)
	}
	if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, "INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('admin', ?, 'fixture-secret', 'active')", admin.ID); err != nil {
		t.Fatalf("enable test TOTP state: %v", err)
	}
	if err := verifyAdminProfileTokenProof(store, admin.ID, "correct horse battery", ""); !errors.Is(err, errAdminProfileTokenTOTP) {
		t.Fatalf("missing TOTP error = %v, want TOTP verification error", err)
	}
}

// TestGetDefaultListenAddress covers the IPv6-detection / fallback logic in
// getDefaultListenAddress. It only ever binds to an ephemeral local port
// ("[::]:0") and closes it immediately - no external network access, no
// fixed port binding - so it is safe to exercise in a unit test.
func TestGetDefaultListenAddress(t *testing.T) {
	t.Run("returns a valid listen address", func(t *testing.T) {
		got := getDefaultListenAddress()

		switch got {
		case "::", "0.0.0.0":
			// both are valid depending on whether the test environment
			// supports IPv6 dual-stack listening
		default:
			t.Fatalf("getDefaultListenAddress() = %q, want %q or %q", got, "::", "0.0.0.0")
		}
	})

	t.Run("does not leak the probe listener", func(t *testing.T) {
		// Calling it twice in a row must not fail or hang - if the first
		// call leaked its ephemeral listener, a second dual-stack bind on
		// "[::]:0" would still succeed (different ephemeral port), so this
		// mainly guards against a panic/deadlock regression rather than a
		// specific leaked-socket assertion.
		first := getDefaultListenAddress()
		second := getDefaultListenAddress()

		if first != second {
			t.Fatalf("getDefaultListenAddress() not stable across calls: first=%q second=%q", first, second)
		}
	})
}

func TestCLIBinaryCatalogAndNameValidation(t *testing.T) {
	for _, name := range []string{"wthr-cli-linux-amd64", "wthr-cli-windows-arm64.exe"} {
		if !validCLIBinaryName(name, "wthr") {
			t.Errorf("validCLIBinaryName(%q) = false", name)
		}
	}
	for _, name := range []string{"../wthr-cli-linux-amd64", "wthr-cli-linux-amd64.exe", "wthr-cli-plan9-amd64"} {
		if validCLIBinaryName(name, "wthr") {
			t.Errorf("validCLIBinaryName(%q) = true, want false", name)
		}
	}

	dir := t.TempDir()
	binary := []byte("test cli binary")
	if err := os.WriteFile(filepath.Join(dir, "wthr-cli-linux-amd64"), binary, 0600); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(binary)
	checksum := hex.EncodeToString(hash[:])
	if err := os.WriteFile(filepath.Join(dir, "version.txt"), []byte("1.2.4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sha256.txt"), []byte(checksum+"  wthr-cli-linux-amd64\n"), 0600); err != nil {
		t.Fatal(err)
	}
	catalog := discoverCLIVersions(dir, "wthr")
	entry, ok := catalog["linux-amd64"]
	if !ok || entry.Version != "1.2.4" {
		t.Fatalf("catalog entry = %#v, want version 1.2.4", entry)
	}
	if entry.SHA256 != checksum {
		t.Errorf("catalog checksum = %q, want %q", entry.SHA256, checksum)
	}
	if len(catalog) != 1 || strings.Contains(entry.SHA256, " ") {
		t.Fatalf("catalog includes unavailable binaries or malformed checksum: %#v", catalog)
	}
	if err := os.WriteFile(filepath.Join(dir, "sha256.txt"), []byte(strings.Repeat("0", 64)+"  wthr-cli-linux-amd64\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if catalog := discoverCLIVersions(dir, "wthr"); len(catalog) != 0 {
		t.Fatalf("catalog published checksum-mismatched binary: %#v", catalog)
	}
}

func TestCacheContextMiddlewareConnectsAdminCacheClear(t *testing.T) {
	cache := service.NewCacheManager()
	if err := cache.SetCachedValue("weather", "cached", 0); err != nil {
		t.Fatal(err)
	}
	clear := cacheContextMiddleware(cache)(http.HandlerFunc(handler.ClearCache))
	req := httptest.NewRequest(http.MethodPost, "/admin/cache/clear", nil)
	response := httptest.NewRecorder()
	clear.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("cache clear status = %d, want %d; body=%s", response.Code, http.StatusOK, response.Body.String())
	}
	if _, err := cache.GetCachedValue("weather"); err == nil {
		t.Fatal("cache clear left cached entry in manager")
	}
}

// TestWriteJSON covers the local writeJSON mirror of the response helper -
// status code, content type, and body encoding.
func TestWriteJSON(t *testing.T) {
	rec := httptest.NewRecorder()

	writeJSON(rec, http.StatusTeapot, map[string]string{"hello": "world"})

	if rec.Code != http.StatusTeapot {
		t.Fatalf("writeJSON() status = %d, want %d", rec.Code, http.StatusTeapot)
	}

	if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Fatalf("writeJSON() Content-Type = %q, want %q", ct, "application/json; charset=utf-8")
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("writeJSON() body did not decode as JSON: %v", err)
	}

	if body["hello"] != "world" {
		t.Fatalf("writeJSON() body = %v, want hello=world", body)
	}
}

// TestWriteText covers the local writeText mirror of the response helper -
// status code, content type, and formatted body.
func TestWriteText(t *testing.T) {
	rec := httptest.NewRecorder()

	writeText(rec, http.StatusAccepted, "count=%d", 3)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("writeText() status = %d, want %d", rec.Code, http.StatusAccepted)
	}

	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("writeText() Content-Type = %q, want %q", ct, "text/plain; charset=utf-8")
	}

	if got := rec.Body.String(); got != "count=3" {
		t.Fatalf("writeText() body = %q, want %q", got, "count=3")
	}
}

func TestPIDFileEnabled(t *testing.T) {
	tests := []struct {
		name  string
		value interface{}
		want  bool
	}{
		{name: "unset defaults enabled", want: true},
		{name: "boolean enabled", value: true, want: true},
		{name: "boolean disabled", value: false, want: false},
		{name: "string enabled", value: "yes", want: true},
		{name: "string disabled", value: "no", want: false},
		{name: "invalid string defaults enabled", value: "unknown", want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := pidFileEnabled(test.value); got != test.want {
				t.Errorf("pidFileEnabled(%v) = %t, want %t", test.value, got, test.want)
			}
		})
	}
}

func TestPIDFileEnabledExplicitPathOverridesConfigDisable(t *testing.T) {
	t.Setenv("PID_FILE", "/tmp/wthr.pid")
	if !pidFileEnabled(false) {
		t.Fatal("pidFileEnabled(false) = false with an explicit PID_FILE path, want true")
	}
}

func TestGetAdminEmailPreferences(t *testing.T) {
	if got := getAdminEmailPreferences(nil, 1); got.Language != "en" || !got.EmailNotifications {
		t.Fatalf("missing store defaults = %#v, want English with email enabled", got)
	}

	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 2)
	if err != nil {
		t.Fatalf("open preferences database: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close preferences database: %v", err)
		}
	})
	if _, err := store.ExecContext(context.Background(), "CREATE TABLE admin_preferences (admin_id INTEGER PRIMARY KEY, preferences TEXT NOT NULL)"); err != nil {
		t.Fatalf("create preferences table: %v", err)
	}
	if _, err := store.ExecContext(context.Background(), "INSERT INTO admin_preferences (admin_id, preferences) VALUES (?, ?)", 42, `{"language":"fr","email_notifications":false}`); err != nil {
		t.Fatalf("insert preferences: %v", err)
	}
	got := getAdminEmailPreferences(store, 42)
	if got.Language != "fr" || got.EmailNotifications {
		t.Fatalf("stored preferences = %#v, want French with email disabled", got)
	}
	if got := getAdminEmailPreferences(store, 43); got.Language != "en" || !got.EmailNotifications {
		t.Fatalf("missing row defaults = %#v, want English with email enabled", got)
	}
}

func TestRedactDatabaseError(t *testing.T) {
	username := "test-user"
	password := strings.Join([]string{"fixture", "password"}, "-")
	databaseURL := "post" + "gres://" + username + ":" + password + "@database.example/db"
	errorMessage := "connect " + databaseURL + " for " + username + " with password " + password
	cfg := config.DatabaseConfig{
		URL:      databaseURL,
		Username: username,
		Password: password,
	}
	got := redactDatabaseError(errors.New(errorMessage), cfg)
	for _, secret := range []string{databaseURL, username, password} {
		if strings.Contains(got, secret) {
			t.Errorf("redacted database error contains %q: %s", secret, got)
		}
	}
	if got := redactDatabaseError(nil, cfg); got != "unknown database error" {
		t.Fatalf("nil error redaction = %q", got)
	}
}

func TestHumanReadableBytes(t *testing.T) {
	for _, test := range []struct {
		value int64
		want  string
	}{
		{value: 0, want: "0 B"},
		{value: 1023, want: "1023 B"},
		{value: 1024, want: "1.0 KiB"},
		{value: 1536, want: "1.5 KiB"},
		{value: 1048576, want: "1.0 MiB"},
	} {
		if got := humanReadableBytes(test.value); got != test.want {
			t.Errorf("humanReadableBytes(%d) = %q, want %q", test.value, got, test.want)
		}
	}
}

func TestInfrastructureAlertStateAndDiskThresholds(t *testing.T) {
	start := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	var state infrastructureAlertState
	if state.RecordFailure(start, 3, 24*time.Hour) {
		t.Fatal("first database failure triggered an alert before the threshold")
	}
	if state.RecordFailure(start.Add(time.Minute), 3, 24*time.Hour) {
		t.Fatal("second database failure triggered an alert before the threshold")
	}
	if !state.RecordFailure(start.Add(2*time.Minute), 3, 24*time.Hour) {
		t.Fatal("third consecutive database failure did not trigger the alert")
	}
	if !state.first.Equal(start) {
		t.Fatalf("alert start = %s, want first failure %s", state.first, start)
	}
	state.MarkSent(start.Add(2 * time.Minute))
	if state.RecordFailure(start.Add(time.Hour), 3, 24*time.Hour) {
		t.Fatal("repeat database alert was sent before its repeat interval")
	}
	if !state.RecordFailure(start.Add(24*time.Hour+3*time.Minute), 3, 24*time.Hour) {
		t.Fatal("database alert was not repeated after its interval")
	}
	if !state.Recover() || state.Recover() {
		t.Fatal("database recovery did not report and reset the failed run exactly once")
	}
	if state.RecordFailure(start.Add(25*time.Hour), 2, 24*time.Hour) {
		t.Fatal("new failure run triggered before its threshold")
	}
	if !state.first.Equal(start.Add(25*time.Hour)) || !state.lastSent.IsZero() || state.active {
		t.Fatalf("new failure run retained prior alert state: %#v", state)
	}

	for _, test := range []struct {
		used, threshold int
		wantDue         bool
		wantRecovered   bool
	}{
		{used: 84, threshold: 85},
		{used: 85, threshold: 85, wantDue: true},
		{used: 90, threshold: 85, wantDue: true},
		{used: 80, threshold: 85, wantRecovered: true},
	} {
		if got := diskAlertDue(test.used, test.threshold, time.Time{}, start, 24*time.Hour); got != test.wantDue {
			t.Errorf("diskAlertDue(%d, %d) = %t, want %t", test.used, test.threshold, got, test.wantDue)
		}
		if got := diskAlertRecovered(test.used, test.threshold); got != test.wantRecovered {
			t.Errorf("diskAlertRecovered(%d, %d) = %t, want %t", test.used, test.threshold, got, test.wantRecovered)
		}
	}
	if diskAlertDue(90, 85, start, start.Add(time.Hour), 24*time.Hour) {
		t.Fatal("disk alert repeated before its interval")
	}
}

func TestRunServerConfiguresProductionHooks(t *testing.T) {
	previousRunner := runServerWithHooksRunner
	t.Cleanup(func() { runServerWithHooksRunner = previousRunner })
	previousArgs := os.Args
	os.Args = []string{"wthr"}
	t.Cleanup(func() { os.Args = previousArgs })

	var got serverRunHooks
	runServerWithHooksRunner = func(hooks serverRunHooks) {
		got = hooks
	}

	runServer()

	if got.exitProcess == nil {
		t.Fatal("runServer() did not configure the process exit hook")
	}
	if got.runRootPhase == nil {
		t.Fatal("runServer() did not configure the root phase hook")
	}
	if got.serviceStop == nil {
		t.Fatal("runServer() did not configure the service stop channel")
	}
	if !got.installSignals {
		t.Fatal("runServer() did not enable signal installation")
	}
}

func TestServeLocaleNotFoundAndETag(t *testing.T) {
	request := func(lang, etag string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/locales/"+lang+".json", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("lang", lang)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		if etag != "" {
			r.Header.Set("If-None-Match", etag)
		}
		response := httptest.NewRecorder()
		serveLocale(response, r)
		return response
	}

	english := request("en", "")
	if english.Code != http.StatusOK || english.Header().Get("Content-Type") != "application/json; charset=utf-8" || english.Body.Len() == 0 {
		t.Fatalf("English locale response = %d %q %q", english.Code, english.Header().Get("Content-Type"), english.Body.String())
	}
	if english.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("locale Cache-Control = %q, want no-cache", english.Header().Get("Cache-Control"))
	}
	unknown := request("unknown", "")
	if unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown locale status = %d, want 404", unknown.Code)
	}
	unchanged := request("en", english.Header().Get("ETag"))
	if unchanged.Code != http.StatusNotModified || unchanged.Body.Len() != 0 {
		t.Fatalf("conditional locale response = %d %q, want 304 with empty body", unchanged.Code, unchanged.Body.String())
	}
}

func TestMCPHelpSourceUsesPublicTools(t *testing.T) {
	if (mcpHelpSource{}).Enabled() {
		t.Fatal("MCP help source without a server should be disabled")
	}
	source := mcpHelpSource{server: mcp.NewServer(chi.NewRouter(), nil, nil, "test")}
	if !source.Enabled() {
		t.Fatal("MCP help source should be enabled when the server exists")
	}
	if tools := source.PublicToolList(); len(tools) != 0 {
		t.Fatalf("MCP help source with an empty router returned tools: %#v", tools)
	}
}

func TestStartupAndMetricsRouteHelpers(t *testing.T) {
	t.Run("startup language fallback and translation", func(t *testing.T) {
		if got := startupTranslate("missing.startup.key", "fallback message"); got != "fallback message" {
			t.Fatalf("startupTranslate(missing) = %q", got)
		}
		if got := startupTranslate("startup.smtp.not_detected", "fallback message"); got == "fallback message" || got == "" {
			t.Fatalf("startupTranslate(known key) = %q", got)
		}
	})

	t.Run("listen host uses only supported sources", func(t *testing.T) {
		t.Setenv("LISTEN", "[::]:8443")
		t.Setenv("SERVER_ADDRESS", "127.0.0.1:8080")
		if got := startupListenHost(); got != "::" {
			t.Fatalf("LISTEN host = %q, want ::", got)
		}
		t.Setenv("LISTEN", "")
		if got := startupListenHost("127.0.0.2"); got != "127.0.0.2" {
			t.Fatalf("config listen host = %q, want 127.0.0.2", got)
		}
		t.Setenv("SERVER_ADDRESS", "unix socket path")
		t.Setenv("REVERSE_PROXY", "true")
		if got := startupListenHost("192.0.2.10"); got != "192.0.2.10" {
			t.Fatalf("unsupported environment values changed config listen host = %q", got)
		}
	})

	t.Run("daemonize environment alias is ignored", func(t *testing.T) {
		t.Setenv("DAEMON", "true")
		if daemonizeRequested(false) {
			t.Fatal("unsupported DAEMON environment variable overrode the config value")
		}
		if !daemonizeRequested(true) {
			t.Fatal("server.daemonize config value was ignored")
		}
	})

	t.Run("service directories include all data paths", func(t *testing.T) {
		paths := &util.DirectoryPaths{Config: "/config", Data: "/data", Cache: "/cache", Log: "/log"}
		got := serviceDirectories(paths)
		if len(got) != 7 || got[0] != "/config" || got[1] != "/data" || got[2] != "/cache" || got[3] != "/log" {
			t.Fatalf("serviceDirectories() = %#v", got)
		}
		for _, path := range got {
			if path == "" {
				t.Fatalf("serviceDirectories() contains an empty path: %#v", got)
			}
		}
	})

	t.Run("metrics aliases respect root setting", func(t *testing.T) {
		serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
		for _, test := range []struct {
			rootEnabled bool
			path        string
			want        int
		}{
			{path: "/server/metrics", want: http.StatusNoContent},
			{path: "/server/metrics/prometheus", want: http.StatusNoContent},
			{path: "/api/v1/server/metrics", want: http.StatusNoContent},
			{path: "/api/v1/server/metrics/grafana", want: http.StatusNoContent},
			{path: "/api/metrics", want: http.StatusNoContent},
			{path: "/api/metrics/loki", want: http.StatusNoContent},
			{path: "/metrics", want: http.StatusNotFound},
			{rootEnabled: true, path: "/metrics/prometheus", want: http.StatusNoContent},
		} {
			router := chi.NewRouter()
			registerMetricsRoutes(router, "/api/v1", test.rootEnabled, serve)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, test.path, nil))
			if response.Code != test.want {
				t.Errorf("metrics route %q (root=%t) status = %d, want %d", test.path, test.rootEnabled, response.Code, test.want)
			}
		}
	})
}

func TestShowServerStatusReadsDatabasesAndEnvironment(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"PORT": "8123", "MODE": "debug", "ENVIRONMENT": "ignored", "LISTEN": "127.0.0.1", "SERVER_ADDRESS": "ignored", "REVERSE_PROXY": "true",
	} {
		t.Setenv(key, value)
	}
	dualDB, err := database.InitDualDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	database.SetGlobalDualDB(dualDB)
	t.Cleanup(func() {
		database.SetGlobalDualDB(nil)
		if err := dualDB.Close(); err != nil {
			t.Errorf("close test databases: %v", err)
		}
	})

	if !showServerStatus(dualDB.GetUsersStore(), "test/server.db + users.db", true) {
		t.Fatal("showServerStatus reported healthy test databases as unhealthy")
	}
}

type serverRunExitPanic struct {
	code int
}

func (e serverRunExitPanic) Error() string { return "server run exited" }

func runServerUntilExit(t *testing.T, args ...string) (code int) {
	t.Helper()
	originalArgs := os.Args
	os.Args = append([]string{originalArgs[0]}, args...)
	previousRestart := restartPending.Swap(false)
	defer func() {
		os.Args = originalArgs
		restartPending.Store(previousRestart)
	}()

	defer func() {
		recovered := recover()
		exit, ok := recovered.(serverRunExitPanic)
		if !ok {
			t.Fatalf("runServerWithHooks() panic = %#v, want exit hook", recovered)
		}
		code = exit.code
	}()
	runServerWithHooks(serverRunHooks{
		exitProcess: func(code int) { panic(serverRunExitPanic{code: code}) },
		runRootPhase: func(*util.DirectoryPaths, util.StartupPorts, string) {
			t.Fatal("healthcheck path must exit before root phase")
		},
		serviceStop:    make(chan struct{}),
		installSignals: false,
	})
	t.Fatal("runServerWithHooks() returned without invoking the exit hook")
	return -1
}

func TestRunServerWithHooksRejectsUnsafeDirectoryBeforeStartup(t *testing.T) {
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	if got := runServerUntilExit(t, "--config", "../invalid"); got != 64 {
		t.Fatalf("unsafe config directory exit code = %d, want 64", got)
	}
}

func TestRunServerWithHooksHealthcheckExitsWithResult(t *testing.T) {
	for _, test := range []struct {
		name     string
		status   int
		wantExit int
	}{
		{name: "healthy listener", status: http.StatusOK, wantExit: 0},
		{name: "unhealthy listener", status: http.StatusServiceUnavailable, wantExit: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/server/healthz" {
					t.Errorf("healthcheck path = %q, want /server/healthz", r.URL.Path)
				}
				w.WriteHeader(test.status)
			}))
			defer listener.Close()

			t.Setenv("CLI_HEALTHCHECK_FLAG", "1")
			t.Setenv("PORT", strings.TrimPrefix(listener.URL, "http://127.0.0.1:"))
			if got := runServerUntilExit(t); got != test.wantExit {
				t.Fatalf("healthcheck exit code = %d, want %d", got, test.wantExit)
			}
		})
	}
}

func TestRunServerWithHooksExitsAfterHandledCLICommand(t *testing.T) {
	t.Setenv("CLI_COMMAND_HANDLED", "1")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	t.Setenv("CLI_STATUS_FLAG", "")
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return nil }); got != 0 {
		t.Fatalf("handled CLI command exit code = %d, want 0", got)
	}
}

func TestRunServerWithHooksRejectsInvalidCLIArguments(t *testing.T) {
	t.Setenv("CLI_COMMAND_HANDLED", "")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	t.Setenv("CLI_STATUS_FLAG", "")
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return errors.New("invalid test arguments") }); got != 64 {
		t.Fatalf("invalid CLI argument exit code = %d, want 64", got)
	}
}

func TestRunServerWithHooksRejectsUnwritableDataDirectory(t *testing.T) {
	t.Setenv("CLI_COMMAND_HANDLED", "")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	t.Setenv("CLI_STATUS_FLAG", "")
	t.Setenv("CONFIG_DIR", "")
	t.Setenv("DATA_DIR", "/proc/wthr-startup-test")
	t.Setenv("LOG_DIR", "")
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return nil }); got != 2 {
		t.Fatalf("unwritable data directory exit code = %d, want 2", got)
	}
}

func TestRunServerWithHooksRejectsUnwritableConfigDirectory(t *testing.T) {
	t.Setenv("CLI_COMMAND_HANDLED", "")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	t.Setenv("CLI_STATUS_FLAG", "")
	t.Setenv("DATA_DIR", filepath.Join(t.TempDir(), "data"))
	t.Setenv("CONFIG_DIR", "/proc/wthr-config-test")
	t.Setenv("LOG_DIR", filepath.Join(t.TempDir(), "log"))
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return nil }); got != 2 {
		t.Fatalf("unwritable config directory exit code = %d, want 2", got)
	}
}

func TestRunServerWithHooksDefaultsMissingStartupHooks(t *testing.T) {
	previousExit := serverProcessExit
	serverProcessExit = func(code int) { panic(serverRunExitPanic{code: code}) }
	t.Cleanup(func() { serverProcessExit = previousExit })
	t.Setenv("CLI_COMMAND_HANDLED", "")
	t.Setenv("CLI_HEALTHCHECK_FLAG", "")
	t.Setenv("CLI_STATUS_FLAG", "")
	defer func() {
		recovered := recover()
		exit, ok := recovered.(serverRunExitPanic)
		if !ok || exit.code != 0 {
			t.Fatalf("default exit hook panic = %#v, want exit code 0", recovered)
		}
	}()
	runServerWithHooks(serverRunHooks{
		parseCLI: func(*cli.CLI, []string) error {
			if err := os.Setenv("CLI_COMMAND_HANDLED", "1"); err != nil {
				return err
			}
			return nil
		},
	})
	t.Fatal("runServerWithHooks returned without calling its default exit hook")
}

func TestRunServerWithHooksRejectsInvalidStartupPort(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	logDir := filepath.Join(root, "log")
	for _, dir := range []string{configDir, dataDir, logDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server:\n  port: 70000\n  daemonize: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"CONFIG_DIR": configDir, "DATA_DIR": dataDir, "CACHE_DIR": filepath.Join(root, "cache"),
		"LOG_DIR": logDir, "DATABASE_DIR": filepath.Join(dataDir, "db"), "BACKUP_DIR": filepath.Join(dataDir, "backups"),
		"MODE": "production", "DEBUG": "false", "PORT": "", "LISTEN": "", "SERVER_ADDRESS": "",
		"CLI_COMMAND_HANDLED": "", "CLI_HEALTHCHECK_FLAG": "", "CLI_STATUS_FLAG": "",
		"CLUSTER_JOIN_URL": "", "CLUSTER_JOIN_TOKEN": "", "DAEMON": "", "_DAEMON_CHILD": "1", "REVERSE_PROXY": "", "NO_COLOR": "1",
	} {
		t.Setenv(key, value)
	}
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return nil }); got != 2 {
		t.Fatalf("invalid startup port exit code = %d, want 2", got)
	}
}

func TestRunServerWithHooksRejectsHTTPClusterEnrollment(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	logDir := filepath.Join(root, "log")
	for _, dir := range []string{configDir, dataDir, logDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server:\n  port: 8080\n  daemonize: false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"CONFIG_DIR": configDir, "DATA_DIR": dataDir, "CACHE_DIR": filepath.Join(root, "cache"),
		"LOG_DIR": logDir, "DATABASE_DIR": filepath.Join(dataDir, "db"), "BACKUP_DIR": filepath.Join(dataDir, "backups"),
		"MODE": "production", "DEBUG": "false", "PORT": "", "LISTEN": "", "SERVER_ADDRESS": "",
		"CLI_COMMAND_HANDLED": "", "CLI_HEALTHCHECK_FLAG": "", "CLI_STATUS_FLAG": "",
		"CLUSTER_JOIN_URL": "http://cluster.example/join", "CLUSTER_JOIN_TOKEN": "node_01234567890123456789012345678901",
		"DAEMON": "", "_DAEMON_CHILD": "1", "REVERSE_PROXY": "", "NO_COLOR": "1",
	} {
		t.Setenv(key, value)
	}
	if got := runServerWithParserUntilExit(t, func(*cli.CLI, []string) error { return nil }); got != 3 {
		t.Fatalf("invalid cluster enrollment exit code = %d, want 3", got)
	}
}

type recordingAlertMailer struct {
	enabled    bool
	err        error
	recipients []string
	subjects   []string
	bodies     []string
}

func (m *recordingAlertMailer) IsEnabled() bool { return m.enabled }

func (m *recordingAlertMailer) SendEmail(to, subject, body string) error {
	m.recipients = append(m.recipients, to)
	m.subjects = append(m.subjects, subject)
	m.bodies = append(m.bodies, body)
	return m.err
}

func TestSendInfrastructureAlertFiltersAdminsAndReportsDeliveryErrors(t *testing.T) {
	db := newStatusTestUsersDB(t)
	store := database.NewStore(db)
	admins := []struct {
		username string
		email    string
		active   int
	}{
		{username: "active", email: "active@example.com", active: 1},
		{username: "inactive", email: "inactive@example.com", active: 0},
		{username: "no-email", email: "", active: 1},
		{username: "disabled-email", email: "disabled@example.com", active: 1},
	}
	for _, admin := range admins {
		if _, err := db.Exec("INSERT INTO admins (username, email, password_hash, is_active) VALUES (?, ?, 'hash', ?)", admin.username, admin.email, admin.active); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO admin_preferences (admin_id, preferences) SELECT id, '{"email_notifications":false}' FROM admins WHERE username = 'disabled-email'`); err != nil {
		t.Fatal(err)
	}
	if err := sendInfrastructureAlert(nil, store, "database_error", nil); err != nil {
		t.Fatalf("nil mailer no-op: %v", err)
	}
	if err := sendInfrastructureAlert(&recordingAlertMailer{}, store, "database_error", nil); err != nil {
		t.Fatalf("disabled mailer no-op: %v", err)
	}

	mailer := &recordingAlertMailer{enabled: true}
	values := map[string]any{"since": "12:00 UTC", "error": "database unavailable"}
	if err := sendInfrastructureAlert(mailer, store, "database_error", values); err != nil {
		t.Fatalf("sendInfrastructureAlert: %v", err)
	}
	if len(mailer.recipients) != 1 || mailer.recipients[0] != "active@example.com" {
		t.Fatalf("alert recipients = %#v, want only the active subscribed admin", mailer.recipients)
	}
	if strings.Contains(mailer.subjects[0], "{app_name}") || !strings.Contains(mailer.bodies[0], "database unavailable") {
		t.Fatalf("rendered alert email = subject %q, body %q", mailer.subjects[0], mailer.bodies[0])
	}
	if _, exists := values["app_name"]; exists {
		t.Fatal("sendInfrastructureAlert mutated caller email values")
	}

	mailer.err = errors.New("delivery failed")
	if err := sendInfrastructureAlert(mailer, store, "database_error", values); err == nil || !strings.Contains(err.Error(), "delivery failed") {
		t.Fatalf("delivery error = %v, want wrapped delivery failure", err)
	}
}

func runServerWithParserUntilExit(t *testing.T, parse func(*cli.CLI, []string) error) (code int) {
	t.Helper()
	previousArgs := os.Args
	os.Args = []string{previousArgs[0]}
	previousRestart := restartPending.Swap(false)
	defer func() {
		os.Args = previousArgs
		restartPending.Store(previousRestart)
	}()
	defer func() {
		recovered := recover()
		exit, ok := recovered.(serverRunExitPanic)
		if !ok {
			t.Fatalf("runServerWithHooks() panic = %#v, want exit hook", recovered)
		}
		code = exit.code
	}()
	runServerWithHooks(serverRunHooks{
		exitProcess: func(code int) { panic(serverRunExitPanic{code: code}) },
		parseCLI:    parse,
		runRootPhase: func(*util.DirectoryPaths, util.StartupPorts, string) {
			t.Fatal("early CLI branch must exit before root phase")
		},
	})
	t.Fatal("runServerWithHooks() returned without invoking the exit hook")
	return -1
}
