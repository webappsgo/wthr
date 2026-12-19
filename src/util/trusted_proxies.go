package util

import (
	"net"
	"net/http"
	"net/netip"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

// alwaysTrustedCIDRs are the private/link-local ranges AI.md requirements marks as
// trusted with no config: loopback, RFC 1918 IPv4, RFC 4193 IPv6 ULA, and
// link-local (IPv4 + IPv6).
var alwaysTrustedCIDRs = mustParseCIDRs(
	"127.0.0.0/8",
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"fc00::/7",
	"169.254.0.0/16",
	"fe80::/10",
)

func mustParseCIDRs(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			// Constant list, verified at compile time by tests; a bad entry
			// here is a programmer error, not a runtime condition.
			panic("util: invalid trusted-proxy CIDR literal: " + c)
		}
		nets = append(nets, n)
	}
	return nets
}

// sameSlash24 reports whether ip is in the configured listener's /24 (IPv4)
// or /64 (IPv6), as required for containerized proxy sidecars.
func sameSlash24(ip net.IP, listenAddr string) bool {
	host := listenAddr
	if h, _, err := net.SplitHostPort(listenAddr); err == nil {
		host = h
	}

	listenIP := net.ParseIP(host)
	if listenIP == nil || listenIP.IsUnspecified() {
		return false
	}
	if peer4, listen4 := ip.To4(), listenIP.To4(); peer4 != nil && listen4 != nil {
		return peer4[0] == listen4[0] && peer4[1] == listen4[1] && peer4[2] == listen4[2]
	}
	if ip.To4() != nil || listenIP.To4() != nil {
		return false
	}
	peer16, listen16 := ip.To16(), listenIP.To16()
	if peer16 == nil || listen16 == nil {
		return false
	}
	for i := 0; i < 8; i++ {
		if peer16[i] != listen16[i] {
			return false
		}
	}
	return true
}

// isTrustedPeer reports whether remoteAddr (the original, unrewritten TCP
// peer — see AI.md requirements "Middleware ordering") is allowed to set
// forwarded/real-IP headers: always-trusted private/link-local ranges, the
// same /24 as the configured listen address, or an entry in
// server.trusted_proxies.additional (IP or CIDR).
func isTrustedPeer(remoteAddr string) bool {
	addr, ok := NormalizeClientIP(remoteAddr)
	if !ok {
		return false
	}
	return isTrustedAddr(addr)
}

// IsTrustedProxyPeer reports whether the immediate TCP peer of a request passes the
// trusted_proxies gate, so a handler or middleware may read proxy-supplied headers.
func IsTrustedProxyPeer(r *http.Request) bool {
	return r != nil && isTrustedPeer(r.RemoteAddr)
}

// isTrustedAddr is the trusted_proxies gate for one already-normalized address,
// used for the TCP peer and for every hop of a forwarded chain.
func isTrustedAddr(addr netip.Addr) bool {
	ip := net.IP(addr.AsSlice())

	if ip.IsLoopback() {
		return true
	}

	for _, n := range alwaysTrustedCIDRs {
		if n.Contains(ip) {
			return true
		}
	}

	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return false
	}

	if cfg.Server.Address != "" && sameSlash24(ip, cfg.Server.Address) {
		return true
	}

	for _, entry := range cfg.Server.TrustedProxies.Additional {
		if entry == "" {
			continue
		}

		// IP literal.
		if entryIP := net.ParseIP(entry); entryIP != nil {
			if entryIP.Equal(ip) {
				return true
			}
			continue
		}

		// CIDR.
		if _, n, err := net.ParseCIDR(entry); err == nil {
			if n.Contains(ip) {
				return true
			}
			continue
		}

		// Invalid entries are ignored. Configuration validation reports them.
	}

	return false
}

// TrustedGetClientIP resolves the real client IP per AI.md requirements "Client IP
// Detection": the TCP peer must pass the trusted_proxies gate before any proxy
// header is read, and the forwarded chain is walked from the right. An untrusted
// peer's headers are ignored entirely and the normalized peer address is used.
func TrustedGetClientIP(r *http.Request) string {
	if strings.HasPrefix(r.RemoteAddr, "tor:") {
		return r.RemoteAddr
	}
	peer, ok := NormalizeClientIP(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}
	if !isTrustedAddr(peer) {
		return peer.String()
	}
	header := "auto"
	if cfg := config.GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Server.TrustedProxies.ClientIPHeader) != "" {
		header = strings.TrimSpace(cfg.Server.TrustedProxies.ClientIPHeader)
	}
	if client, found := clientIPFromHeaders(r.Header, header, peer); found {
		return client.String()
	}
	return peer.String()
}

// TrustedIsHTTPS reports whether the request reached the server over TLS,
// honoring X-Forwarded-Proto/X-Forwarded-Ssl only when the immediate TCP peer
// passes the trusted_proxies gate (AI.md requirements/12). Without the gate any peer
// could forge an HTTPS request and pin a two-year HSTS policy on the host.
func TrustedIsHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if !isTrustedPeer(r.RemoteAddr) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Ssl")), "on")
}

// TrustedGetHostFromRequest resolves the hostname, honoring
// X-Forwarded-Host/X-Real-Host/X-Original-Host headers only when the immediate
// TCP peer (r.RemoteAddr) passes the trusted_proxies gate (AI.md requirements/12).
// Untrusted peers' host headers are dropped and GetFQDN() is used directly —
// an attacker reaching the binary without going through a trusted proxy cannot
// forge the apparent hostname, preventing header-injection attacks on redirects,
// CORS origin validation, and user-visible links.
// Tor and I2P overlay networks bypass the gate entirely (priority 0, per PART 32).
func TrustedGetHostFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}

	// Overlay networks (Tor/I2P) win over every proxy header, with no trust check
	// (AI.md requirements/32: overlay detection is priority 0).
	if overlay := OverlayHostFromRequest(r); overlay != "" {
		return overlay
	}

	// Only honor X-Forwarded-Host/X-Real-Host/X-Original-Host from trusted peers.
	if isTrustedPeer(r.RemoteAddr) {
		for _, header := range []string{"X-Forwarded-Host", "X-Real-Host", "X-Original-Host"} {
			if host := r.Header.Get(header); host != "" {
				// Strip port if present.
				if h, _, err := net.SplitHostPort(host); err == nil {
					return h
				}
				return host
			}
		}
	}

	// Fall back to static FQDN resolution when untrusted or headers empty.
	return GetFQDN()
}
