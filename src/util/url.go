package util

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

// defaultHTTPPorts are the ports never included in a built URL: the scheme's
// own well-known port carries no information for the client (AI.md requirements).
var defaultHTTPPorts = map[string]string{
	"http":  "80",
	"https": "443",
}

// GetURLVars returns the resolved proto, fqdn, and port for a request, honoring
// reverse-proxy headers first and gated by the trusted_proxies allow-list
// (AI.md requirements → "Resolution Order"). Resolution order is:
//
//  1. Overlay network host (Tor/I2P) if the request arrived over one
//  2. X-Forwarded-Proto / X-Forwarded-Host / X-Forwarded-Port, when the
//     immediate TCP peer is a trusted proxy
//  3. The request's own TLS state, Host header, and listener address
//
// The returned port is "" when it is the scheme's default (80 for http, 443
// for https), so callers never emit a redundant ":80" or ":443". Both proto and
// fqdn are lowercased: Host headers are case-insensitive and a mixed-case value
// would otherwise render a URL the client treats as a different origin.
//
// These values are resolved per request and must never be cached at startup:
// the URL a client sees has to match the Host/proto that client actually used,
// or rendered links disagree with what the client can reach (AI.md requirements).
func GetURLVars(r *http.Request) (proto, fqdn, port string) {
	proto = "http"
	cfg := config.GetGlobalConfig()
	if r == nil {
		proto = StartupScheme(cfg)
	}
	fqdn = ""
	if r != nil {
		if overlay := OverlayHostFromRequest(r); overlay != "" {
			return "http", overlay, ""
		}
		trusted := IsTrustedProxyPeer(r)
		if trusted {
			if scheme := trustedRequestScheme(r); scheme != "" {
				proto = scheme
				rememberTrustedProxyScheme(scheme)
			}
			for _, header := range []string{"X-Forwarded-Host", "X-Real-Host", "X-Original-Host"} {
				if host, hostPort, ok := normalizeURLHost(r.Header.Get(header)); ok && proxyURLHostAllowed(host, cfg) {
					fqdn, port = host, hostPort
					break
				}
			}
			if forwardedPort := strings.TrimSpace(r.Header.Get("X-Forwarded-Port")); validURLPort(forwardedPort) {
				port = forwardedPort
			}
		}
		if !trusted || fqdn == "" {
			if host, hostPort, ok := normalizeURLHost(r.Host); ok && requestURLHostAllowed(host, cfg) {
				fqdn, port = host, hostPort
			}
		}
		if r.TLS != nil && (!trusted || trustedRequestScheme(r) == "") {
			proto = "https"
		}
	}
	if fqdn == "" {
		fqdn = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(GetFQDN())), ".")
	}
	if port == "" {
		port = configuredListenerPortPort(cfg, proto)
	}

	if port == defaultHTTPPorts[proto] {
		port = ""
	}
	if portSeparatorFor(fqdn, port) == "" {
		port = ""
	}
	return proto, fqdn, port
}

// isConfiguredURLHost accepts only canonical hosts from DOMAIN (including its
// comma-separated aliases), the configured machine hostname, or an IP literal
// explicitly present in one of those configured values. Arbitrary Host-header
// IPs are rejected to prevent host-header injection.
func isConfiguredURLHost(host string) bool {
	return requestURLHostAllowed(host, config.GetGlobalConfig())
}

// BuildURL constructs an absolute URL for path using the proto, host, and port
// this request actually arrived on, with the scheme's default port stripped
// (AI.md requirements). Use it for every user-visible or outbound URL - email
// verification links, OAuth callbacks, rendered templates, Swagger servers,
// GraphQL URLs, and the generated well-known files - so those URLs can never
// disagree with what the requesting client can reach.
//
// Bare paths are correct only for internal router registration (AI.md requirements
// → "Exception - Internal routing only").
func BuildURL(r *http.Request, path string) string {
	proto, fqdn, port := GetURLVars(r)
	path = OriginRelativePathForRequest(r, path)
	if fqdn == "" {
		return normalizedURLPath(path)
	}
	if !strings.HasPrefix(path, "/") && path != "" {
		path = "/" + path
	}
	if port == "" {
		return fmt.Sprintf("%s://%s%s", proto, fqdn, path)
	}
	return fmt.Sprintf("%s://%s%s%s", proto, fqdn, portSeparatorFor(fqdn, port), path)
}

