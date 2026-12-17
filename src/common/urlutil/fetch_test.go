package urlutil

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

func TestDefaultFetchRemoteImageConfig(t *testing.T) {
	cfg := DefaultFetchRemoteImageConfig()
	if cfg.MaxSize != 10<<20 || cfg.Timeout != 30*time.Second || len(cfg.AllowedSchemes) != 1 || cfg.AllowedSchemes[0] != "https" {
		t.Fatalf("unexpected safe defaults: %+v", cfg)
	}
	if got := normalizeConfig(FetchRemoteImageConfig{}); got.MaxSize != cfg.MaxSize || got.Timeout != cfg.Timeout {
		t.Fatalf("empty config did not receive defaults: %+v", got)
	}
	custom := FetchRemoteImageConfig{MaxSize: 1024, Timeout: time.Second, AllowedTypes: []string{"image/png"}, AllowedSchemes: []string{"https", "http"}}
	if got := normalizeConfig(custom); got.MaxSize != custom.MaxSize || got.Timeout != custom.Timeout || len(got.AllowedTypes) != 1 || got.AllowedTypes[0] != "image/png" || len(got.AllowedSchemes) != 2 {
		t.Fatalf("custom config values were not preserved: %+v", got)
	}
}

func TestValidateRemoteURLRejectsUnsafeTargets(t *testing.T) {
	cfg := DefaultFetchRemoteImageConfig()
	for _, rawURL := range []string{
		"http://example.com/image.png",
		"https://user:pass@example.com/image.png",
		"https://localhost/image.png",
		"https://127.0.0.1/image.png",
		"https://[::1]/image.png",
		"https://service.local/image.png",
		"https://service.internal/image.png",
		"file:///etc/passwd",
	} {
		t.Run(rawURL, func(t *testing.T) {
			if err := ValidateRemoteURL(rawURL, cfg); err == nil {
				t.Errorf("ValidateRemoteURL(%q) unexpectedly allowed target", rawURL)
			}
		})
	}
}

func TestValidateRemoteURLAcceptsPublicIPAddresses(t *testing.T) {
	for _, rawURL := range []string{
		"https://93.184.216.34/image.png",
		"https://[2606:2800:220:1:248:1893:25c8:1946]/image.png",
	} {
		if err := ValidateRemoteURL(rawURL, DefaultFetchRemoteImageConfig()); err != nil {
			t.Errorf("ValidateRemoteURL(%q): %v", rawURL, err)
		}
	}
}

func TestFetchRemoteImageRejectsUnsafeTargetsBeforeRequesting(t *testing.T) {
	for _, rawURL := range []string{
		"not-a-url",
		"http://example.com/image.png",
		"https://localhost/image.png",
		"https://127.0.0.1/image.png",
		"https://[::1]/image.png",
	} {
		t.Run(rawURL, func(t *testing.T) {
			data, contentType, err := FetchRemoteImage(context.Background(), rawURL, FetchRemoteImageConfig{})
			if err == nil {
				t.Fatalf("FetchRemoteImage(%q) unexpectedly succeeded", rawURL)
			}
			if data != nil || contentType != "" {
				t.Fatalf("FetchRemoteImage(%q) returned partial content %q (%q)", rawURL, data, contentType)
			}
		})
	}
}

func TestDetectedImageContentTypeNormalizesIcon(t *testing.T) {
	got := detectedImageContentType([]byte{0, 0, 1, 0, 1, 0, 0, 0})
	if got != "image/x-icon" {
		t.Fatalf("icon content type = %q, want image/x-icon", got)
	}
	if got := detectedImageContentType([]byte("plain text")); got != "text/plain" {
		t.Fatalf("plain text content type = %q, want text/plain", got)
	}
}

func TestPublicIPAllowsOnlyGlobalUnicastAddresses(t *testing.T) {
	tests := []struct {
		name string
		ip   string
		want bool
	}{
		{name: "public IPv4", ip: "93.184.216.34", want: true},
		{name: "public IPv6", ip: "2606:2800:220:1:248:1893:25c8:1946", want: true},
		{name: "private IPv4", ip: "10.0.0.1"},
		{name: "loopback IPv4", ip: "127.0.0.1"},
		{name: "link-local IPv4", ip: "169.254.1.1"},
		{name: "multicast IPv4", ip: "224.0.0.1"},
		{name: "unspecified IPv4", ip: "0.0.0.0"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := publicIP(netip.MustParseAddr(test.ip)); got != test.want {
				t.Errorf("publicIP(%q) = %t, want %t", test.ip, got, test.want)
			}
		})
	}
	if publicIP(netip.Addr{}) {
		t.Error("publicIP accepted an invalid address")
	}
}
