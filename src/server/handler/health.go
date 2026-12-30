package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	clusterpkg "github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/server/middleware"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	schedulerpkg "github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/server/health"
	"github.com/webappsgo/wthr/src/server/lifecycle"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

var (
	initStatus = &util.InitializationStatus{
		Countries: false,
		Cities:    false,
		Weather:   false,
		Started:   time.Now(),
	}
	initMutex sync.RWMutex

	// TorStatusGetter interface for getting Tor service status
	torStatusGetter TorStatusProvider
	torMutex        sync.RWMutex

	// I2PStatusGetter interface for getting I2P eepsite status (AI.md requirements)
	i2pStatusGetter I2PStatusProvider
	i2pMutex        sync.RWMutex

	// cacheStatusGetter reports reachability of an external cache backend
	cacheStatusGetter   CacheStatusProvider
	cacheMutex          sync.RWMutex
	coreHealthMu        sync.RWMutex
	coreHealthCache     cachedCoreHealthChecks
	maintenanceMu       sync.Mutex
	maintenanceReason   string
	maintenanceSince    string
	maintenanceRecovery func() database.RecoveryStatus
)

type cachedCoreHealthChecks struct {
	database       string
	cache          string
	disk           string
	scheduler      string
	cluster        string
	nodeCount      int
	clusterPrimary string
	clusterNodes   []string
	clusterRole    string
	refreshedAt    time.Time
}

const coreHealthRefreshInterval = 90 * time.Second

// RefreshCoreHealthChecks runs the probes that are exposed through the public
// health endpoint. It is called at startup and by the 30-second health_probe
// scheduler task; request handlers only read this snapshot.
func RefreshCoreHealthChecks(db *database.Store) {
	checks := cachedCoreHealthChecks{
		database:  "ok",
		cache:     getPublicCacheCheck(),
		disk:      getPublicDiskCheck(),
		scheduler: getPublicSchedulerCheck(),
		cluster:   "",
	}
	if probeHealthDatabase(db) != nil {
		checks.database = "error"
	}
	if db != nil && db.IsClusterPrimary() {
		checks.cluster = "ok"
		if err := refreshPublicClusterSnapshot(db, &checks); err != nil || checks.nodeCount < 1 {
			checks.cluster = "error"
		}
	}
	if dual := database.GetGlobalDualDB(); dual != nil && dual.Mirror != nil {
		status := dual.Mirror.Status(context.Background())
		if status.State == "degraded" {
			checks.database = "degraded"
		} else if status.State == "maintenance" && !status.Synced {
			checks.database = "error"
		}
	}
	checks.refreshedAt = time.Now()
	coreHealthMu.Lock()
	coreHealthCache = checks
	coreHealthMu.Unlock()
}

func refreshPublicClusterSnapshot(db *database.Store, checks *cachedCoreHealthChecks) error {
	var nodeCount int
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM srv_nodes").Scan(&nodeCount); err != nil {
		return err
	}
	rows, err := db.QueryContext(context.Background(), "SELECT id, public_url FROM srv_nodes ORDER BY id")
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	nodes := make([]string, 0, nodeCount)
	urlsByID := make(map[string]string, nodeCount)
	for rows.Next() {
		var nodeID string
		var rawURL sql.NullString
		if err := rows.Scan(&nodeID, &rawURL); err != nil {
			return errors.Join(err, rows.Close())
		}
		if !rawURL.Valid {
			continue
		}
		publicURL := validPublicClusterURL(rawURL.String)
		if publicURL == "" {
			continue
		}
		urlsByID[nodeID] = publicURL
		if !seen[publicURL] {
			nodes = append(nodes, publicURL)
			seen[publicURL] = true
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var primaryState string
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT value FROM srv_cluster_state WHERE key = ? AND node_id = ''", "cluster.primary").Scan(&primaryState); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		primaryState = ""
	}
	var primaryRecord struct {
		NodeID string `json:"node_id"`
	}
	if primaryState != "" {
		if err := json.Unmarshal([]byte(primaryState), &primaryRecord); err != nil {
			return fmt.Errorf("decode recorded cluster primary: %w", err)
		}
	}
	primary := urlsByID[primaryRecord.NodeID]
	role := ""
	if primary != "" {
		role = "member"
		if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Cluster.NodeID == primaryRecord.NodeID {
			role = "primary"
		}
	}
	checks.nodeCount = nodeCount
	checks.clusterNodes = nodes
	checks.clusterPrimary = primary
	checks.clusterRole = role
	return nil
}

func validPublicClusterURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Port() != "" && parsed.Port() != "443") {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return ""
	}
	return "https://" + parsed.Host
}

func currentCoreHealthChecks() cachedCoreHealthChecks {
	coreHealthMu.RLock()
	checks := coreHealthCache
	coreHealthMu.RUnlock()
	if checks.refreshedAt.IsZero() || time.Since(checks.refreshedAt) > coreHealthRefreshInterval {
		return cachedCoreHealthChecks{database: "error", cache: "error", disk: "error", scheduler: "error", cluster: "error"}
	}
	return checks
}

// CacheStatusProvider is an interface for getting cache backend health.
// When no provider is registered the built-in memory cache is in use, which
// is always available per AI.md requirements.
type CacheStatusProvider interface {
	IsCacheHealthy() bool
}

// SetCacheStatusProvider sets the global cache status provider
func SetCacheStatusProvider(provider CacheStatusProvider) {
	cacheMutex.Lock()
	defer cacheMutex.Unlock()
	cacheStatusGetter = provider
}

// SetMaintenanceRecoveryProvider supplies live retry state for public health.
func SetMaintenanceRecoveryProvider(provider func() database.RecoveryStatus) {
	maintenanceMu.Lock()
	maintenanceRecovery = provider
	maintenanceMu.Unlock()
}

// getPublicCacheCheck returns the AI.md requirements cache check value ("ok" or "error")
func getPublicCacheCheck() string {
	cacheMutex.RLock()
	defer cacheMutex.RUnlock()
	if cacheStatusGetter == nil {
		return "ok"
	}
	if prober, ok := cacheStatusGetter.(interface{ HealthProbe() error }); ok {
		if prober.HealthProbe() != nil {
			return "error"
		}
		return "ok"
	}
	if cacheStatusGetter.IsCacheHealthy() {
		return "ok"
	}
	return "error"
}

