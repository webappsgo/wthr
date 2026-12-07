package config

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

var publicOriginDevTLDs = map[string]bool{
	"test": true, "example": true, "invalid": true, "local": true,
	"lan": true, "internal": true, "home": true, "localdomain": true,
	"home.arpa": true, "intranet": true, "corp": true, "private": true,
}

// IsValidPublicOrigin validates a fixed public origin without permitting a
// request path, userinfo, query, fragment, or an unsafe clearnet HTTP origin.
func IsValidPublicOrigin(value string, cfg *AppConfig) bool {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.Path != "" || parsed.Host == "" {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if host == "" || !validPublicOriginHost(host, cfg) {
		return false
	}
	private := host == "localhost"
	if address, parseErr := netip.ParseAddr(host); parseErr == nil {
		private = address.IsLoopback() || address.IsPrivate() || isOwnPublicOriginAddress(address)
	}
	if parsed.Scheme != "https" && (parsed.Scheme != "http" || !private && !strings.HasSuffix(host, ".onion") && !strings.HasSuffix(host, ".i2p")) {
		return false
	}
	if port := parsed.Port(); port != "" {
		portNumber, parseErr := strconv.Atoi(port)
		if parseErr != nil || portNumber < 1 || portNumber > 65535 {
			return false
		}
	}
	return true
}

func validPublicOriginHost(host string, cfg *AppConfig) bool {
	if address, err := netip.ParseAddr(host); err == nil {
		return address.IsLoopback() || address.IsPrivate() || isOwnPublicOriginAddress(address)
	}
	if host == "localhost" {
		return cfg != nil && strings.EqualFold(cfg.Server.Mode, "development")
	}
	if strings.HasSuffix(host, ".onion") || strings.HasSuffix(host, ".i2p") || strings.HasSuffix(host, ".exit") {
		return validPublicHostname(host)
	}
	if !validPublicHostname(host) {
		return false
	}
	devMode := cfg != nil && strings.EqualFold(cfg.Server.Mode, "development")
	if devMode && strings.HasSuffix(host, ".wthr") {
		return true
	}
	suffix, icann := publicsuffix.PublicSuffix(host)
	if publicOriginDevTLDs[suffix] {
		return devMode
	}
	if !icann {
		return false
	}
	registered, err := publicsuffix.EffectiveTLDPlusOne(host)
	return err == nil && registered != "" && suffix != ""
}

func validPublicHostname(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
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

func isOwnPublicOriginAddress(address netip.Addr) bool {
	interfaces, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, item := range interfaces {
		prefix, parseErr := netip.ParsePrefix(item.String())
		if parseErr == nil && prefix.Addr().Unmap() == address.Unmap() {
			return true
		}
	}
	return false
}
