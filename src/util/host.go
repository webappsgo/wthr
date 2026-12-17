package util

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/mode"
)

var normalizedDomainEntries sync.Map

// NormalizeDomainEntry returns a lowercase bare host from one DOMAIN entry.
// Unsupported schemes and userinfo are rejected with an empty result.
func NormalizeDomainEntry(entry string) string {
	trimmed := strings.TrimSpace(entry)
	value := trimmed
	if schemeEnd := strings.Index(value, "://"); schemeEnd >= 0 {
		scheme := strings.ToLower(value[:schemeEnd])
		if scheme != "http" && scheme != "https" {
			logNormalizedDomainEntry(trimmed, "")
			return ""
		}
		value = value[schemeEnd+3:]
	}
	if boundary := strings.IndexAny(value, "/?#"); boundary >= 0 {
		value = value[:boundary]
	}
	if strings.Contains(value, "@") {
		logNormalizedDomainEntry(trimmed, "")
		return ""
	}
	if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	value = strings.TrimSuffix(strings.ToLower(value), ".")
	logNormalizedDomainEntry(trimmed, value)
	return value
}

// NormalizeDomainEntries normalizes, removes invalid entries, and collapses
// duplicates while preserving the configured order.
func NormalizeDomainEntries(entries string) []string {
	seen := make(map[string]bool)
	var normalized []string
	for _, entry := range strings.Split(entries, ",") {
		host := NormalizeDomainEntry(entry)
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		normalized = append(normalized, host)
	}
	return normalized
}

func logNormalizedDomainEntry(original, normalized string) {
	if original == normalized {
		return
	}
	if _, logged := normalizedDomainEntries.LoadOrStore(original, struct{}{}); !logged {
		log.Printf("INFO: normalized DOMAIN entry %q to %q", original, normalized)
	}
}

// OverlayHostFromRequest returns the exposed Tor or I2P address only when the
// request Host exactly matches this server's published overlay address.
func OverlayHostFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	lower := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	cfg := config.GetGlobalConfig()
	if address, _ := TorTemplateInfo(cfg)["OnionAddress"].(string); address != "" && strings.EqualFold(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), "."), lower) {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), ".")
	}
	if address, _ := I2PTemplateInfo(cfg)["Address"].(string); address != "" && strings.EqualFold(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), "."), lower) {
		return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), ".")
	}
	return ""
}

// GetHostInfo detects the host information from request headers
func GetHostInfo(r *http.Request) *HostInfo {
	protocol, hostname, port := GetURLVars(r)
	fullHost := ""
	if hostname != "" {
		fullHost = buildAbsoluteURL(protocol, hostname, port, "")
	}
	exampleURL := ""
	if fullHost != "" {
		exampleURL = fullHost + "/London"
	}

	return &HostInfo{
		Protocol:   protocol,
		Hostname:   hostname,
		Port:       port,
		FullHost:   fullHost,
		ExampleURL: exampleURL,
	}
}

// GetHostFromRequest resolves hostname from request (AI.md compliant)
// Priority: X-Forwarded-Host > X-Real-Host > X-Original-Host > GetFQDN()
func GetHostFromRequest(r *http.Request) string {
	// 0. Overlay networks (Tor/I2P) win over every proxy header
	if overlay := OverlayHostFromRequest(r); overlay != "" {
		return overlay
	}

	// 1. Reverse proxy headers (highest priority)
	for _, header := range []string{"X-Forwarded-Host", "X-Real-Host", "X-Original-Host"} {
		if host := r.Header.Get(header); host != "" {
			// Strip port if present
			if h, _, err := net.SplitHostPort(host); err == nil {
				return h
			}
			return host
		}
	}

	// 2. Fall back to static FQDN resolution
	return GetFQDN()
}

// GetFQDN resolves the host name used for absolute URLs and certificates.
// An unresolved host remains empty so callers cannot publish a false localhost URL.
func GetFQDN() string {
	hostname, _ := os.Hostname()
	return resolveFQDNForMode(os.Getenv("DOMAIN"), hostname, os.Getenv("HOSTNAME"), getGlobalIPv6(), getGlobalIPv4(), mode.IsAppModeDev())
}

func resolveFQDN(domain, hostname, envHostname, ipv6, ipv4 string) string {
	return resolveFQDNForMode(domain, hostname, envHostname, ipv6, ipv4, false)
}

func resolveFQDNForMode(domain, hostname, envHostname, ipv6, ipv4 string, devMode bool) string {
	for _, candidate := range NormalizeDomainEntries(domain) {
		if validConfiguredFQDN(candidate, devMode, "DOMAIN") {
			return candidate
		}
	}
	for _, source := range []struct{ name, value string }{{"os.Hostname", hostname}, {"HOSTNAME", envHostname}} {
		host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(source.value)), ".")
		if validConfiguredFQDN(host, devMode, source.name) {
			return host
		}
	}
	for _, candidate := range []string{ipv6, ipv4} {
		if ip := net.ParseIP(strings.TrimSpace(candidate)); ip != nil && isPublicIP(ip) {
			return ip.String()
		}
	}
	return ""
}

var invalidFQDNWarnings sync.Map

func validConfiguredFQDN(host string, devMode bool, source string) bool {
	lower := strings.ToLower(host)
	isOverlayHost := strings.HasSuffix(lower, ".onion") || strings.HasSuffix(lower, ".i2p") || strings.HasSuffix(lower, ".exit")
	if host != "" && !isLoopback(host) && !isOverlayHost && IsValidHost(host, devMode, ProjectName) {
		return true
	}
	if host != "" {
		key := source + ":" + host
		if _, logged := invalidFQDNWarnings.LoadOrStore(key, struct{}{}); !logged {
			log.Printf("WARNING: ignoring invalid %s hostname %q", source, host)
		}
	}
	return false
}

