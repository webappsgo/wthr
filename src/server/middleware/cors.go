package middleware

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/cors"

	"github.com/webappsgo/wthr/src/cluster"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// corsAllowAll is the wildcard origin.
const corsAllowAll = "*"

// corsMaxAgeSeconds is Access-Control-Max-Age: 24 hours (AI.md requirements "CORS Headers").
const corsMaxAgeSeconds = 86400

// corsAllowMethods and corsAllowHeaders are the AI.md requirements "CORS Headers" lists. The header
// list names every header a browser client may send, because the Fetch wildcard does not
// cover Authorization.
var (
	corsAllowHeaders = []string{
		"Content-Type", "Accept", "X-Requested-With", "Authorization", "X-CSRF-Token", "X-XSRF-Token",
		"MCP-Protocol-Version", "Mcp-Method", "Mcp-Name",
	}
)

var (
	learnedCORSMutex     sync.Mutex
	learnedCORSHosts     = map[string]bool{}
	learnedCORSLastWrite = map[string]time.Time{}
)

func init() {
	cluster.SetLearnedCORSHostsLoader(LoadLearnedCORSHosts)
}

// CORSPolicy is the resolved allow-list for one request (AI.md requirements "CORS Allow-list
// Resolution Order"): either every origin without credentials, or an explicit list.
type CORSPolicy struct {
	// Disabled is true when web.cors is "" (same-origin only: no CORS headers at all)
	Disabled bool
	// AllowAll is true when no source produced an explicit list
	AllowAll bool
	// Origins is the explicit list; credentials are allowed only for these
	Origins []string
}

// normalizeCORSOrigin lowercases an origin and drops a trailing slash so the request
// Origin header and the configured entry compare equal.
func normalizeCORSOrigin(origin string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
}

// LearnCORSHost records a hostname seen in X-Forwarded-Host from a trusted proxy as an
// https origin (resolution step 3). Untrusted peers never reach this function.
func LearnCORSHost(host string) {
	host, ok := normalizeLearnedCORSHost(host)
	if !ok {
		return
	}
	learnedCORSMutex.Lock()
	learnedCORSHosts["https://"+host] = true
	learnedCORSMutex.Unlock()
}

func normalizeLearnedCORSHost(value string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || strings.ContainsAny(value, " /\\@,\t\r\n") {
		return "", false
	}
	host := value
	port := ""
	if strings.Contains(value, ":") {
		var err error
		host, port, err = net.SplitHostPort(value)
		if err != nil || host == "" {
			return "", false
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return "", false
		}
		if portNumber == 443 {
			port = ""
		}
	}
	if len(host) > 253 || net.ParseIP(host) != nil {
		return "", false
	}
	if !strings.Contains(host, ".") {
		return "", true
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return "", false
			}
		}
	}
	if port != "" {
		return host + ":" + port, true
	}
	return host, true
}

// PersistLearnedCORSHost records a trusted proxy host durably and updates the
// local allow-list only after the database write succeeds.
func PersistLearnedCORSHost(ctx context.Context, store *database.Store, value, scheme string) error {
	host, ok := normalizeLearnedCORSHost(value)
	if !ok {
		return nil
	}
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("learned-origin scheme must be http or https")
	}
	if store == nil {
		return fmt.Errorf("learned-origin database is unavailable")
	}
	now := time.Now().UTC()
	learnedCORSMutex.Lock()
	defer learnedCORSMutex.Unlock()
	writeObservation := true
	if previous, ok := learnedCORSLastWrite[host]; ok && now.Sub(previous) < time.Minute {
		writeObservation = false
	}
	_, err := database.ExecContext(ctx, store, database.TimeoutWrite, `INSERT INTO learned_origins (host, scheme, first_seen, observed_at, source) VALUES (?, ?, ?, ?, 'trusted_proxy') ON CONFLICT(host) DO UPDATE SET scheme = excluded.scheme, observed_at = CASE WHEN learned_origins.observed_at <= excluded.observed_at - 60 THEN excluded.observed_at ELSE learned_origins.observed_at END`, host, scheme, now.Unix(), now.Unix())
	if err != nil {
		return fmt.Errorf("persist learned origin: %w", err)
	}
	if writeObservation {
		learnedCORSLastWrite[host] = now
	}
	learnedCORSHosts["https://"+host] = true
	return nil
}