func publicHealthCacheFallback() *serverroute.PublicHealthCache {
	cacheMutex.RLock()
	defer cacheMutex.RUnlock()
	provider, ok := cacheStatusGetter.(interface{ IsRateLimitFallbackActive() bool })
	if !ok {
		return &serverroute.PublicHealthCache{Fallback: false}
	}
	return &serverroute.PublicHealthCache{Fallback: provider.IsRateLimitFallbackActive()}
}

// TorStatusProvider is an interface for getting Tor service status
type TorStatusProvider interface {
	Enabled() bool
	IsRunning() bool
	Status() string
	GetOnionAddress() string
}

// SetTorStatusProvider sets the global Tor status provider
func SetTorStatusProvider(provider TorStatusProvider) {
	torMutex.Lock()
	defer torMutex.Unlock()
	torStatusGetter = provider
}

// GetTorStatus returns the current Tor service status
func GetTorStatus() (enabled, running bool, status, onionAddress string) {
	torMutex.RLock()
	defer torMutex.RUnlock()
	if torStatusGetter == nil {
		return false, false, "disabled", ""
	}
	return torStatusGetter.Enabled(), torStatusGetter.IsRunning(), torStatusGetter.Status(), torStatusGetter.GetOnionAddress()
}

// I2PStatusProvider is an interface for getting I2P eepsite status per AI.md requirements
type I2PStatusProvider interface {
	Enabled() bool
	IsRunning() bool
	Status() string
	Provider() string
	EepsiteAddress() string
}

// SetI2PStatusProvider sets the global I2P status provider
func SetI2PStatusProvider(provider I2PStatusProvider) {
	i2pMutex.Lock()
	defer i2pMutex.Unlock()
	i2pStatusGetter = provider
}

// GetI2PStatus returns the current I2P eepsite status
func GetI2PStatus() (enabled, running bool, status, provider, address string) {
	i2pMutex.RLock()
	defer i2pMutex.RUnlock()
	if i2pStatusGetter == nil {
		return false, false, "disabled", "none", ""
	}
	return i2pStatusGetter.Enabled(), i2pStatusGetter.IsRunning(), i2pStatusGetter.Status(), i2pStatusGetter.Provider(), i2pStatusGetter.EepsiteAddress()
}

// SetInitStatus updates initialization status
func SetInitStatus(countries, cities, weather bool) {
	initMutex.Lock()
	defer initMutex.Unlock()

	initStatus.Countries = countries
	initStatus.Cities = cities
	initStatus.Weather = weather
}

// IsInitialized checks if all services are initialized
func IsInitialized() bool {
	initMutex.RLock()
	defer initMutex.RUnlock()

	return initStatus.Countries && initStatus.Cities && initStatus.Weather
}

// GetInitStatus returns current initialization status
func GetInitStatus() *util.InitializationStatus {
	initMutex.RLock()
	defer initMutex.RUnlock()

	return &util.InitializationStatus{
		Countries: initStatus.Countries,
		Cities:    initStatus.Cities,
		Weather:   initStatus.Weather,
		Started:   initStatus.Started,
	}
}

type publicHealthProject = serverroute.PublicHealthProject
type publicHealthBuild = serverroute.PublicHealthBuild
type publicHealthIPs = serverroute.PublicHealthIPs

func publicHealthIPSnapshot() *publicHealthIPs {
	snapshot, ok := service.GetPublicIPSnapshot()
	if !ok {
		return nil
	}
	return publicHealthIPsFromSnapshot(snapshot)
}

func publicHealthIPsFromSnapshot(snapshot service.PublicIPSnapshot) *publicHealthIPs {
	return &publicHealthIPs{
		IPv4:        snapshot.IPv4,
		IPv6:        snapshot.IPv6,
		LastChecked: snapshot.LastChecked.UTC().Format(time.RFC3339),
	}
}

type publicHealthCluster = serverroute.PublicHealthCluster
type publicHealthTor = serverroute.PublicHealthTor

// publicHealthI2P mirrors AI.md requirements I2PInfo - opt-in, so it stays
// disabled unless features.i2p is turned on.
type publicHealthI2P = serverroute.PublicHealthI2P

// publicHealthFeatures follows the AI.md requirements FeaturesInfo order: the
// non-negotiable features first (Tor, I2P, GeoIP), then the project-specific
// optional-PART features this project adopted.
type publicHealthFeatures = serverroute.PublicHealthFeatures
type publicHealthDatabase = serverroute.PublicHealthDatabase

func publicHealthDatabaseFeature(remotePrimary, degraded bool) *publicHealthDatabase {
	if !remotePrimary {
		return nil
	}
	return &publicHealthDatabase{Fallback: degraded}
}

type publicHealthChecks = serverroute.PublicHealthChecks
type publicDatasetCheck = serverroute.PublicHealthDatasetCheck

// datasetChecks returns the cached dataset checks with translated labels.
func datasetChecks(r *http.Request) []publicDatasetCheck {
	lang := "en"
	if r != nil {
		if value, ok := reqctx.GetValue(r.Context(), "lang"); ok {
			if code, ok := value.(string); ok && code != "" {
				lang = code
			}
		}
	}
	instance := i18n.GetGlobalI18n()

	results := health.Results()
	out := make([]publicDatasetCheck, 0, len(results))
	for _, res := range results {
		label := healthDatasetLabel(instance, lang, res.Key)
		out = append(out, publicDatasetCheck{Key: res.Key, Label: label, Status: string(res.Status)})
	}
	return out
}

func healthDatasetLabel(instance *i18n.I18n, lang, key string) string {
	translationKey := "health.check." + key
	label := translationKey
	if instance != nil {
		label = instance.T(lang, translationKey)
	}
	if label != translationKey {
		return healthDatasetEmoji(key) + " " + label
	}
	kind, id, found := strings.Cut(key, "_")
	if found {
		categoryKey := "health.check_kind." + kind
		if instance != nil {
			label = instance.T(lang, categoryKey)
			if label != categoryKey {
				return healthDatasetEmoji(key) + " " + strings.ReplaceAll(label, "{id}", id)
			}
		}
	}
	unknownKey := "health.check.unknown"
	if instance != nil {
		label = instance.T(lang, unknownKey)
		if label != unknownKey {
			return "🔧 " + strings.ReplaceAll(label, "{key}", key)
		}
	}
	return "🔧 Check: " + key
}

func healthDatasetEmoji(key string) string {
	kind, _, found := strings.Cut(key, "_")
	if !found {
		return "🔧"
	}
	switch kind {
	case "geoip":
		return "🌍"
	case "blocklist":
		return "🛡️"
	case "data":
		return "📄"
	default:
		return "🔧"
	}
}

