package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	clusterpkg "github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/server/middleware"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/health"
	"github.com/webappsgo/wthr/src/server/lifecycle"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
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

	// I2PStatusGetter interface for getting I2P eepsite status (AI.md PART 32.2)
	i2pStatusGetter I2PStatusProvider
	i2pMutex        sync.RWMutex

	// cacheStatusGetter reports reachability of an external cache backend
	cacheStatusGetter CacheStatusProvider
	cacheMutex        sync.RWMutex
	coreHealthMu      sync.RWMutex
	coreHealthCache   cachedCoreHealthChecks
)

type cachedCoreHealthChecks struct {
	database    string
	cache       string
	disk        string
	scheduler   string
	cluster     string
	nodeCount   int
	refreshedAt time.Time
}

const coreHealthRefreshInterval = 30 * time.Second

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
	if config.IsTruthy(settingString("server.cluster.enabled")) {
		checks.cluster = "ok"
		if db == nil || database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM server_nodes WHERE status IN ('online', 'active')").Scan(&checks.nodeCount) != nil || checks.nodeCount < 1 {
			checks.cluster = "error"
			checks.nodeCount = 1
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
// is always available per AI.md PART 12.
type CacheStatusProvider interface {
	IsCacheHealthy() bool
}

// SetCacheStatusProvider sets the global cache status provider
func SetCacheStatusProvider(provider CacheStatusProvider) {
	cacheMutex.Lock()
	defer cacheMutex.Unlock()
	cacheStatusGetter = provider
}

// getPublicCacheCheck returns the AI.md PART 13 cache check value ("ok" or "error")
func getPublicCacheCheck() string {
	cacheMutex.RLock()
	defer cacheMutex.RUnlock()
	if cacheStatusGetter == nil {
		return "ok"
	}
	if cacheStatusGetter.IsCacheHealthy() {
		return "ok"
	}
	return "error"
}

func settingString(key string) string {
	value, exists, err := config.ReadSetting(key)
	if err != nil || !exists {
		return ""
	}
	return fmt.Sprint(value)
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

// I2PStatusProvider is an interface for getting I2P eepsite status per AI.md PART 32.2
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

type publicHealthProject struct {
	Name        string `json:"name"`
	Tagline     string `json:"tagline"`
	Description string `json:"description"`
}

type publicHealthBuild struct {
	Commit string `json:"commit"`
	Date   string `json:"date"`
}

type publicHealthIPs struct {
	IPv4        string `json:"ipv4,omitempty"`
	IPv6        string `json:"ipv6,omitempty"`
	LastChecked string `json:"last_checked"`
}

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

type publicHealthCluster struct {
	Enabled   bool     `json:"enabled"`
	Status    string   `json:"status,omitempty"`
	Primary   string   `json:"primary,omitempty"`
	Nodes     []string `json:"nodes,omitempty"`
	NodeCount int      `json:"node_count,omitempty"`
	Role      string   `json:"role,omitempty"`
}

type publicHealthTor struct {
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
}

// publicHealthI2P mirrors AI.md PART 32.2 I2PInfo - opt-in, so it stays
// disabled unless features.i2p is turned on.
type publicHealthI2P struct {
	Enabled  bool   `json:"enabled"`
	Running  bool   `json:"running"`
	Status   string `json:"status"`
	Hostname string `json:"hostname"`
	Provider string `json:"provider"`
}

// publicHealthFeatures follows the AI.md PART 13 FeaturesInfo order: the
// non-negotiable features first (Tor, I2P, GeoIP), then the project-specific
// optional-PART features this project adopted.
type publicHealthFeatures struct {
	Tor       publicHealthTor       `json:"tor"`
	I2P       publicHealthI2P       `json:"i2p"`
	GeoIP     string                `json:"geoip"`
	MultiUser bool                  `json:"multi_user"`
	Database  *publicHealthDatabase `json:"database,omitempty"`
}

type publicHealthDatabase struct {
	Fallback bool `json:"fallback"`
}

func publicHealthDatabaseFeature(remotePrimary, degraded bool) *publicHealthDatabase {
	if !remotePrimary {
		return nil
	}
	return &publicHealthDatabase{Fallback: degraded}
}

type publicHealthChecks struct {
	Database  string `json:"database"`
	Cache     string `json:"cache"`
	Disk      string `json:"disk"`
	Scheduler string `json:"scheduler"`
	Cluster   string `json:"cluster,omitempty"`
	Tor       string `json:"tor,omitempty"`
	I2P       string `json:"i2p,omitempty"`

	// Datasets are the registered dataset and dependency checks (AI.md PART 13),
	// emitted after the core checks in registration order
	Datasets []publicDatasetCheck `json:"-"`
}

type publicDatasetCheck struct {
	Key    string
	Label  string
	Status string
}

// MarshalJSON emits the core checks first and the dataset checks after them in
// registration order, which a plain struct or map cannot guarantee.
func (c publicHealthChecks) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	add := func(key, value string) {
		if value == "" {
			return
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		k, _ := json.Marshal(key)
		v, _ := json.Marshal(value)
		out.Write(k)
		out.WriteByte(':')
		out.Write(v)
	}
	add("database", c.Database)
	add("cache", c.Cache)
	add("disk", c.Disk)
	add("scheduler", c.Scheduler)
	add("cluster", c.Cluster)
	add("tor", c.Tor)
	add("i2p", c.I2P)
	for _, d := range c.Datasets {
		add(d.Key, d.Status)
	}
	out.WriteByte('}')

	return out.Bytes(), nil
}

// datasetChecks returns the cached dataset checks with display labels from the
// health.check.{key} translation, falling back to a humanized key.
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
		label := res.Key
		translationKey := "health.check." + res.Key
		if instance != nil {
			label = instance.T(lang, translationKey)
		}
		if label == translationKey || label == res.Key {
			label = humanizeCheckKey(res.Key)
		}
		out = append(out, publicDatasetCheck{Key: res.Key, Label: label, Status: string(res.Status)})
	}

	return out
}

