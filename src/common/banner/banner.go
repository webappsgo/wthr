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
	Groups     [][]Line
	Micro      string
	MicroURL   string
	MicroToken string
	After      []string
}

// Render builds the complete banner using the current stdout terminal width and output policy.
func Render(banner Banner) string {
	fd := int(os.Stdout.Fd())
	width, _, err := term.GetSize(fd)
	if err != nil || width <= 0 {
		width = 80
	}
	plain := !term.IsTerminal(fd) || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" || !display.EmojiEnabled()
	return renderAtWidthWithColor(banner, width, plain, display.ColorEnabled())
}

// renderAtWidth applies the four documented layouts at an explicit width.
func renderAtWidth(banner Banner, width int, plain bool) string {
	return renderAtWidthWithColor(banner, width, plain, false)
}

func renderAtWidthWithColor(banner Banner, width int, plain, color bool) string {
	var out strings.Builder
	writeLines := func(fancy bool) {
		for _, group := range banner.Groups {
			for _, line := range group {
				var value string
				if fancy {
					value = line.fancy()
				} else {
					value = line.Plain
				}
				for _, wrapped := range wrapLine(value, width) {
					if color {
						wrapped = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(wrapped)
					}
					out.WriteString(wrapped)
					out.WriteByte('\n')
				}
			}
		}
	}
	switch {
	case plain:
		writeLines(false)
	case width < 40:
		micro := strings.TrimSpace(banner.Micro + " " + banner.MicroURL)
		if lipgloss.Width(micro) <= width {
			out.WriteString(micro)
			out.WriteByte('\n')
		} else {
			out.WriteString(banner.Micro)
			out.WriteByte('\n')
			for _, wrapped := range wrapLine(banner.MicroURL, width) {
				out.WriteString(wrapped)
				out.WriteByte('\n')
			}
		}
		if banner.MicroToken != "" {
			out.WriteString(banner.MicroToken)
			out.WriteByte('\n')
		}
	case width < 60:
		writeLines(false)
	case width < 80:
		writeLines(true)
	default:
		if box, ok := renderBox(banner.Groups, width); ok {
			if color {
				box = lipgloss.NewStyle().Foreground(lipgloss.Color("39")).Render(box)
			}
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
	var lines []Line
	for _, group := range groups {
		for _, line := range group {
			inner = max(inner, lipgloss.Width(line.fancy()))
			lines = append(lines, line)
		}
	}
	if inner+6 > width {
		return "", false
	}
	bar := strings.Repeat("─", inner+4)
	var out strings.Builder
	out.WriteString("╭" + bar + "╮\n")
	for _, line := range lines {
		fancy := line.fancy()
		out.WriteString("│  " + fancy + strings.Repeat(" ", inner-lipgloss.Width(fancy)) + "  │\n")
	}
	out.WriteString("╰" + bar + "╯\n")
	return out.String(), true
}

func wrapLine(value string, width int) []string {
	if width < 1 || lipgloss.Width(value) <= width {
		return []string{value}
	}
	var lines []string
	var line strings.Builder
	lineWidth := 0
	for _, char := range value {
		charWidth := lipgloss.Width(string(char))
		if lineWidth > 0 && lineWidth+charWidth > width {
			lines = append(lines, line.String())
			line.Reset()
			lineWidth = 0
		}
		line.WriteRune(char)
		lineWidth += charWidth
	}
	if line.Len() > 0 {
		lines = append(lines, line.String())
	}
	return lines
}

// Print writes the complete banner with one stdout write under the console lock.
func Print(banner Banner) {
	util.WriteConsole([]byte(Render(banner)))
}
