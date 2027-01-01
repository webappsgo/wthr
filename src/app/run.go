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
	"html/template"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/pprof"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gofrs/flock"
	"github.com/go-chi/chi/v5"
	chimiddleware "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/webappsgo/wthr/src/backup"
	"github.com/webappsgo/wthr/src/cli"
	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/display"
	humanformat "github.com/webappsgo/wthr/src/common/format"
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
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	appsignal "github.com/webappsgo/wthr/src/signal"
	"github.com/webappsgo/wthr/src/ssl"
	"github.com/webappsgo/wthr/src/updater"
	"github.com/webappsgo/wthr/src/util"

	"golang.org/x/term"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

func buildUserInviteURL(req *http.Request, token string) string {
	return util.BuildURL(req, "/server/auth/invite/user/"+token)
}

func userInviteExpirationOption() string {
	switch config.GetUserInviteExpiration() {
	case time.Hour:
		return "1h"
	case 6 * time.Hour:
		return "6h"
	case 24 * time.Hour:
		return "24h"
	case 48 * time.Hour:
		return "48h"
	default:
		return "7d"
	}
}

const adminUserInviteViewCookie = "admin_user_invite_view"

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

type auditEventLogger interface {
	Audit(userID, action, resource, oldValue, newValue, ip, userAgent string, success bool, errorMsg string) error
}

func writeAuditEvent(logger auditEventLogger, userID, action, resource, oldValue, newValue, ip, userAgent string, success bool, errorMsg string) {
	if err := logger.Audit(userID, action, resource, oldValue, newValue, ip, userAgent, success, errorMsg); err != nil {
		log.Printf("WARN: failed to write audit event %q: %v", action, err)
	}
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

func sendMaintenanceContactEmail(smtp infrastructureAlertMailer, recipient, templateName string, values map[string]any) error {
	if smtp == nil || !smtp.IsEnabled() || strings.TrimSpace(recipient) == "" {
		return nil
	}
	subject, body, err := service.RenderEmailTemplate(templateName, "en", values)
	if err != nil {
		return err
	}
	return smtp.SendEmail(strings.TrimSpace(recipient), subject, body)
}

func publishSSLRenewalFailed(smtp infrastructureAlertMailer, usersStore *database.Store, notifications *service.NotificationService, fqdn, errorClass string, expiresAt, nextRetry time.Time) error {
	admins, err := (&model.AdminModel{Store: usersStore}).GetAll()
	if err != nil {
		return fmt.Errorf("load Server Admins for SSL renewal event: %w", err)
	}
	cfg := config.GetGlobalConfig()
	appName := "Weather"
	if cfg != nil && strings.TrimSpace(cfg.Server.Branding.Title) != "" {
		appName = strings.TrimSpace(cfg.Server.Branding.Title)
	}
	appURL, _ := util.BuildStartupURL("")
	expiresIn := int(time.Until(expiresAt).Hours() / 24)
	for _, admin := range admins {
		if !admin.IsActive {
			continue
		}
		languagePrefs := getAdminEmailPreferences(usersStore, admin.ID)
		lang := languagePrefs.Language
		if strings.TrimSpace(lang) == "" {
			lang = "en"
		}
		eventPrefs := model.DefaultNotificationEventPreferences(true)
		if notifications != nil {
			if saved, prefsErr := notifications.GetAdminEventPreferences(int(admin.ID)); prefsErr == nil && saved != nil {
				eventPrefs = saved
			} else if prefsErr != nil {
				log.Printf("WARNING: could not read admin event preferences for SSL renewal event")
			}
		}
		message := fmt.Sprintf("%s renewal failed for %s; current certificate expires in %d days (%s)", errorClass, fqdn, expiresIn, expiresAt.UTC().Format(time.RFC3339))
		if notifications != nil && eventPrefs.WebUI["ssl_renewal_failed"] {
			title := "SSL renewal failed"
			if translations := i18n.GetGlobalI18n(); translations != nil {
				if translated := translations.T(lang, "admin.notifications.event_cert_renewal"); translated != "admin.notifications.event_cert_renewal" {
					title = translated
				}
			}
			if _, notifyErr := notifications.SendAdminNotification(int(admin.ID), model.NotificationTypeError, model.NotificationDisplayCenter, title, message, nil); notifyErr != nil {
				log.Printf("WARNING: could not deliver SSL renewal event to an admin")
			}
		}
		if smtp == nil || !smtp.IsEnabled() || cfg == nil || !cfg.Server.Notifications.SSLRenewalFailed || !eventPrefs.Email["ssl_renewal_failed"] || !languagePrefs.EmailNotifications || strings.TrimSpace(admin.Email) == "" {
			continue
		}
		values := map[string]any{
			"app_name": appName, "app_url": appURL, "fqdn": fqdn, "error": errorClass,
			"expires_in": expiresIn, "expiry_date": expiresAt.UTC().Format(time.RFC1123),
			"next_retry": nextRetry.UTC().Format(time.RFC1123),
		}
		subject, body, renderErr := service.RenderEmailTemplate("ssl_renewal_failed", lang, values)
		if renderErr != nil {
			log.Printf("WARNING: could not render SSL renewal failure email")
			continue
		}
		if sendErr := smtp.SendEmail(admin.Email, subject, body); sendErr != nil {
			log.Printf("WARNING: could not send SSL renewal failure email")
		}
	}
	return nil
}

func relayUpdateEvents(dataDir string, appLogger interface {
	Audit(string, string, string, string, string, string, string, bool, string) error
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
		if err := appLogger.Audit("system", event.Type, "update", event.PreviousVersion, event.AttemptedVersion, "", "", true, event.Reason); err != nil {
			return fmt.Errorf("audit update event %s: %w", event.Type, err)
		}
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
				if err := appLogger.Audit("system", "update.notification_failed", "update", "", event.AttemptedVersion, "", "", false, "admin notification delivery failed"); err != nil {
					return fmt.Errorf("audit update notification failure: %w", err)
				}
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
	for _, secret := range []string{cfg.URL, cfg.Password, cfg.User} {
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

func warmSecurityDatasetCache(cacheManager *service.CacheManager, blocklists *service.BlocklistManager, geoip *service.GeoIPService) {
	if cacheManager == nil || !cacheManager.IsEnabled() {
		return
	}
	if blocklists != nil {
		value, err := json.Marshal(blocklists.CacheSummary())
		if err != nil {
			log.Printf("WARN: could not encode blocklist cache summary")
		} else if err := cacheManager.SetCachedValue("security:blocklist", string(value), time.Hour); err != nil {
			log.Printf("WARN: could not warm blocklist cache summary")
		}
	}
	if geoip != nil {
		databases, err := geoip.CacheInfo()
		if err != nil {
			log.Printf("WARN: could not read complete GeoIP cache metadata")
		}
		value, marshalErr := json.Marshal(struct {
			Databases []service.GeoIPCacheDatabaseInfo `json:"databases"`
		}{Databases: databases})
		if marshalErr != nil {
			log.Printf("WARN: could not encode GeoIP cache metadata")
		} else if err := cacheManager.SetCachedValue("geoip:info", string(value), 7*24*time.Hour); err != nil {
			log.Printf("WARN: could not warm GeoIP cache metadata")
		}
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
// AI.md requirements requires every human-readable server output string to be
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

// registerHealthRoutes mounts the canonical health routes per AI.md requirements
// /server/healthz is the canonical content-negotiated route; its API counterpart
// includes the explicit .txt form and /api/healthz unversioned alias.
// The root /healthz alias is mounted only when server.healthz.root.enabled is true.
// Aliases are always direct handler mappings, never redirects
func sharedPasskeyPageHandler(cfg *config.AppConfig) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/passkey.tmpl", map[string]interface{}{
			"title":      "Passkey Authentication",
			"csrf_token": reqctx.GetString(r.Context(), "csrf_token"),
		})
	}
}

func registerHealthRoutes(registry *serverroute.Registry, pages *serverroute.PageRegistry, frontend, api http.HandlerFunc) {
	// AI.md requirements: health traffic has its own budget, separate from the
	// read bucket, so health checks never consume the API read allowance.
	withHealthLimit := middleware.HealthRateLimitMiddleware()
	limited := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { withHealthLimit(handler).ServeHTTP(w, r) }
	}
	frontend = limited(frontend)
	api = limited(api)
	pageRoutes := []serverroute.Route{
		serverroute.MustBind("health.page", frontend),
		serverroute.MustBind("health.page.root-alias", frontend),
	}
	for _, route := range pageRoutes {
		if err := registry.Add(route); err != nil {
			panic(err)
		}
		if err := pages.Add(route, serverroute.PageMetadata{}); err != nil {
			panic(err)
		}
	}
	apiRoutes := []serverroute.Route{
		serverroute.MustBind("health.api", api),
		serverroute.MustBind("health.api.text", api),
		serverroute.MustBind("health.api.alias", api),
	}
	for _, route := range apiRoutes {
		if err := registry.Add(route); err != nil {
			panic(err)
		}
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

// registerMetricsRoutes mounts the canonical metrics routes per AI.md requirements
// /server/metrics is the canonical route and defaults to the prometheus service,
// /server/metrics/{service} selects prometheus, grafana, or loki, the API paths
// mount the SAME handler, and the root /metrics alias is mounted only when
// server.metrics.root.enabled is true
// Aliases are always direct handler mappings, never redirects
func registerMetricsRoutes(registry *serverroute.Registry, serve http.HandlerFunc, serviceHandlers ...http.HandlerFunc) {
	routes := []serverroute.Route{
		serverroute.MustBind("metrics.server", serve),
		serverroute.MustBind("metrics.server.prometheus", serve),
		serverroute.MustBind("metrics.server.service", serve),
		serverroute.MustBind("metrics.api", serve),
		serverroute.MustBind("metrics.api.service", serve),
		serverroute.MustBind("metrics.api.alias", serve),
		serverroute.MustBind("metrics.api.alias.service", serve),
		serverroute.MustBind("metrics.root.alias", serve),
		serverroute.MustBind("metrics.root.alias.service", serve),
	}
	for _, route := range routes {
		if err := registry.Add(route); err != nil {
			panic(err)
		}
	}
	if len(serviceHandlers) >= 2 {
		for _, route := range []serverroute.Route{
			serverroute.MustBind("metrics.server.grafana", serviceHandlers[0]),
			serverroute.MustBind("metrics.server.loki", serviceHandlers[1]),
		} {
			if err := registry.Add(route); err != nil {
				panic(err)
			}
		}
	}
}

// registerAdminMetricsAPIRoutes mounts the metrics settings contract.
func registerAdminMetricsAPIRoutes(registry *serverroute.Registry, metrics *handler.AdminMetricsHandler) {
	for _, route := range []serverroute.Route{
		serverroute.MustBind("metrics.admin.settings", metrics.GetMetricsSettings),
		serverroute.MustBind("metrics.admin.update", metrics.UpdateMetricsSettings),
		serverroute.MustBind("metrics.admin.stats", metrics.GetMetricsStats),
		serverroute.MustBind("metrics.admin.list", metrics.ListRegisteredMetrics),
		serverroute.MustBind("metrics.admin.export", metrics.ExportMetrics),
	} {
		mustAddRoute(registry, route)
	}
}

func registerAdminNotificationMetricsAPIRoutes(registry *serverroute.Registry, metrics *handler.NotificationMetricsHandler) {
	for _, route := range []serverroute.Route{
		serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.metrics.notifications.channels.type", metrics.GetChannelMetrics),
		serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.metrics.notifications.errors", metrics.GetRecentErrors),
		serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.metrics.notifications.health", metrics.GetHealthStatus),
		serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.metrics.notifications.summary", metrics.GetSummary),
	} {
		mustAddRoute(registry, route)
	}
}

func adminWebSettingsAPIHandler(cfg *config.AppConfig, webHandler *handler.AdminWebHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
		handler.RespondData(w, r, serverroute.AdminWebSettingsResponse{
			RobotsTxt:        settingsModel.GetBool("web.robots_enabled", true),
			SecurityTxt:      settingsModel.GetBool("web.security_enabled", true),
			Healthz:          serverroute.AdminWebHealthzSettings{Root: serverroute.AdminWebHealthzRootSettings{Enabled: cfg.IsHealthzRootAliasEnabled()}},
			WellKnownEntries: webHandler.WellKnownEntries(),
		})
	}
}

// registerGraphQLRoutes mounts the GraphQL surfaces of AI.md requirements: the GraphiQL UI at
// /server/docs/graphql, and the query endpoint at /api/{api_version}/server/graphql with its
// /api/graphql alias. The alias mounts the SAME handler - an alias is never a redirect.
func registerGraphQLRoutes(registry *serverroute.Registry, pages *serverroute.PageRegistry, apiPath string, query, playground, assets http.HandlerFunc) {
	graphqlPage := interactiveDocsPage("page/docs_graphql.tmpl", "api.docs_graphql_title", "api.docs_graphql_desc", "/server/docs/graphql/ui", apiPath+"/server/graphql")
	registerRenderedPage(registry, pages, serverroute.MustBind("graphql.page", graphqlPage))
	registerRenderedPage(registry, pages, serverroute.MustBind("graphql.page.ui", playground))
	// Locally embedded playground assets (React/GraphiQL/theme/init script) -
	// never loaded from a CDN, see src/graphql/playground.go.
	mustAddRoute(registry, serverroute.MustBind("graphql.page.assets", assets))
	for _, route := range []serverroute.Route{
		serverroute.MustBind("graphql.api.post", query),
		serverroute.MustBind("graphql.api.get", query),
		serverroute.MustBind("graphql.api.alias.post", query),
		serverroute.MustBind("graphql.api.alias.get", query),
	} {
		mustAddRoute(registry, route)
	}
}

// registerSwaggerRoutes mounts the OpenAPI surfaces of AI.md requirements: the Swagger UI at
// /server/docs/swagger, and the JSON spec at /api/{api_version}/server/swagger with its
// /api/swagger alias served by the same handler.
func registerSwaggerRoutes(registry *serverroute.Registry, pages *serverroute.PageRegistry, apiPath string, spec, ui http.HandlerFunc) {
	swaggerPage := interactiveDocsPage("page/docs_swagger.tmpl", "api.docs_swagger_title", "api.docs_swagger_desc", "/server/docs/swagger/index.html", apiPath+"/server/swagger")
	registerRenderedPage(registry, pages, serverroute.MustBind("swagger.page", swaggerPage))
	mustAddRoute(registry, serverroute.MustBind("swagger.page.assets", ui))
	for _, route := range []serverroute.Route{
		serverroute.MustBind("swagger.api", spec),
		serverroute.MustBind("swagger.api.alias", spec),
	} {
		mustAddRoute(registry, route)
	}
}

func wrapRouteHandler(handler http.HandlerFunc, middlewares ...func(http.Handler) http.Handler) http.HandlerFunc {
	var wrapped http.Handler = handler
	for index := len(middlewares) - 1; index >= 0; index-- {
		wrapped = middlewares[index](wrapped)
	}
	return func(w http.ResponseWriter, request *http.Request) { wrapped.ServeHTTP(w, request) }
}

func mustAddRoute(registry *serverroute.Registry, route serverroute.Route) {
	if err := registry.Add(route); err != nil {
		panic(err)
	}
}

func registerRenderedPage(registry *serverroute.Registry, pages *serverroute.PageRegistry, route serverroute.Route) {
	canonicalMetadata, ok := serverroute.PageMetadataFor(route.Method, route.Path)
	if !ok {
		panic("rendered page is absent from the canonical page catalog: " + route.Method + " " + route.Path)
	}
	mustAddRoute(registry, route)
	if err := pages.Add(route, canonicalMetadata); err != nil {
		panic(err)
	}
}

// registerAPIRoot exposes the endpoint catalog at the versioned API root.
func registerAPIRoot(registry *serverroute.Registry, cfg *config.AppConfig, version, binaryDir string) {
	handler := autodiscoverHandler(cfg, version, binaryDir)
	mustAddRoute(registry, serverroute.MustBind("api.root", handler))
	mustAddRoute(registry, serverroute.MustBind("api.autodiscover", handler))
}

// interactiveDocsPage renders the project's shared page shell around a local API tool.
func interactiveDocsPage(templateName, titleKey, descriptionKey, toolPath, plainPath string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		pageData := map[string]interface{}{
			"title":        handler.Translate(r, titleKey),
			"description":  handler.Translate(r, descriptionKey),
			"tool_path":    toolPath,
			"plain_path":   plainPath,
			"text_browser": httputil.IsTextBrowser(r),
		}
		if httputil.IsTextBrowser(r) && templateName == "page/docs_swagger.tmpl" {
			operations, err := textBrowserOpenAPIOperations(r)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, handler.ErrInternal, "Unable to load API documentation")
				return
			}
			pageData["operations"] = operations
		}
		data := handler.PublicTemplateData(r, pageData)
		middleware.RenderHTML(w, r, http.StatusOK, templateName, data)
	}
}

type textBrowserOperation struct {
	Method  string
	Path    string
	Summary string
}

