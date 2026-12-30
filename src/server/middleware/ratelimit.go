package middleware

import (
	"encoding/json"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/httprate"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type slidingWindowCounter struct {
	current    int64
	previous   int64
	windowFrom time.Time
}

var slidingCounters = struct {
	sync.Mutex
	counters map[string]slidingWindowCounter
}{counters: make(map[string]slidingWindowCounter)}

var apiAbuseThrottles = struct {
	sync.Mutex
	items map[string]apiAbuseThrottleState
}{items: make(map[string]apiAbuseThrottleState)}

type apiAbuseThrottleState struct {
	alertedAt time.Time
}

var rateLimitStateStore struct {
	sync.RWMutex
	store        *database.Store
	legacySchema bool
	overflow     bool
}

// Rate limit constants per AI.md requirements: Security-First Design
const (
	// Login attempts: 5 per 15 minutes
	LoginRequestsPerWindow = 5
	LoginWindowDuration    = 15 * time.Minute

	// Password reset: 3 per 1 hour
	PasswordResetRequestsPerWindow = 3
	PasswordResetWindowDuration    = 1 * time.Hour

	// API (authenticated): 100 per 1 minute per AI.md requirements
	APIAuthRequestsPerWindow = 100
	APIAuthWindowDuration    = 1 * time.Minute

	// API (unauthenticated): 20 per 1 minute per AI.md requirements
	APIUnauthRequestsPerWindow = 20
	APIUnauthWindowDuration    = 1 * time.Minute

	// Registration: 5 per 1 hour
	RegistrationRequestsPerWindow = 5
	RegistrationWindowDuration    = 1 * time.Hour

	// File upload: 10 per 1 hour
	FileUploadRequestsPerWindow = 10
	FileUploadWindowDuration    = 1 * time.Hour

	// Global rate limit (DDoS protection) - absolute ceiling across all
	// request types, per AI.md requirements's rate limit table.
	GlobalRPS   = 100
	GlobalBurst = 240
)

// rateLimitBuckets holds the effective limits for every limiter, resolved once
// from the loaded configuration per AI.md requirements ("All limits are
// configurable under `server.rate_limit.*` in `server.yml` and via the admin
// panel"). Classes the schema does not cover (file upload) keep their
// PART 1 defaults.
type rateLimitBuckets struct {
	GlobalLimit        int
	GlobalWindow       time.Duration
	StrictLimit        int
	StrictWindow       time.Duration
	AuthFailuresLimit  int
	AuthFailuresWindow time.Duration
	AuthPrefixLimit    int
	AuthGlobalLimit    int
	ReadLimit          int
	ReadWindow         time.Duration
	HealthLimit        int
	HealthWindow       time.Duration
	WriteLimit         int
	WriteWindow        time.Duration
	LoginLimit         int
	LoginWindow        time.Duration
	PasswordReset      int
	PasswordResetT     time.Duration
	Registration       int
	RegistrationT      time.Duration
	FileUpload         int
	FileUploadT        time.Duration
}