// humanizeCheckKey turns blocklist_ads into "Blocklist: ads".
func humanizeCheckKey(key string) string {
	kind, id, found := strings.Cut(key, "_")
	if !found {
		return strings.ToUpper(key[:1]) + key[1:]
	}

	return strings.ToUpper(kind[:1]) + kind[1:] + ": " + strings.ReplaceAll(id, "_", " ")
}

type publicHealthStats struct {
	RequestsTotal     int `json:"requests_total"`
	Requests24H       int `json:"requests_24h"`
	ActiveConnections int `json:"active_connections"`
}

type publicHealthMaintenance struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

type publicHealthResponse struct {
	Project         publicHealthProject `json:"project"`
	Status          string              `json:"status"`
	PendingRestart  bool                `json:"pending_restart,omitempty"`
	RestartReason   []string            `json:"restart_reason,omitempty"`
	DegradedReasons []string            `json:"degraded_reasons,omitempty"`

	Version     string                   `json:"version"`
	GoVersion   string                   `json:"go_version"`
	Build       publicHealthBuild        `json:"build"`
	Uptime      string                   `json:"uptime"`
	Mode        string                   `json:"mode"`
	Timestamp   string                   `json:"timestamp"`
	PublicIPs   *publicHealthIPs         `json:"public_ips,omitempty"`
	Cluster     publicHealthCluster      `json:"cluster"`
	Features    publicHealthFeatures     `json:"features"`
	Checks      publicHealthChecks       `json:"checks"`
	Stats       publicHealthStats        `json:"stats"`
	Maintenance *publicHealthMaintenance `json:"maintenance,omitempty"`
}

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
			middleware.RenderHTML(w, r, statusCode, "page/healthz.tmpl", util.TemplateData(r, map[string]interface{}{
				"title":               "Health Status",
				"page":                "healthz",
				"health":              response,
				"health_status_class": publicHealthStatusClass(response.Status),
				"health_status_text":  publicHealthStatusText(response.Status),
			}))
		}

		// AI.md PART 14 frontend chain: .txt > Accept: application/json (the bare
		// health JSON, identical to the API route) > our CLI > Accept: text/html >
		// Accept: text/plain > browser User-Agent > CLI/HTTP tool > default HTML
		switch {
		case hasTextExtension(r):
			writeHealthText(w, statusCode, response)
		case wantsExplicitJSON(r), isOurCLIClient(r):
			renderIndentedJSON(w, statusCode, response)
		case acceptsHTML(r):
			renderHealthHTML()
		case acceptsPlainText(r):
			writeHealthText(w, statusCode, response)
		case util.IsBrowser(r), isTextBrowser(r):
			renderHealthHTML()
		case isHTTPTool(r):
			writeHealthText(w, statusCode, response)
		default:
			renderHealthHTML()
		}
	}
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

	writeJSON(w, http.StatusOK, info)
}