// isLoopback checks if host is a loopback address
func isLoopback(host string) bool {
	lower := strings.ToLower(host)
	if lower == "localhost" {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// getGlobalIPv6 returns the first global unicast IPv6 address
func getGlobalIPv6() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok {
			if ipnet.IP.To4() == nil && isPublicIP(ipnet.IP) {
				return ipnet.IP.String()
			}
		}
	}
	return ""
}

// getGlobalIPv4 returns the first global unicast IPv4 address
func getGlobalIPv4() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, addr := range addrs {
		if ipnet, ok := addr.(*net.IPNet); ok {
			if ip4 := ipnet.IP.To4(); ip4 != nil && isPublicIP(ip4) {
				return ip4.String()
			}
		}
	}
	return ""
}

func isPublicIP(ip net.IP) bool {
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// IsLocalhost checks if an IP is localhost or private
// AI.md: Host-specific values detected at runtime
func IsLocalhost(ip string) bool {
	// Standard localhost addresses
	if ip == "127.0.0.1" || ip == "::1" || ip == "localhost" {
		return true
	}

	// Check Docker bridge IPs (detected at runtime)
	for _, dockerIP := range GetDockerBridgeIPs() {
		if ip == dockerIP {
			return true
		}
	}

	// Check for private IP ranges (RFC 1918)
	parsedIP := net.ParseIP(ip)
	if parsedIP == nil {
		return false
	}
	ip4 := parsedIP.To4()
	if ip4 == nil {
		return false
	}

	// 10.0.0.0/8
	if ip4[0] == 10 {
		return true
	}
	// 172.16.0.0/12
	if ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31 {
		return true
	}
	// 192.168.0.0/16
	if ip4[0] == 192 && ip4[1] == 168 {
		return true
	}

	return false
}

// IsBrowser detects if the request is from a web browser
// AI.md requirements: Content negotiation based on Accept header first, then User-Agent
func IsBrowser(r *http.Request) bool {
	// Priority 1: Check Accept header (SPEC requirement)
	accept := r.Header.Get("Accept")
	if accept != "" {
		// Explicit text/html request = browser behavior
		if contains(accept, "text/html") {
			return true
		}
		// Explicit text/plain or application/json = non-browser
		if contains(accept, "text/plain") || contains(accept, "application/json") {
			return false
		}
	}

	// Priority 2: Check User-Agent for browser detection
	userAgent := r.Header.Get("User-Agent")
	if userAgent == "" {
		return false
	}

	// Simple browser detection
	ua := userAgent
	return contains(ua, "Mozilla") &&
		(contains(ua, "Chrome") || contains(ua, "Firefox") || contains(ua, "Safari") || contains(ua, "Edge"))
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && findSubstring(s, substr)
}

// IsDockerized checks if running inside a Docker container
// AI.md: Detect container environment at runtime
func IsDockerized() bool {
	// Check for Docker-specific files
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	// Check cgroup for docker
	if data, err := os.ReadFile("/proc/1/cgroup"); err == nil {
		return strings.Contains(string(data), "docker") ||
			strings.Contains(string(data), "containerd")
	}
	return false
}

// GetDockerGatewayIP detects the Docker gateway IP at runtime
// AI.md: Host-specific values MUST be detected at runtime, NEVER hardcoded
func GetDockerGatewayIP() string {
	// Try to get default gateway from routing table
	// This works in most Docker environments
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}

	lines := strings.Split(string(data), "\n")
	for _, line := range lines[1:] { // Skip header
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			// Default route has destination 00000000
			if fields[1] == "00000000" {
				// Gateway is in hex, need to parse it
				gateway := fields[2]
				if len(gateway) == 8 {
					// Parse little-endian hex IP
					ip := parseHexIP(gateway)
					if ip != "" {
						return ip
					}
				}
			}
		}
	}
	return ""
}

// parseHexIP converts a hex route IP to dotted decimal
func parseHexIP(hex string) string {
	if len(hex) != 8 {
		return ""
	}
	// Linux stores IPs in little-endian hex
	var bytes [4]byte
	for i := 0; i < 4; i++ {
		var b int
		_, _ = fmt.Sscanf(hex[i*2:i*2+2], "%02X", &b)
		bytes[3-i] = byte(b)
	}
	return fmt.Sprintf("%d.%d.%d.%d", bytes[0], bytes[1], bytes[2], bytes[3])
}

// GetDockerBridgeIPs returns common Docker bridge IPs for localhost checking
// AI.md: These are detected ranges, not hardcoded specific IPs
func GetDockerBridgeIPs() []string {
	ips := []string{}

	// Try to detect actual gateway first
	if gw := GetDockerGatewayIP(); gw != "" {
		ips = append(ips, gw)
	}

	// Also check common Docker network ranges (172.16.0.0/12)
	// These are fallbacks for environments where route parsing fails
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				ip := ipnet.IP.To4()
				if ip != nil && ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31 {
					// This is a Docker bridge network range
					// The gateway is typically .1
					gwIP := fmt.Sprintf("%d.%d.%d.1", ip[0], ip[1], ip[2])
					found := false
					for _, existing := range ips {
						if existing == gwIP {
							found = true
							break
						}
					}
					if !found {
						ips = append(ips, gwIP)
					}
				}
			}
		}
	}

	return ips
}

// IsTorAvailable checks if Tor binary is available on the system
// AI.md requirements: Tor hidden service auto-enabled when Tor binary found
func IsTorAvailable() bool {
	// Check common Tor binary locations
	torPaths := []string{"tor", "/usr/bin/tor", "/usr/local/bin/tor"}
	for _, path := range torPaths {
		if _, err := exec.LookPath(path); err == nil {
			return true
		}
	}
	return false
}
