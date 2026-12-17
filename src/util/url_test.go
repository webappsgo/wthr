package util

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestOriginRelativePath(t *testing.T) {
	cases := []struct {
		base, in, want string
	}{
		{"/", "/server/about", "/server/about"},
		{"", "/server/about", "/server/about"},
		{"/wthr", "/server/about", "/wthr/server/about"},
		{"/wthr/", "server/about", "/wthr/server/about"},
	}
	for _, c := range cases {
		cfg := &config.AppConfig{}
		cfg.Server.BaseURL = c.base
		if got := OriginRelativePath(cfg, c.in); got != c.want {
			t.Errorf("base %q path %q = %q, want %q", c.base, c.in, got, c.want)
		}
	}
	if got := OriginRelativePath(nil, "/x"); got != "/x" {
		t.Errorf("nil config = %q", got)
	}
}

func TestOriginOrExternalURLForRequest(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.BaseURL = "/mount"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	request := httptest.NewRequest(http.MethodGet, "https://weather.example.com/page", nil)
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "local", in: "/users/notifications", want: "/mount/users/notifications"},
		{name: "external https", in: "https://example.com/article", want: "https://example.com/article"},
		{name: "external http", in: "http://example.com/article", want: "http://example.com/article"},
		{name: "protocol relative", in: "//example.com/article", want: "/mount/"},
		{name: "unsafe scheme", in: "javascript:alert(1)", want: "/mount/"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := OriginOrExternalURLForRequest(request, test.in); got != test.want {
				t.Errorf("OriginOrExternalURLForRequest(%q) = %q, want %q", test.in, got, test.want)
			}
		})
	}
}

func TestBuildURLUsesTrustedProxyPrefixBeforeConfiguredBaseURL(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.BaseURL = "/configured"
	cfg.Server.Port = 8080
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "weather.example.com")

	request := httptest.NewRequest(http.MethodGet, "http://weather.example.com/", nil)
	request.RemoteAddr = "203.0.113.8:1234"
	if got := BuildURL(request, "/server/about"); got != "http://weather.example.com:8080/configured/server/about" {
		t.Fatalf("configured prefix URL = %q", got)
	}

	request.RemoteAddr = "127.0.0.1:1234"
	request.Header.Set("X-Forwarded-Prefix", "/proxy")
	request.Header.Set("X-Forwarded-Path", "/ignored")
	if got := BuildURL(request, "/server/about"); got != "http://weather.example.com:8080/proxy/server/about" {
		t.Fatalf("trusted proxy prefix URL = %q", got)
	}

	request.Header.Set("X-Forwarded-Prefix", "//attacker.example")
	if got := BuildURL(request, "/server/about"); got != "http://weather.example.com:8080/ignored/server/about" {
		t.Fatalf("invalid primary prefix did not fall back safely: %q", got)
	}
	request.RemoteAddr = "198.51.100.5:1234"
	if got := BuildURL(request, "/server/about"); got != "http://weather.example.com:8080/configured/server/about" {
		t.Fatalf("untrusted prefix was accepted: %q", got)
	}
}

func TestBuildAbsoluteURLReportsResolvedRequestOrigin(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.BaseURL = "/configured"
	cfg.Server.Port = 443
	cfg.Server.PublicOrigin = "https://weather.example.com"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "")

	request := httptest.NewRequest(http.MethodGet, "https://weather.example.com/", nil)
	if got, ok := BuildAbsoluteURL(request, "/server/auth/verify"); !ok || got != "https://weather.example.com/configured/server/auth/verify" {
		t.Fatalf("BuildAbsoluteURL() = (%q, %v), want absolute request URL", got, ok)
	}
}

func TestPublicOriginURLsExcludeOverlayAndDeduplicateHosts(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = 443
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "https://weather.example.com/path,other.example.com,weather.example.com,hidden.onion,site.b32.i2p")
	SetLearnedURLHosts([]string{"other.example.com", "learned.example.com"})
	t.Cleanup(func() { SetLearnedURLHosts(nil) })

	request := httptest.NewRequest(http.MethodGet, "https://weather.example.com/api/autodiscover", nil)
	got := PublicOriginURLs(request)
	want := []string{"https://weather.example.com", "https://learned.example.com", "https://other.example.com"}
	if len(got) != len(want) {
		t.Fatalf("PublicOriginURLs() = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Fatalf("PublicOriginURLs() = %v, want %v", got, want)
		}
	}

	for _, address := range []string{"http://service.onion/", "http://service.b32.i2p/"} {
		overlayRequest := httptest.NewRequest(http.MethodGet, address, nil)
		if origins := PublicOriginURLs(overlayRequest); len(origins) != 0 {
			t.Errorf("PublicOriginURLs(%q) = %v, want no clearnet origins", address, origins)
		}
	}
}