type healthCheckRow struct {
	Label string
	Class string
	Icon  string
	Text  string
}

func healthCheckRows(r *http.Request, response publicHealthResponse) []healthCheckRow {
	rows := make([]healthCheckRow, 0, 7+len(response.Checks.Datasets))
	add := func(label, status string) {
		row := healthCheckRow{Label: label}
		switch status {
		case "ok":
			row.Class, row.Icon, row.Text = "status-ok", "✅", Translate(r, "healthz.check_ok")
		case "degraded":
			row.Class, row.Icon, row.Text = "status-warning", "⚠️", Translate(r, "healthz.check_degraded")
		default:
			row.Class, row.Icon, row.Text = "status-error", "❌", Translate(r, "healthz.check_error")
		}
		rows = append(rows, row)
	}
	add("🗄️ "+Translate(r, "health.check.database"), response.Checks.Database)
	add("💾 "+Translate(r, "health.check.cache"), response.Checks.Cache)
	add("💿 "+Translate(r, "health.check.disk"), response.Checks.Disk)
	add("⏰ "+Translate(r, "health.check.scheduler"), response.Checks.Scheduler)
	if response.Checks.Cluster != "" {
		add("🔗 "+Translate(r, "health.check.cluster"), response.Checks.Cluster)
	}
	if response.Checks.Tor != "" {
		add("🧅 "+Translate(r, "health.check.tor"), response.Checks.Tor)
	}
	if response.Checks.I2P != "" {
		add("🔗 "+Translate(r, "health.check.i2p"), response.Checks.I2P)
	}
	rows = append(rows, healthCheckRowsForDatasets(r, response.Checks.Datasets)...)
	return rows
}

func healthCheckRowsForDatasets(r *http.Request, datasets []publicDatasetCheck) []healthCheckRow {
	rows := make([]healthCheckRow, 0, len(datasets))
	for _, dataset := range datasets {
		row := healthCheckRow{Label: dataset.Label}
		switch dataset.Status {
		case "ok":
			row.Class, row.Icon, row.Text = "status-ok", "✅", Translate(r, "healthz.check_ok")
		case "degraded":
			row.Class, row.Icon, row.Text = "status-warning", "⚠️", Translate(r, "healthz.check_degraded")
		default:
			row.Class, row.Icon, row.Text = "status-error", "❌", Translate(r, "healthz.check_error")
		}
		rows = append(rows, row)
	}
	return rows
}

type publicHealthStats = serverroute.PublicHealthStats
type publicHealthMaintenance = serverroute.PublicHealthMaintenance
type publicHealthResponse = serverroute.PublicHealthResponse

// HealthCheck handles GET /server/healthz with browser/html, CLI/text, and API/json negotiation.
// @Summary Health status
// @Description Public health status. Responds with HTML for browsers, plain text for CLI, JSON for API clients.
// @Tags System
// @Produce json
// @Success 200 {object} map[string]interface{} "Service healthy"
// @Failure 503 {object} map[string]interface{} "Service unhealthy"
// @Router /server/healthz [get]
func HealthCheck(db *database.Store, startTime time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		statusCode, response := buildPublicHealthResponse(db, startTime, r)

		renderHealthHTML := func() {
			middleware.RenderHTML(w, r, statusCode, "page/healthz.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title":                     Translate(r, "admin.pages.health_status"),
				"page":                      "healthz",
				"health":                    response,
				"uptimeDuration":            time.Since(startTime),
				"health_status_class":       publicHealthStatusClass(response.Status),
				"health_status_text":        Translate(r, healthStatusTranslationKey(response.Status)),
				"health_check_rows":         healthCheckRows(r, response),
				"health_timestamp_display":  formatPublicHealthTimestamp(r, response.Timestamp),
				"health_build_date_display": formatPublicHealthTimestamp(r, response.Build.Date),
				"health_refresh_url":        r.URL.RequestURI(),
				"health_stats": map[string]string{
					"requests_total":     formatHealthCount(response.Stats.RequestsTotal),
					"requests_24h":       formatHealthCount(response.Stats.Requests24H),
					"active_connections": formatHealthCount(response.Stats.ActiveConnections),
				},
			}))
		}

		// AI.md requirements frontend chain: .txt > Accept: application/json (the bare
		// health JSON, identical to the API route) > our CLI > Accept: text/html >
		// Accept: text/plain > browser User-Agent > CLI/HTTP tool > default HTML
		switch {
		case hasTextExtension(r):
			writeFrontendHealthText(w, r, statusCode, response, time.Since(startTime))
		case wantsExplicitJSON(r), isOurCLIClient(r):
			renderIndentedJSON(w, statusCode, response)
		case acceptsHTML(r):
			renderHealthHTML()
		case acceptsPlainText(r):
			writeFrontendHealthText(w, r, statusCode, response, time.Since(startTime))
		case util.IsBrowser(r), isTextBrowser(r):
			renderHealthHTML()
		case isHTTPTool(r):
			writeFrontendHealthText(w, r, statusCode, response, time.Since(startTime))
		default:
			renderHealthHTML()
		}
	}
}

func formatHealthCount(value int) string {
	formatted := strconv.Itoa(value)
	if value < 0 {
		return formatted
	}
	for index := len(formatted) - 3; index > 0; index -= 3 {
		formatted = formatted[:index] + "," + formatted[index:]
	}
	return formatted
}

func formatPublicHealthTimestamp(r *http.Request, value string) string {
	timestamp, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return util.FormatTimestamp(r, timestamp, "datetime-zone")
}

// DebugInfo handles GET /debug/info
func DebugInfo(w http.ResponseWriter, r *http.Request) {
	status := GetInitStatus()
	uptime := time.Since(status.Started)

	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	// Name and version come from the same sources /server/healthz uses -
	// branding config and the ldflags-injected Version - so the two surfaces
	// can never disagree.
	serviceName := "wthr"
	if cfg := config.GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Server.Branding.Title) != "" {
		serviceName = strings.TrimSpace(cfg.Server.Branding.Title)
	}
	serviceVersion := strings.TrimSpace(Version)
	if serviceVersion == "" {
		serviceVersion = "dev"
	}

	info := map[string]interface{}{
		"service": map[string]interface{}{
			"name":    serviceName,
			"version": serviceVersion,
			"uptime":  uptime.String(),
			"started": status.Started.Format(time.RFC3339),
		},
		"initialization": map[string]interface{}{
			"ready":     IsInitialized(),
			"countries": status.Countries,
			"cities":    status.Cities,
			"weather":   status.Weather,
		},
		"runtime": map[string]interface{}{
			"go_version":    runtime.Version(),
			"num_cpu":       runtime.NumCPU(),
			"num_goroutine": runtime.NumGoroutine(),
		},
		"memory": map[string]interface{}{
			"alloc_mb":       fmt.Sprintf("%.2f", float64(m.Alloc)/1024/1024),
			"total_alloc_mb": fmt.Sprintf("%.2f", float64(m.TotalAlloc)/1024/1024),
			"sys_mb":         fmt.Sprintf("%.2f", float64(m.Sys)/1024/1024),
			"num_gc":         m.NumGC,
		},
		"timestamp": util.Now(),
	}

	writeJSONRaw(w, http.StatusOK, info)
}

