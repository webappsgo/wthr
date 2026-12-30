package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

// resetInitStatus restores package-level init state to "nothing initialized"
// before/after each test that touches it, since initStatus is shared
// mutable state across the whole handler package's test run.
func resetInitStatus(t *testing.T) {
	t.Helper()
	SetInitStatus(false, false, false)
	t.Cleanup(func() { SetInitStatus(false, false, false) })
}

// TestSetInitStatus_GetInitStatus_IsInitialized covers the round trip of the
// package-level init-status globals, including the "partially initialized"
// states that must NOT count as ready.
func TestSetInitStatus_GetInitStatus_IsInitialized(t *testing.T) {
	resetInitStatus(t)

	if IsInitialized() {
		t.Fatal("IsInitialized() = true before any SetInitStatus call, want false")
	}

	tests := []struct {
		name                       string
		countries, cities, weather bool
		wantInitialized            bool
	}{
		{"all false", false, false, false, false},
		{"only countries", true, false, false, false},
		{"only countries+cities", true, true, false, false},
		{"all true", true, true, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			SetInitStatus(tt.countries, tt.cities, tt.weather)
			if got := IsInitialized(); got != tt.wantInitialized {
				t.Errorf("IsInitialized() = %v, want %v", got, tt.wantInitialized)
			}
			status := GetInitStatus()
			if status.Countries != tt.countries || status.Cities != tt.cities || status.Weather != tt.weather {
				t.Errorf("GetInitStatus() = %+v, want Countries=%v Cities=%v Weather=%v", status, tt.countries, tt.cities, tt.weather)
			}
		})
	}
}

type fakeTorProvider struct {
	enabled bool
	running bool
	status  string
	onion   string
}

func (f fakeTorProvider) Enabled() bool           { return f.enabled }
func (f fakeTorProvider) IsRunning() bool         { return f.running }
func (f fakeTorProvider) Status() string          { return f.status }
func (f fakeTorProvider) GetOnionAddress() string { return f.onion }

type fakeI2PProvider struct {
	enabled bool
	running bool
	status  string
	address string
}

func (f fakeI2PProvider) Enabled() bool          { return f.enabled }
func (f fakeI2PProvider) IsRunning() bool        { return f.running }
func (f fakeI2PProvider) Status() string         { return f.status }
func (f fakeI2PProvider) Provider() string       { return "i2pd" }
func (f fakeI2PProvider) EepsiteAddress() string { return f.address }

// overlayCase drives one row of the PART 13 overlay-health table.
type overlayCase struct {
	name        string
	enabled     bool
	running     bool
	status      string
	host        string
	wantEnabled bool
	wantRunning bool
	wantStatus  string
	wantHost    string
	wantCheck   string
}

var overlayCases = []overlayCase{
	{"disabled", false, false, "disabled", "", false, false, "disabled", "", ""},
	{"disabled ignores stray hostname", false, false, "disabled", "x.onion", false, false, "disabled", "", ""},
	{"starting", true, false, "starting", "", true, false, "starting", "", "ok"},
	{"healthy", true, true, "healthy", "abc.onion", true, true, "healthy", "abc.onion", "ok"},
	{"unavailable", true, false, "unavailable", "stale.onion", true, false, "unavailable", "", "degraded"},
	{"free text is never passed through", true, false, "error: /var/lib/secret: denied", "", false, false, "disabled", "", ""},
}

// TestOverlayHealth_Tor is the table-driven Tor contract test: all four states
// plus the invariants (disabled has no check, hostname or running flag).
func TestOverlayHealth_Tor(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Tor.Expose = true
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	t.Cleanup(func() { SetTorStatusProvider(nil) })
	for _, tc := range overlayCases {
		t.Run(tc.name, func(t *testing.T) {
			SetTorStatusProvider(fakeTorProvider{enabled: tc.enabled, running: tc.running, status: tc.status, onion: tc.host})
			feature, check := getPublicTorStatus(nil)
			if feature.Enabled != tc.wantEnabled || feature.Running != tc.wantRunning || feature.Status != tc.wantStatus || feature.Hostname != tc.wantHost || check != tc.wantCheck {
				t.Errorf("got %+v check=%q, want enabled=%v running=%v status=%q host=%q check=%q", feature, check, tc.wantEnabled, tc.wantRunning, tc.wantStatus, tc.wantHost, tc.wantCheck)
			}
		})
	}
}

