package middleware

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestRateLimitCountersReloadAndQueuePersistence(t *testing.T) {
	db, err := sql.Open("sqlite", "file:rate_limit_counter_reload?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE rate_limits (key TEXT PRIMARY KEY, count INTEGER NOT NULL, prev_count INTEGER NOT NULL, window_start INTEGER NOT NULL, updated_at INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	store := database.NewStore(db)
	now := time.Now()
	window := time.Minute
	currentStart := now.Truncate(window)
	identifier := rateLimitIdentifierHash("203.0.113.77")
	endpoint := strconv.Itoa(int(rateLimitRead))
	if _, err := db.Exec(`INSERT INTO rate_limits(key, count, prev_count, window_start, updated_at) VALUES(?, ?, ?, ?, ?)`, endpoint+":"+identifier, 2, 3, currentStart.Unix(), now.Unix()); err != nil {
		t.Fatal(err)
	}

	if err := loadRateLimitCounters(store); err != nil {
		t.Fatalf("loadRateLimitCounters(): %v", err)
	}
	mapKey := endpoint + ":" + identifier
	slidingCounters.Lock()
	loaded := slidingCounters.counters[mapKey]
	slidingCounters.Unlock()
	if loaded.current != 2 || loaded.previous != 3 || !loaded.windowFrom.Equal(currentStart) {
		t.Fatalf("loaded counter = %+v, want current=2 previous=3 window=%s", loaded, currentStart)
	}

	t.Cleanup(func() {
		setRateLimitCounterStore(nil)
		_ = database.StopHotCounterFlusher(context.Background())
	})
	setRateLimitCounterStore(store)
	queueRateLimitCounterSnapshot(rateLimitRead, identifier, slidingWindowCounter{current: 4, previous: 2, windowFrom: currentStart}, window)
	if err := database.FlushHotCounterUpdates(context.Background()); err != nil {
		t.Fatalf("FlushHotCounterUpdates(): %v", err)
	}
	if err := database.StopHotCounterFlusher(context.Background()); err != nil {
		t.Fatalf("StopHotCounterFlusher(): %v", err)
	}
	setRateLimitCounterStore(nil)

	var currentCount, previousCount int64
	if err := db.QueryRow(`SELECT count FROM rate_limits WHERE key = ?`, endpoint+":"+identifier).Scan(&currentCount); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT prev_count FROM rate_limits WHERE key = ?`, endpoint+":"+identifier).Scan(&previousCount); err != nil {
		t.Fatal(err)
	}
	if currentCount != 4 || previousCount != 2 {
		t.Fatalf("persisted counters = (%d, %d), want (4, 2)", currentCount, previousCount)
	}
}

func clearRateLimitTestCounter(t *testing.T, name rateLimiterName, key string) {
	t.Helper()
	mapKey := rateLimitMapKey(name, key)
	slidingCounters.Lock()
	delete(slidingCounters.counters, mapKey)
	slidingCounters.Unlock()
	t.Cleanup(func() {
		slidingCounters.Lock()
		delete(slidingCounters.counters, mapKey)
		slidingCounters.Unlock()
	})
}

func TestAuthenticationFailureLockoutThreshold(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	limits := config.DefaultRateLimitConfig()
	limits.AuthFailures.RateLimitBucket = config.RateLimitBucket{Requests: 2, Window: 60}
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: limits}})
	request := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	request.RemoteAddr = "203.0.113.250:1234"
	clearRateLimitTestCounter(t, rateLimitAuthFailures, "203.0.113.250")
	if locked, _ := recordAuthenticationFailure(request); locked {
		t.Fatal("first failed token attempt unexpectedly locked the IP")
	}
	if locked, retryAfter := recordAuthenticationFailure(request); !locked || retryAfter <= 0 {
		t.Fatalf("second failure lockout = (%v, %s), want locked with positive Retry-After", locked, retryAfter)
	}
	if locked, _ := authenticationFailureLocked(request); !locked {
		t.Fatal("threshold-reaching IP was not locked")
	}
}

func TestAuthenticationFailureGlobalBudget(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	limits := config.DefaultRateLimitConfig()
	limits.AuthFailures.Requests = 10
	limits.AuthFailures.GlobalRequests = 1
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: limits}})
	first := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	first.RemoteAddr = "203.0.113.251:1234"
	second := httptest.NewRequest(http.MethodGet, "/api/protected", nil)
	second.RemoteAddr = "203.0.113.252:1234"
	clearRateLimitTestCounter(t, rateLimitAuthFailures, "failure-global")
	clearRateLimitTestCounter(t, rateLimitAuthFailures, "203.0.113.251")
	clearRateLimitTestCounter(t, rateLimitAuthFailures, "203.0.113.252")
	if locked, _ := recordAuthenticationFailure(first); !locked {
		t.Fatal("first failure did not exhaust global budget")
	}
	if locked, _ := authenticationFailureLocked(second); locked {
		t.Fatal("global failure budget incorrectly blocked pre-checks for a valid credential")
	}
	if locked, _ := recordAuthenticationFailure(second); !locked {
		t.Fatal("failure from another IP was not blocked by exhausted global budget")
	}
}

func TestStrictRateLimitOnlyAppliesToSensitiveActions(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	limits := config.DefaultRateLimitConfig()
	limits.Strict = config.RateLimitBucket{Requests: 1, Window: 60}
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: limits}})
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/backup/restore", nil)
	request.RemoteAddr = "203.0.113.251:1234"
	clearRateLimitTestCounter(t, rateLimitStrict, "203.0.113.251")
	called := 0
	handler := StrictRateLimitMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called++
		w.WriteHeader(http.StatusNoContent)
	}))
	for attempt := 0; attempt < 2; attempt++ {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		want := http.StatusNoContent
		if attempt == 1 {
			want = http.StatusTooManyRequests
		}
		if response.Code != want {
			t.Errorf("sensitive attempt %d status = %d, want %d", attempt+1, response.Code, want)
		}
	}
	if called != 1 {
		t.Errorf("sensitive action reached handler %d times, want 1", called)
	}
	normal := httptest.NewRecorder()
	handler.ServeHTTP(normal, httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/settings", nil))
	if normal.Code != http.StatusNoContent {
		t.Errorf("non-sensitive admin request status = %d, want 204", normal.Code)
	}
}

func TestLoginIdentifierRateLimitUsesIPAndIdentifierPair(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })
	limits := config.DefaultRateLimitConfig()
	config.SetGlobalConfig(&config.AppConfig{Server: config.ServerSettings{RateLimit: limits}})
	request := httptest.NewRequest(http.MethodPost, "/server/auth/login", nil)
	request.RemoteAddr = "203.0.113.252:1234"
	key := "203.0.113.252\x00user@example.test"
	clearRateLimitTestCounter(t, rateLimitLoginIdentifier, key)
	for attempt := 0; attempt <= LoginRequestsPerWindow; attempt++ {
		response := httptest.NewRecorder()
		limited := LoginIdentifierRateLimit(response, request, "User@example.test")
		if limited != (attempt == LoginRequestsPerWindow) {
			t.Errorf("attempt %d limited = %v, want %v", attempt+1, limited, attempt == LoginRequestsPerWindow)
		}
	}
}

type fakeDistributedRateCache struct {
	count  int64
	window time.Duration
}

func (c *fakeDistributedRateCache) IsDistributed() bool { return true }
func (c *fakeDistributedRateCache) SlidingWindow(_ string, window time.Duration) (int64, time.Duration, error) {
	c.count++
	c.window = window
	return c.count, window, nil
}
func (c *fakeDistributedRateCache) SlidingWindowCount(_ string, window time.Duration) (int64, time.Duration, error) {
	c.window = window
	return c.count, window, nil
}
func (*fakeDistributedRateCache) MarkCacheDegraded() {}
func (*fakeDistributedRateCache) MarkCacheHealthy()  {}

func TestServeDistributedRateLimitUsesSharedCacheCounter(t *testing.T) {
	cache := &fakeDistributedRateCache{}
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.42:12345"
	request = request.WithContext(reqctx.SetValue(context.Background(), "cache", cache))
	called := 0
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called++ })
	buckets := rateLimitBuckets{ReadLimit: 2, ReadWindow: time.Minute}

	for i := 0; i < 3; i++ {
		response := httptest.NewRecorder()
		if !serveDistributedRateLimit(response, request, next, rateLimitRead, buckets, time.Minute) {
			t.Fatal("distributed cache path was not used")
		}
		wantStatus := http.StatusOK
		if i == 2 {
			wantStatus = http.StatusTooManyRequests
		}
		if response.Code != wantStatus {
			t.Errorf("request %d status = %d, want %d", i+1, response.Code, wantStatus)
		}
	}
	if called != 2 {
		t.Errorf("next handler called %d times, want 2", called)
	}
	if cache.window != time.Minute {
		t.Errorf("cache window = %s, want 1m", cache.window)
	}
}

func TestSlidingWindowIncludesCurrentRequestAndWeightsPreviousWindow(t *testing.T) {
	window := time.Minute
	start := time.Now().Truncate(window)
	key := fmt.Sprintf("test-sliding-%d", time.Now().UnixNano())
	mapKey := strconv.Itoa(int(rateLimitRead)) + ":" + rateLimitIdentifierHash(key)
	slidingCounters.Lock()
	slidingCounters.counters[mapKey] = slidingWindowCounter{current: 2, windowFrom: start}
	slidingCounters.Unlock()
	t.Cleanup(func() {
		slidingCounters.Lock()
		delete(slidingCounters.counters, mapKey)
		slidingCounters.Unlock()
	})

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.50:12345"
	called := 0
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called++ })
	now := start.Add(window)
	first := httptest.NewRecorder()
	serveSlidingRateLimit(first, request, next, rateLimitRead, key, 3, window, now)
	if first.Code != http.StatusOK {
		t.Fatalf("request at weighted limit status = %d, want 200", first.Code)
	}
	second := httptest.NewRecorder()
	serveSlidingRateLimit(second, request, next, rateLimitRead, key, 3, window, now)
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("request above weighted limit status = %d, want 429", second.Code)
	}
	if called != 1 {
		t.Errorf("next handler called %d times, want 1", called)
	}
}

func TestRateLimitClientIPIgnoresForwardedHeaderFromUntrustedPeer(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.8:12345"
	request.Header.Set("X-Forwarded-For", "198.51.100.99")
	got, err := rateLimitClientIP(request)
	if err != nil {
		t.Fatal(err)
	}
	if got != "203.0.113.8" {
		t.Fatalf("rate limit key IP = %q, want immediate peer 203.0.113.8", got)
	}
}

// uniqueTestIP returns a distinct RemoteAddr per call so tests exercising
// the package-level, init()-time httprate limiters (shared/cumulative state
// for the whole test binary, keyed by client IP via httprate.KeyByIP) don't
// bleed rate-limit state into each other.
var ratelimitTestIPCounter int

func uniqueTestIP() string {
	ratelimitTestIPCounter++
	return fmt.Sprintf("203.0.%d.%d:12345", (ratelimitTestIPCounter>>8)&0xff, ratelimitTestIPCounter&0xff)
}

// rateLimitOKHandler writes a plain 200 "ok" body, mirroring the gin version's
// c.String(http.StatusOK, "ok") route handlers.
func rateLimitOKHandler(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// TestRegistrationRateLimitMiddleware_BlocksAfterLimit actually exceeds the
// configured limit (RegistrationRequestsPerWindow = 5/hour) from a single
// source IP and verifies the 6th request is rejected with 429, while the
// first 5 succeed - this is the cheapest limiter to exhaust in a unit test.
func TestRegistrationRateLimitMiddleware_BlocksAfterLimit(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(RegistrationRateLimitMiddleware())
	router.Post("/server/auth/register", rateLimitOKHandler)

	for i := 1; i <= RegistrationRequestsPerWindow; i++ {
		req := httptest.NewRequest(http.MethodPost, "/server/auth/register", nil)
		req.RemoteAddr = ip
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200 (within limit)", i, w.Code)
		}
	}

	// One more request beyond the limit must be rejected.
	req := httptest.NewRequest(http.MethodPost, "/server/auth/register", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Errorf("request beyond limit: status = %d, want 429", w.Code)
	}
}

// TestLoginRateLimitMiddleware_BlocksAfterLimit exercises the
// login-specific limiter (5/15min) similarly, from an isolated IP.
func TestLoginRateLimitMiddleware_BlocksAfterLimit(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(LoginRateLimitMiddleware())
	router.Post("/server/auth/login", rateLimitOKHandler)

	for i := 1; i <= LoginRequestsPerWindow; i++ {
		req := httptest.NewRequest(http.MethodPost, "/server/auth/login", nil)
		req.RemoteAddr = ip
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200 (within limit)", i, w.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/server/auth/login", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Errorf("request beyond limit: status = %d, want 429", w.Code)
	}
}

// TestAPIRateLimitMiddleware_AppliesUnauthenticatedLimitByDefault verifies
// an ordinary request with no auth context is subject to the read bucket
// (server.rate_limit.read, 120/min by default), reflected in the
// X-RateLimit-Limit response header.
func TestAPIRateLimitMiddleware_AppliesUnauthenticatedLimitByDefault(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(APIRateLimitMiddleware())
	router.Get("/api/v1/weather", rateLimitOKHandler)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	want := resolveRateLimitBuckets().ReadLimit
	if got := w.Header().Get("X-RateLimit-Limit"); got != fmt.Sprintf("%d", want) {
		t.Errorf("X-RateLimit-Limit = %q, want %d", got, want)
	}
}

// TestAPIRateLimitMiddleware_AppliesAuthenticatedLimit is a regression test
// for a real production bug: APIRateLimitMiddleware chose between the
// authenticated and unauthenticated limiter by checking a bare "user_id"
// context key that no middleware in this package ever set, so every
// authenticated request was throttled as anonymous.
//
// The check now keys on UserContextKey, and AuthMiddleware sets both
// UserContextKey and UserIDContextKey at every authentication site. This test
// mirrors that pair and asserts the request is served from the read bucket.
func TestAPIRateLimitMiddleware_AppliesAuthenticatedLimit(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		// Mirrors what auth.go's AuthMiddleware sets on a successfully
		// authenticated request: both the user object and its numeric id.
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := reqctx.SetValue(r.Context(), UserContextKey, "some-authenticated-user")
			ctx = reqctx.SetValue(ctx, UserIDContextKey, 7)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})
	router.Use(APIRateLimitMiddleware())
	router.Get("/api/v1/weather", rateLimitOKHandler)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	want := resolveRateLimitBuckets().ReadLimit
	if got := w.Header().Get("X-RateLimit-Limit"); got != fmt.Sprintf("%d", want) {
		t.Errorf("X-RateLimit-Limit = %q, want %d - an authenticated request must get the "+
			"read limit; if this fails, AuthMiddleware has stopped setting "+
			"UserContextKey and every logged-in caller is throttled as anonymous",
			got, want)
	}
}

// TestResolveRateLimitBuckets_FallsBackToSpecDefaults verifies that an unset
// or non-positive config value is replaced by the AI.md requirements default
// instead of disabling the limit.
func TestResolveRateLimitBuckets_FallsBackToSpecDefaults(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })

	config.SetGlobalConfig(&config.AppConfig{
		Server: config.ServerSettings{
			RateLimit: config.RateLimitConfig{
				Read: config.RateLimitBucket{Requests: 0, Window: 0},
			},
		},
	})

	buckets := resolveRateLimitBuckets()
	if buckets.ReadLimit != 120 || buckets.ReadWindow != time.Minute {
		t.Errorf("read bucket = %d/%v, want 120/1m", buckets.ReadLimit, buckets.ReadWindow)
	}
	if buckets.WriteLimit != 10 {
		t.Errorf("write bucket = %d, want 10", buckets.WriteLimit)
	}
	if buckets.GlobalLimit != GlobalBurst {
		t.Errorf("global burst = %d, want %d", buckets.GlobalLimit, GlobalBurst)
	}
	if buckets.StrictLimit != 10 || buckets.StrictWindow != 15*time.Minute || buckets.AuthFailuresLimit != 5 || buckets.AuthFailuresWindow != 15*time.Minute {
		t.Errorf("strict/auth-failure buckets = %d/%s and %d/%s, want 10/15m and 5/15m", buckets.StrictLimit, buckets.StrictWindow, buckets.AuthFailuresLimit, buckets.AuthFailuresWindow)
	}
	if buckets.LoginLimit != LoginRequestsPerWindow {
		t.Errorf("login bucket = %d, want %d", buckets.LoginLimit, LoginRequestsPerWindow)
	}
}

// TestResolveRateLimitBuckets_UsesConfiguredValues verifies server.rate_limit.*
// actually reaches the limiters instead of being ignored.
func TestResolveRateLimitBuckets_UsesConfiguredValues(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })

	config.SetGlobalConfig(&config.AppConfig{
		Server: config.ServerSettings{
			RateLimit: config.RateLimitConfig{
				Read:         config.RateLimitBucket{Requests: 7, Window: 30},
				Write:        config.RateLimitBucket{Requests: 3, Window: 30},
				Health:       config.RateLimitBucket{Requests: 9, Window: 30},
				GlobalBurst:  11,
				Strict:       config.RateLimitBucket{Requests: 8, Window: 90},
				AuthFailures: config.AuthFailuresConfig{RateLimitBucket: config.RateLimitBucket{Requests: 4, Window: 45}, PrefixRequests: 2, GlobalRequests: 3},
				FileUpload:   config.RateLimitBucket{Requests: 12, Window: 240},
			},
		},
	})

	buckets := resolveRateLimitBuckets()
	if buckets.ReadLimit != 7 || buckets.ReadWindow != 30*time.Second {
		t.Errorf("read bucket = %d/%v, want 7/30s", buckets.ReadLimit, buckets.ReadWindow)
	}
	if buckets.HealthLimit != 9 || buckets.HealthWindow != 30*time.Second {
		t.Errorf("health bucket = %d/%v, want 9/30s", buckets.HealthLimit, buckets.HealthWindow)
	}
	if buckets.WriteLimit != 3 {
		t.Errorf("write bucket = %d, want 3", buckets.WriteLimit)
	}
	if buckets.GlobalLimit != 11 {
		t.Errorf("global burst = %d, want 11", buckets.GlobalLimit)
	}
	if buckets.StrictLimit != 8 || buckets.StrictWindow != 90*time.Second || buckets.AuthFailuresLimit != 4 || buckets.AuthFailuresWindow != 45*time.Second {
		t.Errorf("strict/auth-failure buckets = %d/%s and %d/%s, want 8/90s and 4/45s", buckets.StrictLimit, buckets.StrictWindow, buckets.AuthFailuresLimit, buckets.AuthFailuresWindow)
	}
	if buckets.LoginLimit != LoginRequestsPerWindow || buckets.LoginWindow != LoginWindowDuration {
		t.Errorf("login bucket = %d/%v, want fixed %d/%s", buckets.LoginLimit, buckets.LoginWindow, LoginRequestsPerWindow, LoginWindowDuration)
	}
	if buckets.PasswordReset != PasswordResetRequestsPerWindow || buckets.PasswordResetT != PasswordResetWindowDuration {
		t.Errorf("password reset bucket = %d/%v, want fixed %d/%s", buckets.PasswordReset, buckets.PasswordResetT, PasswordResetRequestsPerWindow, PasswordResetWindowDuration)
	}
	if buckets.Registration != RegistrationRequestsPerWindow || buckets.RegistrationT != RegistrationWindowDuration {
		t.Errorf("registration bucket = %d/%v, want fixed %d/%s", buckets.Registration, buckets.RegistrationT, RegistrationRequestsPerWindow, RegistrationWindowDuration)
	}
	if buckets.FileUpload != 12 || buckets.FileUploadT != 240*time.Second || buckets.AuthPrefixLimit != 2 || buckets.AuthGlobalLimit != 3 {
		t.Errorf("additional buckets = file %d/%v prefix %d global %d, want file 12/240s prefix 2 global 3", buckets.FileUpload, buckets.FileUploadT, buckets.AuthPrefixLimit, buckets.AuthGlobalLimit)
	}
}

// TestRateLimitAlwaysOnWithoutEnabledSetting verifies limits apply even when
// configuration provides only a custom burst value.
func TestRateLimitAlwaysOnWithoutEnabledSetting(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })

	config.SetGlobalConfig(&config.AppConfig{
		Server: config.ServerSettings{
			RateLimit: config.RateLimitConfig{GlobalBurst: 2},
		},
	})

	router := chi.NewRouter()
	router.Use(GlobalRateLimitMiddleware())
	router.Get("/ping", rateLimitOKHandler)

	ip := uniqueTestIP()
	for i := 1; i <= 3; i++ {
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = ip
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		want := http.StatusOK
		if i == 3 {
			want = http.StatusTooManyRequests
		}
		if w.Code != want {
			t.Fatalf("request %d: status = %d, want %d", i, w.Code, want)
		}
	}
}

// TestWriteRateLimitMiddleware_BlocksAfterLimit exercises the write bucket
// from a single IP and asserts the request past the limit is rejected.
func TestWriteRateLimitMiddleware_BlocksAfterLimit(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(WriteRateLimitMiddleware())
	router.Post("/server/config", rateLimitOKHandler)

	limit := resolveRateLimitBuckets().WriteLimit
	for i := 1; i <= limit; i++ {
		req := httptest.NewRequest(http.MethodPost, "/server/config", nil)
		req.RemoteAddr = ip
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200 (within limit)", i, w.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/server/config", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusTooManyRequests {
		t.Errorf("request beyond limit: status = %d, want 429", w.Code)
	}
}

func TestAPIAbuseThrottleIsPerTokenAndLastsFifteenMinutes(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Security.BreachDetection.APIAbuse.Multiplier = 2
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	key := "token:api-abuse-throttle-test"
	keyHash := rateLimitIdentifierHash(key)
	clearRateLimitTestCounter(t, rateLimitAPIAbuse, keyHash)
	apiAbuseThrottles.Lock()
	delete(apiAbuseThrottles.items, keyHash)
	apiAbuseThrottles.Unlock()
	t.Cleanup(func() {
		apiAbuseThrottles.Lock()
		delete(apiAbuseThrottles.items, keyHash)
		apiAbuseThrottles.Unlock()
	})

	request := httptest.NewRequest(http.MethodGet, "/api/v1/data", nil)
	request.RemoteAddr = "203.0.113.40:1234"
	now := time.Now()
	triggerAPIAbuseThrottle(request, key, 20, 10, now)
	if remaining := apiAbuseThrottleRemaining(key, now.Add(time.Minute)); remaining < 14*time.Minute {
		t.Fatalf("token throttle remaining = %s, want about 14 minutes", remaining)
	}
	if remaining := apiAbuseThrottleRemaining("token:another-token", now.Add(time.Minute)); remaining != 0 {
		t.Fatalf("another token throttle remaining = %s, want 0", remaining)
	}
	if remaining := apiAbuseThrottleRemaining(key, now.Add(16*time.Minute)); remaining != 0 {
		t.Fatalf("expired token throttle remaining = %s, want 0", remaining)
	}
}

// TestRateLimitResponse_RetryAfterHeader verifies the 429 carries the
// canonical RATE_LIMITED body plus the Retry-After header, per AI.md requirements.
func TestRateLimitResponse_RetryAfterHeader(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(RegistrationRateLimitMiddleware())
	router.Post("/server/auth/register", rateLimitOKHandler)

	for i := 0; i <= resolveRateLimitBuckets().Registration; i++ {
		req := httptest.NewRequest(http.MethodPost, "/server/auth/register", nil)
		req.RemoteAddr = ip
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == http.StatusTooManyRequests {
			if got := w.Header().Get("Retry-After"); got == "" {
				t.Error("Retry-After header missing on 429")
			}
			var body struct {
				OK      bool   `json:"ok"`
				Error   string `json:"error"`
				Message string `json:"message"`
			}
			if err := json.NewDecoder(w.Body).Decode(&body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if body.OK || body.Error != "RATE_LIMITED" || body.Message == "" {
				t.Errorf("body = %+v, want ok=false error=RATE_LIMITED with a message", body)
			}
			return
		}
	}
	t.Error("limiter never returned 429")
}

// TestRateLimitMiddleware_CanonicalRejectionShape verifies the 429 response
// body follows the PART 9/14 error envelope and carries retry timing only in
// the Retry-After header, as required by AI.md requirements and.
func TestRateLimitMiddleware_CanonicalRejectionShape(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(RegistrationRateLimitMiddleware())
	router.Post("/server/auth/register", rateLimitOKHandler)

	// Exhaust the limit so the next request is rejected.
	for i := 1; i <= RegistrationRequestsPerWindow; i++ {
		req := httptest.NewRequest(http.MethodPost, "/server/auth/register", nil)
		req.RemoteAddr = ip
		router.ServeHTTP(httptest.NewRecorder(), req)
	}

	req := httptest.NewRequest(http.MethodPost, "/server/auth/register", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", w.Code)
	}
	retryHeader := w.Header().Get("Retry-After")
	if retryHeader == "" {
		t.Fatal("Retry-After header missing on the 429")
	}

	var body map[string]interface{}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("response body is not JSON: %v", err)
	}
	if ok, _ := body["ok"].(bool); ok {
		t.Errorf("body[\"ok\"] = true, want false")
	}
	if got, _ := body["error"].(string); got != "RATE_LIMITED" {
		t.Errorf("body[\"error\"] = %q, want \"RATE_LIMITED\"", got)
	}
	if _, present := body["retry_after"]; present {
		t.Fatal("body must not duplicate retry timing; AI.md requires Retry-After header only")
	}
	seconds, err := strconv.Atoi(retryHeader)
	if err != nil || seconds < 1 || time.Duration(seconds)*time.Second > resolveRateLimitBuckets().RegistrationT {
		t.Errorf("Retry-After = %q, want positive seconds no greater than the registration window", retryHeader)
	}
}

// TestGlobalRateLimitMiddleware_AllowsWithinBurst is a smoke test that the
// global limiter (GlobalBurst=240 per AI.md requirements) does not reject ordinary,
// low-volume traffic.
func TestGlobalRateLimitMiddleware_AllowsWithinBurst(t *testing.T) {
	ip := uniqueTestIP()

	router := chi.NewRouter()
	router.Use(GlobalRateLimitMiddleware())
	router.Get("/", rateLimitOKHandler)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.RemoteAddr = ip
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

// TestRateLimitMiddleware_LiveReloadsConfigChange verifies the AI.md requirements
// live-reload requirement: a rate limit changed at runtime takes effect
// without rebuilding the router or restarting the process.
//
// This is the regression test for the real bug the rework fixed. chi evaluates
// r.Use() exactly once at registration, so the previous implementation — which
// captured the limiter, the limit, and the window when the middleware
// constructor ran — kept enforcing the configuration that was live at startup
// forever. The middleware now resolves the buckets inside the request handler
// and rebuilds the cached limiter set when the resolved config differs, so the
// very same router enforces the new limit.
func TestRateLimitMiddleware_LiveReloadsConfigChange(t *testing.T) {
	original := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(original) })

	setWriteLimit := func(requests int) {
		config.SetGlobalConfig(&config.AppConfig{
			Server: config.ServerSettings{
				RateLimit: config.RateLimitConfig{
					Write: config.RateLimitBucket{Requests: requests, Window: 60},
				},
			},
		})
	}

	// One router, built once, reused for both phases. If the limit were still
	// captured at registration time, phase two would enforce the phase-one
	// value and this test would fail.
	router := chi.NewRouter()
	router.Use(WriteRateLimitMiddleware())
	router.Post("/server/config", rateLimitOKHandler)

	// exhaust sends limit+1 POSTs from one IP and returns the status of the
	// last one: 200 while within budget, 429 once the limit is exceeded.
	exhaust := func(limit int) int {
		ip := uniqueTestIP()
		last := 0
		for i := 0; i <= limit; i++ {
			req := httptest.NewRequest(http.MethodPost, "/server/config", nil)
			req.RemoteAddr = ip
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			last = w.Code
		}
		return last
	}

	setWriteLimit(2)
	if got := exhaust(2); got != http.StatusTooManyRequests {
		t.Fatalf("with write limit 2, the third request returned %d, want 429", got)
	}

	// Live reload: the same router must now honor the new limit. A single
	// request is enough because the new limit of 1 rejects the second one.
	setWriteLimit(1)
	if got := exhaust(1); got != http.StatusTooManyRequests {
		t.Errorf("after lowering the write limit to 1, the second request returned %d, want 429 "+
			"— the change did not reach the already-registered router", got)
	}

	// And raising it must be honored too, proving the cache is not simply
	// re-frozen at the first configuration it happens to observe.
	setWriteLimit(3)
	if got := exhaust(3); got != http.StatusTooManyRequests {
		t.Errorf("with write limit 3, the fourth request returned %d, want 429", got)
	}
}
