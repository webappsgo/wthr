package banner

import (
	"strings"
	"testing"
)

func TestRenderServerBannerKeepsLinesAndFirstRunDisclosureOrdered(t *testing.T) {
	got := RenderServerBanner(ServerBannerInfo{
		AppName:         "wthr",
		Version:         "1.2.3",
		AppMode:         "production",
		StartupDatetime: "December 05, 2026 at 12:00:00 UTC",
		URLs:            []string{"https://weather.example", "http://weather.example:8080"},
		OnionURL:        "http://example.onion",
		I2PURL:          "http://example.b32.i2p",
		AdminToken:      "adm_tokenvalue",
		SetupURL:        "https://weather.example/server/administration/setup",
	})

	ordered := []string{
		"wthr · 1.2.3",
		"Running in mode: production",
		"Tor: http://example.onion",
		"I2P: http://example.b32.i2p",
		"Listening on https://weather.example",
		"Listening on http://weather.example:8080",
		"Server started on December 05, 2026 at 12:00:00 UTC",
		"Admin token (shown once): adm_tokenvalue",
		"Setup URL: https://weather.example/server/administration/setup",
	}
	last := -1
	for _, line := range ordered {
		current := strings.Index(got, line)
		if current < 0 || current <= last {
			t.Fatalf("banner line %q has position %d after %d in:\n%s", line, current, last, got)
		}
		last = current
	}
	if strings.Contains(got, "Setup token") || strings.Contains(got, "setup-token") {
		t.Fatalf("setup token leaked into banner:\n%s", got)
	}
}

func TestRenderServerBannerSmallLayoutUsesFirstURL(t *testing.T) {
	banner := serverBanner(ServerBannerInfo{
		AppName: "wthr",
		URLs:    []string{"https://weather.example", "http://weather.example:8080"},
	})
	if want := "wthr https://weather.example"; banner.Micro != want {
		t.Fatalf("small banner = %q, want %q", banner.Micro, want)
	}
}