func TestValidPublicClusterURL(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{input: "https://node.example.com", want: "https://node.example.com"},
		{input: "https://node.example.com:443", want: "https://node.example.com:443"},
		{input: "", want: ""},
		{input: "http://node.example.com", want: ""},
		{input: "https://user@node.example.com", want: ""},
		{input: "https://node.example.com/path", want: ""},
		{input: "https://node.example.com:8443", want: ""},
		{input: "https://127.0.0.1", want: ""},
		{input: "https://localhost", want: ""},
		{input: "https://node", want: ""},
		{input: "https://node.local", want: ""},
	} {
		if got := validPublicClusterURL(test.input); got != test.want {
			t.Errorf("validPublicClusterURL(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

// TestOverlayHealth_I2P is the same contract test for the I2P eepsite.
func TestOverlayHealth_I2P(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.I2P.Expose = true
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	t.Cleanup(func() { SetI2PStatusProvider(nil) })
	for _, tc := range overlayCases {
		t.Run(tc.name, func(t *testing.T) {
			SetI2PStatusProvider(fakeI2PProvider{enabled: tc.enabled, running: tc.running, status: tc.status, address: tc.host})
			feature, check := getPublicI2PStatus(nil)
			if feature.Enabled != tc.wantEnabled || feature.Running != tc.wantRunning || feature.Status != tc.wantStatus || feature.Hostname != tc.wantHost || check != tc.wantCheck {
				t.Errorf("got %+v check=%q, want enabled=%v running=%v status=%q host=%q check=%q", feature, check, tc.wantEnabled, tc.wantRunning, tc.wantStatus, tc.wantHost, tc.wantCheck)
			}
		})
	}
}

func TestOverlayHealth_HidesAddressesUnlessExposed(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	SetTorStatusProvider(fakeTorProvider{enabled: true, running: true, status: "healthy", onion: "abc.onion"})
	SetI2PStatusProvider(fakeI2PProvider{enabled: true, running: true, status: "healthy", address: "abc.b32.i2p"})
	t.Cleanup(func() {
		SetTorStatusProvider(nil)
		SetI2PStatusProvider(nil)
	})

	tor, _ := getPublicTorStatus(nil)
	i2p, _ := getPublicI2PStatus(nil)
	if tor.Hostname != "" || i2p.Hostname != "" {
		t.Fatalf("unexposed overlay hostnames = Tor %q, I2P %q; want both empty", tor.Hostname, i2p.Hostname)
	}
}

// TestGetTorStatus_NoProvider verifies an unset provider reports disabled.
func TestGetTorStatus_NoProvider(t *testing.T) {
	SetTorStatusProvider(nil)
	enabled, running, status, addr := GetTorStatus()
	if enabled || running || status != "disabled" || addr != "" {
		t.Errorf("GetTorStatus() = (%v, %v, %q, %q), want disabled", enabled, running, status, addr)
	}
}

// TestGetI2PStatus_NoProvider verifies an unset provider reports disabled.
func TestGetI2PStatus_NoProvider(t *testing.T) {
	SetI2PStatusProvider(nil)
	enabled, running, status, provider, addr := GetI2PStatus()
	if enabled || running || status != "disabled" || provider != "none" || addr != "" {
		t.Errorf("GetI2PStatus() = (%v, %v, %q, %q, %q), want disabled", enabled, running, status, provider, addr)
	}
}

// TestDebugInfo confirms the debug endpoint always returns 200 with the
// expected top-level sections, and does not panic when init state is zero.
func TestDebugInfo(t *testing.T) {
	resetInitStatus(t)
	r := httptest.NewRequest(http.MethodGet, "/debug/info", nil)
	w := httptest.NewRecorder()

	DebugInfo(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"service", "initialization", "runtime", "memory", "timestamp"} {
		if _, ok := body[key]; !ok {
			t.Errorf("body missing key %q; body=%v", key, body)
		}
	}
}

// TestFormatUptime covers the day/hour/minute rollover boundaries, since an
// off-by-one in the modulo math would silently show the wrong uptime on
// every health page for the life of the process.
func TestFormatUptime(t *testing.T) {
	tests := []struct {
		name string
		d    time.Duration
		want string
	}{
		{"zero", 0, "0m"},
		{"minutes only", 45 * time.Minute, "45m"},
		{"exact hour", 1 * time.Hour, "1h 0m"},
		{"hours and minutes", 2*time.Hour + 30*time.Minute, "2h 30m"},
		{"exact day", 24 * time.Hour, "1d 0h 0m"},
		{"days hours minutes", 26*time.Hour + 5*time.Minute, "1d 2h 5m"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := formatUptime(tt.d); got != tt.want {
				t.Errorf("formatUptime(%v) = %q, want %q", tt.d, got, tt.want)
			}
		})
	}
}

// TestCheckmark covers the tiny pure helper used by ServeLoadingPage's
// CLI-friendly output.
func TestCheckmark(t *testing.T) {
	if got := checkmark(true); got != "✓" {
		t.Errorf("checkmark(true) = %q, want checkmark", got)
	}
	if got := checkmark(false); got != "⋯" {
		t.Errorf("checkmark(false) = %q, want ellipsis", got)
	}
}

// TestAPIHealthCheck exercises the full buildPublicHealthResponse pipeline
// against a real in-memory ServerSchema database, covering both the healthy
// and not-initialized (unhealthy/503) branches end to end.
//
// The global dual-DB is wired to mirror production startup and provide the
// separate server and users stores used by the health response.
func TestAPIHealthCheck(t *testing.T) {
	t.Run("healthy when initialized and db reachable", func(t *testing.T) {
		dataDir := t.TempDir()
		t.Setenv("DATA_DIR", dataDir)
		t.Setenv("LOG_DIR", t.TempDir())
		previousDataDir, previousLogDir := globalDataDir, globalLogDir
		SetDirectoryPaths(dataDir, "")
		t.Cleanup(func() { SetDirectoryPaths(previousDataDir, previousLogDir) })
		resetInitStatus(t)
		SetInitStatus(true, true, true)
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, nil)
		db := storeForDB(serverDB)
		RefreshCoreHealthChecks(db)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
		// AI.md requirements API negotiation: explicit Accept: application/json
		// wins over the non-interactive-client (empty UA) default of plain
		// text — a real JSON API client always sends this header.
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()

		APIHealthCheck(storeForDB(db), time.Now())(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v; body=%s", err, w.Body.String())
		}
		// The endpoint's response includes live disk and scheduler state; this
		// assertion covers only the database check under test.
		checks, _ := body["checks"].(map[string]interface{})
		if checks["database"] != "ok" {
			t.Errorf("checks.database = %v, want ok; body=%v", checks["database"], body)
		}
		features, _ := body["features"].(map[string]interface{})
		tor, _ := features["tor"].(map[string]interface{})
		i2p, _ := features["i2p"].(map[string]interface{})
		cache, _ := features["cache"].(map[string]interface{})
		if tor["state"] == nil || i2p["state"] == nil || cache["fallback"] != false {
			t.Errorf("health features lack required lifecycle/cache fields: %#v", features)
		}
	})

	t.Run("unhealthy 503 when not initialized", func(t *testing.T) {
		resetInitStatus(t)
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, nil)
		db := storeForDB(serverDB)
		RefreshCoreHealthChecks(db)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
		// AI.md requirements API negotiation: explicit Accept: application/json
		// wins over the non-interactive-client (empty UA) default of plain
		// text — a real JSON API client always sends this header.
		r.Header.Set("Accept", "application/json")
		w := httptest.NewRecorder()

		APIHealthCheck(storeForDB(db), time.Now())(w, r)

		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503; body=%s", w.Code, w.Body.String())
		}
		var body map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body["status"] != "unhealthy" {
			t.Errorf("status = %v, want unhealthy", body["status"])
		}
	})

	t.Run("does not panic when the underlying db is closed", func(t *testing.T) {
		resetInitStatus(t)
		SetInitStatus(true, true, true)
		serverDB := newTestServerDB(t)
		setGlobalTestDualDB(t, serverDB, nil)
		db := storeForDB(serverDB)
		if err := db.Close(); err != nil {
			t.Fatalf("close test database: %v", err)
		}
		RefreshCoreHealthChecks(db)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
		w := httptest.NewRecorder()

		APIHealthCheck(storeForDB(db), time.Now())(w, r)

		if w.Code != http.StatusServiceUnavailable {
			t.Errorf("status = %d, want 503 when db is closed", w.Code)
		}
	})
}

