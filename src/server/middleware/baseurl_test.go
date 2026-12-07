package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestBaseURLPrefixStripsOnlyResolvedPrefix(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.BaseURL = "/configured"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	var got string
	handler := BaseURLPrefix(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.URL.Path
	}))

	request := httptest.NewRequest(http.MethodGet, "/configured/weather", nil)
	request.RemoteAddr = "198.51.100.8:1234"
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if got != "/weather" {
		t.Fatalf("configured prefix path = %q, want /weather", got)
	}

	request = httptest.NewRequest(http.MethodGet, "/forwarded/weather", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("X-Forwarded-Prefix", "/forwarded")
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if got != "/weather" {
		t.Fatalf("trusted proxy prefix path = %q, want /weather", got)
	}

	request = httptest.NewRequest(http.MethodGet, "/attacker/weather", nil)
	request.RemoteAddr = "198.51.100.8:1234"
	request.Header.Set("X-Forwarded-Prefix", "/attacker")
	handler.ServeHTTP(httptest.NewRecorder(), request)
	if got != "/attacker/weather" {
		t.Fatalf("untrusted proxy prefix changed path to %q", got)
	}

	request = httptest.NewRequest(http.MethodGet, "/configured/weather", nil)
	request.RemoteAddr = "198.51.100.8:1234"
	redirect := BaseURLPrefix(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/server/about?from=form", http.StatusSeeOther)
	}))
	response := httptest.NewRecorder()
	redirect.ServeHTTP(response, request)
	if got := response.Header().Get("Location"); got != "/configured/server/about?from=form" {
		t.Fatalf("redirect location = %q, want configured prefix", got)
	}
}