// ServeLoadingPage renders the loading/initialization page
func ServeLoadingPage(w http.ResponseWriter, r *http.Request) {
	status := GetInitStatus()
	uptime := time.Since(status.Started)

	// AI.md requirements: an explicit JSON request outranks the console banner that
	// non-interactive HTTP tools receive in place of HTML
	isConsoleClient := isHTTPTool(r)

	if wantsExplicitJSON(r) || strings.HasPrefix(r.URL.Path, "/api/") || (WantsJSON(r) && !isConsoleClient) {
		RespondNegotiatedData(w, r, http.StatusServiceUnavailable, map[string]interface{}{
			"status":  Translate(r, "loading.page_status"),
			"message": Translate(r, "loading.page_message"),
			"initialization": map[string]interface{}{
				"countries": status.Countries,
				"cities":    status.Cities,
				"weather":   status.Weather,
			},
			"uptime":    uptime.String(),
			"timestamp": util.Now(),
		})
		return
	}

	if isConsoleClient {
		// Console-friendly ASCII output
		output := fmt.Sprintf(`%s

%s
  [%s] %s
  [%s] %s
  [%s] %s

%s: %s

%s

%s
  curl -q -LSs %s/server/healthz
`,
			Translate(r, "loading.page_console_title"),
			Translate(r, "loading.page_services_heading"),
			checkmark(status.Countries),
			Translate(r, "loading.page_countries"),
			checkmark(status.Cities),
			Translate(r, "loading.page_cities"),
			checkmark(status.Weather),
			Translate(r, "app.name"),
			Translate(r, "loading.page_uptime"),
			uptime.Round(time.Second).String(),
			Translate(r, "loading.page_line_start"),
			Translate(r, "loading.page_tip_health"),
			util.GetHostInfo(r).FullHost,
		)

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(output))
		return
	}

	// Browser gets HTML loading page
	hostInfo := util.GetHostInfo(r)

	middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "page/loading.tmpl", PublicTemplateData(r, map[string]interface{}{
		"Title":    Translate(r, "loading.page_title"),
		"Status":   status,
		"Uptime":   uptime.String(),
		"HostInfo": hostInfo,
	}))
}

// Helper functions

func checkmark(ready bool) string {
	if ready {
		return "✓"
	}
	return "⋯"
}

// APIHealthCheck handles GET /api/{api_version}/server/healthz with the same
// payload as /server/healthz.
func APIHealthCheck(db *database.Store, startTime time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		statusCode, response := buildPublicHealthResponse(db, startTime, r)

		// AI.md requirements API chain: .txt extension > Accept: application/json >
		// Accept: text/plain > non-interactive client > default JSON
		if hasTextExtension(r) || (!wantsExplicitJSON(r) && (acceptsPlainText(r) || isHTTPTool(r) || isTextBrowser(r))) {
			writeHealthText(w, statusCode, response)
			return
		}

		renderIndentedJSON(w, statusCode, response)
	}
}

// formatUptime converts duration to human-readable format (e.g., "2d 5h 30m")
func formatUptime(d time.Duration) string {
	days := int(d.Hours()) / 24
	hours := int(d.Hours()) % 24
	minutes := int(d.Minutes()) % 60

	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, hours, minutes)
	}
	if hours > 0 {
		return fmt.Sprintf("%dh %dm", hours, minutes)
	}
	return fmt.Sprintf("%dm", minutes)
}