// resolveRateLimitBuckets reads server.rate_limit.* from the loaded config,
// substituting the PART 1/PART 12 defaults for any unset or non-positive value.
func resolveRateLimitBuckets() rateLimitBuckets {
	limits := config.DefaultRateLimitConfig()
	if cfg := config.GetGlobalConfig(); cfg != nil {
		limits = cfg.Server.RateLimit
	}

	bucket := func(requests, window, defRequests, defWindow int) (int, time.Duration) {
		if requests <= 0 {
			requests = defRequests
		}
		if window <= 0 {
			window = defWindow
		}
		return requests, time.Duration(window) * time.Second
	}

	readLimit, readWindow := bucket(limits.Read.Requests, limits.Read.Window, 120, 60)
	healthLimit, healthWindow := bucket(limits.Health.Requests, limits.Health.Window, 120, 60)
	writeLimit, writeWindow := bucket(limits.Write.Requests, limits.Write.Window, 10, 60)
	loginLimit, loginWindow := LoginRequestsPerWindow, LoginWindowDuration
	resetLimit, resetWindow := PasswordResetRequestsPerWindow, PasswordResetWindowDuration
	regLimit, regWindow := RegistrationRequestsPerWindow, RegistrationWindowDuration

	globalLimit := limits.GlobalBurst
	if globalLimit <= 0 {
		globalLimit = GlobalBurst
	}
	strictLimit, strictWindow := bucket(limits.Strict.Requests, limits.Strict.Window, 10, 900)
	authFailuresLimit, authFailuresWindow := bucket(limits.AuthFailures.Requests, limits.AuthFailures.Window, 5, 900)
	authPrefixLimit := limits.AuthFailures.PrefixRequests
	if authPrefixLimit <= 0 {
		authPrefixLimit = 20
	}
	authGlobalLimit := limits.AuthFailures.GlobalRequests
	if authGlobalLimit <= 0 {
		authGlobalLimit = 1000
	}
	fileUploadLimit, fileUploadWindow := bucket(limits.FileUpload.Requests, limits.FileUpload.Window, FileUploadRequestsPerWindow, int(FileUploadWindowDuration/time.Second))

	return rateLimitBuckets{
		GlobalLimit:        globalLimit,
		GlobalWindow:       time.Minute,
		StrictLimit:        strictLimit,
		StrictWindow:       strictWindow,
		AuthFailuresLimit:  authFailuresLimit,
		AuthFailuresWindow: authFailuresWindow,
		AuthPrefixLimit:    authPrefixLimit,
		AuthGlobalLimit:    authGlobalLimit,
		ReadLimit:          readLimit,
		ReadWindow:         readWindow,
		HealthLimit:        healthLimit,
		HealthWindow:       healthWindow,
		WriteLimit:         writeLimit,
		WriteWindow:        writeWindow,
		LoginLimit:         loginLimit,
		LoginWindow:        loginWindow,
		PasswordReset:      resetLimit,
		PasswordResetT:     resetWindow,
		Registration:       regLimit,
		RegistrationT:      regWindow,
		FileUpload:         fileUploadLimit,
		FileUploadT:        fileUploadWindow,
	}
}

// rateLimiterName identifies one limiter within the cached set.
type rateLimiterName int

const (
	rateLimitGlobal rateLimiterName = iota
	rateLimitRead
	rateLimitHealth
	rateLimitWrite
	rateLimitLogin
	rateLimitPasswordReset
	rateLimitRegistration
	rateLimitFileUpload
	rateLimitStrict
	rateLimitAuthFailures
	rateLimitLoginIdentifier
	rateLimitAPIAbuse
)

// bucket returns the effective limit and window for one limiter class.
func (b rateLimitBuckets) bucket(name rateLimiterName) (int, time.Duration) {
	switch name {
	case rateLimitGlobal:
		return b.GlobalLimit, b.GlobalWindow
	case rateLimitStrict:
		return b.StrictLimit, b.StrictWindow
	case rateLimitAuthFailures:
		return b.AuthFailuresLimit, b.AuthFailuresWindow
	case rateLimitRead:
		return b.ReadLimit, b.ReadWindow
	case rateLimitHealth:
		return b.HealthLimit, b.HealthWindow
	case rateLimitWrite:
		return b.WriteLimit, b.WriteWindow
	case rateLimitLogin:
		return b.LoginLimit, b.LoginWindow
	case rateLimitLoginIdentifier:
		return b.LoginLimit, b.LoginWindow
	case rateLimitPasswordReset:
		return b.PasswordReset, b.PasswordResetT
	case rateLimitRegistration:
		return b.Registration, b.RegistrationT
	case rateLimitFileUpload:
		return b.FileUpload, b.FileUploadT
	}
	return 0, 0
}

// newRateLimitMiddleware builds the shared per-class middleware. The
// configuration is resolved inside the request handler on every request, not
// when the constructor runs: chi evaluates r.Use() exactly once at
// registration, so anything captured then — the limiter, the limit, or the
// window — is frozen for the process lifetime and no
// amount of cache management underneath it can make live reload work.
func newRateLimitMiddleware(name rateLimiterName) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if reqctx.GetBool(r.Context(), "allowlisted") {
				next.ServeHTTP(w, r)
				return
			}
			b := resolveRateLimitBuckets()
			limit, window := b.bucket(name)
			key, err := rateLimitKeyFor(name)(r)
			if err != nil || key == "" {
				next.ServeHTTP(w, r)
				return
			}
			if (name == rateLimitRead || name == rateLimitWrite) {
				if retryAfter := apiAbuseThrottleRemaining(key, time.Now()); retryAfter > 0 {
					writeRateLimitExceeded(w, r, retryAfter)
					return
				}
				if retryAfter := distributedAPIAbuseThrottleRemaining(r, key); retryAfter > 0 {
					writeRateLimitExceeded(w, r, retryAfter)
					return
				}
			}
			if serveDistributedRateLimit(w, r, next, name, b, window) {
				return
			}
			serveSlidingRateLimit(w, r, next, name, key, limit, window, time.Now())
		})
	}
}