func TestHealthTextFormatsFollowFrontendAndAPIRules(t *testing.T) {
	response := publicHealthResponse{
		Project:   publicHealthProject{Name: "wthr", Tagline: "Weather, simply", Description: "Weather data"},
		Status:    "healthy",
		Version:   "1.2.3",
		GoVersion: "go1.23",
		Build:     publicHealthBuild{Commit: "abc1234", Date: "2026-01-01T00:00:00Z"},
		Uptime:    "2d 5h 30m",
		Mode:      "production",
		Timestamp: "2026-01-01T00:00:00Z",
		Features: publicHealthFeatures{
			Tor:   publicHealthTor{Enabled: true, Running: true, State: "running", Status: "healthy", Hostname: "abc.onion"},
			I2P:   publicHealthI2P{Enabled: true, Running: true, State: "running", Status: "healthy", Hostname: "abc.b32.i2p", Provider: "i2pd"},
			GeoIP: "active", Cache: &serverroute.PublicHealthCache{Fallback: false},
		},
		Checks: publicHealthChecks{Database: "ok", Cache: "ok", Disk: "ok", Scheduler: "ok"},
	}
	apiText := formatPublicHealthText(response)
	for _, want := range []string{"features.tor: healthy abc.onion state=running", "features.i2p: healthy abc.b32.i2p provider=i2pd state=running", "features.cache.fallback: false"} {
		if !strings.Contains(apiText, want) {
			t.Errorf("API health text lacks %q:\n%s", want, apiText)
		}
	}
	for _, forbidden := range []string{"features.tor.enabled:", "features.tor.hostname:", "features.i2p.provider:"} {
		if strings.Contains(apiText, forbidden) {
			t.Errorf("API health text contains split feature field %q:\n%s", forbidden, apiText)
		}
	}

	request := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	frontendText := formatFrontendHealthText(request, response, 53*time.Hour+30*time.Minute)
	if strings.Contains(frontendText, "2d 5h 30m") || !strings.Contains(frontendText, "2 days 5 hours") || !strings.Contains(frontendText, "abc.b32.i2p") {
		t.Errorf("frontend health text is not human-readable:\n%s", frontendText)
	}
}