// BuildAbsoluteURL returns an absolute URL only when the request resolves to a host.
func BuildAbsoluteURL(r *http.Request, path string) (string, bool) {
	_, fqdn, _ := GetURLVars(r)
	if fqdn == "" {
		return "", false
	}
	return BuildURL(r, path), true
}

// PublicOriginURLs returns the request origin first, then configured and
// trusted-proxy-discovered public hosts, with duplicates removed. Overlay
// origins are never advertised as ordinary public URLs.
func PublicOriginURLs(r *http.Request) []string {
	urls := make([]string, 0)
	seen := make(map[string]bool)
	requestHost := ""
	if r != nil {
		if host, _, ok := normalizeURLHost(r.Host); ok {
			requestHost = host
		}
	}
	if strings.HasSuffix(requestHost, ".onion") || strings.HasSuffix(requestHost, ".i2p") {
		return urls
	}
	add := func(value string) {
		parsed, err := url.Parse(value)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return
		}
		parsed.Path = ""
		parsed.RawQuery = ""
		parsed.Fragment = ""
		origin := strings.TrimRight(parsed.String(), "/")
		if !seen[origin] {
			seen[origin] = true
			urls = append(urls, origin)
		}
	}
	if r != nil {
		origin := BuildURL(r, "")
		parsed, err := url.Parse(origin)
		if err == nil && parsed.Host != "" && !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".onion") && !strings.HasSuffix(strings.ToLower(parsed.Hostname()), ".i2p") {
			add(origin)
		}
	}
	if r == nil || strings.HasSuffix(requestHost, ".i2p") {
		return urls
	}
	proto, _, port := GetURLVars(r)
	for _, host := range DetectedURLDomains() {
		host = strings.ToLower(strings.TrimSpace(host))
		if host == "" || host == requestHost || strings.HasSuffix(host, ".onion") || strings.HasSuffix(host, ".i2p") {
			continue
		}
		add(buildAbsoluteURL(proto, host, port, ""))
	}
	return urls
}

// BuildStartupURL builds an absolute URL without request-only host values.
func BuildStartupURL(path string) (string, bool) {
	proto, fqdn, port := GetURLVars(nil)
	if fqdn == "" {
		return "", false
	}
	path = OriginRelativePath(config.GetGlobalConfig(), path)
	return buildAbsoluteURL(proto, fqdn, port, path), true
}

// BuildStartupURLForScheme resolves a startup URL for one configured listener.
func BuildStartupURLForScheme(path, proto string) (string, bool) {
	if proto != "http" && proto != "https" {
		return "", false
	}
	if hostname := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(GetFQDN())), "."); hostname != "" {
		port := configuredListenerPortPort(config.GetGlobalConfig(), proto)
		if port == defaultHTTPPorts[proto] {
			port = ""
		}
		path = OriginRelativePath(config.GetGlobalConfig(), path)
		return buildAbsoluteURL(proto, hostname, port, path), true
	}
	return "", false
}

// BuildPublicOriginURL uses the fixed public origin for request-independent links.
func BuildPublicOriginURL(path string) (string, bool) {
	cfg := config.GetGlobalConfig()
	if cfg != nil && config.IsValidPublicOrigin(cfg.Server.PublicOrigin, cfg) {
		return strings.TrimRight(strings.TrimSpace(cfg.Server.PublicOrigin), "/") + OriginRelativePath(cfg, path), true
	}
	domains := NormalizeDomainEntries(os.Getenv("DOMAIN"))
	if len(domains) == 0 {
		return "", false
	}
	return buildAbsoluteURL(StartupScheme(cfg), domains[0], "", OriginRelativePath(cfg, path)), true
}

func buildAbsoluteURL(proto, host, port, path string) string {
	return proto + "://" + host + portSeparatorFor(host, port) + normalizedURLPath(path)
}

func normalizedURLPath(path string) string {
	if path != "" && !strings.HasPrefix(path, "/") {
		return "/" + path
	}
	return path
}