func serveSlidingRateLimit(w http.ResponseWriter, r *http.Request, next http.Handler, name rateLimiterName, key string, limit int, window time.Duration, now time.Time) {
	state, weight, ok := recordSlidingRateLimit(name, key, window, now)
	if !ok {
		writeRateLimitExceeded(w, r, window)
		return
	}
	remaining := max(limit-int(math.Ceil(weight)), 0)
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
	reset := state.windowFrom.Add(window)
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	if weight > float64(limit) {
		if name == rateLimitRead || name == rateLimitWrite {
			triggerAPIAbuseThrottle(r, key, weight, limit, now)
		}
		writeRateLimitExceeded(w, r, reset.Sub(now))
		return
	}
	next.ServeHTTP(w, r)
}

func triggerAPIAbuseThrottle(r *http.Request, key string, weight float64, limit int, now time.Time) {
	if !strings.HasPrefix(key, "token:") || limit <= 0 || weight < float64(limit*apiAbuseMultiplier()) {
		return
	}
	keyHash := rateLimitIdentifierHash(key)
	recordAPITokenThrottle(keyHash, now)
	apiAbuseThrottles.Lock()
	if len(apiAbuseThrottles.items) >= 100000 {
		for staleKey, stale := range apiAbuseThrottles.items {
			if now.Sub(stale.alertedAt) >= 2*time.Hour {
				delete(apiAbuseThrottles.items, staleKey)
			}
		}
	}
	state := apiAbuseThrottles.items[keyHash]
	shouldAlert := state.alertedAt.IsZero() || now.Sub(state.alertedAt) >= time.Hour
	if shouldAlert {
		state.alertedAt = now
	}
	apiAbuseThrottles.items[keyHash] = state
	apiAbuseThrottles.Unlock()
	publishDistributedAPIAbuseThrottle(r, keyHash)
	if !shouldAlert {
		return
	}
	ip, _ := rateLimitClientIP(r)
	if err := service.RecordAPIAbuse(r.Context(), database.GetUsersStore(), database.GetServerStore(), keyHash, ip, r.URL.Path, limit, apiAbuseMultiplier()); err != nil {
		log.Printf("WARNING: API abuse detection failed")
	}
}

func distributedAPIAbuseThrottleKey(tokenHash string) string {
	return "rate-limit:v1:api-abuse-throttle:" + tokenHash
}

func distributedAPIAbuseThrottleRemaining(r *http.Request, key string) time.Duration {
	if !strings.HasPrefix(key, "token:") {
		return 0
	}
	value, _ := reqctx.GetValue(r.Context(), "cache")
	cache, ok := value.(distributedRateCache)
	if !ok || !cache.IsDistributed() {
		return 0
	}
	count, retryAfter, err := cache.SlidingWindowCount(distributedAPIAbuseThrottleKey(rateLimitIdentifierHash(key)), 15*time.Minute)
	if err != nil {
		markDistributedRateLimitDegraded(cache)
		return 0
	}
	cache.MarkCacheHealthy()
	if count > 0 {
		return retryAfter
	}
	return 0
}

func publishDistributedAPIAbuseThrottle(r *http.Request, tokenHash string) {
	value, _ := reqctx.GetValue(r.Context(), "cache")
	cache, ok := value.(distributedRateCache)
	if !ok || !cache.IsDistributed() {
		return
	}
	if _, _, err := cache.SlidingWindow(distributedAPIAbuseThrottleKey(tokenHash), 15*time.Minute); err != nil {
		markDistributedRateLimitDegraded(cache)
		return
	}
	cache.MarkCacheHealthy()
}

func apiAbuseThrottleRemaining(key string, now time.Time) time.Duration {
	if !strings.HasPrefix(key, "token:") {
		return 0
	}
	keyHash := rateLimitIdentifierHash(key)
	mapKey := rateLimitMapKey(rateLimitAPIAbuse, keyHash)
	slidingCounters.Lock()
	state, exists := slidingCounters.counters[mapKey]
	slidingCounters.Unlock()
	if !exists || !now.Before(state.windowFrom.Add(15*time.Minute)) {
		return 0
	}
	return state.windowFrom.Add(15 * time.Minute).Sub(now)
}