func TestNewPublicHealthMaintenanceIncludesRequiredFields(t *testing.T) {
	clearPublicHealthMaintenance()
	SetMaintenanceRecoveryProvider(func() database.RecoveryStatus {
		last := time.Date(2026, 1, 15, 10, 35, 0, 0, time.UTC)
		return database.RecoveryStatus{Attempts: 15, LastAttempt: &last, Exhausted: true}
	})
	t.Cleanup(func() {
		SetMaintenanceRecoveryProvider(nil)
		clearPublicHealthMaintenance()
	})
	response := newPublicHealthMaintenance("database_connection", "Database connection failed")
	if response.Reason != "database_connection" || response.Message != "Database connection failed" {
		t.Fatalf("maintenance = %+v, want reason and public-safe message", response)
	}
	if _, err := time.Parse(time.RFC3339, response.Since); err != nil {
		t.Errorf("since = %q, want RFC3339 UTC timestamp: %v", response.Since, err)
	}
	if response.SelfHealing.Enabled || !response.SelfHealing.Exhausted || response.SelfHealing.Attempts != 15 {
		t.Errorf("self_healing = %+v, want exhausted after 15 attempts", response.SelfHealing)
	}
	if response.SelfHealing.LastAttempt == nil || *response.SelfHealing.LastAttempt != "2026-01-15T10:35:00Z" || response.SelfHealing.NextAttempt != nil {
		t.Errorf("attempt timestamps = (%v, %v), want last attempt and null next attempt", response.SelfHealing.LastAttempt, response.SelfHealing.NextAttempt)
	}
}

func TestCurrentCoreHealthChecksAllowsOneDelayedProbe(t *testing.T) {
	coreHealthMu.Lock()
	previous := coreHealthCache
	coreHealthCache = cachedCoreHealthChecks{
		database:    "ok",
		cache:       "ok",
		disk:        "ok",
		scheduler:   "ok",
		refreshedAt: time.Now().Add(-45 * time.Second),
	}
	coreHealthMu.Unlock()
	t.Cleanup(func() {
		coreHealthMu.Lock()
		coreHealthCache = previous
		coreHealthMu.Unlock()
	})

	checks := currentCoreHealthChecks()
	if checks.database != "ok" || checks.cache != "ok" || checks.disk != "ok" || checks.scheduler != "ok" {
		t.Fatalf("checks = %+v, want last successful probe values after one delayed refresh", checks)
	}
}

func TestBuildPublicHealthResponseUsesCachedCoreChecks(t *testing.T) {
	coreHealthMu.Lock()
	previous := coreHealthCache
	coreHealthCache = cachedCoreHealthChecks{
		database:    "ok",
		cache:       "ok",
		disk:        "ok",
		scheduler:   "ok",
		refreshedAt: time.Now(),
	}
	coreHealthMu.Unlock()
	t.Cleanup(func() {
		coreHealthMu.Lock()
		coreHealthCache = previous
		coreHealthMu.Unlock()
	})

	db := storeForDB(newTestServerDB(t))
	if err := db.Close(); err != nil {
		t.Fatalf("close test database: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
	_, response := buildPublicHealthResponse(db, time.Now(), r)
	if response.Checks.Database != "ok" || response.Checks.Disk != "ok" || response.Checks.Cache != "ok" {
		t.Fatalf("health checks = %+v, want cached ok values despite closed database", response.Checks)
	}
}

func TestPublicHealthIPsFromSnapshot(t *testing.T) {
	checkedAt := time.Date(2026, time.December, 6, 18, 0, 0, 0, time.FixedZone("offset", -5*60*60))
	got := publicHealthIPsFromSnapshot(service.PublicIPSnapshot{
		IPv4:        "203.0.113.4",
		IPv6:        "2001:db8::4",
		LastChecked: checkedAt,
	})
	if got.IPv4 != "203.0.113.4" || got.IPv6 != "2001:db8::4" || got.LastChecked != "2026-12-06T23:00:00Z" {
		t.Fatalf("public health IP snapshot = %+v", got)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal public health IP snapshot: %v", err)
	}
	var payload map[string]string
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode public health IP snapshot: %v", err)
	}
	if payload["ipv4"] != got.IPv4 || payload["ipv6"] != got.IPv6 || payload["last_checked"] != got.LastChecked {
		t.Fatalf("public health IP JSON = %s", body)
	}
}

func TestBuildPublicHealthResponseReportsInvalidOperatorToken(t *testing.T) {
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(config.DefaultAppConfig())
	config.GetGlobalConfig().Server.Token = "malformed-secret-value"
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousChecks := currentCoreHealthChecks()
	coreHealthMu.Lock()
	coreHealthCache = cachedCoreHealthChecks{
		database: "ok", cache: "ok", disk: "ok", scheduler: "ok", refreshedAt: time.Now(),
	}
	coreHealthMu.Unlock()
	t.Cleanup(func() {
		coreHealthMu.Lock()
		coreHealthCache = previousChecks
		coreHealthMu.Unlock()
	})

	previousInit := IsInitialized()
	SetInitStatus(true, true, true)
	t.Cleanup(func() { SetInitStatus(previousInit, previousInit, previousInit) })

	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
	db := storeForDB(newTestServerDB(t))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close health test database: %v", err)
		}
	})
	_, response := buildPublicHealthResponse(db, time.Now(), request)
	if response.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", response.Status)
	}
	if len(response.DegradedReasons) != 1 || response.DegradedReasons[0] != "server_token_invalid" {
		t.Fatalf("degraded reasons = %v, want [server_token_invalid]", response.DegradedReasons)
	}
	if strings.Contains(formatPublicHealthText(response), "malformed-secret-value") {
		t.Fatal("health output exposed the malformed token value")
	}
}

