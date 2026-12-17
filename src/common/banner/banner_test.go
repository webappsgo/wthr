package banner

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func TestRenderBannerLayouts(t *testing.T) {
	banner := Banner{
		Groups: [][]Line{
			{{Plain: "wthr · 1.2.3", Fancy: "🚀 wthr · 📦 1.2.3"}},
			{{Icon: "🔒", Plain: "Running in mode: production"}},
			{{Icon: "📡", Plain: "Listening on https://weather.example"}, {Icon: "✅", Plain: "Server started on December 05, 2026 at 12:00:00 UTC"}},
		},
		Micro: "wthr https://weather.example",
		After: []string{"Admin token (shown once): adm_example", "Setup URL: https://weather.example/setup"},
	}
	tests := []struct {
		name       string
		width      int
		plain      bool
		contains   []string
		notContain []string
	}{
		{name: "plain", width: 100, plain: true, contains: []string{"wthr · 1.2.3", "Running in mode: production", "Admin token (shown once)", "Setup URL:"}, notContain: []string{"🚀", "╭"}},
		{name: "micro", width: 39, contains: []string{"wthr https://weather.example", "Setup URL:"}, notContain: []string{"Running in mode", "🚀"}},
		{name: "medium", width: 59, contains: []string{"wthr · 1.2.3", "Running in mode: production", "Listening on"}, notContain: []string{"🚀", "╭"}},
		{name: "large", width: 79, contains: []string{"🚀 wthr · 📦 1.2.3", "🔒 Running in mode", "📡 Listening on"}, notContain: []string{"╭"}},
		{name: "xlarge", width: 100, contains: []string{"╭", "╰", "🚀 wthr · 📦 1.2.3"}, notContain: []string{"├"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := renderAtWidth(banner, test.width, test.plain)
			for _, expected := range test.contains {
				if !strings.Contains(got, expected) {
					t.Errorf("rendered banner missing %q:\n%s", expected, got)
				}
			}
			for _, unexpected := range test.notContain {
				if strings.Contains(got, unexpected) {
					t.Errorf("rendered banner contains %q:\n%s", unexpected, got)
				}
			}
		})
	}
}

func TestSmallBannerWrapsURLAndKeepsGeneratedTokenUnwrapped(t *testing.T) {
	url := "https://weather.example/a/very/long/path"
	token := "adm_012345678901234567890123456789012345"
	got := renderAtWidth(Banner{Micro: "wthr", MicroURL: url, MicroToken: token}, 20, false)
	if !strings.Contains(got, "wthr\n") || !strings.Contains(got, token+"\n") {
		t.Fatalf("small banner omitted name or unwrapped token:\n%s", got)
	}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if line == token {
			continue
		}
		if lipgloss.Width(line) > 20 {
			t.Fatalf("small banner line width = %d, want <= 20: %q", lipgloss.Width(line), line)
		}
	}
}

func TestRenderBoxFallsBackWhenLongLineDoesNotFit(t *testing.T) {
	longURL := "https://" + strings.Repeat("a", 120) + ".example"
	banner := Banner{Groups: [][]Line{{{Icon: "📡", Plain: "Listening on " + longURL}}}}
	got := renderAtWidth(banner, 80, false)
	if strings.Contains(got, "╭") || !strings.Contains(strings.ReplaceAll(got, "\n", ""), longURL) {
		t.Fatalf("long URL did not fall back to unboxed line layout:\n%s", got)
	}
	for _, line := range strings.Split(strings.TrimSpace(got), "\n") {
		if strings.HasPrefix(line, "╭") && lipgloss.Width(line) > 80 {
			t.Fatalf("box border width = %d, terminal width = 80", lipgloss.Width(line))
		}
	}
}

func TestPrintWritesPlainBannerWhenStdoutIsNotTerminal(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	original := os.Stdout
	os.Stdout = writer
	Print(Banner{Groups: [][]Line{{{Icon: "🚀", Plain: "wthr · 1.2.3"}}}})
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	os.Stdout = original
	got, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), "🚀") || !strings.Contains(string(got), "wthr · 1.2.3") {
		t.Fatalf("non-terminal banner = %q", got)
	}
}