func recordAPITokenThrottle(tokenHash string, now time.Time) {
	state := slidingWindowCounter{current: 1, windowFrom: now}
	mapKey := rateLimitMapKey(rateLimitAPIAbuse, tokenHash)
	slidingCounters.Lock()
	current, exists := slidingCounters.counters[mapKey]
	if exists && now.Before(current.windowFrom.Add(15*time.Minute)) {
		slidingCounters.Unlock()
		return
	}
	slidingCounters.counters[mapKey] = state
	slidingCounters.Unlock()
	queueRateLimitCounterSnapshot(rateLimitAPIAbuse, tokenHash, state, 15*time.Minute)
}

func apiAbuseMultiplier() int {
	if cfg := config.GetGlobalConfig(); cfg != nil && cfg.Server.Security.BreachDetection.APIAbuse.Multiplier > 0 {
		return cfg.Server.Security.BreachDetection.APIAbuse.Multiplier
	}
	return config.DefaultBreachDetectionConfig().APIAbuse.Multiplier
}

func recordSlidingRateLimit(name rateLimiterName, key string, window time.Duration, now time.Time) (slidingWindowCounter, float64, bool) {
	keyHash := rateLimitIdentifierHash(key)
	mapKey := strconv.Itoa(int(name)) + ":" + keyHash
	slidingCounters.Lock()
	state := slidingCounters.counters[mapKey]
	newCounter := state.windowFrom.IsZero()
	age := now.Sub(state.windowFrom)
	if state.windowFrom.IsZero() || age >= window {
		if !state.windowFrom.IsZero() && age >= window && age-window < window {
			state.previous = state.current
		} else {
			state.previous = 0
		}
		state.current = 0
		state.windowFrom = now.Truncate(window)
	}
	if newCounter && len(slidingCounters.counters) >= 100000 {
		for staleKey, stale := range slidingCounters.counters {
			age := now.Sub(stale.windowFrom)
			if age >= window && age-window >= window {
				delete(slidingCounters.counters, staleKey)
			}
		}
		if len(slidingCounters.counters) >= 100000 {
			slidingCounters.Unlock()
			return slidingWindowCounter{}, 0, false
		}
	}
	state.current++
	elapsed := now.Sub(state.windowFrom)
	weight := float64(state.previous)*(1-float64(elapsed)/float64(window)) + float64(state.current)
	slidingCounters.counters[mapKey] = state
	slidingCounters.Unlock()
	queueRateLimitCounterSnapshot(name, keyHash, state, window)
	return state, weight, true
}

func rateLimitMapKey(name rateLimiterName, key string) string {
	return strconv.Itoa(int(name)) + ":" + rateLimitIdentifierHash(key)
}

func externalRateLimitKey(name rateLimiterName, key string) string {
	return "rate-limit:v1:" + strconv.Itoa(int(name)) + ":" + rateLimitIdentifierHash(key)
}

type distributedRateCache interface {
	IsDistributed() bool
	SlidingWindow(string, time.Duration) (int64, time.Duration, error)
	SlidingWindowCount(string, time.Duration) (int64, time.Duration, error)
	MarkCacheDegraded()
	MarkCacheHealthy()
}

var distributedRateLimitWarning sync.Once

func serveDistributedRateLimit(w http.ResponseWriter, r *http.Request, next http.Handler, name rateLimiterName, buckets rateLimitBuckets, window time.Duration) bool {
	value, _ := reqctx.GetValue(r.Context(), "cache")
	cache, ok := value.(distributedRateCache)
	if !ok || !cache.IsDistributed() {
		return false
	}
	clientIP, err := rateLimitKeyFor(name)(r)
	if err != nil || clientIP == "" {
		return false
	}
	key := externalRateLimitKey(name, clientIP)
	count, retryAfter, err := cache.SlidingWindow(key, window)
	if err != nil {
		markDistributedRateLimitDegraded(cache)
		return false
	}
	cache.MarkCacheHealthy()
	limit, _ := buckets.bucket(name)
	_, weight, ok := recordSlidingRateLimit(name, clientIP, window, time.Now())
	if !ok {
		writeRateLimitExceeded(w, r, window)
		return true
	}
	w.Header().Set("X-RateLimit-Limit", strconv.Itoa(limit))
	effectiveCount := max(count, int64(math.Ceil(weight)))
	w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(max(limit-int(effectiveCount), 0)))
	reset := time.Now().Add(retryAfter)
	w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
	if effectiveCount > int64(limit) {
		if name == rateLimitRead || name == rateLimitWrite {
			triggerAPIAbuseThrottle(r, clientIP, float64(effectiveCount), limit, time.Now())
		}
		writeRateLimitExceeded(w, r, time.Until(reset))
		return true
	}
	next.ServeHTTP(w, r)
	return true
}