func textBrowserOpenAPIOperations(r *http.Request) ([]textBrowserOperation, error) {
	response := httptest.NewRecorder()
	handler.GetOpenAPIJSON()(response, r)
	if response.Code != http.StatusOK {
		return nil, fmt.Errorf("OpenAPI handler returned status %d", response.Code)
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Summary string `json:"summary"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &spec); err != nil {
		return nil, err
	}
	operations := make([]textBrowserOperation, 0)
	for path, methods := range spec.Paths {
		for method, operation := range methods {
			operations = append(operations, textBrowserOperation{
				Method: strings.ToUpper(method), Path: path, Summary: operation.Summary,
			})
		}
	}
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].Path != operations[j].Path {
			return operations[i].Path < operations[j].Path
		}
		return operations[i].Method < operations[j].Method
	})
	return operations, nil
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
		// Bad CLI usage (AI.md requirements: exit code 64 = usage error).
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
		// AI.md requirements: /server/healthz is the canonical route (root /healthz is optional);
		// the check tries HTTP and HTTPS on every configured port
		if !runHealthCheck(port) {
			hooks.exitProcess(1)
		}
		hooks.exitProcess(0)
	}

	// Initialize mode from environment variables (AI.md requirements)
	// Handles MODE and DEBUG environment variables (set by CLI or directly)
	mode.FromEnv()

	// Initialize Prometheus metrics (AI.md requirements - NON-NEGOTIABLE)
	metric.InitMetricsAppInfo(Version, CommitID, BuildDate)

	// Get OS-appropriate directory paths
	dirPaths := hooks.cfg.Runtime.Paths
	if dirPaths == nil {
		dirPaths, err = paths.GetAppDirectories()
	}
	if err != nil {
		// Config/path resolution failure (AI.md requirements: exit code 2).
		log.Printf("Failed to determine directory paths: %v", err)
		hooks.exitProcess(2)
	}

	// Apply environment variable overrides before validating and creating paths.
	envDataDir := os.Getenv("DATA_DIR")
	if envDataDir != "" {
		dirPaths.Data = envDataDir
	}

	envConfigDir := os.Getenv("CONFIG_DIR")
	if envConfigDir != "" {
		dirPaths.Config = envConfigDir
	}

	envLogDir := os.Getenv("LOG_DIR")
	if envLogDir != "" {
		dirPaths.Log = envLogDir
	}

	// AI.md requirements step 8d: every private path is owner-only before server.yml is read
	// and before any child process is spawned; a wrong mode is fixed, not reported
	privateTargets, resolvedPrivateTargets, err := util.ResolvePrivatePathTargets(dirPaths.Config, dirPaths.Data, dirPaths.ResolvedPathMap)
	if err != nil {
		log.Printf("Failed to resolve private paths: %v", err)
		fmt.Fprintf(os.Stderr, "%v\n", err)
		hooks.exitProcess(78)
	}
	dirPaths.ResolvedPaths = append(dirPaths.ResolvedPaths, resolvedPrivateTargets...)
	if err := util.EnforcePrivatePathTargets(dirPaths.Config, privateTargets); err != nil {
		// A private path that cannot be repaired is a configuration failure (AI.md: exit 78).
		log.Printf("Failed to make the private paths private: %v", err)
		fmt.Fprintf(os.Stderr, "%v\n", err)
		hooks.exitProcess(78)
	}
	dirPaths.Database = paths.GetDatabaseDir(dirPaths)
	dirPaths.Backup = paths.GetBackupPath(dirPaths)
	for _, path := range []string{dirPaths.Config, dirPaths.Data, dirPaths.Log, dirPaths.Cache, dirPaths.Database} {
		if !paths.IsDirWritable(path) {
			log.Printf("Failed to prepare application directory %s", path)
			hooks.exitProcess(2)
		}
	}
	if err := os.MkdirAll(dirPaths.Config, 0o700); err != nil {
		log.Printf("Failed to prepare instance lock directory: %v", err)
		hooks.exitProcess(78)
	}
	instanceLock := flock.New(filepath.Join(dirPaths.Config, "instance.lock"), flock.SetPermissions(0o600))
	if err := instanceLock.RLock(); err != nil {
		log.Printf("Failed to acquire instance lock: %v", err)
		hooks.exitProcess(78)
	}
	defer func() { _ = instanceLock.Unlock() }()
	cluster.SetJoinClientVersion(Version)
	resetStartupSettings := config.LoadStartupSettings(dirPaths.Config)
	serverAlreadyRunning := false
	shouldRecordSpecVersion := false
	if runtime.GOOS != "windows" && !util.IsContainer() && pidFileEnabled(resetStartupSettings.PIDFile) {
		pidFile := util.NewPIDFile(dirPaths.Data)
		serverAlreadyRunning, _, err = pidFile.CheckStalePID()
		if err != nil {
			log.Printf("WARN: could not verify the existing PID file before reset: %v", err)
		}
	}
	if !serverAlreadyRunning {
		var resetErr error
		shouldRecordSpecVersion, resetErr = runStartupReset(dirPaths, instanceLock)
		if resetErr != nil {
			if errors.Is(resetErr, errInstanceAlreadyRunning) {
				log.Printf("already running: another instance holds the startup lock")
				hooks.exitProcess(1)
			} else if errors.Is(resetErr, database.ErrRemoteResetUnavailable) {
				log.Printf("WARN: configured remote database is unavailable; startup continues in maintenance mode")
			} else {
				log.Printf("WARN: application reset could not complete; stopping before database initialization: %v", resetErr)
				hooks.exitProcess(3)
			}
		}
	}
	if err := paths.CreateDirectories(dirPaths); err != nil {
		log.Printf("Failed to create directories: %v", err)
		hooks.exitProcess(2)
	}
	if err := paths.EnforceAppDirectoryPermissions(dirPaths, privateTargets); err != nil {
		log.Printf("Failed to repair app directory permissions: %v", err)
		hooks.exitProcess(2)
	}

	// AI.md requirements step 8e reads only listener and daemon settings from the
	// merged server.yml and server.d view, before secrets or other config values.
	startupSettings := config.LoadStartupSettings(dirPaths.Config)
	startupPorts, err := util.ResolveStartupPortsWithValue(startupSettings.Port)
	if err != nil {
		// Config error: invalid port configuration (AI.md requirements: exit code 2).
		log.Printf("Failed to determine the server ports: %v", err)
		fmt.Fprintf(os.Stderr, "Failed to determine the server ports: %v\n", err)
		hooks.exitProcess(2)
	}

	// Generate server.yml if it doesn't exist, saving the determined port in it (AI.md requirements step 13)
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

	// AI.md requirements steps 8a-8i: service account, ownership, privileged ports, privilege drop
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
		// General startup failure (AI.md requirements: exit code 1).
		log.Printf("Failed to initialize logger: %v", err)
		hooks.exitProcess(1)
	}
	util.SetProcessLogger(appLogger)
	defer appLogger.Close()
	service.SetRemoteAuditForwarder(func(event service.AuditEvent) {
		data, err := json.Marshal(event)
		if err != nil {
			return
		}
		appLogger.ForwardRemoteLogs("audit", event.Severity, string(data))
	})
	defer service.SetRemoteAuditForwarder(nil)
	log.SetFlags(0)
	log.SetPrefix("")
	log.SetOutput(appLogger.StandardLogWriter())
	handler.SetSecurityLogger(appLogger)
	middleware.SetGeoIPSecurityLogger(appLogger)
	// AI.md requirements steps 11-12: PID configuration comes from the early merged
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
	if err := appLogger.ConfigureSyslog(); err != nil {
		appLogger.Warn("Remote syslog is unavailable: %v", err)
	}
	if err := appLogger.ConfigureLoki(); err != nil {
		appLogger.Warn("Remote Loki is unavailable: %v", err)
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
		if err := appLogger.Audit("system", "config.secret_generated", "configuration", "", key, "", "", true, ""); err != nil {
			log.Printf("WARN: failed to write secret-generation audit event: %v", err)
		}
	})
	if !config.SecretsFileUnreadable() {
		if err := config.EnsureMetricsTokens(cfg); err != nil {
			appLogger.Error("Failed to initialize metrics tokens: %v", err)
			hooks.exitProcess(1)
		}
	}

	// AI.md requirements: First Run Detection and Auto-Configuration
	isFirstRun := util.DetectFirstRun(dirPaths.Data)
	if database.RemoteDatabaseConfigured() {
		isFirstRun = false
	}
	if shouldRecordSpecVersion {
		isFirstRun = true
	}
	var setupToken string
	var generatedOperatorToken string

	if isFirstRun {
		appLogger.Printf("First run detected - initializing server...")

		// Auto-detect SMTP
		// AI.md requirements: no working server means email features stay disabled,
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
			appLogger.Warn("Invalid init-only environment setting; using configured defaults: %v", err)
		} else if seeded {
			config.SetGlobalConfig(cfg)
			if smtpPassword := os.Getenv("SMTP_PASSWORD"); smtpPassword != "" {
				if err := config.WriteSecret("notify.email.smtp_password", smtpPassword); err != nil {
					appLogger.Warn("Could not save first-run SMTP credentials")
				}
			}
			if err := config.SaveConfig(cfg); err != nil {
				appLogger.Warn("Could not save first-run environment settings: %v", err)
			}
		}
	}
	if shouldRecordSpecVersion || isFirstRun {
		if err := config.WriteSetting("server.spec_version", requiredSpecVersion(time.Now())); err != nil {
			appLogger.Error("Could not save the application specification version: %v", err)
			hooks.exitProcess(1)
		}
	}

	// Initialize database - AI.md requirements: Dual database architecture
	// SQLite dual database: server.db + users.db
	// server.db = admin sessions, config, scheduler, audit log
	// users.db = Server Admins, user accounts, tokens, sessions, passkeys, locations
	dualDB, err := database.InitDualDB(dirPaths.Data)
	if err != nil {
		appLogger.Error("Failed to initialize dual database system: %v", err)
		hooks.exitProcess(3)
	}
	if err := database.RunMigrations(dualDB); err != nil {
		appLogger.Error("Failed to apply specification migrations: %v", err)
		hooks.exitProcess(3)
	}
	if shouldRecordSpecVersion || isFirstRun {
		if err := writeSpecVersion(dualDB.GetServerStore()); err != nil {
			appLogger.Error("Failed to record application specification version: %v", err)
			hooks.exitProcess(3)
		}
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
	handler.SetMaintenanceRecoveryProvider(dualDB.RecoveryStatus)
	if err := backup.ApplyPendingAppSecrets(dirPaths.Config, dualDB.GetServerStore()); err != nil {
		appLogger.Error("Failed to restore shared application secrets: %v", err)
		hooks.exitProcess(3)
	}
	if err := middleware.LoadLearnedCORSHosts(context.Background(), dualDB.GetServerStore()); err != nil {
		appLogger.Error("Failed to load learned proxy origins: %v", err)
		hooks.exitProcess(3)
	}
	// AI.md requirements "Cryptographic Keys": installation_secret, cookie_signing_key and csrf_token_secret
	// are generated on first start, before the setup token is shown
	secretStore := secret.NewStore(dualDB.GetServerStore())
	if err := secretStore.EnsureAll(); err != nil {
		appLogger.Error("Failed to initialize the project secrets: %v", err)
		hooks.exitProcess(3)
	}
	secret.SetDefault(secretStore)
	secret.SetRotationAuditHook(func(intent secret.RotationIntent, recovered bool) error {
		event := intent.Event
		if event == "" {
			event = "security." + intent.Name + "_rotated"
		}
		detail := "reason=" + intent.Reason + "; source=" + intent.Source + "; started_at=" + intent.StartedAt
		if recovered {
			detail += "; recovered=true"
		}
		if err := appLogger.Audit(intent.Actor, event, intent.Name, "", detail, intent.Source, "", true, ""); err != nil {
			log.Printf("WARN: failed to write secret-rotation audit event: %v", err)
		}
		return nil
	})
	pgpManager := service.NewPGPKeyManager(dualDB.GetServerStore(), filepath.Join(dirPaths.Config, "security"))
	if err := pgpManager.RecoverRotation(); err != nil {
		appLogger.Error("Failed to recover or synchronize PGP key state: %v", err)
		hooks.exitProcess(3)
	}
	dbPath := fmt.Sprintf("%s/db/server.db + %s/db/users.db", dirPaths.Data, dirPaths.Data)

	// Create wrapper for handlers that use database.DB struct
	// Uses Users database for user-related operations
	db := dualDB.GetUsersStore()

	var activePrimaryAdmin int
	if err := database.QueryRowContext(context.Background(), dualDB.GetUsersStore(), database.TimeoutSimpleSelect,
		`SELECT COUNT(*) FROM admins WHERE is_super_admin = 1 AND is_active = 1`).Scan(&activePrimaryAdmin); err != nil {
		appLogger.Error("Failed to determine primary admin setup state: %v", err)
		hooks.exitProcess(3)
	}
	setupToken, err = util.InitializeSetupToken(dirPaths.Config, activePrimaryAdmin > 0)
	if err != nil {
		appLogger.Error("Failed to initialize setup token state: %v", err)
		hooks.exitProcess(3)
	}

	setupPending, setupStateErr := middleware.SetupPending()
	if setupStateErr != nil {
		appLogger.Error("Failed to determine setup lifecycle state: %v", setupStateErr)
		hooks.exitProcess(3)
	}
	if !setupPending {
		appLogger.Printf("Database initialized: %s", dbPath)
	} else {
		appLogger.Printf("Database initialized: %s (setup mode)", dbPath)
	}

	serverStore := database.GetServerStore()
	remoteClusterMode := serverStore.IsClusterPrimary()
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

	// AI.md requirements "Rotation contract": during the 30 day grace period at-rest reads fall back to the
	// previous encryption key, and a re-encryption that a crash interrupted is finished at start
	encryptionRotator := &service.EncryptionKeyRotator{ServerDB: dualDB.GetServerStore(), UsersDB: dualDB.GetUsersStore()}
	encryptionRotator.InstallGraceReads()
	if err := encryptionRotator.FinishUnfinishedRebase(); err != nil {
		appLogger.Error("Failed to finish the encryption key re-encryption: %v", err)
		hooks.exitProcess(3)
	}
	if err := secretStore.RecoverRotationAudits(); err != nil {
		appLogger.Error("Failed to recover project-secret rotation audit intents: %v", err)
		hooks.exitProcess(3)
	}

	// AI.md requirements: plaintext dns-01 credentials are sealed in server.yml, then the provider is
	// built once so a missing or invalid variable is reported at start
	if err := util.SealConfigDNSCredentials(cfg); err != nil {
		appLogger.Error("Failed to encrypt the dns-01 credentials: %v", err)
		hooks.exitProcess(2)
	}
	if strings.TrimSpace(cfg.Server.SSL.LetsEncrypt.DNSProvider) != "" {
		if _, err := service.ConfiguredDNSSolver(cfg.Server.SSL.LetsEncrypt, cfg.Server.Security.EncryptionKey); err != nil {
			appLogger.Error("DNS provider check failed: %v", err)
		}
	}

	// AI.md requirements: --mode flag > MODE env > server.mode in server.yml > production
	mode.FromConfig(cfg.Server.Mode)
	resolvedFQDN := util.GetFQDN()
	if resolvedFQDN == "" {
		appLogger.Printf("WARNING: no server FQDN could be resolved; the default email sender is unavailable and email sending requires an explicitly configured sender")
	}
	debugLogging := mode.IsAppModeDev() || mode.GetCurrentAppMode() == mode.Debug || mode.IsDebugEnabled()
	if err := appLogger.ConfigureDebug(debugLogging); err != nil {
		appLogger.Warn("Debug logging is unavailable: %v", err)
	}

	// AI.md requirements: list the loaded server.d drop-ins and, in debug, the overridden keys
	service.LogConfigLayers()

	if mode.IsDebugEnabled() {
		appLogger.Warn("DEBUG MODE ENABLED; this mode should never be used in production")
	}

	// AI.md requirements: configurable rate limits live under limit.*;
	// log the effective values so an admin can confirm the loaded config is the
	// one in force rather than guessing from observed 429s.
	if cfg != nil {
		rl := cfg.Server.RateLimit
		appLogger.Printf("Effective rate limits: global_burst=%d read=%d/%ds write=%d/%ds health=%d/%ds",
			rl.GlobalBurst,
			rl.Read.Requests, rl.Read.Window,
			rl.Write.Requests, rl.Write.Window,
			rl.Health.Requests, rl.Health.Window)
	}

	// Note: Version and BuildDate are embedded in binary via LDFLAGS, not in config file

	settingsModel := &model.SettingsModel{Store: database.GetServerStore()}

	// Cluster and remote-database deployments require a shared Valkey/Redis
	// backend. Do not report a local memory cache as healthy in those modes.
	runtimeCacheConfig, sharedCacheMisconfigured := runtimeCacheConfigForMode(cfg, remoteClusterMode)
	if sharedCacheMisconfigured {
		appLogger.Printf("WARNING: Cluster or database replica mode requires Redis/Valkey; the configured cache backend will be reported unavailable")
	}

	// Initialize cache manager from the validated runtime backend.
	cacheManager := service.NewCacheManager(runtimeCacheConfig)
	handler.SetCacheStatusProvider(cacheManager)
	blocklistManager.SetOnChange(func() {
		warmSecurityDatasetCache(cacheManager, blocklistManager, nil)
	})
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

	// LDAP authentication service per AI.md requirements
	ldapService := service.NewLDAPService()
	ldapAuthHandler := &handler.LDAPAuthHandler{DB: db, LDAPService: ldapService}

	oidcService := service.NewOIDCService()
	oidcAuthHandler := &handler.OIDCAuthHandler{DB: db, OIDCService: oidcService, Cache: cacheManager}
	ldapAuthHandler.OIDC = oidcAuthHandler
	samlService := service.NewSAMLService()
	samlAuthHandler := &handler.SAMLAuthHandler{DB: db, Service: samlService, OIDC: oidcAuthHandler}
	oidcAuthHandler.SAML = samlAuthHandler

	// Load SMTP settings, derive sender defaults in memory, then verify the
	// configured endpoint or discover a process-local relay.
	smtpService := service.SharedSMTPService(dualDB.GetServerStore())
	if err := smtpService.LoadConfig(); err == nil {
		if err := smtpService.VerifyConfiguredConnection(); err != nil {
			unreachableMsg := startupTranslate("startup.smtp.unreachable", "SMTP server unavailable - email features disabled")
			appLogger.Printf("Warning: %s: %v", unreachableMsg, err)
		} else if smtpConfig := smtpService.GetConfig(); smtpConfig != nil && smtpService.IsEnabled() {
			if smtpConfig.Host != "" {
				detectedMsg := startupTranslate("startup.smtp.detected", "SMTP server detected and verified")
				appLogger.Printf("%s: %s:%s", detectedMsg, smtpConfig.Host, smtpConfig.Port)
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
	// AI.md requirements: --status exits with 0=healthy, 1=unhealthy
	if os.Getenv("CLI_STATUS_FLAG") == "1" {
		isHealthy := showServerStatus(db, dbPath, hasNoUsers)
		if isHealthy {
			hooks.exitProcess(0)
		}
		hooks.exitProcess(1)
	}

	// Create chi router
	r := chi.NewRouter()
	pageRegistry := serverroute.NewPageRegistry()
	helpPages := serverroute.NewPageRegistry()
	preferencesPages := serverroute.NewPageRegistry()
	if err := pageRegistry.Compose(helpPages); err != nil {
		panic(err)
	}
	if err := pageRegistry.Compose(preferencesPages); err != nil {
		panic(err)
	}
	routeRegistry := serverroute.NewRegistry(r, serverroute.Conditions{
		"healthz.root.enabled":     cfg.IsHealthzRootAliasEnabled(),
		"users.enabled":            config.IsMultiUserEnabled(),
		"oidc.backchannel.enabled": true,
		"debug.enabled":            mode.IsDebugEnabled(),
		"metrics.enabled":          cfg.Server.Metrics.Enabled,
		"metrics.root.enabled":     cfg.Server.Metrics.Enabled && cfg.Server.Metrics.Root.Enabled,
	}, serverroute.WithPrefix("/", "/", map[string]string{
		"api_version": cfg.GetAPIVersion(),
		"admin_path":  cfg.GetAdminPath(),
	}))
	r.Use(middleware.BaseURLPrefix)
	r.Use(cluster.RemovedNodeMiddleware(dirPaths.Config))

	// The AI.md requirements/12 trusted-proxies gate is implemented as
	// server.trusted_proxies (src/config) plus util.TrustedGetClientIP
	// (src/util/trusted_proxies.go), which every call site uses instead of
	// the unguarded util.GetClientIP.

	// AI.md requirements: Middleware order - security first!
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
	r.Use(middleware.ConfiguredAccessLogger(appLogger))

	// Recovery middleware
	r.Use(middleware.Recovery(appLogger))

	// Response compression uses the validated project configuration.
	if cfg.Server.Compression.Enabled {
		r.Use(chimiddleware.Compress(cfg.Server.Compression.Level, cfg.Server.Compression.Types...))
	}
	// Sanitize JSON after handlers serialize and before compression transmits it.
	r.Use(middleware.PublicOutputSanitizer())

	// Prometheus metrics middleware (AI.md requirements - NON-NEGOTIABLE)
	r.Use(middleware.MetricsMiddleware())

	// Security headers middleware
	r.Use(middleware.SecurityHeaders())

	// Body size limit middleware per AI.md requirements (10MB)
	r.Use(middleware.ConfiguredBodySizeLimitMiddleware())
	r.Use(middleware.ActiveRequestLimitMiddleware())

	// CSRF protection middleware (AI.md requirements)
	// Version-change purge for stale browser caches (AI.md requirements), HTML navigations only
	r.Use(middleware.VersionPurge())
	// AI.md requirements: session cookies are signed with cookie_signing_key; a forged or tampered one is dropped
	r.Use(middleware.SessionCookieSigning())
	r.Use(middleware.InFlightSubmissionGuard())
	r.Use(middleware.CSRFProtectionLive())

	// CORS middleware per AI.md requirements "CORS": one policy for every route, resolved from
	// web.cors, DOMAIN and trusted-proxy hosts on each request so admin changes apply live
	r.Use(middleware.CORSWithRouteRegistry(routeRegistry))
	if dualDB.Mirror != nil {
		r.Use(middleware.DatabaseSyncMaintenance(dualDB.Mirror.IsSyncing))
	}

	// Forward-declared so the middleware closures below (registered before any
	// route, per chi's "all middlewares must be defined before routes on a
	// mux" constraint) can close over them by reference; all are assigned
	// further down, before any request can actually reach the closures.
	var i18nService *i18n.I18n
	var templateFuncs template.FuncMap
	debugTemplateReloadEnabled := false

	// Initialize i18n service (AI.md requirements - NON-NEGOTIABLE)
	// AI.md requirements server chain: --lang > server.yml lang > LC_ALL/LANG > en
	serverLang := config.ResolveLanguage(cfg)
	i18nService, err = i18n.NewEmbeddedI18n(serverLang)
	if err != nil {
		// General startup failure — embedded locale corruption (AI.md requirements: exit code 1).
		log.Printf("Failed to initialize i18n: %v", err)
		hooks.exitProcess(1)
	}
	// AI.md requirements: an unsupported language silently falls back to English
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

	// I18n middleware - per AI.md requirements fallback chain:
	// ?lang= query param (sets 1yr cookie) → lang cookie → Accept-Language → en
	//
	// Registered ahead of the rate limiters below (but still ahead of session,
	// auth and CSRF) so a throttled request's 429 body is translated into the
	// language that request asked for, per AI.md requirements's "every human-readable
	// string" rule. It reads only the request's own headers/cookie, so hoisting
	// it above the limiters weakens no check.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			lang := ""

			// 1. ?lang= query param (highest priority, also sets cookie)
			if q := r.URL.Query().Get("lang"); q != "" && i18nService.IsSupported(q) {
				lang = q
				if middleware.PreferencesConsentGiven(r) && r.Method != http.MethodHead {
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

	// AI.md requirements: valid Bearer tokens are limited per token, not per IP
	middleware.SetRateLimitTokenDBs(database.GetServerStore(), database.GetUsersStore())
	// AI.md requirements: allowlisted IPs bypass network blocklists and rate limits,
	// but continue through GeoIP's deny-only layer and every authentication check.
	r.Use(middleware.AllowlistMiddleware())
	r.Use(middleware.BlocklistMiddleware(database.GetServerStore()))
	r.Use(middleware.ExternalBlocklistMiddleware(blocklistManager))

	// Global rate limiting middleware (100 req/s)
	r.Use(middleware.GlobalRateLimitMiddleware())

	// AI.md requirements: mutating requests (POST/PUT/PATCH/DELETE) draw from the
	// separate write bucket; safe methods pass through untouched.
	r.Use(middleware.WriteRateLimitMiddleware())

	// AI.md requirements Read endpoint class (120 req/min per IP) for safe
	// requests on routes that are not otherwise covered by a narrower bucket.
	r.Use(middleware.ReadRateLimitMiddleware())

	var geoipService *service.GeoIPService
	r.Use(middleware.GeoIPCountryBlocker(func(ip string) (string, error) {
		if geoipService == nil {
			return "", fmt.Errorf("GeoIP service is not initialized")
		}
		return geoipService.LookupCountryCode(ip)
	}))

	// AI.md requirements: /api/** honors Accept: text/plain and .txt by re-serializing JSON
	r.Use(middleware.ContentNegotiation)

	// Server context middleware - injects server title/tagline/description
	r.Use(middleware.InjectServerContext(db, Version, BuildDate))
	r.Use(middleware.OfflineCacheHeaders())
	r.Use(middleware.BuildStampHeader())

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

	// Serve embedded static files from server package
	staticSubFS, err := server.GetStaticSubFS()
	if err != nil {
		// General startup failure — embedded asset corruption (AI.md requirements: exit code 1).
		log.Printf("Failed to get static subdirectory: %v", err)
		hooks.exitProcess(1)
	}
	staticFileServer := pwa.StaticCache(http.StripPrefix("/static", http.FileServer(http.FS(staticSubFS))))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.static.css.runtime.css", handler.ServeRuntimeCSS))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.assets.name", handler.ServeBrandingAsset))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.static", func(w http.ResponseWriter, r *http.Request) { staticFileServer.ServeHTTP(w, r) }))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.sw.js", pwa.ServiceWorker))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.manifest.json", pwa.Manifest))

	// Create template function map with i18n support
	templateFuncs = template.FuncMap{
		"upper": strings.ToUpper,
		// path builds an origin-relative same-origin URL: the configured {baseurl} prefix plus the
		// given path (AI.md requirements "Auto-config for clients")
		"path":                  func(p string) string { return util.OriginRelativePath(config.GetGlobalConfig(), p) },
		"destination":           func(value string) string { return util.OriginOrExternalURLForRequest(nil, value) },
		"asset":                 buildstamp.Asset,
		"runtimeCSSAsset":       server.RuntimeCSSAsset,
		"weatherAQICategoryKey": server.WeatherAQICategoryKey,
		"timestampRFC3339":      func(value time.Time) string { return value.UTC().Format(time.RFC3339Nano) },
		"formatTimestamp":       func(value interface{}, kind string) string { return util.FormatTimestampValue(nil, value, kind) },
		"formatNumber":          humanformat.Number,
		"formatPercent":         humanformat.Percent,
		"formatCount":           humanformat.Count,
		"formatSize":            humanformat.Size,
		"formatDuration":        humanformat.Duration,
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

	if mode.IsDebugEnabled() {
		if _, statErr := os.Stat("src/server/template"); statErr == nil {
			debugTemplateReloadEnabled = true
		}
	}
	templatePages, err := server.TemplatePageNames()
	if err != nil {
		log.Printf("Failed to enumerate embedded page templates: %v", err)
		hooks.exitProcess(1)
	}
	for _, pageName := range templatePages {
		var parsed *template.Template
		if debugTemplateReloadEnabled {
			parsed, err = server.LoadTemplateSetFromFS(os.DirFS("src/server/template"), "", pageName, templateFuncs)
		} else {
			parsed, err = server.LoadTemplateSetWithFuncs(pageName, templateFuncs)
		}
		if err != nil {
			log.Printf("Failed to parse page template %s: %v", pageName, err)
			hooks.exitProcess(1)
		}
		if mode.IsDebugEnabled() {
			fmt.Printf("%s Validated page template %s (%d templates)\n", display.Emoji("📋", "*"), pageName, len(parsed.Templates()))
		}
	}
	middleware.SetHTMLTemplateRenderer(func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		middleware.RenderHTML(w, r, status, name, data)
	})
	middleware.RenderHTML = func(w http.ResponseWriter, r *http.Request, status int, name string, data map[string]interface{}) {
		var requestTemplates *template.Template
		var loadErr error
		if debugTemplateReloadEnabled {
			requestTemplates, loadErr = server.LoadTemplateSetFromFS(os.DirFS("src/server/template"), "", name, templateFuncs)
		} else {
			requestTemplates, loadErr = server.LoadTemplateSetWithFuncs(name, templateFuncs)
		}
		if loadErr != nil {
			log.Printf("ERROR: failed to load page template %s: %v", name, loadErr)
			writeMinimalTemplateError(w, r)
			return
		}
		requestTemplates.Funcs(template.FuncMap{
			"path":        func(path string) string { return util.OriginRelativePathForRequest(r, path) },
			"destination": func(value string) string { return util.OriginOrExternalURLForRequest(r, value) },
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
		if name == "page/error.tmpl" {
			pageData = errorPageTemplateData(status, pageData)
		}
		if server.IsAdminPageTemplate(name) && pageData["admin_nav_open"] == nil && pageData["maintenance_shell"] != true {
			pageData = handler.AdminTemplateData(r, pageData)
		}
		pageData["SignedIn"] = middleware.IsAuthenticated(r)
		pageData["build_stamp"] = buildstamp.Stamp()
		pageData["page_template"] = name
		pageData["registrationPublic"] = config.IsMultiUserEnabled() && config.IsRegistrationOpen()
		if token, exists := pageData["csrf_token"]; exists {
			pageData["csrfToken"] = token
		}
		pageData["admin_page_css"] = server.IsAdminPageTemplate(name)
		var page bytes.Buffer
		if err := requestTemplates.ExecuteTemplate(&page, "base", pageData); err != nil {
			// A template that fails part-way would otherwise reach the browser as a truncated
			// page; the full error goes to the log, the visitor gets the styled error page
			// (AI.md requirements: no internals in responses, full detail in the log).
			log.Printf("ERROR: template %s failed: %v (request_id=%s)", name, err, w.Header().Get("X-Request-ID"))
			page.Reset()
			status = http.StatusInternalServerError
			errorData := handler.PublicTemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "errors.internal_error"),
			})
			errorData["registrationPublic"] = config.IsMultiUserEnabled() && config.IsRegistrationOpen()
			var errorTemplates *template.Template
			if debugTemplateReloadEnabled {
				errorTemplates, _ = server.LoadTemplateSetFromFS(os.DirFS("src/server/template"), "", "page/error.tmpl", templateFuncs)
			} else {
				errorTemplates, _ = server.LoadTemplateSetWithFuncs("page/error.tmpl", templateFuncs)
			}
			if errorTemplates != nil {
				errorTemplates.Funcs(template.FuncMap{
					"path": func(path string) string { return util.OriginRelativePathForRequest(r, path) },
					"asset": func(path string) string {
						return util.OriginRelativePathForRequest(r, buildstamp.Asset(path))
					},
					"runtimeCSSAsset": func() string {
						return util.OriginRelativePathForRequest(r, server.RuntimeCSSAsset())
					},
				})
			}
			errorData = errorPageTemplateData(status, errorData)
			if errorTemplates == nil || errorTemplates.ExecuteTemplate(&page, "base", errorData) != nil {
				writeMinimalTemplateError(w, r)
				return
			}
		}
		// AI.md requirements: curl/wget/httpie and Accept: text/plain get the page as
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
		middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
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
	geoipService.SetOnChange(func() {
		warmSecurityDatasetCache(cacheManager, nil, geoipService)
	})

	// AI.md requirements: dataset checks are re-run at most every 60 seconds; requests read cached results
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
	notificationMetrics := service.NewNotificationMetrics(dualDB.GetServerStore())

	// Initialize Tor hidden service (AI.md requirements - NON-NEGOTIABLE)
	torService := service.NewTorService(dualDB.GetServerStore(), dirPaths.Data, cfg.Server.Tor)
	torService.SetBackendHandler(r)
	service.ConfigureOutboundTorService(torService)

	// Set Tor status provider for health checks (AI.md requirements)
	handler.SetTorStatusProvider(torService)
	util.SetTorAddressProvider(func() (string, bool) {
		if torService == nil || !torService.IsRunning() {
			return "", false
		}
		address := torService.GetOnionAddress()
		return address, address != ""
	})

	// Initialize the I2P eepsite manager (AI.md requirements - OPTIONAL, opt-in).
	// Construction is always safe; the manager is inert while the feature is off.
	i2pManager := service.NewI2PManager(context.Background(), &cfg.Server.I2P)

	// Set I2P status provider for health checks (AI.md requirements)
	handler.SetI2PStatusProvider(i2pManager)

	// AI.md requirements: shared footer/help I2P links resolve through this provider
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
	httpServers := newReloadableHTTPServerSet(cfg.Server.Limits)

	// Initialize config file watcher for live reload (AI.md requirements)
	configPath := filepath.Join(dirPaths.Config, "server.yml")
	service.SetConfigReloadRejectedAuditHook(func(event service.AuditEvent) error {
		logger, err := service.NewAuditLogger(dirPaths.Log)
		if err != nil {
			return err
		}
		logErr := logger.Log(event)
		closeErr := logger.Close()
		if logErr != nil {
			return logErr
		}
		return closeErr
	})
	defer service.SetConfigReloadRejectedAuditHook(nil)
	configWatcher, err := service.NewConfigWatcher(configPath, func(newCfg *config.AppConfig) error {
		// Seal replacement credentials before changing runtime state or publishing the snapshot.
		if err := util.SealConfigDNSCredentials(newCfg); err != nil {
			return fmt.Errorf("encrypt dns-01 credentials: %w", err)
		}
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

		// AI.md requirements: apply I2P changes live through the manager
		if i2pManager != nil {
			if err := i2pManager.UpdateConfig(&newCfg.Server.I2P); err != nil {
				log.Printf("Failed to apply I2P configuration: %v", err)
			}
		}

		// AI.md requirements: a server.token changed in secrets.yml or synced in a cluster takes effect at once.
		if currentCfg := config.GetGlobalConfig(); currentCfg == nil || newCfg.Server.Token != currentCfg.Server.Token {
			middleware.SetOperatorToken(newCfg.Server.Token)
			if newCfg.Server.Token != "" && !middleware.IsOperatorTokenFormat(newCfg.Server.Token) {
				log.Printf("ERROR: configuration key server.token is invalid; operator authentication is disabled")
			}
		}

		// AI.md requirements: apply scheduler timezone, catch-up window and per-task schedules live
		if taskScheduler != nil {
			taskScheduler.Configure(newCfg.Server.Scheduler)
		}

		// AI.md requirements: apply the Let's Encrypt settings live after credential sealing.
		if err := httpServers.ReloadTimeouts(newCfg.Server.Limits); err != nil {
			return fmt.Errorf("reload HTTP server timeouts: %w", err)
		}

		// Atomic publication ensures each request observes either the old
		// complete snapshot or the new complete snapshot.
		config.SetGlobalConfig(newCfg)
		if err := appLogger.ConfigureAudit(newCfg.Server.Logs.Audit); err != nil {
			appLogger.Error("Invalid audit log configuration after reload: %v", err)
		}
		if err := appLogger.ConfigureSyslog(); err != nil {
			appLogger.Warn("Remote syslog configuration reload failed: %v", err)
		}
		if err := appLogger.ConfigureLoki(); err != nil {
			appLogger.Warn("Remote Loki configuration reload failed: %v", err)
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
	// AI.md requirements: task state persists in server.db, so the scheduler must hold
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
	// AI.md requirements: timezone, catch-up window and every task's schedule and enabled state come from server.scheduler
	taskScheduler.Configure(cfg.Server.Scheduler)
	if err := scheduler.RegisterContactWebhookRetryTask(taskScheduler); err != nil {
		log.Printf("WARNING: Failed to schedule contact webhook retries: %v", err)
	}
	var notificationService *service.NotificationService
	var databaseAlert infrastructureAlertState
	var lastMirrorDegradedLog atomic.Int64
	var mirrorAlertActive atomic.Bool
	var selfHealingExhaustionReported atomic.Bool
	var maintenanceAlertActive atomic.Bool
	var maintenanceStartedAt atomic.Int64
	var localMaintenanceAlertActive atomic.Bool
	var localMaintenanceStartedAt atomic.Int64
	diskAlerts := map[string]time.Time{}
	logMirrorDegraded := func(err error) {
		safeError := redactDatabaseError(err, cfg.Server.Database)
		message := fmt.Sprintf("Database degraded: the remote database is unreachable (%s); running from the local SQLite mirror. Fix the remote database now: writes are kept locally and synced when it returns.", safeError)
		log.Printf("ERROR: %s", message)
		appLogger.Error("%s", message)
		lastMirrorDegradedLog.Store(time.Now().Unix())
	}

	// addScheduledTask registers a built-in task under its AI.md requirements id; the schedule
	// and enabled state come from server.scheduler, falling back to the built-in default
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
	if dualDB.Mirror != nil {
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
		recoverySchedule := strings.TrimSpace(cfg.Server.Maintenance.SelfHealing.RetryInterval)
		recoveryDelay, err := config.ParseDuration(recoverySchedule)
		if err != nil || recoveryDelay <= 0 {
			recoverySchedule = "30s"
			recoveryDelay = 30 * time.Second
		}
		addScheduledTaskWithSchedule("database_self_healing", recoverySchedule, func() error {
			if dualDB.Mirror.State() != "maintenance" {
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, err := dualDB.TryRemoteRecovery(ctx, recoveryDelay, cfg.Server.Maintenance.SelfHealing.MaxAttempts)
			if err != nil {
				log.Printf("WARN: remote database self-healing attempt failed")
			}
			status := dualDB.RecoveryStatus()
			if status.Exhausted && selfHealingExhaustionReported.CompareAndSwap(false, true) {
				if err := appLogger.Audit("system", "server.self_healing_exhausted", "database", "reason=database_connection", fmt.Sprintf("attempts=%d", status.Attempts), "", "", false, ""); err != nil {
					log.Printf("WARN: failed to write self-healing audit event: %v", err)
				}
				recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
				if recipient == "" {
					appLogger.Error("Self-healing exhausted; no operator contact is configured")
				} else if err := sendMaintenanceContactEmail(smtpService, recipient, "self_healing_exhausted", map[string]any{
					"reason": "database_connection", "attempts": status.Attempts,
					"since": status.Since.Format(time.RFC3339),
				}); err != nil {
					appLogger.Error("Failed to send self-healing exhaustion notification")
				}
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

	// Register log rotation task - AI.md requirements: daily at midnight
	addScheduledTask("log_rotation", func() error {
		return appLogger.RotateLogs()
	})

	// Register cleanup tasks - AI.md requirements: session cleanup every 15 minutes
	addScheduledTask("session_cleanup", func() error {
		return scheduler.CleanupOldSessions()
	})

	// AI.md requirements: token cleanup every 15 minutes
	addScheduledTask("token_cleanup", func() error {
		if err := scheduler.CleanupExpiredTokens(); err != nil {
			return err
		}
		if _, err := secretStore.Maintain(); err != nil {
			return err
		}
		retired, retireErr := encryptionRotator.RetireExpired()
		if retired {
			log.Printf("INFO: retired the previous encryption key after its grace period")
		}
		return retireErr
	})
	addScheduledTask("cookie_key_rotation", func() error {
		rotated, err := secretStore.RotateCookieIfDue()
		if err != nil {
			log.Printf("WARN: cookie signing key rotation failed: %v", err)
			return err
		}
		if rotated {
			log.Printf("INFO: rotated cookie signing key after reaching its 90-day interval")
		}
		return nil
	})

	addScheduledTask("ip_block_cleanup", func() error {
		addresses, err := service.ArchiveExpiredIPBlocks(context.Background(), database.GetServerStore(), time.Now().UTC())
		for _, address := range addresses {
			if auditErr := appLogger.Audit("system", "security.ip_unblocked", address, "", "unblocked_by=system", "", "", true, ""); auditErr != nil {
				log.Printf("WARN: failed to write IP unblock audit event: %v", auditErr)
			}
		}
		return err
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

	// Closed reports, released IP-block history, and the retired PGP key follow PART 11 retention.
	addScheduledTask("security_cleanup", func() error {
		serverDB := database.GetServerStore()
		if serverDB == nil {
			return nil
		}
		days := (&model.SettingsModel{Store: serverDB}).GetInt("server.security.reports.retention_days", 365)
		if _, err := handler.PurgeSecurityReports(serverDB, days); err != nil {
			return err
		}
		if _, err := service.PruneIPBlockHistory(context.Background(), serverDB, cfg.Server.Security.IPBlock.HistoryRetentionDays, time.Now().UTC()); err != nil {
			return err
		}
		if usersDB := database.GetUsersStore(); usersDB != nil {
			if err := model.CleanupUserActivity(usersDB, time.Now().UTC()); err != nil {
				return fmt.Errorf("cleanup user security activity: %w", err)
			}
		}
		if notificationService != nil && notificationService.UserNotif != nil && notificationService.AdminNotif != nil {
			if _, err := notificationService.UserNotif.CleanupExpired(); err != nil {
				return fmt.Errorf("cleanup user notifications: %w", err)
			}
			if _, err := notificationService.AdminNotif.CleanupExpired(); err != nil {
				return fmt.Errorf("cleanup admin notifications: %w", err)
			}
			if err := scheduler.NewNotificationCleaner(notificationService).EnforceLimits(); err != nil {
				return fmt.Errorf("enforce notification retention limits: %w", err)
			}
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

	// Register daily forecast - AI.md requirements: run once per day at 7 AM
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

	// AI.md requirements: backup daily at 02:00
	addScheduledTask("backup_daily", func() error {
		return scheduler.CreateSystemBackup()
	})

	// AI.md requirements: backup_hourly is an hourly incremental, disabled by default through scheduler.backup_hourly.enabled
	addScheduledTask("backup_hourly", func() error {
		return scheduler.BackupHourlyTask(dirPaths.Config, dirPaths.Data)()
	})

	// AI.md requirements: SSL renewal check daily at 03:00
	addScheduledTask("ssl_renewal", func() error {
		if runtimeTLS := activeTLSRuntime.Load(); runtimeTLS != nil {
			renewalDue := runtimeTLS.manager.CheckRenewal()
			cert := runtimeTLS.manager.ActiveCertificate()
			err := runtimeTLS.Renew()
			if err == nil {
				return nil
			}
			if renewalDue && cert != nil {
				errorClass := "ACME_ERROR"
				if strings.Contains(err.Error(), "acme client setup failed") {
					errorClass = "ACME_INITIALIZATION_FAILED"
				} else if strings.Contains(err.Error(), "could not be loaded") {
					errorClass = "INVALID_CERTIFICATE_RESPONSE"
				}
				nextRetry := service.NextRenewalCheck(time.Now())
				if eventErr := publishSSLRenewalFailed(smtpService, dualDB.GetUsersStore(), notificationService, runtimeTLS.fqdn, errorClass, cert.NotAfter, nextRetry); eventErr != nil {
					log.Printf("WARNING: SSL renewal failure event could not be delivered: %s", errorClass)
					return err
				}
				return nil
			}
			return err
		}
		return nil
	})

	// AI.md requirements: self health check every 5 minutes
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

	// AI.md requirements: Tor health check every 10 minutes (when Tor installed)
	addScheduledTask("tor_health", func() error {
		return scheduler.CheckOverlayHealth("tor", torService, true)
	})

	// AI.md requirements: I2P provider health check every 10 minutes (only registered when the I2P eepsite is opted in)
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

	// AI.md requirements: GeoIP database update weekly on Sunday at 03:00. Task activity goes to the log only, never the console.
	addScheduledTask("geoip_update", func() error {
		log.Printf("INFO: GeoIP database update starting")
		if err := geoipService.UpdateDatabase(); err != nil {
			log.Printf("WARNING: GeoIP update failed: %v", err)
			return err
		}
		return nil
	})

	// AI.md requirements: blocklist update daily at 04:00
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

	// AI.md requirements: CVE database update daily at 05:00
	addScheduledTask("cve_update", func() error {
		return scheduler.UpdateCVEDatabase()
	})

	// AI.md requirements: check for eligible updates daily at 06:00. Notifications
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
				if auditErr := appLogger.Audit("system", "update.install_skipped", "update", "reason=previous_failure", release.TagName, "", "", true, ""); auditErr != nil {
					log.Printf("WARN: failed to write update skip audit event: %v", auditErr)
				}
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
				if auditErr := appLogger.Audit("system", "update.install_skipped", "update", "reason=not_elevated", release.TagName, "", "", true, ""); auditErr != nil {
					log.Printf("WARN: failed to write update skip audit event: %v", auditErr)
				}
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

	// AI.md requirements: cluster.heartbeat every 30 seconds (cluster mode only)
	// This is a LOCAL task - runs on every node (not a global task)
	nodeIDForHeartbeat, _ := os.Hostname()
	if nodeIDForHeartbeat == "" {
		nodeIDForHeartbeat = "default"
	}
	if remoteClusterMode {
		addScheduledTask("cluster_heartbeat", func() error {
			return scheduler.ClusterHeartbeat(nodeIDForHeartbeat)
		})
		addScheduledTask("cluster_prune", func() error {
			return cluster.PruneStaleNodes(context.Background(), cfg.Server.Cluster.NodeID)
		})
	}

	// Initialize task history table for scheduler tracking
	if err := taskScheduler.InitTaskHistoryTable(); err != nil {
		fmt.Printf("%s Failed to initialize task history table: %v\n", display.Emoji("❌", "[FAIL]"), err)
		// DB connection failure (AI.md requirements: exit code 3).
		log.Printf("Failed to initialize task history table: %v", err)
		hooks.exitProcess(3)
	}

	// Schedule WebUI notification cleanup tasks (AI.md requirements)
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
	authHandler := &handler.AuthHandler{DB: db, SAML: samlAuthHandler, OIDCService: oidcService, LDAPService: ldapService}
	authAPIHandler := handler.NewAuthAPIHandler(db)
	twoFAHandler := &handler.TwoFactorHandler{DB: db}
	passkeyHandler := handler.NewPasskeyHandler(db)
	setupHandler := &handler.SetupHandler{DB: db}
	dashboardHandler := &handler.DashboardHandler{DB: db}
	adminHandler := &handler.AdminHandler{DB: db}
	// Server Admin accounts, preferences, invites and passkeys live in users.db (AI.md requirements)
	adminAccountsDB := database.GetUsersStore()
	adminPasskeyHandler := handler.NewAdminPasskeyHandler(adminAccountsDB)
	adminTOTPHandler := handler.NewAdminTOTPHandler(adminAccountsDB)
	adminEmailProfileHandler := &handler.AdminEmailProfileHandler{DB: adminAccountsDB}
	adminInviteService := service.NewAdminInviteService(adminAccountsDB, "", smtpService)
	userInviteModel := &model.UserInviteModel{Store: database.GetUsersStore()}
	adminUserInvitesAPI := handler.NewAdminUserInvitesAPIHandler()
	locationHandler := &handler.LocationHandler{
		DB:               db,
		WeatherService:   weatherService,
		LocationEnhancer: locationEnhancer,
	}

	// Initialize WebSocket Hub for real-time notifications (AI.md requirements)
	wsHub := service.NewWebSocketHub()
	// Start hub in goroutine
	go wsHub.RunWebSocketHub()

	// Initialize Notification Service (AI.md requirements - WebUI Notifications)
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
			if next == "maintenance" && maintenanceAlertActive.CompareAndSwap(false, true) {
				since := time.Now().UTC()
				maintenanceStartedAt.Store(since.Unix())
				dualDB.BeginRecovery(since)
				writeAuditEvent(appLogger, "system", "server.maintenance_entered", "server", "reason=database_connection", since.Format(time.RFC3339), "", "", true, "")
				if cfg.Server.Maintenance.Notify.OnEnter {
					recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
					if recipient == "" {
						appLogger.Error("Maintenance started; no operator contact is configured")
					} else if err := sendMaintenanceContactEmail(smtpService, recipient, "maintenance_entered", map[string]any{
						"reason": "database_connection", "since": since.Format(time.RFC3339),
					}); err != nil {
						appLogger.Error("Failed to send maintenance entry notification")
					}
				}
				return
			}
			if next == "connected" && maintenanceAlertActive.CompareAndSwap(true, false) {
				since := time.Unix(maintenanceStartedAt.Swap(0), 0).UTC()
				duration := time.Since(since).Round(time.Second).String()
				writeAuditEvent(appLogger, "system", "server.maintenance_exited", "server", "duration="+duration, "recovery=self_healing", "", "", true, "")
				if cfg.Server.Maintenance.Notify.OnExit {
					recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
					if recipient == "" {
						appLogger.Error("Maintenance ended; no operator contact is configured")
					} else if err := sendMaintenanceContactEmail(smtpService, recipient, "maintenance_recovered", map[string]any{
						"reason": "database_connection", "recovery_cause": "self_healing",
						"recovered_at": time.Now().UTC().Format(time.RFC3339), "status": "recovered",
					}); err != nil {
						appLogger.Error("Failed to send maintenance recovery notification")
					}
				}
			}
			if next == "degraded" {
				if !mirrorAlertActive.CompareAndSwap(false, true) {
					return
				}
				logMirrorDegraded(cause)
				writeAuditEvent(appLogger, "system", "database.degraded", "database", "", "", "", "", true, "")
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
			writeAuditEvent(appLogger, "system", "database.recovered", "database", "", "", "", "", true, "")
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
		mirrorState := dualDB.Mirror.SetTransitionHandler(reportMirrorTransition)
		switch mirrorState {
		case "degraded":
			reportMirrorTransition("connected", "degraded", errors.New("remote database unavailable"))
		case "maintenance":
			reportMirrorTransition("connected", "maintenance", errors.New("remote database unavailable"))
		}
		dualDB.Mirror.SetConflictHandler(func(table, key, localUpdatedAt, remoteUpdatedAt string) {
			writeAuditEvent(appLogger, "system", "database.sync_conflict", table, "row_key="+key+"; local_updated_at="+localUpdatedAt, "remote_updated_at="+remoteUpdatedAt, "", "", false, "remote row changed")
		})
	}
	if dualDB.Mirror == nil {
		recoverySchedule := strings.TrimSpace(cfg.Server.Maintenance.SelfHealing.RetryInterval)
		recoveryDelay, err := config.ParseDuration(recoverySchedule)
		if err != nil || recoveryDelay <= 0 {
			recoverySchedule = "30s"
			recoveryDelay = 30 * time.Second
		}
		addScheduledTaskWithSchedule("database_self_healing", recoverySchedule, func() error {
			stores := []*database.Store{dualDB.GetServerStore(), dualDB.GetUsersStore()}
			var maintenanceSince time.Time
			inMaintenance := false
			for _, store := range stores {
				if store == nil || !store.InMaintenance() {
					continue
				}
				inMaintenance = true
				started := store.MaintenanceSince()
				if !started.IsZero() && (maintenanceSince.IsZero() || started.Before(maintenanceSince)) {
					maintenanceSince = started
				}
			}
			if !inMaintenance {
				return nil
			}
			if localMaintenanceAlertActive.CompareAndSwap(false, true) {
				if maintenanceSince.IsZero() {
					maintenanceSince = time.Now().UTC()
				}
				dualDB.BeginRecovery(maintenanceSince)
				localMaintenanceStartedAt.Store(maintenanceSince.Unix())
				writeAuditEvent(appLogger, "system", "server.maintenance_entered", "server", "reason=database_connection", maintenanceSince.Format(time.RFC3339), "", "", true, "")
				if cfg.Server.Maintenance.Notify.OnEnter {
					recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
					if recipient == "" {
						appLogger.Error("Maintenance started; no operator contact is configured")
					} else if err := sendMaintenanceContactEmail(smtpService, recipient, "maintenance_entered", map[string]any{
						"reason": "database_connection", "since": maintenanceSince.Format(time.RFC3339),
					}); err != nil {
						appLogger.Error("Failed to send maintenance entry notification")
					}
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			_, err := dualDB.TryLocalRecovery(ctx, recoveryDelay, cfg.Server.Maintenance.SelfHealing.MaxAttempts)
			if err != nil {
				log.Printf("WARN: local database self-healing attempt failed")
			}
			status := dualDB.RecoveryStatus()
			if status.Exhausted && selfHealingExhaustionReported.CompareAndSwap(false, true) {
				writeAuditEvent(appLogger, "system", "server.self_healing_exhausted", "database", "reason=database_connection", fmt.Sprintf("attempts=%d", status.Attempts), "", "", false, "")
				recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
				if recipient == "" {
					appLogger.Error("Self-healing exhausted; no operator contact is configured")
				} else if err := sendMaintenanceContactEmail(smtpService, recipient, "self_healing_exhausted", map[string]any{
					"reason": "database_connection", "attempts": status.Attempts,
					"since": status.Since.Format(time.RFC3339),
				}); err != nil {
					appLogger.Error("Failed to send self-healing exhaustion notification")
				}
			}
			stillInMaintenance := false
			for _, store := range stores {
				stillInMaintenance = stillInMaintenance || store != nil && store.InMaintenance()
			}
			if !stillInMaintenance && localMaintenanceAlertActive.CompareAndSwap(true, false) {
				since := time.Unix(localMaintenanceStartedAt.Swap(0), 0).UTC()
				duration := time.Since(since).Round(time.Second).String()
				writeAuditEvent(appLogger, "system", "server.maintenance_exited", "server", "duration="+duration, "recovery=self_healing", "", "", true, "")
				selfHealingExhaustionReported.Store(false)
				if cfg.Server.Maintenance.Notify.OnExit {
					recipient := strings.TrimSpace(cfg.Server.Contact.Admin.Email)
					if recipient == "" {
						appLogger.Error("Maintenance ended; no operator contact is configured")
					} else if err := sendMaintenanceContactEmail(smtpService, recipient, "maintenance_recovered", map[string]any{
						"reason": "database_connection", "recovery_cause": "self_healing",
						"recovered_at": time.Now().UTC().Format(time.RFC3339), "status": "recovered",
					}); err != nil {
						appLogger.Error("Failed to send maintenance recovery notification")
					}
				}
			}
			return nil
		})
	}
	if err := relayUpdateEvents(dirPaths.Data, appLogger, smtpService, dualDB.GetUsersStore(), notificationService); err != nil {
		appLogger.Error("Failed to deliver update transaction events: %v", err)
	}

	// Create WebUI notification API handlers (AI.md requirements)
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
	templateHandler := handler.NewNotificationTemplateHandler(dualDB.GetServerStore())
	metricsHandler := handler.NewNotificationMetricsHandler(notificationMetrics)

	// Initialize WebUI Notification Cleanup Scheduler (AI.md requirements)
	notificationCleaner := scheduler.NewNotificationCleaner(notificationService)
	// Daily at 2 AM UTC
	taskScheduler.ScheduleNotificationCleanup(notificationCleaner, "02:00")
	// Daily at 3 AM UTC
	taskScheduler.ScheduleNotificationLimitEnforcement(notificationCleaner, "03:00")

	// Create scheduler handler for task management
	schedulerHandler := handler.NewSchedulerHandler(taskScheduler)

	// Create Tor admin handler
	torAdminHandler := handler.NewTorAdminHandler(torService, dirPaths.Data)
	torAdminHandler.SetNotificationService(notificationService)

	// Create I2P admin handler (AI.md requirements)
	i2pAdminHandler := handler.NewI2PAdminHandler(i2pManager, settingsModel, dirPaths.Data)
	adminNetworkHandler := &handler.AdminNetworkHandler{Tor: torAdminHandler, I2P: i2pAdminHandler, Blocklists: blocklistManager}

	// Create email template handler
	emailTemplateHandler := handler.NewEmailTemplateHandler(filepath.Join(paths.GetConfigDir(), "template"))

	// Create logs handler
	logsHandler := handler.NewLogsHandler(dirPaths.Log)
	loggingHandler := handler.NewLoggingHandler(dirPaths.Log)

	// Create admin settings handlers
	adminUsersHandler := &handler.AdminUsersHandler{ConfigPath: configPath}
	adminAuthHandler := &handler.AdminAuthSettingsHandler{ConfigPath: configPath}
	adminWeatherHandler := &handler.AdminWeatherHandler{ConfigPath: configPath}
	adminNotificationsHandler := &handler.AdminNotificationsHandler{ConfigPath: configPath, UsersDB: database.GetUsersStore()}
	adminGeoIPHandler := &handler.AdminGeoIPHandler{DataDir: dirPaths.Data, Scheduler: taskScheduler}
	adminBlocklistHandler := &handler.AdminBlocklistHandler{Manager: blocklistManager}

	// Create user settings handler (AI.md requirements: Multi-user support)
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

	// Create user public handler (AI.md requirements: Public profiles, avatars)
	userPublicHandler := handler.NewUserPublicHandler(db)

	// AI.md requirements step 8e: the ports were decided before the privilege drop
	httpPortInt, httpsPortInt := startupPorts.HTTP, startupPorts.HTTPS

	// AI.md requirements step 13: a server.yml that has no server.port gets the determined port saved in it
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
	// AI.md requirements: LISTEN env var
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

	// AI.md requirements port rules: which listen ports serve plain HTTP and which serve HTTPS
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
	sslHandler.SetCertificateInfoSource(sslManager.ActiveCertificate)
	sslHandler.SetRenewalFailedNotifier(func(fqdn, errorClass string, expiresAt, nextRetry time.Time) error {
		return publishSSLRenewalFailed(smtpService, dualDB.GetUsersStore(), notificationService, fqdn, errorClass, expiresAt, nextRetry)
	})

	// Create the admin metrics handler over the process registry
	metricsConfigHandler := handler.NewAdminMetricsHandler(prometheus.DefaultGatherer)

	// Create admin web handler (robots.txt, security.txt)
	adminWebHandler := handler.NewAdminWebHandler(db)
	adminWebHandler.SetPageRegistry(pageRegistry)
	adminBrandingHandler := handler.NewAdminBrandingHandler()
	operatorTokenHandler := handler.NewAdminOperatorTokenHandler()
	encryptionKeyHandler := handler.NewAdminEncryptionKeyHandler()

	// AI.md requirements: find a certificate in the lookup order; with none anywhere the server
	// starts on a self-signed one so first run works with zero config, and Let's Encrypt
	// (when enabled) replaces it once the listeners are up
	var tlsConfig *tls.Config
	tlsFQDN := resolvedFQDN
	if securePort > 0 {
		var tlsErr error
		tlsConfig, tlsErr = prepareTLS(sslManager, sslSettings, tlsFQDN)
		if tlsErr != nil {
			// Certificate failure at startup (AI.md requirements: exit code 2 = config-directed path unusable).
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

	// Health check endpoints (AI.md requirements)
	// The health route table also includes the explicit API .txt response.
	// registerHealthRoutes mounts those routes and the optional root alias.
	registerHealthRoutes(routeRegistry, pageRegistry,
		handler.HealthCheck(db, startTime), handler.APIHealthCheck(db, startTime))

	// Metrics endpoints (AI.md requirements) - internal only, per-service bearer tokens
	prometheusMetricsHandler := handler.NewMetricsHandler(cfg.Server.Metrics, dirPaths.Log)
	registerMetricsRoutes(routeRegistry,
		prometheusMetricsHandler.ServeMetricsService,
		prometheusMetricsHandler.ServeGrafanaDashboard,
		prometheusMetricsHandler.ServeLokiStreams)

	// A service with no configured token is disabled; record why once, in the log
	// file only, and never record the token values themselves
	if cfg.Server.Metrics.Enabled && !cfg.Server.Metrics.Auth.AllowUnauthenticated {
		for _, service := range []string{handler.MetricServicePrometheus, handler.MetricServiceGrafana, handler.MetricServiceLoki} {
			if cfg.Server.Metrics.Auth.Tokens[service] == "" {
				appLogger.Server("Metrics service %s disabled: no bearer token configured", service)
			}
		}
	}

	// System and Go runtime metric collection (AI.md requirements)
	var systemCollector *metric.SystemCollector
	if cfg.Server.Metrics.Enabled && (cfg.Server.Metrics.IncludeSystem || cfg.Server.Metrics.IncludeRuntime) {
		systemCollector = metric.NewSystemCollector(dirPaths.Data, metric.DefaultCollectInterval,
			cfg.Server.Metrics.IncludeSystem, cfg.Server.Metrics.IncludeRuntime)
		systemCollector.StartSystemCollector()
	}

	// security.txt endpoint (RFC 9116 - AI.md requirements)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.well.known.security.txt", adminWebHandler.ServeSecurityTxt))
	// Project PGP public key (PART 11); 404 until a keypair exists
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.well.known.pgp.key.asc", handler.ServePGPKey()))
	// AI.md requirements: /.well-known/security.txt is canonical; /security.txt is not served (404)

	// /.well-known/change-password redirect (AI.md requirements)
	// AI.md requirements: signed-in users go to their password settings, everyone else to the reset flow
	changePasswordHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		target := "/server/auth/password/forgot"
		if c, err := r.Cookie(middleware.UserSessionCookieName()); err == nil && c.Value != "" {
			target = "/users/security/password"
		}
		http.Redirect(w, r, target, http.StatusFound)
	})
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.well.known.change.password", changePasswordHandler))
	adminWebHandler.SetChangePasswordHandler(changePasswordHandler)

	// /.well-known/acme-challenge/:token - Let's Encrypt HTTP-01 challenge (AI.md requirements)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.well.known.acme.challenge.token", func(w http.ResponseWriter, r *http.Request) {
		token := chi.URLParam(r, "token")
		keyAuth, ok := service.GetGlobalHTTP01Provider().GetKeyAuth(token)
		if !ok {
			writeText(w, http.StatusNotFound, "")
			return
		}
		writeText(w, http.StatusOK, "%s", keyAuth)
	}))

	// robots.txt endpoint
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.robots.txt", adminWebHandler.ServeRobotsTxt))

	// sitemap.xml endpoint (AI.md requirements: always served, public pages robots.txt allows)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.sitemap.xml", adminWebHandler.ServeSitemap))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.sitemap.shard", adminWebHandler.ServeSitemapShard))

	// feed.xml (Atom 1.0) and rss.xml (RSS 2.0) are always served.
	feedHandler := handler.NewFeedHandler(earthquakeService)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.feed.xml", feedHandler.ServeAtom))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.rss.xml", feedHandler.ServeRSS))

	// favicon.ico endpoint (AI.md requirements: embedded default, customizable)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.favicon.ico", adminWebHandler.ServeFavicon))

	// AI.md requirements "Operator Token": generated once when server.token is absent or empty,
	// persisted through the secret-aware config writer and shown only in this start's banner.
	if cfg.Server.Token == "" && !config.SecretsFileUnreadable() {
		generated, tokenErr := middleware.NewOperatorToken()
		if tokenErr != nil {
			// General startup failure (AI.md requirements: exit code 1).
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

	// Debug routes are declared in the registry even when the runtime debug flag is off.
	var debugRouter chi.Router
	if mode.IsDebugEnabled() {
		debugRouter = chi.NewRouter()
		debugRouter.Use(middleware.RequireOperatorToken())
		r.Mount("/debug", debugRouter)
	}
	debugRegistry := routeRegistry.Subrouter(debugRouter, "/debug", "/debug")
	debugHandlers := handler.NewDebugHandlers(db, r)
	debugHandlers.SetRouteRegistry(routeRegistry)
	debugHandlers.SetCacheManager(cacheManager)
	debugHandlers.SetScheduler(taskScheduler)
	debugHandlers.RegisterDebugRoutes(debugRegistry)
	for _, route := range []serverroute.Route{
		serverroute.MustBind("debug.pprof.index", pprof.Index),
		serverroute.MustBind("debug.pprof.cmdline", redactedPPROFCmdline),
		serverroute.MustBind("debug.pprof.profile", pprof.Profile),
		serverroute.MustBind("debug.pprof.symbol.get", pprof.Symbol),
		serverroute.MustBind("debug.pprof.symbol.post", pprof.Symbol),
		serverroute.MustBind("debug.pprof.trace", pprof.Trace),
		serverroute.MustBind("debug.pprof.allocs", func(w http.ResponseWriter, request *http.Request) { pprof.Handler("allocs").ServeHTTP(w, request) }),
		serverroute.MustBind("debug.pprof.block", func(w http.ResponseWriter, request *http.Request) { pprof.Handler("block").ServeHTTP(w, request) }),
		serverroute.MustBind("debug.pprof.goroutine", func(w http.ResponseWriter, request *http.Request) { pprof.Handler("goroutine").ServeHTTP(w, request) }),
		serverroute.MustBind("debug.pprof.heap", func(w http.ResponseWriter, request *http.Request) { pprof.Handler("heap").ServeHTTP(w, request) }),
		serverroute.MustBind("debug.pprof.mutex", func(w http.ResponseWriter, request *http.Request) { pprof.Handler("mutex").ServeHTTP(w, request) }),
		serverroute.MustBind("debug.pprof.threadcreate", func(w http.ResponseWriter, request *http.Request) {
			pprof.Handler("threadcreate").ServeHTTP(w, request)
		}),
		serverroute.MustBind("debug.vars", func(w http.ResponseWriter, request *http.Request) { redactedExpvarHandler().ServeHTTP(w, request) }),
	} {
		mustAddRoute(debugRegistry, route)
	}
	if mode.IsDebugEnabled() {
		log.Println("INFO: Debug endpoints enabled:")
		log.Println("   GET  /debug/routes  - List all routes")
		log.Println("   GET  /debug/components - Component gallery")
		log.Println("   GET  /debug/config  - Show configuration")
		log.Println("   GET  /debug/memory  - Memory statistics")
		log.Println("   GET  /debug/db      - Database statistics")
		log.Println("   GET  /debug/pprof  - pprof index")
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
	adminSetupRegistry := routeRegistry.Subrouter(adminSetupRoutes, "/server/{admin_path}/setup", "/setup")
	{
		// Every setup step uses a direct POST response so the hidden setup token
		// can be carried forward without a cookie, session, or URL parameter.
		// AI.md: 6 steps: Admin Account → API Token → Server Config → Security → Services → Complete
		registerRenderedPage(adminSetupRegistry, pageRegistry, serverroute.MustBind("setup.page", setupHandler.ShowAdminSetup))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.account.action", setupHandler.CreateAdmin))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.token.verify", setupHandler.VerifySetupTokenAtAdmin))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.token.action", setupHandler.ProcessAPIToken))
		registerRenderedPage(adminSetupRegistry, pageRegistry, serverroute.MustBind("setup.config.page", setupHandler.ShowServerConfig))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.config.action", setupHandler.ProcessServerConfig))
		registerRenderedPage(adminSetupRegistry, pageRegistry, serverroute.MustBind("setup.security.page", setupHandler.ShowSecurity))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.security.action", setupHandler.ProcessSecurity))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.totp.setup", setupHandler.SetupTOTP))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.totp.verify", setupHandler.VerifyTOTP))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.totp.recovery.ack", setupHandler.AcknowledgeTOTPRecoveryKeys))
		registerRenderedPage(adminSetupRegistry, pageRegistry, serverroute.MustBind("setup.services.page", setupHandler.ShowServices))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.services.action", setupHandler.ProcessServices))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.complete", setupHandler.CompleteSetup))
		mustAddRoute(adminSetupRegistry, serverroute.MustBind("setup.recovery", setupHandler.RecoverPrimaryCredentials))
	}

	// Authentication routes (public) - AI.md requirements
	// This middleware reads live config so enabling user accounts takes effect after reload.
	multiUserOnly := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !config.IsMultiUserEnabled() {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.login", authHandler.ShowLoginPage))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.login", wrapRouteHandler(authHandler.HandleLogin, middleware.LoginRateLimitMiddleware())))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.password.change.required", authHandler.ShowPasswordChangeRequired))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.password.change.required", wrapRouteHandler(authHandler.ChangeRequiredPassword, middleware.PasswordResetRateLimitMiddleware())))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.register", wrapRouteHandler(authHandler.ShowRegisterPage, multiUserOnly)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.register", wrapRouteHandler(authHandler.HandleRegister, multiUserOnly)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.activate.token", wrapRouteHandler(authHandler.ShowUserActivation, multiUserOnly)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.activate.token", wrapRouteHandler(authHandler.CompleteUserActivation, multiUserOnly)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.logout", authHandler.HandleLogout))

	// Password reset routes (public)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.password.forgot", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/forgot_password.tmpl", map[string]interface{}{
			"title": "Forgot Password",
		})
	}))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.password.forgot", wrapRouteHandler(authHandler.HandlePasswordForgot, middleware.PasswordResetRateLimitMiddleware())))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.password.reset", authHandler.ShowPasswordReset))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.password.reset", wrapRouteHandler(authHandler.CompletePasswordReset, middleware.PasswordResetRateLimitMiddleware())))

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
		middleware.RenderHTML(w, r, http.StatusOK, "page/verify_email.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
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
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.verify.token", wrapRouteHandler(verifyEmailLink, multiUserOnly)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.verify.token", wrapRouteHandler(consumeEmailVerification, multiUserOnly)))

	// Two-factor authentication routes (public)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.2fa", authHandler.ShowWebTwoFactor))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.2fa", wrapRouteHandler(authHandler.HandleWebTwoFactor, middleware.LoginRateLimitMiddleware())))

	// Passkey authentication routes (public)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.passkey", sharedPasskeyPageHandler(cfg)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.passkey.verify", wrapRouteHandler(passkeyHandler.VerifyPasskeyWeb, middleware.LoginRateLimitMiddleware())))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.passkey.challenge", wrapRouteHandler(passkeyHandler.BeginPasskeyChallenge, middleware.LoginRateLimitMiddleware())))

	// Username recovery routes (public)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.username.forgot", func(w http.ResponseWriter, r *http.Request) {
		handler.NegotiateResponse(w, r, "page/forgot_username.tmpl", map[string]interface{}{
			"title": "Forgot Username",
		})
	}))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.username.forgot", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]interface{}{"message": handler.Translate(r, "success.auth.username_recovery_sent")})
	}))

	// Recovery key usage route (public)
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.recovery.use", wrapRouteHandler(authHandler.HandleWebRecoveryUse, middleware.LoginRateLimitMiddleware())))

	renderServerInvitePage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		payload := map[string]interface{}{
			"title": "Server Admin Invite",
		}
		for key, value := range data {
			payload[key] = value
		}
		middleware.RenderHTML(w, r, status, "page/server_invite.tmpl", handler.PublicTemplateData(r, payload))
	}

	renderUserInvitePage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		payload := map[string]interface{}{
			"title": "User Invite",
		}
		for key, value := range data {
			payload[key] = value
		}
		middleware.RenderHTML(w, r, status, "page/user_invite.tmpl", handler.PublicTemplateData(r, payload))
	}

	// Invite routes (public - token validates)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.invite.server.code", func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		invite, err := adminInviteService.VerifyInvite(chi.URLParam(r, "token"))
		if err != nil {
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "error.not_found"),
				"page":  "error",
			}))
			return
		}

		renderServerInvitePage(w, r, http.StatusOK, map[string]interface{}{
			"code":       invite.Token,
			"email":      "",
			"expires_at": invite.ExpiresAt,
		})
	}))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.invite.server.code", func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		token := chi.URLParam(r, "token")
		invite, err := adminInviteService.VerifyInvite(token)
		if err != nil {
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "error.not_found"),
				"page":  "error",
			}))
			return
		}

		var req struct {
			Username        string
			Email           string
			Password        string
			ConfirmPassword string
		}
		if parseErr := r.ParseForm(); parseErr != nil {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      "",
				"expires_at": invite.ExpiresAt,
				"error":      "Invalid form submission",
			})
			return
		}
		req.Username = strings.TrimSpace(r.FormValue("username"))
		req.Email = util.NormalizeEmail(r.FormValue("email"))
		req.Password = r.FormValue("password")
		req.ConfirmPassword = r.FormValue("confirm_password")
		if len(req.Username) < 3 || util.ValidateEmail(req.Email) != nil || len(req.Password) < 8 || req.ConfirmPassword == "" {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      req.Email,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      "Invalid form submission",
			})
			return
		}
		if req.Password != req.ConfirmPassword {
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      req.Email,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      "Passwords do not match",
			})
			return
		}

		if _, err := adminInviteService.AcceptAnonymousInvite(token, req.Username, req.Email, req.Password); err != nil {
			if _, verifyErr := adminInviteService.VerifyInvite(token); verifyErr != nil {
				middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
					"title": handler.Translate(r, "error.title"),
					"error": handler.Translate(r, "error.not_found"),
					"page":  "error",
				}))
				return
			}
			renderServerInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"email":      req.Email,
				"expires_at": invite.ExpiresAt,
				"username":   req.Username,
				"error":      handler.Translate(r, "errors.invalid_request"),
			})
			return
		}

		http.Redirect(w, r, "/server/auth/login?invite=accepted", http.StatusSeeOther)
	}))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.invite.user.token", wrapRouteHandler(func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		invite, err := userInviteModel.VerifyInvite(chi.URLParam(r, "token"))
		if err != nil {
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "error.not_found"),
				"page":  "error",
			}))
			return
		}

		renderUserInvitePage(w, r, http.StatusOK, map[string]interface{}{
			"code":       invite.Token,
			"username":   invite.Username,
			"email":      invite.Email,
			"role":       invite.Role,
			"expires_at": invite.ExpiresAt,
		})
	}, multiUserOnly)))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.invite.user.token", wrapRouteHandler(func(w http.ResponseWriter, r *http.Request) {
		w, finish := handler.NewAuthResponseFloor(w)
		defer finish()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		token := chi.URLParam(r, "token")
		invite, err := userInviteModel.VerifyInvite(token)
		if err != nil {
			middleware.RenderHTML(w, r, http.StatusNotFound, "page/error.tmpl", handler.PublicTemplateData(r, map[string]interface{}{
				"title": handler.Translate(r, "error.title"),
				"error": handler.Translate(r, "error.not_found"),
				"page":  "error",
			}))
			return
		}

		var req struct {
			Email           string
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
		req.Email = util.NormalizeEmail(r.FormValue("email"))
		req.Password = r.FormValue("password")
		req.ConfirmPassword = r.FormValue("confirm_password")
		if util.ValidateEmail(req.Email) != nil || len(req.Password) < 8 || req.ConfirmPassword == "" {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   invite.Username,
				"email":      req.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Invalid form submission",
			})
			return
		}

		if req.Password != req.ConfirmPassword {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   invite.Username,
				"email":      req.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Passwords do not match",
			})
			return
		}

		verificationRequired := handler.EmailVerificationRequired()
		user, verification, err := userInviteModel.CompleteInvite(token, req.Email, req.Password, verificationRequired)
		if err != nil {
			renderUserInvitePage(w, r, http.StatusBadRequest, map[string]interface{}{
				"code":       token,
				"username":   invite.Username,
				"email":      req.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Unable to accept invite",
			})
			return
		}
		if verification != nil {
			delivered, deliveryErr := handler.DeliverUserInviteVerification(db, r, req.Email, verification)
			if deliveryErr != nil {
				log.Printf("user invite verification delivery fallback failed")
				renderUserInvitePage(w, r, http.StatusInternalServerError, map[string]interface{}{
					"code":       token,
					"username":   invite.Username,
					"email":      req.Email,
					"role":       invite.Role,
					"expires_at": invite.ExpiresAt,
					"error":      "Unable to accept invite",
				})
				return
			}
			if delivered {
				http.Redirect(w, r, "/server/auth/login?verification=pending", http.StatusSeeOther)
				return
			}
			user.EmailVerified = true
			user.AccountStatus = "active"
		}

		sessionModel := &model.SessionModel{Store: db}
		session, err := sessionModel.CreateSession(user.ID, 2592000)
		if err != nil {
			renderUserInvitePage(w, r, http.StatusInternalServerError, map[string]interface{}{
				"code":       token,
				"username":   invite.Username,
				"email":      req.Email,
				"role":       invite.Role,
				"expires_at": invite.ExpiresAt,
				"error":      "Account created but failed to log in",
			})
			return
		}

		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, time.Duration(2592000)*time.Second))

		http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
	}, multiUserOnly)))

	// OIDC authentication routes (public) — per AI.md requirements
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.oidc.provider", oidcAuthHandler.StartLogin))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.oidc.provider.callback", oidcAuthHandler.Callback))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.oidc.backchannel.logout", oidcAuthHandler.BackchannelLogout))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.oidc.start.api", oidcAuthHandler.StartAPILogin))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.oidc.exchange.api", oidcAuthHandler.ExchangeAPILogin))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.saml.provider", samlAuthHandler.StartLogin))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.saml", samlAuthHandler.ShowProviders))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.saml.provider.metadata", samlAuthHandler.Metadata))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.saml.provider.acs", samlAuthHandler.ACS))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.saml.provider.slo", samlAuthHandler.SAMLLogout))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.saml.provider.slo", samlAuthHandler.SAMLLogout))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.get.server.auth.saml.provider.slo.callback", samlAuthHandler.SAMLLogout))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.saml.provider.slo.callback", samlAuthHandler.SAMLLogout))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.external.username", samlAuthHandler.ShowExternalUsername))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.external.username", samlAuthHandler.CompleteExternalUsername))

	// LDAP authentication route (public)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.ldap", ldapAuthHandler.ShowProviders))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("page.auth.get.server.auth.ldap.provider", ldapAuthHandler.ShowProviderLogin))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.ldap.provider", ldapAuthHandler.Login))
	mustAddRoute(routeRegistry, serverroute.MustBind("page.auth.post.server.auth.ldap", ldapAuthHandler.Login))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.ldap.list.api", ldapAuthHandler.ListProvidersAPI))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.ldap.login.api", ldapAuthHandler.Login))
	mustAddRoute(routeRegistry, serverroute.MustBind("auth.ldap.exchange.api", ldapAuthHandler.ExchangeAPILogin))

	// User routes (require authentication) - per AI.md requirements: /users/ is plural
	usersRoutes := chi.NewRouter()
	usersRoutes.Use(middleware.RequireAuth(db))
	usersRoutes.Use(middleware.BlockAdminFromUserRoutes())
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("user.page.data.request.status", privacyRequestHandler.ShowStatusCapabilityPage))
	mustAddRoute(routeRegistry, serverroute.MustBind("user.action.data.request.status", privacyRequestHandler.ConsumeStatusCapability))
	r.Mount("/users", usersRoutes)
	usersRouteRegistry := routeRegistry.Subrouter(usersRoutes, "/users", "/users")
	{
		// /users is the current user's profile; the dashboard has its own route.
		profilePage := func(w http.ResponseWriter, r *http.Request) {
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
		}
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users", profilePage))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.get.users.profile", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/users", http.StatusMovedPermanently)
		}))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.profile", authHandler.UpdateProfileForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.profile.password", userPublicHandler.ChangePasswordForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.profile.notifications", notificationAPIHandler.UpdateUserNotificationPreferencesForm))
		// /users/dashboard -> user dashboard
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.dashboard", dashboardHandler.ShowDashboard))

		// User settings pages per AI.md requirements
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.settings", userSettingsHandler.ShowAccountSettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings", userSettingsHandler.PostAccountSettings))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.settings.privacy", userSettingsHandler.ShowPrivacySettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.settings.privacy", userSettingsHandler.PostPrivacySettings))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.settings.notifications", userSettingsHandler.ShowNotificationSettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings.notifications", userSettingsHandler.PostNotificationSettings))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.settings.appearance", userSettingsHandler.ShowAppearanceSettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.settings.appearance", userSettingsHandler.PostAppearanceSettings))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.settings.email", userSettingsHandler.ShowEmailSettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings.email.account", userPublicHandler.ChangeAccountEmailForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings.email.notification", userPublicHandler.ChangeNotificationEmail))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings.email.notification.remove", userPublicHandler.RemoveNotificationEmail))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.settings.email.use-account", userPublicHandler.UseAccountEmailForNotifications))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.consents", userConsentHandler.ShowConsentPage))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.consents", userConsentHandler.UpdateConsentForm))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.data.export", privacyRequestHandler.ShowExportPage))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.download.data.export", privacyRequestHandler.DownloadExport))
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.data.request", privacyRequestHandler.ShowRequestStatusPage))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.data.export", privacyRequestHandler.RequestExportForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.data.delete", privacyRequestHandler.RequestDeletionForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.data.delete.cancel", privacyRequestHandler.CancelDeletionForm))
		// /users/tokens per AI.md requirements spec (separate from settings)
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.tokens", userSettingsHandler.ShowTokensSettings))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.tokens", userSettingsHandler.CreateToken))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.tokens.token.id.delete", userSettingsHandler.RevokeToken))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("auto.page.post.users.tokens.token.id.rotate", userSettingsHandler.RotateToken))

		// /users/notifications - per AI.md requirements: notifications page
		registerRenderedPage(usersRouteRegistry, pageRegistry, serverroute.MustBind("user.page.notifications", notificationHandler.ShowNotificationsPage))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.notifications.read", notificationHandler.MarkAsReadForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.notifications.read-all", notificationHandler.MarkAllAsReadForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.action.notifications.clear", notificationHandler.ClearAllForm))
		mustAddRoute(usersRouteRegistry, serverroute.MustBind("user.notification.websocket", notificationAPIHandler.HandleSameOriginWebSocketConnection))
	}

	// Admin setup token verification route (public - before auth check)
	// AI.md: Step 2: User navigates to /server/administration → Step 3: User enters setup token

	// Admin routes (require admin role + stricter rate limiting)
	// AI.md: Admin panel at /server/{admin_path} (configurable, default: "admin")
	logAdminInviteAudit := func(r *http.Request, event string, details map[string]interface{}) {
		logger, err := service.NewAuditLogger(dirPaths.Log)
		if err != nil {
			appLogger.Error("Failed to open audit log for admin invite action")
			return
		}
		if err := logger.LogSuccess(event, "admin", "admin", strconv.FormatInt(handler.AdminID(r), 10), util.TrustedGetClientIP(r), details); err != nil {
			appLogger.Error("Failed to write admin invite audit event")
		}
		if err := logger.Close(); err != nil {
			appLogger.Error("Failed to close audit log after admin invite action")
		}
	}
	adminManagementService := service.NewAdminManagementService(adminAccountsDB, database.GetServerStore(), func(event service.AuditEvent) error {
		logger, err := service.NewAuditLogger(dirPaths.Log)
		if err != nil {
			return fmt.Errorf("open admin audit log: %w", err)
		}
		logErr := logger.Log(event)
		closeErr := logger.Close()
		if logErr != nil {
			return fmt.Errorf("write admin audit event: %w", logErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close admin audit log: %w", closeErr)
		}
		return nil
	})
	adminManagementHandler := handler.NewAdminsHandler()
	adminManagementHandler.SetManagementService(adminManagementService)
	adminRoutes := chi.NewRouter()
	adminRoutes.Use(middleware.StrictRateLimitMiddleware())
	// AI.md: Show setup token entry at /admin when no admin exists
	adminRoutes.Use(middleware.SetupTokenRequired(cfg))
	adminRoutes.Use(middleware.RequireAdminAuth())
	// Log all admin actions
	adminRoutes.Use(middleware.AuditLogger(db))
	r.Mount("/server/"+cfg.GetAdminPath(), adminRoutes)
	adminWebRegistry := routeRegistry.Subrouter(adminRoutes, "/server/{admin_path}", "/server/"+cfg.GetAdminPath())
	{
		// /{admin_path} -> admin dashboard (root level)
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.dashboard", dashboardHandler.ShowAdminPanel))
		// AI.md requirements: every server-management page lives under /{admin_path}/
		// and the admin's own account lives under /{admin_path}/{admin_username}/
		adminSelfRoutes := chi.NewRouter()
		adminSelfRoutes.Use(handler.RequireAdminSelf())
		adminRoutes.Mount("/{admin_username}", adminSelfRoutes)
		adminSelfRegistry := routeRegistry.Subrouter(adminSelfRoutes, "/server/{admin_path}/{admin_username}", "/server/"+cfg.GetAdminPath()+"/{admin_username}")

		// AI.md requirements header spec: global search over settings, logs and the
		// other data the admin panel manages
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.search", handler.AdminSearchPage))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.settings", adminHandler.ShowSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.settings", adminHandler.SaveSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.settings.cache", handler.UpdateCacheConfig))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.web", adminWebHandler.ShowWebSettings))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.web.robots", adminWebHandler.ShowRobotsSettings))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.web.security", adminWebHandler.ShowSecuritySettings))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.web.well-known", adminWebHandler.ShowWellKnownSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.web", adminWebHandler.UpdateWebSettingsForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.url", adminWebHandler.ShowURLDetection))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.url", adminWebHandler.SaveURLDetectionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.web.robots", adminWebHandler.UpdateRobotsTxt))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.web.feeds", adminWebHandler.UpdateFeedSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.web.cors", adminWebHandler.UpdateCORSSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.web.security", adminWebHandler.UpdateSecurityTxt))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.users", adminHandler.ShowUsersPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users", adminHandler.CreateUserForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.email", func(w http.ResponseWriter, r *http.Request) {
			readSetting := func(key, fallback string) string {
				if value, exists, err := config.ReadSetting(key); err == nil && exists {
					return fmt.Sprint(value)
				}
				return fallback
			}
			adminEmail := ""
			if adminValue, ok := reqctx.GetValue(r.Context(), "admin"); ok {
				if admin, ok := adminValue.(*model.Admin); ok {
					adminEmail = admin.Email
				}
			}
			fromEmail := readSetting("notify.email.from_email", "")
			fromName := readSetting("notify.email.from_name", "")
			smtpTLS := readSetting("notify.email.smtp_tls", "auto")
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_email.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":             "Email Settings - Admin",
				"page":              "email",
				"breadcrumb":        "Email",
				"flash":             handler.TakeFlash(w, r),
				"smtp_enabled":      smtpService.IsEnabled(),
				"smtp_host":         readSetting("notify.email.smtp_host", ""),
				"smtp_port":         readSetting("notify.email.smtp_port", "587"),
				"smtp_username":     readSetting("notify.email.smtp_username", ""),
				"smtp_from_address": fromEmail,
				"smtp_from_name":    fromName,
				"smtp_tls":          smtpTLS,
				"admin_email":       adminEmail,
			}))
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email", handler.SaveEmailForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.test", handler.TestSMTPEmailForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.autodetect", handler.AutoDetectSMTPForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.database", func(w http.ResponseWriter, r *http.Request) {
			readSetting := func(key, fallback string) string {
				if value, exists, err := config.ReadSetting(key); err == nil && exists {
					return fmt.Sprint(value)
				}
				return fallback
			}
			databaseDriver := readSetting("db.driver", "sqlite")
			currentDatabaseDriver := databaseDriver
			databaseURL := readSetting("db.url", "")
			if secretURL, err := config.ReadSecret("db.url"); err == nil && secretURL != "" {
				databaseURL = secretURL
			}
			databaseStatus := "admin.database.status.unavailable"
			if db := database.GetServerStore(); db != nil {
				if activeDriver := db.Dialect(); activeDriver != "" {
					currentDatabaseDriver = activeDriver
				}
				if err := db.Probe(context.Background()); err == nil {
					databaseStatus = "admin.database.status.connected"
				} else {
					databaseStatus = "admin.database.status.failed"
				}
			}
			cacheStatus := "admin.database.status.disabled"
			cacheType := "none"
			if cacheManager != nil {
				cacheType = cacheManager.BackendType()
				if cacheManager.IsEnabled() {
					cacheStatus = "admin.database.status.connected"
					if err := cacheManager.Ping(); err != nil {
						cacheStatus = "admin.database.status.failed"
					}
				}
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_database.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":                   "Database & Cache - Admin",
				"page":                    "database",
				"breadcrumb":              "Database",
				"flash":                   handler.TakeFlash(w, r),
				"database_driver":         databaseDriver,
				"database_current_driver": currentDatabaseDriver,
				"database_url":            handler.SafeDatabaseURL(databaseURL),
				"database_host":           readSetting("db.host", ""),
				"database_port":           readSetting("db.port", ""),
				"database_name":           readSetting("db.name", ""),
				"database_username":       readSetting("db.user", ""),
				"database_sslmode":        readSetting("db.tls.mode", ""),
				"database_pool_size":      readSetting("db.pool.max_open", "25"),
				"database_status":         databaseStatus,
				"cache_status":            cacheStatus,
				"cache_type":              cacheType,
			}))
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.database", handler.SaveDatabaseForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.database.action", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "maintenance_scheduler", taskScheduler)
			handler.DatabaseActionForm(w, r.WithContext(ctx))
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.database.test", handler.TestDatabaseConfigForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.info", handler.ShowAdminSystemInfo))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.info.gc", handler.RunAdminGarbageCollection))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.info.reload", handler.ReloadAdminConfigurationForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.info", handler.ExportAdminSystemInfo))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.page.info.routes", func(w http.ResponseWriter, r *http.Request) {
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
		}))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security", operatorTokenHandler.ShowSecurityPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.settings", handler.ShowAdminSecuritySettingsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.settings", handler.SaveAdminSecuritySettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.operator-token.regenerate", operatorTokenHandler.RegenerateOperatorToken))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.encryption", encryptionKeyHandler.ShowEncryptionPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.secrets.rotate", encryptionKeyHandler.RotateSecret))

		// Coordinated-disclosure pipeline (AI.md requirements): reports, policy, hall of fame, PGP keypair
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.reports", handler.ShowSecurityReports))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.reports.tracking", handler.ShowSecurityReport))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.reports.tracking", handler.UpdateSecurityReport))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.policy", handler.ShowSecurityPolicyEditor))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.policy", handler.UpdateSecurityPolicy))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.policy.reset", handler.ResetSecurityPolicyForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.thanks", handler.ShowSecurityThanksEditor))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.thanks", handler.UpdateSecurityThanks))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.keypair", handler.ShowSecurityKeypair))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.security.keypair.public", handler.DownloadSecurityPublicKey))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.generate", handler.SecurityKeypairAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.publish", handler.SecurityKeypairAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.rotate", handler.SecurityKeypairAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.export", handler.SecurityKeypairAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.import", handler.SecurityKeypairAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.keypair.delete", handler.SecurityKeypairAction))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.tokens", handler.ShowAdminTokensPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.tokens.revoke", handler.RevokeOwnAdminTokenForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.tokens.rotate", adminHandler.RotateOwnAdminTokenForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.logs", logsHandler.ShowLogsPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.logs.type", logsHandler.ShowLogsPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.logs.settings", loggingHandler.ShowSettingsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.logs.settings", loggingHandler.SaveSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.logs.test-format", loggingHandler.TestFormatForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.logs.security.fail2ban", loggingHandler.ShowFail2banPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.logs.security.fail2ban", loggingHandler.GenerateFail2ban))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.logs.type.export", loggingHandler.ExportLog))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.logs.type", logsHandler.DownloadLogs))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.logs", logsHandler.DownloadLogs))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.logs.clear", logsHandler.ClearLogsForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.logs.audit", logsHandler.ShowAuditPage))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance", handler.ShowAdminCompliance))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.standards", handler.SaveComplianceStandardForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.report", handler.GenerateComplianceReportForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance.report.report.id", handler.GetComplianceReport))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance.breaches", handler.ShowAdminComplianceBreaches))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches", handler.CreateComplianceBreach))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance.breaches.breach.id.investigate", handler.ShowAdminComplianceInvestigate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance.breaches.breach.id.report", handler.ReportAdminBreach))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.compliance.breaches.breach.id", handler.ShowAdminComplianceBreach))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches.breach.id", handler.PatchComplianceBreach))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches.breach.id.investigate", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches.breach.id.contain", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches.breach.id.notify", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.compliance.breaches.breach.id.resolve", handler.ApplyComplianceBreachAction))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.scheduler", schedulerHandler.ShowPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.scheduler", schedulerHandler.SubmitPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.scheduler.task", schedulerHandler.ShowTaskPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.scheduler.task", schedulerHandler.SubmitTaskForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.scheduler.task.run", schedulerHandler.SubmitTaskAction("run")))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.scheduler.task.enable", schedulerHandler.SubmitTaskAction("enable")))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.scheduler.task.disable", schedulerHandler.SubmitTaskAction("disable")))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.ssl", sslHandler.ShowAdminPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl", sslHandler.UpdateSSLSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl.revoke", sslHandler.RevokeCertificate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl.renew", sslHandler.RenewCertificate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl.auto-renew", sslHandler.StartAutoRenewal))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl.obtain", sslHandler.ObtainCertificate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.ssl.dns-credentials", sslHandler.SaveDNSCredentials))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.backup", handler.ShowBackupAdminPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.encryption", handler.SaveBackupEncryptionPassword))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.settings", handler.SaveBackupSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.password.remove", handler.RemoveBackupEncryptionPassword))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.create", handler.CreateBackup))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.test", handler.TestBackupForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.restore", handler.RestoreBackupForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.backup.delete", handler.DeleteBackupForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.metrics", handler.ShowAdminMetricsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.metrics", handler.SaveMetricsForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.network", adminNetworkHandler.ShowAdminNetworkPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network", adminNetworkHandler.SaveAdminNetworkForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.privacy", handler.ShowAdminPrivacyPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.privacy", handler.SaveAdminPrivacyForm))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.network.tor", func(w http.ResponseWriter, r *http.Request) {
			vanityStatus := torAdminHandler.GetVanityGenerationStatus()
			vanityCandidates := torAdminHandler.GetVanityCandidates()
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_tor.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":            "Tor Hidden Service - Admin",
				"page":             "tor",
				"breadcrumb":       "Tor Hidden Service",
				"TorStatus":        torAdminHandler.GetServiceStatus(),
				"TorConfig":        cfg.Server.Tor,
				"VanityStatus":     vanityStatus,
				"VanityCandidates": vanityCandidates,
				"flash":            handler.TakeFlash(w, r),
			}))
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.regenerate", torAdminHandler.Regenerate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor", torAdminHandler.UpdateSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.validate", torAdminHandler.ValidateConfig))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.restart", torAdminHandler.RestartForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.vanity.generate", torAdminHandler.GenerateVanity))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.vanity.cancel", torAdminHandler.CancelVanity))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.vanity.apply", torAdminHandler.ApplyVanity))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.tor.import", torAdminHandler.ImportKeys))

		// AI.md requirements: I2P eepsite settings, opt-in and disabled by default
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.network.i2p", i2pAdminHandler.ShowI2PSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.i2p", i2pAdminHandler.UpdateSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.i2p.validate", i2pAdminHandler.ValidateI2PConfig))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.i2p.regenerate", i2pAdminHandler.Regenerate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.i2p.restart", i2pAdminHandler.Restart))

		// AI.md requirements: the sidebar's open/closed sections persist server-side
		// in an allow-listed HttpOnly cookie; this is the JS enhancement only.
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.settings.nav-state", handler.UpdateAdminNavState))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.notifications.channels", func(w http.ResponseWriter, r *http.Request) {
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
		}))

		// AI.md requirements: the same mutations the token-auth API exposes are
		// reachable as form posts so the panel works with JavaScript disabled.
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.notifications.channels", channelHandler.UpdateChannel))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.notifications.channels.enable", channelHandler.EnableChannel))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.notifications.channels.disable", channelHandler.DisableChannel))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.notifications.channels.test", channelHandler.TestChannel))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.notifications.templates", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "template_editor.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title":      handler.Translate(r, "admin.templates.title"),
				"page":       "templates",
				"breadcrumb": handler.Translate(r, "admin.templates.breadcrumb"),
				"flash":      handler.TakeFlash(w, r),
			}))
		}))

		renderEmailTemplateEditor := func(w http.ResponseWriter, r *http.Request) {
			// AI.md requirements: the editor renders every template server-side and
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
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.email.templates", renderEmailTemplateEditor))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.email.templates.name", renderEmailTemplateEditor))

		// Email template actions use the same named resource paths as their API
		// mirrors; each form submits its current unsaved editor content.
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.templates.name", emailTemplateHandler.UpdateTemplate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.templates.name.preview", emailTemplateHandler.PreviewTemplate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.templates.name.test", emailTemplateHandler.TestTemplate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.email.templates.name.reset", emailTemplateHandler.ResetTemplate))

		// Admin settings sub-panels (already under /server/)
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.users.settings", adminUsersHandler.ShowUserSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.settings", adminUsersHandler.UpdateUserSettingsForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.settings.weather", adminWeatherHandler.ShowWeatherSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.settings.weather", adminWeatherHandler.UpdateWeatherSettingsForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.notifications", adminNotificationsHandler.ShowNotificationSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.notifications", adminNotificationsHandler.UpdateNotificationSettingsForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.contact", handler.ShowAdminContactNotifications))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.contact", handler.SaveAdminContactNotifications))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.contact.test", handler.TestAdminContactWebhooks))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.network.geoip", adminGeoIPHandler.ShowGeoIPSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.geoip", adminGeoIPHandler.UpdateGeoIPSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.geoip.update", adminGeoIPHandler.TriggerGeoIPUpdateForm))

		// AI.md requirements: the admin's own account pages
		// /{admin_path}/{admin_username}/profile - Admin's own profile
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.profile", adminEmailProfileHandler.ShowPage))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.update", adminEmailProfileHandler.UpdateForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.password", handler.ChangeAdminProfilePasswordForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.token", func(w http.ResponseWriter, r *http.Request) {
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
			credential := []byte(r.PostForm.Get("credential"))
			if proofErr := handler.VerifyAdminCredentialProof(r, adminAccountsDB, currentAdmin, password, r.PostForm.Get("totp_code"), r.PostForm.Get("challenge_id"), credential); proofErr != nil {
				handler.SetFlash(w, r, "error", "errors.admin.admins.failed_to_verify_password")
				http.Redirect(w, r, "/server/"+cfg.GetAdminPath()+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
				return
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
		}))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.token.existing", handler.AdoptAdminProfileTokenForm))
		adminPGPFormHandler := handler.AdminPGPKeyHandler{DB: database.GetUsersStore()}
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.pgp", adminPGPFormHandler.SaveForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.profile.pgp.remove", adminPGPFormHandler.RemoveForm))
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.security", adminTOTPHandler.ShowSecurityPage))
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.security.sessions", adminTOTPHandler.ShowSecurityPage))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.session.revoke", handler.RevokeAdminSecuritySessionForm))
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.admin.username.profile.security.totp.setup", adminTOTPHandler.ShowSecurityPage))
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.security.passkey.setup", adminPasskeyHandler.ShowSetupPage))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.passkey.setup.action", adminPasskeyHandler.SetupPasskey))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.passkey.register", adminPasskeyHandler.RegisterPasskeyWeb))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.passkey.rename", adminPasskeyHandler.RenamePasskeyWeb))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.passkey.delete", adminPasskeyHandler.DeletePasskeyWeb))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.totp.setup.action", adminTOTPHandler.SetupTOTP))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.totp.verify", adminTOTPHandler.VerifyTOTP))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.recovery.ack", adminPasskeyHandler.AcknowledgeRecoveryKeys))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("auto.page.post.server.admin.path.admin.username.profile.security.reauthenticate.passkey.challenge", adminPasskeyHandler.BeginReauthenticationChallenge))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.totp.recovery", adminTOTPHandler.RegenerateRecoveryKeys))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.security.totp.disable", adminTOTPHandler.DisableTOTP))

		// /{admin_path}/{admin_username}/preferences - Admin preferences
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.preferences", func(w http.ResponseWriter, r *http.Request) {
			preferences, err := loadAdminAppearancePreferences(adminAccountsDB, handler.AdminID(r))
			if err != nil {
				handler.InternalErrorCause(w, r, "load admin appearance preferences", err)
				return
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_preferences.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Admin Preferences",
				"page":  "preferences", "Preferences": preferences, "flash": handler.TakeFlash(w, r),
			}))
		}))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.preferences.update", func(w http.ResponseWriter, r *http.Request) {
			saveAdminAppearancePreferencesForm(w, r, adminAccountsDB)
		}))

		// /{admin_path}/{admin_username}/notifications - Admin notifications page
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.notifications", adminNotificationsHandler.ShowNotificationSettings))
		registerRenderedPage(adminSelfRegistry, pageRegistry, serverroute.MustBind("admin.self.notifications.preferences", adminNotificationsHandler.ShowNotificationSettings))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.notifications.ws", notificationAPIHandler.HandleSameOriginWebSocketConnection))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.notifications.preferences.update", adminNotificationsHandler.SaveAdminPreferencesForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.notifications.clear", notificationAPIHandler.ClearAdminNotificationsForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.notifications.read-all", notificationAPIHandler.MarkAllAdminNotificationsReadForm))
		mustAddRoute(adminSelfRegistry, serverroute.MustBind("admin.self.notifications.read", notificationAPIHandler.MarkAdminNotificationReadForm))

		// Additional management pages per spec
		// /{admin_path}/branding - Branding & SEO
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.branding", adminBrandingHandler.Show))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.branding", adminBrandingHandler.Update))

		// /{admin_path}/pages - Standard pages (about, privacy, contact)
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.pages", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_pages.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Standard Pages - Admin",
				"page":  "server-pages",
			}))
		}))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.pages.page", handler.ShowContentPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.pages.page", handler.SaveContentPageForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.pages.page.delete", handler.ResetContentPageForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.pages.page.preview", handler.PreviewContentPageForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.announcements", handler.ShowAnnouncementsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.announcements", handler.SaveAnnouncementsForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.footer", handler.ShowFooterPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.footer", handler.SaveFooterForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.tracking", handler.ShowAdminTrackingPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.tracking", handler.SaveAdminTrackingForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.tracking.test", handler.TestAdminTrackingForm))

		// /{admin_path}/users/roles - Regular-user role definitions
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.users.roles", handler.ShowAdminRolesPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.users.roles.id", handler.ShowAdminRoleDetailPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.roles", handler.CreateAdminRoleForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.roles.id", handler.UpdateAdminRoleForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.roles.id.delete", handler.DeleteAdminRoleForm))

		// /{admin_path}/security/auth - Authentication config
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.auth", adminAuthHandler.ShowAuthSettings))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.oidc", adminAuthHandler.ShowIdentityProviderList))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.ldap", adminAuthHandler.ShowIdentityProviderList))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.oidc.new", adminAuthHandler.ShowIdentityProviderForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.ldap.new", adminAuthHandler.ShowIdentityProviderForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.oidc.provider", adminAuthHandler.ShowIdentityProviderForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.admin.path.security.auth.ldap.provider", adminAuthHandler.ShowIdentityProviderForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.auth.saml", adminAuthHandler.ShowIdentityProviderList))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.auth.saml.new", adminAuthHandler.ShowIdentityProviderForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.auth.saml.provider", adminAuthHandler.ShowIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.auth", adminAuthHandler.UpdateAuthSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.oidc.new", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.ldap.new", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.saml.new", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.oidc.provider", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.ldap.provider", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.saml.provider", adminAuthHandler.SaveIdentityProviderForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.oidc.provider.enabled", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.ldap.provider.enabled", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.saml.provider.enabled", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.oidc.provider.test", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.ldap.provider.test", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.oidc.provider.remove", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("auto.page.post.server.admin.path.security.auth.ldap.provider.remove", adminAuthHandler.IdentityProviderActionForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.auth.saml.delete", adminAuthHandler.DeleteSAMLProvider))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.auth.saml.test", adminAuthHandler.TestSAMLProvider))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.auth.saml.certificate.regenerate", adminAuthHandler.RegenerateSAMLSPCertificate))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.security.auth.saml.metadata", adminAuthHandler.SAMLProviderMetadataAPI))

		// /{admin_path}/admins - Current admin, aggregate count, and own invites.
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.admins", handler.ShowServerAdminsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.admins.manage", adminManagementHandler.ManageAdminForm))

		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.admins.invite", func(w http.ResponseWriter, r *http.Request) {
			failInvite := func(status int) {
				handler.RenderServerAdminsFormError(w, r, status, "flash.admin_invite_create_failed")
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
				failInvite(http.StatusBadRequest)
				return
			}
			if err := r.ParseForm(); err != nil {
				failInvite(http.StatusBadRequest)
				return
			}
			if !middleware.ValidateCSRFRequest(r) {
				failInvite(http.StatusForbidden)
				return
			}
			for name := range r.PostForm {
				if name != "csrf_token" && name != "expires_at" && name != "max_uses" {
					failInvite(http.StatusBadRequest)
					return
				}
			}
			expiresAt := time.Now().UTC().Add(7 * 24 * time.Hour)
			if rawExpiry := strings.TrimSpace(r.PostFormValue("expires_at")); rawExpiry != "" {
				parsed, err := time.Parse(time.RFC3339, rawExpiry)
				if err != nil {
					failInvite(http.StatusBadRequest)
					return
				}
				_, offset := parsed.Zone()
				if offset != 0 || !parsed.After(time.Now()) {
					failInvite(http.StatusBadRequest)
					return
				}
				expiresAt = parsed.UTC()
			}
			maxUses := 1
			if rawMaxUses := strings.TrimSpace(r.PostFormValue("max_uses")); rawMaxUses != "" {
				parsed, err := strconv.Atoi(rawMaxUses)
				if err != nil || parsed < 0 || parsed > 100 {
					failInvite(http.StatusBadRequest)
					return
				}
				maxUses = parsed
			}
			invite, err := adminInviteService.CreateAnonymousInvite(handler.AdminID(r), expiresAt, maxUses)
			if err != nil {
				failInvite(http.StatusInternalServerError)
				return
			}
			inviteURL := util.BuildURL(r, "/server/auth/invite/server/"+invite.Token)
			if !handler.RenderServerAdminInviteResult(w, r, inviteURL) {
				if _, revokeErr := (&model.AdminInviteModel{Store: database.GetUsersStore()}).RevokeOwnedInvite(handler.AdminID(r), invite.ID); revokeErr != nil {
					log.Printf("WARNING: could not revoke administrator invite after its result page could not be rendered")
				}
				return
			}
			logAdminInviteAudit(r, "admin.invite.created", map[string]interface{}{"invite_id": invite.ID, "max_uses": invite.MaxUses, "expires_at": invite.ExpiresAt})
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.admins.invite.revoke", func(w http.ResponseWriter, r *http.Request) {
			revokeFailed := func(status int) {
				handler.RenderServerAdminsFormError(w, r, status, "flash.admin_invite_revoke_failed")
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
				revokeFailed(http.StatusBadRequest)
				return
			}
			if err := r.ParseForm(); err != nil {
				revokeFailed(http.StatusBadRequest)
				return
			}
			if !middleware.ValidateCSRFRequest(r) {
				revokeFailed(http.StatusForbidden)
				return
			}
			for name := range r.PostForm {
				if name != "csrf_token" {
					revokeFailed(http.StatusBadRequest)
					return
				}
			}
			id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
			if err != nil {
				revokeFailed(http.StatusNotFound)
				return
			}
			revoked, err := (&model.AdminInviteModel{Store: database.GetUsersStore()}).RevokeOwnedInvite(handler.AdminID(r), id)
			if err != nil || !revoked {
				revokeFailed(http.StatusInternalServerError)
				return
			}
			logAdminInviteAudit(r, "admin.invite.revoked", map[string]interface{}{"invite_id": id})
			handler.SetFlash(w, r, "success", "success.admin.invites.revoked")
			http.Redirect(w, r, util.OriginRelativePathForRequest(r, "/server/"+cfg.GetAdminPath()+"/admins"), http.StatusSeeOther)
		}))

		renderAdminUserInvitesPage := func(w http.ResponseWriter, r *http.Request, status int, data map[string]interface{}) {
			invites, err := userInviteModel.ListInvites()
			if err != nil {
				middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
					"title":   "User Invites",
					"message": handler.Translate(r, "errors.admin.admins.failed_to_fetch_invites"),
				}))
				return
			}
			roles, err := (&model.RoleModel{Store: db}).List()
			if err != nil {
				middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
					"title":   "User Invites",
					"message": handler.Translate(r, "errors.admin.roles.failed_to_fetch"),
				}))
				return
			}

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
					"username":   invite.Username,
					"role":       invite.Role,
					"expires_at": invite.ExpiresAt,
					"used_at":    invite.UsedAt,
					"status":     statusLabel,
				})
			}

			payload := map[string]interface{}{
				"title":             "User Invites - Admin",
				"page":              "users-invites",
				"invites":           inviteRows,
				"roles":             roles,
				"invite_expiration": userInviteExpirationOption(),
				"form":              map[string]string{"Username": "", "Role": "user", "ExpiresIn": userInviteExpirationOption(), "ExpiresAt": ""},
			}
			for key, value := range data {
				payload[key] = value
			}
			if status < http.StatusBadRequest {
				if inviteURL := handler.TakeAdminSecretView(w, r, handler.AdminID(r), adminUserInviteViewCookie); inviteURL != "" {
					w.Header().Set("Cache-Control", "no-store")
					w.Header().Set("Referrer-Policy", "no-referrer")
					payload["invite_url"] = inviteURL
				}
			}

			middleware.RenderHTML(w, r, status, "admin/admin_user_invites.tmpl", handler.AdminTemplateData(r, payload))
		}

		// /{admin_path}/users/invites - User invites
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.users.invites", func(w http.ResponseWriter, r *http.Request) {
			renderAdminUserInvitesPage(w, r, http.StatusOK, map[string]interface{}{})
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.invites", func(w http.ResponseWriter, r *http.Request) {
			failInvite := func(status int, form map[string]string) {
				renderAdminUserInvitesPage(w, r, status, map[string]interface{}{"form": form, "form_error": "flash.user_invite_create_failed"})
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			var req struct {
				Username  string
				Role      string
				ExpiresIn string
				ExpiresAt string
			}
			req.Role = "user"
			req.ExpiresIn = userInviteExpirationOption()
			formValues := func() map[string]string {
				return map[string]string{
					"Username":  req.Username,
					"Role":      req.Role,
					"ExpiresIn": req.ExpiresIn,
					"ExpiresAt": req.ExpiresAt,
				}
			}
			if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
				failInvite(http.StatusBadRequest, formValues())
				return
			}
			if parseErr := r.ParseForm(); parseErr != nil {
				failInvite(http.StatusBadRequest, formValues())
				return
			}
			if !middleware.ValidateCSRFRequest(r) {
				failInvite(http.StatusForbidden, formValues())
				return
			}
			req.Username = strings.TrimSpace(r.PostForm.Get("username"))
			if _, ok := r.PostForm["role"]; ok {
				req.Role = strings.TrimSpace(r.PostForm.Get("role"))
			}
			req.ExpiresIn = strings.TrimSpace(r.PostForm.Get("expires_in"))
			req.ExpiresAt = strings.TrimSpace(r.PostForm.Get("expires_at"))
			if req.ExpiresIn == "" && req.ExpiresAt == "" {
				req.ExpiresIn = userInviteExpirationOption()
			}
			for name := range r.PostForm {
				if name != "csrf_token" && name != "username" && name != "role" && name != "expires_in" && name != "expires_at" {
					failInvite(http.StatusBadRequest, formValues())
					return
				}
			}
			if req.ExpiresIn != "" && req.ExpiresAt != "" {
				failInvite(http.StatusUnprocessableEntity, formValues())
				return
			}
			if req.Username == "" || len(req.Username) < 3 {
				failInvite(http.StatusUnprocessableEntity, formValues())
				return
			}

			username := util.NormalizeUsername(req.Username)
			if err := util.ValidateUsername(username); err != nil {
				failInvite(http.StatusUnprocessableEntity, formValues())
				return
			}

			var existingUserID int64
			lookupErr := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect,
				"SELECT id FROM users WHERE username = ?", username).Scan(&existingUserID)
			if lookupErr == nil {
				failInvite(http.StatusConflict, formValues())
				return
			}
			if lookupErr != sql.ErrNoRows {
				failInvite(http.StatusInternalServerError, formValues())
				return
			}

			role := strings.TrimSpace(req.Role)
			if role == "" {
				role = "user"
			}

			now := time.Now().UTC()
			expiresAt := now.Add(config.GetUserInviteExpiration())
			if req.ExpiresIn != "" {
				duration, ok := handler.UserInviteExpirationDuration(req.ExpiresIn)
				if !ok {
					failInvite(http.StatusUnprocessableEntity, formValues())
					return
				}
				expiresAt = now.Add(duration)
			}
			if req.ExpiresAt != "" {
				parsed, parseErr := time.Parse(time.RFC3339, req.ExpiresAt)
				if parseErr != nil {
					failInvite(http.StatusUnprocessableEntity, formValues())
					return
				}
				expiresAt = parsed.UTC()
			}
			if !handler.IsValidUserInviteExpiration(expiresAt, now) {
				failInvite(http.StatusUnprocessableEntity, formValues())
				return
			}
			viewID, viewErr := handler.NewAdminSecretViewID()
			if viewErr != nil {
				failInvite(http.StatusInternalServerError, formValues())
				return
			}

			invite, err := userInviteModel.CreateAdminInviteUntil(username, role, expiresAt, handler.AdminID(r))
			if err != nil {
				failInvite(http.StatusUnprocessableEntity, formValues())
				return
			}

			handler.StoreAdminSecretView(w, r, handler.AdminID(r), adminUserInviteViewCookie, viewID, buildUserInviteURL(r, invite.Token))
			handler.SetFlash(w, r, "success", "success.admin.invites.created")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
		}))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.users.invites.revoke", func(w http.ResponseWriter, r *http.Request) {
			pageURL := util.OriginRelativePathForRequest(r, "/server/"+cfg.GetAdminPath()+"/users/invites")
			revokeFailed := func(status int) {
				renderAdminUserInvitesPage(w, r, status, map[string]interface{}{"form_error": "flash.settings_save_failed"})
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
			if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != "application/x-www-form-urlencoded" {
				revokeFailed(http.StatusBadRequest)
				return
			}
			if err := r.ParseForm(); err != nil {
				revokeFailed(http.StatusBadRequest)
				return
			}
			if !middleware.ValidateCSRFRequest(r) {
				revokeFailed(http.StatusForbidden)
				return
			}
			for name := range r.PostForm {
				if name != "csrf_token" {
					revokeFailed(http.StatusBadRequest)
					return
				}
			}
			id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
			if err != nil || id <= 0 {
				revokeFailed(http.StatusNotFound)
				return
			}
			if err := userInviteModel.RevokeInvite(id); err != nil {
				revokeFailed(http.StatusInternalServerError)
				return
			}
			handler.SetFlash(w, r, "success", "flash.settings_saved")
			http.Redirect(w, r, pageURL, http.StatusSeeOther)
		}))

		// /{admin_path}/moderation/users - User moderation.
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.moderation.users", handler.ShowAdminModerationPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.moderation.users.id", handler.ShowAdminModerationUserPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.delete", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.disable", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.enable", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.sessions.revoke", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.role", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.password.reset", handler.AdminModerationUserAction))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.moderation.users.id.2fa.disable", handler.AdminModerationUserAction))

		// /{admin_path}/security/ratelimit - Rate limiting config
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.ratelimit", handler.ShowAdminRateLimitPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.ratelimit", handler.UpdateRateLimitConfig))

		// /{admin_path}/security/firewall - IP allow/block lists
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.firewall", handler.ShowFirewall))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.blocked-ips", handler.ShowAdminBlockedIPsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.download.security.blocked-ips.export", handler.ExportIPBlocks))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.blocked-ips.ip", handler.ShowAdminBlockedIPsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips", handler.CreateIPBlock))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips.ip.delete", handler.DeleteIPBlock))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips.ip.extend", handler.UpdateIPBlock))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips.ip.permanent", handler.UpdateIPBlock))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips.bulk", handler.BulkUnblockIPBlocks))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.blocked-ips.expired.delete", handler.PurgeExpiredIPBlocks))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.allowlist", handler.AddAllowlist))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.allowlist.check", handler.CheckAllowlistForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.allowlist.id.delete", handler.RemoveAllowlist))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.allowlist", handler.ShowAdminAllowlistPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.security.locked-accounts", handler.ShowLockedAccountsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.security.locked-accounts.unlock", handler.UnlockAccountForm))

		// /{admin_path}/network/blocklists - IP/domain blocklists
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.network.blocklists", adminBlocklistHandler.ShowBlocklists))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists", adminBlocklistHandler.SaveSettingsForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists.update", adminBlocklistHandler.UpdateAllForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists.update.id", adminBlocklistHandler.UpdateSourceForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists.source.create", adminBlocklistHandler.CreateSourceForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists.source.update", adminBlocklistHandler.PatchSourceForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.network.blocklists.source.delete", adminBlocklistHandler.DeleteSourceForm))

		// /{admin_path}/maintenance - Maintenance mode
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.maintenance", func(w http.ResponseWriter, r *http.Request) {
			if middleware.IsMaintenanceDashboardRequest(r) {
				data := handler.MaintenanceDashboardData(r)
				data["lang"] = config.ResolveLanguage(cfg)
				data["maintenance_shell"] = true
				data["server"] = map[string]string{"Title": cfg.Server.Branding.Title}
				middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "admin/maintenance_shell.tmpl", data)
				return
			}
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_maintenance.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Maintenance Mode - Admin",
				"page":  "server-maintenance",
			}))
		}))

		// /{admin_path}/updates - Software updates
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.updates", handler.ShowUpdateSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.updates", handler.UpdateSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.updates.dismiss", handler.DismissUpdateForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.updates.apply", handler.ApplyUpdateForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.updates.check", handler.CheckUpdateForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.restart", handler.RestartServerForm))

		// /{admin_path}/nodes - cluster node management and node-local settings.
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes", handler.ShowClusterNodesPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes.settings", handler.ShowClusterNodeSettingsPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.settings", handler.UpdateClusterNodeSettings))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.settings.api-key", handler.UpdateClusterAPIKeyForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.settings.api-key.remove", handler.RemoveClusterAPIKeyForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes.node", handler.ShowClusterNodeDetailPage))

		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes.add", handler.ShowClusterAddPage))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes.add.join", handler.ShowClusterAddPage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.add.enable", handler.EnableClusterMode))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.add.join", handler.JoinExistingClusterForm))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.add", handler.GenerateClusterJoinTokenForm))
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.nodes.remove", handler.ShowClusterRemovePage))
		mustAddRoute(adminWebRegistry, serverroute.MustBind("admin.action.nodes.remove", handler.LeaveClusterForm))

		// /{admin_path}/pages/help - Admin help & documentation.
		// AI.md requirements: everything except the admin's own account lives under
		// /server/{admin_path}/*, so help sits with the other pages.
		registerRenderedPage(adminWebRegistry, pageRegistry, serverroute.MustBind("admin.page.help", func(w http.ResponseWriter, r *http.Request) {
			middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_help.tmpl", handler.AdminTemplateData(r, map[string]interface{}{
				"title": "Help - Admin",
				"page":  "help",
			}))
		}))
	}
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.notifications", wrapRouteHandler(notificationHandler.ShowNotificationsPage, middleware.RequireAuth(db))))

	// User security settings page (per AI.md requirements: /users/ is plural)
	userSecurityMiddleware := []func(http.Handler) http.Handler{middleware.RequireAuth(db), middleware.BlockAdminFromUserRoutes()}
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security", wrapRouteHandler(twoFAHandler.ShowSecurityPage, userSecurityMiddleware...)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security.sessions", wrapRouteHandler(userSettingsHandler.ShowSessionsPage, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.sessions.session.id.revoke", wrapRouteHandler(userSettingsHandler.RevokeSessionForm, userSecurityMiddleware...)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security.recovery", wrapRouteHandler(twoFAHandler.ShowSecurityPage, userSecurityMiddleware...)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security.passkeys", wrapRouteHandler(twoFAHandler.ShowSecurityPage, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.passkeys.passkey.id.revoke", wrapRouteHandler(twoFAHandler.RevokeUserPasskey, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.passkeys.registration.start", wrapRouteHandler(passkeyHandler.StartPasskeyRegistration, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.passkeys.registration.complete", wrapRouteHandler(passkeyHandler.CompletePasskeyRegistration, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.recovery.keys.ack", wrapRouteHandler(passkeyHandler.AcknowledgeRecoveryKeys, userSecurityMiddleware...)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security.password", wrapRouteHandler(twoFAHandler.ShowSecurityPage, userSecurityMiddleware...)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.security.2fa", wrapRouteHandler(twoFAHandler.ShowTwoFactorSetupForm, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.2fa.start", wrapRouteHandler(twoFAHandler.StartTwoFactorSetupForm, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.2fa.verify", wrapRouteHandler(twoFAHandler.EnableTwoFactorForm, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.2fa.disable", wrapRouteHandler(twoFAHandler.DisableTwoFactorForm, userSecurityMiddleware...)))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.security.recovery.regenerate", wrapRouteHandler(twoFAHandler.RegenerateRecoveryKeysForm, userSecurityMiddleware...)))

	// Removed - moved to adminRoutes group above

	// Location management pages
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.locations.new", wrapRouteHandler(locationHandler.ShowAddLocationPage, middleware.RequireAuth(db))))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.locations.new", wrapRouteHandler(locationHandler.CreateLocationForm, middleware.RequireAuth(db))))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.users.locations.id.edit", wrapRouteHandler(locationHandler.ShowEditLocationPage, middleware.RequireAuth(db))))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.users.locations.id.edit", wrapRouteHandler(locationHandler.UpdateLocationForm, middleware.RequireAuth(db))))

	// API routes - all API endpoints under /api/{api_version}
	// AI.md: API version prefix is configurable (default: "v1")
	apiV1 := chi.NewRouter()
	r.Mount(cfg.GetAPIPath(), apiV1)
	apiRegistry := routeRegistry.Subrouter(apiV1, "/api/{api_version}", cfg.GetAPIPath())
	mcpServer := mcp.NewServer(r, cfg, database.GetServerStore(), Version)
	mcpServer.SetRouteRegistry(routeRegistry)
	mcpServer.SetAuthMiddleware(middleware.TokenAuthMiddleware(database.GetServerStore(), database.GetUsersStore()))
	adminWebHandler.SetLLMSHandler(mcpServer)
	mcpEndpoint := http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		request = request.Clone(request.Context())
		request.Header = request.Header.Clone()
		request.Header.Del("Cookie")
		mcpServer.ServeHTTP(w, request)
	})
	mustAddRoute(apiRegistry, serverroute.MustBind("mcp.api", mcpEndpoint))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public", handler.ReceivePublicReport))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.default", handler.ReceivePublicReportType("default")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.nel", handler.ReceivePublicReportType("nel")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.csp", handler.ReceivePublicReportType("csp")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.deprecation", handler.ReceivePublicReportType("deprecation")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.intervention", handler.ReceivePublicReportType("intervention")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.crash", handler.ReceivePublicReportType("crash")))
	mustAddRoute(apiRegistry, serverroute.MustBind("report.public.error", handler.ReceivePublicReportType("error")))
	mcpHelp := mcpHelpSource{server: mcpServer}
	mustAddRoute(apiRegistry, serverroute.MustBind("help.mcp.api", handler.GetMCPHelpAPI(cfg, mcpHelp)))
	registerRenderedPage(routeRegistry, helpPages, serverroute.MustBind("help.mcp.page", handler.ShowMCPHelpPage(cfg, mcpHelp)))
	mustAddRoute(routeRegistry, serverroute.MustBind("mcp.api.alias", mcpEndpoint))
	mustAddRoute(routeRegistry, serverroute.MustBind("mcp.root.alias", mcpEndpoint))
	themePrefsHandler := handler.NewPreferencesHandler(db)
	themePrefsHandler.SetPageRegistry(pageRegistry)
	for _, route := range []serverroute.Route{
		serverroute.MustBind("preferences.api.get", themePrefsHandler.ExportCurrentPreferences),
		serverroute.MustBind("preferences.api.update", themePrefsHandler.SavePreferences),
		serverroute.MustBind("preferences.api.sync", themePrefsHandler.ExportPreferences),
		serverroute.MustBind("preferences.api.import", themePrefsHandler.ImportPreferences),
	} {
		mustAddRoute(apiRegistry, route)
	}

	// Weather API routes (optional auth + API rate limiting)
	weatherAPI := chi.NewRouter()
	weatherAPI.Use(middleware.OptionalAuth(db))
	weatherAPI.Use(middleware.UserAPIActivity(db))
	weatherAPI.Use(middleware.APIRateLimitMiddleware())
	apiV1.Mount("/", weatherAPI)
	weatherRegistry := routeRegistry.Subrouter(weatherAPI, "/api/{api_version}", cfg.GetAPIPath())
	registerAPIRoot(routeRegistry, cfg, Version, cliBinaryDirectory(cfg.Server.CLI.BinaryDownload.Dir, dirPaths.Data))
	{
		// Weather endpoints per AI.md requirements
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.current", apiHandler.GetWeather))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.location", apiHandler.GetWeatherByLocation))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.forecast", apiHandler.GetForecast))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.locations", apiHandler.GetLocation))

		// Backwards compatibility - old paths (deprecated)
		mustAddRoute(weatherRegistry, serverroute.MustBind("forecast.list", apiHandler.GetForecast))
		mustAddRoute(weatherRegistry, serverroute.MustBind("forecast.location", apiHandler.GetForecastByLocation))

		// Additional endpoints
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.ip", apiHandler.GetIP))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.docs", apiHandler.GetDocsJSON))
		mustAddRoute(weatherRegistry, serverroute.MustBind("earthquake.list", earthquakeHandler.HandleEarthquakeAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("earthquake.by-id", earthquakeHandler.HandleEarthquakeByIDAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("alerts.severe", severeWeatherHandler.HandleSevereWeatherAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("alerts.by-id", severeWeatherHandler.HandleAlertByIDAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("moon.data", moonHandler.HandleMoonAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("moon.calendar", moonHandler.HandleMoonCalendarAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("moon.sun", moonHandler.HandleSunAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.history", apiHandler.GetHistoricalWeather))

		// CLI client compatibility aliases (IDEA.md endpoints)
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.alerts.alias", severeWeatherHandler.HandleSevereWeatherAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.moon.alias", moonHandler.HandleMoonAPI))
		mustAddRoute(weatherRegistry, serverroute.MustBind("weather.history.alias", apiHandler.GetHistoricalWeather))

	}

	// Public blocklist endpoint (no auth required)
	mustAddRoute(apiRegistry, serverroute.MustBind("blocklist.api", func(w http.ResponseWriter, r *http.Request) {
		handler.RespondNegotiatedData(w, r, http.StatusOK, serverroute.PublicBlocklistResponse{
			Blocklist: util.UsernameBlocklist,
			Count:     util.GetBlocklistSize(),
			Public:    util.IsBlocklistPublic(),
			Note:      "These usernames are reserved and cannot be used for registration. The blocklist does not apply to the first user (admin setup).",
		})
	}))

	// Public server API endpoints (AI.md requirements: every web page has corresponding API)
	for _, route := range []serverroute.Route{
		serverroute.MustBind("server.about.api", handler.GetAboutAPI(db, cfg)),
		serverroute.MustBind("server.privacy.api", handler.GetPrivacyAPI(db, cfg)),
		serverroute.MustBind("help.api", handler.GetHelpAPI(db, cfg, pageRegistry)),
		serverroute.MustBind("server.terms.api", handler.GetTermsAPI(db, cfg)),
		serverroute.MustBind("server.contact.api", handler.GetContactFormAPI(db, cfg)),
		serverroute.MustBind("server.contact.submit.api", handler.HandleContactFormSubmission(db, cfg)),
		serverroute.MustBind("server.dpo.api", handler.GetDPOAPI(cfg)),
		serverroute.MustBind("server.security.api", handler.GetSecurityAPI(cfg)),
		serverroute.MustBind("server.security.policy.api", handler.GetSecurityPolicyAPI()),
		serverroute.MustBind("server.security.thanks.api", handler.GetSecurityThanksAPI()),
	} {
		mustAddRoute(apiRegistry, route)
	}

	// Auth API routes per AI.md requirements
	authAPI := chi.NewRouter()
	apiV1.Mount("/server/auth", authAPI)
	authAPIRegistry := routeRegistry.Subrouter(authAPI, "/api/{api_version}/server/auth", "/server/auth")
	{
		// Public auth endpoints (no auth required)
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.saml", samlAuthHandler.ListAPIProviders))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.saml.provider", samlAuthHandler.StartAPILogin))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.saml.provider.metadata", samlAuthHandler.Metadata))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.saml.provider.exchange", samlAuthHandler.ExchangeAPILogin))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.saml.provider.slo", wrapRouteHandler(samlAuthHandler.StartAPISAMLLogout, samlAuthHandler.APIAuthMiddleware)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.check", handler.HandleAuthCheck(database.GetServerStore(), database.GetUsersStore(), cfg)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.register", wrapRouteHandler(authAPIHandler.HandleAPIRegister, multiUserOnly)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.login", authAPIHandler.HandleAPILogin))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.password.change.required", wrapRouteHandler(authAPIHandler.ChangeRequiredPasswordAPI, middleware.TokenAuthMiddleware(database.GetServerStore(), database.GetUsersStore()))))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.2fa", authAPIHandler.HandleAPI2FA))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.passkey.challenge", wrapRouteHandler(passkeyHandler.BeginPasskeyChallenge, middleware.LoginRateLimitMiddleware())))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.passkey.verify", wrapRouteHandler(passkeyHandler.VerifyPasskey, middleware.LoginRateLimitMiddleware())))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.recovery.use", authAPIHandler.HandleAPIRecoveryUse))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.password.forgot", authAPIHandler.HandleAPIPasswordForgot))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.username.forgot", wrapRouteHandler(authAPIHandler.HandleAPIUsernameForgot, middleware.PasswordResetRateLimitMiddleware())))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.password.reset", authAPIHandler.HandleAPIPasswordReset))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.verify", wrapRouteHandler(authAPIHandler.HandleAPIVerifyEmail, multiUserOnly)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.activate.token", wrapRouteHandler(authAPIHandler.ValidateUserActivation, multiUserOnly)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.activate.token", wrapRouteHandler(authAPIHandler.CompleteUserActivation, multiUserOnly)))

		// User invite endpoints (no auth required - token validates)
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.invite.user.token", wrapRouteHandler(authAPIHandler.HandleAPIUserInviteValidate, multiUserOnly)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.invite.user.token", wrapRouteHandler(authAPIHandler.HandleAPIUserInviteComplete, multiUserOnly)))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.get.api.api.version.server.auth.invite.server.token", authAPIHandler.HandleAPIServerInviteValidate))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.invite.server.token", authAPIHandler.HandleAPIServerInviteComplete))

		// Protected auth endpoints (require auth)
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.logout", wrapRouteHandler(authAPIHandler.HandleAPILogout, middleware.RequireAuth(db), middleware.UserAPIActivity(db))))
		mustAddRoute(authAPIRegistry, serverroute.MustBind("auto.auth.post.api.api.version.server.auth.refresh", authAPIHandler.HandleAPIRefresh))
	}

	// Users API routes per AI.md requirements (spec uses /api/v1/users not /api/v1/user)
	usersAPI := chi.NewRouter()
	usersAPI.Use(middleware.UserAPIAuthMiddleware(db, cfg.GetAPIPath()))
	usersAPI.Use(middleware.BlockAdminFromUserRoutes())
	usersAPI.Use(middleware.UserAPIActivity(db))
	apiV1.Mount("/users", usersAPI)
	usersAPIRegistry := routeRegistry.Subrouter(usersAPI, "/api/{api_version}/users", "/users")
	{
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users", authHandler.GetCurrentUser))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users", authHandler.UpdateProfile))

		// User settings API per AI.md requirements
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.settings", userSettingsHandler.GetSettings))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users.settings", userSettingsHandler.UpdateSettings))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.settings.privacy", userSettingsHandler.GetPrivacySettingsAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users.settings.privacy", userSettingsHandler.PatchPrivacySettingsAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.settings.appearance", userSettingsHandler.GetAppearanceSettingsAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users.settings.appearance", userSettingsHandler.PatchAppearanceSettingsAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.consents", userConsentHandler.GetConsentHistory))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users.consents", userConsentHandler.UpdateConsentHistory))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.consents.import", userConsentHandler.ImportCookieConsent))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.reauthenticate", privacyRequestHandler.Reauthenticate))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.reauthenticate.passkey.challenge", privacyRequestHandler.ReauthenticatePasskeyChallenge))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.data.export", privacyRequestHandler.RequestExportAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.data.export.export.id", privacyRequestHandler.DownloadExport))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.data.requests.request.id", privacyRequestHandler.RequestStatusAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.data.delete", privacyRequestHandler.RequestDeletionAPI))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.data.delete.request.id.cancel", privacyRequestHandler.CancelDeletionAPI))

		// User tokens API per AI.md requirements
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.tokens", userSettingsHandler.ListTokens))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.tokens", userSettingsHandler.CreateToken))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.tokens.token.id", userSettingsHandler.GetTokenDetails))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.delete.api.api.version.users.tokens.token.id", userSettingsHandler.RevokeToken))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.tokens.token.id.rotate", userSettingsHandler.RotateToken))

		// Avatar API per AI.md requirements
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.avatar", userPublicHandler.GetCurrentUserAvatar))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.avatar", userPublicHandler.UploadAvatar))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.patch.api.api.version.users.avatar", userPublicHandler.UpdateAvatarSettings))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.delete.api.api.version.users.avatar", userPublicHandler.ResetAvatar))

		// Security endpoints
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.security", twoFAHandler.GetTwoFactorStatus))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.security.2fa", twoFAHandler.GetTwoFactorStatus))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.security.recovery", twoFAHandler.GetTwoFactorStatus))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.2fa.start", twoFAHandler.StartTwoFactorSetup))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.2fa.verify", twoFAHandler.EnableTwoFactor))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.2fa.disable", twoFAHandler.DisableTwoFactor))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.recovery.regenerate", twoFAHandler.RegenerateRecoveryKeys))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.security.passkeys", passkeyHandler.ListPasskeys))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.passkeys.registration.start", passkeyHandler.StartPasskeyRegistration))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.passkeys.registration.complete", passkeyHandler.CompletePasskeyRegistration))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.recovery.keys.ack", passkeyHandler.AcknowledgeRecoveryKeys))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.delete.api.api.version.users.security.passkeys.passkey.id", passkeyHandler.DeletePasskey))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.get.api.api.version.users.security.sessions", userSettingsHandler.ListSessions))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.delete.api.api.version.users.security.sessions.session.id", userSettingsHandler.RevokeSession))

		// Password change per AI.md requirements
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.password", userPublicHandler.ChangePassword))
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("auto.post.api.api.version.users.security.email", userPublicHandler.ChangeEmail))

		// Keep the optional-auth public profile route beside the static user
		// resources so exact settings, token, and avatar paths win routing.
		mustAddRoute(usersAPIRegistry, serverroute.MustBind("users.public.profile", userPublicHandler.GetPublicProfile))

	}

	// Note: 2FA routes already registered under usersAPI (/users/security/2fa/*)

	// Location API routes (require auth)
	// Public location endpoints (no auth required)
	for _, route := range []serverroute.Route{
		serverroute.MustBind("locations.search", locationHandler.SearchLocations),
		serverroute.MustBind("locations.zip", locationHandler.LookupZipCode),
		serverroute.MustBind("locations.coords", locationHandler.LookupCoordinates),
	} {
		mustAddRoute(apiRegistry, route)
	}

	// Protected location endpoints (require auth)
	locationAPI := chi.NewRouter()
	locationAPI.Use(middleware.RequireAuth(db))
	locationAPI.Use(middleware.UserAPIActivity(db))
	locationAPI.Use(middleware.BlockAdminFromUserRoutes())
	apiV1.Mount("/users/locations", locationAPI)
	locationRegistry := routeRegistry.Subrouter(locationAPI, "/api/{api_version}/users/locations", "/users/locations")
	for _, route := range []serverroute.Route{
		serverroute.MustBind("users.locations.list", locationHandler.ListLocations),
		serverroute.MustBind("users.locations.get", locationHandler.GetLocation),
		serverroute.MustBind("users.locations.create", locationHandler.CreateLocation),
		serverroute.MustBind("users.locations.update", locationHandler.UpdateLocation),
		serverroute.MustBind("users.locations.delete", locationHandler.DeleteLocation),
		serverroute.MustBind("users.locations.alerts", locationHandler.ToggleAlerts),
	} {
		mustAddRoute(locationRegistry, route)
	}

	// WebUI Notification API routes - User (per AI.md requirements: /users/ is plural)
	usersNotificationAPI := chi.NewRouter()
	usersNotificationAPI.Use(middleware.RequireAuth(db))
	usersNotificationAPI.Use(middleware.UserAPIActivity(db))
	usersNotificationAPI.Use(middleware.BlockAdminFromUserRoutes())
	apiV1.Mount("/users/notifications", usersNotificationAPI)
	usersNotificationRegistry := routeRegistry.Subrouter(usersNotificationAPI, "/api/{api_version}/users/notifications", "/users/notifications")
	for _, route := range []serverroute.Route{
		serverroute.MustBind("users.notifications.list", notificationAPIHandler.GetUserNotifications),
		serverroute.MustBind("users.notifications.unread", notificationAPIHandler.GetUserUnreadNotifications),
		serverroute.MustBind("users.notifications.count", notificationAPIHandler.GetUserUnreadCount),
		serverroute.MustBind("users.notifications.stats", notificationAPIHandler.GetUserStats),
		serverroute.MustBind("users.notifications.read_one", notificationAPIHandler.MarkUserNotificationRead),
		serverroute.MustBind("users.notifications.patch_one", notificationAPIHandler.MarkUserNotificationRead),
		serverroute.MustBind("users.notifications.read", notificationAPIHandler.MarkAllUserNotificationsRead),
		serverroute.MustBind("users.notifications.read_all", notificationAPIHandler.MarkAllUserNotificationsRead),
		serverroute.MustBind("users.notifications.dismiss", notificationAPIHandler.DismissUserNotification),
		serverroute.MustBind("users.notifications.delete", notificationAPIHandler.DeleteUserNotification),
		serverroute.MustBind("users.notifications.clear", notificationAPIHandler.ClearUserNotifications),
		serverroute.MustBind("users.notifications.ws", notificationAPIHandler.HandleWebSocketConnection),
		serverroute.MustBind("users.notifications.preferences.get", notificationAPIHandler.GetUserPreferences),
		serverroute.MustBind("users.notifications.preferences.update", notificationAPIHandler.UpdateUserPreferences),
	} {
		mustAddRoute(usersNotificationRegistry, route)
	}

	// Admin API routes (require admin role + stricter rate limiting)
	// AI.md: Admin API at /api/{api_version}/server/{admin_path}/
	mustAddRoute(apiRegistry, serverroute.MustBind("cluster.join", cluster.JoinHandler(database.GetServerStore())))
	mustAddRoute(apiRegistry, serverroute.MustBind("cluster.identity", handler.ClusterIdentity))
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
			var activePrimaryCount int
			stateErr := database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect,
				`SELECT COUNT(*) FROM admins WHERE is_super_admin = 1 AND is_active = 1`).Scan(&activePrimaryCount)
			if stateErr != nil {
				handler.InternalError(w, r, handler.Translate(r, "errors.setup.database_error"))
				return
			}
			if activePrimaryCount > 0 && r.URL.Path != "/api/"+cfg.Server.APIVersion+"/server/"+cfg.GetAdminPath()+"/setup/verify" && r.URL.Path != "/api/"+cfg.Server.APIVersion+"/server/"+cfg.GetAdminPath()+"/setup/recovery" {
				handler.RespondError(w, r, http.StatusConflict, "SETUP_STEP_ORDER", handler.Translate(r, "errors.invalid_request"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	setupAPIPrefix := "/server/" + cfg.GetAdminPath() + "/setup"
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.setup", wrapRouteHandler(setupHandler.GetSetupStatus, middleware.StrictRateLimitMiddleware(), setupTokenAuth)))

	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.verify", wrapRouteHandler(setupHandler.VerifySetupToken, middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.account", wrapRouteHandler(handler.SetupAPIAccount(setupHandler.CreateAdmin, setupAPIPrefix+"/token"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.token", wrapRouteHandler(handler.SetupAPIToken(setupHandler.ProcessAPIToken, setupAPIPrefix+"/config"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.config", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.ProcessServerConfig, setupAPIPrefix+"/config", setupAPIPrefix+"/security", "app_name", "domain", "mode"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.security", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.ProcessSecurity, setupAPIPrefix+"/security", setupAPIPrefix+"/services", "backup_password", "confirm_password", "two_factor"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.totp.setup", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.SetupTOTP, setupAPIPrefix+"/totp/setup", setupAPIPrefix+"/totp/verify"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.totp.verify", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.VerifyTOTP, setupAPIPrefix+"/totp/verify", setupAPIPrefix+"/totp/recovery-keys/ack", "code", "totp_code"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.totp.recovery.keys.ack", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.AcknowledgeTOTPRecoveryKeys, setupAPIPrefix+"/totp/recovery-keys/ack", setupAPIPrefix+"/services", "acknowledgement_id", "acknowledged"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.services", wrapRouteHandler(handler.SetupAPIFormStep(setupHandler.ProcessServices, setupAPIPrefix+"/services", setupAPIPrefix+"/complete", "enable_ssl", "enable_letsencrypt", "ssl_domain", "ssl_email"), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.complete", wrapRouteHandler(handler.SetupAPIComplete(setupHandler.CompleteSetup, "/server/"+cfg.GetAdminPath()), middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
	mustAddRoute(apiRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.setup.recovery", wrapRouteHandler(setupHandler.RecoverPrimaryCredentials, middleware.StrictRateLimitMiddleware(), setupTokenAuth)))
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
	adminAPIRegistry := routeRegistry.Subrouter(adminAPI, "/api/{api_version}/server/{admin_path}", cfg.GetAdminAPIPath())
	{
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network", adminNetworkHandler.GetNetworkSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network", adminNetworkHandler.PatchNetworkSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.url.settings", handler.GetURLDetectionSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.url.settings", handler.PatchURLDetectionSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance", handler.GetComplianceStatus))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.standards", handler.GetComplianceStandards))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.compliance.standards", handler.PatchComplianceStandard))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.report", handler.GenerateComplianceReport))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.report.report.id", handler.GetComplianceReport))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.audit", handler.ListComplianceAudit))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.breaches", handler.ListComplianceBreaches))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.breaches", handler.CreateComplianceBreach))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.breaches.breach.id.affected", handler.ComplianceBreachAffected))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.breaches.breach.id.timeline", handler.ComplianceBreachTimeline))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.breaches.breach.id.report", handler.ReportAdminBreach))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.compliance.breaches.breach.id", handler.GetComplianceBreach))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.compliance.breaches.breach.id", handler.PatchComplianceBreach))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.breaches.breach.id.investigate", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.breaches.breach.id.contain", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.breaches.breach.id.notify", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.compliance.breaches.breach.id.resolve", handler.ApplyComplianceBreachAction))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.nodes", handler.ListClusterNodesAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.nodes.settings", handler.GetClusterNodeSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.nodes.settings", handler.UpdateClusterNodeSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.nodes.node", handler.GetClusterNodeAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.nodes.tokens", handler.GenerateClusterJoinTokenAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.nodes.api.key", handler.SetClusterAPIKeyAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.nodes.api.key", handler.RemoveClusterAPIKeyAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.nodes.leave", handler.LeaveClusterAPI))
		adminModel := &model.AdminModel{Store: adminAccountsDB}

		// AI.md requirements: the admin's own account API lives under
		// /api/{api_version}/server/{admin_path}/{admin_username}/
		adminSelfAPI := chi.NewRouter()
		adminSelfAPI.Use(handler.RequireAdminSelfAPI())
		adminAPI.Mount("/{admin_username}", adminSelfAPI)
		adminSelfAPIRegistry := routeRegistry.Subrouter(adminSelfAPI, "/api/{api_version}/server/{admin_path}/{admin_username}", "/{admin_username}")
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
		// Server management API - all under /server/ per spec
		// User management
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.users", wrapRouteHandler(adminHandler.CreateUser, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.users", wrapRouteHandler(adminHandler.ListUsers, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.roles", wrapRouteHandler(handler.AdminListRolesAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.roles", wrapRouteHandler(handler.AdminCreateRoleAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.roles.id", wrapRouteHandler(handler.AdminGetRoleAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.roles.id", wrapRouteHandler(handler.AdminUpdateRoleAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.roles.id", wrapRouteHandler(handler.AdminDeleteRoleAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.users.invites", wrapRouteHandler(adminUserInvitesAPI.List, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.users.invites", wrapRouteHandler(adminUserInvitesAPI.Create, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.users.invites.id", wrapRouteHandler(adminUserInvitesAPI.Get, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.users.invites.id", wrapRouteHandler(adminUserInvitesAPI.Revoke, multiUserOnly)))

		// AI.md requirements header spec: JSON counterpart of the admin global search
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.settings.search", handler.AdminSearchAPI))

		// Settings management
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.settings", adminHandler.ListSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.settings", adminSettingsHandler.UpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.settings.key", adminHandler.GetSetting))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.key", adminHandler.UpdateSetting))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.settings.all", adminSettingsHandler.GetAllSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.bulk", adminSettingsHandler.UpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.reset", adminSettingsHandler.ResetSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.settings.export", adminSettingsHandler.ExportSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.import", adminSettingsHandler.ImportSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.reload", adminSettingsHandler.ReloadConfig))

		// Admin settings sub-endpoints
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.users.settings", adminUsersHandler.UpdateUserSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.cache", handler.UpdateCacheConfig))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.ratelimit", handler.GetRateLimitConfig))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.ratelimit", handler.UpdateRateLimitConfig))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.settings", handler.GetSecuritySettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.settings", handler.PatchSecuritySettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.locked.accounts", handler.ListLockedAccountsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.locked.accounts.kind.id", handler.UnlockAccountAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.reports", handler.ListSecurityReportsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.reports.tracking.id", handler.GetSecurityReportAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.reports.tracking.id", handler.UpdateSecurityReportAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.policy", handler.GetAdminSecurityPolicyAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.security.policy", handler.PutAdminSecurityPolicyAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.policy", handler.DeleteAdminSecurityPolicyAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth", adminAuthHandler.GetAuthSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.auth", adminAuthHandler.PatchAuthSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth", adminAuthHandler.UpdateAuthSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.oidc.providers", adminAuthHandler.ListOIDCProvidersAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.oidc.providers", adminAuthHandler.CreateOIDCProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.oidc.providers.provider", adminAuthHandler.GetOIDCProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.auth.oidc.providers.provider", adminAuthHandler.UpdateOIDCProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.auth.oidc.providers.provider", adminAuthHandler.DeleteOIDCProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.oidc.providers.provider.test", adminAuthHandler.TestOIDCProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.ldap.providers", adminAuthHandler.ListLDAPProvidersAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.ldap.providers", adminAuthHandler.CreateLDAPProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.ldap.providers.provider", adminAuthHandler.GetLDAPProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.auth.ldap.providers.provider", adminAuthHandler.UpdateLDAPProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.auth.ldap.providers.provider", adminAuthHandler.DeleteLDAPProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.ldap.providers.provider.test", adminAuthHandler.TestLDAPProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.moderation.users", wrapRouteHandler(handler.ListModerationUsersAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.moderation.users.id", wrapRouteHandler(handler.GetModerationUserAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.moderation.users.id", wrapRouteHandler(handler.DeleteModerationUserAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.moderation.users.id.disable", wrapRouteHandler(handler.DisableModerationUserAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.moderation.users.id.enable", wrapRouteHandler(handler.EnableModerationUserAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.moderation.users.id.sessions.revoke", wrapRouteHandler(handler.RevokeModerationUserSessionsAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.moderation.users.id.role", wrapRouteHandler(handler.SetModerationUserRoleAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.moderation.users.id.password.reset", wrapRouteHandler(handler.SendModerationUserPasswordResetAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.moderation.users.id.2fa.disable", wrapRouteHandler(handler.DisableModerationUserTOTPAPI, multiUserOnly)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.saml.providers", adminAuthHandler.ListSAMLProvidersAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.saml.providers", adminAuthHandler.CreateSAMLProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.saml.providers.provider", adminAuthHandler.GetSAMLProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.auth.saml.providers.provider", adminAuthHandler.UpdateSAMLProviderAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.auth.saml.providers.provider", adminAuthHandler.DeleteSAMLProvider))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.saml.providers.provider.test", adminAuthHandler.TestSAMLProvider))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.auth.saml.providers.provider.metadata", adminAuthHandler.SAMLProviderMetadataAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.auth.saml.providers.provider.certificate", adminAuthHandler.RegenerateSAMLSPCertificate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.weather", adminWeatherHandler.UpdateWeatherSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.geoip", adminGeoIPHandler.GetGeoIPSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network.geoip", adminGeoIPHandler.PatchGeoIPSettingsAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.geoip.update", adminGeoIPHandler.TriggerGeoIPUpdateAPI))
		blocklistsAPI := chi.NewRouter()
		adminAPI.Mount("/network/blocklists", blocklistsAPI)
		blocklistsAPIRegistry := routeRegistry.Subrouter(blocklistsAPI, "/api/{api_version}/server/{admin_path}/network/blocklists", "/network/blocklists")
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.blocklists", adminBlocklistHandler.Get))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network.blocklists", adminBlocklistHandler.PatchSettings))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.blocklists.sources", adminBlocklistHandler.CreateSource))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network.blocklists.sources.id", adminBlocklistHandler.PatchSource))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.network.blocklists.sources.id", adminBlocklistHandler.DeleteSource))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.blocklists.update", adminBlocklistHandler.UpdateAll))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.blocklists.update.id", adminBlocklistHandler.UpdateSource))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.blocklists.stats", adminBlocklistHandler.Stats))
		mustAddRoute(blocklistsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.blocklists.check.ip", adminBlocklistHandler.CheckIP))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.allowlist", handler.ListAllowlist))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.blocked.ips", handler.ListIPBlocks))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.blocked.ips", handler.CreateIPBlock))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.blocked.ips.bulk", handler.BulkUnblockIPBlocks))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.blocked.ips.export", handler.ExportIPBlocks))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.blocked.ips.expired", handler.PurgeExpiredIPBlocks))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.security.blocked.ips.ip", handler.UpdateIPBlock))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.blocked.ips.ip", handler.GetIPBlock))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.blocked.ips.ip", handler.DeleteIPBlock))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.allowlist", handler.AddAllowlist))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.allowlist.id", handler.RemoveAllowlist))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.allowlist.check.ip", handler.CheckAllowlist))

		// API token management under /server/security/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.tokens", adminHandler.ListOwnAdminTokens))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.security.tokens.id", adminHandler.RevokeOwnAdminToken))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.security.tokens.id.rotate", adminHandler.RotateOwnAdminToken))

		// Audit logs under /server/logs/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.audit.logs", adminHandler.ListAuditLogs))

		// Email settings per spec: /api/{api_version}/{admin_path}/email/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.email", func(w http.ResponseWriter, r *http.Request) {
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"enabled":  settingsModel.GetBool("email.enabled", false),
				"provider": settingsModel.GetString("email.provider", ""),
				"host":     settingsModel.GetString("email.host", ""),
				"port":     settingsModel.GetInt("email.port", 587),
				"from":     settingsModel.GetString("email.from", ""),
			})
		}))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.email", func(w http.ResponseWriter, r *http.Request) {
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
		}))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.email.test", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, map[string]interface{}{
				"ok":      true,
				"message": handler.Translate(r, "success.admin.setup.test_email_unavailable"),
			})
		}))

		// Branding per spec: /api/{api_version}/{admin_path}/branding/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.branding", adminBrandingHandler.Get))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.branding", adminBrandingHandler.Update))

		// Canonical operator content APIs; the config files are authoritative.
		contentAPI := handler.AdminContentAPI{}
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages", contentAPI.ListPages))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages.about", handler.NamedPageHandler("about", "name", contentAPI.GetPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.pages.about", handler.NamedPageHandler("about", "name", contentAPI.PatchPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages.contact", handler.NamedPageHandler("contact", "name", contentAPI.GetPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.pages.contact", handler.NamedPageHandler("contact", "name", contentAPI.PatchPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages.help", handler.NamedPageHandler("help", "name", contentAPI.GetPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.pages.help", handler.NamedPageHandler("help", "name", contentAPI.PatchPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages.privacy", handler.NamedPageHandler("privacy", "name", contentAPI.GetPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.pages.privacy", handler.NamedPageHandler("privacy", "name", contentAPI.PatchPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.pages.terms", handler.NamedPageHandler("terms", "name", contentAPI.GetPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.pages.terms", handler.NamedPageHandler("terms", "name", contentAPI.PatchPage)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.pages.page", contentAPI.DeletePage))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.pages.page.preview", contentAPI.PreviewPage))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.announcements", contentAPI.GetAnnouncements))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.announcements", contentAPI.PatchAnnouncements))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.footer", contentAPI.GetFooter))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.footer", contentAPI.PatchFooter))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.privacy", contentAPI.GetPrivacy))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.privacy", contentAPI.PatchPrivacy))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications", adminNotificationsHandler.GetNotificationSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.notifications", adminNotificationsHandler.UpdateNotificationSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.contact", handler.GetAdminContactSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.contact", handler.PatchAdminContactSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.contact.test", handler.TestAdminContactWebhooksAPI))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.updates", handler.GetUpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.updates", handler.PatchUpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.updates.check", handler.CheckUpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.updates.apply", handler.ApplyUpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.updates.dismiss", handler.DismissUpdateSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.well.known", adminWebHandler.GetWellKnown))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.well.known.preview.name", adminWebHandler.PreviewWellKnown))

		// Web settings per spec: /api/{api_version}/{admin_path}/web/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web", adminWebSettingsAPIHandler(cfg, adminWebHandler)))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.web", func(w http.ResponseWriter, r *http.Request) {
			var settings serverroute.AdminWebSettingsPatchRequest
			if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
			updates := []struct {
				key   string
				value *bool
			}{
				{key: "robots_enabled", value: settings.RobotsTxt},
				{key: "security_enabled", value: settings.SecurityTxt},
			}
			for _, update := range updates {
				if update.value == nil {
					continue
				}
				if err := settingsModel.SetSetting("web."+update.key, fmt.Sprintf("%t", *update.value), "bool"); err != nil {
					handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.core.failed_to_update_setting"), map[string]interface{}{"setting": update.key})
					return
				}
			}
			handler.RespondSuccessData(w, r, serverroute.MessageResponse{Message: handler.Translate(r, "success.admin.setup.web_settings_updated")})
		}))

		// Admin status and health endpoints
		adminServerStatusHandler := handler.AdminServerStatus(db, port, httpsPort, sslManager)
		adminServerStatsHandler := handler.AdminServerStats(db)
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.status", adminServerStatusHandler))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.status.health", adminServerStatusHandler))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.stats", adminServerStatsHandler))

		// Restart confirmation is validated before the graceful shutdown is signalled.
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.restart", handler.RestartServerAPI))

		// Scheduler per spec: /api/{api_version}/{admin_path}/scheduler/
		// Operator-token rotation is an admin-panel-only action and never returns through an API.
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.security.encryption", encryptionKeyHandler.GetEncryptionKey))

		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.scheduler", schedulerHandler.GetAllTasks))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.scheduler.id", schedulerHandler.GetTask))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.scheduler.id.history", schedulerHandler.GetTaskHistory))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.scheduler.id", schedulerHandler.UpdateTask))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.scheduler.id.run", schedulerHandler.TriggerTask))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.scheduler.id.enable", schedulerHandler.EnableTask))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.scheduler.id.disable", schedulerHandler.DisableTask))

		// Notification channel management under /server/{admin_path}/notifications/channels/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels", channelHandler.ListChannels))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels.definitions", channelHandler.GetChannelDefinitions))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels.queue.stats", channelHandler.GetQueueStats))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels.history", channelHandler.GetNotificationHistory))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.channels.initialize", channelHandler.InitializeChannels))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels.type", channelHandler.GetChannel))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.notifications.channels.type", channelHandler.UpdateChannel))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.channels.type.enable", channelHandler.EnableChannel))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.channels.type.disable", channelHandler.DisableChannel))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.channels.type.test", channelHandler.TestChannel))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.channels.type.stats", channelHandler.GetChannelStats))

		// Admin profile per spec: /api/{api_version}/{admin_path}/profile/
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			profile := *admin
			profile.PasswordHash = ""
			profile.APITokenPrefix = ""

			writeJSON(w, http.StatusOK, serverroute.AdminProfileResponse{
				OK: true,
				Profile: serverroute.AdminProfileData{
					ID: profile.ID, Username: profile.Username, Email: profile.Email,
					EmailVerified: profile.EmailVerified, NotificationEmail: profile.NotificationEmail,
					NotificationEmailVerified: profile.NotificationEmailVerified,
					IsSuperAdmin:              profile.IsSuperAdmin, IsActive: profile.IsActive,
					CreatedAt: profile.CreatedAt, UpdatedAt: profile.UpdatedAt,
					LastLoginAt: profile.LastLoginAt, PersonalPGPPublicKey: profile.PersonalPGPPublicKey,
				},
			})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.profile", adminEmailProfileHandler.UpdateAPI))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.password", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			var req serverroute.AdminProfilePasswordRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}

			if req.CurrentPassword == "" {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.core.value_is_required"))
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
			if err := handler.RevokeOtherAdminSessions(r, admin.ID); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_password"))
				return
			}
			if err := handler.RecordAdminPasswordChange(r, admin.ID); err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_password"))
				return
			}

			w.WriteHeader(http.StatusNoContent)
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile.token", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}
			var id int64
			var prefix, scope string
			var createdAt string
			var expiresAt sql.NullString
			err := database.QueryRowContext(r.Context(), adminAccountsDB, database.TimeoutSimpleSelect, `
				SELECT id, token_prefix, scope, created_at, expires_at
				FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'
			`, admin.ID).Scan(&id, &prefix, &scope, &createdAt, &expiresAt)
			if err != nil {
				handler.RespondError(w, r, http.StatusNotFound, "NOT_FOUND", handler.Translate(r, "errors.admin.admins.token_not_found"))
				return
			}
			var expiry *string
			if expiresAt.Valid {
				expiry = &expiresAt.String
			}
			writeJSON(w, http.StatusOK, serverroute.AdminProfileTokenResponse{
				OK:   true,
				Data: serverroute.AdminProfileTokenMetadata{ID: id, Name: "profile", TokenPrefix: prefix, Scope: scope, CreatedAt: createdAt, ExpiresAt: expiry},
			})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.token", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}
			var req serverroute.AdminProfileTokenCreateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			if strings.TrimSpace(req.CurrentPassword) == "" {
				handler.RespondError(w, r, http.StatusBadRequest, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.core.value_is_required"))
				return
			}
			if err := handler.VerifyAdminCredentialProof(r, adminAccountsDB, admin, req.CurrentPassword, req.TOTPCode, req.ChallengeID, req.Credential); err != nil {
				handler.RespondError(w, r, http.StatusUnauthorized, "REAUTHENTICATION_REQUIRED", handler.Translate(r, "errors.admin.admins.failed_to_verify_password"))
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
			writeJSON(w, status, serverroute.AdminProfileTokenCreateResponse{
				OK:   true,
				Data: serverroute.AdminProfileTokenCreateData{ID: tokenID, Token: newToken},
			})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile.sessions", func(w http.ResponseWriter, r *http.Request) {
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

			responseSessions := make([]serverroute.AdminProfileSession, 0, len(sessions))
			for _, session := range sessions {
				responseSessions = append(responseSessions, serverroute.AdminProfileSession{
					ID: session.ID, AdminID: session.AdminID, IPAddress: session.IPAddress,
					UserAgent: session.UserAgent, CreatedAt: session.CreatedAt,
					ExpiresAt: session.ExpiresAt, LastUsedAt: session.LastUsedAt, Source: session.Source,
				})
			}
			writeJSON(w, http.StatusOK, serverroute.AdminProfileSessionsResponse{OK: true, Sessions: responseSessions})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.sessions.logout.all", func(w http.ResponseWriter, r *http.Request) {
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

			writeJSON(w, http.StatusOK, serverroute.AdminProfileMessageResponse{OK: true, Message: handler.Translate(r, "success.auth.logout_all_sessions")})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.preferences", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			prefs, err := loadAdminAppearancePreferences(adminAccountsDB, admin.ID)
			if err != nil {
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_fetch_preferences"))
				return
			}

			writeJSON(w, http.StatusOK, serverroute.AdminAppearancePreferencesResponse{OK: true, Preferences: prefs})
		}))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.preferences", func(w http.ResponseWriter, r *http.Request) {
			admin, ok := getCurrentAdmin(w, r)
			if !ok {
				return
			}

			var req serverroute.AdminAppearancePreferencesPatch
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&req); err != nil {
				handler.RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
				return
			}
			updatedPrefs, err := updateAdminAppearancePreferences(adminAccountsDB, admin.ID, req)
			if err != nil {
				if errors.Is(err, errInvalidAdminAppearancePreferences) {
					handler.RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", handler.Translate(r, "errors.admin.admins.invalid_request_body"))
					return
				}
				handler.RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", handler.Translate(r, "errors.admin.admins.failed_to_update_preferences"))
				return
			}
			writeJSON(w, http.StatusOK, serverroute.AdminAppearancePreferencesUpdateResponse{
				OK: true, Message: handler.Translate(r, "success.auth.preferences_updated"), Preferences: updatedPrefs,
			})
		}))

		// Admin passkeys per AI.md requirements
		// /api/{api_version}/{admin_path}/profile/security/passkeys
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile.security", adminPasskeyHandler.SecurityStatus))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile.security.sessions", handler.ListAdminSecuritySessions))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admin.username.profile.security.sessions.id", handler.RevokeAdminSecuritySession))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.passkey.setup", adminPasskeyHandler.SetupPasskey))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.passkey.register", adminPasskeyHandler.RegisterPasskey))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.profile.security.passkey.id", adminPasskeyHandler.RenamePasskey))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admin.username.profile.security.passkey.id", adminPasskeyHandler.DeletePasskey))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.recovery.keys.ack", adminPasskeyHandler.AcknowledgeRecoveryKeys))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.reauthenticate.passkey.challenge", adminPasskeyHandler.BeginReauthenticationChallenge))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.profile.security.totp", adminTOTPHandler.Status))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.totp.setup", adminTOTPHandler.SetupTOTP))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.totp.verify", adminTOTPHandler.VerifyTOTP))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.totp.recovery.keys", adminTOTPHandler.RegenerateRecoveryKeys))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.profile.security.totp.disable", adminTOTPHandler.DisableTOTP))

		// Server Admin Privacy permits only an aggregate count and actions that
		// target a username the caller already knows.
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admins.count", adminManagementHandler.GetAdminCount))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admins.username", adminManagementHandler.DeleteAdminByUsername))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admins.username.disable", adminManagementHandler.DisableAdminByUsername))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admins.username.enable", adminManagementHandler.EnableAdminByUsername))
		adminInvitesAPI := handler.NewAdminInvitesAPIHandler()
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admins.invites", adminInvitesAPI.List))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admins.invite", adminInvitesAPI.Create))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admins.invites.id", adminInvitesAPI.Revoke))

		// WebUI Notification API routes - Admin (root-level since notifications is a root admin path)
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications", notificationAPIHandler.GetAdminNotifications))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications.ws", notificationAPIHandler.HandleWebSocketConnection))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications.unread", notificationAPIHandler.GetAdminUnreadNotifications))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications.count", notificationAPIHandler.GetAdminUnreadCount))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications.stats", notificationAPIHandler.GetAdminStats))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.notifications.id.read", notificationAPIHandler.MarkAdminNotificationRead))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.notifications.read", notificationAPIHandler.MarkAllAdminNotificationsRead))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.notifications.id.dismiss", notificationAPIHandler.DismissAdminNotification))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admin.username.notifications.id", notificationAPIHandler.DeleteAdminNotification))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.admin.username.notifications", notificationAPIHandler.ClearAdminNotificationsAPI))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.notifications.read.all", notificationAPIHandler.MarkAllAdminNotificationsRead))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.notifications.notification.id.read", notificationAPIHandler.MarkAdminNotificationRead))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.admin.username.notifications.preferences", notificationAPIHandler.GetAdminPreferences))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.admin.username.notifications.preferences", notificationAPIHandler.UpdateAdminPreferences))
		mustAddRoute(adminSelfAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.admin.username.notifications.send", notificationAPIHandler.SendTestNotification))

		// SMTP provider management under /server/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.email.smtp.providers", channelHandler.ListSMTPProviders))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.email.smtp.autodetect", channelHandler.AutoDetectSMTP))

		// Admin panel settings endpoints under /server/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.web", handler.SaveWebSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.security", handler.SaveSecuritySettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.settings.database", handler.SaveDatabaseSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.database.test", handler.TestDatabaseSettings))

		// Database management endpoints under /server/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.database.optimize", handler.OptimizeDatabase))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.database.vacuum", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "maintenance_scheduler", taskScheduler)
			handler.VacuumDatabase(w, r.WithContext(ctx))
		}))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.settings.cache.clear", handler.ClearCache))

		// Backup management per spec: /api/{api_version}/{admin_path}/backup/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup", handler.ListBackups))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.backup", handler.CreateBackup))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup.settings", handler.GetBackupSettings))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup.schedule", handler.GetBackupSchedule))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.backup.schedule", handler.SaveBackupSchedule))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup.stats", handler.BackupStats))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.backup.settings", func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), "scheduler", taskScheduler)
			handler.PatchBackupSettings(w, r.WithContext(ctx))
		}))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.backup.test", handler.TestBackup))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.backup.restore", handler.RestoreBackup))
		// The param is named :filename because that is the value the handlers
		// validate and resolve against the backup directory - a backup has no
		// identifier other than its file name.
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup.id.download", handler.DownloadBackup))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.backup.id", handler.GetBackupDetails))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.backup.id", handler.DeleteBackupByID))

		// Template management under /server/
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.templates", templateHandler.ListTemplates))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.templates.variables", templateHandler.GetTemplateVariables))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.templates.preview", templateHandler.PreviewTemplate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.templates.initialize", templateHandler.InitializeDefaults))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.notifications.templates.id", templateHandler.GetTemplate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.templates", templateHandler.CreateTemplate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.notifications.templates.id", templateHandler.UpdateTemplate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.notifications.templates.id", templateHandler.DeleteTemplate))
		mustAddRoute(adminAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.notifications.templates.id.clone", templateHandler.CloneTemplate))

		// Notification metrics management under /server/

		// Tor hidden service management (AI.md requirements)
		// API per spec: /api/{api_version}/{admin_path}/network/tor/
		torAPI := chi.NewRouter()
		adminAPI.Mount("/network/tor", torAPI)
		torAPIRegistry := routeRegistry.Subrouter(torAPI, "/api/{api_version}/server/{admin_path}/network/tor", "/network/tor")
		{
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.tor", torAdminHandler.GetStatus))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network.tor", torAdminHandler.UpdateSettings))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.validate", torAdminHandler.ValidateConfig))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.restart", torAdminHandler.RestartAPI))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.regenerate", torAdminHandler.Regenerate))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.tor.vanity", torAdminHandler.GetVanityStatus))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.vanity", torAdminHandler.GenerateVanity))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.network.tor.vanity", torAdminHandler.CancelVanity))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.vanity.apply", torAdminHandler.ApplyVanity))
			mustAddRoute(torAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.tor.import", torAdminHandler.ImportKeys))
		}

		// I2P eepsite management (AI.md requirements)
		// API per spec: /api/{api_version}/{admin_path}/network/i2p/
		i2pAPI := chi.NewRouter()
		adminAPI.Mount("/network/i2p", i2pAPI)
		i2pAPIRegistry := routeRegistry.Subrouter(i2pAPI, "/api/{api_version}/server/{admin_path}/network/i2p", "/network/i2p")
		{
			mustAddRoute(i2pAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.network.i2p", i2pAdminHandler.GetStatus))
			mustAddRoute(i2pAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.network.i2p", i2pAdminHandler.UpdateSettings))
			mustAddRoute(i2pAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.i2p.validate", i2pAdminHandler.ValidateI2PConfig))
			mustAddRoute(i2pAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.i2p.regenerate", i2pAdminHandler.Regenerate))
			mustAddRoute(i2pAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.network.i2p.restart", i2pAdminHandler.Restart))
		}

		// Web settings per spec: /api/{api_version}/{admin_path}/web/
		webAPI := chi.NewRouter()
		adminAPI.Mount("/web", webAPI)
		webAPIRegistry := routeRegistry.Subrouter(webAPI, "/api/{api_version}/server/{admin_path}/web", "/web")
		{
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.robots", adminWebHandler.GetRobotsTxt))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.web.robots", adminWebHandler.UpdateRobotsTxt))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.web.feeds", adminWebHandler.UpdateFeedSettings))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.cors", adminWebHandler.GetCORSSettings))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.web.cors", adminWebHandler.UpdateCORSSettings))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.robots.preview", adminWebHandler.PreviewRobotsTxt))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.security", adminWebHandler.GetSecurityTxt))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.web.security", adminWebHandler.UpdateSecurityTxt))
			mustAddRoute(webAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.web.security.preview", adminWebHandler.PreviewSecurityTxt))
		}

		// Email templates per spec: /api/{api_version}/{admin_path}/email/templates/
		emailTemplateAPI := chi.NewRouter()
		adminAPI.Mount("/email/templates", emailTemplateAPI)
		emailTemplateAPIRegistry := routeRegistry.Subrouter(emailTemplateAPI, "/api/{api_version}/server/{admin_path}/email/templates", "/email/templates")
		{
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.email.templates", emailTemplateHandler.ListTemplates))
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.email.templates.name", emailTemplateHandler.GetTemplate))
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.put.api.api.version.server.admin.path.email.templates.name", emailTemplateHandler.UpdateTemplate))
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.email.templates.name.reset", emailTemplateHandler.ResetTemplate))
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.email.templates.name.preview", emailTemplateHandler.PreviewTemplate))
			mustAddRoute(emailTemplateAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.email.templates.name.test", emailTemplateHandler.TestTemplate))
		}

		// System logs management (already under /server/logs)
		logsAPI := chi.NewRouter()
		adminAPI.Mount("/logs", logsAPI)
		logsAPIRegistry := routeRegistry.Subrouter(logsAPI, "/api/{api_version}/server/{admin_path}/logs", "/logs")
		{
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs", logsHandler.ListLogFiles))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.settings", loggingHandler.GetSettings))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.logs.settings", loggingHandler.UpdateSettings))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.security.fail2ban", loggingHandler.GenerateFail2ban))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.logs.test.format", loggingHandler.TestFormat))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.type", logsHandler.GetLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.type.export", loggingHandler.ExportLog))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.logs.type", logsHandler.DeleteLogType))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.type.download", logsHandler.DownloadLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.audit", logsHandler.GetAuditLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.audit.download", logsHandler.DownloadAuditLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.logs.audit.search", logsHandler.SearchAuditLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.audit.stats", logsHandler.GetAuditStats))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.stats", logsHandler.GetLogStats))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.archives", logsHandler.ListArchivedLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.logs.stream", logsHandler.StreamLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.logs.rotate", logsHandler.RotateLogs))
			mustAddRoute(logsAPIRegistry, serverroute.MustBind("auto.admin.delete.api.api.version.server.admin.path.logs", logsHandler.ClearLogs))
		}

		// SSL/TLS per spec: /api/{api_version}/{admin_path}/ssl/
		sslAPI := chi.NewRouter()
		adminAPI.Mount("/ssl", sslAPI)
		sslAPIRegistry := routeRegistry.Subrouter(sslAPI, "/api/{api_version}/server/{admin_path}/ssl", "/ssl")
		{
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.ssl", sslHandler.GetSSLSettings))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.ssl", sslHandler.UpdateSSLSettings))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.ssl.status", sslHandler.GetStatus))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.ssl.renew", sslHandler.RenewCertificate))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.ssl.obtain", sslHandler.ObtainCertificate))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.ssl.auto.renew", sslHandler.StartAutoRenewal))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.ssl.dns.records", sslHandler.GetDNSRecords))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.get.api.api.version.server.admin.path.ssl.dns.credentials", sslHandler.GetDNSCredentials))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.patch.api.api.version.server.admin.path.ssl.dns.credentials", sslHandler.SaveDNSCredentials))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.ssl.verify", sslHandler.VerifyCertificate))
			mustAddRoute(sslAPIRegistry, serverroute.MustBind("auto.admin.post.api.api.version.server.admin.path.ssl.revoke", sslHandler.RevokeCertificate))
		}

		registerAdminMetricsAPIRoutes(adminAPIRegistry, metricsConfigHandler)
		registerAdminNotificationMetricsAPIRoutes(adminAPIRegistry, metricsHandler)

	}

	// User notification preferences and subscriptions are registered on the
	// /api/v1/users router above (AI.md requirements: one route tree per behavior).

	// API routes are now consolidated under /api/v1 above

	// /api/autodiscover - Client/Agent auto-configuration endpoint
	// AI.md requirements/34: Non-versioned endpoint for CLI/agent self-configuration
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
	mustAddRoute(apiRegistry, serverroute.MustBind("cli.binary", serveCLIBinary))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.cli.binaries.filename", serveCLIBinary))

	// OpenAPI/Swagger documentation (AI.md requirements)
	registerSwaggerRoutes(routeRegistry, pageRegistry, cfg.GetAPIPath(), handler.GetOpenAPIJSON(), handler.GetSwaggerUIAuto(cfg.GetAPIPath()))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.well.known.llms.txt", mcpServer.LLMS))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.llms.txt", mcpServer.LLMS))

	// GraphQL API (AI.md requirements)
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

	// Root-level endpoint required by AI.md requirements, plus the API-path alias
	// mounting the same handlers (never a redirect).
	registerGraphQLRoutes(routeRegistry, pageRegistry, cfg.GetAPIPath(),
		appgraphql.GraphQLHandlerForResolver(graphqlResolver),
		appgraphql.PlaygroundHandler(cfg.GetAPIPath()+"/server/graphql"),
		appgraphql.PlaygroundAssetHandler())

	appLogger.Printf("GraphQL API enabled at %s/server/graphql", cfg.GetAPIPath())

	// HTML documentation page at /docs
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.docs", apiHandler.GetDocsHTML))

	// WebSocket endpoint for real-time notifications (AI.md requirements)
	// Requires authentication for both users and admins
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.ws.notifications", func(w http.ResponseWriter, r *http.Request) {
		middleware.OptionalAuth(db)(http.HandlerFunc(notificationAPIHandler.HandleWebSocketConnection)).ServeHTTP(w, r)
	}))

	// Public /server/ pages (AI.md requirements: /server/* are public, no auth required)
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.uploads.avatars.filename", userPublicHandler.ServeUserAvatar))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.server", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/server/about", http.StatusMovedPermanently)
	}))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.about.page", handler.ShowAboutPage(db, cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.privacy.page", handler.ShowPrivacyPage(db, cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.contact.page", handler.ShowContactPage(db, cfg)))
	registerRenderedPage(routeRegistry, helpPages, serverroute.MustBind("help.page", handler.ShowHelpPage(db, cfg, pageRegistry)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.terms.page", handler.ShowTermsPage(db, cfg)))
	mustAddRoute(routeRegistry, serverroute.MustBind("server.contact.submit", handler.HandleContactFormWeb(db, cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.dpo.page", handler.ShowDPOPage(cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.security.page", handler.ShowSecurityPage(cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.security.policy.page", handler.ShowSecurityPolicyPage(cfg)))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("server.security.thanks.page", handler.ShowSecurityThanksPage(cfg)))
	// Researcher status page behind the emailed one-shot token (no API mirror, PART 11)
	securityReportStatus := handler.ShowSecurityReportStatus(cfg)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.server.security.report.tracking.id", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			return
		}
		securityReportStatus(w, r)
	}))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.get.server.tracking.js", handler.ServeTrackingScript))

	// Preferences (AI.md requirements): theme + language, works with JS disabled
	optionalAuth := middleware.OptionalAuth(db)
	preferencesPage := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { themePrefsHandler.ShowPreferences(w, r) })
	preferencesPageHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { optionalAuth(preferencesPage).ServeHTTP(w, r) })
	registerRenderedPage(routeRegistry, preferencesPages, serverroute.MustBind("preferences.page", preferencesPageHandler))
	preferencesSaveHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		optionalAuth(http.HandlerFunc(themePrefsHandler.SavePreferences)).ServeHTTP(w, r)
	})
	mustAddRoute(routeRegistry, serverroute.MustBind("preferences.save", preferencesSaveHandler))
	syncExport := http.HandlerFunc(themePrefsHandler.ExportPreferences)
	registerRenderedPage(routeRegistry, preferencesPages, serverroute.MustBind("preferences.sync.page", syncExport))
	mustAddRoute(routeRegistry, serverroute.MustBind("preferences.sync.submit", themePrefsHandler.ImportPreferences))
	mustAddRoute(routeRegistry, serverroute.MustBind("preferences.sync.import", themePrefsHandler.ImportPreferences))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.server.consent", themePrefsHandler.SaveConsent))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.server.ccpa", themePrefsHandler.SaveCCPA))
	mustAddRoute(routeRegistry, serverroute.MustBind("auto.page.post.server.announcements.dismiss", themePrefsHandler.DismissAnnouncement))

	// Examples endpoint
	// AI.md requirements: content negotiation, never hardcode v1 - use cfg.GetAPIPath()
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.examples", handler.ShowExamplesPage(cfg)))

	// Web interface routes
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.web", webHandler.ServeWebInterface))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.web.location", webHandler.ServeWebInterface))

	// Moon interface routes
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.moon", webHandler.ServeMoonInterface))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.moon.location", webHandler.ServeMoonInterface))

	// Historical weather page
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.history", historyHandler.ShowHistory))

	// Earthquake routes (plural per AI.md requirements)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.earthquakes", earthquakeHandler.HandleEarthquakeRequest))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.earthquakes.detail.id", earthquakeHandler.HandleEarthquakeDetail))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.earthquakes.location", earthquakeHandler.HandleEarthquakeRequest))

	// Hurricane tracking page - AI.md requirements frontend content negotiation
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.hurricanes", hurricaneHandler.HandleHurricaneRequest))

	// Severe Weather routes (new comprehensive severe weather page)
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.severe.weather", severeWeatherHandler.HandleSevereWeatherRequest))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.severe.weather.location", severeWeatherHandler.HandleSevereWeatherRequest))

	// Type-filtered severe weather routes
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.severe.type", severeWeatherHandler.HandleSevereWeatherByType))
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.severe.type.location", severeWeatherHandler.HandleSevereWeatherByType))

	// AI.md requirements: Legacy endpoints are technical debt and are deleted.
	// Hurricane data is available through the severe-weather API.

	// Main weather routes
	// Uses IP/cookie lookup
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.root", weatherHandler.HandleRoot))
	// Explicit location
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.weather.location", weatherHandler.HandleLocation))
	// Backwards compatibility catch-all
	registerRenderedPage(routeRegistry, pageRegistry, serverroute.MustBind("auto.page.get.location", weatherHandler.HandleLocation))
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

	// Server configuration per AI.md requirements
	newServer := func(portText string, handler http.Handler, limits config.LimitsConfig) *http.Server {
		readTimeout, _ := time.ParseDuration(limits.ReadTimeout)
		writeTimeout, _ := time.ParseDuration(limits.WriteTimeout)
		idleTimeout, _ := time.ParseDuration(limits.IdleTimeout)
		return &http.Server{
			Addr:         addrFor(portText),
			Handler:      handler,
			ReadTimeout:  readTimeout,
			WriteTimeout: writeTimeout,
			IdleTimeout:  idleTimeout,
			// Max header size (1MB is reasonable default)
			MaxHeaderBytes: 1 << 20,
		}
	}
	serverError := func(err error) {
		log.Printf("Failed to start server: %v", err)
		hooks.exitProcess(3)
	}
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
	// bindListener returns the socket for a port: a port below 1024 was bound while the
	// process was still root (AI.md requirements step 18), any other is bound now
	bindListener := func(listenPort int) net.Listener {
		listener := privilege.TakeListener(listenPort)
		if listener == nil {
			var listenErr error
			listener, listenErr = net.Listen("tcp", addrFor(strconv.Itoa(listenPort)))
			if listenErr != nil {
				// Listener bind/network failure (AI.md requirements: exit code 3).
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
	if plainListener != nil {
		if err := httpServers.Add(plainListener, func(limits config.LimitsConfig) *http.Server {
			return newServer(strconv.Itoa(plainPort), plainHandler, limits)
		}, false, serverError); err != nil {
			log.Printf("Failed to start HTTP server: %v", err)
			hooks.exitProcess(3)
		}
	}
	if secureListener != nil {
		if err := httpServers.Add(secureListener, func(limits config.LimitsConfig) *http.Server {
			server := newServer(strconv.Itoa(securePort), r, limits)
			server.TLSConfig = tlsConfig
			return server
		}, true, serverError); err != nil {
			log.Printf("Failed to start HTTPS server: %v", err)
			hooks.exitProcess(3)
		}
	}
	if (plainListener != nil || secureListener != nil) && database.GetServerStore().Dialect() != "libsql" {
		cluster.StartAutomatedJoin(dirPaths.Config, dirPaths.Log, clusterInstanceID)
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
	// listener on a free port serves the overlays (AI.md requirements and).
	overlayPort := plainPort
	if overlayPort == 0 {
		overlayListener, overlayErr := net.Listen("tcp", "127.0.0.1:0")
		if overlayErr != nil {
			log.Printf("Failed to start the overlay backend: %v", overlayErr)
			hooks.exitProcess(3)
		}
		overlayPort = overlayListener.Addr().(*net.TCPAddr).Port
		if err := httpServers.Add(overlayListener, func(limits config.LimitsConfig) *http.Server {
			return newServer(strconv.Itoa(overlayPort), r, limits)
		}, false, serverError); err != nil {
			log.Printf("Failed to start overlay HTTP server: %v", err)
			hooks.exitProcess(3)
		}
	}

	// AI.md requirements: with no certificate from certbot or the app, ask Let's Encrypt for one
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
	// signal handling or the health endpoint (AI.md requirements).
	go func() {
		if err := torService.StartTorService(overlayPort); errors.Is(err, service.ErrTorBinaryMissing) {
			log.Printf("INFO: tor binary not found, hidden service skipped")
		} else if err != nil {
			log.Printf("Failed to start Tor hidden service: %v", err)
		}
	}()

	// AI.md requirements startup step 17b: start the opt-in I2P eepsite after the HTTP listener is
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

	// AI.md requirements: build the server-specific lines and pass them through the shared banner renderer.
	torOnionAddr := ""
	if torService != nil && torService.IsRunning() {
		torOnionAddr = torService.GetOnionAddress()
	}

	// AI.md requirements: the banner shows the eepsite only when I2P is enabled,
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
	if setupPending && len(serverURLs) > 0 {
		setupURL = strings.TrimSuffix(serverURLs[0], "/") + adminBasePath + "/setup"
	}
	runUser, runGroup := serverbanner.EffectiveIdentity()
	globalIP := ""
	if snapshot, ok := service.GetPublicIPSnapshot(); ok {
		globalIP = snapshot.IPv6
		if globalIP == "" {
			globalIP = snapshot.IPv4
		}
	}
	listeners := make([]string, 0, 2)
	if plainPort > 0 {
		listeners = append(listeners, strconv.Itoa(plainPort))
	}
	if securePort > 0 {
		listeners = append(listeners, strconv.Itoa(securePort))
	}
	smtpAddress := ""
	if smtpService.IsEnabled() {
		if smtpConfig := smtpService.GetConfig(); smtpConfig != nil {
			smtpAddress = net.JoinHostPort(smtpConfig.Host, smtpConfig.Port)
		}
	}
	serverbanner.PrintServerStartupBanner(serverbanner.ServerBannerInfo{
		AppName:         appName,
		Version:         Version,
		AppMode:         mode.GetAppModeString(),
		StartupDatetime: util.FormatTimeInZone(time.Now(), cfg.Server.Lang, time.Local, "datetime", "", "", i18n.GetGlobalI18n()),
		URLs:            serverURLs,
		Listeners:       listeners,
		OnionURL:        overlayURL("http", torOnionAddr),
		I2PURL:          overlayURL("http", i2pEepsiteAddr),
		AdminToken:      generatedOperatorToken,
		SetupURL:        setupURL,
		RunUser:         runUser,
		RunGroup:        runGroup,
		GlobalIP:        globalIP,
		SMTPAddress:     smtpAddress,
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
	if setupToken != "" && term.IsTerminal(int(os.Stdout.Fd())) {
		util.WriteConsole([]byte(fmt.Sprintf("Setup token (shown once): %s\n", setupToken)))
	}

	// Setup signal handling
	sigChan := make(chan os.Signal, 1)
	if hooks.installSignals {
		appsignal.Notify(sigChan)
		defer appsignal.Stop(sigChan)
	}

	// AI.md requirements shutdown flow: (a) stop accepting and report not-ready,
	// (b) close long-lived connections cleanly, (c) drain in-flight requests,
	// (d) stop background services and let the deferred database close and
	// PID file removal run.
	shutdownGracefully := func() {
		lifecycle.BeginShutdown()
		wsHub.StopWebSocketHub()

		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServers.Shutdown(ctx); err != nil {
			log.Printf("Server forced to shutdown: %v", err)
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

func errorPageTemplateData(status int, data map[string]interface{}) map[string]interface{} {
	pageData := make(map[string]interface{}, len(data)+3)
	for key, value := range data {
		pageData[key] = value
	}
	message := ""
	for _, key := range []string{"Message", "Error", "error", "message"} {
		if value, ok := pageData[key].(string); ok && strings.TrimSpace(value) != "" {
			message = value
			break
		}
	}
	statusText := http.StatusText(status)
	if message == "" {
		message = statusText
	}
	pageData["StatusCode"] = status
	pageData["StatusText"] = statusText
	pageData["Message"] = message
	return pageData
}

func writeMinimalTemplateError(w http.ResponseWriter, r *http.Request) {
	w.Header().Add("Vary", "Accept, User-Agent")
	cfg := config.GetGlobalConfig()
	if (cfg != nil && strings.HasPrefix(r.URL.Path, cfg.GetAPIPath())) || strings.Contains(r.Header.Get("Accept"), "application/json") {
		w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("{\"type\":\"about:blank\",\"title\":\"Internal Server Error\",\"status\":500}\n"))
		return
	}
	if httputil.FrontendWantsText(r) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("Internal Server Error\n"))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusInternalServerError)
	_, _ = w.Write([]byte("<!DOCTYPE html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width, initial-scale=1\"><title>Internal Server Error</title></head><body><main id=\"main-content\"><h1>Internal Server Error</h1><p>The page could not be rendered.</p><a href=\"/\">Home</a></main></body></html>\n"))
}

// showServerStatus displays comprehensive server status information
// Per AI.md requirements: Returns true if healthy, false if unhealthy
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

	// Perform health checks (AI.md requirements: --status must check health)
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

	// AI.md requirements: the eepsite line sits beside the Tor line in --status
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

	// Return health status per AI.md requirements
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
		Theme:                "dark",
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

var errInvalidAdminAppearancePreferences = errors.New("invalid admin appearance preferences")

func saveAdminAppearancePreferencesForm(w http.ResponseWriter, r *http.Request, db *database.Store) {
	page := r.URL.Path
	if err := r.ParseForm(); err != nil {
		handler.SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, page, http.StatusSeeOther)
		return
	}
	adminID := handler.AdminID(r)
	if adminID <= 0 {
		handler.SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, page, http.StatusSeeOther)
		return
	}
	theme := strings.TrimSpace(r.PostForm.Get("theme"))
	fontSize := strings.TrimSpace(r.PostForm.Get("font_size"))
	reduceMotion := false
	for _, value := range r.PostForm["reduce_motion"] {
		if value == "1" || value == "true" || value == "on" {
			reduceMotion = true
		}
	}
	dateFormat := strings.TrimSpace(r.PostForm.Get("date_format"))
	timeFormat := strings.TrimSpace(r.PostForm.Get("time_format"))
	_, err := updateAdminAppearancePreferences(db, adminID, serverroute.AdminAppearancePreferencesPatch{
		Theme: &theme, FontSize: &fontSize, ReduceMotion: &reduceMotion,
		DateFormat: &dateFormat, TimeFormat: &timeFormat,
	})
	if err != nil {
		if !errors.Is(err, errInvalidAdminAppearancePreferences) {
			log.Printf("ERROR: Could not save admin appearance preferences for admin id %d", adminID)
		}
		handler.SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		handler.SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, page, http.StatusSeeOther)
}

func loadAdminAppearancePreferences(db *database.Store, adminID int64) (serverroute.AdminAppearancePreferences, error) {
	if _, err := loadAdminPreferencesRow(db, adminID); err != nil {
		return serverroute.AdminAppearancePreferences{}, err
	}
	var preferences serverroute.AdminAppearancePreferences
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `
		SELECT theme, font_size, reduce_motion, date_format, time_format
		FROM admin_preferences WHERE admin_id = ?
	`, adminID).Scan(
		&preferences.Theme, &preferences.FontSize, &preferences.ReduceMotion,
		&preferences.DateFormat, &preferences.TimeFormat,
	)
	return preferences, err
}

func updateAdminAppearancePreferences(db *database.Store, adminID int64, patch serverroute.AdminAppearancePreferencesPatch) (serverroute.AdminAppearancePreferences, error) {
	preferences, err := loadAdminAppearancePreferences(db, adminID)
	if err != nil {
		return serverroute.AdminAppearancePreferences{}, err
	}
	if patch.Theme == nil && patch.FontSize == nil && patch.ReduceMotion == nil && patch.DateFormat == nil && patch.TimeFormat == nil {
		return serverroute.AdminAppearancePreferences{}, errInvalidAdminAppearancePreferences
	}
	if patch.Theme != nil {
		switch *patch.Theme {
		case "auto", "light", "dark":
			preferences.Theme = *patch.Theme
		default:
			return serverroute.AdminAppearancePreferences{}, errInvalidAdminAppearancePreferences
		}
	}
	if patch.FontSize != nil {
		switch *patch.FontSize {
		case "small", "medium", "large":
			preferences.FontSize = *patch.FontSize
		default:
			return serverroute.AdminAppearancePreferences{}, errInvalidAdminAppearancePreferences
		}
	}
	if patch.ReduceMotion != nil {
		preferences.ReduceMotion = *patch.ReduceMotion
	}
	if patch.DateFormat != nil {
		switch *patch.DateFormat {
		case "auto", "YYYY-MM-DD", "MM/DD/YYYY", "DD/MM/YYYY":
			preferences.DateFormat = *patch.DateFormat
		default:
			return serverroute.AdminAppearancePreferences{}, errInvalidAdminAppearancePreferences
		}
	}
	if patch.TimeFormat != nil {
		switch *patch.TimeFormat {
		case "auto", "12h", "24h":
			preferences.TimeFormat = *patch.TimeFormat
		default:
			return serverroute.AdminAppearancePreferences{}, errInvalidAdminAppearancePreferences
		}
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		UPDATE admin_preferences
		SET theme = ?, font_size = ?, reduce_motion = ?, date_format = ?, time_format = ?, updated_at = ?
		WHERE admin_id = ?
	`, preferences.Theme, preferences.FontSize, preferences.ReduceMotion, preferences.DateFormat, preferences.TimeFormat, dbtime.FormatSQLTimestamp(time.Now()), adminID); err != nil {
		return serverroute.AdminAppearancePreferences{}, err
	}
	return preferences, nil
}

// mcpHelpSource adapts the MCP server to the help page handler.
type mcpHelpSource struct{ server *mcp.Server }

// Enabled reports whether MCP is switched on.
func (m mcpHelpSource) Enabled() bool { return m.server != nil && m.server.Enabled() }

// PublicToolList lists the tools a standard authenticated account token may use.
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
