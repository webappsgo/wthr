package util

import (
	"bytes"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func withExposedOverlayAddresses(t *testing.T) {
	t.Helper()
	previous := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Server.Tor.Enabled = true
	cfg.Server.Tor.Expose = true
	cfg.Server.I2P.Enabled = true
	cfg.Server.I2P.Expose = true
	config.SetGlobalConfig(cfg)
	SetTorAddressProvider(func() (string, bool) { return "abcdefghij234567.onion", true })
	SetI2PLinkProvider(func() (string, bool) { return "abcdefghij234567.b32.i2p", true })
	t.Cleanup(func() {
		config.SetGlobalConfig(previous)
		SetTorAddressProvider(nil)
		SetI2PLinkProvider(nil)
	})
}

func newTestRequest(method, target string, headers map[string]string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

// TestGetHostFromRequest covers reverse-proxy header priority, port
// stripping, and the GetFQDN() fallback.
func TestGetHostFromRequest(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{"forwarded_host", map[string]string{"X-Forwarded-Host": "proxy.example.com"}, "proxy.example.com"},
		{"forwarded_host_with_port", map[string]string{"X-Forwarded-Host": "proxy.example.com:8443"}, "proxy.example.com"},
		{"real_host", map[string]string{"X-Real-Host": "real.example.com"}, "real.example.com"},
		{"original_host", map[string]string{"X-Original-Host": "orig.example.com"}, "orig.example.com"},
		{"priority_forwarded_over_real", map[string]string{
			"X-Forwarded-Host": "forwarded.example.com",
			"X-Real-Host":      "real.example.com",
		}, "forwarded.example.com"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRequest(http.MethodGet, "/", tt.headers)
			if got := GetHostFromRequest(r); got != tt.want {
				t.Errorf("GetHostFromRequest() = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("no_headers_falls_back_to_fqdn", func(t *testing.T) {
		r := newTestRequest(http.MethodGet, "/", nil)
		if got := GetHostFromRequest(r); got != GetFQDN() {
			t.Errorf("GetHostFromRequest() = %q, want GetFQDN() = %q", got, GetFQDN())
		}
	})
}

func TestConfiguredURLHostRequiresExplicitConfiguration(t *testing.T) {
	t.Setenv("DOMAIN", "https://Weather.Example.com.:8443/path, 203.0.113.10")
	t.Setenv("HOSTNAME", "weather-host")

	if !isConfiguredURLHost("weather.example.com") {
		t.Fatal("normalized DOMAIN host should be accepted")
	}
	if !isConfiguredURLHost("203.0.113.10") {
		t.Fatal("explicitly configured IP should be accepted")
	}
	if isConfiguredURLHost("198.51.100.20") {
		t.Fatal("arbitrary IP should not be accepted")
	}
	if isConfiguredURLHost("attacker.example") {
		t.Fatal("arbitrary hostname should not be accepted")
	}
}

// TestGetHostInfo verifies protocol detection and derived fields.
// Note: GetHostInfo now uses TrustedGetHostFromRequest and TrustedIsHTTPS,
// which honor X-Forwarded-* headers only from trusted peers (loopback/private).
// These tests use loopback (127.0.0.1) as the peer, which is always trusted.
func TestGetHostInfo(t *testing.T) {
	t.Run("http_default", func(t *testing.T) {
		r := newTestRequest(http.MethodGet, "/", map[string]string{"X-Forwarded-Host": "example.com"})
		r.RemoteAddr = "127.0.0.1:12345"
		info := GetHostInfo(r)
		if info.Protocol != "http" {
			t.Errorf("Protocol = %q, want http", info.Protocol)
		}
		if info.Hostname != "example.com" {
			t.Errorf("Hostname = %q, want example.com", info.Hostname)
		}
		if info.FullHost != "http://example.com" {
			t.Errorf("FullHost = %q, want http://example.com", info.FullHost)
		}
		if info.ExampleURL != "http://example.com/London" {
			t.Errorf("ExampleURL = %q, want http://example.com/London", info.ExampleURL)
		}
	})

	t.Run("forwarded_proto_https", func(t *testing.T) {
		r := newTestRequest(http.MethodGet, "/", map[string]string{
			"X-Forwarded-Proto": "https",
			"X-Forwarded-Host":  "example.com",
		})
		r.RemoteAddr = "127.0.0.1:12345"
		info := GetHostInfo(r)
		if info.Protocol != "https" {
			t.Errorf("Protocol = %q, want https", info.Protocol)
		}
	})
}

// TestIsLoopback covers localhost, loopback IPs, and non-loopback hosts.
func TestIsLoopback(t *testing.T) {
	tests := []struct {
		name string
		host string
		want bool
	}{
		{"localhost_string", "localhost", true},
		{"localhost_uppercase", "LOCALHOST", true},
		{"ipv4_loopback", "127.0.0.1", true},
		{"ipv6_loopback", "::1", true},
		{"public_hostname", "example.com", false},
		{"private_ip_not_loopback", "192.168.1.1", false},
		{"empty", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isLoopback(tt.host); got != tt.want {
				t.Errorf("isLoopback(%q) = %v, want %v", tt.host, got, tt.want)
			}
		})
	}
}

// TestIsLocalhost covers standard localhost forms and RFC 1918 private
// ranges, plus rejection of public IPs.
func TestIsLocalhost(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{"127001", "127.0.0.1", true},
		{"ipv6_loopback", "::1", true},
		{"localhost_string", "localhost", true},
		{"rfc1918_10", "10.0.0.5", true},
		{"rfc1918_172_16", "172.16.0.5", true},
		{"rfc1918_172_31", "172.31.255.255", true},
		{"not_rfc1918_172_15", "172.15.0.1", false},
		{"not_rfc1918_172_32", "172.32.0.1", false},
		{"rfc1918_192_168", "192.168.1.1", true},
		{"public_ip", "8.8.8.8", false},
		{"invalid_ip", "not-an-ip", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsLocalhost(tt.ip); got != tt.want {
				t.Errorf("IsLocalhost(%q) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}

// TestIsBrowser covers Accept-header content negotiation priority and the
// User-Agent fallback.
func TestIsBrowser(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"accept_html", map[string]string{"Accept": "text/html,application/xhtml+xml"}, true},
		{"accept_text_plain", map[string]string{"Accept": "text/plain"}, false},
		{"accept_json", map[string]string{"Accept": "application/json"}, false},
		{"no_accept_chrome_ua", map[string]string{
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) Chrome/100.0",
		}, true},
		{"no_accept_firefox_ua", map[string]string{
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) Firefox/100.0",
		}, true},
		{"no_accept_curl_ua", map[string]string{"User-Agent": "curl/8.0.0"}, false},
		{"no_headers", map[string]string{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestRequest(http.MethodGet, "/", tt.headers)
			if got := IsBrowser(r); got != tt.want {
				t.Errorf("IsBrowser() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestContains is a lightweight substring wrapper check.
func TestContains(t *testing.T) {
	tests := []struct {
		name   string
		s      string
		substr string
		want   bool
	}{
		{"found", "hello world", "world", true},
		{"not_found", "hello world", "xyz", false},
		{"empty_substr", "hello", "", true},
		{"substr_longer_than_s", "hi", "hello", false},
		{"exact_match", "hello", "hello", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := contains(tt.s, tt.substr); got != tt.want {
				t.Errorf("contains(%q, %q) = %v, want %v", tt.s, tt.substr, got, tt.want)
			}
		})
	}
}

// TestParseHexIP covers the little-endian hex-to-dotted-decimal conversion
// used for /proc/net/route parsing, plus malformed-input rejection.
func TestParseHexIP(t *testing.T) {
	tests := []struct {
		name string
		hex  string
		want string
	}{
		{"192_168_1_1", "0101A8C0", "192.168.1.1"},
		{"127_0_0_1", "0100007F", "127.0.0.1"},
		{"0_0_0_0", "00000000", "0.0.0.0"},
		{"too_short", "ABCD", ""},
		{"too_long", "0101A8C000", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseHexIP(tt.hex); got != tt.want {
				t.Errorf("parseHexIP(%q) = %q, want %q", tt.hex, got, tt.want)
			}
		})
	}
}

// TestIsDockerized_NoPanic exercises the environment-detection function
// without asserting a specific outcome, since it depends on the actual
// runtime environment (may or may not be inside a container).
func TestIsDockerized_NoPanic(t *testing.T) {
	_ = IsDockerized()
}

// TestGetDockerBridgeIPs_NoPanic verifies it returns a non-nil slice and
// never panics regardless of host networking configuration.
func TestGetDockerBridgeIPs_NoPanic(t *testing.T) {
	ips := GetDockerBridgeIPs()
	if ips == nil {
		t.Error("GetDockerBridgeIPs() returned nil, want non-nil (possibly empty) slice")
	}
}

// TestGetDockerGatewayIP_NoPanic exercises /proc/net/route parsing without
// asserting a specific gateway (environment-dependent).
func TestGetDockerGatewayIP_NoPanic(t *testing.T) {
	_ = GetDockerGatewayIP()
}

// TestIsTorAvailable_NoPanic exercises the exec.LookPath-based detection
// without asserting a specific outcome (environment-dependent).
func TestIsTorAvailable_NoPanic(t *testing.T) {
	_ = IsTorAvailable()
}

// TestGetFQDN_DomainEnvOverride verifies the highest-priority DOMAIN env
// var branch, including the comma-separated-list case.
func TestGetFQDN_DomainEnvOverride(t *testing.T) {
	t.Run("single_domain", func(t *testing.T) {
		t.Setenv("DOMAIN", "example.com")
		if got := GetFQDN(); got != "example.com" {
			t.Errorf("GetFQDN() = %q, want example.com", got)
		}
	})

	t.Run("comma_separated_takes_first", func(t *testing.T) {
		t.Setenv("DOMAIN", "example.com, second.example.com")
		if got := GetFQDN(); got != "example.com" {
			t.Errorf("GetFQDN() = %q, want example.com", got)
		}
	})
}

func TestResolveFQDNUsesConfiguredFallbackOrderAndAllowsEmpty(t *testing.T) {
	tests := []struct {
		name                  string
		domain, hostname, env string
		ipv6, ipv4, want      string
	}{
		{name: "domain takes priority", domain: "weather.example.com", hostname: "host.example.com", want: "weather.example.com"},
		{name: "loopback domain is skipped", domain: "localhost", hostname: "host.example.com", want: "host.example.com"},
		{name: "hostname precedes environment", hostname: "host.example.com", env: "env.example.com", want: "host.example.com"},
		{name: "environment precedes global IP", env: "env.example.com", ipv6: "2001:db8::1", want: "env.example.com"},
		{name: "global IPv6 precedes IPv4", ipv6: "2001:4860:4860::8888", ipv4: "8.8.8.8", want: "2001:4860:4860::8888"},
		{name: "no source remains empty", domain: "localhost", hostname: "127.0.0.1", env: "::1", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveFQDN(tt.domain, tt.hostname, tt.env, tt.ipv6, tt.ipv4); got != tt.want {
				t.Errorf("resolveFQDN() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveFQDNValidatesConfiguredHostsForMode(t *testing.T) {
	tests := []struct {
		name, domain, hostname, env string
		ipv4                        string
		devMode                     bool
		want                        string
	}{
		{name: "production skips dev domain", domain: "dev.local", hostname: "valid.example.com", want: "valid.example.com"},
		{name: "development accepts dev domain", domain: "dev.local", devMode: true, want: "dev.local"},
		{name: "production skips invalid hostname and environment", hostname: "singlelabel", env: "also-single", want: ""},
		{name: "overlay env host is rejected", env: "hidden.onion", want: ""},
		{name: "private address is not a global fallback", ipv4: "10.0.0.4", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := resolveFQDNForMode(tt.domain, tt.hostname, tt.env, "", tt.ipv4, tt.devMode); got != tt.want {
				t.Errorf("resolveFQDNForMode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNormalizeDomainEntryAndList(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{" https://Mixed.Example.com.:8443/path?x=1#part ", "mixed.example.com"},
		{"http://Another.Example.org/", "another.example.org"},
		{"ftp://bad.example.com", ""},
		{"https://user:pass@example.com", ""},
	} {
		if got := NormalizeDomainEntry(test.input); got != test.want {
			t.Errorf("NormalizeDomainEntry(%q) = %q, want %q", test.input, got, test.want)
		}
	}

	const changedEntry = "https://Deduplicate.Example.com.:8443/path"
	previousOutput := log.Writer()
	var output bytes.Buffer
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previousOutput) })
	got := NormalizeDomainEntries(changedEntry + ",deduplicate.example.com,ftp://ignored.example.com,deduplicate.example.com")
	if len(got) != 1 || got[0] != "deduplicate.example.com" {
		t.Fatalf("normalized domain list = %v, want one deduplicated host", got)
	}
	if count := strings.Count(output.String(), `normalized DOMAIN entry "`+changedEntry+`"`); count != 1 {
		t.Errorf("normalization log count = %d, want one line; log=%q", count, output.String())
	}
}

func TestIsPublicIP(t *testing.T) {
	for _, tt := range []struct {
		address string
		want    bool
	}{
		{"8.8.8.8", true},
		{"10.0.0.1", false},
		{"192.168.1.1", false},
		{"169.254.1.1", false},
		{"127.0.0.1", false},
		{"2001:4860:4860::8888", true},
		{"fd00::1", false},
		{"fe80::1", false},
	} {
		t.Run(tt.address, func(t *testing.T) {
			if got := isPublicIP(net.ParseIP(tt.address)); got != tt.want {
				t.Errorf("isPublicIP(%s) = %t, want %t", tt.address, got, tt.want)
			}
		})
	}
}

// TestGetGlobalIPv6 exercises the network-interface scan without asserting a
// specific address (environment-dependent); it must not panic, and any
// non-empty result must parse as a global-unicast IPv6 address.
func TestGetGlobalIPv6(t *testing.T) {
	got := getGlobalIPv6()
	if got == "" {
		return
	}
	ip := net.ParseIP(got)
	if ip == nil {
		t.Fatalf("getGlobalIPv6() = %q, not a parseable IP", got)
	}
	if ip.To4() != nil {
		t.Errorf("getGlobalIPv6() = %q, want an IPv6 address", got)
	}
	if !ip.IsGlobalUnicast() {
		t.Errorf("getGlobalIPv6() = %q, want a global unicast address", got)
	}
}

// TestGetGlobalIPv4 exercises the network-interface scan without asserting a
// specific address (environment-dependent); it must not panic, and any
// non-empty result must parse as a global-unicast IPv4 address.
func TestGetGlobalIPv4(t *testing.T) {
	got := getGlobalIPv4()
	if got == "" {
		return
	}
	ip := net.ParseIP(got)
	if ip == nil {
		t.Fatalf("getGlobalIPv4() = %q, not a parseable IP", got)
	}
	if ip.To4() == nil {
		t.Errorf("getGlobalIPv4() = %q, want an IPv4 address", got)
	}
	if !ip.IsGlobalUnicast() {
		t.Errorf("getGlobalIPv4() = %q, want a global unicast address", got)
	}
}

// Exposed overlay addresses are matched at priority 0 and always resolve to
// plain http, ignoring proxy headers and TLS state.
func TestOverlayHostFromRequest(t *testing.T) {
	withExposedOverlayAddresses(t)
	tests := []struct {
		name string
		host string
		want string
	}{
		{"tor onion", "abcdefghij234567.onion", "abcdefghij234567.onion"},
		{"i2p b32", "abcdefghij234567.b32.i2p", "abcdefghij234567.b32.i2p"},
		{"onion with port", "abcdefghij234567.onion:8080", "abcdefghij234567.onion"},
		{"uppercase onion", "ABCDEFGHIJ234567.ONION", "abcdefghij234567.onion"},
		{"unconfigured onion", "different.onion", ""},
		{"trailing dot i2p", "abcdefghij234567.b32.i2p.", "abcdefghij234567.b32.i2p"},
		{"clearnet host", "example.com", ""},
		{"empty host", "", ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.Host = tt.host
			if got := OverlayHostFromRequest(req); got != tt.want {
				t.Errorf("OverlayHostFromRequest(%q) = %q, want %q", tt.host, got, tt.want)
			}
		})
	}

	if got := OverlayHostFromRequest(nil); got != "" {
		t.Errorf("OverlayHostFromRequest(nil) = %q, want empty", got)
	}
}

func TestGetHostInfoOverlayIsAlwaysHTTP(t *testing.T) {
	withExposedOverlayAddresses(t)
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "abcdefghij234567.b32.i2p"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Forwarded-Host", "proxy.example.com")

	info := GetHostInfo(req)
	if info.Protocol != "http" {
		t.Errorf("Protocol = %q, want http", info.Protocol)
	}
	if info.Hostname != "abcdefghij234567.b32.i2p" {
		t.Errorf("Hostname = %q, want the eepsite address", info.Hostname)
	}
	if info.FullHost != "http://abcdefghij234567.b32.i2p" {
		t.Errorf("FullHost = %q, want http eepsite URL", info.FullHost)
	}
}

func TestGetHostFromRequestOverlayBeatsProxyHeaders(t *testing.T) {
	withExposedOverlayAddresses(t)
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "abcdefghij234567.onion"
	req.Header.Set("X-Forwarded-Host", "proxy.example.com")

	if got := GetHostFromRequest(req); got != "abcdefghij234567.onion" {
		t.Errorf("GetHostFromRequest() = %q, want the onion address", got)
	}
}
