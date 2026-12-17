package util

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"golang.org/x/net/publicsuffix"
)

var learnedURLState = struct {
	sync.Mutex
	samples map[string][]time.Time
	hosts   map[string]bool
	scheme  string
}{samples: make(map[string][]time.Time), hosts: make(map[string]bool)}

// StartupScheme resolves the scheme for URLs built without a request.
func StartupScheme(cfg *config.AppConfig) string {
	if cfg != nil {
		if config.IsValidPublicOrigin(cfg.Server.PublicOrigin, cfg) && strings.HasPrefix(strings.ToLower(cfg.Server.PublicOrigin), "https://") {
			return "https"
		}
		if config.IsValidPublicOrigin(cfg.Server.PublicOrigin, cfg) && strings.HasPrefix(strings.ToLower(cfg.Server.PublicOrigin), "http://") {
			return "http"
		}
		if cfg.Server.SSL.Enabled || configuredHTTPSListener(cfg.Server.Port) {
			return "https"
		}
	}
	learnedURLState.Lock()
	scheme := learnedURLState.scheme
	learnedURLState.Unlock()
	if scheme != "" {
		return scheme
	}
	return "http"
}

func rememberTrustedProxyScheme(scheme string) {
	if scheme != "http" && scheme != "https" {
		return
	}
	learnedURLState.Lock()
	learnedURLState.scheme = scheme
	learnedURLState.Unlock()
}

// SetLearnedURLScheme restores the most recently observed trusted-proxy scheme.
func SetLearnedURLScheme(scheme string) {
	if scheme != "" && scheme != "http" && scheme != "https" {
		return
	}
	learnedURLState.Lock()
	learnedURLState.scheme = scheme
	learnedURLState.Unlock()
}

func configuredListenerPort(port interface{}) string {
	value := strings.TrimSpace(strings.Trim(fmt.Sprint(port), "[]"))
	if strings.Contains(value, ",") {
		return strings.TrimSpace(strings.Split(value, ",")[0])
	}
	return value
}

func configuredHTTPSListener(port interface{}) bool {
	parts := strings.Split(strings.TrimSpace(fmt.Sprint(port)), ",")
	if len(parts) == 1 {
		value, err := strconv.Atoi(strings.TrimSpace(parts[0]))
		return err == nil && value == 443
	}
	if len(parts) == 2 {
		value, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		return err == nil && value > 0 && value <= 65535
	}
	return false
}

func configuredListenerPortForScheme(port interface{}, scheme string) string {
	parts := strings.Split(strings.TrimSpace(fmt.Sprint(port)), ",")
	if len(parts) == 2 && scheme == "https" {
		return strings.TrimSpace(parts[1])
	}
	return configuredListenerPort(port)
}

func trustedRequestScheme(r *http.Request) string {
	if r == nil {
		return ""
	}
	value := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]))
	if value == "http" || value == "https" {
		return value
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Ssl")), "on") {
		return "https"
	}
	value = strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Url-Scheme"), ",")[0]))
	if value == "http" || value == "https" {
		return value
	}
	if r.TLS != nil {
		return "https"
	}
	return ""
}

func normalizeURLHost(value string) (string, string, bool) {
	value = strings.TrimSpace(strings.Split(value, ",")[0])
	if value == "" || strings.ContainsAny(value, "/?#@ \t\r\n") {
		return "", "", false
	}
	host, port, err := net.SplitHostPort(value)
	if err != nil {
		host, port = strings.Trim(value, "[]"), ""
	}
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || (!validURLHostname(host) && net.ParseIP(host) == nil) {
		return "", "", false
	}
	if port != "" && !validURLPort(port) {
		return "", "", false
	}
	return host, port, true
}

func validURLHostname(host string) bool {
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
				return false
			}
		}
	}
	return true
}

func validURLPort(port string) bool {
	value, err := strconv.Atoi(port)
	return err == nil && value > 0 && value <= 65535
}

func requestURLHostAllowed(host string, cfg *config.AppConfig) bool {
	domains := NormalizeDomainEntries(os.Getenv("DOMAIN"))
	if configuredDomain(host, domains) {
		return true
	}
	wildcard := inferredURLWildcard(domains)
	if wildcard != "" && hostMatchesURLWildcard(host, wildcard) {
		return true
	}
	if cfg != nil && cfg.Server.PublicOrigin != "" {
		if origin, err := url.Parse(cfg.Server.PublicOrigin); err == nil && strings.EqualFold(origin.Hostname(), host) {
			return true
		}
	}
	learnedURLState.Lock()
	learned := learnedURLState.hosts[host]
	learnedURLState.Unlock()
	if learned || OverlayHostFromRequest(&http.Request{Host: host}) != "" {
		return true
	}
	if len(domains) != 0 || (cfg != nil && cfg.Server.PublicOrigin != "") {
		return false
	}
	return isSelfIdentityHost(host)
}

func isSelfIdentityHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return true
		}
		interfaces, err := net.InterfaceAddrs()
		if err != nil {
			return false
		}
		for _, address := range interfaces {
			var local net.IP
			switch value := address.(type) {
			case *net.IPNet:
				local = value.IP
			case *net.IPAddr:
				local = value.IP
			}
			if local != nil && local.Equal(ip) {
				return true
			}
		}
		return false
	}
	hostname, err := os.Hostname()
	return err == nil && strings.EqualFold(strings.TrimSuffix(hostname, "."), host)
}

func proxyURLHostAllowed(host string, cfg *config.AppConfig) bool {
	domains := NormalizeDomainEntries(os.Getenv("DOMAIN"))
	if len(domains) == 0 || requestURLHostAllowed(host, cfg) {
		return true
	}
	return cfg != nil && cfg.Server.URLDetection.Learning && len(domains) == 1 && host != domains[0] && strings.HasSuffix(host, "."+domains[0])
}

func configuredDomain(host string, domains []string) bool {
	for _, domain := range domains {
		if host == domain {
			return true
		}
	}
	return false
}

func inferredURLWildcard(domains []string) string {
	learnedURLState.Lock()
	defer learnedURLState.Unlock()
	counts := make(map[string]int)
	strictSubdomains := make(map[string]bool)
	for host := range learnedURLState.hosts {
		base, err := publicsuffix.EffectiveTLDPlusOne(host)
		if err == nil {
			counts[base]++
			strictSubdomains[base] = strictSubdomains[base] || host != base
		}
	}
	for _, domain := range domains {
		base, err := publicsuffix.EffectiveTLDPlusOne(domain)
		if err == nil {
			counts[base]++
			strictSubdomains[base] = strictSubdomains[base] || domain != base
		}
	}
	var candidates []string
	for base, count := range counts {
		if count >= 2 && strictSubdomains[base] {
			candidates = append(candidates, base)
		}
	}
	sort.Strings(candidates)
	if len(candidates) == 0 {
		return ""
	}
	return "*." + candidates[0]
}

// DetectedURLDomains returns configured and confirmed trusted-proxy hosts.
func DetectedURLDomains() []string {
	domains := make(map[string]bool)
	for _, host := range NormalizeDomainEntries(os.Getenv("DOMAIN")) {
		domains[host] = true
	}
	learnedURLState.Lock()
	for host := range learnedURLState.hosts {
		domains[host] = true
	}
	learnedURLState.Unlock()
	result := make([]string, 0, len(domains))
	for host := range domains {
		result = append(result, host)
	}
	sort.Strings(result)
	return result
}

// InferredURLWildcard returns the current validated wildcard candidate.
func InferredURLWildcard() string {
	return inferredURLWildcard(NormalizeDomainEntries(os.Getenv("DOMAIN")))
}

func hostMatchesURLWildcard(host, wildcard string) bool {
	base := strings.TrimPrefix(wildcard, "*.")
	return base != "" && strings.HasSuffix(host, "."+base)
}

// ObserveTrustedURLHost records a sample from a request whose peer is trusted.
func ObserveTrustedURLHost(value string) bool {
	cfg := config.GetGlobalConfig()
	if cfg == nil || !cfg.Server.URLDetection.Learning {
		return false
	}
	host, _, ok := normalizeURLHost(value)
	if !ok {
		return false
	}
	domains := NormalizeDomainEntries(os.Getenv("DOMAIN"))
	if len(domains) >= 2 || (len(domains) == 1 && (host == domains[0] || !strings.HasSuffix(host, "."+domains[0]))) {
		return false
	}
	window, err := time.ParseDuration(cfg.Server.URLDetection.SampleWindow)
	if err != nil || window <= 0 {
		window = 5 * time.Minute
	}
	minimum := cfg.Server.URLDetection.MinSamples
	if minimum < 1 {
		minimum = 3
	}
	now := time.Now()
	learnedURLState.Lock()
	samples := learnedURLState.samples[host][:0]
	for _, observed := range learnedURLState.samples[host] {
		if now.Sub(observed) <= window {
			samples = append(samples, observed)
		}
	}
	samples = append(samples, now)
	learnedURLState.samples[host] = samples
	confirmed := len(samples) >= minimum
	newHost := confirmed && !learnedURLState.hosts[host]
	if confirmed && cfg.Server.URLDetection.LiveReload {
		learnedURLState.hosts[host] = true
	}
	learnedURLState.Unlock()
	if newHost && cfg.Server.URLDetection.LogChanges {
		log.Printf("INFO: learned public host %s from trusted proxy samples", host)
	}
	return confirmed
}

// SetLearnedURLHosts restores durable trusted-proxy observations.
func SetLearnedURLHosts(hosts []string) {
	learnedURLState.Lock()
	defer learnedURLState.Unlock()
	learnedURLState.hosts = make(map[string]bool, len(hosts))
	learnedURLState.samples = make(map[string][]time.Time)
	learnedURLState.scheme = ""
	for _, value := range hosts {
		if host, _, ok := normalizeURLHost(value); ok {
			learnedURLState.hosts[host] = true
		}
	}
}