func buildPublicHealthResponse(db *database.Store, startTime time.Time, r *http.Request) (int, publicHealthResponse) {
	cfg := config.GetGlobalConfig()
	brandingTitle := "wthr"
	brandingTagline := ""
	brandingDescription := "Weather information service"
	modeName := "production"
	if cfg != nil {
		if strings.TrimSpace(cfg.Server.Branding.Title) != "" {
			brandingTitle = strings.TrimSpace(cfg.Server.Branding.Title)
		}
		brandingTagline = strings.TrimSpace(cfg.Server.Branding.Tagline)
		if strings.TrimSpace(cfg.Server.Branding.Description) != "" {
			brandingDescription = strings.TrimSpace(cfg.Server.Branding.Description)
		}
		if strings.TrimSpace(cfg.Server.Mode) != "" {
			modeName = strings.TrimSpace(cfg.Server.Mode)
		}
	} else if envMode := strings.TrimSpace(os.Getenv("MODE")); envMode != "" {
		modeName = envMode
	}

	version := strings.TrimSpace(Version)
	if version == "" {
		version = readVersion()
	}
	buildDate := strings.TrimSpace(BuildDate)
	if buildDate == "" {
		buildDate = "unknown"
	}
	buildCommit := strings.TrimSpace(CommitID)
	if buildCommit == "" {
		buildCommit = "unknown"
	}

	coreChecks := currentCoreHealthChecks()
	dbCheck := coreChecks.database
	mirrorStatus := database.MirrorStatus{}
	if dual := database.GetGlobalDualDB(); dual != nil && dual.Mirror != nil {
		mirrorStatus = dual.Mirror.Status(context.Background())
	}

	cluster := getPublicClusterInfo(r, coreChecks)
	torFeature, torCheck := getPublicTorStatus(cfg)
	i2pFeature, i2pCheck := getPublicI2PStatus(cfg)
	stats := getPublicStats(db)
	databaseMaintenance := db != nil && db.InMaintenance()
	if usersDB := database.GetUsersStore(); usersDB != nil && usersDB.InMaintenance() {
		databaseMaintenance = true
	}
	maintenanceMode := getMaintenanceMode(db)

	response := publicHealthResponse{
		Project: publicHealthProject{
			Name:        brandingTitle,
			Tagline:     brandingTagline,
			Description: brandingDescription,
		},
		Status:    "healthy",
		Version:   version,
		GoVersion: runtime.Version(),
		Build: publicHealthBuild{
			Commit: buildCommit,
			Date:   buildDate,
		},
		Uptime:    formatUptime(time.Since(startTime)),
		Mode:      modeName,
		Timestamp: util.Now(),
		PublicIPs: publicHealthIPSnapshot(),
		Cluster:   cluster,
		Features: publicHealthFeatures{
			MultiUser: config.IsMultiUserEnabled(),
			Tor:       torFeature,
			I2P:       i2pFeature,
			GeoIP:     "active",
			Database:  publicHealthDatabaseFeature(database.RemoteDatabaseConfigured(), mirrorStatus.State == "degraded"),
			Cache:     publicHealthCacheFallback(),
		},
		Checks: publicHealthChecks{
			Database:  dbCheck,
			Cache:     coreChecks.cache,
			Disk:      coreChecks.disk,
			Scheduler: coreChecks.scheduler,
			Cluster:   "",
			Tor:       torCheck,
			I2P:       i2pCheck,
		},
		Stats: stats,
	}
	if cfg != nil && cfg.Server.Token != "" && !middleware.IsOperatorTokenFormat(cfg.Server.Token) {
		response.DegradedReasons = append(response.DegradedReasons, "server_token_invalid")
	}
	if config.SecretsFileUnreadable() {
		response.DegradedReasons = append(response.DegradedReasons, "secrets_unreadable")
	}
	if config.LegacyConfigAliasConflict() {
		response.DegradedReasons = append(response.DegradedReasons, "config_conflict")
	}
	if config.LegacyConfigMigrationFailed() {
		response.DegradedReasons = append(response.DegradedReasons, "config_migration_failed")
	}

	if !cluster.Enabled {
		response.Checks.Cluster = ""
	} else {
		response.Checks.Cluster = clusterCheckFromStatus(cluster.Status)
	}

	response.Checks.Datasets = datasetChecks(r)
	datasetUnhealthy, datasetDegraded := health.Worst()
	pendingRestart, restartReasons := service.GetRestartRequired()
	response.PendingRestart = pendingRestart
	response.RestartReason = restartReasons

	statusCode := http.StatusOK
	switch {
	case lifecycle.IsShuttingDown():
		response.Status = "shutting_down"
		statusCode = http.StatusServiceUnavailable
	case clusterpkg.AutomatedJoinPending():
		response.Status = "maintenance"
		response.Maintenance = newPublicHealthMaintenance("cluster_join", Translate(r, "health.maintenance.cluster_join"))
		statusCode = http.StatusServiceUnavailable
	case databaseMaintenance || mirrorStatus.State == "maintenance" && !mirrorStatus.Synced:
		response.Status = "maintenance"
		response.Maintenance = newPublicHealthMaintenance("database_connection", Translate(r, "health.maintenance.database_connection"))
		statusCode = http.StatusServiceUnavailable
	case maintenanceMode:
		response.Status = "maintenance"
		response.Maintenance = newPublicHealthMaintenance("maintenance_mode", Translate(r, "health.maintenance.maintenance_mode"))
		statusCode = http.StatusServiceUnavailable
	case !IsInitialized() || dbCheck == "error" || response.Checks.Disk == "error" || datasetUnhealthy:
		response.Status = "unhealthy"
		statusCode = http.StatusServiceUnavailable
	case mirrorStatus.State == "degraded" || datasetDegraded ||
		len(response.DegradedReasons) > 0 ||
		response.Checks.Scheduler == "error" ||
		response.Checks.Cluster == "error" ||
		response.Checks.Cache == "error" ||
		response.Checks.Tor == "degraded" ||
		response.Checks.I2P == "degraded":
		response.Status = "degraded"
	case pendingRestart:
		response.Status = "restart_required"
	}
	if response.Status != "degraded" {
		response.DegradedReasons = nil
	}
	if response.Maintenance == nil {
		clearPublicHealthMaintenance()
	} else {
		current := newPublicHealthMaintenance(response.Maintenance.Reason, response.Maintenance.Message)
		response.Maintenance.Since = current.Since
		response.Maintenance.SelfHealing = current.SelfHealing
	}

	return statusCode, response
}

func newPublicHealthMaintenance(reason, message string) *publicHealthMaintenance {
	maintenanceMu.Lock()
	defer maintenanceMu.Unlock()
	status := database.RecoveryStatus{}
	if maintenanceRecovery != nil {
		status = maintenanceRecovery()
	}
	if maintenanceReason != reason || maintenanceSince == "" {
		maintenanceReason = reason
		maintenanceSince = time.Now().UTC().Format(time.RFC3339)
		if !status.Since.IsZero() {
			maintenanceSince = status.Since.UTC().Format(time.RFC3339)
		} else {
			for _, store := range []*database.Store{database.GetServerStore(), database.GetUsersStore()} {
				if store == nil || !store.InMaintenance() {
					continue
				}
				if started := store.MaintenanceSince(); !started.IsZero() {
					maintenanceSince = started.Format(time.RFC3339)
					break
				}
			}
		}
	}
	healing := serverroute.PublicHealthSelfHealing{Enabled: true}
	if maintenanceRecovery != nil {
		healing.Attempts = status.Attempts
		healing.Exhausted = status.Exhausted
		healing.Enabled = !status.Exhausted
		if status.LastAttempt != nil {
			value := status.LastAttempt.UTC().Format(time.RFC3339)
			healing.LastAttempt = &value
		}
		if status.NextAttempt != nil {
			value := status.NextAttempt.UTC().Format(time.RFC3339)
			healing.NextAttempt = &value
		}
	}
	return &publicHealthMaintenance{
		Reason:      reason,
		Message:     message,
		Since:       maintenanceSince,
		SelfHealing: healing,
	}
}

// MaintenanceDashboardData returns only the public-safe health maintenance
// fields and the single missing-contact notice permitted on the shell page.
func MaintenanceDashboardData(r *http.Request) map[string]interface{} {
	maintenance := newPublicHealthMaintenance("database_connection", Translate(r, "health.maintenance.database_connection"))
	config := config.GetGlobalConfig()
	contactMissing := config == nil || strings.TrimSpace(config.Server.Contact.Admin.Email) == ""
	return map[string]interface{}{
		"maintenance":           maintenance,
		"admin_contact_missing": contactMissing,
		"lang":                  Lang(r),
		"title":                 Translate(r, "health.maintenance.title"),
		"maintenance_recovery":  maintenanceRecoveryLabel(r, maintenance.SelfHealing),
		"maintenance_guidance":  Translate(r, "health.maintenance.guidance.database_connection"),
	}
}

