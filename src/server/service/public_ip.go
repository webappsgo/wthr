package service

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

var publicIPLookupServices = []string{
	"http://ifcfg.us",
	"http://ifconfig.co",
	"http://ifconfig.me/ip",
	"http://api.ipify.org",
	"http://icanhazip.com",
	"http://checkip.amazonaws.com",
}

type PublicIPSnapshot struct {
	IPv4        string
	IPv6        string
	LastChecked time.Time
}

var publicIPSnapshot atomic.Pointer[PublicIPSnapshot]

func GetPublicIPSnapshot() (PublicIPSnapshot, bool) {
	snapshot := publicIPSnapshot.Load()
	if snapshot == nil {
		return PublicIPSnapshot{}, false
	}
	return *snapshot, true
}

func RefreshPublicIPSnapshot() error {
	ips, err := discoverPublicIPs(publicIPLookupServices, getLocalGlobalIPv6)
	if err != nil {
		return err
	}
	snapshot := PublicIPSnapshot{LastChecked: time.Now().UTC()}
	for _, ip := range ips {
		if ip.To4() != nil {
			snapshot.IPv4 = ip.String()
		} else {
			snapshot.IPv6 = ip.String()
		}
	}
	publicIPSnapshot.Store(&snapshot)
	return nil
}

func discoverPublicIPs(services []string, ipv6Fallback func() net.IP) ([]net.IP, error) {
	var ips []net.IP
	for _, network := range []string{"tcp4", "tcp6"} {
		if ip := fetchFirstPublicIP(services, network); ip != nil {
			ips = append(ips, ip)
		}
	}
	hasIPv6 := false
	for _, ip := range ips {
		hasIPv6 = hasIPv6 || ip.To4() == nil
	}
	if !hasIPv6 && ipv6Fallback != nil {
		if ip := ipv6Fallback(); ip != nil {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		return nil, errors.New("failed to discover public IP")
	}
	return ips, nil
}

func fetchFirstPublicIP(services []string, network string) net.IP {
	for _, serviceURL := range services {
		ip := fetchPublicIP(serviceURL, network)
		if ip == nil {
			continue
		}
		if network == "tcp4" && ip.To4() != nil || network == "tcp6" && ip.To4() == nil {
			return ip
		}
	}
	return nil
}

func fetchPublicIP(serviceURL, network string) net.IP {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, address)
		},
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: transport}
	defer transport.CloseIdleConnections()
	response, err := client.Get(serviceURL)
	if err != nil {
		return nil
	}
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 64))
	closeErr := response.Body.Close()
	if err != nil || closeErr != nil {
		return nil
	}
	return net.ParseIP(strings.TrimSpace(string(body)))
}

func getLocalGlobalIPv6() net.IP {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addresses, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, address := range addresses {
			var ip net.IP
			switch value := address.(type) {
			case *net.IPNet:
				ip = value.IP
			case *net.IPAddr:
				ip = value.IP
			}
			if isPublicIPv6(ip) {
				return ip
			}
		}
	}
	return nil
}

func isPublicIPv6(ip net.IP) bool {
	return ip != nil && ip.To4() == nil && ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() && !isUniqueLocalIPv6(ip)
}

func isUniqueLocalIPv6(ip net.IP) bool {
	return len(ip) == net.IPv6len && ip[0]&0xfe == 0xfc
}