func TestBuildPublicHealthResponseReportsUnreadableSecrets(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "secrets.yml"), []byte("server: [broken\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.ReadSecret("server.token"); err != nil {
		t.Fatal(err)
	}
	previousConfig := config.GetGlobalConfig()
	currentConfig := config.DefaultAppConfig()
	currentConfig.Server.Token = "adm_0123456789abcdef0123456789abcdef"
	config.SetGlobalConfig(currentConfig)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })

	previousChecks := currentCoreHealthChecks()
	coreHealthMu.Lock()
	coreHealthCache = cachedCoreHealthChecks{
		database: "ok", cache: "ok", disk: "ok", scheduler: "ok", refreshedAt: time.Now(),
	}
	coreHealthMu.Unlock()
	t.Cleanup(func() {
		coreHealthMu.Lock()
		coreHealthCache = previousChecks
		coreHealthMu.Unlock()
	})
	previousInit := IsInitialized()
	SetInitStatus(true, true, true)
	t.Cleanup(func() { SetInitStatus(previousInit, previousInit, previousInit) })

	db := storeForDB(newTestServerDB(t))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close health test database: %v", err)
		}
	})
	_, response := buildPublicHealthResponse(db, time.Now(), httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if response.Status != "degraded" {
		t.Fatalf("status = %q, want degraded", response.Status)
	}
	if len(response.DegradedReasons) != 1 || response.DegradedReasons[0] != "secrets_unreadable" {
		t.Fatalf("degraded reasons = %v, want [secrets_unreadable]", response.DegradedReasons)
	}
	if !strings.Contains(formatPublicHealthText(response), "degraded_reasons: secrets_unreadable") {
		t.Fatal("plain-text health omitted secrets_unreadable")
	}
}

func TestBuildPublicHealthResponseReportsLegacyConfigAliasConflict(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	configPath := filepath.Join(configDir, "server.yml")
	if err := os.WriteFile(configPath, []byte("server:\n  rate_limit:\n    read:\n      requests: 10\n  limits:\n    read:\n      requests: 20\n"), 0o600); err != nil {
		t.Fatalf("write conflicting config: %v", err)
	}
	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	previousConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	t.Cleanup(func() {
		if err := os.WriteFile(configPath, []byte("server: {}\n"), 0o600); err != nil {
			t.Errorf("write clean config for health state reset: %v", err)
			return
		}
		if _, err := config.LoadConfig(); err != nil {
			t.Errorf("LoadConfig() clean state reset error = %v", err)
		}
	})
	if !config.LegacyConfigAliasConflict() {
		t.Fatal("LoadConfig() did not retain the conflicting legacy alias health state")
	}

	previousChecks := currentCoreHealthChecks()
	coreHealthMu.Lock()
	coreHealthCache = cachedCoreHealthChecks{
		database: "ok", cache: "ok", disk: "ok", scheduler: "ok", refreshedAt: time.Now(),
	}
	coreHealthMu.Unlock()
	t.Cleanup(func() {
		coreHealthMu.Lock()
		coreHealthCache = previousChecks
		coreHealthMu.Unlock()
	})
	previousInit := IsInitialized()
	SetInitStatus(true, true, true)
	t.Cleanup(func() { SetInitStatus(previousInit, previousInit, previousInit) })

	db := storeForDB(newTestServerDB(t))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close health test database: %v", err)
		}
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/healthz", nil)
	statusCode, response := buildPublicHealthResponse(db, time.Now(), request)
	if statusCode != http.StatusOK || response.Status != "degraded" {
		t.Fatalf("health = (%d, %q), want (200, degraded)", statusCode, response.Status)
	}
	if len(response.DegradedReasons) != 1 || response.DegradedReasons[0] != "config_conflict" {
		t.Fatalf("degraded reasons = %v, want [config_conflict]", response.DegradedReasons)
	}
	for _, check := range response.Checks.Datasets {
		if check.Key == "configuration" {
			t.Fatal("legacy configuration conflict must be reported as a degraded reason, not a component check")
		}
	}
	data, err := json.Marshal(response)
	if err != nil {
		t.Fatalf("marshal health response: %v", err)
	}
	if !strings.Contains(string(data), `"degraded_reasons":["config_conflict"]`) {
		t.Errorf("JSON health omitted the config conflict reason: %s", data)
	}
	if !strings.Contains(formatPublicHealthText(response), "degraded_reasons: config_conflict") {
		t.Error("plain-text health omitted config_conflict")
	}
}