func maintenanceRecoveryLabel(r *http.Request, status serverroute.PublicHealthSelfHealing) string {
	if status.Exhausted {
		return Translate(r, "health.maintenance.recovery.exhausted")
	}
	if status.Attempts > 0 {
		return TranslateFormat(r, "health.maintenance.recovery.retrying", map[string]string{"attempts": fmt.Sprint(status.Attempts)})
	}
	return Translate(r, "health.maintenance.recovery.waiting")
}

func clearPublicHealthMaintenance() {
	maintenanceMu.Lock()
	maintenanceReason = ""
	maintenanceSince = ""
	maintenanceMu.Unlock()
}

func probeHealthDatabase(db *database.Store) error {
	if db == nil {
		return fmt.Errorf("database is unavailable")
	}
	for _, store := range []*database.Store{db, database.GetUsersStore()} {
		if store == nil {
			continue
		}
		probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := store.Probe(probeCtx)
		cancel()
		if err != nil {
			return err
		}
	}
	return nil
}

func getPublicDiskCheck() string {
	dataDir := getDataDir()
	probe, err := os.CreateTemp(dataDir, ".healthz-probe-*")
	if err != nil {
		return "error"
	}
	_, writeErr := probe.Write([]byte("healthz"))
	closeErr := probe.Close()
	removeErr := os.Remove(probe.Name())
	if writeErr != nil || closeErr != nil || removeErr != nil {
		return "error"
	}
	usage := getDiskUsage(dataDir)
	if usage.TotalBytes <= 0 || usage.FreeBytes < 64*1024*1024 {
		return "error"
	}
	return "ok"
}

func getPublicSchedulerCheck() string {
	if schedulerpkg.SchedulerHealth() {
		return "ok"
	}
	return "error"
}

func getPublicClusterInfo(r *http.Request, checks cachedCoreHealthChecks) publicHealthCluster {
	cluster := publicHealthCluster{
		Enabled: false,
		Primary: "",
		Nodes:   []string{},
	}

	serverStore := database.GetServerStore()
	if serverStore == nil || !serverStore.IsClusterPrimary() {
		return cluster
	}
	cluster.Enabled = true
	cluster.Primary = checks.clusterPrimary
	cluster.Nodes = append([]string{}, checks.clusterNodes...)
	cluster.Role = checks.clusterRole
	if cluster.Role == "" {
		cluster.Role = "member"
	}
	cluster.NodeCount = checks.nodeCount
	cluster.Status = "disconnected"
	if checks.cluster == "ok" {
		cluster.Status = "connected"
	}

	return cluster
}

// overlayHealth applies the PART 13 "Overlay Network Health" contract: status is
// one of disabled, starting, healthy or unavailable, and a disabled network has
// no check, no hostname and running=false.
func overlayHealth(enabled bool, status, hostname string) (bool, bool, string, string, string) {
	switch status {
	case "starting", "healthy", "unavailable":
	default:
		status = "disabled"
	}
	if !enabled || status == "disabled" {
		return false, false, "disabled", "", ""
	}
	running := status == "healthy"
	if !running {
		hostname = ""
	}
	check := "ok"
	if status == "unavailable" {
		check = "degraded"
	}
	return true, running, status, hostname, check
}

func getPublicTorStatus(cfg *config.AppConfig) (publicHealthTor, string) {
	if cfg == nil {
		cfg = config.GetGlobalConfig()
	}
	enabled, _, status, hostname := GetTorStatus()
	state := overlayLifecycleState(status, enabled, false)
	torMutex.RLock()
	if provider, ok := torStatusGetter.(interface{ LifecycleState() string }); ok {
		state = provider.LifecycleState()
	}
	torMutex.RUnlock()
	enabled, running, status, hostname, check := overlayHealth(enabled, status, hostname)
	if cfg == nil || !cfg.Server.Tor.Expose {
		hostname = ""
	}
	return publicHealthTor{Enabled: enabled, Running: running, State: state, Status: status, Hostname: hostname}, check
}

// getPublicI2PStatus reports the eepsite state per AI.md requirements and the
// PART 13 overlay contract. I2P is opt-in; a disabled network contributes no check.
func getPublicI2PStatus(cfg *config.AppConfig) (publicHealthI2P, string) {
	if cfg == nil {
		cfg = config.GetGlobalConfig()
	}
	enabled, _, status, provider, address := GetI2PStatus()
	state := overlayLifecycleState(status, enabled, false)
	i2pMutex.RLock()
	if lifecycleProvider, ok := i2pStatusGetter.(interface{ LifecycleState() string }); ok {
		state = lifecycleProvider.LifecycleState()
	}
	i2pMutex.RUnlock()
	enabled, running, status, address, check := overlayHealth(enabled, status, address)
	if cfg == nil || !cfg.Server.I2P.Expose {
		address = ""
	}
	if !enabled {
		provider = "none"
	}
	return publicHealthI2P{Enabled: enabled, Running: running, State: state, Status: status, Hostname: address, Provider: provider}, check
}

func overlayLifecycleState(status string, enabled, running bool) string {
	if !enabled || status == "disabled" {
		return "disabled"
	}
	if running || status == "healthy" {
		return "running"
	}
	if status == "starting" {
		return "starting"
	}
	if status == "unavailable" {
		return "error"
	}
	return "no_provider"
}

func getPublicStats(db *database.Store) publicHealthStats {
	stats := publicHealthStats{}

	_ = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log").Scan(&stats.RequestsTotal)
	// The cutoff is computed in Go and bound as canonical UTC text rather than
	// left to SQLite's datetime('now', '-24 hours'). Every producer of
	// audit_log.timestamp writes dbtime.FormatSQLTimestamp output, which
	// is fixed-width UTC, so a plain text comparison against a cutoff in the
	// same layout orders correctly - and unlike datetime(), it does not depend
	// on a SQLite-only function this project's other supported drivers
	// (PostgreSQL, MySQL) spell differently.
	cutoff := dbtime.FormatSQLTimestamp(time.Now().Add(-24 * time.Hour))
	_ = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log WHERE timestamp >= ?", cutoff).Scan(&stats.Requests24H)

	sessionCount, err := db.GetSessionCount()
	if err == nil {
		stats.ActiveConnections = sessionCount
	}

	return stats
}