// rateLimitKeyFor returns the bucket key function of one limiter class. The
// general classes (global, read, write, health) key by valid Bearer token; the
// auth classes (login, password reset, registration, upload) always key by IP.
func rateLimitKeyFor(name rateLimiterName) func(*http.Request) (string, error) {
	switch name {
	case rateLimitStrict:
		return rateLimitStrictKey
	case rateLimitAuthFailures:
		return rateLimitClientIP
	case rateLimitLoginIdentifier:
		return rateLimitLoginIdentifierKey
	case rateLimitGlobal, rateLimitRead, rateLimitHealth, rateLimitWrite:
		return rateLimitKey
	}

	return rateLimitClientIP
}

func rateLimitLoginIdentifierKey(r *http.Request) (string, error) {
	clientIP, err := rateLimitClientIP(r)
	if err != nil {
		return "", err
	}
	value, _ := reqctx.GetValue(r.Context(), "login_identifier")
	identifier, _ := value.(string)
	return clientIP + "\x00" + strings.ToLower(strings.TrimSpace(identifier)), nil
}

func rateLimitStrictKey(r *http.Request) (string, error) {
	if adminID := reqctx.GetInt(r.Context(), "admin_id"); adminID > 0 {
		return "owner:admin:" + strconv.Itoa(adminID), nil
	}
	if userID := reqctx.GetInt(r.Context(), "user_id"); userID > 0 {
		return "owner:user:" + strconv.Itoa(userID), nil
	}
	return rateLimitClientIP(r)
}

// authenticationFailureLocked reports whether this IP has reached the
// configured invalid-token threshold without counting the current request.
func authenticationFailureLocked(r *http.Request) (bool, time.Duration) {
	buckets := resolveRateLimitBuckets()
	key, err := rateLimitClientIP(r)
	if err != nil || key == "" {
		return false, buckets.AuthFailuresWindow
	}
	localCount, localRetryAfter, _ := currentSlidingRateLimit(rateLimitAuthFailures, key, buckets.AuthFailuresWindow, time.Now())
	retryAfter := localRetryAfter
	if sharedCount, sharedRetryAfter, sharedOK := sharedRateLimitCount(r, rateLimitAuthFailures, key, buckets.AuthFailuresWindow); sharedOK && sharedCount > int64(localCount) {
		localCount = float64(sharedCount)
		retryAfter = sharedRetryAfter
	}
	return localCount >= float64(buckets.AuthFailuresLimit), retryAfter
}

// recordAuthenticationFailure adds one invalid-token attempt and reports
// whether it reaches the lockout threshold.
func recordAuthenticationFailure(r *http.Request) (bool, time.Duration) {
	buckets := resolveRateLimitBuckets()
	key, err := rateLimitClientIP(r)
	if err != nil || key == "" {
		return false, buckets.AuthFailuresWindow
	}
	now := time.Now()
	state, weight, ok := recordSlidingRateLimit(rateLimitAuthFailures, key, buckets.AuthFailuresWindow, now)
	retryAfter := max(state.windowFrom.Add(buckets.AuthFailuresWindow).Sub(now), 0)
	if sharedCount, sharedRetryAfter, sharedOK := sharedRateLimitIncrement(r, rateLimitAuthFailures, key, buckets.AuthFailuresWindow); sharedOK && sharedCount > int64(weight) {
		weight = float64(sharedCount)
		retryAfter = sharedRetryAfter
	}
	locked := !ok || weight >= float64(buckets.AuthFailuresLimit)
	globalLocked, globalRetry := recordFailureBudget(r, "failure-global", buckets.AuthGlobalLimit, buckets.AuthFailuresWindow, now)
	if globalLocked {
		locked = true
		retryAfter = max(retryAfter, globalRetry)
	}
	if prefix := existingBearerTokenPrefix(r); prefix != "" {
		prefixLocked, prefixRetry := recordFailureBudget(r, "failure-prefix:"+prefix, buckets.AuthPrefixLimit, buckets.AuthFailuresWindow, now)
		if prefixLocked {
			locked = true
			retryAfter = max(retryAfter, prefixRetry)
		}
	}
	return locked, retryAfter
}