// TestServeLoadingPage_JSON confirms the API-negotiated branch of the
// loading page (503 + JSON body) since that's the branch other services
// polling readiness during startup will hit.
func TestServeLoadingPage_JSON(t *testing.T) {
	resetInitStatus(t)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/loading", nil)
	r.Header.Set("Accept", "application/json")
	w := httptest.NewRecorder()

	ServeLoadingPage(w, r)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Initializing") {
		t.Errorf("body = %q, want it to contain %q", w.Body.String(), "Initializing")
	}
}

// TestServeLoadingPage_CLI confirms curl/wget-style clients get the
// plain-text ASCII branch rather than HTML (which would require a
// registered template and isn't what a terminal client wants anyway).
func TestServeLoadingPage_CLI(t *testing.T) {
	resetInitStatus(t)
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("User-Agent", "curl/8.0")
	w := httptest.NewRecorder()

	ServeLoadingPage(w, r)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Starting Up") {
		t.Errorf("body = %q, want the CLI ASCII banner", w.Body.String())
	}
}

// TestClusterCheckFromStatus covers the pure cluster-status-to-check-string
// mapping, including the default/unknown fallback branch.
func TestClusterCheckFromStatus(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		// AI.md requirements / api-rules.md: checks.* is vague ok/error only,
		// never a connection-status passthrough.
		{"connected", "ok"},
		{"degraded", "error"},
		{"disconnected", "error"},
		{"", "error"},
		{"bogus", "error"},
	}
	for _, c := range cases {
		if got := clusterCheckFromStatus(c.status); got != c.want {
			t.Errorf("clusterCheckFromStatus(%q) = %q, want %q", c.status, got, c.want)
		}
	}
}

// TestWantsExplicitJSON covers both trigger conditions (Accept header and
// ?format=json query param) plus the negative default case.
func TestWantsExplicitJSON(t *testing.T) {
	t.Run("Accept application/json", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("Accept", "application/json")
		if !wantsExplicitJSON(r) {
			t.Error("expected true for Accept: application/json")
		}
	})
	t.Run("format=json query param", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/healthz?format=json", nil)
		if !wantsExplicitJSON(r) {
			t.Error("expected true for ?format=json")
		}
	})
	t.Run("neither present", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
		r.Header.Set("Accept", "text/html")
		if wantsExplicitJSON(r) {
			t.Error("expected false when neither trigger is present")
		}
	})
}

// TestPublicHealthStatusClass covers the CSS-class mapping for every known
// status plus the default/unknown fallback.
func TestPublicHealthStatusClass(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"healthy", "status-ok"},
		{"degraded", "status-warning"},
		{"maintenance", "status-error"},
		{"bogus", "status-error"},
	}
	for _, c := range cases {
		if got := publicHealthStatusClass(c.status); got != c.want {
			t.Errorf("publicHealthStatusClass(%q) = %q, want %q", c.status, got, c.want)
		}
	}
}

func TestHealthStatusLabelsExistInEveryLocale(t *testing.T) {
	cases := map[string]string{
		"healthy": "health.status.healthy", "degraded": "health.status.degraded",
		"restart_required": "health.status.restart_required", "maintenance": "health.status.maintenance",
		"shutting_down": "health.status.shutting_down", "bogus": "health.status.unhealthy",
	}
	for status, want := range cases {
		if got := healthStatusTranslationKey(status); got != want {
			t.Errorf("healthStatusTranslationKey(%q) = %q, want %q", status, got, want)
		}
	}
	for _, lang := range []string{"ar", "de", "en", "es", "fr", "it", "ja", "zh"} {
		instance, err := i18n.NewEmbeddedI18n(lang)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range cases {
			if got := instance.T(lang, key); got == key || strings.TrimSpace(got) == "" {
				t.Errorf("locale %s is missing %s", lang, key)
			}
		}
		for _, key := range []string{
			"health.degraded_reasons_title", "health.degraded_reasons.config_conflict",
			"health.degraded_reasons.config_migration_failed", "health.degraded_reasons.secrets_unreadable",
			"health.degraded_reasons.server_token_invalid", "health.check.database", "health.check.cache",
			"health.check.disk", "health.check.scheduler", "health.check.tor", "health.check.i2p",
			"health.check.cluster", "health.check.geoip_country", "health.check.cve_nvd",
		} {
			if got := instance.T(lang, key); got == key || strings.TrimSpace(got) == "" {
				t.Errorf("locale %s is missing %s", lang, key)
			}
		}
	}
}

