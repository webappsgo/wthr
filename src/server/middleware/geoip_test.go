package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/util"
)

func withGeoIPConfig(t *testing.T, cfg *config.AppConfig) {
	t.Helper()
	previous := config.GetGlobalConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
}

func TestGeoIPCountryBlockerAppliesDenyPolicy(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.DenyCountries = []string{"CN"}
	withGeoIPConfig(t, cfg)

	called := false
	handler := GeoIPCountryBlocker(func(string) (string, error) { return "CN", nil })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		called = true
	}))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/private", nil)
	request.RemoteAddr = "203.0.113.8:4567"
	handler.ServeHTTP(recorder, request)
	if called {
		t.Fatal("blocked country request reached the next handler")
	}
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "GEOIP_BLOCKED") {
		t.Fatalf("response = %d %q, want GEOIP_BLOCKED forbidden response", recorder.Code, recorder.Body.String())
	}
}

func TestGeoIPContentRestrictionUsesResolvedCountryAndStableID(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.ContentRestrictions = map[string][]string{"US": {"earthquake:event-1"}, "TOR": {"earthquake:event-2"}}
	withGeoIPConfig(t, cfg)

	var blocked bool
	handler := GeoIPCountryBlocker(func(string) (string, error) { return "US", nil })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blocked = GeoIPContentRestricted(r, "earthquake", "event-1")
	}))
	request := httptest.NewRequest(http.MethodGet, "/earthquakes/detail/event-1", nil)
	request.RemoteAddr = "8.8.8.8:4567"
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if !blocked {
		t.Fatal("configured earthquake content restriction was not applied")
	}
	if GeoIPContentRestricted(httptest.NewRequest(http.MethodGet, "/earthquakes/detail/event-1", nil), "earthquake", "event-1") {
		t.Fatal("content restriction was applied without a successful GeoIP classification")
	}
}

func TestGeoIPCountryBlockerAppliesUnknownAndActiveTorPolicies(t *testing.T) {
	t.Run("unknown location can be blocked", func(t *testing.T) {
		cfg := &config.AppConfig{}
		cfg.Server.GeoIP.UnknownBehavior = "block"
		withGeoIPConfig(t, cfg)
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.RemoteAddr = "203.0.113.8:4567"
		recorder := httptest.NewRecorder()
		GeoIPCountryBlocker(func(string) (string, error) { return "", nil })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("unknown-location response = %d, want %d", recorder.Code, http.StatusForbidden)
		}
	})

	t.Run("active Tor host uses Tor policy without looking up exit IP", func(t *testing.T) {
		cfg := &config.AppConfig{}
		cfg.Server.GeoIP.TorBehavior = "block"
		withGeoIPConfig(t, cfg)
		util.SetTorAddressProvider(func() (string, bool) { return "active-v3-address.onion", true })
		t.Cleanup(func() { util.SetTorAddressProvider(nil) })
		lookupCalled := false
		request := httptest.NewRequest(http.MethodGet, "http://active-v3-address.onion/", nil)
		request.RemoteAddr = "127.0.0.1:9050"
		recorder := httptest.NewRecorder()
		GeoIPCountryBlocker(func(string) (string, error) {
			lookupCalled = true
			return "US", nil
		})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(recorder, request)
		if recorder.Code != http.StatusForbidden || lookupCalled {
			t.Fatalf("Tor response = %d, lookup called = %t", recorder.Code, lookupCalled)
		}
	})
}

func TestGeoIPCountryBlockerRendersHTMLForBrowser(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.DenyCountries = []string{"CN"}
	withGeoIPConfig(t, cfg)
	previousRenderer := RenderHTML
	RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(template + ":" + data["error"].(string)))
	}
	t.Cleanup(func() { RenderHTML = previousRenderer })
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("Accept", "text/html")
	request.RemoteAddr = "203.0.113.11:4567"
	recorder := httptest.NewRecorder()
	GeoIPCountryBlocker(func(string) (string, error) { return "CN", nil })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})).ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "page/error.tmpl:") {
		t.Fatalf("browser response = %d %q, want rendered HTML error", recorder.Code, recorder.Body.String())
	}
}

func TestGeoIPCountryBlockerFailsOpenForLookupErrorsAndPrivateIPs(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.AllowCountries = []string{"US"}
	withGeoIPConfig(t, cfg)

	t.Run("lookup error", func(t *testing.T) {
		called := false
		handler := GeoIPCountryBlocker(func(string) (string, error) { return "", http.ErrNotSupported })(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			called = true
		}))
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.RemoteAddr = "203.0.113.9:4567"
		handler.ServeHTTP(recorder, request)
		if !called || recorder.Code != http.StatusOK {
			t.Fatalf("request was not allowed on lookup error: called=%t status=%d", called, recorder.Code)
		}
	})

	t.Run("private address", func(t *testing.T) {
		cfg := &config.AppConfig{}
		cfg.Server.GeoIP.UnknownBehavior = "block"
		withGeoIPConfig(t, cfg)
		lookupCalled := false
		nextCalled := false
		handler := GeoIPCountryBlocker(func(string) (string, error) {
			lookupCalled = true
			return "CN", nil
		})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			nextCalled = true
		}))
		request := httptest.NewRequest(http.MethodGet, "/", nil)
		request.RemoteAddr = "192.168.1.2:4567"
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		if lookupCalled {
			t.Fatal("private address was sent to GeoIP lookup")
		}
		if !nextCalled || recorder.Code != http.StatusOK {
			t.Fatalf("private address reached next handler = %t, response = %d; want allowed", nextCalled, recorder.Code)
		}
	})
}

func TestGeoIPCountryBlockerAllowlistBypassesCountryPolicy(t *testing.T) {
	cfg := &config.AppConfig{}
	cfg.Server.GeoIP.DenyCountries = []string{"CN"}
	cfg.Server.Security.Allowlist = []config.IPAllowlistEntry{{CIDR: "203.0.113.0/24"}}
	withGeoIPConfig(t, cfg)

	lookupCalled := false
	called := false
	handler := GeoIPCountryBlocker(func(string) (string, error) {
		lookupCalled = true
		return "CN", nil
	})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.RemoteAddr = "203.0.113.10:4567"
	handler.ServeHTTP(recorder, request)
	if !called || !lookupCalled || recorder.Code != http.StatusOK {
		t.Fatalf("allowlisted request did not bypass country blocking while retaining classification: next=%t lookup=%t status=%d", called, lookupCalled, recorder.Code)
	}
}

func TestGeoIPUnavailableLogIsThrottledOncePerMinute(t *testing.T) {
	geoIPUnavailableLogMu.Lock()
	previous := geoIPLastUnavailableLog
	geoIPLastUnavailableLog = time.Time{}
	geoIPUnavailableLogMu.Unlock()
	t.Cleanup(func() {
		geoIPUnavailableLogMu.Lock()
		geoIPLastUnavailableLog = previous
		geoIPUnavailableLogMu.Unlock()
	})

	start := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	if !shouldLogGeoIPUnavailable(start) {
		t.Fatal("first unavailable lookup was not logged")
	}
	if shouldLogGeoIPUnavailable(start.Add(59 * time.Second)) {
		t.Fatal("unavailable lookup was logged before one minute elapsed")
	}
	if !shouldLogGeoIPUnavailable(start.Add(time.Minute)) {
		t.Fatal("unavailable lookup was not logged after one minute elapsed")
	}
}
