package app

// Weather application startup and server implementation.
// Per AI.md: Swagger annotations moved to src/swagger/annotations.go

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/pprof"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/webappsgo/wthr/src/backup"
	"github.com/webappsgo/wthr/src/cli"
	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/common/httputil"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/database/replication"
	appgraphql "github.com/webappsgo/wthr/src/graphql"
	"github.com/webappsgo/wthr/src/mcp"
	"github.com/webappsgo/wthr/src/mode"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/scheduler"
	"github.com/webappsgo/wthr/src/secret"
	"github.com/webappsgo/wthr/src/server"
	serverbanner "github.com/webappsgo/wthr/src/server/banner"
	"github.com/webappsgo/wthr/src/server/buildstamp"
	"github.com/webappsgo/wthr/src/server/handler"
	"github.com/webappsgo/wthr/src/server/health"
	"github.com/webappsgo/wthr/src/server/lifecycle"
	"github.com/webappsgo/wthr/src/server/metric"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/pwa"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	appsignal "github.com/webappsgo/wthr/src/signal"
	"github.com/webappsgo/wthr/src/ssl"
	"github.com/webappsgo/wthr/src/updater"
	"github.com/webappsgo/wthr/src/util"

	"golang.org/x/term"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// getDefaultListenAddress auto-detects IPv6 support and returns dual-stack (::) or IPv4-only (0.0.0.0)
func getDefaultListenAddress() string {
	// Try to listen on dual-stack IPv6
	listener, err := net.Listen("tcp", "[::]:0")
	if err == nil {
		if closeErr := listener.Close(); closeErr != nil {
			log.Printf("WARNING: failed to close IPv6 probe listener: %v", closeErr)
		}
		// IPv6 dual-stack supported (includes IPv4)
		return "::"
	}

	// Fallback to IPv4 only
	return "0.0.0.0"
}

func overlayURL(scheme, address string) string {
	address = strings.TrimSpace(address)
	if address == "" {
		return ""
	}
	if strings.HasPrefix(address, "http://") || strings.HasPrefix(address, "https://") {
		return address
	}
	return scheme + "://" + address
}

// writeJSON writes v as a JSON response body with the given status code.
// Local mirror of the unexported helper in src/server/handler/response.go —
// the app package can't import an unexported cross-package function.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeText writes a plain-text response body with the given status code.
// Local mirror of the unexported helper in src/server/handler/response.go.
func writeText(w http.ResponseWriter, status int, format string, args ...interface{}) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, format, args...)
}

type infrastructureAlertMailer interface {
	IsEnabled() bool
	SendEmail(to, subject, body string) error
}

// sendInfrastructureAlert emails all active Server Admins using the named
// editable email template. It is a no-op when SMTP email notifications are off.
func sendInfrastructureAlert(smtp infrastructureAlertMailer, usersStore *database.Store, templateName string, values map[string]any) error {
	if smtp == nil || !smtp.IsEnabled() {
		return nil
	}
	admins, err := (&model.AdminModel{Store: usersStore}).GetAll()
	if err != nil {
		return fmt.Errorf("load Server Admins for %s alert: %w", templateName, err)
	}
	for _, admin := range admins {
		if !admin.IsActive || strings.TrimSpace(admin.Email) == "" {
			continue
		}
		preferences := getAdminEmailPreferences(usersStore, admin.ID)
		if !preferences.EmailNotifications {
			continue
		}
		emailValues := make(map[string]any, len(values)+1)
		for key, value := range values {
			emailValues[key] = value
		}
		if _, exists := emailValues["app_name"]; !exists {
			appName := "Weather"
			if translations := i18n.GetGlobalI18n(); translations != nil {
				if translated := translations.T(preferences.Language, "app.name"); translated != "app.name" {
					appName = translated
				}
			}
			emailValues["app_name"] = appName
		}
		subject, body, err := service.RenderEmailTemplate(templateName, preferences.Language, emailValues)
		if err != nil {
			return fmt.Errorf("render %s alert email: %w", templateName, err)
		}
		if err := smtp.SendEmail(admin.Email, subject, body); err != nil {
			return fmt.Errorf("send %s alert to Server Admin: %w", templateName, err)
		}
	}
	return nil
}

func relayUpdateEvents(dataDir string, appLogger interface {
	Audit(string, string, string, string, string, string, string, bool, string)
}, smtp infrastructureAlertMailer, usersStore *database.Store, notifications *service.NotificationService) error {
	events, err := updater.PendingEvents(dataDir)
	if err != nil {
		return err
	}
	if len(events) == 0 {
		return nil
	}
	admins, err := (&model.AdminModel{Store: usersStore}).GetAll()
	if err != nil {
		return err
	}
	for _, event := range events {
		appLogger.Audit("system", event.Type, "update", event.PreviousVersion, event.AttemptedVersion, "", "", true, event.Reason)
		title, kind := "Update installed", model.NotificationTypeSuccess
		if event.Type != "update.installed" {
			title, kind = "Update failed", model.NotificationTypeError
		}
		message := fmt.Sprintf("Previous version: %s; attempted version: %s", event.PreviousVersion, event.AttemptedVersion)
		if event.FailureStage != "" {
			message += "; stage: " + event.FailureStage
		}
		if event.Reason != "" {
			message += "; reason: " + event.Reason
		}
		for _, admin := range admins {
			if !admin.IsActive {
				continue
			}
			_, notifyErr := notifications.SendAdminNotification(int(admin.ID), kind, model.NotificationDisplayCenter, title, message, nil)
			if notifyErr != nil {
				appLogger.Audit("system", "update.notification_failed", "update", "", event.AttemptedVersion, "", "", false, "admin notification delivery failed")
			}
		}
		if event.Type == "update.failed" || event.Type == "update.rolled_back" {
			values := map[string]any{"previous_version": event.PreviousVersion, "attempted_version": event.AttemptedVersion, "failure_stage": event.FailureStage, "reason": event.Reason, "project_name": "wthr"}
			if err := sendInfrastructureAlert(smtp, usersStore, "update_failed", values); err != nil {
				return err
			}
		}
	}
	return updater.AcknowledgeEvents(dataDir)
}

func getAdminEmailPreferences(store *database.Store, adminID int64) model.AdminPreferences {
	preferences := model.AdminPreferences{Language: "en", EmailNotifications: true}
	if store == nil {
		return preferences
	}
	ctx, cancel := context.WithTimeout(context.Background(), database.TimeoutSimpleSelect)
	defer cancel()
	reader, err := store.Read(ctx)
	if err != nil {
		return preferences
	}
	defer func() { _ = reader.Close() }()
	var encoded string
	if err := reader.QueryRowContext(ctx, "SELECT preferences FROM admin_preferences WHERE admin_id = ?", adminID).Scan(&encoded); err != nil {
		return preferences
	}
	var stored struct {
		Language           string `json:"language"`
		EmailNotifications *bool  `json:"email_notifications"`
	}
	if err := json.Unmarshal([]byte(encoded), &stored); err != nil {
		return preferences
	}
	if stored.Language != "" {
		preferences.Language = stored.Language
	}
	if stored.EmailNotifications != nil {
		preferences.EmailNotifications = *stored.EmailNotifications
	}
	return preferences
}

func redactDatabaseError(err error, cfg config.DatabaseConfig) string {
	if err == nil {
		return "unknown database error"
	}
	message := err.Error()
	for _, secret := range []string{cfg.URL, cfg.Password, cfg.Username} {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "[redacted]")
		}
	}
	return message
}

func humanReadableBytes(value int64) string {
	const unit = 1024
	if value < unit {
		return fmt.Sprintf("%d B", value)
	}
	amount := float64(value)
	exponent := 0
	for amount >= unit && exponent < 5 {
		amount /= unit
		exponent++
	}
	return fmt.Sprintf("%.1f %s", amount, []string{"", "KiB", "MiB", "GiB", "TiB", "PiB"}[exponent])
}

type infrastructureAlertState struct {
	first    time.Time
	failures int
	lastSent time.Time
	active   bool
}

func (s *infrastructureAlertState) RecordFailure(now time.Time, threshold int, repeat time.Duration) bool {
	if s.failures == 0 {
		s.first = now
	}
	s.failures++
	return s.failures >= threshold && (!s.active || now.Sub(s.lastSent) >= repeat)
}

func (s *infrastructureAlertState) MarkSent(now time.Time) {
	s.active = true
	s.lastSent = now
}

func (s *infrastructureAlertState) Recover() bool {
	hadFailures := s.failures > 0
	*s = infrastructureAlertState{}
	return hadFailures
}

func diskAlertRecovered(usedPercent, thresholdPercent int) bool {
	return usedPercent <= thresholdPercent-5
}

func diskAlertDue(usedPercent, thresholdPercent int, lastSent, now time.Time, repeat time.Duration) bool {
	return usedPercent >= thresholdPercent && (lastSent.IsZero() || now.Sub(lastSent) >= repeat)
}

func validCLIBinaryName(name, projectName string) bool {
	if name == "" || filepath.Base(name) != name {
		return false
	}
	for _, platform := range []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64", "windows-arm64", "freebsd-amd64", "freebsd-arm64"} {
		candidate := projectName + "-cli-" + platform
		if name == candidate || strings.HasPrefix(platform, "windows-") && name == candidate+".exe" {
			return true
		}
	}
	return false
}

func discoverCLIVersions(binaryDir, projectName string) map[string]config.UpdateVersion {
	versions := make(map[string]config.UpdateVersion)
	version, err := readCLIVersion(filepath.Join(binaryDir, "version.txt"))
	if err != nil {
		return versions
	}
	checksums, err := readCLIChecksums(filepath.Join(binaryDir, "sha256.txt"))
	if err != nil {
		return versions
	}
	platforms := []string{"linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64", "windows-arm64", "freebsd-amd64", "freebsd-arm64"}
	for _, platform := range platforms {
		name := projectName + "-cli-" + platform
		if strings.HasPrefix(platform, "windows-") {
			name += ".exe"
		}
		if !validCLIBinaryName(name, projectName) {
			continue
		}
		binaryPath, err := middleware.SafeFilePath(binaryDir, name)
		if err != nil {
			continue
		}
		info, err := os.Lstat(binaryPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		file, err := os.Open(binaryPath)
		if err != nil {
			continue
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(hasher, file)
		closeErr := file.Close()
		if copyErr != nil || closeErr != nil {
			continue
		}
		actual := hex.EncodeToString(hasher.Sum(nil))
		if expected := checksums[name]; expected == "" || !strings.EqualFold(expected, actual) {
			log.Printf("WARN CLI binary %q is not published because its SHA-256 does not match sha256.txt", name)
			continue
		}
		versions[platform] = config.UpdateVersion{Version: version, SHA256: actual}
	}
	return versions
}

func readCLIVersion(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) > 1024 {
		return "", fmt.Errorf("CLI version metadata exceeds 1024 bytes")
	}
	version := strings.TrimSpace(string(data))
	if version == "" || strings.ContainsAny(version, "\r\n\x00") {
		return "", fmt.Errorf("CLI version metadata is invalid")
	}
	return version, nil
}

func readCLIChecksums(path string) (map[string]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) > 1<<20 {
		return nil, fmt.Errorf("CLI checksum metadata exceeds 1048576 bytes")
	}
	checksums := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || len(fields[0]) != sha256.Size*2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if filepath.Base(name) != name {
			continue
		}
		if _, err := hex.DecodeString(fields[0]); err != nil {
			continue
		}
		checksums[name] = fields[0]
	}
	return checksums, nil
}

func cliBinaryDirectory(configured, dataDir string) string {
	if strings.TrimSpace(configured) == "" {
		return filepath.Join(dataDir, "cli")
	}
	return paths.ResolvePath(configured)
}

func cacheContextMiddleware(cacheManager *service.CacheManager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "cache", cacheManager)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func runtimeCacheConfigForMode(cfg *config.AppConfig, clusterEnabled bool) (config.CacheConfig, bool) {
	if cfg == nil {
		return config.DefaultCacheConfig(), false
	}
	cacheConfig := cfg.Server.Cache
	backend := strings.ToLower(strings.TrimSpace(cacheConfig.Type))
	if config.RequiresSharedCache(cfg, clusterEnabled) && backend != "redis" && backend != "valkey" {
		cacheConfig.Type = "unavailable"
		return cacheConfig, true
	}
	return cacheConfig, false
}

// startupTranslate resolves a translation key for startup banner output.
// i18n is initialized partway through main, so early first-run lines can reach
// this helper before the global instance exists; it then returns fallback.
// AI.md PART 31 requires every human-readable server output string to be
// translatable, with a silent English fallback.
func startupTranslate(key, fallback string) string {
	inst := i18n.GetGlobalI18n()
	if inst == nil {
		return fallback
	}
	text := inst.T(inst.GetDefaultLanguage(), key)
	if text == key {
		return fallback
	}
	return text
}

// registerHealthRoutes mounts the canonical health routes per AI.md PART 13
// /server/healthz is the canonical content-negotiated route; its API counterpart
// includes the explicit .txt form and /api/healthz unversioned alias.
// The root /healthz alias is mounted only when server.healthz.root.enabled is true.
// Aliases are always direct handler mappings, never redirects
func registerHealthRoutes(r chi.Router, apiPath string, rootAliasEnabled bool, frontend, api http.HandlerFunc) {
	// AI.md PART 12: health traffic has its own budget, separate from the
	// read bucket, so health checks never consume the API read allowance.
	withHealthLimit := middleware.HealthRateLimitMiddleware()
	r.With(withHealthLimit).Get("/server/healthz", frontend)
	r.With(withHealthLimit).Get(apiPath+"/server/healthz", api)
	r.With(withHealthLimit).Get(apiPath+"/server/healthz.txt", api)
	r.With(withHealthLimit).Get("/api/healthz", api)
	if rootAliasEnabled {
		r.With(withHealthLimit).Get("/healthz", frontend)
	}
}

var (
	errAdminProfileTokenPassword = errors.New("admin profile token password verification failed")
	errAdminProfileTokenTOTP     = errors.New("admin profile token TOTP verification failed")
)

func verifyAdminProfileTokenProof(store *database.Store, adminID int64, currentPassword, totpCode string) error {
	admin, err := (&model.AdminModel{Store: store}).GetByID(adminID)
	if err != nil {
		return fmt.Errorf("load admin for profile token proof: %w", err)
	}
	validPassword, err := model.VerifyPassword(currentPassword, admin.PasswordHash)
	if err != nil || !validPassword || strings.TrimSpace(currentPassword) == "" {
		return errAdminProfileTokenPassword
	}
	status, err := model.AdminTOTPStatusFor(store, adminID)
	if err != nil {
		return fmt.Errorf("load admin TOTP status: %w", err)
	}
	if status.Enabled {
		if strings.TrimSpace(totpCode) == "" {
			return errAdminProfileTokenTOTP
		}
		validTOTP, verifyErr := model.VerifyAdminTOTP(store, adminID, totpCode, false)
		if verifyErr != nil || !validTOTP {
			return errAdminProfileTokenTOTP
		}
	}
	return nil
}

// registerMetricsRoutes mounts the canonical metrics routes per AI.md PART 21
// /server/metrics is the canonical route and defaults to the prometheus service,
// /server/metrics/{service} selects prometheus, grafana, or loki, the API paths
// mount the SAME handler, and the root /metrics alias is mounted only when
// server.metrics.root.enabled is true
// Aliases are always direct handler mappings, never redirects
func registerMetricsRoutes(r chi.Router, apiPath string, rootAliasEnabled bool, serve http.HandlerFunc) {
	r.Get("/server/metrics", serve)
	r.Get("/server/metrics/{service}", serve)
	r.Get(apiPath+"/server/metrics", serve)
	r.Get(apiPath+"/server/metrics/{service}", serve)
	r.Get("/api/metrics", serve)
	r.Get("/api/metrics/{service}", serve)
	if rootAliasEnabled {
		r.Get("/metrics", serve)
		r.Get("/metrics/{service}", serve)
	}
}

// registerAdminMetricsAPIRoutes mounts the metrics settings contract and its
// inspection endpoints under the authenticated admin API prefix.
func registerAdminMetricsAPIRoutes(adminAPI chi.Router, metrics *handler.AdminMetricsHandler) {
	adminAPI.Get("/metrics", metrics.GetMetricsSettings)
	adminAPI.Patch("/metrics", metrics.UpdateMetricsSettings)
	adminAPI.Get("/metrics/stats", metrics.GetMetricsStats)
	adminAPI.Get("/metrics/list", metrics.ListRegisteredMetrics)
	adminAPI.Get("/metrics/export", metrics.ExportMetrics)
}

// registerGraphQLRoutes mounts the GraphQL surfaces of AI.md PART 14: the GraphiQL UI at
// /server/docs/graphql, and the query endpoint at /api/{api_version}/server/graphql with its
// /api/graphql alias. The alias mounts the SAME handler - an alias is never a redirect.
func registerGraphQLRoutes(r chi.Router, apiPath string, query, playground, assets http.HandlerFunc) {
	r.Get("/server/docs/graphql", interactiveDocsPage("page/docs_graphql.tmpl", "api.docs_graphql_title", "api.docs_graphql_desc", "/server/docs/graphql/ui", apiPath+"/server/graphql"))
	r.Get("/server/docs/graphql/ui", playground)
	// Locally embedded playground assets (React/GraphiQL/theme/init script) -
	// never loaded from a CDN, see src/graphql/playground.go.
	r.Get("/server/docs/graphql/assets/*", assets)
	r.Post(apiPath+"/server/graphql", query)
	r.Get(apiPath+"/server/graphql", query)
	r.Post("/api/graphql", query)
	r.Get("/api/graphql", query)
}

// registerSwaggerRoutes mounts the OpenAPI surfaces of AI.md PART 14: the Swagger UI at
// /server/docs/swagger, and the JSON spec at /api/{api_version}/server/swagger with its
// /api/swagger alias served by the same handler.
func registerSwaggerRoutes(r chi.Router, apiPath string, spec, ui http.HandlerFunc) {
	r.Get("/server/docs/swagger", interactiveDocsPage("page/docs_swagger.tmpl", "api.docs_swagger_title", "api.docs_swagger_desc", "/server/docs/swagger/index.html", apiPath+"/server/swagger"))
	r.Get("/server/docs/swagger/*", ui)
	r.Get(apiPath+"/server/swagger", spec)
	r.Get("/api/swagger", spec)
}

// registerAPIRoot exposes the endpoint catalog at the versioned API root.
func registerAPIRoot(api chi.Router, apiVersion, apiPath, adminAPIPath string) {
	api.Get("/", func(w http.ResponseWriter, r *http.Request) {
		hostInfo := util.GetHostInfo(r)
		apiBase := hostInfo.FullHost + apiPath
		adminBase := hostInfo.FullHost + adminAPIPath
		handler.RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{
			"version": apiVersion,
			"endpoints": []string{
				apiBase + "/users",
				apiBase + "/locations",
				apiBase + "/users/notifications",
				adminBase,
				apiBase + "/weather",
				apiBase + "/weather/{location}",
				apiBase + "/forecasts",
				apiBase + "/forecasts/{location}",
				apiBase + "/ip",
				apiBase + "/locations",
				apiBase + "/docs",
				apiBase + "/blocklist",
				apiBase + "/earthquakes",
				apiBase + "/severe-weather",
				apiBase + "/moon",
			},
			"documentation": hostInfo.FullHost + "/docs",
		})
	})
}

// interactiveDocsPage renders the project's shared page shell around a local API tool.
func interactiveDocsPage(templateName, titleKey, descriptionKey, toolPath, plainPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := util.TemplateData(r, map[string]interface{}{
			"title":       handler.Translate(r, titleKey),
			"description": handler.Translate(r, descriptionKey),
			"tool_path":   toolPath,
			"plain_path":  plainPath,
		})
		middleware.RenderHTML(w, r, http.StatusOK, templateName, data)
	}
}

// restartRequested is signalled by the admin restart endpoint; the signal loop then runs
// the graceful shutdown and the deferred restart in main re-executes the binary.
var restartRequested = make(chan struct{}, 1)

// exitRestart is the exit status that asks a supervisor to start the server again.
const exitRestart = 75

// restartPending records that the shutdown in progress is a restart.
var restartPending atomic.Bool

var serverProcessExit = os.Exit

type appExit struct{ code int }

// ExitError carries the process status selected by startup or a CLI operation.
type ExitError struct{ Code int }

func (e *ExitError) Error() string {
	return fmt.Sprintf("application exited with status %d", e.Code)
}

type serverRunHooks struct {
	exitProcess    func(int)
	parseCLI       func(*cli.CLI, []string) error
	runRootPhase   func(*util.DirectoryPaths, util.StartupPorts, string)
	serviceStop    <-chan struct{}
	installSignals bool
	ctx            context.Context
	cfg            *config.ServerConfig
	listener       net.Listener
	ready          chan<- struct{}
}

var runServerWithHooksRunner = runServerWithHooks

// Run starts the application and returns after graceful shutdown.
func Run(ctx context.Context, cfg *config.ServerConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg == nil {
		return fmt.Errorf("runtime configuration is required")
	}
	setBuildMetadata(cfg.Runtime.Build)
	var serviceErr error
	runApplication := func() { serviceErr = run(ctx, cfg, nil, nil) }
	if runAsWindowsService(runApplication) {
		return serviceErr
	}
	return run(ctx, cfg, nil, nil)
}

func runServer() {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		log.Printf("Failed to parse CLI: %v", err)
		os.Exit(64)
	}
	_ = Run(context.Background(), cfg)
}

// run starts the application with injectable lifecycle dependencies.
func run(ctx context.Context, cfg *config.ServerConfig, listener net.Listener, ready chan<- struct{}) (runErr error) {
	if cfg == nil {
		return fmt.Errorf("runtime configuration is required")
	}
	defer func() {
		if value := recover(); value != nil {
			if exited, ok := value.(appExit); ok {
				if exited.code != 0 {
					runErr = &ExitError{Code: exited.code}
				}
				return
			}
			panic(value)
		}
	}()
	handler.SetUpdateRestartHandler(func() {
		restartPending.Store(true)
		select {
		case restartRequested <- struct{}{}:
		default:
		}
	})
	runServerWithHooksRunner(serverRunHooks{
		exitProcess:    func(code int) { panic(appExit{code: code}) },
		runRootPhase:   runRootPhase,
		serviceStop:    serviceStopRequested,
		installSignals: true,
		ctx:            ctx,
		cfg:            cfg,
		listener:       listener,
		ready:          ready,
	})
	return nil
}