func TestHealthDatasetLabelTranslatesDynamicKinds(t *testing.T) {
	for _, lang := range []string{"ar", "de", "en", "es", "fr", "it", "ja", "zh"} {
		t.Run(lang, func(t *testing.T) {
			instance, err := i18n.NewEmbeddedI18n(lang)
			if err != nil {
				t.Fatal(err)
			}
			for key, emoji := range map[string]string{"blocklist_ads": "🛡️", "data_cities_extra": "📄", "geoip_custom": "🌍"} {
				label := healthDatasetLabel(instance, lang, key)
				if !strings.Contains(label, emoji) || !strings.Contains(label, strings.TrimPrefix(key, strings.SplitN(key, "_", 2)[0]+"_")) || strings.Contains(label, "health.check") {
					t.Fatalf("dynamic label for %s = %q, want translated emoji label containing id", key, label)
				}
			}
		})
	}
}

func TestHealthCheckRowsPreserveSpecOrderAndDatasetRegistrationOrder(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/server/healthz", nil)
	response := publicHealthResponse{Checks: publicHealthChecks{
		Database: "ok", Cache: "ok", Disk: "ok", Scheduler: "ok", Cluster: "ok", Tor: "ok", I2P: "ok",
		Datasets: []publicDatasetCheck{
			{Key: "geoip_country", Label: "🌍 Countries", Status: "ok"},
			{Key: "blocklist_ads", Label: "🛡️ Ads", Status: "ok"},
		},
	}}
	rows := healthCheckRows(r, response)
	want := []string{"Database", "Cache", "Disk", "Scheduler", "Cluster", "Tor", "I2P", "Countries", "Ads"}
	if len(rows) != len(want) {
		t.Fatalf("rows = %#v; want %d entries", rows, len(want))
	}
	for index, text := range want {
		if !strings.Contains(rows[index].Label, text) {
			t.Errorf("row %d label = %q, want to contain %q", index, rows[index].Label, text)
		}
	}
}

func TestRefreshPublicClusterSnapshotReplacesCachedState(t *testing.T) {
	db := newTestServerDB(t)
	if _, err := db.Exec(`CREATE TABLE srv_nodes (id TEXT PRIMARY KEY, public_url TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE srv_cluster_state (key TEXT NOT NULL, node_id TEXT NOT NULL DEFAULT '', value TEXT NOT NULL, PRIMARY KEY (key, node_id))`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO srv_nodes (id,public_url) VALUES ('node-a','https://a.example.test'),('node-b','https://b.example.test')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO srv_cluster_state (key,node_id,value) VALUES ('cluster.primary','','{"node_id":"node-a","epoch":1}')`); err != nil {
		t.Fatal(err)
	}
	checks := cachedCoreHealthChecks{clusterNodes: []string{"https://stale.example.test"}, clusterPrimary: "https://stale.example.test", clusterRole: "primary"}
	if err := refreshPublicClusterSnapshot(storeForDB(db), &checks); err != nil {
		t.Fatal(err)
	}
	if len(checks.clusterNodes) != 2 || checks.clusterNodes[0] != "https://a.example.test" || checks.clusterPrimary != "https://a.example.test" {
		t.Fatalf("first snapshot = %#v", checks)
	}
	if _, err := db.Exec(`DELETE FROM srv_nodes WHERE id='node-a'; UPDATE srv_nodes SET public_url='https://replacement.example.test' WHERE id='node-b'; UPDATE srv_cluster_state SET value='{"node_id":"missing","epoch":2}' WHERE key='cluster.primary' AND node_id=''`); err != nil {
		t.Fatal(err)
	}
	if err := refreshPublicClusterSnapshot(storeForDB(db), &checks); err != nil {
		t.Fatal(err)
	}
	if len(checks.clusterNodes) != 1 || checks.clusterNodes[0] != "https://replacement.example.test" || checks.clusterPrimary != "" || checks.clusterRole != "" {
		t.Fatalf("refreshed snapshot retained stale state: %#v", checks)
	}
	if checks.nodeCount != 1 {
		t.Errorf("node count = %d, want 1", checks.nodeCount)
	}
}

func TestFormatHealthCount(t *testing.T) {
	for _, test := range []struct {
		value int
		want  string
	}{{0, "0"}, {999, "999"}, {1234, "1,234"}, {1234567, "1,234,567"}, {-1234, "-1234"}} {
		if got := formatHealthCount(test.value); got != test.want {
			t.Errorf("formatHealthCount(%d) = %q, want %q", test.value, got, test.want)
		}
	}
}

// TestFormatPublicHealthText covers the plaintext report formatter across a
// fully-populated response (including optional Tagline and Maintenance
// fields) and a minimal response with those optional fields empty/nil.
func TestPublicHealthDatabaseFeatureOnlyAppearsForRemotePrimary(t *testing.T) {
	tests := []struct {
		name          string
		remotePrimary bool
		degraded      bool
	}{
		{name: "local SQLite omits fallback"},
		{name: "remote healthy", remotePrimary: true},
		{name: "remote degraded", remotePrimary: true, degraded: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			features := publicHealthFeatures{Database: publicHealthDatabaseFeature(tt.remotePrimary, tt.degraded)}
			encoded, err := json.Marshal(features)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			databaseJSON, exists := got["database"]
			if !tt.remotePrimary {
				if exists {
					t.Fatalf("local features JSON contains database fallback: %s", databaseJSON)
				}
				return
			}
			if !exists {
				t.Fatalf("remote features JSON omits database fallback: %s", encoded)
			}
			var databaseFeature publicHealthDatabase
			if err := json.Unmarshal(databaseJSON, &databaseFeature); err != nil {
				t.Fatal(err)
			}
			if databaseFeature.Fallback != tt.degraded {
				t.Fatalf("database fallback = %v, want %v", databaseFeature.Fallback, tt.degraded)
			}
		})
	}
}

type cacheFallbackStatusProvider struct{ fallback bool }

func (cacheFallbackStatusProvider) IsCacheHealthy() bool { return true }
func (provider cacheFallbackStatusProvider) IsRateLimitFallbackActive() bool {
	return provider.fallback
}

func TestPublicHealthCacheFallbackFeatureTracksDistributedFallback(t *testing.T) {
	SetCacheStatusProvider(cacheFallbackStatusProvider{fallback: true})
	t.Cleanup(func() { SetCacheStatusProvider(nil) })
	feature := publicHealthCacheFallback()
	if feature == nil || !feature.Fallback {
		t.Fatalf("cache fallback feature = %+v, want fallback true", feature)
	}
	encoded, err := json.Marshal(publicHealthFeatures{Cache: feature})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"cache":{"fallback":true}`) {
		t.Fatalf("health feature JSON omits cache fallback: %s", encoded)
	}
}

