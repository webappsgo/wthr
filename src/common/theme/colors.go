// Package theme provides the unified color palette per AI.md requirements.
// All binaries (server, CLI, agent) use these palettes for consistent output.
package theme

// ThemePalette holds the resolved color tokens for one theme mode.
// Hex strings are 6-digit sRGB values without transparency (e.g. "#282a36").
type ThemePalette struct {
	Background string `json:"background"`
	Foreground string `json:"foreground"`
	Primary    string `json:"primary"`
	Secondary  string `json:"secondary"`
	Accent     string `json:"accent"`
	Success    string `json:"success"`
	Warning    string `json:"warning"`
	Error      string `json:"error"`
	Info       string `json:"info"`
	Surface    string `json:"surface"`
	SurfaceAlt string `json:"surface_alt"`
	Border     string `json:"border"`
	Muted      string `json:"muted"`
}

// ThemePaletteDark is the default dark palette per AI.md requirements.
var ThemePaletteDark = ThemePalette{
	Background: "#282a36",
	Foreground: "#f8f8f2",
	Primary:    "#e0c7ff",
	Secondary:  "#50fa7b",
	Accent:     "#ffb3d9",
	Success:    "#50fa7b",
	Warning:    "#ffb86c",
	Error:      "#ffb3b3",
	Info:       "#8be9fd",
	Surface:    "#2b2d3a",
	SurfaceAlt: "#21222c",
	Border:     "#959bad",
	Muted:      "#b8c0e0",
}

// ThemePaletteLight is the light palette per AI.md requirements.
var ThemePaletteLight = ThemePalette{
	Background: "#ffffff",
	Foreground: "#1f2328",
	Primary:    "#0969da",
	Secondary:  "#1a7f37",
	Accent:     "#8250df",
	Success:    "#1a7f37",
	Warning:    "#7d4e00",
	Error:      "#d1242f",
	Info:       "#0969da",
	Surface:    "#ffffff",
	SurfaceAlt: "#f6f8fa",
	Border:     "#818b98",
	Muted:      "#59636e",
}

// TerminalPalette holds ANSI 16-color indices (0-15) for CLI/TUI output per
// AI.md requirements — never the literal hex ThemePalette. lipgloss.Color() and the
// ESC[38;5;{n}m escape both accept these indices directly, so a terminal
// renders them with the user's own configured palette instead of forced hex.
type TerminalPalette struct {
	Foreground string `json:"foreground"`
	Muted      string `json:"muted"`
	Primary    string `json:"primary"`
	Success    string `json:"success"`
	Warning    string `json:"warning"`
	Error      string `json:"error"`
	Info       string `json:"info"`
	Border     string `json:"border"`
}

// TerminalPaletteDark maps the theme's semantic roles to bright ANSI indices
// for dark terminals per AI.md requirements.
var TerminalPaletteDark = TerminalPalette{
	Foreground: "15",
	Muted:      "7",
	Primary:    "13",
	Success:    "10",
	Warning:    "11",
	Error:      "9",
	Info:       "12",
	Border:     "13",
}

// TerminalPaletteLight maps the theme's semantic roles to standard ANSI
// indices for light terminals per AI.md requirements.
var TerminalPaletteLight = TerminalPalette{
	Foreground: "0",
	Muted:      "8",
	Primary:    "4",
	Success:    "2",
	Warning:    "3",
	Error:      "1",
	Info:       "4",
	Border:     "4",
}

// GetTerminalPalette returns the ANSI terminal palette for the given theme
// mode. Accepts "dark", "light", or "auto"/"system" (auto uses system
// detection, falling back to dark when a preference cannot be determined).
func GetTerminalPalette(themeMode string) TerminalPalette {
	switch themeMode {
	case "light":
		return TerminalPaletteLight
	case "dark":
		return TerminalPaletteDark
	default:
		if IsSystemDarkTheme() {
			return TerminalPaletteDark
		}
		return TerminalPaletteLight
	}
}

// GetThemePalette returns the palette for the given theme mode string.
// Accepts "dark", "light", or "auto" (which falls back to dark since
// server-side system-theme detection is not yet available).
func GetThemePalette(themeMode string) ThemePalette {
	switch themeMode {
	case "light":
		return ThemePaletteLight
	case "auto":
		if IsSystemDarkTheme() {
			return ThemePaletteDark
		}
		return ThemePaletteLight
	default:
		return ThemePaletteDark
	}
}

// IsSystemDarkTheme attempts to detect whether the OS prefers a dark theme.
// Returns true when dark mode is detected or detection is not possible.
func IsSystemDarkTheme() bool {
	// Platform-specific detection is implemented in detect_*.go files.
	// Default to dark when detection cannot determine a preference.
	return detectSystemDarkTheme()
}
