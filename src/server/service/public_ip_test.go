package service

import (
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestPublicIPLookupServiceOrderAndTransport(t *testing.T) {
	want := []string{
		"http://ifcfg.us",
		"http://ifconfig.co",
		"http://ifconfig.me/ip",
		"http://api.ipify.org",
		"http://icanhazip.com",
		"http://checkip.amazonaws.com",
	}
	if !reflect.DeepEqual(publicIPLookupServices, want) {
		t.Fatalf("publicIPLookupServices = %#v, want %#v", publicIPLookupServices, want)
	}
}

func TestRefreshPublicIPSnapshotStoresTheSuccessfulLookup(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("203.0.113.14\n"))
	}))
	defer server.Close()

	previousServices := publicIPLookupServices
	previousSnapshot := publicIPSnapshot.Load()
	publicIPLookupServices = []string{server.URL}
	t.Cleanup(func() {
		publicIPLookupServices = previousServices
		publicIPSnapshot.Store(previousSnapshot)
	})

	if err := RefreshPublicIPSnapshot(); err != nil {
		t.Fatalf("RefreshPublicIPSnapshot() error = %v", err)
	}
	snapshot, ok := GetPublicIPSnapshot()
	if !ok || snapshot.IPv4 != "203.0.113.14" || snapshot.LastChecked.IsZero() {
		t.Fatalf("GetPublicIPSnapshot() = %+v, %t", snapshot, ok)
	}
}

func TestDiscoverPublicIPsSkipsNon200AndUsesIPv6Fallback(t *testing.T) {
	var requested []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested = append(requested, r.URL.Path)
		if r.URL.Path == "/forbidden" {
			http.Error(w, "not available", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("198.51.100.24\n"))
	}))
	defer server.Close()

	ips, err := discoverPublicIPs([]string{server.URL + "/forbidden", server.URL + "/address"}, func() net.IP {
		return net.ParseIP("2001:db8::24")
	})
	if err != nil {
		t.Fatalf("discoverPublicIPs() error = %v", err)
	}
	if len(ips) != 2 || ips[0].String() != "198.51.100.24" || ips[1].String() != "2001:db8::24" {
		t.Fatalf("discoverPublicIPs() = %v, want IPv4 answer plus IPv6 fallback", ips)
	}
	if want := []string{"/forbidden", "/address"}; !reflect.DeepEqual(requested, want) {
		t.Fatalf("service requests = %#v, want %#v", requested, want)
	}
}

func TestFetchFirstPublicIPRejectsNonAddressResponses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("address: 203.0.113.9"))
	}))
	defer server.Close()

	if got := fetchFirstPublicIP([]string{server.URL}, "tcp4"); got != nil {
		t.Fatalf("fetchFirstPublicIP() = %v, want no answer for non-address response", got)
	}
}

func TestIsPublicIPv6(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{name: "global unicast", ip: "2001:db8::1", want: true},
		{name: "link local", ip: "fe80::1"},
		{name: "unique local", ip: "fc00::1"},
		{name: "IPv4 mapped", ip: "::ffff:192.0.2.1"},
		{name: "invalid", ip: "not an IP"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := isPublicIPv6(net.ParseIP(test.ip)); got != test.want {
				t.Fatalf("isPublicIPv6(%q) = %t, want %t", test.ip, got, test.want)
			}
		})
	}
}