// RecordAuthenticationFailure counts a failed credential proof at a route
// that already has an authenticated browser or token context.
func RecordAuthenticationFailure(r *http.Request) {
	_, _ = recordAuthenticationFailure(r)
}

func recordFailureBudget(r *http.Request, key string, limit int, window time.Duration, now time.Time) (bool, time.Duration) {
	state, weight, ok := recordSlidingRateLimit(rateLimitAuthFailures, key, window, now)
	retryAfter := max(state.windowFrom.Add(window).Sub(now), 0)
	if sharedCount, sharedRetryAfter, sharedOK := sharedRateLimitIncrement(r, rateLimitAuthFailures, key, window); sharedOK && sharedCount > int64(weight) {
		weight = float64(sharedCount)
		retryAfter = sharedRetryAfter
	}
	return !ok || weight >= float64(limit), retryAfter
}

func sharedRateLimitCount(r *http.Request, name rateLimiterName, key string, window time.Duration) (int64, time.Duration, bool) {
	value, _ := reqctx.GetValue(r.Context(), "cache")
	cache, ok := value.(distributedRateCache)
	if !ok || !cache.IsDistributed() {
		return 0, 0, false
	}
	count, retryAfter, err := cache.SlidingWindowCount(externalRateLimitKey(name, key), window)
	if err != nil {
		markDistributedRateLimitDegraded(cache)
		return 0, 0, false
	}
	cache.MarkCacheHealthy()
	return count, retryAfter, true
}

func sharedRateLimitIncrement(r *http.Request, name rateLimiterName, key string, window time.Duration) (int64, time.Duration, bool) {
	value, _ := reqctx.GetValue(r.Context(), "cache")
	cache, ok := value.(distributedRateCache)
	if !ok || !cache.IsDistributed() {
		return 0, 0, false
	}
	count, retryAfter, err := cache.SlidingWindow(externalRateLimitKey(name, key), window)
	if err != nil {
		markDistributedRateLimitDegraded(cache)
		return 0, 0, false
	}
	cache.MarkCacheHealthy()
	return count, retryAfter, true
}

func markDistributedRateLimitDegraded(cache distributedRateCache) {
	cache.MarkCacheDegraded()
	distributedRateLimitWarning.Do(func() {
		log.Printf("WARN: shared rate limit cache unavailable; using database-backed local counters")
	})
}

func currentSlidingRateLimit(name rateLimiterName, key string, window time.Duration, now time.Time) (float64, time.Duration, bool) {
	mapKey := rateLimitMapKey(name, key)
	slidingCounters.Lock()
	defer slidingCounters.Unlock()
	state, exists := slidingCounters.counters[mapKey]
	if !exists || now.Sub(state.windowFrom) >= 2*window {
		return 0, 0, false
	}
	elapsed := now.Sub(state.windowFrom)
	weight := float64(state.previous)*(1-float64(elapsed)/float64(window)) + float64(state.current)
	return weight, max(state.windowFrom.Add(window).Sub(now), 0), true
}

func rejectInvalidToken(w http.ResponseWriter, r *http.Request, message string) {
	if locked, retryAfter := recordAuthenticationFailure(r); locked {
		writeRateLimitExceeded(w, r, retryAfter)
		return
	}
	writeAPIError(w, http.StatusUnauthorized, "TOKEN_INVALID", message)
}

func rejectLockedAuthentication(w http.ResponseWriter, r *http.Request) bool {
	locked, retryAfter := authenticationFailureLocked(r)
	if locked {
		writeRateLimitExceeded(w, r, retryAfter)
	}
	return locked
}

func rateLimitClientIP(r *http.Request) (string, error) {
	clientIP := util.TrustedGetClientIP(r)
	if clientIP == "" {
		return httprate.KeyByIP(r)
	}
	return clientIP, nil
}