// ServeLoadingPage renders the loading/initialization page
func ServeLoadingPage(w http.ResponseWriter, r *http.Request) {
	status := GetInitStatus()
	uptime := time.Since(status.Started)

	// AI.md PART 14: an explicit JSON request outranks the console banner that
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

	middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "component/loading.tmpl", util.TemplateData(r, map[string]interface{}{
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

		// AI.md PART 14 API chain: .txt extension > Accept: application/json >
		// Accept: text/plain > non-interactive client > default JSON
		if hasTextExtension(r) || (!wantsExplicitJSON(r) && (acceptsPlainText(r) || isHTTPTool(r))) {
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
		response.Mode = "maintenance"
		response.Maintenance = &publicHealthMaintenance{
			Reason:  "cluster_join",
			Message: "Waiting for this node to join the cluster",
		}
	case maintenanceMode:
		response.Status = "maintenance"
		response.Mode = "maintenance"
		response.Maintenance = &publicHealthMaintenance{
			Reason:  "maintenance_mode",
			Message: "Server is in maintenance mode",
		}
		statusCode = http.StatusServiceUnavailable
	case mirrorStatus.State == "maintenance" && !mirrorStatus.Synced:
		response.Status = "maintenance"
		response.Mode = "maintenance"
		response.Maintenance = &publicHealthMaintenance{Reason: "database_sync", Message: "Waiting for the remote database and a complete local mirror"}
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

	return statusCode, response
}

func probeHealthDatabase(db *database.Store) error {
	if db == nil {
		return fmt.Errorf("database is unavailable")
	}
	if db.IsSQLite() {
		return db.Probe(context.Background())
	}
	_, _, err := db.HealthCheck()
	return err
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
	schedulerStatus := getSchedulerStatus()
	status, _ := schedulerStatus["status"].(string)
	if status == "running" {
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

	clusterEnabled, exists, err := config.ReadSetting("server.cluster.enabled")
	if err != nil || !exists || !config.IsTruthy(fmt.Sprint(clusterEnabled)) {
		return cluster
	}

	hostInfo := util.GetHostInfo(r)
	cluster.Enabled = true
	cluster.Primary = hostInfo.FullHost
	cluster.Nodes = []string{hostInfo.FullHost}
	cluster.Role = "member"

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

func getPublicTorStatus(_ *config.AppConfig) (publicHealthTor, string) {
	enabled, _, status, hostname := GetTorStatus()
	enabled, running, status, hostname, check := overlayHealth(enabled, status, hostname)
	return publicHealthTor{Enabled: enabled, Running: running, Status: status, Hostname: hostname}, check
}

// getPublicI2PStatus reports the eepsite state per AI.md PART 32.2 and the
// PART 13 overlay contract. I2P is opt-in; a disabled network contributes no check.
func getPublicI2PStatus(_ *config.AppConfig) (publicHealthI2P, string) {
	enabled, _, status, provider, address := GetI2PStatus()
	enabled, running, status, address, check := overlayHealth(enabled, status, address)
	if !enabled {
		provider = "none"
	}
	return publicHealthI2P{Enabled: enabled, Running: running, Status: status, Hostname: address, Provider: provider}, check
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
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// writeHealthText writes the flat text rendering of the shared health result.
func writeHealthText(w http.ResponseWriter, statusCode int, response publicHealthResponse) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(statusCode)
	_, _ = w.Write([]byte(formatPublicHealthText(response)))
}

func wantsExplicitJSON(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return strings.Contains(accept, "application/json") || r.URL.Query().Get("format") == "json"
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
	fmt.Fprintf(&out, "features.tor.enabled: %t\n", health.Features.Tor.Enabled)
	fmt.Fprintf(&out, "features.tor.running: %t\n", health.Features.Tor.Running)
	fmt.Fprintf(&out, "features.tor.status: %s\n", health.Features.Tor.Status)
	fmt.Fprintf(&out, "features.tor.hostname: %s\n", health.Features.Tor.Hostname)
	fmt.Fprintf(&out, "features.i2p.enabled: %t\n", health.Features.I2P.Enabled)
	fmt.Fprintf(&out, "features.i2p.running: %t\n", health.Features.I2P.Running)
	fmt.Fprintf(&out, "features.i2p.status: %s\n", health.Features.I2P.Status)
	fmt.Fprintf(&out, "features.i2p.hostname: %s\n", health.Features.I2P.Hostname)
	fmt.Fprintf(&out, "features.i2p.provider: %s\n", health.Features.I2P.Provider)
	fmt.Fprintf(&out, "features.geoip: %s\n", health.Features.GeoIP)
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

func publicHealthStatusText(status string) string {
	switch status {
	case "healthy":
		return "All Systems Operational"
	case "degraded":
		return "Degraded Performance"
	case "restart_required":
		return "Restart Required"
	case "maintenance":
		return "Maintenance in Progress"
	case "shutting_down":
		return "Shutting Down"
	default:
		return "Systems Unhealthy"
	}
}