func TestURLResolutionUsesRequestHostAndTrustedProxyHeaders(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = 8080
	cfg.Server.PublicOrigin = "http://weather.example"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "")

	request := httptest.NewRequest(http.MethodGet, "http://weather.example/", nil)
	request.RemoteAddr = "203.0.113.8:1234"
	proto, host, port := GetURLVars(request)
	if proto != "http" || host != "weather.example" || port != "8080" {
		t.Fatalf("direct URL vars = (%q, %q, %q), want (http, weather.example, 8080)", proto, host, port)
	}

	request.RemoteAddr = "127.0.0.1:1234"
	request.Host = "internal:8080"
	request.Header.Set("X-Forwarded-Host", "Public.Example:8443")
	request.Header.Set("X-Forwarded-Proto", "https")
	request.Header.Set("X-Forwarded-Port", "443")
	proto, host, port = GetURLVars(request)
	if proto != "https" || host != "public.example" || port != "" {
		t.Fatalf("proxied URL vars = (%q, %q, %q), want (https, public.example, empty)", proto, host, port)
	}
}

func TestURLResolutionRejectsUntrustedHostWithoutConfiguredDomain(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = 8080
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "")
	SetLearnedURLHosts(nil)
	t.Cleanup(func() { SetLearnedURLHosts(nil) })

	request := httptest.NewRequest(http.MethodGet, "http://attacker.example/", nil)
	request.RemoteAddr = "203.0.113.8:1234"
	_, host, _ := GetURLVars(request)
	if host == "attacker.example" {
		t.Fatalf("GetURLVars() trusted an arbitrary Host without DOMAIN or self identity")
	}
}

func TestURLLearningRequiresSamplesBeforeWildcardInference(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = 80
	cfg.Server.URLDetection.MinSamples = 3
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "example.com")
	SetLearnedURLHosts(nil)
	t.Cleanup(func() { SetLearnedURLHosts(nil) })

	firstSample := ObserveTrustedURLHost("api.example.com")
	secondSample := ObserveTrustedURLHost("api.example.com")
	if firstSample || secondSample {
		t.Fatal("host became learned before reaching min_samples")
	}
	if !ObserveTrustedURLHost("api.example.com") {
		t.Fatal("host did not become learned at min_samples")
	}
	request := httptest.NewRequest(http.MethodGet, "http://www.example.com/", nil)
	request.RemoteAddr = "203.0.113.8:1234"
	proto, host, port := GetURLVars(request)
	if proto != "http" || host != "www.example.com" || port != "" {
		t.Fatalf("learned wildcard URL vars = (%q, %q, %q), want (http, www.example.com, empty)", proto, host, port)
	}
}

func TestBuildPublicOriginURLAndUnresolvedStartupURL(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.PublicOrigin = "https://links.example.com:8443"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	if got, ok := BuildPublicOriginURL("/activate/token"); !ok || got != "https://links.example.com:8443/activate/token" {
		t.Fatalf("BuildPublicOriginURL() = (%q, %v)", got, ok)
	}
	if got := BuildURL(nil, "/relative"); got == "http:///relative" {
		t.Fatalf("BuildURL() emitted an absolute URL without a host: %q", got)
	}
}

func TestBuildStartupURLsResolveDualListeners(t *testing.T) {
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Port = "8080,8443"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	t.Setenv("DOMAIN", "weather.example.com")
	SetLearnedURLHosts(nil)
	t.Cleanup(func() { SetLearnedURLHosts(nil) })

	if got, ok := BuildStartupURL("/base/"); !ok || got != "https://weather.example.com:8443/base/" {
		t.Fatalf("BuildStartupURL() = (%q, %v), want configured HTTPS listener", got, ok)
	}
	if got, ok := BuildStartupURLForScheme("/base/", "http"); !ok || got != "http://weather.example.com:8080/base/" {
		t.Fatalf("BuildStartupURLForScheme() = (%q, %v), want configured HTTP listener", got, ok)
	}
}