func getMaintenanceMode(db *database.Store) bool {
	if db == nil {
		return false
	}
	if db.InMaintenance() {
		return true
	}
	if usersDB := database.GetUsersStore(); usersDB != nil && usersDB.InMaintenance() {
		return true
	}
	settingsModel := &models.SettingsModel{Store: db}
	return settingsModel.GetBool("maintenance.mode", false)
}

func clusterCheckFromStatus(status string) string {
	if status == "connected" {
		return "ok"
	}
	return "error"
}

func renderIndentedJSON(w http.ResponseWriter, status int, data interface{}) {
	payload, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("INTERNAL_ERROR: failed to render response\n"))
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(payload, '\n'))
}

// acceptsHTML reports whether the client explicitly asked for text/html.
func acceptsHTML(r *http.Request) bool {
	return acceptsExplicit(r.Header.Get("Accept"), "text/html")
}

// writeHealthText writes the flat text rendering of the shared health result.
func writeHealthText(w http.ResponseWriter, statusCode int, response publicHealthResponse) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(statusCode)
	_, _ = w.Write([]byte(formatPublicHealthText(response)))
}

func writeFrontendHealthText(w http.ResponseWriter, r *http.Request, statusCode int, response publicHealthResponse, uptime time.Duration) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(statusCode)
	_, _ = w.Write([]byte(formatFrontendHealthText(r, response, uptime)))
}

func formatFrontendHealthText(r *http.Request, health publicHealthResponse, uptime time.Duration) string {
	var out bytes.Buffer
	label := func(key string) string { return strings.TrimSuffix(strings.TrimSpace(Translate(r, key)), ":") }
	fmt.Fprintf(&out, "%s - %s\n\n", health.Project.Name, health.Project.Tagline)
	fmt.Fprintf(&out, "%s: %s\n", label("healthz.status_label"), Translate(r, healthStatusTranslationKey(health.Status)))
	fmt.Fprintf(&out, "%s: %s\n", label("admin.system.version_label"), health.Version)
	fmt.Fprintf(&out, "%s: %s (%s)\n", label("healthz.build_label"), health.Build.Commit, formatPublicHealthTimestamp(r, health.Build.Date))
	fmt.Fprintf(&out, "Go: %s\n", health.GoVersion)
	fmt.Fprintf(&out, "%s: %s\n", label("admin.system.uptime_label"), formatHumanUptime(uptime))
	fmt.Fprintf(&out, "%s: %s\n", label("admin.system.mode_label"), health.Mode)
	fmt.Fprintf(&out, "%s: %s\n\n", label("healthz.last_checked"), formatPublicHealthTimestamp(r, health.Timestamp))
	if health.Cluster.Enabled {
		fmt.Fprintf(&out, "Cluster: %s, %d nodes (%s)\n\n", health.Cluster.Status, health.Cluster.NodeCount, health.Cluster.Role)
	}
	fmt.Fprintln(&out, Translate(r, "health.section.features"))
	fmt.Fprintf(&out, "  %s: %s", label("healthz.tor_label"), health.Features.Tor.Status)
	if health.Features.Tor.Hostname != "" {
		fmt.Fprintf(&out, " - %s", health.Features.Tor.Hostname)
	}
	fmt.Fprintln(&out)
	fmt.Fprintf(&out, "  %s: %s", label("healthz.i2p_label"), health.Features.I2P.Status)
	if health.Features.I2P.Hostname != "" {
		fmt.Fprintf(&out, " - %s", health.Features.I2P.Hostname)
	}
	if health.Features.I2P.Provider != "" && health.Features.I2P.Provider != "none" {
		fmt.Fprintf(&out, " (%s)", health.Features.I2P.Provider)
	}
	fmt.Fprintln(&out)
	fmt.Fprintf(&out, "  %s: %s\n", label("healthz.geoip_label"), health.Features.GeoIP)
	state := Translate(r, "healthz.feature_disabled")
	if health.Features.MultiUser {
		state = Translate(r, "healthz.feature_enabled")
	}
	fmt.Fprintf(&out, "  %s: %s\n", label("healthz.multiuser_label"), state)
	if health.Features.Cache != nil {
		state := Translate(r, "healthz.cache_fallback_off")
		if health.Features.Cache.Fallback {
			state = Translate(r, "healthz.cache_fallback_on")
		}
		fmt.Fprintf(&out, "  %s: %s\n", label("healthz.cache_label"), state)
	}
	if health.Features.Database != nil {
		state := Translate(r, "healthz.database_fallback_off")
		if health.Features.Database.Fallback {
			state = Translate(r, "healthz.database_fallback_on")
		}
		fmt.Fprintf(&out, "  %s: %s\n", label("healthz.database_fallback_label"), state)
	}
	fmt.Fprintln(&out, "\n"+Translate(r, "health.section.checks"))
	for _, row := range healthCheckRows(r, health) {
		fmt.Fprintf(&out, "  %s: %s\n", row.Label, row.Text)
	}
	fmt.Fprintln(&out, "\n"+Translate(r, "health.section.stats"))
	fmt.Fprintf(&out, "  %s: %s\n", Translate(r, "healthz.total_requests_label"), formatHealthCount(health.Stats.RequestsTotal))
	fmt.Fprintf(&out, "  %s: %s\n", Translate(r, "healthz.requests_24h_label"), formatHealthCount(health.Stats.Requests24H))
	fmt.Fprintf(&out, "  %s: %s\n", Translate(r, "healthz.active_connections_label"), formatHealthCount(health.Stats.ActiveConnections))
	return out.String()
}

func formatHumanUptime(uptime time.Duration) string {
	days := int(uptime.Hours()) / 24
	hours := int(uptime.Hours()) % 24
	minutes := int(uptime.Minutes()) % 60
	if days > 0 {
		return fmt.Sprintf("%d days %d hours", days, hours)
	}
	if hours > 0 {
		return fmt.Sprintf("%d hours %d minutes", hours, minutes)
	}
	if minutes > 0 {
		return fmt.Sprintf("%d minutes", minutes)
	}
	return "less than a minute"
}

func wantsExplicitJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return acceptsExplicit(accept, "application/json") || r.URL.Query().Get("format") == "json"
}

