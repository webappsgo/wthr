package util

import "testing"

func TestBannerProto(t *testing.T) {
	if got := BannerProto(true); got != "https" {
		t.Errorf("BannerProto(true) = %q, want https", got)
	}
	if got := BannerProto(false); got != "http" {
		t.Errorf("BannerProto(false) = %q, want http", got)
	}
}

func TestBannerListenURL(t *testing.T) {
	tests := []struct {
		name  string
		proto string
		host  string
		port  int
		want  string
	}{
		{"http default port", "http", "example.com", 80, "http://example.com"},
		{"https default port", "https", "example.com", 443, "https://example.com"},
		{"explicit port", "http", "example.com", 8080, "http://example.com:8080"},
		{"bare IPv6", "http", "2001:db8::1", 8080, "http://[2001:db8::1]:8080"},
		{"bracketed IPv6", "http", "[2001:db8::1]", 8080, "http://[2001:db8::1]:8080"},
		{"IPv4", "http", "192.0.2.10", 8080, "http://192.0.2.10:8080"},
		{"empty host", "http", "", 8080, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := BannerListenURL(test.proto, test.host, test.port); got != test.want {
				t.Errorf("BannerListenURL(%q, %q, %d) = %q, want %q", test.proto, test.host, test.port, got, test.want)
			}
		})
	}
}