func runServerWithHooks(hooks serverRunHooks) {
	startTime := time.Now()
	if hooks.exitProcess == nil {
		hooks.exitProcess = serverProcessExit
	}
	if hooks.runRootPhase == nil {
		hooks.runRootPhase = runRootPhase
	}
	if hooks.parseCLI == nil {
		hooks.parseCLI = func(instance *cli.CLI, args []string) error { return instance.Parse(args) }
	}
	if hooks.serviceStop == nil {
		hooks.serviceStop = serviceStopRequested
	}
	// Registered first so it runs last, after every other deferred cleanup
	defer func() {
		if restartPending.Load() {
			// Under a service manager or container runtime the supervisor does the restart: a
			// non-zero exit (75, EX_TEMPFAIL) makes systemd Restart=on-failure, OpenRC and
			// container restart policies start a fresh process with the right privileges.
			// A manually started server re-executes itself instead.
			if util.DetectServiceManager() != "manual" {
				hooks.exitProcess(exitRestart)
			}
			if err := appsignal.RestartProcess(); err != nil {
				log.Printf("Restart failed: %v", err)
				hooks.exitProcess(1)
			}
		}
	}()
	buildstamp.Set(Version, CommitID)
	clusterInstanceID, err := handler.NewClusterInstanceID()
	if err != nil {
		log.Printf("Unable to initialize cluster instance identity: %v", err)
	}
	// Initialize CLI
	cliInstance := cli.NewCLI()

	// Set version information
	cli.Version = Version
	cli.BuildDate = BuildDate
	cli.BuildEpoch = BuildEpoch
	cli.CommitID = CommitID

	// Register CLI commands
	cliInstance.RegisterCommand(&cli.Command{
		Name:        "service",
		Description: "Service management operations",
		Privileged:  true,
		Handler:     cli.ServiceCommand,
	})

	cliInstance.RegisterCommand(&cli.Command{
		Name:        "maintenance",
		Description: "Maintenance operations",
		Privileged:  false,
		Handler:     cli.MaintenanceCommand,
	})

	cliInstance.RegisterCommand(&cli.Command{
		Name:        "update",
		Description: "Update operations",
		Privileged:  false,
		Handler:     cli.UpdateCommand,
	})

	// Parse CLI arguments
	if hooks.ctx == nil {
		hooks.ctx = context.Background()
	}
	if hooks.cfg == nil {
		if err := hooks.parseCLI(cliInstance, os.Args[1:]); err != nil {
			log.Printf("Failed to parse CLI: %v", err)
			hooks.exitProcess(64)
		}
		if os.Getenv("CLI_COMMAND_HANDLED") == "1" {
			hooks.exitProcess(0)
		}
		var err error
		hooks.cfg, err = config.Load(os.Args[1:])
		if err != nil {
			log.Printf("Failed to parse CLI: %v", err)
			hooks.exitProcess(64)
		}
	} else if err := cliInstance.ExecuteOptions(hooks.cfg.Runtime.CLI); err != nil {
		// Bad CLI usage (AI.md PART 8: exit code 64 = usage error).
		log.Printf("Failed to parse CLI: %v", err)
		hooks.exitProcess(64)
	}
	if os.Getenv("CLI_COMMAND_HANDLED") == "1" {
		hooks.exitProcess(0)
	}

	// Check if this is a command that exits (handled by CLI package)
	// Commands like --help, --version are handled internally

	// Handle healthcheck flag (for Docker HEALTHCHECK)
	if os.Getenv("CLI_HEALTHCHECK_FLAG") == "1" {
		port := os.Getenv("PORT")
		if port == "" {
			port = "80"
		}
		// AI.md PART 13: /server/healthz is the canonical route (root /healthz is optional);
		// the check tries HTTP and HTTPS on every configured port
		if !runHealthCheck(port) {
			hooks.exitProcess(1)
		}
		hooks.exitProcess(0)
	}

	// Initialize mode from environment variables (AI.md PART 6)
	// Handles MODE and DEBUG environment variables (set by CLI or directly)
	mode.FromEnv()

	// Initialize Prometheus metrics (AI.md PART 21 - NON-NEGOTIABLE)
	metric.InitMetricsAppInfo(Version, CommitID, BuildDate)

	// Get OS-appropriate directory paths
	dirPaths := hooks.cfg.Runtime.Paths
	if dirPaths == nil {
		dirPaths, err = paths.GetAppDirectories()
	}
	if err != nil {
		// Config/path resolution failure (AI.md PART 8: exit code 2).
		log.Printf("Failed to determine directory paths: %v", err)
		hooks.exitProcess(2)
	}

	// Apply environment variable overrides (set by CLI or directly)
	// AI.md PART 7: Permissions - root: 0755, user: 0700
	dirPerm := os.FileMode(0700)
	if os.Geteuid() == 0 {
		dirPerm = 0755
	}

	envDataDir := os.Getenv("DATA_DIR")
	if envDataDir != "" {
		// CLI override for data directory
		if info, err := os.Stat(envDataDir); err == nil {
			if !info.IsDir() {
				if err := os.Remove(envDataDir); err != nil {
					// Config-directed path (DATA_DIR) unusable (AI.md PART 8: exit code 2).
					log.Printf("Failed to remove file at %s: %v", envDataDir, err)
					hooks.exitProcess(2)
				}
			}
		}
		if err := os.MkdirAll(envDataDir, dirPerm); err != nil {
			// Config-directed path (DATA_DIR) unusable (AI.md PART 8: exit code 2).
			log.Printf("Failed to create data directory %s: %v", envDataDir, err)
			hooks.exitProcess(2)
		}
		dirPaths.Data = envDataDir
	}

	envConfigDir := os.Getenv("CONFIG_DIR")
	if envConfigDir != "" {
		// CLI override for config directory
		if info, err := os.Stat(envConfigDir); err == nil {
			if !info.IsDir() {
				if err := os.Remove(envConfigDir); err != nil {
					// Config-directed path (CONFIG_DIR) unusable (AI.md PART 8: exit code 2).
					log.Printf("Failed to remove file at %s: %v", envConfigDir, err)
					hooks.exitProcess(2)
				}
			}
		}
		if err := os.MkdirAll(envConfigDir, dirPerm); err != nil {
			// Config-directed path (CONFIG_DIR) unusable (AI.md PART 8: exit code 2).
			log.Printf("Failed to create config directory %s: %v", envConfigDir, err)
			hooks.exitProcess(2)
		}
		dirPaths.Config = envConfigDir
	}

	envLogDir := os.Getenv("LOG_DIR")
	if envLogDir != "" {
		dirPaths.Log = envLogDir
	}

	// Create all required directories
	if err := paths.CreateDirectories(dirPaths); err != nil {
		// Config-directed paths unusable (AI.md PART 8: exit code 2).
		log.Printf("Failed to create directories: %v", err)
		hooks.exitProcess(2)
	}

	// AI.md PART 8 step 8d: every private path is owner-only before server.yml is read
	// and before any child process is spawned; a wrong mode is fixed, not reported
	if err := util.EnforcePrivatePaths(dirPaths.Config, dirPaths.Data); err != nil {
		// Config-directed path unusable (AI.md PART 8: exit code 2).
		log.Printf("Failed to make the private paths private: %v", err)
		fmt.Fprintf(os.Stderr, "%v\n", err)
		hooks.exitProcess(2)
	}
	cluster.SetJoinClientVersion(Version)
	if err := cluster.JoinFromEnvironment(dirPaths.Config, dirPaths.Log); err != nil {
		log.Printf("Cluster enrollment failed: %v", err)
		hooks.exitProcess(3)
	}

	// AI.md PART 8 step 8e reads only listener and daemon settings from the
	// merged server.yml and yaml.d view, before secrets or other config values.
	startupSettings := config.LoadStartupSettings(dirPaths.Config)
	startupPorts, err := util.ResolveStartupPortsWithValue(startupSettings.Port)
	if err != nil {
		// Config error: invalid port configuration (AI.md PART 8: exit code 2).
		log.Printf("Failed to determine the server ports: %v", err)
		fmt.Fprintf(os.Stderr, "Failed to determine the server ports: %v\n", err)
		hooks.exitProcess(2)
	}

	// Generate server.yml if it doesn't exist, saving the determined port in it (AI.md PART 8 step 13)
	if err := cli.GenerateServerYML(dirPaths.Config, startupPorts.Spec); err != nil {
		log.Printf("Warning: Failed to generate server.yml: %v", err)
	}

	// Daemonize manual starts before binding privileged listeners. Service
	// managers and containers keep the process in the foreground.
	daemonize := daemonizeRequested(startupSettings.Daemonize)
	if daemonize && runtime.GOOS != "windows" && !util.IsContainer() && util.DetectServiceManager() == "manual" && os.Getenv("_DAEMON_CHILD") != "1" {
		execPath, err := os.Executable()
		if err != nil {
			log.Printf("Failed to get executable path for daemon: %v", err)
			hooks.exitProcess(1)
		}
		env := os.Environ()
		env = append(env, "_DAEMON_CHILD=1")
		proc, err := os.StartProcess(execPath, os.Args, &os.ProcAttr{Dir: "/", Env: env, Files: []*os.File{nil, nil, nil}})
		if err != nil {
			log.Printf("Failed to start daemon process: %v", err)
			hooks.exitProcess(1)
		}
		if err := proc.Release(); err != nil {
			log.Printf("WARNING: failed to release daemon process handle: %v", err)
		}
		fmt.Printf("Started daemon with PID %d\n", proc.Pid)
		hooks.exitProcess(0)
	}
	if daemonize && os.Getenv("_DAEMON_CHILD") == "1" {
		fmt.Println("Running as daemon (detached from terminal)")
	}

	// AI.md PART 8 steps 8a-8i: service account, ownership, privileged ports, privilege drop
	hooks.runRootPhase(dirPaths, startupPorts, startupSettings.Address)
	if err := updater.Startup(dirPaths.Data, Version, BuildEpoch, false); err != nil {
		log.Printf("Update startup check failed: %v", err)
		if runtime.GOOS == "windows" {
			hooks.exitProcess(1)
		}
	}

	// Initialize logging before the early PID check; the full configuration is
	// loaded only after the PID file has prevented a duplicate server process.
	appLogger, err := util.NewLogger(dirPaths.Log)
	if err != nil {
		// General startup failure (AI.md PART 8: exit code 1).
		log.Printf("Failed to initialize logger: %v", err)
		hooks.exitProcess(1)
	}
	util.SetProcessLogger(appLogger)
	log.SetFlags(0)
	log.SetPrefix("")
	log.SetOutput(appLogger.StandardLogWriter())
	handler.SetSecurityLogger(appLogger)
	middleware.SetGeoIPSecurityLogger(appLogger)
	// AI.md PART 8 steps 11-12: PID configuration comes from the early merged
	// view; the CLI/environment path still takes precedence in StartPIDFile.
	if runtime.GOOS != "windows" && !util.IsContainer() && pidFileEnabled(startupSettings.PIDFile) {
		pidFile, pidErr := util.StartPIDFile(dirPaths.Data)
		if pidErr != nil {
			appLogger.Error("PID file: %v", pidErr)
			fmt.Fprintf(os.Stderr, "%v\n", pidErr)
			hooks.exitProcess(1)
		}
		if pidFile != nil {
			defer func() { _ = pidFile.Remove() }()
		}
	}

	// Load the full merged configuration after the PID check. Audit settings
	// are then applied without delaying startup logging or duplicate detection.
	cfg, configErr := config.CurrentConfig()
	config.SetGlobalConfig(cfg)
	if cfg != nil {
		runtimeConfig := hooks.cfg.Runtime
		*hooks.cfg = *cfg
		hooks.cfg.Runtime = runtimeConfig
	}
	if configErr != nil {
		appLogger.Error("Warning: Could not load server.yml: %v (using defaults)", configErr)
	} else {
		appLogger.Printf("Configuration loaded from server.yml")
	}
	if cfg != nil {
		if err := appLogger.ConfigureAudit(cfg.Server.Logs.Audit); err != nil {
			appLogger.Error("Invalid audit log configuration: %v", err)
		}
	}
	blocklistConfig := config.DefaultBlocklistConfig()
	if cfg != nil {
		blocklistConfig = cfg.Server.Security.Blocklists
	}
	blocklistManager := service.NewBlocklistManager(dirPaths.Data, blocklistConfig)
	blocklistManager.SetStore(database.GetServerStore())
	if cfg != nil {
		blocklistManager.SetProtectedRanges(cfg.Server.Address, cfg.Server.TrustedProxies.Additional)
	}
	go func() {
		for _, result := range blocklistManager.UpdateMissing(context.Background()) {
			if result.Status == "error" {
				appLogger.Warn("Blocklist source %s could not be initialized: %s", result.ID, result.ErrorCode)
			}
		}
	}()
	config.SetSecretGeneratedAuditHook(func(key string) {
		appLogger.Audit("system", "config.secret_generated", "configuration", "", key, "", "", true, "")
	})
	if !config.SecretsFileUnreadable() {
		if err := config.EnsureMetricsTokens(cfg); err != nil {
			appLogger.Error("Failed to initialize metrics tokens: %v", err)
			hooks.exitProcess(1)
		}
	}

	// TEMPLATE.md PART 1: First Run Detection and Auto-Configuration
	isFirstRun := util.DetectFirstRun(dirPaths.Data)
	if database.RemoteDatabaseConfigured() {
		isFirstRun = false
	}
	var setupToken string
	var generatedOperatorToken string

	if isFirstRun {
		appLogger.Printf("First run detected - initializing server...")

		// Auto-detect SMTP
		// AI.md PART 18: no working server means email features stay disabled,
		// so an empty host must never be written into the generated server.yml.
		smtpHost, smtpPort := util.AutoDetectSMTP()
		if smtpHost != "" {
			appLogger.Printf("SMTP auto-detected: %s:%d", smtpHost, smtpPort)
		} else {
			smtpDisabledMsg := startupTranslate("startup.smtp.not_detected", "No SMTP server detected - email features disabled")
			appLogger.Printf("%s", smtpDisabledMsg)
		}

		// Create server.yml with auto-detected settings
		configPath := filepath.Join(dirPaths.Config, "server.yml")
		if err := util.CreateDefaultServerYML(configPath, smtpHost, smtpPort); err != nil {
			appLogger.Error("Failed to create server.yml: %v", err)
		} else {
			appLogger.Printf("server.yml created: %s", configPath)
		}
		if seeded, err := config.SeedInitOnlyEnvironment(cfg, true); err != nil {
			appLogger.Warn("Invalid I2P_ENABLED value; using the configured default")
		} else if seeded {
			config.SetGlobalConfig(cfg)
			if err := config.SaveConfig(cfg); err != nil {
				appLogger.Warn("Could not save first-run I2P_ENABLED setting: %v", err)
			}
		}

		// Generate one-time setup token
		token, err := util.GenerateSetupToken()
		if err != nil {
			appLogger.Error("Failed to generate setup token: %v", err)
			hooks.exitProcess(1)
		}
		setupToken = token
		appLogger.Printf("Setup token generated")
	}

	// Initialize database - TEMPLATE.md PART 31: Dual database architecture
	// SQLite dual database: server.db + users.db
	// server.db = admin sessions, config, scheduler, audit log
	// users.db = Server Admins, user accounts, tokens, sessions, passkeys, locations
	dualDB, err := database.InitDualDB(dirPaths.Data)
	if err != nil {
		appLogger.Error("Failed to initialize dual database system: %v", err)
		hooks.exitProcess(3)
	}
	if cfg.Server.Database.Sync.Enabled {
		if dualDB.GetServerStore().IsSQLite() || dualDB.GetServerStore().Dialect() == "libsql" {
			appLogger.Error("Mixed Mode replication requires a shared remote primary database")
			hooks.exitProcess(3)
		}
		for _, source := range []struct {
			kind  replication.DatabaseKind
			store *database.Store
		}{
			{kind: replication.ServerDatabase, store: dualDB.GetServerStore()},
			{kind: replication.UsersDatabase, store: dualDB.GetUsersStore()},
		} {
			if err := replication.InstallOutboxTriggers(context.Background(), source.store, source.kind); err != nil {
				appLogger.Error("Failed to enable database replica change capture: %v", err)
				hooks.exitProcess(3)
			}
		}
	}
	defer func() {
		if err := dualDB.Close(); err != nil {
			appLogger.Error("Failed to close database system: %v", err)
		}
	}()

	// Set global instance for handler access
	database.SetGlobalDualDB(dualDB)
	if err := backup.ApplyPendingAppSecrets(dirPaths.Config, dualDB.GetServerStore()); err != nil {
		appLogger.Error("Failed to restore shared application secrets: %v", err)
		hooks.exitProcess(3)
	}
	if err := middleware.LoadLearnedCORSHosts(context.Background(), dualDB.GetServerStore()); err != nil {
		appLogger.Error("Failed to load learned proxy origins: %v", err)
		hooks.exitProcess(3)
	}
	if err := (&model.SettingsModel{Store: dualDB.GetServerStore()}).MigrateLegacyDatabaseSettings(); err != nil {
		appLogger.Error("Failed to migrate legacy settings into YAML config files: %v", err)
		hooks.exitProcess(3)
	}

	// AI.md PART 11 "Cryptographic Keys": installation_secret, cookie_signing_key and csrf_token_secret
	// are generated on first start, before the setup token is shown
	secretStore := secret.NewStore(dualDB.GetServerStore())
	if err := secretStore.EnsureAll(); err != nil {
		appLogger.Error("Failed to initialize the project secrets: %v", err)
		hooks.exitProcess(3)
	}
	secret.SetDefault(secretStore)
	pgpManager := service.NewPGPKeyManager(dualDB.GetServerStore(), filepath.Join(dirPaths.Config, "security"))
	if err := pgpManager.RecoverRotation(); err != nil {
		appLogger.Error("Failed to recover or synchronize PGP key state: %v", err)
		hooks.exitProcess(3)
	}
	dbPath := fmt.Sprintf("%s/db/server.db + %s/db/users.db", dirPaths.Data, dirPaths.Data)

	// Create wrapper for handlers that use database.DB struct
	// Uses Users database for user-related operations
	db := dualDB.GetUsersStore()

	// Check if setup is complete
	setupValue, setupExists, setupConfigErr := config.ReadSetting("setup.completed")
	setupComplete := setupConfigErr == nil && setupExists && config.ParseBoolOrDefault("setup_complete", fmt.Sprint(setupValue), false)

	// If first run, store setup token hash in file
	// AI.md: Setup token stored as SHA-256 hash in {config_dir}/setup_token.txt
	if isFirstRun && setupToken != "" {
		if err := util.SaveSetupToken(dirPaths.Config, setupToken); err != nil {
			appLogger.Error("Failed to store setup token: %v", err)
		} else {
			appLogger.Printf("Setup token hash saved to %s/setup_token.txt", dirPaths.Config)
		}
	}

	if setupComplete {
		appLogger.Printf("Database initialized: %s", dbPath)
	} else {
		appLogger.Printf("Database initialized: %s (setup mode)", dbPath)
	}

	clusterEnabledSetting, _, clusterConfigErr := config.ReadSetting("server.cluster.enabled")
	if clusterConfigErr != nil {
		appLogger.Printf("WARNING: Could not read cluster mode setting: %v", clusterConfigErr)
	}
	serverStore := database.GetServerStore()
	remoteClusterMode := serverStore != nil && !serverStore.IsSQLite() && serverStore.Dialect() != "libsql"
	if config.ParseBoolOrDefault("server.cluster.enabled", fmt.Sprint(clusterEnabledSetting), false) && !remoteClusterMode {
		appLogger.Error("Cluster mode requires a configured PostgreSQL or MySQL database")
		hooks.exitProcess(3)
	}
	if remoteClusterMode {
		hostname, err := os.Hostname()
		if err != nil || strings.TrimSpace(hostname) == "" {
			hostname = uuid.NewString()
		}
		nodeID := hostname
		displayName := hostname
		if cfg != nil {
			if configured := strings.TrimSpace(cfg.Server.Cluster.NodeID); configured != "" {
				nodeID = configured
			}
			if configured := strings.TrimSpace(cfg.Server.Cluster.DisplayName); configured != "" {
				displayName = configured
			}
		}
		nodeHost := "localhost"
		if cfg != nil {
			if strings.TrimSpace(cfg.Server.FQDN) != "" {
				nodeHost = strings.TrimSpace(cfg.Server.FQDN)
			} else if strings.TrimSpace(cfg.Server.Address) != "" {
				nodeHost = strings.TrimSpace(cfg.Server.Address)
			}
		}
		nodePort := "0"
		if cfg != nil && cfg.Server.Port != nil {
			nodePort = strings.TrimSpace(fmt.Sprint(cfg.Server.Port))
		}
		manager := cluster.NewClusterManager(database.GetServerStore(), nodeID, net.JoinHostPort(nodeHost, nodePort), true)
		manager.SetNodeDetails(displayName, Version, CommitID)
		if err := manager.StartClusterManager(); err != nil {
			appLogger.Error("Failed to start cluster manager: %v", err)
			hooks.exitProcess(3)
		}
		if manager.IsPrimary() && strings.TrimSpace(os.Getenv("CLUSTER_API_KEY")) != "" {
			if err := cluster.EnsureClusterAPIKey(context.Background(), database.GetServerStore()); err != nil {
				appLogger.Error("Invalid or unavailable CLUSTER_API_KEY: %v", err)
			} else {
				appLogger.Warn("CLUSTER_API_KEY is enabled: a non-expiring, unlimited global admin key. Not recommended; remove it when automation no longer needs it.")
			}
		}
		defer manager.StopClusterManager()
		if syncedConfig, syncErr := config.CurrentConfig(); syncErr == nil {
			cfg = syncedConfig
			config.SetGlobalConfig(cfg)
		} else {
			appLogger.Error("Failed to load synchronized cluster configuration: %v", syncErr)
			hooks.exitProcess(3)
		}
	}

	// AI.md PART 11 "Rotation contract": during the 30 day grace period at-rest reads fall back to the
	// previous encryption key, and a re-encryption that a crash interrupted is finished at start
	encryptionRotator := &service.EncryptionKeyRotator{ServerDB: dualDB.GetServerStore(), UsersDB: dualDB.GetUsersStore()}
	encryptionRotator.InstallGraceReads()
	if err := encryptionRotator.FinishUnfinishedRebase(); err != nil {
		appLogger.Error("Failed to finish the encryption key re-encryption: %v", err)
	}

	// AI.md PART 15: plaintext dns-01 credentials are sealed in server.yml, then the provider is
	// built once so a missing or invalid variable is reported at start
	if err := util.SealConfigDNSCredentials(cfg); err != nil {
		appLogger.Error("Failed to encrypt the dns-01 credentials: %v", err)
	}
	if cfg.Server.SSL.LetsEncrypt.Enabled && cfg.Server.SSL.LetsEncrypt.Challenge == "dns-01" {
		if _, err := service.ConfiguredDNSSolver(cfg.Server.SSL.LetsEncrypt, cfg.Server.Security.EncryptionKey); err != nil {
			appLogger.Error("dns-01 provider check failed: %v", err)
		}
	}

	// AI.md PART 6: --mode flag > MODE env > server.mode in server.yml > production
	mode.FromConfig(cfg.Server.Mode)
	resolvedFQDN := util.GetFQDN()
	if resolvedFQDN == "" {
		appLogger.Printf("WARNING: no server FQDN could be resolved; the default email sender is unavailable and email sending requires an explicitly configured sender")
	}
	debugLogging := mode.IsAppModeDev() || mode.GetCurrentAppMode() == mode.Debug || mode.IsDebugEnabled()
	if err := appLogger.ConfigureDebug(debugLogging); err != nil {
		appLogger.Warn("Debug logging is unavailable: %v", err)
	}

	// AI.md PART 5: list the loaded yaml.d drop-ins and, in debug, the overridden keys
	service.LogConfigLayers()

	if mode.IsDebugEnabled() {
		appLogger.Warn("DEBUG MODE ENABLED; this mode should never be used in production")
	}

	// AI.md PART 12: all rate limits are configurable under server.rate_limit.*;
	// log the effective values so an admin can confirm the loaded config is the
	// one in force rather than guessing from observed 429s.
	if cfg != nil {
		rl := cfg.Server.RateLimit
		appLogger.Printf("Effective rate limits: global_burst=%d read=%d/%ds write=%d/%ds health=%d/%ds login=%d/%ds reset=%d/%ds register=%d/%ds",
			rl.GlobalBurst,
			rl.Read.Requests, rl.Read.Window,
			rl.Write.Requests, rl.Write.Window,
			rl.Health.Requests, rl.Health.Window,
			rl.Auth.Login.Requests, rl.Auth.Login.Window,
			rl.Auth.PasswordReset.Requests, rl.Auth.PasswordReset.Window,
			rl.Auth.Registration.Requests, rl.Auth.Registration.Window)
	}

	// Note: Version and BuildDate are embedded in binary via LDFLAGS, not in config file

	settingsModel := &model.SettingsModel{Store: database.GetServerStore()}

	// Cluster and remote-database deployments require a shared Valkey/Redis
	// backend. Do not report a local memory cache as healthy in those modes.
	clusterEnabledValue, _, clusterStateErr := config.ReadSetting("server.cluster.enabled")
	if clusterStateErr != nil {
		appLogger.Printf("WARNING: Could not determine cluster mode for cache validation: %v", clusterStateErr)
	}
	runtimeCacheConfig, sharedCacheMisconfigured := runtimeCacheConfigForMode(cfg, config.ParseBoolOrDefault("server.cluster.enabled", fmt.Sprint(clusterEnabledValue), false))
	if sharedCacheMisconfigured {
		appLogger.Printf("WARNING: Cluster or database replica mode requires Redis/Valkey; the configured cache backend will be reported unavailable")
	}

	// Initialize cache manager from the validated runtime backend.
	cacheManager := service.NewCacheManager(runtimeCacheConfig)
	handler.SetCacheStatusProvider(cacheManager)
	if cacheManager.IsEnabled() {
		appLogger.Printf("Cache enabled (%s)", cacheManager.BackendType())
	}
	var databaseReplication *replication.Runtime
	if cfg.Server.Database.Sync.Enabled {
		nodeID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
		if nodeID == "" {
			nodeID, _ = os.Hostname()
		}
		if nodeID == "" {
			nodeID = "default"
		}
		databaseReplication, err = replication.StartRuntime(context.Background(), cfg.Server.Database, dualDB.GetServerStore(), dualDB.GetUsersStore(), cacheManager, nodeID)
		if err != nil {
			appLogger.Error("Failed to start database replica synchronization: %v", err)
			hooks.exitProcess(3)
		}
	}

	// LDAP authentication service per AI.md PART 11
	ldapService := service.NewLDAPService()
	ldapAuthHandler := &handler.LDAPAuthHandler{DB: db, LDAPService: ldapService}

	oidcService := service.NewOIDCService()
	oidcAuthHandler := &handler.OIDCAuthHandler{DB: db, OIDCService: oidcService}
	ldapAuthHandler.OIDC = oidcAuthHandler
	samlService := service.NewSAMLService()
	samlAuthHandler := &handler.SAMLAuthHandler{DB: db, Service: samlService, OIDC: oidcAuthHandler}
	oidcAuthHandler.SAML = samlAuthHandler

	// Auto-detect SMTP server (localhost, Docker gateway, etc.) and configure defaults
	// SMTP settings are loaded from canonical YAML config and secrets files.
	smtpService := service.SharedSMTPService(dualDB.GetServerStore())
	if err := smtpService.LoadConfig(); err == nil {
		// Check if SMTP is not already configured
		smtpHost := settingsModel.GetString("smtp.host", "")
		if smtpHost == "" {
			// Try auto-detect
			detected, detectErr := smtpService.AutoDetect()
			if detectErr != nil {
				appLogger.Printf("WARNING: SMTP auto-detection failed: %v", detectErr)
			}
			if detected {
				// SMTP detected, enable it
				if err := settingsModel.SetBool("smtp.enabled", true); err != nil {
					appLogger.Error("Failed to persist SMTP enabled setting: %v", err)
				}
				detectedMsg := startupTranslate("startup.smtp.detected", "SMTP server auto-detected and enabled")
				appLogger.Printf("%s", detectedMsg)
			}
		}

		// Set default from_address if not set
		fromAddr := settingsModel.GetString("smtp.from_address", "")
		if fromAddr == "" && resolvedFQDN != "" {
			defaultFromAddr := fmt.Sprintf("no-reply@%s", resolvedFQDN)
			if err := settingsModel.SetString("smtp.from_address", defaultFromAddr); err != nil {
				appLogger.Error("Failed to persist SMTP from address: %v", err)
			}
		}

		// Set default from_name to server.title if not set
		fromName := settingsModel.GetString("smtp.from_name", "")
		if fromName == "" {
			serverTitle := settingsModel.GetString("server.title", "Weather")
			if err := settingsModel.SetString("smtp.from_name", serverTitle); err != nil {
				appLogger.Error("Failed to persist SMTP from name: %v", err)
			}
		}

		// Reload so the defaults just persisted are part of the tested config
		if err := smtpService.LoadConfig(); err != nil {
			appLogger.Error("Warning: Could not reload SMTP configuration: %v", err)
		} else if smtpService.GetConfig() != nil && smtpService.GetConfig().Host != "" {
			// AI.md PART 18 Connection Test (when host is set): on every startup
			// attempt the SMTP handshake. Success enables email; failure disables
			// it, logs a warning, keeps the server running, and retries next startup.
			if err := smtpService.VerifyConfiguredConnection(); err != nil {
				if err := settingsModel.SetBool("smtp.enabled", false); err != nil {
					appLogger.Error("Failed to disable SMTP after connection check failed: %v", err)
				}
				unreachableMsg := startupTranslate("startup.smtp.unreachable", "SMTP server unreachable - email features disabled")
				appLogger.Printf("Warning: %s: %v", unreachableMsg, err)
			} else {
				verifiedMsg := startupTranslate("startup.smtp.verified", "SMTP connection verified - email features enabled")
				appLogger.Printf("%s", verifiedMsg)
			}
		}
	}

	// Check if this is first run (no server admins created yet)
	hasNoUsers, err := db.IsFirstRun()
	if err != nil {
		appLogger.Error("Warning: Could not check first run status: %v", err)
		hasNoUsers = false
	}
	if hasNoUsers {
		appLogger.Printf("No server admins found - complete setup at /server/%s", cfg.GetAdminPath())
	}

	// Handle status flag
	// AI.md PART 8: --status exits with 0=healthy, 1=unhealthy
	if os.Getenv("CLI_STATUS_FLAG") == "1" {
		isHealthy := showServerStatus(db, dbPath, hasNoUsers)
		if isHealthy {
			hooks.exitProcess(0)
		}
		hooks.exitProcess(1)
	}

	// Create chi router
	r := chi.NewRouter()
	r.Use(middleware.BaseURLPrefix)
	r.Use(cluster.RemovedNodeMiddleware(dirPaths.Config))

	// The AI.md PART 5/12 trusted-proxies gate is implemented as
	// server.trusted_proxies (src/config) plus util.TrustedGetClientIP
	// (src/util/trusted_proxies.go), which every call site uses instead of
	// the unguarded util.GetClientIP.

	// AI.md PART 5: Middleware order - security first!
	// 1. URL normalization (FIRST - normalize before anything else)
	r.Use(middleware.URLNormalizeMiddleware())

	// 2. Path security (SECOND - block traversal attacks before processing)
	r.Use(middleware.PathSecurityMiddleware())

	// Request ID middleware - for request tracing in logs
	r.Use(middleware.RequestID())
	r.Use(cacheContextMiddleware(cacheManager))

	// Honor Sec-GPC throughout every request and record compliance events.
	r.Use(middleware.GlobalPrivacyControl(db))

	// Access logging middleware (writes to log files)
	r.Use(middleware.AccessLogger(appLogger))

	// Recovery middleware
	r.Use(middleware.Recovery(appLogger))

	// Response compression per AI.md PART 18 lines 15704-15719
	// Compresses text/html, text/css, application/json, etc.
	r.Use(chimiddleware.Compress(5, "text/html", "text/css", "text/plain", "application/json", "application/javascript", "application/xml", "image/svg+xml"))

	// Prometheus metrics middleware (AI.md PART 21 - NON-NEGOTIABLE)
	r.Use(middleware.MetricsMiddleware())

	// Security headers middleware
	r.Use(middleware.SecurityHeaders())

	// Body size limit middleware per AI.md PART 18 line 15691 (10MB)
	r.Use(middleware.BodySizeLimitMiddleware(middleware.DefaultMaxBodySize))

	// CSRF protection middleware (AI.md PART 0 line 994, PART 22)
	// Version-change purge for stale browser caches (AI.md PART 9), HTML navigations only
	r.Use(middleware.VersionPurge())
	// AI.md PART 11: session cookies are signed with cookie_signing_key; a forged or tampered one is dropped
	r.Use(middleware.SessionCookieSigning())
	r.Use(middleware.InFlightSubmissionGuard())
	r.Use(middleware.CSRFProtectionLive())

	// CORS middleware per AI.md PART 16 "CORS": one policy for every route, resolved from
	// web.cors, DOMAIN and trusted-proxy hosts on each request so admin changes apply live
	r.Use(middleware.CORS())
	if dualDB.Mirror != nil {
		r.Use(middleware.DatabaseSyncMaintenance(dualDB.Mirror.IsSyncing))
	}

	// Forward-declared so the middleware closures below (registered before any
	// route, per chi's "all middlewares must be defined before routes on a
	// mux" constraint) can close over them by reference; all are assigned
	// further down, before any request can actually reach the closures.
	var i18nService *i18n.I18n
	var tmpl *template.Template
	var templateFuncs template.FuncMap

	// Initialize i18n service (TEMPLATE.md PART 29 - NON-NEGOTIABLE)
	// AI.md PART 31 server chain: --lang > server.yml lang > LC_ALL/LANG > en
	serverLang := config.ResolveLanguage(cfg)
	i18nService, err = i18n.NewEmbeddedI18n(serverLang)
	if err != nil {
		// General startup failure — embedded locale corruption (AI.md PART 8: exit code 1).
		log.Printf("Failed to initialize i18n: %v", err)
		hooks.exitProcess(1)
	}
	// AI.md PART 31: an unsupported language silently falls back to English
	if !i18nService.IsSupported(serverLang) {
		i18nService, err = i18n.NewEmbeddedI18n("en")
		if err != nil {
			log.Printf("Failed to initialize i18n: %v", err)
			hooks.exitProcess(1)
		}
	}
	// Global accessor for services/scheduler tasks with no gin.Context
	// (e.g. src/server/service/smtp.go's server-initiated emails).
	i18n.SetGlobalI18n(i18nService)
	fmt.Printf("%s I18n initialized with languages: %v\n", display.Emoji("🌐", "*"), i18nService.GetSupportedLanguages())

	// I18n middleware - per AI.md PART 31 fallback chain:
	// ?lang= query param (sets 1yr cookie) → lang cookie → Accept-Language → en
	//
	// Registered ahead of the rate limiters below (but still ahead of session,
	// auth and CSRF) so a throttled request's 429 body is translated into the
	// language that request asked for, per AI.md PART 31's "every human-readable
	// string" rule. It reads only the request's own headers/cookie, so hoisting
	// it above the limiters weakens no check.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lang := ""

			// 1. ?lang= query param (highest priority, also sets cookie)
			if q := r.URL.Query().Get("lang"); q != "" && i18nService.IsSupported(q) {
				lang = q
				if middleware.PreferencesConsentGiven(r) {
					http.SetCookie(w, &http.Cookie{
						Name:     "lang",
						Value:    lang,
						MaxAge:   365 * 24 * 60 * 60,
						Path:     "/",
						Secure:   util.TrustedIsHTTPS(r),
						HttpOnly: false,
						SameSite: http.SameSiteLaxMode,
					})
				}
			}

			// 2. lang cookie
			if lang == "" {
				if cookie, err := r.Cookie("lang"); err == nil && i18nService.IsSupported(cookie.Value) {
					lang = cookie.Value
				}
			}

			// 3. Accept-Language header
			if lang == "" {
				lang = i18nService.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
			}

			// 4. Default: en
			if lang == "" {
				lang = "en"
			}

			ctx := reqctx.SetValue(r.Context(), "lang", lang)
			ctx = reqctx.SetValue(ctx, "i18n", i18nService)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})

	// AI.md PART 12: valid Bearer tokens are limited per token, not per IP
	middleware.SetRateLimitTokenDBs(database.GetServerStore(), database.GetUsersStore())
	// AI.md PART 12: allowlisted IPs bypass network blocklists and rate limits,
	// but continue through GeoIP's deny-only layer and every authentication check.
	r.Use(middleware.AllowlistMiddleware())
	r.Use(middleware.BlocklistMiddleware(database.GetServerStore()))
	r.Use(middleware.ExternalBlocklistMiddleware(blocklistManager))

	// Global rate limiting middleware (100 req/s)
	r.Use(middleware.GlobalRateLimitMiddleware())

	// AI.md PART 12: mutating requests (POST/PUT/PATCH/DELETE) draw from the
	// separate write bucket; safe methods pass through untouched.
	r.Use(middleware.WriteRateLimitMiddleware())

	// AI.md PART 12 Read endpoint class (120 req/min per IP) for safe
	// requests on routes that are not otherwise covered by a narrower bucket.
	r.Use(middleware.ReadRateLimitMiddleware())

	var geoipService *service.GeoIPService
	r.Use(middleware.GeoIPCountryBlocker(func(ip string) (string, error) {
		if geoipService == nil {
			return "", fmt.Errorf("GeoIP service is not initialized")
		}
		return geoipService.LookupCountryCode(ip)
	}))

	// AI.md PART 14: /api/** honors Accept: text/plain and .txt by re-serializing JSON
	r.Use(middleware.ContentNegotiation)

	// Server context middleware - injects server title/tagline/description
	r.Use(middleware.InjectServerContext(db, Version, BuildDate))

	// AI.md: Server is FULLY FUNCTIONAL without setup - only admin panel requires setup
	// AdminSetupRequired middleware applied to admin routes only (see admin route group below)

	// Restrict admin users to only access /admin routes - all other routes treat them as anonymous
	r.Use(middleware.RestrictAdminToAdminRoutes())
	r.Use(cluster.JoinMaintenanceMiddleware)

	// Path normalization handled by middleware.URLNormalizeMiddleware() and middleware.PathSecurityMiddleware()

	// Initialization check middleware - show loading page if not ready.
	// Relocated here (from its original position, thousands of lines and many
	// route registrations later) — chi requires all r.Use() calls on the root
	// mux to precede every r.Handle()/r.Get()/etc. registered on it.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			// Keep this bypass anchored to actual public route namespaces.
			isHealth := path == "/healthz" || path == "/server/healthz" || path == "/api/healthz" || (strings.HasPrefix(path, "/api/") && strings.HasSuffix(path, "/server/healthz"))
			isPublicNamespace := path == "/debug" || strings.HasPrefix(path, "/debug/") || path == "/static" || strings.HasPrefix(path, "/static/")
			if isHealth || isPublicNamespace {
				next.ServeHTTP(w, r)
				return
			}
			if !handler.IsInitialized() {
				handler.ServeLoadingPage(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	// Debug-mode live template reload — registered here (before any route) for
	// the same chi mux-ordering reason as the middlewares above. templateFuncs
	// is defined further below (needs i18nService, already assigned above);
	// this closure only reads templateFuncs/tmpl when a request comes in, long
	// after both are set, so the forward reference is safe.
	debugTemplateReloadEnabled := false
	if mode.IsDebugEnabled() {
		if _, statErr := os.Stat("src/server/template"); statErr == nil {
			debugTemplateReloadEnabled = true
			r.Use(func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					t := template.New("").Funcs(templateFuncs)
					patterns := []string{"src/server/template/*.tmpl", "src/server/template/*/*.tmpl", "src/server/template/*/*/*.tmpl"}
					for _, pattern := range patterns {
						t, _ = t.ParseGlob(pattern)
					}
					tmpl = t
					middleware.SetHTMLTemplates(tmpl)
					next.ServeHTTP(w, r)
				})
			})
		}
	}

	// Serve embedded static files from server package
	staticSubFS, err := server.GetStaticSubFS()
	if err != nil {
		// General startup failure — embedded asset corruption (AI.md PART 8: exit code 1).
		log.Printf("Failed to get static subdirectory: %v", err)
		hooks.exitProcess(1)
	}
	staticFileServer := pwa.StaticCache(http.StripPrefix("/static", http.FileServer(http.FS(staticSubFS))))
	r.Get("/static/css/runtime.css", handler.ServeRuntimeCSS)
	r.Get("/assets/{name}", handler.ServeBrandingAsset)
	r.Handle("/static/*", staticFileServer)
	r.Get("/sw.js", pwa.ServiceWorker)
	r.Get("/manifest.json", pwa.Manifest)
	r.Get("/locales/{lang}.json", serveLocale)

	// Load embedded templates with custom functions from server package
	// Get embedded templates filesystem
	templatesFS := server.GetTemplatesFS()
	// Create sub-filesystem starting at "template/" so template names don't include "template/" prefix
	templatesSubFS, err := fs.Sub(templatesFS, "template")
	if err != nil {
		// General startup failure — embedded asset corruption (AI.md PART 8: exit code 1).
		log.Printf("Failed to get template subdirectory: %v", err)
		hooks.exitProcess(1)
	}

	// Walk the filesystem and collect all .tmpl files
	var templatePaths []string
	if err := fs.WalkDir(templatesSubFS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".tmpl") {
			templatePaths = append(templatePaths, path)
		}
		return nil
	}); err != nil {
		log.Printf("Failed to enumerate embedded templates: %v", err)
		hooks.exitProcess(1)
	}

	// Debug: Print loaded templates
	if mode.IsDebugEnabled() {
		fmt.Printf("%s Loading %d templates:\n", display.Emoji("📝", "*"), len(templatePaths))
		for _, path := range templatePaths {
			fmt.Printf("   - %s\n", path)
		}
	}

	// Create template function map with i18n support
	templateFuncs = template.FuncMap{
		"upper": strings.ToUpper,
		// path builds an origin-relative same-origin URL: the configured {baseurl} prefix plus the
		// given path (AI.md PART 1 "Auto-config for clients")
		"path":                  func(p string) string { return util.OriginRelativePath(config.GetGlobalConfig(), p) },
		"asset":                 buildstamp.Asset,
		"runtimeCSSAsset":       server.RuntimeCSSAsset,
		"weatherAQICategoryKey": server.WeatherAQICategoryKey,
		"timestampRFC3339":      func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
		"formatTimestamp":       func(value time.Time, _ string) string { return value.UTC().Format(time.RFC3339) },
		"lower":                 strings.ToLower,
		"nextTheme":             server.NextTheme,
		"dict":                  server.TemplateDict,
		"title":                 func(s string) string { return cases.Title(language.English).String(s) },
		"add": func(a, b int) int {
			return a + b
		},
		"sub": func(a, b int) int {
			return a - b
		},
		// i18n translation function - expects lang to be set in template data
		"t": func(lang, key string) string {
			return i18nService.T(lang, key)
		},
		"tp": func(lang, key string, count int) string {
			return i18nService.TPlural(lang, key, count)
		},
		// i18n translation function with {variable} interpolation - pairs are
		// varname/value pairs substituted into the translated text
		"tf": func(lang, key string, pairs ...string) string {
			text := i18nService.T(lang, key)
			for i := 0; i+1 < len(pairs); i += 2 {
				text = strings.ReplaceAll(text, "{"+pairs[i]+"}", pairs[i+1])
			}
			return text
		},
	}

	// Parse all templates - wrap those without {{define}} in a define block to preserve full path names
	tmpl = template.New("").Funcs(templateFuncs)
	for _, path := range templatePaths {
		content, err := fs.ReadFile(templatesSubFS, path)
		if err != nil {
			// General startup failure — embedded asset corruption (AI.md PART 8: exit code 1).
			log.Printf("Failed to read template %s: %v", path, err)
			hooks.exitProcess(1)
		}
		contentStr := string(content)
		// If template doesn't have {{define}}, wrap it to give it a name matching the path
		if !strings.Contains(contentStr, "{{define ") {
			contentStr = fmt.Sprintf("{{define %q}}%s{{end}}", path, contentStr)
		}
		_, err = tmpl.Parse(contentStr)
		if err != nil {
			// General startup failure — embedded asset corruption (AI.md PART 8: exit code 1).
			log.Printf("Failed to parse template %s: %v", path, err)
			hooks.exitProcess(1)
		}
	}

	// Debug: Print registered template names
	if mode.IsDebugEnabled() {
		fmt.Printf("%s Registered template names:\n", display.Emoji("📋", "*"))
		for _, t := range tmpl.Templates() {
			fmt.Printf("   - %s\n", t.Name())
		}
	}

	middleware.SetHTMLTemplates(tmpl)
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		requestTemplates, cloneErr := tmpl.Clone()
		if cloneErr != nil {
			log.Printf("ERROR: failed to prepare templates for request: %v", cloneErr)
			http.Error(w, handler.Translate(r, "errors.internal_error"), http.StatusInternalServerError)
			return
		}
		requestTemplates.Funcs(template.FuncMap{
			"path": func(path string) string { return util.OriginRelativePathForRequest(r, path) },
			"asset": func(path string) string {
				return util.OriginRelativePathForRequest(r, buildstamp.Asset(path))
			},
			"runtimeCSSAsset": func() string {
				return util.OriginRelativePathForRequest(r, server.RuntimeCSSAsset())
			},
		})
		pageData := make(map[string]interface{}, len(data)+1)
		for key, value := range data {
			pageData[key] = value
		}
		if strings.HasPrefix(name, "admin/") && pageData["admin_nav_open"] == nil {
			pageData = handler.AdminTemplateData(r, pageData)
		}
		pageData["admin_page_css"] = strings.HasPrefix(name, "admin/") || name == "template_editor.tmpl" || name == "admin_channels.tmpl"
		var page bytes.Buffer
		if err := requestTemplates.ExecuteTemplate(&page, name, pageData); err != nil {
			// A template that fails part-way would otherwise reach the browser as a truncated
			// page; the full error goes to the log, the visitor gets the styled error page
			// (AI.md PART 9: no internals in responses, full detail in the log).
			log.Printf("ERROR: template %s failed: %v (request_id=%s)", name, err, w.Header().Get("X-Request-ID"))
			page.Reset()
			status = http.StatusInternalServerError
			errorData := util.TemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "errors.internal_error"),
			})
			if errPage := requestTemplates.ExecuteTemplate(&page, "page/error.tmpl", errorData); errPage != nil {
				page.Reset()
				page.WriteString("<!DOCTYPE html><title>" + html.EscapeString(handler.Translate(r, "error.title")) + "</title><p>" + html.EscapeString(handler.Translate(r, "errors.internal_error")) + "</p>")
			}
		}
		// AI.md PART 14: curl/wget/httpie and Accept: text/plain get the page as
		// formatted terminal text, everyone else gets the HTML as rendered; the
		// admin panel is HTML for every client
		if httputil.FrontendWantsText(r) && !middleware.IsAdminFrontendPath(r.URL.Path) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Add("Vary", "Accept, User-Agent")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(httputil.HTML2TextConverter(page.String(), 80) + "\n"))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Add("Vary", "Accept, User-Agent")
		w.WriteHeader(status)
		_, _ = w.Write(page.Bytes())
	}
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, cfg.GetAPIPath()) {
			http.NotFound(w, r)
			return
		}
		middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", util.TemplateData(r, map[string]interface{}{
			"title": handler.Translate(r, "error.title"),
			"error": handler.Translate(r, "error.not_found"),
			"page":  "error",
		}))
	})

	// Live reload templates in debug mode (loads from filesystem if available).
	// The actual r.Use() registration already happened earlier (before any
	// route), per chi's mux-ordering constraint — this block only logs which
	// mode is active, using the decision made there (debugTemplateReloadEnabled).
	if mode.IsDebugEnabled() {
		if debugTemplateReloadEnabled {
			fmt.Printf("%s Live reload enabled for templates (using filesystem)\n", display.Emoji("🔄", "->"))
		} else {
			fmt.Printf("%s Using embedded templates (no filesystem template found)\n", display.Emoji("📦", "*"))
		}
	} else {
		fmt.Printf("%s Using embedded templates and static files\n", display.Emoji("📦", "*"))
	}

	// Initialize location enhancer
	locationEnhancer := service.NewLocationEnhancer(dualDB.GetUsersStore())

	// Set callback to mark initialization complete
	locationEnhancer.SetOnInitComplete(func(countries, cities bool) {
		// Mark weather service as always ready (no initialization needed)
		handler.SetInitStatus(countries, cities, true)
		appLogger.Printf("Location data initialized: countries=%v cities=%v zipcodes=true airportcodes=true", countries, cities)
	})

	// Initialize GeoIP service (downloads database on first run, updates weekly)
	geoipService = service.NewGeoIPService(dirPaths.Data)

	// AI.md PART 13: dataset checks are re-run at most every 60 seconds; requests read cached results
	healthCtx, stopHealth := context.WithCancel(context.Background())
	defer stopHealth()
	go health.Run(healthCtx)
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-healthCtx.Done():
				return
			case <-ticker.C:
				if current := config.GetGlobalConfig(); current != nil {
					blocklistManager.SetProtectedRanges(current.Server.Address, current.Server.TrustedProxies.Additional)
				}
			}
		}
	}()

	weatherService := service.NewWeatherService(locationEnhancer, geoipService)

	// Data loads automatically in the background via loadData()
	// Mark service as ready after 2 minute initialization timeout (keep as fallback)
	go func() {
		time.Sleep(2 * time.Minute)
		if !handler.IsInitialized() {
			appLogger.Warn("Initialization timeout reached; marking service ready as fallback")
			handler.SetInitStatus(true, true, true)
		}
	}()

	// Initialize notification system services (silent)
	// ChannelManager owns server_notification_channels, TemplateEngine owns the notification
	// template table and DeliverySystem owns notification_queue/notification_history - every
	// one of those tables is declared in database.ServerSchema, so they all take server.db
	channelManager := service.NewChannelManager(dualDB.GetServerStore())
	templateEngine := service.NewTemplateEngine(dualDB.GetServerStore())
	deliverySystem := service.NewDeliverySystem(dualDB.GetServerStore(), channelManager, templateEngine)

	// Load delivery system settings from database
	_ = deliverySystem.LoadSettings()

	// Initialize default templates
	_ = templateEngine.InitializeDefaultTemplates()

	// Initialize channels in database
	_ = channelManager.InitializeChannels()

	// Register email channel with the channel manager
	smtpService = service.SharedSMTPService(dualDB.GetServerStore())
	_ = smtpService.LoadConfig()
	emailChannel := service.NewEmailChannel(smtpService)
	channelManager.RegisterChannel(emailChannel)
	if emailChannel.IsEnabled() {
		fmt.Printf("%s Email channel registered and enabled\n", display.Emoji("📧", "*"))
	}

	// Create weather notification service - it reads notification_subscriptions,
	// user_notification_channel_preferences, user_saved_locations, users and
	// user_weather_alert_history, all declared in database.UsersSchema
	weatherNotifications := service.NewWeatherNotificationService(dualDB.GetUsersStore(), weatherService, deliverySystem, templateEngine)

	// Initialize notification metrics service - notification_metrics and notification_queue
	// are declared in database.ServerSchema
	notificationMetrics := service.NewNotificationMetrics(dualDB.GetServerStore())

	// Initialize Tor hidden service (TEMPLATE.md PART 32 - NON-NEGOTIABLE)
	torService := service.NewTorService(dualDB.GetServerStore(), dirPaths.Data, cfg.Server.Tor)
	torService.SetBackendHandler(r)
	service.ConfigureOutboundTorService(torService)

	// Set Tor status provider for health checks (AI.md PART 32)
	handler.SetTorStatusProvider(torService)
	util.SetTorAddressProvider(func() (string, bool) {
		if torService == nil || !torService.IsRunning() {
			return "", false
		}
		address := torService.GetOnionAddress()
		return address, address != ""
	})

	// Initialize the I2P eepsite manager (AI.md PART 32.2 - OPTIONAL, opt-in).
	// Construction is always safe; the manager is inert while the feature is off.
	i2pManager := service.NewI2PManager(context.Background(), &cfg.Server.I2P)

	// Set I2P status provider for health checks (AI.md PART 32.2)
	handler.SetI2PStatusProvider(i2pManager)

	// AI.md PART 32.2: shared footer/help I2P links resolve through this provider
	// so they appear only once the eepsite is running with a published address
	util.SetI2PLinkProvider(func() (string, bool) {
		if i2pManager == nil || !i2pManager.IsRunning() {
			return "", false
		}
		address := i2pManager.EepsiteAddress()
		return address, address != ""
	})

	// Declared before the watcher so its reload callback can reach the scheduler created below
	var taskScheduler *scheduler.Scheduler

	// Initialize config file watcher for live reload (TEMPLATE.md PART 1)
	configPath := filepath.Join(dirPaths.Config, "server.yml")
	configWatcher, err := service.NewConfigWatcher(configPath, func(newCfg *config.AppConfig) error {
		// Reload configuration callback - applies changes live without restart
		appLogger.Printf("Configuration reloaded from %s", configPath)

		// Apply network security and Tor changes to their runtime managers.
		blocklistManager.SetConfig(newCfg.Server.Security.Blocklists)
		blocklistManager.SetProtectedRanges(newCfg.Server.Address, newCfg.Server.TrustedProxies.Additional)
		if torService != nil {
			previousTorConfig := torService.Config()
			torChanged := !reflect.DeepEqual(previousTorConfig, newCfg.Server.Tor)
			torService.SetConfig(newCfg.Server.Tor)
			if torChanged && torService.IsRunning() {
				if err := torService.Restart(); err != nil {
					return fmt.Errorf("restart Tor after configuration reload: %w", err)
				}
			}
		}

		// Apply subsystem changes against the fully validated replacement
		// snapshot. Publish the new immutable config only after these succeed.
		// Cache backend changes are persisted and exposed as pending restart;
		// the shared manager captured by middleware is intentionally unchanged.

		// AI.md PART 32.2: apply I2P changes live through the manager
		if i2pManager != nil {
			if err := i2pManager.UpdateConfig(&newCfg.Server.I2P); err != nil {
				log.Printf("Failed to apply I2P configuration: %v", err)
			}
		}

		// AI.md PART 11: a server.token changed in secrets.yml or synced in a cluster takes effect at once.
		if currentCfg := config.GetGlobalConfig(); currentCfg == nil || newCfg.Server.Token != currentCfg.Server.Token {
			middleware.SetOperatorToken(newCfg.Server.Token)
			if newCfg.Server.Token != "" && !middleware.IsOperatorTokenFormat(newCfg.Server.Token) {
				log.Printf("ERROR: configuration key server.token is invalid; operator authentication is disabled")
			}
		}

		// AI.md PART 19: apply scheduler timezone, catch-up window and per-task schedules live
		if taskScheduler != nil {
			taskScheduler.Configure(newCfg.Server.Scheduler)
		}

		// AI.md PART 15: apply the Let's Encrypt settings live and seal any plaintext dns-01 credential
		if err := util.SealConfigDNSCredentials(newCfg); err != nil {
			log.Printf("ERROR: could not encrypt the dns-01 credentials: %v", err)
		}

		// Atomic publication ensures each request observes either the old
		// complete snapshot or the new complete snapshot.
		config.SetGlobalConfig(newCfg)
		if err := appLogger.ConfigureAudit(newCfg.Server.Logs.Audit); err != nil {
			appLogger.Error("Invalid audit log configuration after reload: %v", err)
		}

		// Port changes require a manual restart to take effect.
		if err := config.SyncSharedConfigFromFiles(); err != nil {
			log.Printf("WARNING: configuration file changes will be retried when the shared database is available: %v", err)
		}
		appLogger.Printf("Configuration sections reloaded")

		return nil
	})
	if err != nil {
		log.Printf("Failed to create config watcher: %v", err)
	}

	// Initialize scheduler for periodic tasks
	// AI.md PART 19: task state persists in server.db, so the scheduler must hold
	// the server handle - the users handle created above has no server_* tables.
	taskScheduler = scheduler.NewScheduler(dualDB.GetServerStore())
	scheduler.SetAppVersion(Version)
	if cfg.Server.Scheduler.Tasks == nil {
		cfg.Server.Scheduler.Tasks = make(map[string]config.SchedulerTask)
	}
	if cfg.Server.Notifications.DatabaseError.CheckInterval != "" {
		task := cfg.Server.Scheduler.Tasks["database_check"]
		task.Schedule = "@every " + cfg.Server.Notifications.DatabaseError.CheckInterval
		cfg.Server.Scheduler.Tasks["database_check"] = task
	}
	if cfg.Server.Notifications.DiskLow.CheckInterval != "" {
		task := cfg.Server.Scheduler.Tasks["disk_check"]
		task.Schedule = "@every " + cfg.Server.Notifications.DiskLow.CheckInterval
		cfg.Server.Scheduler.Tasks["disk_check"] = task
	}
	// AI.md PART 19: timezone, catch-up window and every task's schedule and enabled state come from server.scheduler
	taskScheduler.Configure(cfg.Server.Scheduler)
	if err := scheduler.RegisterContactWebhookRetryTask(taskScheduler); err != nil {
		log.Printf("WARNING: Failed to schedule contact webhook retries: %v", err)
	}
	var notificationService *service.NotificationService
	var databaseAlert infrastructureAlertState
	var lastMirrorDegradedLog atomic.Int64
	var mirrorAlertActive atomic.Bool
	diskAlerts := map[string]time.Time{}
	logMirrorDegraded := func(err error) {
		safeError := redactDatabaseError(err, cfg.Server.Database)
		message := fmt.Sprintf("Database degraded: the remote database is unreachable (%s); running from the local SQLite mirror. Fix the remote database now: writes are kept locally and synced when it returns.", safeError)
		log.Printf("ERROR: %s", message)
		appLogger.Error("%s", message)
		lastMirrorDegradedLog.Store(time.Now().Unix())
	}

	// addScheduledTask registers a built-in task under its AI.md PART 19 id; the schedule
	// and enabled state come from server.scheduler.tasks, falling back to the built-in default
	addScheduledTask := func(name string, fn func() error) {
		schedule := cfg.Server.Scheduler.SchedulerTaskSettings(name).Schedule
		if err := taskScheduler.AddTask(name, schedule, fn); err != nil {
			log.Printf("WARNING: Failed to schedule task '%s': %v", name, err)
		}
	}
	samlRotationService := service.NewSAMLService()
	if len(samlRotationService.Providers()) > 0 {
		addScheduledTask("saml_cert_rotation", func() error {
			err := samlRotationService.RotateExpiringSAMLSPCertificates()
			if err == nil {
				return nil
			}
			if noticeErr := service.NotifySAMLRotationFailure(err); noticeErr != nil {
				return fmt.Errorf("%w; notify administrators: %v", err, noticeErr)
			}
			return err
		})
	}
	addScheduledTask("database_vacuum", func() error {
		foundSQLite := false
		for _, store := range []*database.Store{dualDB.GetServerStore(), dualDB.GetUsersStore()} {
			if store == nil || !store.IsSQLite() {
				continue
			}
			foundSQLite = true
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			err := store.Vacuum(ctx)
			cancel()
			if err != nil {
				return fmt.Errorf("vacuum SQLite database: %w", err)
			}
		}
		if !foundSQLite {
			return nil
		}
		return nil
	})
	// The database probe checks both SQLite pools and gives each configured
	// database its own five-second deadline.
	databaseCheckSchedule := cfg.Server.Notifications.DatabaseError.CheckInterval
	if databaseCheckSchedule == "" {
		databaseCheckSchedule = "1m"
	}
	addScheduledTaskWithSchedule := func(name, schedule string, fn func() error) {
		if err := taskScheduler.AddTask(name, "@every "+schedule, fn); err != nil {
			log.Printf("WARNING: Failed to schedule task '%s': %v", name, err)
		}
	}
	if dualDB.Mirror != nil && database.RemoteDatabaseConfigured() {
		mirrorSyncInterval := strings.TrimSpace(cfg.Server.Database.Cache.SyncInterval)
		if mirrorSyncInterval == "" {
			mirrorSyncInterval = config.DefaultDatabaseMirrorConfig().SyncInterval
		}
		addScheduledTaskWithSchedule("database_mirror_sync", mirrorSyncInterval, func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			wasDegraded := dualDB.Mirror.State() == "degraded"
			if err := dualDB.SyncMirror(ctx); err != nil {
				if dualDB.Mirror.State() == "degraded" && mirrorAlertActive.Load() {
					lastLogged := lastMirrorDegradedLog.Load()
					if lastLogged == 0 || time.Since(time.Unix(lastLogged, 0)) >= 15*time.Minute {
						logMirrorDegraded(err)
					}
				}
				log.Printf("WARN: remote database mirror synchronization failed; the remote database remains authoritative")
				return nil
			}
			if wasDegraded {
				log.Printf("INFO: remote database mirror replay and full sync completed")
			}
			return nil
		})
	}
	addScheduledTaskWithSchedule("database_check", databaseCheckSchedule, func() error {
		if !cfg.Server.Notifications.Enabled || !cfg.Server.Notifications.DatabaseError.Enabled {
			return nil
		}
		if dualDB.Mirror != nil && dualDB.Mirror.State() == "degraded" {
			return nil
		}
		var probeErr error
		for _, store := range []*database.Store{dualDB.GetServerStore(), dualDB.GetUsersStore()} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := store.Probe(ctx)
			cancel()
			if err != nil {
				probeErr = err
				break
			}
		}
		if probeErr == nil {
			if databaseAlert.Recover() {
				log.Printf("INFO: Database connection recovered")
			}
			return nil
		}
		if !cfg.Server.Notifications.Enabled || !cfg.Server.Notifications.DatabaseError.Enabled {
			return nil
		}
		now := time.Now()
		threshold := cfg.Server.Notifications.DatabaseError.Failures
		if threshold <= 0 {
			threshold = 3
		}
		repeat, err := time.ParseDuration(cfg.Server.Notifications.DatabaseError.Repeat)
		if err != nil || repeat <= 0 {
			repeat = 24 * time.Hour
		}
		if !databaseAlert.RecordFailure(now, threshold, repeat) {
			return nil
		}
		safeError := redactDatabaseError(probeErr, cfg.Server.Database)
		log.Printf("WARN: database connection unavailable since %s: %s", databaseAlert.first.Format(time.RFC3339), safeError)
		if err := sendInfrastructureAlert(smtpService, dualDB.GetUsersStore(), "database_error", map[string]any{"since": databaseAlert.first.Format(time.RFC3339), "error": safeError}); err != nil {
			return err
		}
		databaseAlert.MarkSent(now)
		return nil
	})
	addScheduledTask("database_integrity_check", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return service.RunDatabaseIntegrityChecks(ctx, dualDB.GetUsersStore(), dualDB.GetServerStore())
	})
	diskCheckSchedule := cfg.Server.Notifications.DiskLow.CheckInterval
	if diskCheckSchedule == "" {
		diskCheckSchedule = "5m"
	}
	addScheduledTaskWithSchedule("disk_check", diskCheckSchedule, func() error {
		if !cfg.Server.Notifications.Enabled || !cfg.Server.Notifications.DiskLow.Enabled {
			return nil
		}
		threshold := cfg.Server.Notifications.DiskLow.ThresholdPercent
		if threshold <= 0 {
			threshold = 85
		}
		repeat, err := time.ParseDuration(cfg.Server.Notifications.DiskLow.Repeat)
		if err != nil || repeat <= 0 {
			repeat = 24 * time.Hour
		}
		volumePaths := []string{paths.GetDataDir(), paths.GetLogDir(), paths.GetBackupDir()}
		seen := make(map[string]bool)
		for _, dir := range volumePaths {
			volume, err := scheduler.DiskVolumeID(dir)
			if err != nil {
				continue
			}
			if seen[volume] {
				continue
			}
			seen[volume] = true
			total, totalErr := backup.VolumeTotalBytes(dir)
			free, freeErr := backup.VolumeFreeBytes(dir)
			if totalErr != nil || freeErr != nil || total <= 0 {
				continue
			}
			percent := int(float64(total-free) / float64(total) * 100)
			if diskAlertRecovered(percent, threshold) {
				if _, active := diskAlerts[volume]; active {
					delete(diskAlerts, volume)
					log.Printf("INFO: Disk space recovered on %s", dir)
				}
				continue
			}
			now := time.Now()
			last := diskAlerts[volume]
			if !diskAlertDue(percent, threshold, last, now, repeat) {
				continue
			}
			log.Printf("WARN: disk space low on %s: %d%% used, %d bytes free", dir, percent, free)
			if err := sendInfrastructureAlert(smtpService, dualDB.GetUsersStore(), "disk_low", map[string]any{"path": dir, "used_percent": percent, "free": humanReadableBytes(free), "threshold_percent": threshold}); err != nil {
				return err
			}
			diskAlerts[volume] = now
		}
		return nil
	})

	// Register log rotation task - AI.md PART 19: daily at midnight
	addScheduledTask("log_rotation", func() error {
		return appLogger.RotateLogs()
	})

	// Register cleanup tasks - AI.md PART 19: session cleanup every 15 minutes
	addScheduledTask("session_cleanup", func() error {
		return scheduler.CleanupOldSessions()
	})

	// AI.md PART 19: token cleanup every 15 minutes
	addScheduledTask("token_cleanup", func() error {
		if err := scheduler.CleanupExpiredTokens(); err != nil {
			return err
		}
		// AI.md PART 11 "Retirement": expired previous secrets are deleted, and the keys that reached
		// their automatic rotation interval are rotated
		rotated, err := secretStore.Maintain()
		for _, name := range rotated {
			log.Printf("INFO: rotated %s after reaching its rotation interval", name)
		}
		if err != nil {
			return err
		}
		retired, retireErr := encryptionRotator.RetireExpired()
		if retired {
			log.Printf("INFO: retired the previous encryption key after its grace period")
		}
		return retireErr
	})

	addScheduledTask("rate_limit_cleanup", func() error {
		return scheduler.CleanupRateLimitCounters()
	})

	addScheduledTask("audit_log_cleanup", func() error {
		if err := scheduler.CleanupOldAuditLogs(); err != nil {
			return err
		}
		store := dualDB.GetServerStore()
		cutoff := time.Now().UTC().Add(-30 * 24 * time.Hour).Unix()
		if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, `DELETE FROM learned_origins WHERE observed_at < ?`, cutoff); err != nil {
			return fmt.Errorf("delete expired learned origins: %w", err)
		}
		rows, err := database.QueryContext(context.Background(), store, database.TimeoutSimpleSelect, `SELECT host FROM learned_origins ORDER BY observed_at DESC, host ASC`)
		if err != nil {
			return fmt.Errorf("list learned origins for size limit: %w", err)
		}
		var expired []string
		for index := 0; rows.Next(); index++ {
			var host string
			if err := rows.Scan(&host); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan learned origin for size limit: %w", err)
			}
			if index >= 1000 {
				expired = append(expired, host)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate learned origins for size limit: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close learned origin size query: %w", err)
		}
		for _, host := range expired {
			if _, err := database.ExecContext(context.Background(), store, database.TimeoutWrite, `DELETE FROM learned_origins WHERE host = ?`, host); err != nil {
				return fmt.Errorf("prune learned origin %q: %w", host, err)
			}
		}
		return middleware.LoadLearnedCORSHosts(context.Background(), store)
	})

	// Closed security reports are deleted server.security.reports.retention_days after closing (PART 11)
	addScheduledTask("security_report_cleanup", func() error {
		serverDB := database.GetServerStore()
		if serverDB == nil {
			return nil
		}
		days := (&model.SettingsModel{Store: serverDB}).GetInt("server.security.reports.retention_days", 365)
		if _, err := handler.PurgeSecurityReports(serverDB, days); err != nil {
			return err
		}
		manager := service.NewPGPKeyManager(serverDB, filepath.Join(paths.GetConfigDir(), "security"))
		return manager.CleanupOldPrivateKey(time.Now().UTC())
	})

	addScheduledTask("keyserver_retry", func() error {
		serverDB := database.GetServerStore()
		if serverDB == nil {
			return nil
		}
		manager := service.NewPGPKeyManager(serverDB, filepath.Join(paths.GetConfigDir(), "security"))
		return manager.RetryKeyserverPublishes(context.Background())
	})

	// Register weather alert checks - run every 5 minutes per IDEA.md
	addScheduledTask("weather_alert_check", func() error {
		return weatherNotifications.CheckWeatherAlerts()
	})

	// Expire stale weather alerts from user_weather_alerts every 5 minutes
	addScheduledTask("weather_alert_expire", func() error {
		usersDB := database.GetUsersStore()
		if usersDB == nil {
			return nil
		}
		// Comparing expires_at against datetime('now') in SQL silently matches nothing when a
		// row was written in a non-UTC or non-canonical layout, so the cutoff is applied in Go
		_, err := dbtime.DeleteRowsWithTimestampBefore(context.Background(), usersDB, "user_weather_alerts", "id", "expires_at", time.Now().UTC(), false)
		return err
	})

	// Register daily forecast - AI.md PART 19: run once per day at 7 AM
	addScheduledTask("weather_daily_forecast", func() error {
		return weatherNotifications.SendDailyForecast()
	})

	// Register notification queue processing - run every 2 minutes
	addScheduledTask("notification_queue", func() error {
		return deliverySystem.ProcessQueue()
	})

	// Register cleanup of old delivered notifications - daily
	// Keep 30 days
	addScheduledTask("notification_delivery_cleanup", func() error {
		return deliverySystem.CleanupOld(30)
	})

	// AI.md PART 19: backup daily at 02:00
	addScheduledTask("backup_daily", func() error {
		return scheduler.CreateSystemBackup()
	})

	// AI.md PART 19: backup_hourly is an hourly incremental, disabled by default through server.scheduler.tasks.backup_hourly.enabled
	addScheduledTask("backup_hourly", func() error {
		return scheduler.BackupHourlyTask(dirPaths.Config, dirPaths.Data)()
	})

	// AI.md PART 19: SSL renewal check daily at 03:00
	addScheduledTask("ssl_renewal", func() error {
		if runtimeTLS := activeTLSRuntime.Load(); runtimeTLS != nil {
			return runtimeTLS.Renew()
		}
		return nil
	})

	// AI.md PART 19: self health check every 5 minutes
	addScheduledTask("healthcheck_self", func() error {
		return scheduler.SelfHealthCheck()
	})
	addScheduledTask("public_ip_refresh", func() error {
		return service.RefreshPublicIPSnapshot()
	})
	if cfg.Server.Scheduler.SchedulerTaskSettings("public_ip_refresh").Enabled {
		go func() {
			if err := service.RefreshPublicIPSnapshot(); err != nil {
				log.Printf("WARNING: public IP refresh failed: %v", err)
			}
		}()
	}
	addScheduledTaskWithSchedule("health_probe", "30s", func() error {
		handler.RefreshCoreHealthChecks(dualDB.GetServerStore())
		return nil
	})

	// AI.md PART 19: Tor health check every 10 minutes (when Tor installed)
	addScheduledTask("tor_health", func() error {
		return scheduler.CheckOverlayHealth("tor", torService, true)
	})

	// AI.md PART 19: I2P provider health check every 10 minutes (only registered when the I2P eepsite is opted in)
	if cfg.Server.I2P.Enabled {
		addScheduledTask("i2p_health", func() error {
			return scheduler.CheckOverlayHealth("i2p", i2pManager, true)
		})
	}

	// Register weather cache refresh - run every 15 minutes per IDEA.md
	// Proactively fetches weather for all saved user locations to warm the in-process cache.
	addScheduledTask("weather_cache_refresh", func() error {
		usersDB := database.GetUsersStore()
		if usersDB == nil {
			return nil
		}
		rows, err := database.QueryContext(context.Background(), usersDB, database.TimeoutSimpleSelect, `SELECT DISTINCT latitude, longitude FROM user_saved_locations LIMIT 100`)
		if err != nil {
			return fmt.Errorf("failed to list saved locations for the weather refresh: %w", err)
		}
		defer func() {
			if err := rows.Close(); err != nil {
				log.Printf("WARNING: failed to close weather cache refresh rows: %v", err)
			}
		}()
		count := 0
		for rows.Next() {
			var lat, lon float64
			if err := rows.Scan(&lat, &lon); err != nil {
				continue
			}
			_, _ = weatherService.GetCurrentWeather(lat, lon, "metric")
			count++
		}
		log.Printf("INFO: Weather cache refreshed for %d location(s)", count)
		return nil
	})

	// AI.md PART 19: GeoIP database update weekly on Sunday at 03:00. Task activity goes to the log only, never the console.
	addScheduledTask("geoip_update", func() error {
		log.Printf("INFO: GeoIP database update starting")
		if err := geoipService.UpdateDatabase(); err != nil {
			log.Printf("WARNING: GeoIP update failed: %v", err)
			return err
		}
		return nil
	})

	// AI.md PART 19: blocklist update daily at 04:00
	addScheduledTask("blocklist_update", func() error {
		if !blocklistManager.Config().AutoUpdate {
			return nil
		}
		results := blocklistManager.UpdateAll(context.Background(), false)
		for _, result := range results {
			if result.Status == "error" {
				return fmt.Errorf("blocklist source %s update failed: %s", result.ID, result.ErrorCode)
			}
		}
		return nil
	})

	// AI.md PART 19: CVE database update daily at 05:00
	addScheduledTask("cve_update", func() error {
		return scheduler.UpdateCVEDatabase()
	})

	// AI.md PART 19: check for eligible updates daily at 06:00. Notifications
	// are keyed by release version so retries and later checks do not duplicate them.
	addScheduledTask("update_check", func() error {
		current := config.GetGlobalConfig()
		if current == nil {
			current = cfg
		}
		release, err := cli.ScheduledRelease(current.Server.Update.Branch, handler.Version, current.Server.Update.DeferDays, time.Now().UTC())
		if err != nil {
			return err
		}
		latest := handler.Version
		if release != nil {
			latest = release.TagName
		}
		if err := handler.PersistUpdateCheck(dualDB.GetServerStore(), current.Server.Update.Branch, handler.Version, latest, release != nil, time.Now().UTC()); err != nil {
			return err
		}
		if release == nil {
			return nil
		}
		if current.Server.Update.AutoInstall {
			failedVersion, failedErr := updater.FailedVersion()
			if failedErr != nil {
				return fmt.Errorf("read failed update version: %w", failedErr)
			}
			if failedVersion == release.TagName {
				appLogger.Audit("system", "update.install_skipped", "update", "reason=previous_failure", release.TagName, "", "", true, "")
			} else if privilege.StartedAsRoot() {
				if err := cli.StageReleaseUpdate(release, filepath.Join(paths.GetDataDir(), "update")); err != nil {
					return err
				}
				restartPending.Store(true)
				select {
				case restartRequested <- struct{}{}:
				default:
				}
				return nil
			} else {
				appLogger.Audit("system", "update.install_skipped", "update", "reason=not_elevated", release.TagName, "", "", true, "")
			}
		}
		if notificationService == nil {
			return fmt.Errorf("update notification service is not initialized")
		}
		admins, err := (&model.AdminModel{Store: dualDB.GetUsersStore()}).GetAll()
		if err != nil {
			return err
		}
		title := "Update available"
		for _, admin := range admins {
			var exists int
			err := dualDB.GetUsersStore().QueryRowContext(context.Background(), `SELECT COUNT(*) FROM admin_notifications WHERE admin_id = ? AND title = ? AND message = ?`, admin.ID, title, release.TagName).Scan(&exists)
			if err != nil {
				return err
			}
			if exists > 0 {
				continue
			}
			action := &model.NotificationAction{Label: "Review update", URL: "/server/" + current.GetAdminPath() + "/updates"}
			if _, err := notificationService.SendAdminNotification(int(admin.ID), model.NotificationTypeInfo, model.NotificationDisplayBanner, title, release.TagName, action); err != nil {
				log.Printf("Failed to notify admin about update %s: %v", release.TagName, err)
			}
			if _, err := notificationService.SendAdminNotification(int(admin.ID), model.NotificationTypeInfo, model.NotificationDisplayCenter, title, release.TagName, action); err != nil {
				log.Printf("Failed to add update notification center item %s: %v", release.TagName, err)
			}
		}
		return nil
	})

	// AI.md PART 19 line 24792: cluster.heartbeat every 30 seconds (cluster mode only)
	// This is a LOCAL task - runs on every node (not a global task)
	nodeIDForHeartbeat, _ := os.Hostname()
	if nodeIDForHeartbeat == "" {
		nodeIDForHeartbeat = "default"
	}
	addScheduledTask("cluster_heartbeat", func() error {
		return scheduler.ClusterHeartbeat(nodeIDForHeartbeat)
	})

	// Initialize task history table for scheduler tracking
	if err := taskScheduler.InitTaskHistoryTable(); err != nil {
		fmt.Printf("%s Failed to initialize task history table: %v\n", display.Emoji("❌", "[FAIL]"), err)
		// DB connection failure (AI.md PART 8: exit code 3).
		log.Printf("Failed to initialize task history table: %v", err)
		hooks.exitProcess(3)
	}

	// Schedule WebUI notification cleanup tasks (TEMPLATE.md Part 25)
	// Note: NotificationCleaner will be initialized after NotificationService is created
	// Cleanup scheduled for 02:00 UTC, Limit enforcement at 03:00 UTC

	// Create services
	earthquakeService := service.NewEarthquakeService()
	hurricaneService := service.NewHurricaneService()
	severeWeatherService := service.NewSevereWeatherService()

	// Pre-warm earthquake cache every 1 minute (USGS feed per features-rules)
	addScheduledTask("earthquake_poll", func() error {
		_, _ = earthquakeService.GetEarthquakes("all_hour")
		return nil
	})

	// Pre-warm hurricane cache every 15 minutes (NOAA NHC per features-rules)
	addScheduledTask("hurricane_poll", func() error {
		_, _ = hurricaneService.GetActiveStorms()
		return nil
	})

	// Start after all tasks have been registered so startup recovery and the
	// scheduler's startup task list cover the complete task set.
	taskScheduler.StartScheduler()
	handler.RefreshCoreHealthChecks(dualDB.GetServerStore())

	// Create handlers
	weatherHandler := handler.NewWeatherHandler(weatherService, locationEnhancer)
	apiHandler := handler.NewAPIHandler(weatherService, locationEnhancer)
	webHandler := handler.NewWebHandler(weatherService, locationEnhancer)
	earthquakeHandler := handler.NewEarthquakeHandler(earthquakeService, weatherService, locationEnhancer)
	hurricaneHandler := handler.NewHurricaneHandler(hurricaneService)
	severeWeatherHandler := handler.NewSevereWeatherHandler(severeWeatherService, locationEnhancer, weatherService)
	moonHandler := handler.NewMoonHandler(weatherService, locationEnhancer)
	historyHandler := handler.NewHistoryHandler(weatherService, settingsModel)

	// Create auth handlers
	authHandler := &handler.AuthHandler{DB: db, SAML: samlAuthHandler}
	authAPIHandler := handler.NewAuthAPIHandler(db)
	twoFAHandler := &handler.TwoFactorHandler{DB: db}
	passkeyHandler := handler.NewPasskeyHandler(db)
	setupHandler := &handler.SetupHandler{DB: db}
	dashboardHandler := &handler.DashboardHandler{DB: db}
	adminHandler := &handler.AdminHandler{DB: db}
	// Server Admin accounts, preferences, invites and passkeys live in users.db (AI.md PART 12)
	adminAccountsDB := database.GetUsersStore()
	adminPasskeyHandler := handler.NewAdminPasskeyHandler(adminAccountsDB)
	adminTOTPHandler := handler.NewAdminTOTPHandler(adminAccountsDB)
	adminEmailProfileHandler := &handler.AdminEmailProfileHandler{DB: adminAccountsDB}
	adminInviteService := service.NewAdminInviteService(adminAccountsDB, "", smtpService)
	userInviteModel := &model.UserInviteModel{Store: database.GetUsersStore()}
	locationHandler := &handler.LocationHandler{
		DB:               db,
		WeatherService:   weatherService,
		LocationEnhancer: locationEnhancer,
	}

	// Initialize WebSocket Hub for real-time notifications (TEMPLATE.md Part 25)
	wsHub := service.NewWebSocketHub()
	// Start hub in goroutine
	go wsHub.RunWebSocketHub()

	// Initialize Notification Service (TEMPLATE.md Part 25 - WebUI Notifications)
	notificationService = &service.NotificationService{
		UserDB:     dualDB.GetUsersStore(),
		ServerDB:   dualDB.GetServerStore(),
		WSHub:      wsHub,
		UserNotif:  &model.UserNotificationModel{Store: dualDB.GetUsersStore()},
		AdminNotif: &model.AdminNotificationModel{Store: dualDB.GetUsersStore()},
		Prefs:      &model.NotificationPreferencesModel{UserStore: dualDB.GetUsersStore()},
	}
	if dualDB.Mirror != nil {
		reportMirrorTransition := func(previous, next string, cause error) {
			if next == "degraded" {
				if !mirrorAlertActive.CompareAndSwap(false, true) {
					return
				}
				logMirrorDegraded(cause)
				appLogger.Audit("system", "database.degraded", "database", "", "", "", "", true, "")
				go func() {
					safeError := redactDatabaseError(cause, cfg.Server.Database)
					if err := sendInfrastructureAlert(smtpService, dualDB.GetUsersStore(), "database_error", map[string]any{"since": time.Now().UTC().Format(time.RFC3339), "error": safeError}); err != nil {
						appLogger.Error("Failed to send database degraded notification")
					}
					admins, err := (&model.AdminModel{Store: dualDB.GetUsersStore()}).GetAll()
					if err != nil {
						appLogger.Error("Failed to load administrators for database degraded notification")
						return
					}
					translations := i18n.GetGlobalI18n()
					for _, admin := range admins {
						if !admin.IsActive {
							continue
						}
						lang := getAdminEmailPreferences(dualDB.GetUsersStore(), admin.ID).Language
						if lang == "" {
							lang = "en"
						}
						title, message := "Database degraded", "The server is using the local database mirror. Changes will sync when the remote database recovers."
						if translations != nil {
							title = translations.T(lang, "admin.database.degraded_notification_title")
							message = translations.T(lang, "admin.database.degraded_notification_message")
						}
						if _, err := notificationService.SendAdminNotification(int(admin.ID), model.NotificationTypeError, model.NotificationDisplayBanner, title, message, nil); err != nil {
							appLogger.Error("Failed to deliver database degraded notification")
						}
					}
				}()
				return
			}
			if next != "connected" || previous != "degraded" || !mirrorAlertActive.Swap(false) {
				return
			}
			appLogger.Info("Remote database mirror replay and full synchronization completed")
			appLogger.Audit("system", "database.recovered", "database", "", "", "", "", true, "")
			go func() {
				admins, err := (&model.AdminModel{Store: dualDB.GetUsersStore()}).GetAll()
				if err != nil {
					appLogger.Error("Failed to load administrators for database recovery notification")
					return
				}
				translations := i18n.GetGlobalI18n()
				for _, admin := range admins {
					if !admin.IsActive {
						continue
					}
					lang := getAdminEmailPreferences(dualDB.GetUsersStore(), admin.ID).Language
					if lang == "" {
						lang = "en"
					}
					title, message := "Database recovered", "The remote database is available and the local mirror is synchronized."
					if translations != nil {
						title = translations.T(lang, "admin.database.recovered_notification_title")
						message = translations.T(lang, "admin.database.recovered_notification_message")
					}
					if _, err := notificationService.SendAdminNotification(int(admin.ID), model.NotificationTypeSuccess, model.NotificationDisplayCenter, title, message, nil); err != nil {
						appLogger.Error("Failed to deliver database recovery notification")
					}
				}
			}()
		}
		if dualDB.Mirror.SetTransitionHandler(reportMirrorTransition) == "degraded" {
			reportMirrorTransition("connected", "degraded", errors.New("remote database unavailable"))
		}
		dualDB.Mirror.SetConflictHandler(func(table, key, localUpdatedAt, remoteUpdatedAt string) {
			appLogger.Audit("system", "database.sync_conflict", table, "row_key="+key+"; local_updated_at="+localUpdatedAt, "remote_updated_at="+remoteUpdatedAt, "", "", false, "remote row changed")
		})
	}
	if err := relayUpdateEvents(dirPaths.Data, appLogger, smtpService, dualDB.GetUsersStore(), notificationService); err != nil {
		appLogger.Error("Failed to deliver update transaction events: %v", err)
	}

	// Create WebUI notification API handlers (TEMPLATE.md Part 25)
	notificationAPIHandler := &handler.NotificationAPIHandlers{
		NotificationService: notificationService,
		WSHub:               wsHub,
	}

	adminSettingsHandler := &handler.AdminSettingsHandler{
		DB:                  db,
		NotificationService: notificationService,
	}

	// Legacy notification handler (for email notifications only) - reads per-user notification
	// rows, which live in users.db
	notificationHandler := &handler.NotificationHandler{DB: dualDB.GetUsersStore()}

	// Create notification system handlers - channels/queue/history/templates are all declared
	// in database.ServerSchema, while the per-user channel preferences and subscriptions the
	// preferences handler edits are declared in database.UsersSchema
	channelHandler := handler.NewNotificationChannelHandler(dualDB.GetServerStore())
	preferencesHandler := handler.NewNotificationPreferencesHandler(dualDB.GetUsersStore())
	templateHandler := handler.NewNotificationTemplateHandler(dualDB.GetServerStore())
	metricsHandler := handler.NewNotificationMetricsHandler(notificationMetrics)

	// Initialize WebUI Notification Cleanup Scheduler (TEMPLATE.md Part 25)
	notificationCleaner := scheduler.NewNotificationCleaner(notificationService)
	// Daily at 2 AM UTC
	taskScheduler.ScheduleNotificationCleanup(notificationCleaner, "02:00")
	// Daily at 3 AM UTC
	taskScheduler.ScheduleNotificationLimitEnforcement(notificationCleaner, "03:00")

	// Create scheduler handler for task management
	schedulerHandler := handler.NewSchedulerHandler(taskScheduler)

	// Create Tor admin handler
	torAdminHandler := handler.NewTorAdminHandler(torService, dirPaths.Data)

	// Create I2P admin handler (AI.md PART 32.2)
	i2pAdminHandler := handler.NewI2PAdminHandler(i2pManager, settingsModel, dirPaths.Data)
	adminNetworkHandler := &handler.AdminNetworkHandler{Tor: torAdminHandler, I2P: i2pAdminHandler, Blocklists: blocklistManager}

	// Create email template handler
	emailTemplateHandler := handler.NewEmailTemplateHandler(filepath.Join("src", "server", "template"))

	// Create logs handler
	logsHandler := handler.NewLogsHandler(dirPaths.Log)

	// Create admin settings handlers
	adminUsersHandler := &handler.AdminUsersHandler{ConfigPath: configPath}
	adminAuthHandler := &handler.AdminAuthSettingsHandler{ConfigPath: configPath}
	adminWeatherHandler := &handler.AdminWeatherHandler{ConfigPath: configPath}
	adminNotificationsHandler := &handler.AdminNotificationsHandler{ConfigPath: configPath, UsersDB: database.GetUsersStore()}
	adminGeoIPHandler := &handler.AdminGeoIPHandler{DataDir: dirPaths.Data, Scheduler: taskScheduler}
	adminBlocklistHandler := &handler.AdminBlocklistHandler{Manager: blocklistManager}

	// Create user settings handler (AI.md PART 34: Multi-user support)
	userSettingsHandler := handler.NewUserSettingsHandler(db)
	userConsentHandler := handler.NewUserConsentHandler(database.GetUsersStore())
	privacyRequestHandler := handler.NewPrivacyRequestHandler(database.GetUsersStore())
	privacyWorkerID := strings.TrimSpace(cfg.Server.Cluster.NodeID)
	if privacyWorkerID == "" {
		privacyWorkerID = util.GetFQDN()
	}
	if privacyWorkerID == "" {
		privacyWorkerID = "local"
	}
	addScheduledTask("privacy_request_worker", func() error {
		return privacyRequestHandler.ProcessPrivacyRequests(context.Background(), privacyWorkerID)
	})
	addScheduledTask("breach_notification_worker", func() error {
		return service.ProcessBreachNotifications(context.Background(), database.GetUsersStore(), database.GetServerStore(), smtpService, "wthr")
	})
	addScheduledTask("compliance_report_worker", func() error {
		return handler.ProcessComplianceReports(context.Background(), database.GetServerStore())
	})
	addScheduledTask("privacy_request_cleanup", func() error {
		return privacyRequestHandler.CleanupPrivacyRequests(context.Background())
	})
	addScheduledTask("moderation_user_purge", func() error {
		return scheduler.CleanupPurgedModerationUsers()
	})

	// Create user public handler (AI.md PART 34: Public profiles, avatars)
	userPublicHandler := handler.NewUserPublicHandler(db)

	// AI.md PART 8 step 8e: the ports were decided before the privilege drop
	httpPortInt, httpsPortInt := startupPorts.HTTP, startupPorts.HTTPS

	// AI.md PART 8 step 13: a server.yml that has no server.port gets the determined port saved in it
	if cfg != nil && cfg.Server.Port == nil {
		if httpsPortInt == 0 {
			cfg.Server.Port = httpPortInt
		} else {
			cfg.Server.Port = startupPorts.Spec
		}
		if err := config.SaveConfig(cfg); err != nil {
			log.Printf("WARNING: could not save server.port to server.yml: %v", err)
		}
	}

	port := fmt.Sprintf("%d", httpPortInt)

	// Get listen address - auto-detect reverse proxy and IPv6 support
	// AI.md PART 5: LISTEN env var
	listenAddress := os.Getenv("LISTEN")
	if listenAddress == "" && startupSettings.Address != "" && cfg != nil {
		listenAddress = strings.TrimSpace(cfg.Server.Address)
	}

	// Check if listenAddress contains a port (e.g., "127.0.0.1:8080" or "[::]:8080")
	if listenAddress != "" && strings.Contains(listenAddress, ":") {
		// Try to split host and port
		host, portStr, err := net.SplitHostPort(listenAddress)
		if err == nil && portStr != "" {
			// Successfully parsed - update both listenAddress and port
			listenAddress = host
			if parsedPort, err := strconv.Atoi(portStr); err == nil && parsedPort > 0 && parsedPort < 65536 {
				httpPortInt = parsedPort
				port = portStr
			}
		}
	}

	// AI.md PART 5 port rules: which listen ports serve plain HTTP and which serve HTTPS
	sslSettings := config.SSLConfig{}
	if cfg != nil {
		sslSettings = cfg.Server.SSL
	}
	plainPort, securePort := planListeners(httpPortInt, httpsPortInt, sslSettings.Enabled)

	networkMode := ""
	if listenAddress == "" {
		// Auto-detect IPv6 support and use dual-stack if available.
		listenAddress = getDefaultListenAddress()
		if listenAddress == "::" {
			networkMode = " (dual-stack: IPv4 + IPv6)"
		} else {
			networkMode = " (IPv4 only)"
		}
	}

	// Print startup messages
	// Format display address correctly for IPv6
	displayAddr := listenAddress
	if listenAddress == "::" {
		displayAddr = "[::]"
	}
	appLogger.Info("Data directory: %s", dirPaths.Data)
	appLogger.Info("Config directory: %s", dirPaths.Config)
	appLogger.Info("Log directory: %s", dirPaths.Log)

	// Initialize SSL manager
	sslCertsDir := paths.GetCertsPath(dirPaths)
	sslManager := ssl.NewSSLManager(sslCertsDir)
	httpsPort := securePort

	// Create SSL handler with runtime-detected HTTPS address
	httpsAddr := fmt.Sprintf("127.0.0.1:%d", securePort)
	sslHandler := handler.NewSSLHandler(sslCertsDir, db, httpsAddr)

	// Create the admin metrics handler over the process registry
	metricsConfigHandler := handler.NewAdminMetricsHandler(prometheus.DefaultGatherer)

	// Create logging handler
	loggingHandler := handler.NewLoggingHandler(dirPaths.Log)

	// Create admin web handler (robots.txt, security.txt)
	adminWebHandler := handler.NewAdminWebHandler(db)
	adminBrandingHandler := handler.NewAdminBrandingHandler()
	operatorTokenHandler := handler.NewAdminOperatorTokenHandler()
	encryptionKeyHandler := handler.NewAdminEncryptionKeyHandler()

	// AI.md PART 15: find a certificate in the lookup order; with none anywhere the server
	// starts on a self-signed one so first run works with zero config, and Let's Encrypt
	// (when enabled) replaces it once the listeners are up
	var tlsConfig *tls.Config
	tlsFQDN := resolvedFQDN
	if securePort > 0 {
		var tlsErr error
		tlsConfig, tlsErr = prepareTLS(sslManager, sslSettings, tlsFQDN)
		if tlsErr != nil {
			// Certificate failure at startup (AI.md PART 8: exit code 2 = config-directed path unusable).
			log.Printf("Failed to prepare TLS: %v", tlsErr)
			fmt.Fprintf(os.Stderr, "Failed to prepare TLS: %v\n", tlsErr)
			hooks.exitProcess(2)
		}
		runtime := newTLSRuntime(sslManager, sslSettings, tlsFQDN)
		runtime.SetServerDB(dualDB.GetServerStore())
		activeTLSRuntime.Store(runtime)
		sslHandler.SetCertificateHooks(sslManager, func() {
			if _, err := sslManager.CheckExistingCerts(tlsFQDN); err != nil {
				log.Printf("WARNING: could not load the new certificate: %v", err)
			}
		})
	}

	// Set directory paths for handlers
	handler.SetDirectoryPaths(dirPaths.Data, dirPaths.Log)

	// Set build info for handler package
	handler.SetBuildInfo(Version, BuildDate, CommitID)

	// Health check endpoints (AI.md PART 13)
	// The health route table also includes the explicit API .txt response.
	// registerHealthRoutes mounts those routes and the optional root alias.
	registerHealthRoutes(r, cfg.GetAPIPath(), cfg.IsHealthzRootAliasEnabled(),
		handler.HealthCheck(db, startTime), handler.APIHealthCheck(db, startTime))

	// Metrics endpoints (AI.md PART 21) - internal only, per-service bearer tokens
	prometheusMetricsHandler := handler.NewMetricsHandler(cfg.Server.Metrics, dirPaths.Log)
	registerMetricsRoutes(r, cfg.GetAPIPath(), prometheusMetricsHandler.RootAliasEnabled(),
		prometheusMetricsHandler.ServeMetricsService)

	// A service with no configured token is disabled; record why once, in the log
	// file only, and never record the token values themselves
	if cfg.Server.Metrics.Enabled && !cfg.Server.Metrics.Auth.AllowUnauthenticated {
		for _, service := range []string{handler.MetricServicePrometheus, handler.MetricServiceGrafana, handler.MetricServiceLoki} {
			if cfg.Server.Metrics.Auth.Tokens[service] == "" {
				appLogger.Server("Metrics service %s disabled: no bearer token configured", service)
			}
		}
	}

	// System and Go runtime metric collection (AI.md PART 21)
	var systemCollector *metric.SystemCollector
	if cfg.Server.Metrics.Enabled && (cfg.Server.Metrics.IncludeSystem || cfg.Server.Metrics.IncludeRuntime) {
		systemCollector = metric.NewSystemCollector(dirPaths.Data, metric.DefaultCollectInterval,
			cfg.Server.Metrics.IncludeSystem, cfg.Server.Metrics.IncludeRuntime)
		systemCollector.StartSystemCollector()
	}

	// security.txt endpoint (RFC 9116 - TEMPLATE.md PART 25)
	r.Get("/.well-known/security.txt", adminWebHandler.ServeSecurityTxt)
	// Project PGP public key (PART 11); 404 until a keypair exists
	r.Get("/.well-known/pgp-key.asc", handler.ServePGPKey())
	// AI.md PART 16: /.well-known/security.txt is canonical; /security.txt is not served (404)

	// /.well-known/change-password redirect (TEMPLATE.md PART 25)
	// AI.md PART 16: signed-in users go to their password settings, everyone else to the reset flow
	changePasswordHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		target := "/server/auth/password/forgot"
		if c, err := r.Cookie(middleware.UserSessionCookieName()); err == nil && c.Value != "" {
			target = "/users/security/password"
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	r.Get("/.well-known/change-password", changePasswordHandler)
	adminWebHandler.SetChangePasswordHandler(changePasswordHandler)

	// /.well-known/acme-challenge/:token - Let's Encrypt HTTP-01 challenge (TEMPLATE.md Part 8)
	r.Get("/.well-known/acme-challenge/{token}", func(w http.ResponseWriter, r *http.Request) {
		token := chi.URLParam(r, "token")
		keyAuth, ok := service.GetGlobalHTTP01Provider().GetKeyAuth(token)
		if !ok {
			writeText(w, http.StatusNotFound, "")
			return
		}
		writeText(w, http.StatusOK, "%s", keyAuth)
	})

	// robots.txt endpoint
	r.Get("/robots.txt", adminWebHandler.ServeRobotsTxt)
	r.Head("/robots.txt", adminWebHandler.ServeRobotsTxt)

	// sitemap.xml endpoint (AI.md PART 16: always served, public pages robots.txt allows)
	r.Get("/sitemap.xml", adminWebHandler.ServeSitemap)
	r.Head("/sitemap.xml", adminWebHandler.ServeSitemap)

	// feed.xml (Atom 1.0) and rss.xml (RSS 2.0): always served, GET and HEAD only
	feedHandler := handler.NewFeedHandler(earthquakeService)
	r.Get("/feed.xml", feedHandler.ServeAtom)
	r.Head("/feed.xml", feedHandler.ServeAtom)
	r.Get("/rss.xml", feedHandler.ServeRSS)
	r.Head("/rss.xml", feedHandler.ServeRSS)

	// favicon.ico endpoint (AI.md PART 16: embedded default, customizable)
	r.Get("/favicon.ico", adminWebHandler.ServeFavicon)

	// AI.md PART 11 "Operator Token": generated once when server.token is absent or empty,
	// persisted through the secret-aware config writer and shown only in this start's banner.
	if cfg.Server.Token == "" && !config.SecretsFileUnreadable() {
		generated, tokenErr := middleware.NewOperatorToken()
		if tokenErr != nil {
			// General startup failure (AI.md PART 8: exit code 1).
			log.Printf("ERROR: cannot generate the operator token: %v", tokenErr)
			hooks.exitProcess(1)
		}
		cfg.Server.Token = generated
		generatedOperatorToken = generated
		if saveErr := config.SaveConfig(cfg); saveErr != nil {
			log.Printf("WARNING: could not save the operator token to secrets.yml: %v", saveErr)
		}
	}
	middleware.SetOperatorToken(cfg.Server.Token)
	if cfg.Server.Token != "" && !middleware.IsOperatorTokenFormat(cfg.Server.Token) {
		log.Printf("ERROR: configuration key server.token is invalid; operator authentication is disabled")
	}

	// Debug endpoints (only enabled when --debug flag or DEBUG=true)
	// Per AI.md PART 6: Debug endpoints only available when debug mode enabled
	if mode.IsDebugEnabled() {
		// AI.md PART 6: every /debug endpoint requires the operator token as a Bearer credential
		requireOperator := middleware.RequireOperatorToken()

		r.With(requireOperator).Route("/debug", func(debug chi.Router) {
			debugHandlers := handler.NewDebugHandlers(db, r)
			debugHandlers.RegisterDebugRoutes(debug)
		})

		// pprof + expvar endpoints per AI.md PART 6's canonical chi debug pattern
		r.With(requireOperator).Route("/debug/pprof", func(r chi.Router) {
			r.HandleFunc("/", pprof.Index)
			r.HandleFunc("/cmdline", redactedPPROFCmdline)
			r.HandleFunc("/profile", pprof.Profile)
			r.HandleFunc("/symbol", pprof.Symbol)
			r.Handle("/trace", http.HandlerFunc(pprof.Trace))
			r.Handle("/allocs", pprof.Handler("allocs"))
			r.Handle("/block", pprof.Handler("block"))
			r.Handle("/goroutine", pprof.Handler("goroutine"))
			r.Handle("/heap", pprof.Handler("heap"))
			r.Handle("/mutex", pprof.Handler("mutex"))
			r.Handle("/threadcreate", pprof.Handler("threadcreate"))
		})

		// expvar endpoint per AI.md PART 6
		r.With(requireOperator).Handle("/debug/vars", redactedExpvarHandler())

		log.Println("INFO: Debug endpoints enabled:")
		log.Println("   GET  /debug/routes  - List all routes")
		log.Println("   GET  /debug/components - Component gallery")
		log.Println("   GET  /debug/config  - Show configuration")
		log.Println("   GET  /debug/memory  - Memory statistics")
		log.Println("   GET  /debug/db      - Database statistics")
		log.Println("   POST /debug/reload  - Reload configuration")
		log.Println("   POST /debug/gc      - Trigger garbage collection")
		log.Println("   GET  /debug/pprof/  - pprof index")
		log.Println("   GET  /debug/pprof/heap - Heap profile")
		log.Println("   GET  /debug/pprof/goroutine - Goroutine dump")
		log.Println("   GET  /debug/vars    - expvar metrics")
	}

	// Server setup routes at /server/{admin_path}/setup (requires verified setup token)
	// AI.md: Setup flow is at /server/{admin_path}/setup, creates Primary Admin
	// AI.md: Server is FULLY FUNCTIONAL without setup - only admin panel requires setup
	// AI.md: Step 4: Redirect to /server/{admin_path}/setup (setup wizard) after token verified
	adminSetupRoutes := chi.NewRouter()
	adminSetupRoutes.Use(middleware.BlockSetupAfterComplete(cfg))
	adminSetupRoutes.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				setupEntryPath := "/server/" + cfg.GetAdminPath() + "/setup"
				if r.URL.Path != setupEntryPath && r.URL.Path != setupEntryPath+"/" {
					var token string
					if err := r.ParseForm(); err == nil {
						token = strings.TrimSpace(r.FormValue("setup_token"))
					}
					valid, err := util.ValidateSetupToken(paths.GetConfigDir(), token)
					if err != nil || !valid {
						handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.setup.invalid_setup_token"))
						return
					}
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Mount("/server/"+cfg.GetAdminPath()+"/setup", adminSetupRoutes)
	{
		// Every setup step uses a direct POST response so the hidden setup token
		// can be carried forward without a cookie, session, or URL parameter.
		// AI.md: 6 steps: Admin Account → API Token → Server Config → Security → Services → Complete
		adminSetupRoutes.Get("/", setupHandler.ShowAdminSetup)
		adminSetupRoutes.Post("/", setupHandler.VerifySetupTokenAtAdmin)
		adminSetupRoutes.Get("/token", setupHandler.ShowAPIToken)
		adminSetupRoutes.Post("/token", setupHandler.ProcessAPIToken)
		adminSetupRoutes.Get("/config", setupHandler.ShowServerConfig)
		adminSetupRoutes.Post("/config", setupHandler.ProcessServerConfig)
		adminSetupRoutes.Get("/security", setupHandler.ShowSecurity)
		adminSetupRoutes.Post("/security", setupHandler.ProcessSecurity)
		adminSetupRoutes.Post("/totp/setup", setupHandler.SetupTOTP)
		adminSetupRoutes.Post("/totp/verify", setupHandler.VerifyTOTP)
		adminSetupRoutes.Post("/totp/recovery-keys/ack", setupHandler.AcknowledgeTOTPRecoveryKeys)
		adminSetupRoutes.Get("/services", setupHandler.ShowServices)
		adminSetupRoutes.Post("/services", setupHandler.ProcessServices)
		adminSetupRoutes.Post("/complete", setupHandler.CompleteSetup)
	}

	// Authentication routes (public) - TEMPLATE.md lines 4441-4534
	r.Get("/server/auth/login", authHandler.ShowLoginPage)
	r.With(middleware.LoginRateLimitMiddleware()).Post("/server/auth/login", authHandler.HandleLogin)
	r.Get("/server/auth/register", authHandler.ShowRegisterPage)
	r.Post("/server/auth/register", authHandler.HandleRegister)
	r.Get("/server/auth/activate/{token}", authHandler.ShowUserActivation)
	r.Post("/server/auth/activate/{token}", authHandler.CompleteUserActivation)
	r.Post("/server/auth/logout", authHandler.HandleLogout)
	r.Post("/server/auth/impersonation/stop", handler.StopUserImpersonation)

	// Password reset routes (public)
	r.Get("/server/auth/password/forgot", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/forgot_password.tmpl", map[string]interface{}{
			"title": "Forgot Password",
		})
	})
	r.With(middleware.PasswordResetRateLimitMiddleware()).Post("/server/auth/password/forgot", func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.password_reset_link_sent")})
	})
	r.Get("/server/auth/password/reset", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/reset_password.tmpl", map[string]interface{}{
			"title": "Reset Password",
			"token": r.URL.Query().Get("token"),
		})
	})
	r.Post("/server/auth/password/reset", func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.password_reset_complete")})
	})

	// Email verification links are validated on GET but consumed only by the
	// CSRF-protected confirmation form so link scanners cannot verify them.
	verifyEmailLink := func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		token := chi.URLParam(r, "token")
		verification, err := (&model.UserEmailVerificationModel{Store: database.GetUsersStore()}).GetVerification(token)
		if err != nil || verification == nil || verification.UsedAt != nil || !verification.ExpiresAt.After(time.Now().UTC()) {
			http.NotFound(w, r)
			return
		}
		middleware.RenderHTML(w, r, http.StatusOK, "page/verify_email.tmpl", util.TemplateData(r, map[string]interface{}{
			"title":              handler.Translate(r, "verify.email_heading"),
			"verification_token": token,
		}))
	}
	consumeEmailVerification := func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if err := r.ParseForm(); err != nil {
			http.NotFound(w, r)
			return
		}
		if !middleware.ValidateCSRFRequest(r) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		token := chi.URLParam(r, "token")
		_, valid, err := handler.VerifyAndConsumeUserEmailVerification(db, token, time.Now())
		if err != nil {
			log.Printf("WARNING: verify-email: token confirmation failed: %v", err)
			http.NotFound(w, r)
			return
		}
		if !valid {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, "/server/auth/login?verified=1", http.StatusSeeOther)
	}
	r.Get("/server/auth/verify/{token}", verifyEmailLink)
	r.Post("/server/auth/verify/{token}", consumeEmailVerification)

	// Two-factor authentication routes (public)
	r.Get("/server/auth/2fa", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/two_factor.tmpl", map[string]interface{}{
			"title": "Two-Factor Authentication",
		})
	})
	r.Post("/server/auth/2fa", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.twofa_verified")})
	})

	// Passkey authentication routes (public)
	r.Get("/server/auth/passkey", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/passkey.tmpl", map[string]interface{}{
			"title": "Passkey Authentication",
		})
	})

	// Username recovery routes (public)
	r.Get("/server/auth/username/forgot", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/forgot_username.tmpl", map[string]interface{}{
			"title": "Forgot Username",
		})
	})
	r.Post("/server/auth/username/forgot", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.username_recovery_sent")})
	})

	// Recovery key usage route (public)
	r.Get("/server/auth/recovery/use", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/recovery_key.tmpl", map[string]interface{}{
			"title": "Use Recovery Key",
		})
	})
	r.Post("/server/auth/recovery/use", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.recovery_key_accepted")})
	})

	renderServerInvitePage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
		payload := map[string]interface{}{
			"title": "Server Admin Invite",
		}
		for key, value := range data {
			payload[key] = value
		}
		middleware.RenderHTML(w, r, status, "page/server_invite.tmpl", util.TemplateData(r, payload))
	}

	renderUserInvitePage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
		payload := map[string]interface{}{
			"title": "User Invite",
		}
		for key, value := range data {
			payload[key] = value
		}
		middleware.RenderHTML(w, r, status, "page/user_invite.tmpl", util.TemplateData(r, payload))
	}

	// Invite routes (public - token validates)
	r.Get("/server/auth/invite/server/{code}", func(w http.ResponseWriter, r *http.Request) {
		invite, err := adminInviteService.VerifyInvite(chi.URLParam(r, "code"))
		if err != nil {
			renderServerInvitePage(w, r, http.StatusGone, map[string]interface{}{
				"error": err.Error(),
				"code":  chi.URLParam(r, "code"),
			})
			return
		}

		renderServerInvitePage(w, r, http.StatusOK, map[string]interface{}{
			"code":       invite.Token,
			"email":      invite.InvitedEmail,
			"expires_at": invite.ExpiresAt,
		})
	})
	r.Post("/server/auth/invite/server/{code}", func(w http.ResponseWriter, r *http.Request) {
		token := chi.URLParam(r, "code")
		invite, err := adminInviteService.VerifyInvite(token)
		if err != nil {
			renderServerInvitePage(w, r, http.StatusGone, map[string]interface{}{
				"error": err.Error(),
				"code":  token,
			})
			return
		}

		var req struct {
			Username        string
			Password        string
			ConfirmPassword string
		}
		if parseErr := r.ParseForm(); parseErr != nil {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      invite.InvitedEmail,
				"expires_at": invite.ExpiresAt,
				"error":      "Invalid form submission",
			})
			return
		}
		req.Username = strings.TrimSpace(r.FormValue("username"))
		req.Password = r.FormValue("password")
		req.ConfirmPassword = r.FormValue("confirm_password")
		if len(req.Username) < 3 || len(req.Password) < 8 || req.ConfirmPassword == "" {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      invite.InvitedEmail,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      "Invalid form submission",
			})
			return
		}

		if req.Password != req.ConfirmPassword {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      invite.InvitedEmail,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      "Passwords do not match",
			})
			return
		}

		if _, err := adminInviteService.AcceptInvite(token, req.Username, req.Password); err != nil {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      invite.InvitedEmail,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      err.Error(),
			})
			return
		}

		http.Redirect(w, r, "/server/auth/login?invite=accepted", http.StatusSeeOther)
	})
	r.Get("/server/auth/invite/user/{code}", func(w http.ResponseWriter, r *http.Request) {
		invite, err := userInviteModel.VerifyInvite(chi.URLParam(r, "code"))
		if err != nil {
			renderUserInvitePage(w, r, http.StatusGone, map[string]interface{}{
				"error": err.Error(),
				"code":  chi.URLParam(r, "code"),
			})
			return
		}

		renderUserInvitePage(w, r, http.StatusOK, map[string]interface{}{
			"code":       invite.Token,
			"username":   invite.Username,
			"email":      invite.Email,
			"role":       invite.Role,
			"expires_at": invite.ExpiresAt,
		})
	})
	r.Post("/server/auth/invite/user/{code}", func(w http.ResponseWriter, r *http.Request) {
		token := chi.URLParam(r, "code")
		invite, err := userInviteModel.VerifyInvite(token)
		if err != nil {
			renderUserInvitePage(w, r, http.StatusGone, map[string]interface{}{
				"error": err.Error(),
				"code":  token,
			})
			return
		}

		var req struct {
			Username        string
			Password        string
			ConfirmPassword string
		}
		if parseErr := r.ParseForm(); parseErr != nil {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Invalid form submission",
			})
			return
		}
		req.Username = strings.TrimSpace(r.FormValue("username"))
		req.Password = r.FormValue("password")
		req.ConfirmPassword = r.FormValue("confirm_password")
		if len(req.Username) < 3 || len(req.Password) < 8 || req.ConfirmPassword == "" {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Invalid form submission",
			})
			return
		}

		if req.Password != req.ConfirmPassword {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Passwords do not match",
			})
			return
		}

		username := util.NormalizeUsername(req.Username)
		if err := util.ValidateUsername(username); err != nil {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      err.Error(),
			})
			return
		}

		if invite.Username != "" && username != util.NormalizeUsername(invite.Username) {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   invite.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Invite username does not match",
			})
			return
		}

		userModel := &model.UserModel{Store: db}
		user, err := userModel.CreateUserAccount(username, invite.Email, req.Password, invite.Role)
		if err != nil {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Failed to create account",
			})
			return
		}

		// updated_at is bound as canonical UTC text so every driver stores the same
		// layout the rest of the project reads back.
		if _, err := database.ExecContext(context.Background(), database.GetUsersStore(), database.TimeoutWrite, `UPDATE users SET email_verified = 1, updated_at = ? WHERE id = ?`, dbtime.FormatSQLTimestamp(time.Now()), user.ID); err != nil {
			renderUserInvitePage(w, r, http.StatusInternalServerError, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Failed to finalize account",
			})
			return
		}

		if err := userInviteModel.MarkUsed(token, user.ID); err != nil {
			renderUserInvitePage(w, r, http.StatusInternalServerError, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Failed to finalize invite",
			})
			return
		}

		sessionModel := &model.SessionModel{Store: db}
		session, err := sessionModel.CreateSession(user.ID, 2592000)
		if err != nil {
			renderUserInvitePage(w, r, http.StatusInternalServerError, map[string]interface{}{
				"code":       token,
				"username":   req.Username,
				"email":      invite.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Account created but failed to log in",
			})
			return
		}

		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, time.Duration(2592000)*time.Second))

		http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
	})

	// OIDC authentication routes (public) — per AI.md PART 34
	r.Get("/server/auth/oidc/{provider}", oidcAuthHandler.StartLogin)
	r.Get("/server/auth/oidc/{provider}/callback", oidcAuthHandler.Callback)
	r.Get("/api/{api_version}/server/auth/oidc/{provider}", oidcAuthHandler.StartAPILogin)
	r.Post("/api/{api_version}/server/auth/oidc/{provider}/callback", oidcAuthHandler.ExchangeAPILogin)
	r.Get("/server/auth/saml/{provider}", samlAuthHandler.StartLogin)
	r.Get("/server/auth/saml/{provider}/metadata", samlAuthHandler.Metadata)
	r.Post("/server/auth/saml/{provider}/acs", samlAuthHandler.ACS)
	r.Get("/server/auth/saml/{provider}/slo", samlAuthHandler.SAMLLogout)
	r.Post("/server/auth/saml/{provider}/slo", samlAuthHandler.SAMLLogout)
	r.Get("/server/auth/saml/{provider}/slo/callback", samlAuthHandler.SAMLLogout)
	r.Post("/server/auth/saml/{provider}/slo/callback", samlAuthHandler.SAMLLogout)
	r.Get("/server/auth/external/username", samlAuthHandler.ShowExternalUsername)
	r.Post("/server/auth/external/username", samlAuthHandler.CompleteExternalUsername)

	// LDAP authentication route (public)
	r.Get("/server/auth/ldap", ldapAuthHandler.ShowProviders)
	r.Get("/server/auth/ldap/{provider}", ldapAuthHandler.ShowProviderLogin)
	r.Post("/server/auth/ldap/{provider}", ldapAuthHandler.Login)
	r.Post("/server/auth/ldap", ldapAuthHandler.Login)
	r.Get("/api/{api_version}/server/auth/ldap", ldapAuthHandler.ListProvidersAPI)
	r.Post("/api/{api_version}/server/auth/ldap/{provider}", ldapAuthHandler.Login)
	r.Post("/api/{api_version}/server/auth/ldap/{provider}/exchange", ldapAuthHandler.ExchangeAPILogin)

	// User routes (require authentication) - per AI.md PART 14: /users/ is plural
	usersRoutes := chi.NewRouter()
	usersRoutes.Use(middleware.RequireAuth(db))
	usersRoutes.Use(middleware.BlockAdminFromUserRoutes())
	r.Get("/users/data/requests/{request_id}/status", privacyRequestHandler.ShowStatusCapabilityPage)
	r.Post("/users/data/requests/{request_id}/status", privacyRequestHandler.ConsumeStatusCapability)
	r.Mount("/users", usersRoutes)
	{
		// /users -> user dashboard (current user)
		usersRoutes.Get("/", dashboardHandler.ShowDashboard)
		usersRoutes.Post("/profile", authHandler.UpdateProfileForm)
		usersRoutes.Post("/profile/password", userPublicHandler.ChangePasswordForm)
		usersRoutes.Post("/profile/notifications", notificationAPIHandler.UpdateUserNotificationPreferencesForm)
		// /users/dashboard -> user dashboard
		usersRoutes.Get("/dashboard", dashboardHandler.ShowDashboard)

		// User settings pages per AI.md PART 34
		usersRoutes.Get("/settings", userSettingsHandler.ShowAccountSettings)
		usersRoutes.Post("/settings", userSettingsHandler.PostAccountSettings)
		usersRoutes.Get("/settings/privacy", userSettingsHandler.ShowPrivacySettings)
		usersRoutes.Post("/settings/privacy", userSettingsHandler.PostPrivacySettings)
		usersRoutes.Get("/settings/notifications", userSettingsHandler.ShowNotificationSettings)
		usersRoutes.Post("/settings/notifications", userSettingsHandler.PostNotificationSettings)
		usersRoutes.Get("/settings/appearance", userSettingsHandler.ShowAppearanceSettings)
		usersRoutes.Post("/settings/appearance", userSettingsHandler.PostAppearanceSettings)
		usersRoutes.Get("/settings/email", userSettingsHandler.ShowEmailSettings)
		usersRoutes.Post("/settings/email/account", userPublicHandler.ChangeAccountEmailForm)
		usersRoutes.Post("/settings/email/notification", userPublicHandler.ChangeNotificationEmail)
		usersRoutes.Post("/settings/email/notification/remove", userPublicHandler.RemoveNotificationEmail)
		usersRoutes.Post("/settings/email/use-account", userPublicHandler.UseAccountEmailForNotifications)
		usersRoutes.Get("/consents", userConsentHandler.ShowConsentPage)
		usersRoutes.Post("/consents", userConsentHandler.UpdateConsentForm)
		usersRoutes.Get("/data/export", privacyRequestHandler.ShowExportPage)
		usersRoutes.Get("/data/export/{id}", privacyRequestHandler.DownloadExport)
		usersRoutes.Get("/data/requests/{request_id}", privacyRequestHandler.ShowRequestStatusPage)
		usersRoutes.Post("/data/export", privacyRequestHandler.RequestExportForm)
		usersRoutes.Post("/data/delete", privacyRequestHandler.RequestDeletionForm)
		usersRoutes.Post("/data/delete/{request_id}/cancel", privacyRequestHandler.CancelDeletionForm)
		// /users/tokens per AI.md PART 34 spec (separate from settings)
		usersRoutes.Get("/tokens", userSettingsHandler.ShowTokensSettings)
		usersRoutes.Post("/tokens", userSettingsHandler.CreateToken)
		usersRoutes.Post("/tokens/{token_id}/delete", userSettingsHandler.RevokeToken)
		usersRoutes.Post("/tokens/{token_id}/rotate", userSettingsHandler.RotateToken)

		// /users/notifications - per AI.md PART 25: notifications page
		usersRoutes.Get("/notifications", notificationHandler.ShowNotificationsPage)
		usersRoutes.Post("/notifications/{notification_id}/read", notificationHandler.MarkAsReadForm)
		usersRoutes.Post("/notifications/read-all", notificationHandler.MarkAllAsReadForm)
		usersRoutes.Post("/notifications/clear", notificationHandler.ClearAllForm)
		usersRoutes.Get("/notifications/ws", notificationAPIHandler.HandleSameOriginWebSocketConnection)
	}

	// Admin setup token verification route (public - before auth check)
	// AI.md: Step 2: User navigates to /server/administration → Step 3: User enters setup token

	// Admin passkey login page (public — shown during the post-password / pre-passkey
	// window; admin session is not yet established so this MUST be outside adminRoutes).
	// auth.go sets the admin_passkey_pending cookie and redirects here when the admin
	// has registered passkeys.  The page reads the cookie server-side (HttpOnly) and
	// embeds the pending-session token so the in-page JS can call the challenge/verify
	// API endpoints without ever exposing the raw cookie value to JS directly.
	r.Get("/server/"+cfg.GetAdminPath()+"/passkey", func(w http.ResponseWriter, r *http.Request) {
		pendingToken := ""
		if cookie, cookieErr := r.Cookie("admin_passkey_pending"); cookieErr == nil {
			pendingToken = cookie.Value
		}
		if strings.TrimSpace(pendingToken) == "" {
			// Cookie missing or expired — bail back to login with a clear message.
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_passkey_login.tmpl", util.TemplateData(r, map[string]interface{}{
				"title":      "Admin Passkey Verification",
				"admin_path": cfg.GetAdminPath(),
				"error":      "Session expired or invalid. Please log in again.",
			}))
			return
		}
		middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_passkey_login.tmpl", util.TemplateData(r, map[string]interface{}{
			"title":                 "Admin Passkey Verification",
			"admin_path":            cfg.GetAdminPath(),
			"pending_session_token": pendingToken,
		}))
	})

	// Admin routes (require admin role + stricter rate limiting)
	// AI.md: Admin panel at /server/{admin_path} (configurable, default: "admin")
	adminRoutes := chi.NewRouter()
	adminRoutes.Use(middleware.StrictRateLimitMiddleware())
	// AI.md: Show setup token entry at /admin when no admin exists
	adminRoutes.Use(middleware.SetupTokenRequired(cfg))
	adminRoutes.Use(middleware.RequireAdminAuth())
	// Log all admin actions
	adminRoutes.Use(middleware.AuditLogger(db))
	r.Mount("/server/"+cfg.GetAdminPath(), adminRoutes)
	{
		// /{admin_path} -> admin dashboard (root level)
		adminRoutes.Get("/", dashboardHandler.ShowAdminPanel)
		// AI.md PART 17: every server-management page lives under /{admin_path}/
		// and the admin's own account lives under /{admin_path}/{admin_username}/
		adminSelfRoutes := chi.NewRouter()
		adminSelfRoutes.Use(handler.RequireAdminSelf())
		adminRoutes.Mount("/{admin_username}", adminSelfRoutes)

		// AI.md PART 17 header spec: global search over settings, logs and the
		// other data the admin panel manages
		adminRoutes.Get("/settings/search", handler.AdminSearchPage)

		adminRoutes.Get("/settings", adminHandler.ShowSettingsForm)
		adminRoutes.Post("/settings", adminHandler.SaveSettingsForm)
		adminRoutes.Post("/settings/cache", handler.UpdateCacheConfig)

		adminRoutes.Get("/web", adminWebHandler.ShowWebSettings)
		adminRoutes.Get("/url", adminWebHandler.ShowURLDetection)
		adminRoutes.Post("/url", adminWebHandler.SaveURLDetectionForm)
		adminRoutes.Post("/web/robots", adminWebHandler.UpdateRobotsTxt)
		adminRoutes.Post("/web/feeds", adminWebHandler.UpdateFeedSettings)
		adminRoutes.Post("/web/cors", adminWebHandler.UpdateCORSSettings)
		adminRoutes.Post("/web/security", adminWebHandler.UpdateSecurityTxt)

		adminRoutes.Get("/users", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_users.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      "User Management - Admin",
				"page":       "users",
				"breadcrumb": "Users",
			}))
		})

		adminRoutes.Get("/email", func(w http.ResponseWriter, r *http.Request) {
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			adminEmail := ""
			if adminValue, ok := reqctx.GetValue(r.Context(), "admin"); ok {
				if admin, ok := adminValue.(*model.Admin); ok {
					adminEmail = admin.Email
				}
			}
			fromEmail := settingsModel.GetString("from.email", settingsModel.GetString("smtp.from_address", ""))
			fromName := settingsModel.GetString("from.name", settingsModel.GetString("smtp.from_name", ""))
			smtpTLS := settingsModel.GetString("smtp.tls", "")
			if smtpTLS == "" {
				smtpTLS = settingsModel.GetString("smtp.encryption", "")
			}
			if smtpTLS == "" {
				if settingsModel.GetBool("smtp.use_tls", true) {
					smtpTLS = "starttls"
				} else {
					smtpTLS = "none"
				}
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_email.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":             "Email Settings - Admin",
				"page":              "email",
				"breadcrumb":        "Email",
				"flash":             handler.TakeFlash(w, r),
				"smtp_enabled":      settingsModel.GetString("smtp.host", "") != "",
				"smtp_host":         settingsModel.GetString("smtp.host", ""),
				"smtp_port":         settingsModel.GetInt("smtp.port", 587),
				"smtp_username":     settingsModel.GetString("smtp.username", ""),
				"smtp_from_address": fromEmail,
				"smtp_from_name":    fromName,
				"smtp_tls":          smtpTLS,
				"admin_email":       adminEmail,
			}))
		})
		adminRoutes.Post("/email", handler.SaveEmailForm)
		adminRoutes.Post("/email/test", handler.TestSMTPEmailForm)
		adminRoutes.Post("/email/autodetect", handler.AutoDetectSMTPForm)

		adminRoutes.Get("/database", func(w http.ResponseWriter, r *http.Request) {
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			databaseStatus := "Unavailable"
			if db := database.GetServerStore(); db != nil {
				if err := db.Probe(context.Background()); err == nil {
					databaseStatus = "Connected"
				} else {
					databaseStatus = "Connection failed"
				}
			}
			cacheStatus := "Disabled"
			cacheType := "none"
			if cacheManager != nil {
				cacheType = cacheManager.BackendType()
				if cacheManager.IsEnabled() {
					cacheStatus = "Connected"
					if err := cacheManager.Ping(); err != nil {
						cacheStatus = "Connection failed"
					}
				}
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_database.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                  "Database & Cache - Admin",
				"page":                   "database",
				"breadcrumb":             "Database",
				"flash":                  handler.TakeFlash(w, r),
				"database_driver":        settingsModel.GetString("database.driver", "file"),
				"database_host":          settingsModel.GetString("database.host", ""),
				"database_port":          settingsModel.GetString("database.port", ""),
				"database_name":          settingsModel.GetString("database.name", ""),
				"database_username":      settingsModel.GetString("database.username", ""),
				"database_sslmode":       settingsModel.GetString("database.sslmode", "disable"),
				"database_pool_size":     settingsModel.GetString("database.pool_size", "25"),
				"database_timeout":       settingsModel.GetString("database.timeout", "30"),
				"database_auto_optimize": settingsModel.GetBool("database.auto_optimize", false),
				"database_status":        databaseStatus,
				"cache_status":           cacheStatus,
				"cache_type":             cacheType,
			}))
		})
		adminRoutes.Post("/database", handler.SaveDatabaseForm)
		adminRoutes.Post("/database/action", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "maintenance_scheduler", taskScheduler)
			handler.DatabaseActionForm(w, r.WithContext(ctx))
		})
		adminRoutes.Post("/database/test-config", handler.TestDatabaseConfigForm)

		adminRoutes.Get("/info", handler.ShowAdminSystemInfo)
		adminRoutes.Post("/info/gc", handler.RunAdminGarbageCollection)
		adminRoutes.Post("/info/reload", handler.ReloadAdminConfigurationForm)
		adminRoutes.Get("/info/export", handler.ExportAdminSystemInfo)
		adminRoutes.Get("/info/routes", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			for _, route := range adminRoutes.Routes() {
				if route.Pattern == "" || strings.HasPrefix(route.Pattern, "/info/routes") {
					continue
				}
				for method := range route.Handlers {
					if _, err := fmt.Fprintf(w, "%s %s\n", method, route.Pattern); err != nil {
						return
					}
				}
			}
		})

		adminRoutes.Get("/security", operatorTokenHandler.ShowSecurityPage)
		adminRoutes.Post("/security/settings", handler.SaveSecuritySettingsForm)
		adminRoutes.Post("/security/operator-token", operatorTokenHandler.RegenerateOperatorToken)
		adminRoutes.Get("/security/encryption", encryptionKeyHandler.ShowEncryptionPage)
		adminRoutes.Post("/security/encryption", encryptionKeyHandler.RotateEncryptionKey)

		// Coordinated-disclosure pipeline (AI.md PART 11): reports, policy, hall of fame, PGP keypair
		adminRoutes.Get("/security/reports", handler.ShowSecurityReports)
		adminRoutes.Get("/security/reports/{tracking_id}", handler.ShowSecurityReport)
		adminRoutes.Post("/security/reports/{tracking_id}", handler.UpdateSecurityReport)
		adminRoutes.Get("/security/policy", handler.ShowSecurityPolicyEditor)
		adminRoutes.Post("/security/policy", handler.UpdateSecurityPolicy)
		adminRoutes.Get("/security/thanks", handler.ShowSecurityThanksEditor)
		adminRoutes.Post("/security/thanks", handler.UpdateSecurityThanks)
		adminRoutes.Get("/security/keypair", handler.ShowSecurityKeypair)
		adminRoutes.Get("/security/keypair/public", handler.DownloadSecurityPublicKey)
		adminRoutes.Post("/security/keypair", handler.SecurityKeypairAction)

		adminRoutes.Get("/security/tokens", handler.ShowAdminTokensPage)
		adminRoutes.Post("/security/tokens", handler.GenerateAdminTokenForm)
		adminRoutes.Post("/security/tokens/{id}/revoke", handler.RevokeAdminTokenForm)

		adminRoutes.Get("/logs", logsHandler.ShowLogsPage)
		adminRoutes.Get("/logs/{type}", logsHandler.ShowLogsPage)
		adminRoutes.Get("/logs/{type}/download", logsHandler.DownloadLogs)
		adminRoutes.Get("/logs/download", logsHandler.DownloadLogs)
		adminRoutes.Post("/logs/clear", logsHandler.ClearLogsForm)

		adminRoutes.Get("/logs/audit", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/logs.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      "Audit Logs - Admin",
				"page":       "audit",
				"breadcrumb": "Audit Logs",
			}))
		})

		adminRoutes.Get("/compliance", handler.ShowAdminCompliance)
		adminRoutes.Post("/compliance/standards", handler.SaveComplianceStandardForm)
		adminRoutes.Post("/compliance/report", handler.GenerateComplianceReportForm)
		adminRoutes.Get("/compliance/report/{report_id}", handler.GetComplianceReport)
		adminRoutes.Get("/compliance/breaches", handler.ShowAdminComplianceBreaches)
		adminRoutes.Post("/compliance/breaches", handler.CreateComplianceBreach)
		adminRoutes.Get("/compliance/breaches/{breach_id}/investigate", handler.ShowAdminComplianceInvestigate)
		adminRoutes.Get("/compliance/breaches/{breach_id}/report", handler.ReportAdminBreach)
		adminRoutes.Get("/compliance/breaches/{breach_id}", handler.ShowAdminComplianceBreach)
		adminRoutes.Post("/compliance/breaches/{breach_id}", handler.PatchComplianceBreach)
		adminRoutes.Post("/compliance/breaches/{breach_id}/investigate", handler.ApplyComplianceBreachAction)
		adminRoutes.Post("/compliance/breaches/{breach_id}/contain", handler.ApplyComplianceBreachAction)
		adminRoutes.Post("/compliance/breaches/{breach_id}/notify", handler.ApplyComplianceBreachAction)
		adminRoutes.Post("/compliance/breaches/{breach_id}/resolve", handler.ApplyComplianceBreachAction)

		adminRoutes.Get("/scheduler", schedulerHandler.ShowPage)
		adminRoutes.Post("/scheduler", schedulerHandler.SubmitPage)
		adminRoutes.Get("/scheduler/{id}", schedulerHandler.ShowTaskPage)
		adminRoutes.Post("/scheduler/{id}", schedulerHandler.SubmitPage)

		adminRoutes.Get("/ssl", func(w http.ResponseWriter, r *http.Request) {
			sslConfig := config.GetGlobalConfig().Server.SSL.LetsEncrypt
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_ssl.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                 "SSL/TLS Management - Admin",
				"page":                  "ssl",
				"breadcrumb":            "SSL/TLS",
				"flash":                 handler.TakeFlash(w, r),
				"dns_provider":          sslConfig.DNSProvider,
				"dns_providers":         service.DNSProviderNames(),
				"dns_credential_names":  handler.DNSCredentialVariableNames(),
				"ssl_enabled":           config.GetGlobalConfig().Server.SSL.Enabled,
				"letsencrypt_enabled":   sslConfig.Enabled,
				"letsencrypt_email":     sslConfig.Email,
				"letsencrypt_challenge": sslConfig.Challenge,
				"ssl_domains":           strings.Join(sslConfig.Domains, "\n"),
			}))
		})
		adminRoutes.Post("/ssl", sslHandler.UpdateSSLSettings)
		adminRoutes.Post("/ssl/revoke", sslHandler.RevokeCertificate)
		adminRoutes.Post("/ssl/renew", sslHandler.RenewCertificate)
		adminRoutes.Post("/ssl/auto-renew", sslHandler.StartAutoRenewal)
		adminRoutes.Post("/ssl/obtain", sslHandler.ObtainCertificate)
		adminRoutes.Post("/ssl/dns-credentials", sslHandler.SaveDNSCredentials)

		adminRoutes.Get("/backup", func(w http.ResponseWriter, r *http.Request) {
			backupPassword, _ := config.ReadSecret("server.backup.encryption_password")
			cfg := config.GetGlobalConfig()
			complianceMode := cfg != nil && cfg.Server.Compliance.Enabled()
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_backup_enhanced.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                        "Backup Management - Admin",
				"page":                         "backup",
				"breadcrumb":                   "Backup",
				"flash":                        handler.TakeFlash(w, r),
				"backup_encryption_configured": backupPassword != "",
				"backup_encryption_required":   complianceMode && backupPassword == "",
				"backup_files":                 handler.BackupFilesForPage(),
			}))
		})
		adminRoutes.Post("/backup/encryption", handler.SaveBackupEncryptionPassword)
		adminRoutes.Post("/backup/create", handler.CreateBackup)
		adminRoutes.Post("/backup/schedule", handler.SaveBackupScheduleForm)
		adminRoutes.Post("/backup/restore", handler.RestoreBackupForm)
		adminRoutes.Get("/backup/{filename}/download", handler.DownloadBackup)

		adminRoutes.Get("/metrics", func(w http.ResponseWriter, r *http.Request) {
			metrics := config.DefaultMetricsConfig()
			if cfg := config.GetGlobalConfig(); cfg != nil {
				metrics = cfg.Server.Metrics
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_metrics.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                         "Metrics Configuration - Admin",
				"page":                          "metrics",
				"breadcrumb":                    "Metrics",
				"flash":                         handler.TakeFlash(w, r),
				"metrics_enabled":               metrics.Enabled,
				"metrics_root_alias_enabled":    metrics.Root.Enabled,
				"metrics_allow_unauthenticated": metrics.Auth.AllowUnauthenticated,
				"metrics_include_system":        metrics.IncludeSystem,
				"metrics_include_runtime":       metrics.IncludeRuntime,
				"metrics_loki_max_entries":      metrics.Loki.MaxEntries,
				"metrics_loki_max_age":          metrics.Loki.MaxAge,
			}))
		})
		adminRoutes.Get("/metrics/list", metricsConfigHandler.ListRegisteredMetrics)
		adminRoutes.Get("/metrics/export", metricsConfigHandler.ExportMetrics)
		adminRoutes.Post("/metrics", handler.SaveMetricsForm)

		adminRoutes.Get("/network/tor", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_tor.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      "Tor Hidden Service - Admin",
				"page":       "tor",
				"breadcrumb": "Tor Hidden Service",
				"TorStatus":  torAdminHandler.GetServiceStatus(),
				"flash":      handler.TakeFlash(w, r),
			}))
		})
		adminRoutes.Post("/network/tor/regenerate", torAdminHandler.Regenerate)
		adminRoutes.Post("/network/tor/vanity/generate", torAdminHandler.GenerateVanity)
		adminRoutes.Post("/network/tor/vanity/cancel", torAdminHandler.CancelVanity)
		adminRoutes.Post("/network/tor/vanity/apply", torAdminHandler.ApplyVanity)
		adminRoutes.Post("/network/tor/import", torAdminHandler.ImportKeys)
		adminRoutes.Get("/network/tor/export", torAdminHandler.ExportKeys)

		// AI.md PART 32.2: I2P eepsite settings, opt-in and disabled by default
		adminRoutes.Get("/network/i2p", i2pAdminHandler.ShowI2PSettings)
		adminRoutes.Post("/network/i2p", i2pAdminHandler.UpdateSettings)
		adminRoutes.Post("/network/i2p/regenerate", i2pAdminHandler.Regenerate)
		adminRoutes.Post("/network/i2p/restart", i2pAdminHandler.Restart)

		// AI.md PART 17: the sidebar's open/closed sections persist server-side
		// in an allow-listed HttpOnly cookie; this is the JS enhancement only.
		adminRoutes.Post("/settings/nav-state", handler.UpdateAdminNavState)

		adminRoutes.Get("/notifications/channels", func(w http.ResponseWriter, r *http.Request) {
			// A read failure must not blank the page: the template renders its
			// empty state for a nil list, which is the safe thing to show.
			channels, _ := channelHandler.ListChannelRows()

			middleware.RenderHTML(w, r, http.StatusOK, "admin_channels.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      handler.Translate(r, "admin.channels.title"),
				"page":       "channels",
				"breadcrumb": handler.Translate(r, "admin.channels.list_heading"),
				"channels":   channels,
				"flash":      handler.TakeFlash(w, r),
			}))
		})

		// AI.md PART 16: the same mutations the token-auth API exposes are
		// reachable as form posts so the panel works with JavaScript disabled.
		adminRoutes.Post("/notifications/channels/{type}", channelHandler.UpdateChannel)
		adminRoutes.Post("/notifications/channels/{type}/enable", channelHandler.EnableChannel)
		adminRoutes.Post("/notifications/channels/{type}/disable", channelHandler.DisableChannel)
		adminRoutes.Post("/notifications/channels/{type}/test", channelHandler.TestChannel)

		adminRoutes.Get("/notifications/templates", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "template_editor.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      handler.Translate(r, "admin.templates.title"),
				"page":       "templates",
				"breadcrumb": handler.Translate(r, "admin.templates.breadcrumb"),
				"flash":      handler.TakeFlash(w, r),
			}))
		})

		renderEmailTemplateEditor := func(w http.ResponseWriter, r *http.Request) {
			// AI.md PART 16: the editor renders every template server-side and
			// picks the requested one, so saving works with JavaScript disabled.
			editable := emailTemplateHandler.EditorTemplates()
			requested := chi.URLParam(r, "name")
			if requested == "" {
				requested = r.URL.Query().Get("template")
			}
			var current *handler.EditorTemplate
			for i := range editable {
				if editable[i].Name == requested {
					current = &editable[i]
					break
				}
			}
			if requested != "" && current == nil {
				handler.NotFound(w, r, handler.Translate(r, "errors.admin.email_templates.template_not_found"))
				return
			}
			if current == nil && len(editable) > 0 {
				current = &editable[0]
			}

			selected := ""
			if current != nil {
				selected = current.Name
			}
			adminEmail := ""
			if id := handler.AdminID(r); id > 0 {
				if admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(id); err == nil && admin != nil {
					adminEmail = admin.Email
				}
			}

			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_email_editor.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":       handler.Translate(r, "admin.email_templates.title"),
				"page":        "email-templates",
				"breadcrumb":  handler.Translate(r, "admin.email_templates.breadcrumb"),
				"flash":       handler.TakeFlash(w, r),
				"templates":   editable,
				"selected":    selected,
				"current":     current,
				"admin_email": adminEmail,
			}))
		}
		adminRoutes.Get("/email/templates", renderEmailTemplateEditor)
		adminRoutes.Get("/email/templates/{name}", renderEmailTemplateEditor)

		// Email template actions use the same named resource paths as their API
		// mirrors; each form submits its current unsaved editor content.
		adminRoutes.Post("/email/templates", emailTemplateHandler.UpdateTemplate)
		adminRoutes.Post("/email/templates/{name}/preview", emailTemplateHandler.PreviewTemplate)
		adminRoutes.Post("/email/templates/{name}/test", emailTemplateHandler.TestTemplate)
		adminRoutes.Post("/email/templates/reset", emailTemplateHandler.ImportTemplate)

		// Admin settings sub-panels (already under /server/)
		adminRoutes.Get("/users/settings", adminUsersHandler.ShowUserSettings)
		adminRoutes.Post("/users/settings", adminUsersHandler.UpdateUserSettingsForm)
		adminRoutes.Get("/settings/weather", adminWeatherHandler.ShowWeatherSettings)
		adminRoutes.Post("/settings/weather", adminWeatherHandler.UpdateWeatherSettingsForm)
		adminRoutes.Get("/notifications", adminNotificationsHandler.ShowNotificationSettings)
		adminRoutes.Post("/notifications", adminNotificationsHandler.UpdateNotificationSettingsForm)
		adminRoutes.Get("/notify", handler.ShowAdminContactNotifications)
		adminRoutes.Post("/notify", handler.SaveAdminContactNotifications)
		adminRoutes.Post("/notify/test", handler.TestAdminContactWebhooks)
		adminRoutes.Get("/network/geoip", adminGeoIPHandler.ShowGeoIPSettings)
		adminRoutes.Post("/network/geoip", adminGeoIPHandler.UpdateGeoIPSettings)
		adminRoutes.Post("/network/geoip/update", adminGeoIPHandler.TriggerGeoIPUpdateForm)

		// AI.md PART 17: the admin's own account pages
		// /{admin_path}/{admin_username}/profile - Admin's own profile
		adminSelfRoutes.Get("/profile", func(w http.ResponseWriter, r *http.Request) {
			admin, adminErr := (&model.AdminModel{Store: adminAccountsDB}).GetByID(handler.AdminID(r))
			if adminErr != nil {
				http.Error(w, handler.Translate(r, "errors.admin.admins.failed_to_load_profile"), http.StatusInternalServerError)
				return
			}
			var pendingAccount, pendingNotification string
			pendingRows, pendingErr := database.QueryContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect,
				`SELECT email, purpose FROM email_verifications WHERE user_type = 'admin' AND user_id = ? AND verified_at IS NULL AND used_at IS NULL AND expires_at > ? ORDER BY created_at DESC`,
				admin.ID, dbtime.FormatSQLTimestamp(time.Now().UTC()))
			if pendingErr == nil {
				for pendingRows.Next() {
					var email, purpose string
					if pendingRows.Scan(&email, &purpose) == nil {
						if purpose == "account" && pendingAccount == "" {
							pendingAccount = email
						}
						if purpose == "notification" && pendingNotification == "" {
							pendingNotification = email
						}
					}
				}
				_ = pendingRows.Close()
			}
			var registered bool
			var publicKey sql.NullString
			if err := database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect,
				"SELECT personal_pgp_public_key FROM admins WHERE id = ?", handler.AdminID(r)).Scan(&publicKey); err == nil {
				registered = publicKey.Valid && strings.TrimSpace(publicKey.String) != ""
			}
			var tokenPrefix, tokenScope sql.NullString
			if err := database.QueryRowContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect,
				"SELECT token_prefix, scope FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'", handler.AdminID(r)).Scan(&tokenPrefix, &tokenScope); err != nil {
				tokenPrefix = sql.NullString{}
				tokenScope = sql.NullString{}
			}
			var tokenMetadata map[string]interface{}
			if tokenPrefix.Valid {
				tokenMetadata = map[string]interface{}{"prefix": tokenPrefix.String, "scope": tokenScope.String}
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_profile.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                      "Admin Profile",
				"page":                       "profile",
				"admin":                      admin,
				"pending_account_email":      pendingAccount,
				"pending_notification_email": pendingNotification,
				"pgp_registered":             registered,
				"profile_token_metadata":     tokenMetadata,
				"flash":                      handler.TakeFlash(w, r),
			}))
		})
		adminSelfRoutes.Post("/profile", adminEmailProfileHandler.UpdateForm)
		adminSelfRoutes.Post("/profile/token", func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				handler.SetFlash(w, r, "error", "errors.admin.admins.invalid_request_body")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
			}
			adminID := handler.AdminID(r)
			currentAdmin, err := (&model.AdminModel{Store: adminAccountsDB}).GetByID(adminID)
			if err != nil {
				handler.SetFlash(w, r, "error", "errors.admin.admins.not_authenticated")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
			}
			password := r.PostForm.Get("current_password")
			validPassword, _ := model.VerifyPassword(password, currentAdmin.PasswordHash)
			if password == "" || !validPassword {
				handler.SetFlash(w, r, "error", "errors.admin.admins.current_password_is_incorrect")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
			}
			totpStatus, err := model.AdminTOTPStatusFor(adminAccountsDB, adminID)
			if err != nil {
				handler.SetFlash(w, r, "error", "errors.admin.totp.status_failed")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
			}
			if totpStatus.Enabled {
				valid, verifyErr := model.VerifyAdminTOTP(adminAccountsDB, adminID, r.PostForm.Get("totp_code"), false)
				if verifyErr != nil || !valid {
					handler.SetFlash(w, r, "error", "errors.admin.totp.code_invalid")
					http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
					return
				}
			}
			token, _, _, err := (&model.AdminModel{Store: adminAccountsDB}).CreateOrRotateProfileAPIToken(adminID)
			if err != nil {
				handler.SetFlash(w, r, "error", "errors.admin.admins.failed_to_regenerate_token")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			var registered bool
			var publicKey sql.NullString
			if err := database.QueryRowContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect,
				"SELECT personal_pgp_public_key FROM admins WHERE id = ?", adminID).Scan(&publicKey); err == nil {
				registered = publicKey.Valid && strings.TrimSpace(publicKey.String) != ""
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_profile.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Admin Profile", "page": "profile", "profile_token": token, "pgp_registered": registered,
			}))
		})
		adminPGPFormHandler := handler.AdminPGPKeyHandler{DB: database.GetUsersStore()}
		adminSelfRoutes.Post("/profile/security/pgp", adminPGPFormHandler.SaveForm)
		adminSelfRoutes.Post("/profile/security/pgp/remove", adminPGPFormHandler.RemoveForm)
		adminSelfRoutes.Get("/profile/security", adminTOTPHandler.ShowSecurityPage)
		adminSelfRoutes.Get("/profile/security/sessions", adminTOTPHandler.ShowSecurityPage)
		adminSelfRoutes.Post("/profile/security/sessions/{id}/revoke", handler.RevokeAdminSecuritySessionForm)
		adminSelfRoutes.Get("/profile/security/totp/setup", adminTOTPHandler.ShowSecurityPage)
		adminSelfRoutes.Get("/profile/security/passkey/setup", adminPasskeyHandler.ShowSetupPage)
		adminSelfRoutes.Post("/profile/security/passkey/setup", adminPasskeyHandler.SetupPasskey)
		adminSelfRoutes.Post("/profile/security/passkey/register", adminPasskeyHandler.RegisterPasskeyWeb)
		adminSelfRoutes.Post("/profile/security/passkey/{id}/rename", adminPasskeyHandler.RenamePasskeyWeb)
		adminSelfRoutes.Post("/profile/security/passkey/{id}/delete", adminPasskeyHandler.DeletePasskeyWeb)
		adminSelfRoutes.Post("/profile/security/totp/setup", adminTOTPHandler.SetupTOTP)
		adminSelfRoutes.Post("/profile/security/totp/verify", adminTOTPHandler.VerifyTOTP)
		adminSelfRoutes.Post("/profile/security/recovery-keys/ack", adminPasskeyHandler.AcknowledgeRecoveryKeys)
		adminSelfRoutes.Post("/profile/security/totp/recovery-keys", adminTOTPHandler.RegenerateRecoveryKeys)
		adminSelfRoutes.Post("/profile/security/totp/disable", adminTOTPHandler.DisableTOTP)

		// /{admin_path}/{admin_username}/preferences - Admin preferences
		adminSelfRoutes.Get("/preferences", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_preferences.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Admin Preferences",
				"page":  "preferences",
			}))
		})

		// /{admin_path}/{admin_username}/notifications - Admin notifications page
		adminSelfRoutes.Get("/notifications", adminNotificationsHandler.ShowNotificationSettings)
		adminSelfRoutes.Get("/notifications/preferences", adminNotificationsHandler.ShowNotificationSettings)
		adminSelfRoutes.Get("/notifications/ws", notificationAPIHandler.HandleSameOriginWebSocketConnection)
		adminSelfRoutes.Post("/notifications/preferences", adminNotificationsHandler.SaveAdminPreferencesForm)
		adminSelfRoutes.Post("/notifications/clear", notificationAPIHandler.ClearAdminNotificationsForm)
		adminSelfRoutes.Post("/notifications/read-all", notificationAPIHandler.MarkAllAdminNotificationsRead)
		adminSelfRoutes.Post("/notifications/{notification_id}/read", notificationAPIHandler.MarkAdminNotificationRead)

		// Additional management pages per spec
		// /{admin_path}/branding - Branding & SEO
		adminRoutes.Get("/branding", adminBrandingHandler.Show)
		adminRoutes.Post("/branding", adminBrandingHandler.Update)

		// /{admin_path}/pages - Standard pages (about, privacy, contact)
		adminRoutes.Get("/pages", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_pages.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Standard Pages - Admin",
				"page":  "server-pages",
			}))
		})

		// /{admin_path}/users/roles - Regular-user role definitions
		adminRoutes.Get("/users/roles", handler.ShowAdminRolesPage)
		adminRoutes.Get("/users/roles/{id}", handler.ShowAdminRoleDetailPage)
		adminRoutes.Post("/users/roles", handler.CreateAdminRoleForm)
		adminRoutes.Post("/users/roles/{id}", handler.UpdateAdminRoleForm)
		adminRoutes.Post("/users/roles/{id}/delete", handler.DeleteAdminRoleForm)

		// /{admin_path}/security/auth - Authentication config
		adminRoutes.Get("/security/auth", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Get("/security/auth/oidc", adminAuthHandler.ShowIdentityProviderList)
		adminRoutes.Get("/security/auth/ldap", adminAuthHandler.ShowIdentityProviderList)
		adminRoutes.Get("/security/auth/oidc/new", adminAuthHandler.ShowIdentityProviderForm)
		adminRoutes.Get("/security/auth/ldap/new", adminAuthHandler.ShowIdentityProviderForm)
		adminRoutes.Get("/security/auth/oidc/{provider}", adminAuthHandler.ShowIdentityProviderForm)
		adminRoutes.Get("/security/auth/ldap/{provider}", adminAuthHandler.ShowIdentityProviderForm)
		adminRoutes.Get("/security/auth/saml", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Get("/security/auth/saml/new", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Get("/security/auth/saml/{provider}", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Get("/security/auth/{kind}/new", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Get("/security/auth/{kind}/{provider}", adminAuthHandler.ShowAuthSettings)
		adminRoutes.Post("/security/auth", adminAuthHandler.UpdateAuthSettings)
		adminRoutes.Post("/security/auth/oidc/new", adminAuthHandler.SaveIdentityProviderForm)
		adminRoutes.Post("/security/auth/ldap/new", adminAuthHandler.SaveIdentityProviderForm)
		adminRoutes.Post("/security/auth/oidc/{provider}", adminAuthHandler.SaveIdentityProviderForm)
		adminRoutes.Post("/security/auth/ldap/{provider}", adminAuthHandler.SaveIdentityProviderForm)
		adminRoutes.Post("/security/auth/oidc/{provider}/enabled", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/ldap/{provider}/enabled", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/oidc/{provider}/test", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/ldap/{provider}/test", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/oidc/{provider}/remove", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/ldap/{provider}/remove", adminAuthHandler.IdentityProviderActionForm)
		adminRoutes.Post("/security/auth/saml/{provider}/delete", adminAuthHandler.DeleteSAMLProvider)
		adminRoutes.Post("/security/auth/saml/{provider}/test", adminAuthHandler.TestSAMLProvider)
		adminRoutes.Post("/security/auth/saml/{provider}/certificate/regenerate", adminAuthHandler.RegenerateSAMLSPCertificate)

		// /{admin_path}/admins - Only the current admin's account and aggregate count.
		adminRoutes.Get("/admins", handler.ShowServerAdminsPage)

		// /{admin_path}/admins/invite - Invite new admin
		adminRoutes.Get("/admins/invite", func(w http.ResponseWriter, r *http.Request) {
			pendingInvites, err := adminInviteService.GetPendingInvites()
			if err != nil {
				pendingInvites = nil
				appLogger.Error("Failed to load pending admin invites: %v", err)
			}
			items := make([]map[string]interface{}, 0, len(pendingInvites))
			for _, invite := range pendingInvites {
				items = append(items, map[string]interface{}{
					"email":      invite.InvitedEmail,
					"expires_at": invite.ExpiresAt,
					"url":        util.BuildURL(r, "/server/auth/invite/server/"+invite.Token),
				})
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_invite.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":           "Invite Admin - Admin",
				"page":            "server-admins-invite",
				"pending_invites": items,
				"flash":           handler.TakeFlash(w, r),
			}))
		})
		adminRoutes.Post("/admins/invite", func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				handler.SetFlash(w, r, "error", "flash.admin_invite_create_failed")
				http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
				return
			}
			_, _, err := adminInviteService.CreateInviteWithBaseURL(r.PostFormValue("email"), int(handler.AdminID(r)), r.PostFormValue("expires_in"), util.BuildURL(r, ""))
			if err != nil {
				handler.SetFlash(w, r, "error", "flash.admin_invite_create_failed")
			} else {
				handler.SetFlash(w, r, "success", "flash.admin_invite_created")
			}
			http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		})

		// Numeric admin IDs never expose other administrators' details.
		adminRoutes.Get("/admins/{id}", handler.ShowAdminDetailPage)

		renderAdminUserInvitesPage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
			invites, err := userInviteModel.ListInvites()
			if err != nil {
				middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
					"title":   "User Invites",
					"message": handler.Translate(r, "errors.admin.admins.failed_to_fetch_invites"),
				}))
				return
			}

			inviteBaseURL := util.BuildURL(r, "")

			inviteRows := make([]map[string]interface{}, 0, len(invites))
			for _, invite := range invites {
				statusLabel := "pending"
				if invite.UsedAt != nil || (invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses) {
					statusLabel = "used"
				} else if time.Now().After(invite.ExpiresAt) {
					statusLabel = "expired"
				}

				inviteRows = append(inviteRows, map[string]interface{}{
					"id":         invite.ID,
					"token":      invite.Token,
					"username":   invite.Username,
					"email":      invite.Email,
					"role":       invite.Role,
					"expires_at": invite.ExpiresAt,
					"used_at":    invite.UsedAt,
					"status":     statusLabel,
					"invite_url": inviteBaseURL + "/server/auth/invite/user/" + invite.Token,
				})
			}

			payload := map[string]interface{}{
				"title":                  "User Invites - Admin",
				"page":                   "users-invites",
				"invites":                inviteRows,
				"invite_expiration_days": config.GetUserInviteExpirationDays(),
			}
			for key, value := range data {
				payload[key] = value
			}

			middleware.RenderHTML(w, r, status, "admin/admin_user_invites.tmpl", handler.AdminTemplateData(r, payload))
		}

		// /{admin_path}/users/invites - User invites
		adminRoutes.Get("/users/invites", func(w http.ResponseWriter, r *http.Request) {
			renderAdminUserInvitesPage(w, r, http.StatusOK, map[string]interface{}{})
		})
		adminRoutes.Post("/users/invites", func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Username      string
				Email         string
				Role          string
				ExpiresInDays int
			}
			if parseErr := r.ParseForm(); parseErr != nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": "Invalid form submission",
					"form":  req,
				})
				return
			}
			req.Username = strings.TrimSpace(r.FormValue("username"))
			req.Email = strings.TrimSpace(r.FormValue("email"))
			req.Role = r.FormValue("role")
			if expiresStr := r.FormValue("expires_in_days"); expiresStr != "" {
				if parsed, parseErr := strconv.Atoi(expiresStr); parseErr == nil {
					req.ExpiresInDays = parsed
				}
			}
			if req.Username == "" || len(req.Username) < 3 || req.Email == "" || !strings.Contains(req.Email, "@") {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": "Invalid form submission",
					"form":  req,
				})
				return
			}

			username := util.NormalizeUsername(req.Username)
			if err := util.ValidateUsername(username); err != nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": err.Error(),
					"form":  req,
				})
				return
			}

			email := util.NormalizeEmail(req.Email)
			if err := util.ValidateEmail(email); err != nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": err.Error(),
					"form":  req,
				})
				return
			}

			userModel := &model.UserModel{Store: db}
			if _, err := userModel.GetByUsername(username); err == nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": "Username is already in use",
					"form":  req,
				})
				return
			}
			if _, err := userModel.GetByEmail(email); err == nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": "Email is already in use",
					"form":  req,
				})
				return
			}

			role := strings.TrimSpace(req.Role)
			if role == "" {
				role = "user"
			}

			expiresInDays := req.ExpiresInDays
			if expiresInDays <= 0 {
				expiresInDays = config.GetUserInviteExpirationDays()
			}

			invite, err := userInviteModel.CreateInvite(username, email, role, expiresInDays)
			if err != nil {
				renderAdminUserInvitesPage(w, r, http.StatusBadRequest, map[string]interface{}{
					"error": err.Error(),
					"form":  req,
				})
				return
			}

			inviteBaseURL := util.BuildURL(r, "")

			renderAdminUserInvitesPage(w, r, http.StatusOK, map[string]interface{}{
				"message":    handler.Translate(r, "success.admin.invites.created"),
				"invite_url": inviteBaseURL + "/server/auth/invite/user/" + invite.Token,
			})
		})

		// /{admin_path}/moderation/users - User moderation, including audited impersonation.
		adminRoutes.Get("/moderation/users", handler.ShowAdminModerationPage)
		adminRoutes.Get("/moderation/users/{id}", handler.ShowAdminModerationUserPage)
		adminRoutes.Post("/moderation/users/{id}", handler.AdminModerationUserAction)
		adminRoutes.Post("/moderation/users/{id}/delete", handler.AdminModerationUserAction)
		adminRoutes.Post("/moderation/users/{id}/impersonate", handler.AdminModerationImpersonateUser)

		// /{admin_path}/security/ratelimit - Rate limiting config
		adminRoutes.Get("/security/ratelimit", handler.ShowAdminRateLimitPage)
		adminRoutes.Post("/security/ratelimit", handler.UpdateRateLimitConfig)

		// /{admin_path}/security/firewall - IP allow/block lists
		adminRoutes.Get("/security/firewall", handler.ShowFirewall)
		adminRoutes.Get("/security/blocked-ips", handler.ShowFirewall)
		adminRoutes.Get("/security/blocked-ips/export", handler.ShowFirewall)
		adminRoutes.Get("/security/blocked-ips/{ip}", handler.ShowFirewall)
		adminRoutes.Post("/security/firewall/blocks", handler.CreateIPBlock)
		adminRoutes.Post("/security/firewall/blocks/{id}/delete", handler.DeleteIPBlock)
		adminRoutes.Post("/security/firewall/allowlist", handler.AddAllowlist)
		adminRoutes.Post("/security/firewall/allowlist/{id}/delete", handler.RemoveAllowlist)

		// /{admin_path}/network/blocklists - IP/domain blocklists
		adminRoutes.Get("/network/blocklists", handler.ShowFirewall)

		// /{admin_path}/maintenance - Maintenance mode
		adminRoutes.Get("/maintenance", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_maintenance.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Maintenance Mode - Admin",
				"page":  "server-maintenance",
			}))
		})

		// /{admin_path}/updates - Software updates
		adminRoutes.Get("/updates", handler.ShowUpdateSettings)
		adminRoutes.Post("/updates", handler.UpdateSettings)

		// /{admin_path}/nodes - cluster node management and node-local settings.
		adminRoutes.Get("/nodes", handler.ShowClusterNodesPage)
		adminRoutes.Get("/nodes/settings", handler.ShowClusterNodeSettingsPage)
		adminRoutes.Post("/nodes/settings", handler.UpdateClusterNodeSettings)
		adminRoutes.Post("/nodes/settings/api-key", handler.UpdateClusterAPIKeyForm)
		adminRoutes.Post("/nodes/settings/api-key/remove", handler.RemoveClusterAPIKeyForm)
		adminRoutes.Get("/nodes/{node}", handler.ShowClusterNodeDetailPage)

		// Keep the old cluster page paths as redirects for existing bookmarks.
		adminRoutes.Get("/cluster/nodes", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "../nodes", http.StatusSeeOther) })
		adminRoutes.Get("/cluster/add", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "../nodes/add", http.StatusSeeOther) })
		adminRoutes.Get("/nodes/add", handler.ShowClusterAddPage)
		adminRoutes.Post("/nodes/add/enable", handler.EnableClusterMode)
		adminRoutes.Post("/nodes/add/join", handler.JoinExistingClusterForm)
		adminRoutes.Post("/nodes/add", handler.GenerateClusterJoinTokenForm)
		adminRoutes.Post("/cluster/add/enable", handler.EnableClusterMode)
		adminRoutes.Post("/cluster/add", handler.GenerateClusterJoinTokenForm)
		adminRoutes.Get("/cluster/remove", handler.ShowClusterRemovePage)
		adminRoutes.Post("/cluster/remove", handler.LeaveClusterForm)
		adminRoutes.Get("/nodes/remove", handler.ShowClusterRemovePage)
		adminRoutes.Post("/nodes/remove", handler.LeaveClusterForm)

		// /{admin_path}/pages/help - Admin help & documentation.
		// AI.md PART 17: everything except the admin's own account lives under
		// /server/{admin_path}/*, so help sits with the other pages.
		adminRoutes.Get("/pages/help", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_help.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Help - Admin",
				"page":  "help",
			}))
		})
	}
	r.With(middleware.RequireAuth(db)).Get("/notifications", notificationHandler.ShowNotificationsPage)

	// User profile page (per AI.md PART 14: /users/ is plural)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/profile", func(w http.ResponseWriter, r *http.Request) {
		prefs := &model.NotificationPreferences{
			EnableToast: true, EnableBanner: true, EnableCenter: true,
			ToastDurationSuccess: 5, ToastDurationInfo: 5, ToastDurationWarning: 10,
		}
		if user, ok := middleware.GetCurrentUser(r); ok {
			if stored, prefsErr := notificationService.GetUserPreferences(int(user.ID)); prefsErr == nil && stored != nil {
				prefs = stored
			}
		}
		handler.NegotiateResponse(w, r, "page/user/profile.tmpl", map[string]interface{}{
			"title":              "Profile",
			"page":               "profile",
			"flash":              handler.TakeFlash(w, r),
			"notification_prefs": prefs,
		})
	})

	// User security settings page (per AI.md PART 14: /users/ is plural)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/security", twoFAHandler.ShowSecurityPage)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/security/recovery", twoFAHandler.ShowSecurityPage)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/security/passkeys", twoFAHandler.ShowSecurityPage)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/passkeys/{passkey_id}/revoke", twoFAHandler.RevokeUserPasskey)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/passkeys/registration/start", passkeyHandler.StartPasskeyRegistration)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/passkeys/registration/complete", passkeyHandler.CompletePasskeyRegistration)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/recovery-keys/ack", passkeyHandler.AcknowledgeRecoveryKeys)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/security/password", twoFAHandler.ShowSecurityPage)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Get("/users/security/2fa", twoFAHandler.ShowTwoFactorSetupForm)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/2fa/start", twoFAHandler.StartTwoFactorSetupForm)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/2fa/verify", twoFAHandler.EnableTwoFactorForm)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/2fa/disable", twoFAHandler.DisableTwoFactorForm)
	r.With(middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()).Post("/users/security/recovery/regenerate", twoFAHandler.RegenerateRecoveryKeysForm)

	// Removed - moved to adminRoutes group above

	// Location management pages
	r.With(middleware.RequireAuth(db)).Get("/users/locations/new", locationHandler.ShowAddLocationPage)
	r.With(middleware.RequireAuth(db)).Get("/users/locations/{id}/edit", locationHandler.ShowEditLocationPage)

	// API routes - all API endpoints under /api/{api_version}
	// AI.md: API version prefix is configurable (default: "v1")
	apiV1 := chi.NewRouter()
	r.Mount(cfg.GetAPIPath(), apiV1)
	mcpServer := mcp.NewServer(r, cfg, database.GetServerStore(), Version)
	adminWebHandler.SetLLMSHandler(mcpServer)
	mcpAccess := middleware.OptionalAuth(db)(mcpServer)
	mcpEndpoint := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		request = request.Clone(request.Context())
		request.Header = request.Header.Clone()
		request.Header.Del("Cookie")
		mcpAccess.ServeHTTP(w, request)
	})
	apiV1.Handle("/server/mcp", mcpEndpoint)
	apiV1.Post("/server/reports/{name}", handler.ReceivePublicReport)
	mcpHelp := mcpHelpSource{server: mcpServer}
	apiV1.Get("/server/help/mcp", handler.GetMCPHelpAPI(cfg, mcpHelp))
	r.Get("/server/help/mcp", handler.ShowMCPHelpPage(cfg, mcpHelp))
	r.Handle("/api/mcp", mcpEndpoint)
	r.Handle("/mcp", mcpEndpoint)
	themePrefsHandler := handler.NewPreferencesHandler(db)
	apiV1.Get("/server/preferences", themePrefsHandler.ExportCurrentPreferences)
	apiV1.Post("/server/preferences", themePrefsHandler.SavePreferences)
	apiV1.Get("/server/preferences/sync", themePrefsHandler.ExportPreferences)
	apiV1.Get("/server/preferences/sync/import", themePrefsHandler.ImportPreferences)

	// Weather API routes (optional auth + API rate limiting)
	weatherAPI := chi.NewRouter()
	weatherAPI.Use(middleware.OptionalAuth(db))
	weatherAPI.Use(middleware.UserAPIActivity(db))
	weatherAPI.Use(middleware.APIRateLimitMiddleware())
	apiV1.Mount("/", weatherAPI)
	registerAPIRoot(weatherAPI, cfg.GetAPIVersion(), cfg.GetAPIPath(), cfg.GetAdminAPIPath())
	{
		// Weather endpoints per AI.md PART 36
		weatherAPI.Get("/weather", apiHandler.GetWeather)
		weatherAPI.Get("/weather/{location}", apiHandler.GetWeatherByLocation)
		weatherAPI.Get("/weather/forecast", apiHandler.GetForecast)
		weatherAPI.Get("/weather/locations", apiHandler.GetLocation)

		// Backwards compatibility - old paths (deprecated)
		weatherAPI.Get("/forecasts", apiHandler.GetForecast)
		weatherAPI.Get("/forecasts/{location}", apiHandler.GetForecastByLocation)

		// Additional endpoints
		weatherAPI.Get("/ip", apiHandler.GetIP)
		weatherAPI.Get("/docs", apiHandler.GetDocsJSON)
		weatherAPI.Get("/earthquakes", earthquakeHandler.HandleEarthquakeAPI)
		weatherAPI.Get("/earthquakes/{id}", earthquakeHandler.HandleEarthquakeByIDAPI)
		weatherAPI.Get("/severe-weather", severeWeatherHandler.HandleSevereWeatherAPI)
		weatherAPI.Get("/severe-weather/{id}", severeWeatherHandler.HandleAlertByIDAPI)
		weatherAPI.Get("/moon", moonHandler.HandleMoonAPI)
		weatherAPI.Get("/moon/calendar", moonHandler.HandleMoonCalendarAPI)
		weatherAPI.Get("/sun", moonHandler.HandleSunAPI)
		weatherAPI.Get("/history", apiHandler.GetHistoricalWeather)

		// CLI client compatibility aliases (IDEA.md endpoints)
		weatherAPI.Get("/weather/alerts", severeWeatherHandler.HandleSevereWeatherAPI)
		weatherAPI.Get("/weather/moon", moonHandler.HandleMoonAPI)
		weatherAPI.Get("/weather/history", apiHandler.GetHistoricalWeather)

	}

	// Public blocklist endpoint (no auth required)
	apiV1.Get("/blocklist", func(w http.ResponseWriter, r *http.Request) {
		handler.RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{
			"blocklist": util.UsernameBlocklist,
			"count":     util.GetBlocklistSize(),
			"public":    util.IsBlocklistPublic(),
			"note":      "These usernames are reserved and cannot be used for registration. The blocklist does not apply to the first user (admin setup).",
		})
	})

	// Public server API endpoints (AI.md PART 14: every web page has corresponding API)
	apiV1.Get("/server/about", handler.GetAboutAPI(db, cfg))
	apiV1.Get("/server/privacy", handler.GetPrivacyAPI(db, cfg))
	apiV1.Get("/server/help", handler.GetHelpAPI(db, cfg))
	apiV1.Get("/server/terms", handler.GetTermsAPI(db, cfg))
	apiV1.Get("/server/contact", handler.GetContactFormAPI(db, cfg))
	apiV1.Post("/server/contact", handler.HandleContactFormSubmission(db, cfg))
	apiV1.Get("/server/dpo", handler.GetDPOAPI(cfg))
	apiV1.Get("/server/security", handler.GetSecurityAPI(cfg))
	apiV1.Get("/server/security/policy", handler.GetSecurityPolicyAPI())
	apiV1.Get("/server/security/thanks", handler.GetSecurityThanksAPI())

	// Auth API routes per AI.md PART 33
	authAPI := chi.NewRouter()
	apiV1.Mount("/server/auth", authAPI)
	{
		// Public auth endpoints (no auth required)
		authAPI.Get("/saml", samlAuthHandler.ListAPIProviders)
		authAPI.Get("/saml/{provider}", samlAuthHandler.StartAPILogin)
		authAPI.Post("/saml/{provider}/exchange", samlAuthHandler.ExchangeAPILogin)
		authAPI.With(samlAuthHandler.APIAuthMiddleware).Post("/saml/{provider}/slo", samlAuthHandler.StartAPISAMLLogout)
		authAPI.Get("/check", handler.HandleAuthCheck(database.GetServerStore(), database.GetUsersStore(), cfg))
		authAPI.Post("/register", authAPIHandler.HandleAPIRegister)
		authAPI.Post("/login", authAPIHandler.HandleAPILogin)
		authAPI.Post("/2fa", authAPIHandler.HandleAPI2FA)
		authAPI.Post("/passkey/challenge", passkeyHandler.BeginPasskeyChallenge)
		authAPI.Post("/passkey/verify", passkeyHandler.VerifyPasskey)
		// Admin passkey login challenge/verify per AI.md PART 17 line
		// 28679 ("passkey can be used as primary login or as 2FA"). The
		// pending session token is issued by HandleLogin (`/server/auth/login`)
		// after admin password verify when the admin has at least one
		// passkey registered.
		authAPI.Post("/admin/passkey/challenge", adminPasskeyHandler.BeginPasskeyChallenge)
		authAPI.Post("/admin/passkey/verify", adminPasskeyHandler.VerifyPasskey)
		authAPI.Post("/recovery/use", authAPIHandler.HandleAPIRecoveryUse)
		authAPI.Post("/password/forgot", authAPIHandler.HandleAPIPasswordForgot)
		authAPI.Post("/password/reset", authAPIHandler.HandleAPIPasswordReset)
		authAPI.Post("/verify", authAPIHandler.HandleAPIVerifyEmail)
		authAPI.Get("/activate/{token}", authAPIHandler.ValidateUserActivation)
		authAPI.Post("/activate/{token}", authAPIHandler.CompleteUserActivation)

		// User invite endpoints (no auth required - token validates)
		authAPI.Get("/invite/user/{token}", authAPIHandler.HandleAPIUserInviteValidate)
		authAPI.Post("/invite/user/{token}", authAPIHandler.HandleAPIUserInviteComplete)
		authAPI.Get("/invite/server/{token}", authAPIHandler.HandleAPIServerInviteValidate)
		authAPI.Post("/invite/server/{token}", authAPIHandler.HandleAPIServerInviteComplete)

		// Protected auth endpoints (require auth)
		authAPI.With(middleware.RequireAuth(db), middleware.UserAPIActivity(db)).Post("/logout", authAPIHandler.HandleAPILogout)
		authAPI.With(middleware.RequireAuth(db), middleware.UserAPIActivity(db)).Post("/refresh", authAPIHandler.HandleAPIRefresh)
	}

	// Users API routes per AI.md PART 33 (spec uses /api/v1/users not /api/v1/user)
	usersAPI := chi.NewRouter()
	usersAPI.Use(middleware.RequireAuth(db))
	usersAPI.Use(middleware.BlockAdminFromUserRoutes())
	usersAPI.Use(middleware.UserAPIActivity(db))
	apiV1.Mount("/users", usersAPI)
	{
		usersAPI.Get("/", authHandler.GetCurrentUser)
		usersAPI.Patch("/", authHandler.UpdateProfile)

		// User settings API per AI.md PART 34
		usersAPI.Get("/settings", userSettingsHandler.GetSettings)
		usersAPI.Patch("/settings", userSettingsHandler.UpdateSettings)
		usersAPI.Get("/settings/privacy", userSettingsHandler.GetPrivacySettingsAPI)
		usersAPI.Patch("/settings/privacy", userSettingsHandler.PatchPrivacySettingsAPI)
		usersAPI.Get("/settings/appearance", userSettingsHandler.GetAppearanceSettingsAPI)
		usersAPI.Patch("/settings/appearance", userSettingsHandler.PatchAppearanceSettingsAPI)
		usersAPI.Get("/consents", userConsentHandler.GetConsentHistory)
		usersAPI.Patch("/consents", userConsentHandler.UpdateConsentHistory)
		usersAPI.Post("/consents/import", userConsentHandler.ImportCookieConsent)
		usersAPI.Post("/reauthenticate", privacyRequestHandler.Reauthenticate)
		usersAPI.Post("/reauthenticate/passkey/challenge", privacyRequestHandler.ReauthenticatePasskeyChallenge)
		usersAPI.Post("/data/export", privacyRequestHandler.RequestExportAPI)
		usersAPI.Get("/data/export/{export_id}", privacyRequestHandler.DownloadExport)
		usersAPI.Get("/data/requests/{request_id}", privacyRequestHandler.RequestStatusAPI)
		usersAPI.Post("/data/delete", privacyRequestHandler.RequestDeletionAPI)
		usersAPI.Post("/data/delete/{request_id}/cancel", privacyRequestHandler.CancelDeletionAPI)

		// User tokens API per AI.md PART 34
		usersAPI.Get("/tokens", userSettingsHandler.ListTokens)
		usersAPI.Post("/tokens", userSettingsHandler.CreateToken)
		usersAPI.Get("/tokens/{token_id}", userSettingsHandler.GetTokenDetails)
		usersAPI.Delete("/tokens/{token_id}", userSettingsHandler.RevokeToken)
		usersAPI.Post("/tokens/{token_id}/rotate", userSettingsHandler.RotateToken)

		// Avatar API per AI.md PART 34
		usersAPI.Get("/avatar", userPublicHandler.GetCurrentUserAvatar)
		usersAPI.Post("/avatar", userPublicHandler.UploadAvatar)
		usersAPI.Patch("/avatar", userPublicHandler.UpdateAvatarSettings)
		usersAPI.Delete("/avatar", userPublicHandler.ResetAvatar)

		// Security endpoints
		usersAPI.Get("/security", twoFAHandler.GetTwoFactorStatus)
		usersAPI.Get("/security/2fa", twoFAHandler.GetTwoFactorStatus)
		usersAPI.Post("/security/2fa/start", twoFAHandler.StartTwoFactorSetup)
		usersAPI.Post("/security/2fa/verify", twoFAHandler.EnableTwoFactor)
		usersAPI.Post("/security/2fa/disable", twoFAHandler.DisableTwoFactor)
		usersAPI.Post("/security/recovery/regenerate", twoFAHandler.RegenerateRecoveryKeys)
		usersAPI.Get("/security/passkeys", passkeyHandler.ListPasskeys)
		usersAPI.Post("/security/passkeys/registration/start", passkeyHandler.StartPasskeyRegistration)
		usersAPI.Post("/security/passkeys/registration/complete", passkeyHandler.CompletePasskeyRegistration)
		usersAPI.Post("/security/recovery-keys/ack", passkeyHandler.AcknowledgeRecoveryKeys)
		usersAPI.Delete("/security/passkeys/{passkey_id}", passkeyHandler.DeletePasskey)

		// Password change per AI.md PART 34
		usersAPI.Post("/security/password", userPublicHandler.ChangePassword)
		usersAPI.Post("/security/email", userPublicHandler.ChangeEmail)
		usersAPI.Delete("/account", userPublicHandler.DeleteAccount)

		usersAPI.Get("/sessions", userSettingsHandler.ListSessions)
		usersAPI.Delete("/sessions", userSettingsHandler.RevokeAllSessions)
		usersAPI.Delete("/sessions/{id}", userSettingsHandler.RevokeSession)

		// Channel preferences
		usersAPI.Get("/preferences", preferencesHandler.GetUserPreferences)
		usersAPI.Put("/preferences/{id}", preferencesHandler.UpdatePreference)
		usersAPI.Post("/preferences", preferencesHandler.CreatePreference)
		usersAPI.Delete("/preferences/{id}", preferencesHandler.DeletePreference)

		// Subscriptions
		usersAPI.Get("/subscriptions", preferencesHandler.GetSubscriptions)
		usersAPI.Put("/subscriptions/{id}", preferencesHandler.UpdateSubscription)
		usersAPI.Post("/subscriptions", preferencesHandler.CreateSubscription)
	}

	// Note: 2FA routes already registered under usersAPI (/users/security/2fa/*)

	// Public user profile endpoint per AI.md PART 34
	// Uses OptionalAuth to support both authenticated and anonymous requests
	// Private profiles return 404 to prevent existence leakage
	apiV1.With(middleware.OptionalAuth(db)).Get("/public/users/{username}", userPublicHandler.GetPublicProfile)

	// Location API routes (require auth)
	// Public location endpoints (no auth required)
	apiV1.Get("/locations/search", locationHandler.SearchLocations)
	apiV1.Get("/locations/lookup/zip/{code}", locationHandler.LookupZipCode)
	apiV1.Get("/locations/lookup/coords", locationHandler.LookupCoordinates)

	// Protected location endpoints (require auth)
	locationAPI := chi.NewRouter()
	locationAPI.Use(middleware.RequireAuth(db))
	locationAPI.Use(middleware.UserAPIActivity(db))
	locationAPI.Use(middleware.BlockAdminFromUserRoutes())
	apiV1.Mount("/users/locations", locationAPI)
	{
		locationAPI.Get("/", locationHandler.ListLocations)
		locationAPI.Get("/{id}", locationHandler.GetLocation)
		locationAPI.Post("/", locationHandler.CreateLocation)
		locationAPI.Put("/{id}", locationHandler.UpdateLocation)
		locationAPI.Delete("/{id}", locationHandler.DeleteLocation)
		locationAPI.Put("/{id}/alerts", locationHandler.ToggleAlerts)
	}

	// WebUI Notification API routes - User (per AI.md PART 14: /users/ is plural)
	usersNotificationAPI := chi.NewRouter()
	usersNotificationAPI.Use(middleware.RequireAuth(db))
	usersNotificationAPI.Use(middleware.UserAPIActivity(db))
	usersNotificationAPI.Use(middleware.BlockAdminFromUserRoutes())
	apiV1.Mount("/users/notifications", usersNotificationAPI)
	{
		usersNotificationAPI.Get("/", notificationAPIHandler.GetUserNotifications)
		usersNotificationAPI.Get("/unread", notificationAPIHandler.GetUserUnreadNotifications)
		usersNotificationAPI.Get("/count", notificationAPIHandler.GetUserUnreadCount)
		usersNotificationAPI.Get("/stats", notificationAPIHandler.GetUserStats)
		usersNotificationAPI.Patch("/{id}/read", notificationAPIHandler.MarkUserNotificationRead)
		usersNotificationAPI.Patch("/read", notificationAPIHandler.MarkAllUserNotificationsRead)
		usersNotificationAPI.Patch("/{id}/dismiss", notificationAPIHandler.DismissUserNotification)
		usersNotificationAPI.Delete("/{id}", notificationAPIHandler.DeleteUserNotification)
		usersNotificationAPI.Post("/{notification_id}/read", notificationAPIHandler.MarkUserNotificationRead)
		usersNotificationAPI.Post("/read-all", notificationAPIHandler.MarkAllUserNotificationsRead)
		usersNotificationAPI.Delete("/", notificationAPIHandler.ClearUserNotifications)
		usersNotificationAPI.Get("/ws", notificationAPIHandler.HandleWebSocketConnection)
		usersNotificationAPI.Get("/preferences", notificationAPIHandler.GetUserPreferences)
		usersNotificationAPI.Patch("/preferences", notificationAPIHandler.UpdateUserPreferences)
	}

	// Admin API routes (require admin role + stricter rate limiting)
	// AI.md: Admin API at /api/{api_version}/server/{admin_path}/
	apiV1.Post("/server/"+cfg.GetAdminPath()+"/nodes/join", cluster.JoinHandler(database.GetServerStore()))
	apiV1.Get("/server/cluster/identity", handler.ClusterIdentity)
	setupTokenAuth := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authorization := strings.TrimSpace(r.Header.Get("Authorization"))
			if len(authorization) < len("Bearer ") || !strings.EqualFold(authorization[:len("Bearer ")], "Bearer ") {
				handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.setup.invalid_setup_token"))
				return
			}
			token := strings.TrimSpace(authorization[len("Bearer "):])
			valid, err := util.ValidateSetupToken(paths.GetConfigDir(), token)
			if err != nil || !valid {
				handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.setup.invalid_setup_token"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	setupAPIPrefix := "/server/" + cfg.GetAdminPath() + "/setup"
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Get(setupAPIPrefix, setupHandler.GetSetupStatus)
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Get(setupAPIPrefix+"/", setupHandler.GetSetupStatus)
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/verify", setupHandler.VerifySetupToken)
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/account", handler.SetupAPIAccount(setupHandler.CreateAdmin, setupAPIPrefix+"/token"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/token", handler.SetupAPIToken(setupHandler.ProcessAPIToken, setupAPIPrefix+"/config"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/config", handler.SetupAPIFormStep(setupHandler.ProcessServerConfig, setupAPIPrefix+"/config", setupAPIPrefix+"/security", "app_name", "domain", "mode", "timezone", "skip"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/security", handler.SetupAPIFormStep(setupHandler.ProcessSecurity, setupAPIPrefix+"/security", setupAPIPrefix+"/services", "backup_password", "backup_password_confirm", "enable_2fa", "skip"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/totp/setup", handler.SetupAPIFormStep(setupHandler.SetupTOTP, setupAPIPrefix+"/totp/setup", setupAPIPrefix+"/totp/verify"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/totp/verify", handler.SetupAPIFormStep(setupHandler.VerifyTOTP, setupAPIPrefix+"/totp/verify", setupAPIPrefix+"/totp/recovery-keys/ack", "code", "totp_code"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/totp/recovery-keys/ack", handler.SetupAPIFormStep(setupHandler.AcknowledgeTOTPRecoveryKeys, setupAPIPrefix+"/totp/recovery-keys/ack", setupAPIPrefix+"/services", "acknowledgement_id", "acknowledged"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/services", handler.SetupAPIFormStep(setupHandler.ProcessServices, setupAPIPrefix+"/services", setupAPIPrefix+"/complete", "enable_ssl", "ssl_domain", "ssl_email", "registration_mode", "skip"))
	apiV1.With(middleware.StrictRateLimitMiddleware(), setupTokenAuth).Post(setupAPIPrefix+"/complete", handler.SetupAPIComplete(setupHandler.CompleteSetup, "/server/"+cfg.GetAdminPath()))
	adminAPI := chi.NewRouter()
	adminAPI.Use(middleware.StrictRateLimitMiddleware())
	adminAPI.Use(middleware.TokenAuthMiddleware(database.GetServerStore(), db))
	// TokenAuthMiddleware accepts admin and regular-user tokens alike, so the
	// admin group must additionally require an admin token or a usr_ token
	// would reach every admin config, scheduler and restart route.
	adminAPI.Use(middleware.RequireAdminToken())
	// Log all admin API actions
	adminAPI.Use(middleware.AuditLogger(db))
	apiV1.Mount("/server/"+cfg.GetAdminPath(), adminAPI)
	{
		adminAPI.Get("/network", adminNetworkHandler.GetNetworkSettingsAPI)
		adminAPI.Patch("/network", adminNetworkHandler.PatchNetworkSettingsAPI)
		adminAPI.Get("/url/settings", handler.GetURLDetectionSettingsAPI)
		adminAPI.Patch("/url/settings", handler.PatchURLDetectionSettingsAPI)
		adminAPI.Get("/compliance", handler.GetComplianceStatus)
		adminAPI.Get("/compliance/standards", handler.GetComplianceStandards)
		adminAPI.Patch("/compliance/standards", handler.PatchComplianceStandard)
		adminAPI.Post("/compliance/report", handler.GenerateComplianceReport)
		adminAPI.Get("/compliance/report/{report_id}", handler.GetComplianceReport)
		adminAPI.Get("/compliance/audit", handler.ListComplianceAudit)
		adminAPI.Get("/compliance/breaches", handler.ListComplianceBreaches)
		adminAPI.Post("/compliance/breaches", handler.CreateComplianceBreach)
		adminAPI.Get("/compliance/breaches/{breach_id}/affected", handler.ComplianceBreachAffected)
		adminAPI.Get("/compliance/breaches/{breach_id}/timeline", handler.ComplianceBreachTimeline)
		adminAPI.Get("/compliance/breaches/{breach_id}/report", handler.ReportAdminBreach)
		adminAPI.Get("/compliance/breaches/{breach_id}", handler.GetComplianceBreach)
		adminAPI.Patch("/compliance/breaches/{breach_id}", handler.PatchComplianceBreach)
		adminAPI.Post("/compliance/breaches/{breach_id}/investigate", handler.ApplyComplianceBreachAction)
		adminAPI.Post("/compliance/breaches/{breach_id}/contain", handler.ApplyComplianceBreachAction)
		adminAPI.Post("/compliance/breaches/{breach_id}/notify", handler.ApplyComplianceBreachAction)
		adminAPI.Post("/compliance/breaches/{breach_id}/resolve", handler.ApplyComplianceBreachAction)
		adminAPI.Get("/nodes", handler.ListClusterNodesAPI)
		adminAPI.Get("/nodes/settings", handler.GetClusterNodeSettingsAPI)
		adminAPI.Patch("/nodes/settings", handler.UpdateClusterNodeSettingsAPI)
		adminAPI.Get("/nodes/{node}", handler.GetClusterNodeAPI)
		adminAPI.Post("/nodes/tokens", handler.GenerateClusterJoinTokenAPI)
		adminAPI.Put("/nodes/api-key", handler.SetClusterAPIKeyAPI)
		adminAPI.Delete("/nodes/api-key", handler.RemoveClusterAPIKeyAPI)
		adminAPI.Post("/nodes/leave", handler.LeaveClusterAPI)
		adminModel := &model.AdminModel{Store: adminAccountsDB}

		// AI.md PART 17: the admin's own account API lives under
		// /api/{api_version}/server/{admin_path}/{admin_username}/
		adminSelfAPI := chi.NewRouter()
		adminSelfAPI.Use(handler.RequireAdminSelfAPI())
		adminAPI.Mount("/{admin_username}", adminSelfAPI)
		getCurrentAdmin := func(w http.ResponseWriter, req *http.Request) (*model.Admin, bool) {
			adminValue, exists := reqctx.GetValue(req.Context(), "admin")
			if !exists {
				handler.RespondError(w, req, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(req, "errors.admin.admins.not_authenticated"))
				return nil, false
			}

			admin, ok := adminValue.(*model.Admin)
			if !ok || admin == nil {
				handler.RespondError(w, req, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(req, "errors.admin.admins.invalid_admin_id"))
				return nil, false
			}

			return admin, true
		}

		// admin_preferences (src/database/server_schema.go) stores
		// preferences as a single JSON blob column (admin_id, preferences,
		// updated_at) — not individual theme/language/... columns.
		loadAdminPreferences := func(adminID int64) (*model.AdminPreferences, error) {
			return loadAdminPreferencesRow(adminAccountsDB, adminID)
		}

		countOtherActiveSuperAdmins := func(excludeID int64) (int, error) {
			var count int
			err := database.QueryRowContext(context.Background(), adminAccountsDB, database.TimeoutSimpleSelect, `
				SELECT COUNT(*)
				FROM admins
				WHERE is_super_admin = 1 AND is_active = 1 AND id != ?
			`, excludeID).Scan(&count)
			if err != nil {
				return 0, fmt.Errorf("failed to count active super admins: %w", err)
			}

			return count, nil
		}

		buildInviteURL := func(req *http.Request, token string) string {
			return util.BuildURL(req, "/server/auth/invite/server/"+token)
		}

		buildUserInviteURL := func(req *http.Request, token string) string {
			return util.BuildURL(req, "/server/auth/invite/user/"+token)
		}

		userInviteStatus := func(invite model.UserInvite) string {
			if invite.UsedAt != nil || (invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses) {
				return "used"
			}
			if time.Now().After(invite.ExpiresAt) {
				return "expired"
			}
			return "pending"
		}

		// Server management API - all under /server/ per spec
		// User management
		adminAPI.Post("/users", adminHandler.CreateUser)
		adminAPI.Get("/users", adminHandler.ListUsers)
		adminAPI.Put("/users/{id}", adminHandler.UpdateUser)
		adminAPI.Delete("/users/{id}", adminHandler.DeleteUser)
		adminAPI.Get("/roles", handler.AdminListRolesAPI)
		adminAPI.Post("/roles", handler.AdminCreateRoleAPI)
		adminAPI.Get("/roles/{id}", handler.AdminGetRoleAPI)
		adminAPI.Patch("/roles/{id}", handler.AdminUpdateRoleAPI)
		adminAPI.Delete("/roles/{id}", handler.AdminDeleteRoleAPI)
		adminAPI.Get("/users/invites", func(w http.ResponseWriter, r *http.Request) {
			invites, err := userInviteModel.ListInvites()
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_invites"))
				return
			}

			responseInvites := make([]map[string]interface{}, 0, len(invites))
			for _, invite := range invites {
				responseInvites = append(responseInvites, map[string]interface{}{
					"id":         invite.ID,
					"token":      invite.Token,
					"username":   invite.Username,
					"email":      invite.Email,
					"role":       invite.Role,
					"expires_at": invite.ExpiresAt,
					"used_at":    invite.UsedAt,
					"status":     userInviteStatus(invite),
				})
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "invites": responseInvites})
		})
		adminAPI.Post("/users/invites", func(w http.ResponseWriter, r *http.Request) {
			if _, ok := getCurrentAdmin(w, r); !ok {
				return
			}

			var req struct {
				Username      string `json:"username"`
				Email         string `json:"email"`
				Role          string `json:"role"`
				ExpiresInDays int    `json:"expires_in_days"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}

			username := util.NormalizeUsername(req.Username)
			if err := util.ValidateAdminUsername(username); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.invalid_username"))
				return
			}

			email := util.NormalizeEmail(req.Email)
			if err := util.ValidateEmail(email); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.invalid_email"))
				return
			}

			if _, err := (&model.UserModel{Store: db}).GetByUsername(username); err == nil {
				handler.RespondError(w, r, http.StatusBadRequest, "CONFLICT", handler.Translate(r, "errors.admin.admins.username_in_use"))
				return
			}

			if _, err := (&model.UserModel{Store: db}).GetByEmail(email); err == nil {
				handler.RespondError(w, r, http.StatusBadRequest, "CONFLICT", handler.Translate(r, "errors.admin.admins.email_in_use"))
				return
			}

			expiresInDays := req.ExpiresInDays
			if expiresInDays <= 0 {
				expiresInDays = config.GetUserInviteExpirationDays()
			}

			role := strings.TrimSpace(req.Role)
			if role == "" {
				role = "user"
			}

			invite, err := userInviteModel.CreateInvite(username, email, role, expiresInDays)
			if err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.failed_to_create_invite"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":              true,
				"message":         handler.Translate(r, "success.admin.invites.created"),
				"invite":          invite,
				"invite_url":      buildUserInviteURL(r, invite.Token),
				"expires_in_days": expiresInDays,
			})
		})
		adminAPI.Get("/users/invites/{id}", func(w http.ResponseWriter, r *http.Request) {
			if _, ok := getCurrentAdmin(w, r); !ok {
				return
			}

			id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
			if err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_invite"))
				return
			}

			invite, err := userInviteModel.GetByID(id)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_invites"))
				return
			}
			if invite == nil {
				handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.invite_not_found"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":     true,
				"invite": invite,
				"status": userInviteStatus(*invite),
			})
		})
		adminAPI.Delete("/users/invites/{id}", func(w http.ResponseWriter, r *http.Request) {
			if _, ok := getCurrentAdmin(w, r); !ok {
				return
			}

			id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
			if err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_invite"))
				return
			}

			if err := userInviteModel.DeleteInvite(id); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_revoke_invite"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.invites.revoked")})
		})

		// AI.md PART 17 header spec: JSON counterpart of the admin global search
		adminAPI.Get("/settings/search", handler.AdminSearchAPI)

		// Settings management
		adminAPI.Get("/settings", adminHandler.ListSettings)
		adminAPI.Patch("/settings", adminSettingsHandler.UpdateSettings)
		adminAPI.Get("/settings/{key}", adminHandler.GetSetting)
		adminAPI.Put("/settings/{key}", adminHandler.UpdateSetting)
		adminAPI.Get("/settings/all", adminSettingsHandler.GetAllSettings)
		adminAPI.Put("/settings/bulk", adminSettingsHandler.UpdateSettings)
		adminAPI.Post("/settings/reset", adminSettingsHandler.ResetSettings)
		adminAPI.Get("/settings/export", adminSettingsHandler.ExportSettings)
		adminAPI.Post("/settings/import", adminSettingsHandler.ImportSettings)
		adminAPI.Post("/settings/reload", adminSettingsHandler.ReloadConfig)

		// Admin settings sub-endpoints
		adminAPI.Post("/users/settings", adminUsersHandler.UpdateUserSettings)
		adminAPI.Put("/settings/cache", handler.UpdateCacheConfig)
		adminAPI.Get("/security/ratelimit", handler.GetRateLimitConfig)
		adminAPI.Patch("/security/ratelimit", handler.UpdateRateLimitConfig)
		adminAPI.Get("/security/settings", handler.GetSecuritySettingsAPI)
		adminAPI.Patch("/security/settings", handler.PatchSecuritySettingsAPI)
		adminAPI.Get("/security/locked-accounts", handler.ListLockedAccountsAPI)
		adminAPI.Delete("/security/locked-accounts/{kind}/{id}", handler.UnlockAccountAPI)
		adminAPI.Get("/security/reports", handler.ListSecurityReportsAPI)
		adminAPI.Get("/security/reports/{tracking_id}", handler.GetSecurityReportAPI)
		adminAPI.Patch("/security/reports/{tracking_id}", handler.UpdateSecurityReportAPI)
		adminAPI.Get("/security/policy", handler.GetAdminSecurityPolicyAPI)
		adminAPI.Put("/security/policy", handler.PutAdminSecurityPolicyAPI)
		adminAPI.Delete("/security/policy", handler.DeleteAdminSecurityPolicyAPI)
		adminAPI.Get("/security/auth", adminAuthHandler.GetAuthSettingsAPI)
		adminAPI.Patch("/security/auth", adminAuthHandler.PatchAuthSettingsAPI)
		adminAPI.Post("/security/auth", adminAuthHandler.UpdateAuthSettings)
		adminAPI.Get("/security/auth/oidc/providers", adminAuthHandler.ListOIDCProvidersAPI)
		adminAPI.Post("/security/auth/oidc/providers", adminAuthHandler.CreateOIDCProviderAPI)
		adminAPI.Get("/security/auth/oidc/providers/{provider}", adminAuthHandler.GetOIDCProviderAPI)
		adminAPI.Patch("/security/auth/oidc/providers/{provider}", adminAuthHandler.UpdateOIDCProviderAPI)
		adminAPI.Delete("/security/auth/oidc/providers/{provider}", adminAuthHandler.DeleteOIDCProviderAPI)
		adminAPI.Post("/security/auth/oidc/providers/{provider}/test", adminAuthHandler.TestOIDCProviderAPI)
		adminAPI.Get("/security/auth/ldap/providers", adminAuthHandler.ListLDAPProvidersAPI)
		adminAPI.Post("/security/auth/ldap/providers", adminAuthHandler.CreateLDAPProviderAPI)
		adminAPI.Get("/security/auth/ldap/providers/{provider}", adminAuthHandler.GetLDAPProviderAPI)
		adminAPI.Patch("/security/auth/ldap/providers/{provider}", adminAuthHandler.UpdateLDAPProviderAPI)
		adminAPI.Delete("/security/auth/ldap/providers/{provider}", adminAuthHandler.DeleteLDAPProviderAPI)
		adminAPI.Post("/security/auth/ldap/providers/{provider}/test", adminAuthHandler.TestLDAPProviderAPI)
		adminAPI.Get("/moderation/users/{id}", handler.GetModerationUserAPI)
		adminAPI.Delete("/moderation/users/{id}", handler.DeleteModerationUserAPI)
		adminAPI.Get("/security/auth/saml/providers", adminAuthHandler.ListSAMLProvidersAPI)
		adminAPI.Post("/security/auth/saml/providers", adminAuthHandler.CreateSAMLProviderAPI)
		adminAPI.Get("/security/auth/saml/providers/{provider}", adminAuthHandler.GetSAMLProviderAPI)
		adminAPI.Patch("/security/auth/saml/providers/{provider}", adminAuthHandler.UpdateSAMLProviderAPI)
		adminAPI.Delete("/security/auth/saml/providers/{provider}", adminAuthHandler.DeleteSAMLProvider)
		adminAPI.Post("/security/auth/saml/providers/{provider}/test", adminAuthHandler.TestSAMLProvider)
		adminAPI.Get("/security/auth/saml/providers/{provider}/metadata", adminAuthHandler.SAMLProviderMetadataAPI)
		adminAPI.Post("/security/auth/saml/providers/{provider}/certificate", adminAuthHandler.RegenerateSAMLSPCertificate)
		adminAPI.Post("/settings/weather", adminWeatherHandler.UpdateWeatherSettings)
		adminAPI.Post("/notifications", adminNotificationsHandler.UpdateNotificationSettings)
		adminAPI.Get("/network/geoip", adminGeoIPHandler.GetGeoIPSettingsAPI)
		adminAPI.Patch("/network/geoip", adminGeoIPHandler.PatchGeoIPSettingsAPI)
		adminAPI.Post("/network/geoip/update", adminGeoIPHandler.TriggerGeoIPUpdateAPI)
		blocklistsAPI := chi.NewRouter()
		adminAPI.Mount("/network/blocklists", blocklistsAPI)
		blocklistsAPI.Get("/", adminBlocklistHandler.Get)
		blocklistsAPI.Patch("/", adminBlocklistHandler.PatchSettings)
		blocklistsAPI.Post("/sources", adminBlocklistHandler.CreateSource)
		blocklistsAPI.Patch("/sources/{id}", adminBlocklistHandler.PatchSource)
		blocklistsAPI.Delete("/sources/{id}", adminBlocklistHandler.DeleteSource)
		blocklistsAPI.Post("/update", adminBlocklistHandler.UpdateAll)
		blocklistsAPI.Post("/update/{id}", adminBlocklistHandler.UpdateSource)
		blocklistsAPI.Get("/stats", adminBlocklistHandler.Stats)
		blocklistsAPI.Get("/check/{ip}", adminBlocklistHandler.CheckIP)
		adminAPI.Get("/security/allowlist", handler.ListAllowlist)
		adminAPI.Get("/security/blocked-ips", handler.ListIPBlocks)
		adminAPI.Post("/security/blocked-ips", handler.CreateIPBlock)
		adminAPI.Post("/security/blocked-ips/bulk", handler.BulkUnblockIPBlocks)
		adminAPI.Get("/security/blocked-ips/export", handler.ExportIPBlocks)
		adminAPI.Delete("/security/blocked-ips/expired", handler.PurgeExpiredIPBlocks)
		adminAPI.Patch("/security/blocked-ips/{ip}", handler.UpdateIPBlock)
		adminAPI.Get("/security/blocked-ips/{ip}", handler.GetIPBlock)
		adminAPI.Delete("/security/blocked-ips/{ip}", handler.DeleteIPBlock)
		adminAPI.Post("/security/allowlist", handler.AddAllowlist)
		adminAPI.Delete("/security/allowlist/{id}", handler.RemoveAllowlist)
		adminAPI.Get("/security/allowlist/check/{ip}", handler.CheckAllowlist)

		// API token management under /server/security/
		adminAPI.Get("/security/tokens", adminHandler.ListOwnAdminTokens)
		adminAPI.Delete("/security/tokens/{id}", adminHandler.RevokeOwnAdminToken)
		adminAPI.Post("/security/tokens/{id}/rotate", adminHandler.RotateOwnAdminToken)

		// Audit logs under /server/logs/
		adminAPI.Get("/logs/audit-logs", adminHandler.ListAuditLogs)
		adminAPI.Delete("/logs/audit-logs", adminHandler.ClearAuditLogs)

		// System stats
		adminAPI.Get("/stats", adminHandler.GetSystemStats)

		// Email settings per spec: /api/{api_version}/{admin_path}/email/
		adminAPI.Get("/email", func(w http.ResponseWriter, r *http.Request) {
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"enabled":  settingsModel.GetBool("email.enabled", false),
				"provider": settingsModel.GetString("email.provider", ""),
				"host":     settingsModel.GetString("email.host", ""),
				"port":     settingsModel.GetInt("email.port", 587),
				"from":     settingsModel.GetString("email.from", ""),
			})
		})
		adminAPI.Patch("/email", func(w http.ResponseWriter, r *http.Request) {
			var settings map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			for key, value := range settings {
				if err := settingsModel.SetSetting("email."+key, fmt.Sprintf("%v", value), "string"); err != nil {
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.core.failed_to_update_setting"), map[string]interface{}{"setting": key})
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.setup.email_settings_updated")})
		})
		adminAPI.Post("/email/test", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":      true,
				"message": handler.Translate(r, "success.admin.setup.test_email_unavailable"),
			})
		})

		// Branding per spec: /api/{api_version}/{admin_path}/branding/
		adminAPI.Get("/branding", adminBrandingHandler.Get)
		adminAPI.Patch("/branding", adminBrandingHandler.Update)

		// Canonical operator content APIs; the config files are authoritative.
		contentAPI := handler.AdminContentAPI{}
		adminAPI.Get("/pages", contentAPI.ListPages)
		adminAPI.Get("/pages/about", handler.NamedPageHandler("about", "name", contentAPI.GetPage))
		adminAPI.Patch("/pages/about", handler.NamedPageHandler("about", "name", contentAPI.PatchPage))
		adminAPI.Get("/pages/contact", handler.NamedPageHandler("contact", "name", contentAPI.GetPage))
		adminAPI.Patch("/pages/contact", handler.NamedPageHandler("contact", "name", contentAPI.PatchPage))
		adminAPI.Get("/pages/help", handler.NamedPageHandler("help", "name", contentAPI.GetPage))
		adminAPI.Patch("/pages/help", handler.NamedPageHandler("help", "name", contentAPI.PatchPage))
		adminAPI.Get("/pages/privacy", handler.NamedPageHandler("privacy", "name", contentAPI.GetPage))
		adminAPI.Patch("/pages/privacy", handler.NamedPageHandler("privacy", "name", contentAPI.PatchPage))
		adminAPI.Get("/pages/terms", handler.NamedPageHandler("terms", "name", contentAPI.GetPage))
		adminAPI.Patch("/pages/terms", handler.NamedPageHandler("terms", "name", contentAPI.PatchPage))
		adminAPI.Delete("/pages/{page}", contentAPI.DeletePage)
		adminAPI.Post("/pages/{page}/preview", contentAPI.PreviewPage)
		adminAPI.Get("/announcements", contentAPI.GetAnnouncements)
		adminAPI.Patch("/announcements", contentAPI.PatchAnnouncements)
		adminAPI.Get("/footer", contentAPI.GetFooter)
		adminAPI.Patch("/footer", contentAPI.PatchFooter)
		adminAPI.Get("/privacy", contentAPI.GetPrivacy)
		adminAPI.Patch("/privacy", contentAPI.PatchPrivacy)
		adminAPI.Get("/notifications", adminNotificationsHandler.GetNotificationSettings)
		adminAPI.Patch("/notifications", adminNotificationsHandler.UpdateNotificationSettings)
		adminAPI.Get("/updates", handler.GetUpdateSettings)
		adminAPI.Patch("/updates", handler.PatchUpdateSettings)
		adminAPI.Post("/updates/check", handler.CheckUpdateSettings)
		adminAPI.Post("/updates/apply", handler.ApplyUpdateSettings)
		adminAPI.Post("/updates/dismiss", handler.DismissUpdateSettings)
		adminAPI.Get("/web/well-known", adminWebHandler.GetWellKnown)
		adminAPI.Patch("/web/well-known", adminWebHandler.PatchWellKnown)
		adminAPI.Get("/web/well-known/preview/{name}", adminWebHandler.PreviewWellKnown)

		// Web settings per spec: /api/{api_version}/{admin_path}/web/
		adminAPI.Get("/web", func(w http.ResponseWriter, r *http.Request) {
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"robots_txt":   settingsModel.GetBool("web.robots_enabled", true),
				"security_txt": settingsModel.GetBool("web.security_enabled", true),
			})
		})
		adminAPI.Patch("/web", func(w http.ResponseWriter, r *http.Request) {
			var settings map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			for key, value := range settings {
				if err := settingsModel.SetSetting("web."+key, fmt.Sprintf("%v", value), "string"); err != nil {
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.core.failed_to_update_setting"), map[string]interface{}{"setting": key})
					return
				}
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.setup.web_settings_updated")})
		})

		// Admin status and health endpoints
		adminServerStatusHandler := handler.AdminServerStatus(db, port, httpsPort, sslManager)
		adminAPI.Get("/status", adminServerStatusHandler)
		adminAPI.Get("/status/health", adminServerStatusHandler)

		// Server restart per spec: POST /server/restart
		adminAPI.Post("/restart", func(w http.ResponseWriter, r *http.Request) {
			handler.RespondSuccess(w, r, handler.Translate(r, "success.admin.setup.restart_initiated"))
			// Signal after the response is written; the signal loop runs the graceful shutdown
			select {
			case restartRequested <- struct{}{}:
			default:
			}
		})

		// Scheduler per spec: /api/{api_version}/{admin_path}/scheduler/
		// AI.md PART 11 "Operator Token": masked view and regenerate (password re-prompt, audit event)
		adminAPI.Get("/security/operator-token", operatorTokenHandler.GetOperatorToken)
		adminAPI.Post("/security/operator-token", operatorTokenHandler.RegenerateOperatorToken)
		adminAPI.Get("/security/encryption", encryptionKeyHandler.GetEncryptionKey)
		adminAPI.Post("/security/encryption", encryptionKeyHandler.RotateEncryptionKey)

		adminAPI.Get("/scheduler", schedulerHandler.GetAllTasks)
		adminAPI.Get("/scheduler/{id}", schedulerHandler.GetTask)
		adminAPI.Get("/scheduler/{id}/history", schedulerHandler.GetTaskHistory)
		adminAPI.Patch("/scheduler/{id}", schedulerHandler.UpdateTask)
		adminAPI.Post("/scheduler/{id}/run", schedulerHandler.TriggerTask)
		adminAPI.Post("/scheduler/{id}/enable", schedulerHandler.EnableTask)
		adminAPI.Post("/scheduler/{id}/disable", schedulerHandler.DisableTask)

		// Notification channel management under /server/{admin_path}/notifications/channels/
		adminAPI.Get("/notifications/channels", channelHandler.ListChannels)
		adminAPI.Get("/notifications/channels/definitions", channelHandler.GetChannelDefinitions)
		adminAPI.Get("/notifications/channels/queue/stats", channelHandler.GetQueueStats)
		adminAPI.Get("/notifications/channels/history", channelHandler.GetNotificationHistory)
		adminAPI.Post("/notifications/channels/initialize", channelHandler.InitializeChannels)
		adminAPI.Get("/notifications/channels/{type}", channelHandler.GetChannel)
		adminAPI.Put("/notifications/channels/{type}", channelHandler.UpdateChannel)
		adminAPI.Post("/notifications/channels/{type}/enable", channelHandler.EnableChannel)
		adminAPI.Post("/notifications/channels/{type}/disable", channelHandler.DisableChannel)
		adminAPI.Post("/notifications/channels/{type}/test", channelHandler.TestChannel)
		adminAPI.Get("/notifications/channels/{type}/stats", channelHandler.GetChannelStats)

		// Admin profile per spec: /api/{api_version}/{admin_path}/profile/
		adminSelfAPI.Get("/profile", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			profile := *admin
			profile.PasswordHash = ""
			profile.APITokenPrefix = ""

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "profile": profile})
		})
		adminSelfAPI.Patch("/profile", adminEmailProfileHandler.UpdateAPI)
		adminSelfAPI.Post("/profile/password", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			var req struct {
				CurrentPassword string `json:"current_password"`
				NewPassword     string `json:"new_password"`
				ConfirmPassword string `json:"confirm_password"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}

			if req.CurrentPassword == "" {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.core.value_is_required"))
				return
			}

			if req.NewPassword != req.ConfirmPassword {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.passwords_do_not_match"))
				return
			}

			if len(req.NewPassword) < 8 {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.core.password_must_be_at_least_8_characters"))
				return
			}

			fullAdmin, err := adminModel.GetByID(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_verify_password"))
				return
			}

			valid, err := model.VerifyPassword(req.CurrentPassword, fullAdmin.PasswordHash)
			if err != nil || !valid {
				handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.admin.admins.current_password_is_incorrect"))
				return
			}

			if err := adminModel.UpdatePassword(admin.ID, req.NewPassword); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_password"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.auth.password_changed")})
		})
		adminSelfAPI.Get("/profile/token", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}
			var id int64
			var prefix, scope string
			var createdAt, expiresAt interface{}
			err := database.QueryRowContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect, `
				SELECT id, token_prefix, scope, created_at, expires_at
				FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'
			`, admin.ID).Scan(&id, &prefix, &scope, &createdAt, &expiresAt)
			if err != nil {
				handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.token_not_found"))
				return
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"id": id, "name": "profile", "token_prefix": prefix, "scope": scope, "created_at": createdAt, "expires_at": expiresAt}})
		})
		adminSelfAPI.Post("/profile/token", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}
			var req struct {
				CurrentPassword string `json:"current_password"`
				TOTPCode        string `json:"totp_code"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			if strings.TrimSpace(req.CurrentPassword) == "" {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.core.value_is_required"))
				return
			}
			if err := verifyAdminProfileTokenProof(adminAccountsDB, admin.ID, req.CurrentPassword, req.TOTPCode); err != nil {
				switch {
				case errors.Is(err, errAdminProfileTokenPassword):
					handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.admin.admins.current_password_is_incorrect"))
				case errors.Is(err, errAdminProfileTokenTOTP):
					handler.RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", handler.Translate(r, "errors.admin.totp.code_invalid"))
				default:
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_verify_password"))
				}
				return
			}
			newToken, tokenID, created, err := adminModel.CreateOrRotateProfileAPIToken(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_regenerate_token"))
				return
			}
			status := http.StatusOK
			if created {
				status = http.StatusCreated
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			writeJSON(w, status, map[string]interface{}{"ok": true, "data": map[string]interface{}{"id": tokenID, "token": newToken}})
		})
		adminSelfAPI.Get("/profile/sessions", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
			sessions, err := sessionModel.GetActiveSessions(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_sessions"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "sessions": sessions})
		})
		adminSelfAPI.Post("/profile/sessions/logout-all", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
			if err := sessionModel.DeleteAllSessionsForAdmin(admin.ID); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_logout_sessions"))
				return
			}

			http.SetCookie(w, middleware.ClearSessionCookie(r, middleware.SessionAccountAdmin))

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.auth.logout_all_sessions")})
		})
		adminSelfAPI.Get("/preferences", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			prefs, err := loadAdminPreferences(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_preferences"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "preferences": prefs})
		})
		adminSelfAPI.Patch("/preferences", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			currentPrefs, err := loadAdminPreferences(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_preferences"))
				return
			}

			var req struct {
				Theme                *string `json:"theme"`
				Language             *string `json:"language"`
				Timezone             *string `json:"timezone"`
				NotificationsEnabled *bool   `json:"notifications_enabled"`
				EmailNotifications   *bool   `json:"email_notifications"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}

			theme := currentPrefs.Theme
			language := currentPrefs.Language
			timezone := currentPrefs.Timezone
			notificationsEnabled := currentPrefs.NotificationsEnabled
			emailNotifications := currentPrefs.EmailNotifications

			if req.Theme != nil {
				switch *req.Theme {
				case "auto", "light", "dark":
					theme = *req.Theme
				default:
					handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.invalid_theme"))
					return
				}
			}

			if req.Language != nil {
				language = strings.TrimSpace(*req.Language)
				if language == "" {
					handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.language_required"))
					return
				}
			}

			if req.Timezone != nil {
				timezone = strings.TrimSpace(*req.Timezone)
				if timezone == "" {
					handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.timezone_required"))
					return
				}
			}

			if req.NotificationsEnabled != nil {
				notificationsEnabled = *req.NotificationsEnabled
			}

			if req.EmailNotifications != nil {
				emailNotifications = *req.EmailNotifications
			}

			updatedJSON, err := json.Marshal(model.AdminPreferences{
				AdminID:              admin.ID,
				Theme:                theme,
				Language:             language,
				Timezone:             timezone,
				NotificationsEnabled: notificationsEnabled,
				EmailNotifications:   emailNotifications,
			})
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_preferences"))
				return
			}

			// updated_at is bound as canonical UTC text so this writer agrees with the
			// INSERT above and with every reader of the column.
			if _, err := database.ExecContext(context.Background(), adminAccountsDB, database.TimeoutWrite, `
				UPDATE admin_preferences
				SET preferences = ?, updated_at = ?
				WHERE admin_id = ?
			`, string(updatedJSON), dbtime.FormatSQLTimestamp(time.Now()), admin.ID); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_preferences"))
				return
			}

			updatedPrefs, err := loadAdminPreferences(admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_preferences"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":          true,
				"message":     handler.Translate(r, "success.auth.preferences_updated"),
				"preferences": updatedPrefs,
			})
		})

		// Admin passkeys per AI.md PART 17 line 28674-28683
		// /api/{api_version}/{admin_path}/profile/security/passkeys
		adminSelfAPI.Get("/profile/security", adminPasskeyHandler.SecurityStatus)
		adminSelfAPI.Get("/profile/security/sessions", handler.ListAdminSecuritySessions)
		adminSelfAPI.Delete("/profile/security/sessions/{id}", handler.RevokeAdminSecuritySession)
		adminSelfAPI.Post("/profile/security/passkey/setup", adminPasskeyHandler.SetupPasskey)
		adminSelfAPI.Post("/profile/security/passkey/register", adminPasskeyHandler.RegisterPasskey)
		adminSelfAPI.Patch("/profile/security/passkey/{id}", adminPasskeyHandler.RenamePasskey)
		adminSelfAPI.Delete("/profile/security/passkey/{id}", adminPasskeyHandler.DeletePasskey)
		adminSelfAPI.Post("/profile/security/recovery-keys/ack", adminPasskeyHandler.AcknowledgeRecoveryKeys)
		adminSelfAPI.Get("/profile/security/totp", adminTOTPHandler.Status)
		adminSelfAPI.Post("/profile/security/totp/setup", adminTOTPHandler.SetupTOTP)
		adminSelfAPI.Post("/profile/security/totp/verify", adminTOTPHandler.VerifyTOTP)
		adminSelfAPI.Post("/profile/security/totp/recovery-keys", adminTOTPHandler.RegenerateRecoveryKeys)
		adminSelfAPI.Post("/profile/security/totp/disable", adminTOTPHandler.DisableTOTP)

		// Server Admin Privacy permits only an aggregate count and actions that
		// target a username the caller already knows.
		adminAPI.Get("/admins/count", func(w http.ResponseWriter, r *http.Request) {
			count, err := adminModel.GetCount()
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_count_admins"))
				return
			}
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "count": count})
		})
		adminIDForUsername := func(w http.ResponseWriter, r *http.Request) (int64, bool) {
			username := strings.TrimSpace(chi.URLParam(r, "username"))
			if err := util.ValidateAdminUsername(username); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_username"))
				return 0, false
			}
			var id int64
			err := database.QueryRowContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect,
				`SELECT id FROM admins WHERE username = ?`, username).Scan(&id)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.invalid_admin_id"))
				} else {
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_admins"))
				}
				return 0, false
			}
			return id, true
		}
		adminAPI.Delete("/admins/{username}", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			if !admin.IsSuperAdmin {
				handler.RespondError(w, r, http.StatusForbidden, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			id, ok := adminIDForUsername(w, r)
			if !ok {
				return
			}

			if id == admin.ID {
				handler.RespondError(w, r, http.StatusBadRequest, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			if id == 1 {
				handler.RespondError(w, r, http.StatusBadRequest, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			if err := adminModel.DeleteAdminAccount(id); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.failed_to_delete_admin"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.core.admin_deleted")})
		})
		adminAPI.Post("/admins/{username}/disable", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			if !admin.IsSuperAdmin {
				handler.RespondError(w, r, http.StatusForbidden, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			id, ok := adminIDForUsername(w, r)
			if !ok {
				return
			}

			if id == admin.ID {
				handler.RespondError(w, r, http.StatusBadRequest, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			if id == 1 {
				handler.RespondError(w, r, http.StatusBadRequest, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			targetAdmin, err := adminModel.GetByID(id)
			if err != nil {
				handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.invalid_admin_id"))
				return
			}

			if targetAdmin.IsSuperAdmin {
				otherSuperAdmins, err := countOtherActiveSuperAdmins(id)
				if err != nil {
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_count_admins"))
					return
				}
				if otherSuperAdmins == 0 {
					handler.RespondError(w, r, http.StatusBadRequest, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
					return
				}
			}

			if err := adminModel.UpdateAdminAccount(id, targetAdmin.Username, targetAdmin.Email, targetAdmin.IsSuperAdmin, false); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_admin"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.core.admin_disabled")})
		})
		adminAPI.Post("/admins/{username}/enable", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			if !admin.IsSuperAdmin {
				handler.RespondError(w, r, http.StatusForbidden, "FORBIDDEN", handler.Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
				return
			}

			id, ok := adminIDForUsername(w, r)
			if !ok {
				return
			}

			targetAdmin, err := adminModel.GetByID(id)
			if err != nil {
				handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.invalid_admin_id"))
				return
			}

			if err := adminModel.UpdateAdminAccount(id, targetAdmin.Username, targetAdmin.Email, targetAdmin.IsSuperAdmin, true); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_admin"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "message": handler.Translate(r, "success.admin.core.admin_enabled")})
		})
		adminAPI.Post("/admins/invite", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			var req struct {
				Email     string `json:"email"`
				ExpiresIn string `json:"expires_in"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}

			invite, expiresIn, err := adminInviteService.CreateInviteWithBaseURL(req.Email, int(admin.ID), req.ExpiresIn, util.BuildURL(r, ""))
			if err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.failed_to_create_invite"))
				return
			}

			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":         true,
				"message":    handler.Translate(r, "success.admin.core.admin_invite_created"),
				"token":      invite.Token,
				"email":      invite.InvitedEmail,
				"expires_at": invite.ExpiresAt,
				"expires_in": expiresIn,
				"invite_url": buildInviteURL(r, invite.Token),
			})
		})
		adminInvitesAPI := handler.NewAdminInvitesAPIHandler()
		adminAPI.Get("/admins/invites", adminInvitesAPI.List)
		adminAPI.Delete("/admins/invites/{id}", adminInvitesAPI.Revoke)

		// WebUI Notification API routes - Admin (root-level since notifications is a root admin path)
		adminSelfAPI.Get("/notifications", notificationAPIHandler.GetAdminNotifications)
		adminSelfAPI.Get("/notifications/ws", notificationAPIHandler.HandleWebSocketConnection)
		adminSelfAPI.Get("/notifications/unread", notificationAPIHandler.GetAdminUnreadNotifications)
		adminSelfAPI.Get("/notifications/count", notificationAPIHandler.GetAdminUnreadCount)
		adminSelfAPI.Get("/notifications/stats", notificationAPIHandler.GetAdminStats)
		adminSelfAPI.Patch("/notifications/{id}/read", notificationAPIHandler.MarkAdminNotificationRead)
		adminSelfAPI.Patch("/notifications/read", notificationAPIHandler.MarkAllAdminNotificationsRead)
		adminSelfAPI.Patch("/notifications/{id}/dismiss", notificationAPIHandler.DismissAdminNotification)
		adminSelfAPI.Delete("/notifications/{id}", notificationAPIHandler.DeleteAdminNotification)
		adminSelfAPI.Delete("/notifications", notificationAPIHandler.ClearAdminNotificationsAPI)
		adminSelfAPI.Post("/notifications/read-all", notificationAPIHandler.MarkAllAdminNotificationsRead)
		adminSelfAPI.Post("/notifications/{notification_id}/read", notificationAPIHandler.MarkAdminNotificationRead)
		adminSelfAPI.Get("/notifications/preferences", notificationAPIHandler.GetAdminPreferences)
		adminSelfAPI.Patch("/notifications/preferences", notificationAPIHandler.UpdateAdminPreferences)
		adminSelfAPI.Post("/notifications/send", notificationAPIHandler.SendTestNotification)

		// SMTP provider management under /server/
		adminAPI.Get("/email/smtp/providers", channelHandler.ListSMTPProviders)
		adminAPI.Post("/email/smtp/autodetect", channelHandler.AutoDetectSMTP)

		// Admin panel settings endpoints under /server/
		adminAPI.Put("/settings/web", handler.SaveWebSettings)
		adminAPI.Put("/settings/security", handler.SaveSecuritySettings)
		adminAPI.Put("/settings/database", handler.SaveDatabaseSettings)

		// Database management endpoints under /server/
		adminAPI.Post("/database/test", handler.TestDatabaseConnection)
		adminAPI.Post("/database/test-config", handler.TestDatabaseConfigConnection)
		adminAPI.Post("/database/optimize", handler.OptimizeDatabase)
		adminAPI.Post("/database/vacuum", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "maintenance_scheduler", taskScheduler)
			handler.VacuumDatabase(w, r.WithContext(ctx))
		})
		adminAPI.Post("/settings/cache/clear", handler.ClearCache)

		// Backup management per spec: /api/{api_version}/{admin_path}/backup/
		adminAPI.Get("/backup", handler.ListBackups)
		adminAPI.Post("/backup", handler.CreateBackup)
		adminAPI.Get("/backup/stats", handler.BackupStats)
		adminAPI.Get("/backup/settings", handler.GetBackupSettings)
		adminAPI.Patch("/backup/settings", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "scheduler", taskScheduler)
			handler.PatchBackupSettings(w, r.WithContext(ctx))
		})
		adminAPI.Post("/backup/test", handler.TestBackup)
		adminAPI.Get("/backup/schedule", handler.GetBackupSchedule)
		adminAPI.Post("/backup/schedule", handler.SaveBackupSchedule)
		adminAPI.Post("/backup/restore", handler.RestoreBackup)
		// The param is named :filename because that is the value the handlers
		// validate and resolve against the backup directory - a backup has no
		// identifier other than its file name.
		adminAPI.Get("/backup/{id}/download", handler.DownloadBackup)
		adminAPI.Get("/backup/{id}", handler.GetBackupDetails)
		adminAPI.Delete("/backup/{id}", handler.DeleteBackupByID)

		// Template management under /server/
		adminAPI.Get("/notifications/templates", templateHandler.ListTemplates)
		adminAPI.Get("/notifications/templates/variables", templateHandler.GetTemplateVariables)
		adminAPI.Post("/notifications/templates/preview", templateHandler.PreviewTemplate)
		adminAPI.Post("/notifications/templates/initialize", templateHandler.InitializeDefaults)
		adminAPI.Get("/notifications/templates/{id}", templateHandler.GetTemplate)
		adminAPI.Post("/notifications/templates", templateHandler.CreateTemplate)
		adminAPI.Put("/notifications/templates/{id}", templateHandler.UpdateTemplate)
		adminAPI.Delete("/notifications/templates/{id}", templateHandler.DeleteTemplate)
		adminAPI.Post("/notifications/templates/{id}/clone", templateHandler.CloneTemplate)

		// Notification metrics management under /server/
		adminAPI.Get("/metrics/notifications/summary", metricsHandler.GetSummary)
		adminAPI.Get("/metrics/notifications/channels/{type}", metricsHandler.GetChannelMetrics)
		adminAPI.Get("/metrics/notifications/errors", metricsHandler.GetRecentErrors)
		adminAPI.Get("/metrics/notifications/health", metricsHandler.GetHealthStatus)

		// Tor hidden service management (AI.md PART 32)
		// API per spec: /api/{api_version}/{admin_path}/network/tor/
		torAPI := chi.NewRouter()
		adminAPI.Mount("/network/tor", torAPI)
		{
			torAPI.Get("/", torAdminHandler.GetStatus)
			torAPI.Patch("/", torAdminHandler.UpdateSettings)
			torAPI.Post("/validate", torAdminHandler.ValidateConfig)
			torAPI.Post("/restart", torAdminHandler.RestartAPI)
			torAPI.Post("/regenerate", torAdminHandler.Regenerate)
			torAPI.Get("/vanity", torAdminHandler.GetVanityStatus)
			torAPI.Post("/vanity", torAdminHandler.GenerateVanity)
			torAPI.Delete("/vanity", torAdminHandler.CancelVanity)
			torAPI.Post("/vanity/apply", torAdminHandler.ApplyVanity)
			torAPI.Post("/import", torAdminHandler.ImportKeys)
		}

		// I2P eepsite management (AI.md PART 32.2)
		// API per spec: /api/{api_version}/{admin_path}/network/i2p/
		i2pAPI := chi.NewRouter()
		adminAPI.Mount("/network/i2p", i2pAPI)
		{
			i2pAPI.Get("/", i2pAdminHandler.GetStatus)
			i2pAPI.Patch("/", i2pAdminHandler.UpdateSettings)
			i2pAPI.Post("/validate", i2pAdminHandler.ValidateI2PConfig)
			i2pAPI.Post("/regenerate", i2pAdminHandler.Regenerate)
			i2pAPI.Post("/restart", i2pAdminHandler.Restart)
		}

		// Web settings per spec: /api/{api_version}/{admin_path}/web/
		webAPI := chi.NewRouter()
		adminAPI.Mount("/web", webAPI)
		{
			webAPI.Get("/robots", adminWebHandler.GetRobotsTxt)
			webAPI.Patch("/robots", adminWebHandler.UpdateRobotsTxt)
			webAPI.Patch("/feeds", adminWebHandler.UpdateFeedSettings)
			webAPI.Get("/cors", adminWebHandler.GetCORSSettings)
			webAPI.Patch("/cors", adminWebHandler.UpdateCORSSettings)
			webAPI.Get("/robots/preview", adminWebHandler.GetRobotsTxt)
			webAPI.Get("/security", adminWebHandler.GetSecurityTxt)
			webAPI.Patch("/security", adminWebHandler.UpdateSecurityTxt)
			webAPI.Get("/security/preview", adminWebHandler.GetSecurityTxt)
		}

		// Email templates per spec: /api/{api_version}/{admin_path}/email/templates/
		emailTemplateAPI := chi.NewRouter()
		adminAPI.Mount("/email/templates", emailTemplateAPI)
		{
			emailTemplateAPI.Get("/", emailTemplateHandler.ListTemplates)
			emailTemplateAPI.Get("/{name}", emailTemplateHandler.GetTemplate)
			emailTemplateAPI.Put("/{name}", emailTemplateHandler.UpdateTemplate)
			emailTemplateAPI.Post("/{name}/reset", emailTemplateHandler.ImportTemplate)
			emailTemplateAPI.Post("/{name}/preview", emailTemplateHandler.PreviewTemplate)
			emailTemplateAPI.Post("/{name}/test", emailTemplateHandler.TestTemplate)
		}

		// System logs management (already under /server/logs)
		logsAPI := chi.NewRouter()
		adminAPI.Mount("/logs", logsAPI)
		{
			logsAPI.Get("/", logsHandler.GetLogs)
			logsAPI.Get("/{type}", logsHandler.GetLogs)
			logsAPI.Delete("/{type}", logsHandler.DeleteLogType)
			logsAPI.Get("/{type}/download", logsHandler.DownloadLogs)
			logsAPI.Get("/audit", logsHandler.GetAuditLogs)
			logsAPI.Get("/audit/download", logsHandler.DownloadAuditLogs)
			logsAPI.Post("/audit/search", logsHandler.SearchAuditLogs)
			logsAPI.Get("/audit/stats", logsHandler.GetAuditStats)
			logsAPI.Get("/stats", logsHandler.GetLogStats)
			logsAPI.Get("/archives", logsHandler.ListArchivedLogs)
			logsAPI.Get("/stream", logsHandler.StreamLogs)
			logsAPI.Post("/rotate", logsHandler.RotateLogs)
			logsAPI.Delete("/", logsHandler.ClearLogs)
		}

		// SSL/TLS per spec: /api/{api_version}/{admin_path}/ssl/
		adminAPI.Get("/ssl", sslHandler.GetSSLSettings)
		adminAPI.Patch("/ssl", sslHandler.UpdateSSLSettings)
		sslAPI := chi.NewRouter()
		adminAPI.Mount("/ssl", sslAPI)
		{
			sslAPI.Get("/", sslHandler.GetSSLSettings)
			sslAPI.Patch("/", sslHandler.UpdateSSLSettings)
			sslAPI.Get("/status", sslHandler.GetStatus)
			sslAPI.Post("/renew", sslHandler.RenewCertificate)
			sslAPI.Post("/obtain", sslHandler.ObtainCertificate)
			sslAPI.Post("/auto-renew", sslHandler.StartAutoRenewal)
			sslAPI.Get("/dns-records", sslHandler.GetDNSRecords)
			sslAPI.Get("/dns-credentials", sslHandler.GetDNSCredentials)
			sslAPI.Patch("/dns-credentials", sslHandler.SaveDNSCredentials)
			sslAPI.Post("/verify", sslHandler.VerifyCertificate)
			sslAPI.Post("/revoke", sslHandler.RevokeCertificate)
		}

		registerAdminMetricsAPIRoutes(adminAPI, metricsConfigHandler)

		// Advanced logging formats under /server/
		loggingAPI := chi.NewRouter()
		adminAPI.Mount("/logs/logging", loggingAPI)
		{
			loggingAPI.Get("/formats", loggingHandler.GetFormats)
			loggingAPI.Put("/formats", loggingHandler.UpdateFormats)
			loggingAPI.Get("/fail2ban/config", loggingHandler.GetFail2banConfig)
			loggingAPI.Get("/syslog/config", loggingHandler.GetSyslogConfig)
			loggingAPI.Get("/cef/config", loggingHandler.GetCEFConfig)
			loggingAPI.Get("/export", loggingHandler.ExportLogs)
			loggingAPI.Post("/fail2ban/configure", loggingHandler.ConfigureFail2ban)
			loggingAPI.Post("/syslog/configure", loggingHandler.ConfigureSyslog)
			loggingAPI.Get("/test", loggingHandler.TestFormat)
		}
	}

	// User notification preferences and subscriptions are registered on the
	// /api/v1/users router above (AI.md PART 14: one route tree per behavior).

	// API routes are now consolidated under /api/v1 above

	// /api/autodiscover - Client/Agent auto-configuration endpoint
	// AI.md PART 33/34: Non-versioned endpoint for CLI/agent self-configuration
	// SECURITY: NEVER include admin_path, secrets, or internal IPs
	serveCLIBinary := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := chi.URLParam(r, "filename")
			if !validCLIBinaryName(name, util.ProjectName) {
				http.NotFound(w, r)
				return
			}
			binaryDir := cliBinaryDirectory(cfg.Server.CLI.BinaryDownload.Dir, dirPaths.Data)
			binaryPath, err := middleware.SafeFilePath(binaryDir, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			info, err := os.Lstat(binaryPath)
			if err != nil || !info.Mode().IsRegular() {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
			http.ServeFile(w, r, binaryPath)
		})
		if cfg.Server.CLI.BinaryDownload.RequireAuth {
			middleware.TokenAuthMiddleware(database.GetServerStore(), database.GetUsersStore())(serve).ServeHTTP(w, r)
			return
		}
		serve.ServeHTTP(w, r)
	})
	apiV1.Get("/cli/binaries/{filename}", serveCLIBinary)
	r.Get("/cli/binaries/{filename}", serveCLIBinary)

	r.Get("/api/autodiscover", func(w http.ResponseWriter, r *http.Request) {
		// Build public URL from the proto/host this request actually used, so
		// the advertised cluster node is one the caller can reach (AI.md
		// PART 12). X-Forwarded-Proto is only honored from a trusted proxy.
		publicURL := util.BuildURL(r, "")

		// Get cluster nodes (empty array if single-node)
		clusterNodes := []string{publicURL}

		// Cache for 1 hour per AI.md
		w.Header().Set("Cache-Control", "public, max-age=3600")

		cliVersions := discoverCLIVersions(cliBinaryDirectory(cfg.Server.CLI.BinaryDownload.Dir, dirPaths.Data), util.ProjectName)
		agentVersions := cfg.Server.Update.AgentVersions
		if agentVersions == nil {
			agentVersions = map[string]config.UpdateVersion{}
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":                true,
			"name":              util.ProjectName,
			"primary":           publicURL,
			"cluster":           clusterNodes,
			"api_version":       cfg.GetAPIVersion(),
			"cli_versions":      cliVersions,
			"agent_versions":    agentVersions,
			"cli_min_version":   cfg.Server.Update.CLIMinVersion,
			"agent_min_version": cfg.Server.Update.AgentMinVersion,
			"timeout":           30,
			"retry":             3,
			"retry_delay":       1,
			"config": map[string]interface{}{
				"database": map[string]interface{}{
					"drivers": []string{"file", "sqlite", "libsql", "postgres", "mysql", "mssql", "mongodb"},
					"aliases": map[string]interface{}{
						"sqlite2":    "sqlite",
						"sqlite3":    "sqlite",
						"turso":      "libsql",
						"pgsql":      "postgres",
						"postgresql": "postgres",
						"mariadb":    "mysql",
						"mongo":      "mongodb",
					},
					"ssl_modes": []string{"disable", "require", "verify-full"},
				},
				"cache": map[string]interface{}{
					"types": []string{"none", "memory", "valkey", "redis"},
				},
				"formats": map[string]interface{}{
					"duration": []string{"s", "m", "h", "d"},
					"size":     []string{"KB", "MB", "GB"},
				},
				"logging": map[string]interface{}{
					"levels": []string{"debug", "info", "warn", "error"},
				},
				"smtp": map[string]interface{}{
					"tls_modes": []string{"auto", "starttls", "tls", "none"},
				},
				"features": map[string]interface{}{
					"clustering": false,
					"tor":        torService.Enabled(),
					"webauthn":   true,
					"oauth":      []string{},
				},
			},
		})
	})

	// OpenAPI/Swagger documentation (AI.md PART 14)
	registerSwaggerRoutes(r, cfg.GetAPIPath(), handler.GetOpenAPIJSON(), handler.GetSwaggerUIAuto(cfg.GetAPIPath()))
	r.Get("/.well-known/llms.txt", mcpServer.LLMS)
	r.Get("/llms.txt", mcpServer.LLMS)

	// GraphQL API (AI.md PART 14)
	graphqlResolver := appgraphql.NewResolver(
		dualDB.GetServerStore(),
		dualDB.GetUsersStore(),
		weatherService,
		apiHandler,
		authHandler,
		locationHandler,
		notificationHandler,
		adminHandler,
		torAdminHandler,
		adminSettingsHandler,
		schedulerHandler,
		earthquakeHandler,
		hurricaneHandler,
		severeWeatherHandler,
		moonHandler,
		r,
	)
	graphqlServer := appgraphql.NewServer(graphqlResolver)

	// Root-level endpoint required by AI.md PART 14, plus the API-path alias
	// mounting the same handlers (never a redirect).
	registerGraphQLRoutes(r, cfg.GetAPIPath(),
		appgraphql.GraphQLHandler(graphqlServer),
		appgraphql.PlaygroundHandler(cfg.GetAPIPath()+"/server/graphql"),
		appgraphql.PlaygroundAssetHandler())

	appLogger.Printf("GraphQL API enabled at %s/server/graphql", cfg.GetAPIPath())

	// HTML documentation page at /docs
	r.Get("/docs", apiHandler.GetDocsHTML)

	// WebSocket endpoint for real-time notifications (TEMPLATE.md Part 25)
	// Requires authentication for both users and admins
	r.With(middleware.OptionalAuth(db)).Get("/ws/notifications", notificationAPIHandler.HandleWebSocketConnection)

	// Public /server/ pages (AI.md PART 14: /server/* are public, no auth required)
	r.Get("/uploads/avatars/{filename}", userPublicHandler.ServeUserAvatar)
	r.Get("/server", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/server/about", http.StatusMovedPermanently)
	})
	r.Get("/server/about", handler.ShowAboutPage(db, cfg))
	r.Get("/server/privacy", handler.ShowPrivacyPage(db, cfg))
	r.Get("/server/contact", handler.ShowContactPage(db, cfg))
	r.Get("/server/help", handler.ShowHelpPage(db, cfg))
	r.Get("/server/terms", handler.ShowTermsPage(db, cfg))
	r.Post("/server/contact", handler.HandleContactFormWeb(db, cfg))
	r.Get("/server/dpo", handler.ShowDPOPage(cfg))
	r.Get("/server/security", handler.ShowSecurityPage(cfg))
	r.Get("/server/security/policy", handler.ShowSecurityPolicyPage(cfg))
	r.Get("/server/security/thanks", handler.ShowSecurityThanksPage(cfg))
	// Researcher status page behind the emailed one-shot token (no API mirror, PART 11)
	r.Get("/server/security/report/{tracking_id}", handler.ShowSecurityReportStatus(cfg))
	r.Get("/server/tracking.js", handler.ServeTrackingScript)

	// Preferences (AI.md PART 16): theme + language, works with JS disabled
	r.With(middleware.OptionalAuth(db)).Get("/server/preferences", themePrefsHandler.ShowPreferences)
	r.With(middleware.OptionalAuth(db)).Post("/server/preferences", themePrefsHandler.SavePreferences)
	r.Get("/server/preferences/sync", themePrefsHandler.ExportPreferences)
	r.Get("/server/preferences/sync/import", themePrefsHandler.ImportPreferences)
	r.Post("/server/preferences/sync", themePrefsHandler.ImportPreferences)
	r.Post("/server/consent", themePrefsHandler.SaveConsent)
	r.Post("/server/ccpa", themePrefsHandler.SaveCCPA)
	r.Post("/server/announcements/dismiss", themePrefsHandler.DismissAnnouncement)

	// Examples endpoint
	// AI.md PART 14: content negotiation, never hardcode v1 - use cfg.GetAPIPath()
	r.Get("/examples", handler.ShowExamplesPage(cfg))

	// Web interface routes
	r.Get("/web", webHandler.ServeWebInterface)
	r.Get("/web/{location}", webHandler.ServeWebInterface)

	// Moon interface routes
	r.Get("/moon", webHandler.ServeMoonInterface)
	r.Get("/moon/{location}", webHandler.ServeMoonInterface)

	// Historical weather page
	r.Get("/history", historyHandler.ShowHistory)

	// Earthquake routes (plural per AI.md PART 14)
	r.Get("/earthquakes", earthquakeHandler.HandleEarthquakeRequest)
	r.Get("/earthquakes/detail/{id}", earthquakeHandler.HandleEarthquakeDetail)
	r.Get("/earthquakes/{location}", earthquakeHandler.HandleEarthquakeRequest)

	// Hurricane tracking page - AI.md PART 14 frontend content negotiation
	r.Get("/hurricanes", hurricaneHandler.HandleHurricaneRequest)

	// Severe Weather routes (new comprehensive severe weather page)
	r.Get("/severe-weather", severeWeatherHandler.HandleSevereWeatherRequest)
	r.Get("/severe-weather/{location}", severeWeatherHandler.HandleSevereWeatherRequest)

	// Type-filtered severe weather routes
	r.Get("/severe/{type}", severeWeatherHandler.HandleSevereWeatherByType)
	r.Get("/severe/{type}/{location}", severeWeatherHandler.HandleSevereWeatherByType)

	// AI.md PART 14: Legacy endpoints are technical debt and are deleted.
	// Hurricane data is available through the severe-weather API.

	// Theme toggle (AI.md PART 16 Theme Switching) - POST form, works without JS
	r.Post("/theme", func(w http.ResponseWriter, r *http.Request) {
		if !middleware.PreferencesConsentGiven(r) {
			target := util.SafeRedirectPath(r.FormValue("redirect"))
			if target == "" {
				target = "/"
			}
			separator := "?"
			if strings.Contains(target, "?") {
				separator = "&"
			}
			http.Redirect(w, r, target+separator+"consent_required=1", http.StatusSeeOther)
			return
		}
		server.SetThemeHandler(w, r)
	})

	// Main weather routes
	// Uses IP/cookie lookup
	r.Get("/", weatherHandler.HandleRoot)
	// Explicit location
	r.Get("/weather/{location}", weatherHandler.HandleLocation)
	// Backwards compatibility catch-all
	r.Get("/{location}", weatherHandler.HandleLocation)
	handler.SetContactRouteMatcher(r)
	handler.SetContactLocationValidator(weatherService.HasKnownLocation)
	handler.SetContactEarthquakeValidator(earthquakeService.HasCachedEarthquake)

	// The primary URL is the HTTPS port when the server has one, else the HTTP port
	protocol := "http"
	if securePort > 0 {
		protocol = "https"
	}

	// Create the HTTP and HTTPS servers with graceful shutdown. A listen address that
	// is an IPv6 literal needs brackets around it.
	addrFor := func(portText string) string {
		if strings.Contains(listenAddress, ":") && !strings.HasPrefix(listenAddress, "[") {
			return "[" + listenAddress + "]:" + portText
		}
		return listenAddress + ":" + portText
	}

	// Server configuration per AI.md PART 18 lines 15697-15702
	newServer := func(portText string, handler http.Handler) *http.Server {
		return &http.Server{
			Addr:    addrFor(portText),
			Handler: handler,
			// Per AI.md PART 18: read_timeout: 30s
			ReadTimeout: 30 * time.Second,
			// Per AI.md PART 18: write_timeout: 30s
			WriteTimeout: 30 * time.Second,
			// Per AI.md PART 18: idle_timeout: 120s
			IdleTimeout: 120 * time.Second,
			// Max header size (1MB is reasonable default)
			MaxHeaderBytes: 1 << 20,
		}
	}

	var servers []*http.Server
	// Dual-port mode: the plain port sends clearnet visitors to HTTPS
	var plainHandler http.Handler = r
	if securePort > 0 {
		redirectFQDN := resolvedFQDN
		redirectDomains := util.NormalizeDomainEntries(os.Getenv("DOMAIN"))
		if cfg != nil {
			redirectDomains = append(redirectDomains, cfg.Server.SSL.LetsEncrypt.Domains...)
		}
		plainHandler = redirectToHTTPS(r, securePort, redirectFQDN, redirectDomains)
	}
	if plainPort > 0 {
		servers = append(servers, newServer(strconv.Itoa(plainPort), plainHandler))
	}
	var secureServer *http.Server
	if securePort > 0 {
		secureServer = newServer(strconv.Itoa(securePort), r)
		secureServer.TLSConfig = tlsConfig
		servers = append(servers, secureServer)
	}

	// bindListener returns the socket for a port: a port below 1024 was bound while the
	// process was still root (AI.md PART 8 step 18), any other is bound now
	bindListener := func(listenPort int) net.Listener {
		listener := privilege.TakeListener(listenPort)
		if listener == nil {
			var listenErr error
			listener, listenErr = net.Listen("tcp", addrFor(strconv.Itoa(listenPort)))
			if listenErr != nil {
				// Listener bind/network failure (AI.md PART 8: exit code 3).
				log.Printf("Failed to start server: %v", listenErr)
				hooks.exitProcess(3)
			}
		}
		return listener
	}

	// Bind every socket before serving any of them so a failure exits before the server
	// looks half-started
	var plainListener, secureListener net.Listener
	if plainPort > 0 {
		if hooks.listener != nil {
			plainListener = hooks.listener
		} else {
			plainListener = bindListener(plainPort)
		}
	}
	if securePort > 0 {
		secureListener = bindListener(securePort)
	}
	if (plainListener != nil || secureListener != nil) && database.GetServerStore().Dialect() != "libsql" {
		cluster.StartAutomatedJoin(dirPaths.Config, dirPaths.Log, clusterInstanceID)
	}

	serveAndExit := func(serve func() error) {
		if err := serve(); err != nil && err != http.ErrServerClosed {
			// Listener bind/network failure (AI.md PART 8: exit code 3).
			log.Printf("Failed to start server: %v", err)
			hooks.exitProcess(3)
		}
	}
	if plainListener != nil {
		go serveAndExit(func() error { return servers[0].Serve(plainListener) })
	}
	if secureListener != nil {
		go serveAndExit(func() error { return secureServer.ServeTLS(secureListener, "", "") })
	}
	if hooks.ready != nil {
		close(hooks.ready)
	}
	if os.Getenv("WTHR_UPDATE_ATTEMPT") == Version {
		go func() {
			deadline := time.NewTimer(60 * time.Second)
			defer deadline.Stop()
			ticker := time.NewTicker(250 * time.Millisecond)
			defer ticker.Stop()
			for {
				req := httptest.NewRequest(http.MethodGet, "/server/healthz?format=json", nil)
				req.Header.Set("Accept", "application/json")
				res := httptest.NewRecorder()
				r.ServeHTTP(res, req)
				if res.Code == http.StatusOK {
					if err := updater.MarkReady(dirPaths.Data, Version); err != nil {
						appLogger.Error("Failed to mark staged update ready: %v", err)
					}
					return
				}
				select {
				case <-deadline.C:
					return
				case <-ticker.C:
				}
			}
		}()
	}

	// Tor and I2P forward to a plain-HTTP backend. With HTTPS-only clearnet there is no
	// plain port, and an overlay address never gets HTTPS, so a loopback-only plain
	// listener on a free port serves the overlays (AI.md PART 12 and PART 32).
	overlayPort := plainPort
	if overlayPort == 0 {
		overlayListener, overlayErr := net.Listen("tcp", "127.0.0.1:0")
		if overlayErr != nil {
			log.Printf("Failed to start the overlay backend: %v", overlayErr)
			hooks.exitProcess(3)
		}
		overlayPort = overlayListener.Addr().(*net.TCPAddr).Port
		overlayServer := newServer(strconv.Itoa(overlayPort), r)
		servers = append(servers, overlayServer)
		go serveAndExit(func() error { return overlayServer.Serve(overlayListener) })
	}

	// AI.md PART 15: with no certificate from certbot or the app, ask Let's Encrypt for one
	// now that the listeners can answer the challenge
	if runtimeTLS := activeTLSRuntime.Load(); runtimeTLS != nil {
		go func() {
			if err := runtimeTLS.Provision(); err != nil {
				log.Printf("WARNING: %v", err)
			}
		}()
	}

	// Start the Tor hidden service after the HTTP server starts. Bootstrap takes minutes, so it
	// runs in the background: the overlay networks are best-effort and never hold up startup,
	// signal handling or the health endpoint (AI.md PART 32).
	go func() {
		if err := torService.StartTorService(overlayPort); errors.Is(err, service.ErrTorBinaryMissing) {
			log.Printf("INFO: tor binary not found, hidden service skipped")
		} else if err != nil {
			log.Printf("Failed to start Tor hidden service: %v", err)
		}
	}()

	// AI.md PART 32.2 startup step 17b: start the opt-in I2P eepsite after the HTTP listener is
	// up so the tunnel forwards to the real backend port. A missing provider is a warning, never
	// fatal, and the bootstrap runs in the background like Tor's.
	if i2pManager != nil {
		i2pManager.SetBackendPort(overlayPort)
		go func() {
			if err := i2pManager.StartI2PManager(); err != nil {
				log.Printf("Failed to start I2P eepsite: %v", err)
			}
		}()
	}

	// Start config file watcher for live reload
	if configWatcher != nil {
		if err := configWatcher.StartConfigWatcher(); err != nil {
			log.Printf("Failed to start config watcher: %v", err)
		}
	}

	// AI.md PART 11: build the server-specific lines and pass them through the shared banner renderer.
	torOnionAddr := ""
	if torService != nil && torService.IsRunning() {
		torOnionAddr = torService.GetOnionAddress()
	}

	// AI.md PART 32.2: the banner shows the eepsite only when I2P is enabled,
	// running, and an address has actually been published
	i2pEepsiteAddr := ""
	if i2pManager != nil && i2pManager.IsRunning() {
		i2pEepsiteAddr = i2pManager.EepsiteAddress()
	}

	// The setup wizard lives at {adminBasePath}/setup, so the banner needs the configured admin path
	adminBasePath := "/server/administration"
	if cfg != nil {
		adminBasePath = "/server/" + cfg.GetAdminPath()
	}

	serverURLs := make([]string, 0, 2)
	bannerPath := util.OriginRelativePath(cfg, "/")
	if address, ok := util.BuildStartupURL(bannerPath); ok {
		serverURLs = append(serverURLs, address)
	}
	if plainPort > 0 && securePort > 0 {
		secondaryProtocol := "https"
		if protocol == "https" {
			secondaryProtocol = "http"
		}
		if address, ok := util.BuildStartupURLForScheme(bannerPath, secondaryProtocol); ok {
			serverURLs = append(serverURLs, address)
		}
	}
	appName := filepath.Base(os.Args[0])
	if cfg != nil && strings.TrimSpace(cfg.Server.Branding.Title) != "" {
		appName = strings.TrimSpace(cfg.Server.Branding.Title)
	}
	setupURL := ""
	if isFirstRun && len(serverURLs) > 0 {
		setupURL = strings.TrimSuffix(serverURLs[0], "/") + adminBasePath + "/setup"
	}
	serverbanner.PrintServerStartupBanner(serverbanner.ServerBannerInfo{
		AppName:         appName,
		Version:         Version,
		AppMode:         mode.GetAppModeString(),
		StartupDatetime: time.Now().Format("January 02, 2006 at 15:04:05 MST"),
		URLs:            serverURLs,
		OnionURL:        overlayURL("http", torOnionAddr),
		I2PURL:          overlayURL("http", i2pEepsiteAddr),
		AdminToken:      generatedOperatorToken,
		SetupURL:        setupURL,
		Lang:            cfg.Server.Lang,
	})
	appLogger.Printf("Listening on %s:%s%s", displayAddr, port, networkMode)
	appLogger.Printf("Mode: %s", mode.ModeString())
	if torOnionAddr != "" {
		appLogger.Printf("Tor: %s", torOnionAddr)
	}
	if i2pEepsiteAddr != "" {
		appLogger.Printf("I2P: %s", i2pEepsiteAddr)
	}
	if isFirstRun && setupToken != "" && term.IsTerminal(int(os.Stdout.Fd())) {
		util.WriteConsole([]byte(fmt.Sprintf("Setup token (shown once): %s\n", setupToken)))
	}

	// Setup signal handling
	sigChan := make(chan os.Signal, 1)
	if hooks.installSignals {
		appsignal.Notify(sigChan)
		defer appsignal.Stop(sigChan)
	}

	// AI.md PART 8 shutdown flow: (a) stop accepting and report not-ready,
	// (b) close long-lived connections cleanly, (c) drain in-flight requests,
	// (d) stop background services and let the deferred database close and
	// PID file removal run.
	shutdownGracefully := func() {
		lifecycle.BeginShutdown()
		wsHub.StopWebSocketHub()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, server := range servers {
			if err := server.Shutdown(ctx); err != nil {
				log.Printf("Server forced to shutdown: %v", err)
			}
		}

		taskScheduler.StopScheduler()
		if databaseReplication != nil {
			databaseReplication.Stop()
		}
		if err := database.StopHotCounterFlusher(context.Background()); err != nil {
			log.Printf("Hot-counter shutdown flush error: %v", err)
		}

		if systemCollector != nil {
			systemCollector.StopSystemCollector()
		}

		if err := torService.StopTorService(); err != nil {
			log.Printf("Tor shutdown error: %v", err)
		}

		if i2pManager != nil {
			if err := i2pManager.Close(); err != nil {
				log.Printf("I2P shutdown error: %v", err)
			}
		}

		if configWatcher != nil {
			if err := configWatcher.StopConfigWatcher(); err != nil {
				log.Printf("Config watcher shutdown error: %v", err)
			}
		}

		if err := cacheManager.Close(); err != nil {
			log.Printf("Cache shutdown error: %v", err)
		}

		log.Println("Server exited gracefully")
	}
	dumpStatus := func() {
		databaseStatus, _, err := db.HealthCheck()
		if err != nil {
			databaseStatus = "unavailable"
		}
		log.Printf("INFO: Status dump: uptime=%s database=%s first_run=%t", time.Since(startTime).Round(time.Second), databaseStatus, isFirstRun)
	}

	// Handle signals
	for {
		select {
		case <-hooks.ctx.Done():
			shutdownGracefully()
			return
		case <-hooks.serviceStop:
			log.Println("INFO: Windows service stop requested, shutting down gracefully...")
			shutdownGracefully()
			return
		case <-restartRequested:
			log.Println("INFO: Restart requested by an admin, shutting down gracefully...")
			restartPending.Store(true)
			shutdownGracefully()
			return
		case sig := <-sigChan:
			if appsignal.IsShutdownSignal(sig) {
				log.Println("INFO: Received shutdown signal, shutting down gracefully...")
				shutdownGracefully()
				return
			}
			if appsignal.HandlePlatformSignal(sig, appLogger, dumpStatus) {
				log.Println("INFO: Platform signal requested shutdown, shutting down gracefully...")
				shutdownGracefully()
				return
			}
		}
	}
}

// showServerStatus displays comprehensive server status information
// Per AI.md PART 8: Returns true if healthy, false if unhealthy
func showServerStatus(db *database.Store, dbPath string, isFirstRun bool) bool {
	currentConfig := config.GetGlobalConfig()
	if currentConfig == nil {
		currentConfig, _ = config.CurrentConfig()
	}
	port := os.Getenv("PORT")
	if port == "" && currentConfig != nil && currentConfig.Server.Port != nil {
		port = strings.TrimSpace(fmt.Sprint(currentConfig.Server.Port))
		if parsedPort, err := strconv.Atoi(port); err != nil || parsedPort < 1 || parsedPort > 65535 {
			port = ""
		}
	}
	if port == "" {
		port = "3000"
	}

	envMode := os.Getenv("MODE")
	if envMode == "" && currentConfig != nil {
		envMode = strings.TrimSpace(currentConfig.Server.Mode)
	}
	if envMode == "" {
		envMode = "production"
	}

	address := os.Getenv("LISTEN")
	if address == "" && currentConfig != nil {
		address = strings.TrimSpace(currentConfig.Server.Address)
	}
	addressMode := ""
	if address == "" {
		address = "[::]"
	}
	address = strings.Trim(address, "[]")
	if address == "::" || address == "0.0.0.0" {
		addressMode = " (all interfaces)"
	}

	// Perform health checks (AI.md PART 8: --status must check health)
	isHealthy := true
	healthStatus := "OK: Healthy"

	// Check database connection
	dbStatus, _, dbErr := db.HealthCheck()
	if dbErr != nil || dbStatus != "connected" {
		isHealthy = false
		healthStatus = display.Emoji("🔴", "[FAIL]") + " Unhealthy (Database Error)"
	}

	// Get database statistics
	var userCount, locationCount, tokenCount int
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM users").Scan(&userCount); err != nil {
		log.Printf("WARNING: showServerStatus: failed to count users: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM user_saved_locations").Scan(&locationCount); err != nil {
		log.Printf("WARNING: showServerStatus: failed to count saved locations: %v", err)
	}
	// tokens.expires_at may hold the canonical UTC layout or a legacy local-zone value, and
	// SQLite's datetime() returns NULL for the latter, so an SQL comparison would silently count
	// zero. The candidate rows are read instead and compared in Go via dbtime.
	tokenRows, tokenErr := database.QueryContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT expires_at FROM tokens WHERE expires_at IS NOT NULL")
	if tokenErr != nil {
		log.Printf("WARNING: showServerStatus: failed to count active tokens: %v", tokenErr)
	} else {
		tokenCutoff := time.Now().UTC()
		for tokenRows.Next() {
			var storedExpiry interface{}
			if scanErr := tokenRows.Scan(&storedExpiry); scanErr != nil {
				log.Printf("WARNING: showServerStatus: failed to read token expiry: %v", scanErr)
				break
			}
			if dbtime.IsAfter(storedExpiry, tokenCutoff) {
				tokenCount++
			}
		}
		if rowsErr := tokenRows.Err(); rowsErr != nil {
			log.Printf("WARNING: showServerStatus: failed to count active tokens: %v", rowsErr)
		}
		if err := tokenRows.Close(); err != nil {
			log.Printf("WARNING: showServerStatus: failed to close token rows: %v", err)
		}
	}

	// Display status
	fmt.Println("\n╔══════════════════════════════════════════════════════╗")
	fmt.Printf("║          %s Weather - Status              ║\n", display.Emoji("🌤️", "*"))
	fmt.Println("╚══════════════════════════════════════════════════════╝")

	fmt.Printf("\n%s Health Status: %s\n", display.Emoji("🏥", "*"), healthStatus)

	fmt.Printf("\n%s Server Configuration:\n", display.Emoji("📊", "*"))
	fmt.Printf("   Version:        %s\n", Version)
	fmt.Printf("   Build Date:     %s\n", BuildDate)
	fmt.Printf("   Git Commit:     %s\n", CommitID)
	fmt.Printf("   Listen Address: %s:%s%s\n", address, port, addressMode)
	fmt.Printf("   Environment:    %s\n", envMode)

	fmt.Printf("\n%s Database:\n", display.Emoji("💾", "*"))
	fmt.Printf("   Path:           %s\n", dbPath)
	fmt.Printf("   Status:         %s\n", dbStatus)
	fmt.Printf("   Users:          %d\n", userCount)
	fmt.Printf("   Locations:      %d\n", locationCount)
	fmt.Printf("   Active Tokens:  %d\n", tokenCount)
	fmt.Printf("   First Run:      %v\n", isFirstRun)

	fmt.Printf("\n%s Security:\n", display.Emoji("🔐", "*"))
	fmt.Printf("   Session Secret: %s Configured\n", display.Emoji("✅", "[OK]"))

	fmt.Printf("\n%s Endpoints:\n", display.Emoji("🌐", "*"))
	fmt.Printf("   Web Interface:  http://%s:%s/\n", address, port)
	fmt.Printf("   API Docs:       http://%s:%s/docs\n", address, port)
	fmt.Printf("   Health Check:   http://%s:%s/server/healthz\n", address, port)
	fmt.Printf("   Admin Panel:    http://%s:%s/admin\n", address, port)

	// AI.md PART 32.2: the eepsite line sits beside the Tor line in --status
	i2pStatusCfg := config.DefaultI2PConfig()
	if statusCfg, statusErr := config.CurrentConfig(); statusErr == nil && statusCfg != nil {
		i2pStatusCfg = statusCfg.Server.I2P
	}
	i2pStatusText, i2pStatusAddress := service.I2PCLIStatus(&i2pStatusCfg)
	fmt.Printf("\n%s I2P Eepsite: %s\n", display.Emoji("🔗", "*"), i2pStatusText)
	if i2pStatusAddress != "" {
		fmt.Printf("   Address:        %s\n", i2pStatusAddress)
	}

	fmt.Printf("\n%s Features:\n", display.Emoji("📡", "*"))
	fmt.Printf("   %s Weather forecasts (Open-Meteo)\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Moon phases\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Earthquakes (USGS)\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Hurricanes (NOAA)\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Authentication & Sessions\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Saved Locations\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Weather Alerts\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s API Tokens\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s PWA Support\n", display.Emoji("✅", "[OK]"))
	fmt.Printf("   %s Rate Limiting\n", display.Emoji("✅", "[OK]"))

	fmt.Printf("\n%s CLI Commands:\n", display.Emoji("💡", "*"))
	fmt.Println("   --status        Show this status information")
	fmt.Println("   --version       Show version information")
	fmt.Println("   --healthcheck   Run health check (for Docker)")
	fmt.Println("   --port PORT     Override PORT environment variable")
	fmt.Println("   --data DIR      Data directory (will store server.db)")
	fmt.Println("   --config DIR    Configuration directory")
	fmt.Println("   --address ADDR  Override server listen address")

	fmt.Printf("\n%s Network Configuration:\n", display.Emoji("🌐", "*"))
	fmt.Println("   Default:        :: (all interfaces, IPv4 + IPv6)")
	fmt.Println("   Custom:         Set LISTEN or server.address in the configuration")

	fmt.Println("\n" + strings.Repeat("─", 56))
	fmt.Println()

	// Return health status per AI.md PART 8
	return isHealthy
}

// verifyAndConsumeEmailVerification delegates to the atomic purpose-aware
// verifier used by both browser and API confirmation routes.
func verifyAndConsumeEmailVerification(db *database.Store, token string, now time.Time) (int64, bool, error) {
	return handler.VerifyAndConsumeUserEmailVerification(db, token, now)
}

// defaultAdminPreferencesJSON encodes the preference defaults a new admin
// starts with. admin_preferences (src/database/server_schema.go) stores
// preferences as a single JSON blob column (admin_id, preferences, updated_at)
// — not individual theme/language/... columns.
func defaultAdminPreferencesJSON(adminID int64) (string, error) {
	b, err := json.Marshal(model.AdminPreferences{
		AdminID:              adminID,
		Theme:                "auto",
		Language:             "en",
		Timezone:             "UTC",
		NotificationsEnabled: true,
		EmailNotifications:   true,
	})

	return string(b), err
}

// loadAdminPreferencesRow returns the stored preferences for adminID, creating
// the default row on first access.
func loadAdminPreferencesRow(db *database.Store, adminID int64) (*model.AdminPreferences, error) {
	defaultJSON, err := defaultAdminPreferencesJSON(adminID)
	if err != nil {
		return nil, fmt.Errorf("failed to encode default admin preferences: %w", err)
	}

	// updated_at is a projected value in this INSERT ... SELECT, so replacing the
	// CURRENT_TIMESTAMP literal with a bound parameter adds a third placeholder to
	// the projection, ahead of the existing NOT EXISTS bind.
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO admin_preferences (admin_id, preferences, updated_at)
		SELECT ?, ?, ?
		WHERE NOT EXISTS (
			SELECT 1 FROM admin_preferences WHERE admin_id = ?
		)
	`, adminID, defaultJSON, dbtime.FormatSQLTimestamp(time.Now()), adminID); err != nil {
		return nil, fmt.Errorf("failed to ensure admin preferences: %w", err)
	}

	var prefsJSON string
	// updated_at is scanned as a raw driver value and parsed through dbtime: a row
	// written before this column was bound as canonical UTC text holds a
	// local-zone time.Time.String() value that the driver cannot convert into a
	// time.Time, which used to fail the whole preferences load.
	var storedUpdatedAt interface{}
	err = database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `
		SELECT preferences, updated_at
		FROM admin_preferences
		WHERE admin_id = ?
	`, adminID).Scan(&prefsJSON, &storedUpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin preferences: %w", err)
	}

	prefs := &model.AdminPreferences{}
	if err := json.Unmarshal([]byte(prefsJSON), prefs); err != nil {
		return nil, fmt.Errorf("failed to decode admin preferences: %w", err)
	}
	prefs.AdminID = adminID
	if parsed, ok := dbtime.ParseStoredTimestamp(storedUpdatedAt); ok {
		prefs.UpdatedAt = parsed
	}

	return prefs, nil
}

// mcpHelpSource adapts the MCP server to the help page handler.
type mcpHelpSource struct{ server *mcp.Server }

// Enabled reports whether MCP is switched on.
func (m mcpHelpSource) Enabled() bool { return m.server != nil && m.server.Enabled() }

// PublicToolList lists the tools an anonymous caller may use.
func (m mcpHelpSource) PublicToolList() []handler.MCPToolInfo {
	tools := m.server.PublicTools()
	out := make([]handler.MCPToolInfo, 0, len(tools))
	for _, t := range tools {
		out = append(out, handler.MCPToolInfo{Name: t.Name, Description: t.Description})
	}
	return out
}

// pidFileEnabled reports whether server.pidfile asks for a PID file; the
// default is true, and an invalid configured value warns and keeps that default.
func pidFileEnabled(value interface{}) bool {
	if strings.TrimSpace(os.Getenv("PID_FILE")) != "" {
		return true
	}
	if value == nil {
		return true
	}
	if enabled, ok := value.(bool); ok {
		return enabled
	}
	return config.ParseBoolOrDefault("server.pidfile", fmt.Sprint(value), true)
}

// serveLocale serves /locales/{lang}.json from the embedded locale files so the
// WebUI fetches the same translations the server uses (AI.md PART 31).
func serveLocale(w http.ResponseWriter, r *http.Request) {
	lang := chi.URLParam(r, "lang")
	if lang == "" || strings.ContainsAny(lang, "/\\.") || !i18n.IsRegisteredCode(lang) {
		http.NotFound(w, r)
		return
	}
	data, err := i18n.EmbeddedLocaleJSON(lang)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", buildstamp.ETag())
	if r.Header.Get("If-None-Match") == buildstamp.ETag() {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	_, _ = w.Write(data)
}
