// Package banner renders startup banners shared by every project binary.
package banner

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/util"
	"golang.org/x/term"
)

// Line contains plain text and optional decoration for one banner row.
type Line struct {
	Icon  string
	Plain string
	Fancy string
}

func (line Line) fancy() string {
	if line.Fancy != "" {
		return line.Fancy
	}
	if line.Icon != "" {
		return line.Icon + " " + line.Plain
	}
	return line.Plain
}

// Banner contains ordered groups, a micro layout, and plain lines after the banner.
type Banner struct {
	Groups [][]Line
	Micro  string
	After  []string
}

// Render builds the complete banner using the current stdout terminal width and output policy.
func Render(banner Banner) string {
	fd := int(os.Stdout.Fd())
	width, _, err := term.GetSize(fd)
	if err != nil || width <= 0 {
		width = 80
	}
	plain := !term.IsTerminal(fd) || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" || !display.EmojiEnabled()
	return renderAtWidth(banner, width, plain)
}

// renderAtWidth applies the four documented layouts at an explicit width.
func renderAtWidth(banner Banner, width int, plain bool) string {
	var out strings.Builder
	writeLines := func(fancy bool) {
		for _, group := range banner.Groups {
			for _, line := range group {
				if fancy {
					out.WriteString(line.fancy())
				} else {
					out.WriteString(line.Plain)
				}
				out.WriteByte('\n')
			}
		}
	}
	switch {
	case plain:
		writeLines(false)
	case width < 40:
		out.WriteString(banner.Micro)
		out.WriteByte('\n')
	case width < 60:
		writeLines(false)
	case width < 80:
		writeLines(true)
	default:
		if box, ok := renderBox(banner.Groups, width); ok {
			out.WriteString(box)
		} else {
			writeLines(true)
		}
	}
	for _, line := range banner.After {
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}

func renderBox(groups [][]Line, width int) (string, bool) {
	inner := 0
	for _, group := range groups {
		for _, line := range group {
			inner = max(inner, lipgloss.Width(line.fancy()))
		}
	}
	if inner+6 > width {
		return "", false
	}
	bar := strings.Repeat("─", inner+4)
	var out strings.Builder
	out.WriteString("╭" + bar + "╮\n")
	firstGroup := true
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		if !firstGroup {
			out.WriteString("├" + bar + "┤\n")
		}
		firstGroup = false
		for _, line := range group {
			fancy := line.fancy()
			out.WriteString("│  " + fancy + strings.Repeat(" ", inner-lipgloss.Width(fancy)) + "  │\n")
		}
	}
	out.WriteString("╰" + bar + "╯\n")
	return out.String(), true
}

// Print writes the complete banner with one stdout write under the console lock.
func Print(banner Banner) {
	util.WriteConsole([]byte(Render(banner)))
}
