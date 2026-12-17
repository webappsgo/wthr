package banner

import (
	"strings"
	"testing"
)

func TestRenderServerBannerKeepsLinesAndFirstRunDisclosureOrdered(t *testing.T) {
	info := ServerBannerInfo{
		AppName:         "wthr",
		Version:         "1.2.3",
		AppMode:         "production",
		StartupDatetime: "December 05, 2026 at 12:00:00 UTC",
		URLs:            []string{"https://weather.example", "http://weather.example:8080"},
		OnionURL:        "http://example.onion",
		I2PURL:          "http://example.b32.i2p",
		AdminToken:      "adm_tokenvalue",
		SetupURL:        "https://weather.example/server/administration/setup",
		RunUser:         "operator",
		RunGroup:        "webapps",
		GlobalIP:        "203.0.113.5",
		Listeners:       []string{"8080"},
	}
	banner := serverBanner(info)
	var lines []string
	for _, group := range banner.Groups {
		for _, line := range group {
			lines = append(lines, line.Plain)
		}
	}
	got := strings.Join(append(lines, banner.After...), "\n")

	ordered := []string{
		"wthr: 1.2.3",
		"mode: production",
		"running as: operator webapps",
		"listening on: 203.0.113.5:8080",
		"http://example.onion",
		"http://example.b32.i2p",
		"https://weather.example",
		"http://weather.example:8080",
		"token: adm_tokenvalue (shown once)",
		"started on December 05, 2026 at 12:00:00 UTC",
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
	if banner.Micro != "wthr" || banner.MicroURL != "https://weather.example" {
		t.Fatalf("small banner = %q %q, want app and first URL", banner.Micro, banner.MicroURL)
	}
}
