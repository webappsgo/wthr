package middleware

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

var geoIPSecurityLoggerMu sync.RWMutex
var geoIPSecurityLogger *util.Logger
var geoIPUnavailableLogMu sync.Mutex
var geoIPLastUnavailableLog time.Time

const geoIPUnavailableLogInterval = time.Minute

const geoIPCountryContextKey = "geoip_country"

var geoIPPublicResourceTypes = map[string]struct{}{
	"earthquake": {},
}

func SetGeoIPSecurityLogger(logger *util.Logger) {
	geoIPSecurityLoggerMu.Lock()
	geoIPSecurityLogger = logger
	geoIPSecurityLoggerMu.Unlock()
}

// GeoIPCountryBlocker applies deny-only country, unknown-location and Tor policies.
// Lookup errors and private addresses fail open so other security checks remain active.
func GeoIPCountryBlocker(lookup func(string) (string, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cfg := config.GetGlobalConfig()
			if cfg == nil || lookup == nil {
				next.ServeHTTP(w, r)
				return
			}
			clientIP := util.TrustedGetClientIP(r)
			allowlisted := config.IsIPAllowlisted(clientIP)
			activeTorAddress := util.ActiveTorAddress()
			if activeTorAddress != "" && isActiveTorRequest(r, activeTorAddress) {
				if !allowlisted && cfg.Server.GeoIP.BlocksTor() {
					writeGeoIPBlockedResponse(w, r, "TOR", clientIP)
					return
				}
				next.ServeHTTP(w, requestWithGeoIPCountry(r, "TOR"))
				return
			}
			address, err := netip.ParseAddr(clientIP)
			if err != nil {
				if !allowlisted && cfg.Server.GeoIP.BlocksUnknown() {
					writeGeoIPBlockedResponse(w, r, "UNKNOWN", clientIP)
					return
				}
				next.ServeHTTP(w, requestWithGeoIPCountry(r, "UNKNOWN"))
				return
			}
			address = address.Unmap()
			if address.IsPrivate() || address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsUnspecified() {
				next.ServeHTTP(w, requestWithGeoIPCountry(r, "UNKNOWN"))
				return
			}
			country, err := lookup(clientIP)
			if err != nil {
				logGeoIPUnavailable(time.Now(), err)
				next.ServeHTTP(w, r)
				return
			}
			if strings.TrimSpace(country) == "" {
				if !allowlisted && cfg.Server.GeoIP.BlocksUnknown() {
					writeGeoIPBlockedResponse(w, r, "UNKNOWN", clientIP)
					return
				}
				next.ServeHTTP(w, requestWithGeoIPCountry(r, "UNKNOWN"))
				return
			}
			if allowlisted || !cfg.Server.GeoIP.BlocksCountry(country) {
				next.ServeHTTP(w, requestWithGeoIPCountry(r, country))
				return
			}
			writeGeoIPBlockedResponse(w, r, country, clientIP)
		})
	}
}

func isActiveTorRequest(r *http.Request, activeAddress string) bool {
	want := normalizeGeoIPHost(activeAddress)
	if want == "" {
		return false
	}
	return normalizeGeoIPHost(r.Host) == want || normalizeGeoIPHost(util.TrustedGetHostFromRequest(r)) == want
}

func normalizeGeoIPHost(host string) string {
	host = strings.TrimSpace(host)
	if parsed, _, err := net.SplitHostPort(host); err == nil {
		host = parsed
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

func logGeoIPUnavailable(now time.Time, err error) {
	if !shouldLogGeoIPUnavailable(now) {
		return
	}
	log.Printf("WARNING: geoip_unavailable: country lookup failed; country blocking is skipped: %v", err)
}

func shouldLogGeoIPUnavailable(now time.Time) bool {
	geoIPUnavailableLogMu.Lock()
	defer geoIPUnavailableLogMu.Unlock()
	if !geoIPLastUnavailableLog.IsZero() && now.Sub(geoIPLastUnavailableLog) < geoIPUnavailableLogInterval {
		return false
	}
	geoIPLastUnavailableLog = now
	return true
}

func requestWithGeoIPCountry(r *http.Request, country string) *http.Request {
	ctx := reqctx.SetValue(r.Context(), geoIPCountryContextKey, strings.ToUpper(strings.TrimSpace(country)))
	return r.WithContext(ctx)
}

func GeoIPCountry(r *http.Request) string {
	return reqctx.GetString(r.Context(), geoIPCountryContextKey)
}

// GeoIPContentRestricted reports whether the resolved location policy excludes
// a stable public content ID. Requests whose lookup failed have no country in
// context and fail open for GeoIP as required by PART 20.
func GeoIPContentRestricted(r *http.Request, resourceType, canonicalID string) bool {
	country := reqctx.GetString(r.Context(), geoIPCountryContextKey)
	if country == "" || resourceType == "" || canonicalID == "" {
		return false
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return false
	}
	want := strings.ToLower(strings.TrimSpace(resourceType)) + ":" + canonicalID
	for _, restrictedID := range cfg.Server.GeoIP.ContentRestrictions[country] {
		if restrictedID == want {
			return true
		}
	}
	return false
}

// IsRegisteredGeoIPResourceType reports whether the project has a handler that
// enforces location restrictions for this stable public content type.
func IsRegisteredGeoIPResourceType(resourceType string) bool {
	_, ok := geoIPPublicResourceTypes[resourceType]
	return ok
}

func writeGeoIPBlockedResponse(w http.ResponseWriter, r *http.Request, reason, clientIP string) {
	log.Printf("SECURITY: geoip_request_blocked reason=%s client_ip=%s path=%s", reason, clientIP, RedactOneShotTokenPath(r.URL.Path))
	geoIPSecurityLoggerMu.RLock()
	securityLogger := geoIPSecurityLogger
	geoIPSecurityLoggerMu.RUnlock()
	if securityLogger != nil {
		securityLogger.Security(clientIP, "security.country_blocked", fmt.Sprintf("country=%s path=%s", reason, RedactOneShotTokenPath(r.URL.Path)))
	}
	message := "Request is not allowed by the location policy"
	if translations := i18n.GetGlobalI18n(); translations != nil {
		language := reqctx.GetString(r.Context(), "lang")
		if language == "" {
			language = "en"
		}
		message = translations.T(language, "errors.geoip.policy_blocked")
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/html") && RenderHTML != nil {
		RenderHTML(w, r, http.StatusForbidden, "page/error.tmpl", util.TemplateData(r, map[string]interface{}{"error": message}))
		return
	}
	writeAPIError(w, http.StatusForbidden, "GEOIP_BLOCKED", message)
}