// newMethodRateLimitMiddleware limits only the request methods in methods and
// lets every other method through untouched.
func newMethodRateLimitMiddleware(name rateLimiterName, methods ...string) func(http.Handler) http.Handler {
	limited := newRateLimitMiddleware(name)
	return func(next http.Handler) http.Handler {
		limitedNext := limited(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, method := range methods {
				if r.Method == method {
					limitedNext.ServeHTTP(w, r)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

// GlobalRateLimitMiddleware applies the configured global burst ceiling.
func GlobalRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitGlobal)
}

// LoginRateLimitMiddleware applies the configured login rate limit.
func LoginRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitLogin)
}

// LoginIdentifierRateLimit applies the login ceiling to an IP and normalized
// account identifier pair, complementing the independent per-IP ceiling.
func LoginIdentifierRateLimit(w http.ResponseWriter, r *http.Request, identifier string) bool {
	clientIP, err := rateLimitClientIP(r)
	if err != nil || clientIP == "" {
		writeRateLimitExceeded(w, r, LoginWindowDuration)
		return true
	}
	buckets := resolveRateLimitBuckets()
	key := clientIP + "\x00" + strings.ToLower(strings.TrimSpace(identifier))
	r = r.WithContext(reqctx.SetValue(r.Context(), "login_identifier", identifier))
	allowed := false
	if serveDistributedRateLimit(w, r, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { allowed = true }), rateLimitLoginIdentifier, buckets, buckets.LoginWindow) {
		return !allowed
	}
	_, weight, ok := recordSlidingRateLimit(rateLimitLoginIdentifier, key, buckets.LoginWindow, time.Now())
	if !ok || weight > float64(buckets.LoginLimit) {
		writeRateLimitExceeded(w, r, buckets.LoginWindow)
		return true
	}
	return false
}

// PasswordResetRateLimitMiddleware applies the configured password reset rate limit.
func PasswordResetRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitPasswordReset)
}

// APIRateLimitMiddleware applies the read bucket's limit to API routes. AI.md
// PART 12's table gives GET/HEAD one budget for every caller, authenticated
// or not, so there is no per-authentication branch here.
func APIRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitRead)
}

// RegistrationRateLimitMiddleware applies the configured registration rate limit.
func RegistrationRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitRegistration)
}

// FileUploadRateLimitMiddleware applies file upload rate limiting (10 req/1hr)
func FileUploadRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitFileUpload)
}

// StrictRateLimitMiddleware limits token reveal, rotation, and restore actions.
func StrictRateLimitMiddleware() func(http.Handler) http.Handler {
	limited := newRateLimitMiddleware(rateLimitStrict)
	return func(next http.Handler) http.Handler {
		limitedNext := limited(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := strings.TrimRight(r.URL.Path, "/")
			strictAction := (path == "/security/token/regenerate" || strings.HasSuffix(path, "/security/token/regenerate") || path == "/backup/restore" || strings.HasSuffix(path, "/backup/restore"))
			if !strictAction || (r.Method != http.MethodGet && r.Method != http.MethodPost) {
				next.ServeHTTP(w, r)
				return
			}
			limitedNext.ServeHTTP(w, r)
		})
	}
}

// HealthRateLimitMiddleware applies the configured health/status rate limit.
func HealthRateLimitMiddleware() func(http.Handler) http.Handler {
	return newRateLimitMiddleware(rateLimitHealth)
}

// ReadRateLimitMiddleware applies the configured read rate limit to safe
// requests (GET, HEAD, OPTIONS), per AI.md requirements's Read endpoint class.
func ReadRateLimitMiddleware() func(http.Handler) http.Handler {
	return newMethodRateLimitMiddleware(rateLimitRead, http.MethodGet, http.MethodHead, http.MethodOptions)
}

// WriteRateLimitMiddleware applies the configured write rate limit to
// mutating requests (POST, PUT, PATCH, DELETE) per AI.md requirements; safe
// methods pass through to the read bucket's budget.
func WriteRateLimitMiddleware() func(http.Handler) http.Handler {
	return newMethodRateLimitMiddleware(rateLimitWrite, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete)
}

func writeRateLimitExceeded(w http.ResponseWriter, r *http.Request, window time.Duration) {
	retryAfter := max(1, int(math.Ceil(window.Seconds())))
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusTooManyRequests)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"ok":      false,
		"error":   "RATE_LIMITED",
		"message": setupTranslate(r, "errors.rate_limit.too_many_requests"),
	})
}