func TestFormatPublicHealthText(t *testing.T) {
	t.Run("fully populated response", func(t *testing.T) {
		resp := publicHealthResponse{
			Project: publicHealthProject{
				Name:        "wthr",
				Tagline:     "Weather, simply",
				Description: "A weather app",
			},
			Status:    "healthy",
			Version:   "1.0.0",
			GoVersion: "go1.23",
			Build: publicHealthBuild{
				Commit: "abc123",
				Date:   "2026-01-01",
			},
			Uptime:    "1h0m0s",
			Mode:      "production",
			Timestamp: "2026-01-01T00:00:00Z",
			PublicIPs: &publicHealthIPs{IPv4: "203.0.113.4", LastChecked: "2026-01-01T00:00:00Z"},
			Cluster: publicHealthCluster{
				Enabled: true,
				Status:  "connected",
				Primary: "node-1",
				Nodes:   []string{"node-1", "node-2"},
			},
			Features: publicHealthFeatures{
				MultiUser: true,
				Tor:       publicHealthTor{Enabled: true, Running: true, Status: "ok", Hostname: "abc.onion"},
				GeoIP:     "active",
			},
			Checks: publicHealthChecks{
				Database:  "ok",
				Cache:     "ok",
				Disk:      "ok",
				Scheduler: "ok",
				Cluster:   "ok",
				Tor:       "ok",
			},
			Stats: publicHealthStats{
				RequestsTotal:     100,
				Requests24H:       10,
				ActiveConnections: 2,
			},
			Maintenance: &publicHealthMaintenance{
				Reason:  "upgrade",
				Message: "Upgrading database",
			},
		}

		out := formatPublicHealthText(resp)

		for _, want := range []string{
			"project.tagline: Weather, simply",
			"healthy",
			"1.0.0",
			"go1.23",
			"abc123",
			"node-1",
			"Upgrading database",
			"features.geoip: active",
			"public_ips.ipv4: 203.0.113.4",
			"public_ips.last_checked: 2026-01-01T00:00:00Z",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("formatPublicHealthText output missing %q\nfull output:\n%s", want, out)
			}
		}
	})

	t.Run("minimal response still includes required fields", func(t *testing.T) {
		resp := publicHealthResponse{
			Project: publicHealthProject{
				Name:        "wthr",
				Description: "A weather app",
			},
			Status:  "healthy",
			Version: "1.0.0",
		}

		out := formatPublicHealthText(resp)

		// AI.md requirements: ProjectInfo.Tagline has no `omitempty` and the
		// canonical plaintext example always emits `project.tagline:`,
		// even when the value is empty — this line is never omitted.
		if !strings.Contains(out, "project.tagline:") {
			t.Errorf("expected tagline line even when Tagline is empty, got:\n%s", out)
		}
		if !strings.Contains(out, "wthr") {
			t.Errorf("expected project name in output, got:\n%s", out)
		}
	})
}