// LoadLearnedCORSHosts hydrates the process-local CORS policy from durable observations.
func LoadLearnedCORSHosts(ctx context.Context, store *database.Store) error {
	if store == nil {
		return fmt.Errorf("learned-origin database is unavailable")
	}
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT host, scheme, observed_at FROM learned_origins ORDER BY host`)
	if err != nil {
		return fmt.Errorf("load learned origins: %w", err)
	}
	hosts := make(map[string]bool)
	lastWrites := make(map[string]time.Time)
	learnedURLHosts := make([]string, 0)
	latestScheme := ""
	var latestObserved int64
	for rows.Next() {
		var host string
		var scheme string
		var observedAt int64
		if err := rows.Scan(&host, &scheme, &observedAt); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan learned origin: %w", err)
		}
		if normalized, ok := normalizeLearnedCORSHost(host); ok {
			hosts["https://"+normalized] = true
			lastWrites[normalized] = time.Unix(observedAt, 0).UTC()
			learnedURLHosts = append(learnedURLHosts, normalized)
			if observedAt > latestObserved && (scheme == "http" || scheme == "https") {
				latestObserved = observedAt
				latestScheme = scheme
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate learned origins: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close learned origin query: %w", err)
	}
	learnedCORSMutex.Lock()
	learnedCORSHosts = hosts
	learnedCORSLastWrite = lastWrites
	learnedCORSMutex.Unlock()
	util.SetLearnedURLHosts(learnedURLHosts)
	util.SetLearnedURLScheme(latestScheme)
	return nil
}

// ResetLearnedCORSHosts forgets every learned host; tests use it for isolation.
func ResetLearnedCORSHosts() {
	learnedCORSMutex.Lock()
	learnedCORSHosts = map[string]bool{}
	learnedCORSLastWrite = map[string]time.Time{}
	learnedCORSMutex.Unlock()
}

// LearnedCORSOrigins returns the origins learned from trusted proxies, for the CSP
// connect-src list that shares this resolved allow-list (AI.md requirements).
func LearnedCORSOrigins() []string {
	learnedCORSMutex.Lock()
	defer learnedCORSMutex.Unlock()
	origins := make([]string, 0, len(learnedCORSHosts))
	for origin := range learnedCORSHosts {
		origins = append(origins, origin)
	}
	return origins
}

// ResolveCORSPolicy builds the allow-list from, in order: web.cors (explicit entries),
// the DOMAIN environment variable, hostnames learned from trusted proxies, and finally
// the `*` fallback. The shipped default "*" is not explicit config, it means unset and
// lets resolution continue; "" disables CORS entirely and stops resolution.
func ResolveCORSPolicy(webCORS string) CORSPolicy {
	trimmed := strings.TrimSpace(webCORS)
	if trimmed == "" {
		return CORSPolicy{Disabled: true}
	}

	seen := map[string]bool{}
	var origins []string
	add := func(origin string) {
		origin = normalizeCORSOrigin(origin)
		if origin == "" || origin == corsAllowAll || seen[origin] {
			return
		}
		seen[origin] = true
		origins = append(origins, origin)
	}

	if trimmed != corsAllowAll {
		for _, entry := range strings.Split(trimmed, ",") {
			add(entry)
		}
	}
	for _, domain := range util.NormalizeDomainEntries(os.Getenv("DOMAIN")) {
		add("https://" + domain)
	}
	for _, learned := range LearnedCORSOrigins() {
		add(learned)
	}

	if len(origins) == 0 {
		return CORSPolicy{AllowAll: true}
	}
	return CORSPolicy{Origins: origins}
}

// allows reports whether an explicit list contains the request origin.
func (p CORSPolicy) allows(origin string) bool {
	origin = normalizeCORSOrigin(origin)
	for _, candidate := range p.Origins {
		if candidate == origin {
			return true
		}
	}
	return false
}

// key identifies a policy so the middleware can reuse its rs/cors handler.
func (p CORSPolicy) key() string {
	switch {
	case p.Disabled:
		return "disabled"
	case p.AllowAll:
		return "all"
	}
	return "explicit:" + strings.Join(p.Origins, ",")
}

var (
	corsHandlerMutex sync.Mutex
	corsHandlerKey   string
	corsHandler      *cors.Cors
)

// corsHandlerFor returns the rs/cors handler of a policy, rebuilding it only when the
// resolved allow-list changes. `*` sends no credentials; an explicit list echoes the
// matching origin and allows credentials (AI.md requirements "CORS" -> "Behavior").
func corsHandlerFor(policy CORSPolicy, methods []string) *cors.Cors {
	key := policy.key() + "|" + strings.Join(methods, ",")
	corsHandlerMutex.Lock()
	defer corsHandlerMutex.Unlock()

	if corsHandler != nil && corsHandlerKey == key {
		return corsHandler
	}

	options := cors.Options{
		AllowedMethods: methods,
		AllowedHeaders: corsAllowHeaders,
		MaxAge:         corsMaxAgeSeconds,
	}
	if policy.AllowAll {
		options.AllowedOrigins = []string{corsAllowAll}
	} else {
		options.AllowOriginFunc = policy.allows
		options.AllowCredentials = true
	}
	corsHandler = cors.New(options)
	corsHandlerKey = key
	return corsHandler
}

// CORS applies the one CORS policy to every route (AI.md requirements "CORS"): API routes
// follow the same policy. The policy is resolved from the live config on every request,
// so an admin change applies without a restart; the headers themselves come from rs/cors.
func CORS() func(http.Handler) http.Handler {
	return CORSWithRouteRegistry(nil)
}

// CORSWithRouteRegistry applies route-specific preflight methods using the
// mounted registry, including paths after runtime prefix substitution.
func CORSWithRouteRegistry(registry *serverroute.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			webCORS := corsAllowAll
			if cfg := config.GetGlobalConfig(); cfg != nil {
				webCORS = cfg.Web.CORS
			}

			if util.IsTrustedProxyPeer(r) {
				scheme, _, _ := util.GetURLVars(r)
				for _, header := range []string{"X-Forwarded-Host", "X-Real-Host", "X-Original-Host"} {
					if host := r.Header.Get(header); host != "" {
						util.ObserveTrustedURLHost(host)
						if err := PersistLearnedCORSHost(r.Context(), database.GetServerStore(), host, scheme); err != nil {
							log.Printf("WARN: failed to persist learned origin: %v", err)
						}
						break
					}
				}
			}

			policy := ResolveCORSPolicy(webCORS)
			if policy.Disabled {
				next.ServeHTTP(w, r)
				return
			}
			methods, matched := corsMethodsForPath(registry, r.URL.Path)
			if r.Method == http.MethodOptions && r.Header.Get("Origin") != "" && r.Header.Get("Access-Control-Request-Method") != "" {
				if !matched {
					http.NotFound(w, r)
					return
				}
				requestedMethod := strings.ToUpper(strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")))
				if !containsMethod(methods, requestedMethod) {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				corsHandlerFor(policy, methods).Handler(next).ServeHTTP(&corsMethodsWriter{ResponseWriter: w, methods: methods}, r)
				return
			}
			if len(methods) == 0 {
				methods = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
			}
			corsHandlerFor(policy, methods).Handler(next).ServeHTTP(w, r)
		})
	}
}

type corsMethodsWriter struct {
	http.ResponseWriter
	methods []string
}

func (w *corsMethodsWriter) WriteHeader(status int) {
	w.Header().Set("Access-Control-Allow-Methods", strings.Join(w.methods, ", "))
	w.ResponseWriter.WriteHeader(status)
}

func (w *corsMethodsWriter) Write(body []byte) (int, error) {
	w.Header().Set("Access-Control-Allow-Methods", strings.Join(w.methods, ", "))
	return w.ResponseWriter.Write(body)
}

func containsMethod(methods []string, method string) bool {
	for _, candidate := range methods {
		if candidate == method {
			return true
		}
	}
	return false
}

func corsMethodsForPath(registry *serverroute.Registry, requestPath string) ([]string, bool) {
	if registry == nil {
		return nil, false
	}
	methods := make(map[string]bool)
	for _, candidate := range registry.MountedRoutes() {
		path, err := registry.RuntimePath(candidate.Path)
		if err != nil || !corsPathMatches(path, requestPath) {
			continue
		}
		methods[candidate.Method] = true
		if candidate.Method == http.MethodGet {
			methods[http.MethodHead] = true
		}
	}
	if len(methods) == 0 {
		return nil, false
	}
	methods[http.MethodOptions] = true
	ordered := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	allowed := make([]string, 0, len(methods))
	for _, method := range ordered {
		if methods[method] {
			allowed = append(allowed, method)
		}
	}
	return allowed, true
}

func corsPathMatches(pattern, path string) bool {
	patternParts := strings.Split(strings.Trim(pattern, "/"), "/")
	pathParts := strings.Split(strings.Trim(path, "/"), "/")
	if pattern == "/" {
		return path == "/"
	}
	for i, part := range patternParts {
		if part == "*" || strings.HasSuffix(part, "/*") {
			return i == len(pathParts)-1 || strings.HasSuffix(part, "/*")
		}
		if i >= len(pathParts) {
			return false
		}
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			continue
		}
		if part != pathParts[i] {
			return false
		}
	}
	return len(patternParts) == len(pathParts)
}

// browserRequestHeaderList formats header names the way a browser sends them in
// Access-Control-Request-Headers: lowercase, sorted and comma-separated (Fetch standard).
func browserRequestHeaderList(names []string) string {
	lowered := make([]string, len(names))
	for i, name := range names {
		lowered[i] = strings.ToLower(name)
	}
	sort.Strings(lowered)
	return strings.Join(lowered, ",")
}

// CORSHeaderPreview returns the headers a browser at origin receives from a preflight
// under the given web.cors value. It runs the real middleware against a synthetic
// preflight, so the admin preview can never drift from what the server sends.
func CORSHeaderPreview(webCORS, origin string) http.Header {
	policy := ResolveCORSPolicy(webCORS)
	if policy.Disabled {
		return http.Header{}
	}

	request := httptest.NewRequest(http.MethodOptions, "/", nil)
	request.Header.Set("Origin", origin)
	request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	request.Header.Set("Access-Control-Request-Headers", browserRequestHeaderList(corsAllowHeaders))

	recorder := httptest.NewRecorder()
	corsHandlerFor(policy, []string{http.MethodPost, http.MethodOptions}).Handler(http.NotFoundHandler()).ServeHTTP(recorder, request)
	return recorder.Header()
}