func formatPublicHealthText(health publicHealthResponse) string {
	var out bytes.Buffer

	fmt.Fprintf(&out, "# 1. Project\n")
	fmt.Fprintf(&out, "project.name: %s\n", health.Project.Name)
	fmt.Fprintf(&out, "project.tagline: %s\n", health.Project.Tagline)
	fmt.Fprintf(&out, "project.description: %s\n\n", health.Project.Description)

	fmt.Fprintf(&out, "# 2. Status\n")
	fmt.Fprintf(&out, "status: %s\n", health.Status)
	fmt.Fprintf(&out, "pending_restart: %t\n", health.PendingRestart)
	if len(health.RestartReason) > 0 {
		fmt.Fprintf(&out, "restart_reason: %s\n", strings.Join(health.RestartReason, ", "))
	}
	if len(health.DegradedReasons) > 0 {
		fmt.Fprintf(&out, "degraded_reasons: %s\n", strings.Join(health.DegradedReasons, ", "))
	}
	fmt.Fprintf(&out, "\n")

	fmt.Fprintf(&out, "# 3. Version & Build\n")
	fmt.Fprintf(&out, "version: %s\n", health.Version)
	fmt.Fprintf(&out, "go_version: %s\n", health.GoVersion)
	fmt.Fprintf(&out, "build.commit: %s\n", health.Build.Commit)
	fmt.Fprintf(&out, "build.date: %s\n\n", health.Build.Date)

	fmt.Fprintf(&out, "# 4. Runtime\n")
	fmt.Fprintf(&out, "uptime: %s\n", health.Uptime)
	fmt.Fprintf(&out, "mode: %s\n", health.Mode)
	fmt.Fprintf(&out, "timestamp: %s\n", health.Timestamp)
	if health.PublicIPs != nil {
		fmt.Fprintf(&out, "public_ips.ipv4: %s\n", health.PublicIPs.IPv4)
		fmt.Fprintf(&out, "public_ips.ipv6: %s\n", health.PublicIPs.IPv6)
		fmt.Fprintf(&out, "public_ips.last_checked: %s\n", health.PublicIPs.LastChecked)
	}
	if health.Maintenance != nil {
		fmt.Fprintf(&out, "maintenance.reason: %s\n", health.Maintenance.Reason)
		fmt.Fprintf(&out, "maintenance.message: %s\n", health.Maintenance.Message)
	}
	fmt.Fprintf(&out, "\n")

	fmt.Fprintf(&out, "# 5. Cluster\n")
	fmt.Fprintf(&out, "cluster.enabled: %t\n", health.Cluster.Enabled)
	fmt.Fprintf(&out, "cluster.status: %s\n", health.Cluster.Status)
	fmt.Fprintf(&out, "cluster.primary: %s\n", health.Cluster.Primary)
	fmt.Fprintf(&out, "cluster.nodes: %s\n", strings.Join(health.Cluster.Nodes, ", "))
	fmt.Fprintf(&out, "cluster.node_count: %d\n", health.Cluster.NodeCount)
	fmt.Fprintf(&out, "cluster.role: %s\n", health.Cluster.Role)
	fmt.Fprintf(&out, "\n")

	fmt.Fprintf(&out, "# 6. Features\n")
	torState := health.Features.Tor.State
	if torState == "" {
		torState = overlayLifecycleState(health.Features.Tor.Status, health.Features.Tor.Enabled, health.Features.Tor.Running)
	}
	fmt.Fprintf(&out, "features.tor: %s", health.Features.Tor.Status)
	if health.Features.Tor.Hostname != "" {
		fmt.Fprintf(&out, " %s", health.Features.Tor.Hostname)
	}
	fmt.Fprintf(&out, " state=%s\n", torState)
	i2pState := health.Features.I2P.State
	if i2pState == "" {
		i2pState = overlayLifecycleState(health.Features.I2P.Status, health.Features.I2P.Enabled, health.Features.I2P.Running)
	}
	fmt.Fprintf(&out, "features.i2p: %s", health.Features.I2P.Status)
	if health.Features.I2P.Hostname != "" {
		fmt.Fprintf(&out, " %s", health.Features.I2P.Hostname)
	}
	fmt.Fprintf(&out, " provider=%s state=%s\n", health.Features.I2P.Provider, i2pState)
	fmt.Fprintf(&out, "features.geoip: %s\n", health.Features.GeoIP)
	if health.Features.Cache != nil {
		fmt.Fprintf(&out, "features.cache.fallback: %t\n", health.Features.Cache.Fallback)
	}
	if health.Features.Database != nil {
		fmt.Fprintf(&out, "features.database.fallback: %t\n", health.Features.Database.Fallback)
	}
	fmt.Fprintf(&out, "features.multi_user: %t\n\n", health.Features.MultiUser)

	fmt.Fprintf(&out, "# 7. Checks\n")
	fmt.Fprintf(&out, "checks.database: %s\n", health.Checks.Database)
	fmt.Fprintf(&out, "checks.cache: %s\n", health.Checks.Cache)
	fmt.Fprintf(&out, "checks.disk: %s\n", health.Checks.Disk)
	fmt.Fprintf(&out, "checks.scheduler: %s\n", health.Checks.Scheduler)
	if health.Checks.Cluster != "" {
		fmt.Fprintf(&out, "checks.cluster: %s\n", health.Checks.Cluster)
	}
	if health.Checks.Tor != "" {
		fmt.Fprintf(&out, "checks.tor: %s\n", health.Checks.Tor)
	}
	if health.Checks.I2P != "" {
		fmt.Fprintf(&out, "checks.i2p: %s\n", health.Checks.I2P)
	}
	for _, dataset := range health.Checks.Datasets {
		fmt.Fprintf(&out, "checks.%s: %s\n", dataset.Key, dataset.Status)
	}
	fmt.Fprintf(&out, "\n")

	fmt.Fprintf(&out, "# 8. Stats\n")
	fmt.Fprintf(&out, "stats.requests_total: %d\n", health.Stats.RequestsTotal)
	fmt.Fprintf(&out, "stats.requests_24h: %d\n", health.Stats.Requests24H)
	fmt.Fprintf(&out, "stats.active_connections: %d\n", health.Stats.ActiveConnections)

	return out.String() + "\n"
}

func publicHealthStatusClass(status string) string {
	switch status {
	case "healthy":
		return "status-ok"
	case "degraded", "restart_required":
		return "status-warning"
	default:
		return "status-error"
	}
}

func healthStatusTranslationKey(status string) string {
	switch status {
	case "healthy":
		return "health.status.healthy"
	case "degraded":
		return "health.status.degraded"
	case "restart_required":
		return "health.status.restart_required"
	case "maintenance":
		return "health.status.maintenance"
	case "shutting_down":
		return "health.status.shutting_down"
	default:
		return "health.status.unhealthy"
	}
}