func configuredListenerPortPort(cfg *config.AppConfig, scheme string) string {
	if cfg == nil {
		return ""
	}
	return configuredListenerPortForScheme(cfg.Server.Port, scheme)
}

// portSeparatorFor renders the ":port" suffix for a host, bracketing the host
// when it is an IPv6 literal, since a bare "::1:8080" is not parseable as
// host:port in a URL. Returns "" when port is empty or not a plain number: a
// malformed X-Forwarded-Port must never be interpolated into a URL, since it
// could inject a "?" or "/" and rewrite the whole URL.
func portSeparatorFor(fqdn, port string) string {
	if port == "" {
		return ""
	}
	if _, err := strconv.Atoi(port); err != nil {
		return ""
	}
	if ip := net.ParseIP(strings.Trim(fqdn, "[]")); ip != nil && ip.To4() == nil {
		return ":" + port
	}
	return net.JoinHostPort(fqdn, port)[len(fqdn):]
}

// OriginRelativePath returns the origin-relative URL for a same-origin link, form action or asset:
// the configured {baseurl} prefix (empty for "/") followed by p (AI.md requirements).
func OriginRelativePath(cfg *config.AppConfig, p string) string {
	base := "/"
	if cfg != nil {
		base = cfg.Server.BaseURL
	}
	return joinBaseURLPath(base, p)
}

// OriginRelativePathForRequest resolves same-origin paths with trusted proxy
// prefixes ahead of the configured base URL.
func OriginRelativePathForRequest(r *http.Request, p string) string {
	base := RequestBaseURL(r)
	return joinBaseURLPath(base, p)
}

// OriginOrExternalURLForRequest prefixes same-origin paths while preserving
// validated absolute HTTP(S) destinations supplied by link data.
func OriginOrExternalURLForRequest(r *http.Request, value string) string {
	value = strings.TrimSpace(value)
	if parsed, err := url.Parse(value); err == nil && parsed.IsAbs() && (strings.EqualFold(parsed.Scheme, "http") || strings.EqualFold(parsed.Scheme, "https")) && parsed.Host != "" {
		return value
	}
	if strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "//") {
		return OriginRelativePathForRequest(r, value)
	}
	return OriginRelativePathForRequest(r, "/")
}

// RequestBaseURL returns the validated request prefix from a trusted proxy or
// the configured base URL.
func RequestBaseURL(r *http.Request) string {
	if r != nil && IsTrustedProxyPeer(r) {
		for _, header := range []string{"X-Forwarded-Prefix", "X-Forwarded-Path", "X-Script-Name"} {
			if base, ok := normalizeBaseURLPrefix(r.Header.Get(header)); ok {
				return base
			}
		}
	}
	cfg := config.GetGlobalConfig()
	base := "/"
	if cfg != nil {
		base = cfg.Server.BaseURL
	}
	if normalized, ok := normalizeBaseURLPrefix(base); ok && normalized != "" {
		return normalized
	}
	return "/"
}

func normalizeBaseURLPrefix(value string) (string, bool) {
	value = strings.TrimSpace(strings.Split(value, ",")[0])
	if value == "" || strings.ContainsAny(value, "?#\\\r\n") || strings.HasPrefix(value, "//") || strings.Contains(value[1:], "//") {
		return "", false
	}
	if !strings.HasPrefix(value, "/") {
		return "", false
	}
	for _, part := range strings.Split(strings.Trim(value, "/"), "/") {
		decoded, err := url.PathUnescape(part)
		if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\") {
			return "", false
		}
	}
	return strings.TrimRight(value, "/"), true
}

func joinBaseURLPath(base, value string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	pathValue := normalizedURLPath(value)
	if base == "" || base == "/" || pathValue == "/" {
		if pathValue == "/" && base != "" && base != "/" {
			return base + "/"
		}
		return pathValue
	}
	pathPart := pathValue
	suffix := ""
	if index := strings.IndexAny(pathPart, "?#"); index >= 0 {
		suffix = pathPart[index:]
		pathPart = pathPart[:index]
	}
	if pathPart == base || strings.HasPrefix(pathPart, base+"/") {
		return pathPart + suffix
	}
	return base + pathPart + suffix
}
