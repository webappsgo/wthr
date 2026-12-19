package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/common/terminal"
	"github.com/webappsgo/wthr/src/common/theme"
)

// TUI colors map the shared theme's semantic roles to ANSI-safe indices per
// AI.md requirements. lipgloss.AdaptiveColor picks the light or dark variant from
// the detected (or explicitly-set) terminal background — never a forced hex —
// so both light and dark terminals stay readable. Indices come from the single
// source of truth in src/common/theme.
var (
	colorBackground = lipgloss.AdaptiveColor{Dark: "0", Light: "15"}
	colorForeground = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Foreground, Light: theme.TerminalPaletteLight.Foreground}
	colorSelection  = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Border, Light: theme.TerminalPaletteLight.Border}
	colorComment    = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Muted, Light: theme.TerminalPaletteLight.Muted}
	colorCyan       = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Info, Light: theme.TerminalPaletteLight.Info}
	colorGreen      = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Success, Light: theme.TerminalPaletteLight.Success}
	colorPurple     = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Primary, Light: theme.TerminalPaletteLight.Primary}
	colorRed        = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Error, Light: theme.TerminalPaletteLight.Error}
	colorYellow     = lipgloss.AdaptiveColor{Dark: theme.TerminalPaletteDark.Warning, Light: theme.TerminalPaletteLight.Warning}
)

// TUI view types
type tuiView int

const (
	viewMenu tuiView = iota
	viewInput
	viewResult
	viewHelp
)

// Menu item
type menuItem struct {
	label   string
	command string
	icon    string
}

// tuiModel represents the TUI state
// Per AI.md requirements: TUI must have 100% feature coverage and be responsive
type tuiModel struct {
	config       *CLIConfig
	client       *HTTPClient
	view         tuiView
	previousView tuiView
	cursor       int
	menuItems    []menuItem
	input        string
	inputLabel   string
	inputPrompt  string
	result       string
	resultTitle  string
	loading      bool
	err          error
	authExpired  bool
	relogin      bool
	width        int
	height       int
	sizeMode     terminal.SizeMode
	scrollOffset int
}

// apiResultMsg is returned when an API call completes
type apiResultMsg struct {
	title  string
	result string
	err    error
}

// newTUIModel creates a new TUI model
func newTUIModel(config *CLIConfig) tuiModel {
	model := tuiModel{
		config: config,
		client: NewHTTPClient(config),
		view:   viewMenu,
		cursor: 0,
		menuItems: []menuItem{
			{label: "Current Weather", command: "current", icon: display.Emoji("☀", "-")},
			{label: "Forecast", command: "forecast", icon: display.Emoji("📅", "-")},
			{label: "Alerts", command: "alerts", icon: display.Emoji("⚠", "-")},
			{label: "Moon Phase", command: "moon", icon: display.Emoji("🌙", "-")},
			{label: "Historical", command: "history", icon: display.Emoji("📜", "-")},
			{label: "Earthquakes", command: "earthquakes", icon: display.Emoji("🌍", "-")},
			{label: "Hurricanes", command: "hurricanes", icon: display.Emoji("🌀", "-")},
		},
		width:    80,
		height:   24,
		sizeMode: terminal.SizeModeStandard,
	}
	if config.draftInput != "" {
		model.input = config.draftInput
		model.inputLabel = config.draftLabel
		if config.draftView >= int(viewMenu) && config.draftView <= int(viewHelp) {
			model.view = tuiView(config.draftView)
		} else {
			model.view = viewInput
		}
	}
	return model
}

// Init initializes the TUI
func (m tuiModel) Init() tea.Cmd {
	return tea.Tick(30*time.Minute, func(time.Time) tea.Msg { return clusterRefreshMsg{} })
}

type clusterRefreshMsg struct{}
type clusterRefreshDoneMsg struct{ err error }

func clientSizeMode(width, height int) terminal.SizeMode {
	switch {
	case width < 40 || height < 10:
		return terminal.SizeModeMicro
	case width < 60 || height < 16:
		return terminal.SizeModeMinimal
	case width < 80 || height < 24:
		return terminal.SizeModeCompact
	case width < 120 || height < 40:
		return terminal.SizeModeStandard
	case width < 200 || height < 60:
		return terminal.SizeModeWide
	case width < 400 || height < 80:
		return terminal.SizeModeUltrawide
	default:
		return terminal.SizeModeMassive
	}
}

// Update handles messages
func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		return m.handleKeyPress(msg)
	case tea.WindowSizeMsg:
		// Per AI.md requirements: Window awareness
		m.width = msg.Width
		m.height = msg.Height
		m.sizeMode = clientSizeMode(m.width, m.height)
		return m, nil
	case clusterRefreshMsg:
		refresh := func() tea.Msg {
			return clusterRefreshDoneMsg{err: m.client.RefreshCluster()}
		}
		return m, tea.Batch(refresh, tea.Tick(30*time.Minute, func(time.Time) tea.Msg { return clusterRefreshMsg{} }))
	case clusterRefreshDoneMsg:
		if msg.err != nil && m.config.Debug {
			m.err = msg.err
		}
		return m, nil
	case apiResultMsg:
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.result = ""
			if exitErr, ok := msg.err.(*ExitError); ok && exitErr.Code == ExitAuthError && strings.Contains(exitErr.Message, "API token was rejected") {
				m.authExpired = true
				if err := saveTUIDraft(m.input, m.inputLabel, int(viewInput)); err != nil {
					slog.Warn("could not preserve TUI draft", "error", err)
				}
			}
		} else {
			m.err = nil
			m.result = msg.result
			m.resultTitle = msg.title
		}
		m.view = viewResult
		return m, nil
	}
	return m, nil
}

func saveTUIDraft(input, label string, view int) error {
	if strings.TrimSpace(input) == "" {
		return nil
	}
	dir := filepath.Join(CLIConfigDir(), "draft")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(struct {
		Input string `json:"input"`
		Label string `json:"label"`
		View  int    `json:"view"`
	}{Input: input, Label: label, View: view})
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(dir, ".session-*.tmp")
	if err != nil {
		return err
	}
	name := temporary.Name()
	removeTemporary := true
	defer func() {
		if removeTemporary {
			_ = os.Remove(name)
		}
	}()
	if err := temporary.Chmod(0600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, filepath.Join(dir, "session.json")); err != nil {
		return err
	}
	removeTemporary = false
	return nil
}

func loadTUIDraft() (string, string, int, error) {
	path := filepath.Join(CLIConfigDir(), "draft", "session.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", 0, nil
		}
		return "", "", 0, err
	}
	var draft struct {
		Input string `json:"input"`
		Label string `json:"label"`
		View  int    `json:"view"`
	}
	if err := json.Unmarshal(data, &draft); err != nil {
		return "", "", 0, err
	}
	return draft.Input, draft.Label, draft.View, nil
}

// handleKeyPress handles keyboard input
// Per AI.md requirements: Vim-style navigation
func (m tuiModel) handleKeyPress(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.view {
	case viewMenu:
		return m.handleMenuKeys(msg)
	case viewInput:
		return m.handleInputKeys(msg)
	case viewResult:
		return m.handleResultKeys(msg)
	case viewHelp:
		return m.handleHelpKeys(msg)
	}
	return m, nil
}

func (m tuiModel) handleMenuKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "?":
		m.previousView = m.view
		m.view = viewHelp
		return m, nil
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(m.menuItems)-1 {
			m.cursor++
		}
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = len(m.menuItems) - 1
	case "enter", "l":
		return m.selectMenuItem()
	}
	return m, nil
}

func (m tuiModel) handleInputKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc", "ctrl+[":
		m.view = viewMenu
		m.input = ""
		return m, nil
	case "enter":
		return m.submitInput()
	case "backspace", "ctrl+h":
		if len(m.input) > 0 {
			m.input = m.input[:len(m.input)-1]
		}
	default:
		if len(msg.String()) == 1 {
			m.input += msg.String()
		}
	}
	return m, nil
}

func (m tuiModel) handleResultKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.authExpired {
		switch msg.String() {
		case "r":
			m.relogin = true
			return m, tea.Quit
		case "q", "ctrl+c":
			return m, tea.Quit
		default:
			return m, nil
		}
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "esc", "b", "h", "ctrl+[":
		m.view = viewMenu
		m.result = ""
		m.err = nil
		return m, nil
	case "?":
		m.previousView = m.view
		m.view = viewHelp
		return m, nil
	case "up", "k":
		if m.scrollOffset > 0 {
			m.scrollOffset--
		}
	case "down", "j":
		m.scrollOffset++
	case "home", "g":
		m.scrollOffset = 0
	}
	return m, nil
}

func (m tuiModel) handleHelpKeys(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "esc", "?", "enter", "ctrl+[":
		m.view = m.previousView
		return m, nil
	}
	return m, nil
}

func (m tuiModel) selectMenuItem() (tea.Model, tea.Cmd) {
	item := m.menuItems[m.cursor]

	switch item.command {
	case "current", "forecast", "alerts":
		m.inputLabel = "Location"
		m.inputPrompt = "Enter city name or ZIP code"
		m.view = viewInput
		m.input = m.config.GetDefaultLocation()
	case "history":
		m.inputLabel = "Location,Date"
		m.inputPrompt = "Enter location,date (e.g., NYC,2024-01-15)"
		m.view = viewInput
		m.input = ""
	case "moon":
		m.inputLabel = "Date"
		m.inputPrompt = "Enter date (YYYY-MM-DD) or press Enter for today"
		m.view = viewInput
		m.input = ""
	case "earthquakes", "hurricanes":
		// No input needed, fetch directly
		m.loading = true
		return m, m.fetchData(item.command, "")
	}
	return m, nil
}

func (m tuiModel) submitInput() (tea.Model, tea.Cmd) {
	item := m.menuItems[m.cursor]
	m.loading = true
	return m, m.fetchData(item.command, m.input)
}

func (m tuiModel) fetchData(command, input string) tea.Cmd {
	return func() tea.Msg {
		client := m.client
		apiPath := m.config.GetAPIPath()
		var path string
		var result map[string]interface{}
		var title string

		switch command {
		case "current":
			loc := input
			if loc == "" {
				loc = m.config.GetDefaultLocation()
			}
			if loc == "" {
				return apiResultMsg{err: fmt.Errorf("please enter a location")}
			}
			path = fmt.Sprintf("%s/weather?location=%s", apiPath, url.QueryEscape(loc))
			title = "Current Weather"
		case "forecast":
			loc := input
			if loc == "" {
				loc = m.config.GetDefaultLocation()
			}
			if loc == "" {
				return apiResultMsg{err: fmt.Errorf("please enter a location")}
			}
			path = fmt.Sprintf("%s/forecasts?location=%s&days=7", apiPath, url.QueryEscape(loc))
			title = "7-Day Forecast"
		case "alerts":
			loc := input
			if loc == "" {
				loc = m.config.GetDefaultLocation()
			}
			if loc == "" {
				return apiResultMsg{err: fmt.Errorf("please enter a location")}
			}
			path = fmt.Sprintf("%s/weather/alerts?location=%s", apiPath, url.QueryEscape(loc))
			title = "Weather Alerts"
		case "history":
			parts := strings.SplitN(input, ",", 2)
			if len(parts) < 2 {
				return apiResultMsg{err: fmt.Errorf("enter location,date (e.g., NYC,2024-01-15)")}
			}
			loc := strings.TrimSpace(parts[0])
			date := strings.TrimSpace(parts[1])
			path = fmt.Sprintf("%s/weather/history?location=%s&date=%s", apiPath, url.QueryEscape(loc), url.QueryEscape(date))
			title = fmt.Sprintf("Historical Weather - %s", date)
		case "moon":
			path = fmt.Sprintf("%s/weather/moon", apiPath)
			if input != "" {
				path += "?date=" + url.QueryEscape(input)
			}
			title = "Moon Phase"
		case "earthquakes":
			path = fmt.Sprintf("%s/earthquakes?limit=10", apiPath)
			title = "Recent Earthquakes"
		case "hurricanes":
			path = fmt.Sprintf("%s/hurricanes?active=true", apiPath)
			title = "Active Hurricanes"
		}

		if err := client.GetJSON(path, &result); err != nil {
			return apiResultMsg{err: err}
		}

		formatter := NewFormatter("table", false)
		var formatted string
		switch command {
		case "current", "history":
			formatted = formatter.FormatWeatherCurrent(result)
		case "forecast":
			formatted = formatter.FormatForecast(result)
		case "alerts":
			formatted = formatter.FormatAlerts(result)
		case "moon":
			formatted = formatter.FormatMoon(result)
		default:
			formatted = formatter.FormatJSON(result)
		}

		return apiResultMsg{title: title, result: formatted}
	}
}

// View renders the TUI
func (m tuiModel) View() string {
	switch m.view {
	case viewMenu:
		return m.renderMenu()
	case viewInput:
		return m.renderInput()
	case viewResult:
		return m.renderResult()
	case viewHelp:
		return m.renderHelp()
	}
	return ""
}

func (m tuiModel) renderMenu() string {
	var s strings.Builder

	// Styles based on size mode
	titleStyle := lipgloss.NewStyle().
		Foreground(colorCyan).
		Bold(true)

	itemStyle := lipgloss.NewStyle().
		Foreground(colorForeground)

	selectedStyle := lipgloss.NewStyle().
		Foreground(colorGreen).
		Bold(true)

	helpStyle := lipgloss.NewStyle().
		Foreground(colorComment)

	// Header
	if m.sizeMode >= terminal.SizeModeMinimal {
		s.WriteString(titleStyle.Render(tuiTitle()))
		s.WriteString("\n")
		s.WriteString(helpStyle.Render(m.config.GetPrimaryServer()))
		s.WriteString("\n\n")
	}

	// Menu items
	for i, item := range m.menuItems {
		var line string
		if m.sizeMode >= terminal.SizeModeStandard {
			// Full display with icon
			if i == m.cursor {
				line = selectedStyle.Render(fmt.Sprintf(" → %s %s", item.icon, item.label))
			} else {
				line = itemStyle.Render(fmt.Sprintf("   %s %s", item.icon, item.label))
			}
		} else if m.sizeMode >= terminal.SizeModeMinimal {
			// Compact display without icon
			if i == m.cursor {
				line = selectedStyle.Render(fmt.Sprintf("> %s", item.label))
			} else {
				line = itemStyle.Render(fmt.Sprintf("  %s", item.label))
			}
		} else {
			// Micro display - abbreviated
			if i == m.cursor {
				line = selectedStyle.Render(fmt.Sprintf(">%s", item.command[:3]))
			} else {
				line = itemStyle.Render(fmt.Sprintf(" %s", item.command[:3]))
			}
		}
		s.WriteString(line)
		s.WriteString("\n")
	}

	// Help footer per AI.md requirements
	s.WriteString("\n")
	s.WriteString(helpStyle.Render(m.getHelpText()))

	return s.String()
}

func tuiTitle() string {
	return fmt.Sprintf("%s %s", filepath.Base(os.Args[0]), Version)
}

func (m tuiModel) renderInput() string {
	var s strings.Builder

	titleStyle := lipgloss.NewStyle().
		Foreground(colorCyan).
		Bold(true)

	promptStyle := lipgloss.NewStyle().
		Foreground(colorComment)

	inputStyle := lipgloss.NewStyle().
		Foreground(colorYellow)

	helpStyle := lipgloss.NewStyle().
		Foreground(colorComment)

	s.WriteString(titleStyle.Render(m.inputLabel))
	s.WriteString("\n")
	if m.sizeMode >= terminal.SizeModeCompact {
		s.WriteString(promptStyle.Render(m.inputPrompt))
		s.WriteString("\n")
	}
	s.WriteString("\n")
	s.WriteString(inputStyle.Render("> " + m.input + "█"))
	s.WriteString("\n\n")
	s.WriteString(helpStyle.Render("Enter: submit │ Esc: back"))

	return s.String()
}

func (m tuiModel) renderResult() string {
	var s strings.Builder

	titleStyle := lipgloss.NewStyle().
		Foreground(colorCyan).
		Bold(true)

	errorStyle := lipgloss.NewStyle().
		Foreground(colorRed)

	helpStyle := lipgloss.NewStyle().
		Foreground(colorComment)

	if m.loading {
		s.WriteString(titleStyle.Render("Loading..."))
		return s.String()
	}

	if m.authExpired {
		s.WriteString(errorStyle.Render("Your session is no longer valid. Please log in again."))
		s.WriteString("\n\n")
		s.WriteString(helpStyle.Render("r: Re-login │ q: Quit"))
		return s.String()
	}
	if m.err != nil {
		s.WriteString(errorStyle.Render("Error: " + m.err.Error()))
		s.WriteString("\n\n")
		s.WriteString(helpStyle.Render("Esc/b: back │ q: quit"))
		return s.String()
	}

	s.WriteString(titleStyle.Render(m.resultTitle))
	s.WriteString("\n\n")

	// Scroll the result if needed
	lines := strings.Split(m.result, "\n")
	// Reserve space for header and footer
	viewHeight := m.height - 6
	if viewHeight < 3 {
		viewHeight = 3
	}

	start := m.scrollOffset
	if start > len(lines)-viewHeight {
		start = len(lines) - viewHeight
	}
	if start < 0 {
		start = 0
	}
	end := start + viewHeight
	if end > len(lines) {
		end = len(lines)
	}

	for _, line := range lines[start:end] {
		// Truncate long lines
		maxWidth := m.width - 2
		if maxWidth < 1 {
			maxWidth = 1
		}
		if runewidth.StringWidth(line) > maxWidth {
			line = runewidth.Truncate(line, maxWidth, "…")
		}
		s.WriteString(line)
		s.WriteString("\n")
	}

	s.WriteString("\n")
	if len(lines) > viewHeight {
		s.WriteString(helpStyle.Render(fmt.Sprintf("j/k: scroll │ %d/%d", start+1, len(lines))))
	}
	s.WriteString(helpStyle.Render(" │ b: back │ q: quit"))

	return s.String()
}

func (m tuiModel) renderHelp() string {
	var s strings.Builder

	titleStyle := lipgloss.NewStyle().
		Foreground(colorCyan).
		Bold(true)

	keyStyle := lipgloss.NewStyle().
		Foreground(colorYellow)

	descStyle := lipgloss.NewStyle().
		Foreground(colorForeground)

	helpStyle := lipgloss.NewStyle().
		Foreground(colorComment)

	s.WriteString(titleStyle.Render("Keyboard Shortcuts"))
	s.WriteString("\n\n")

	keys := []struct{ key, desc string }{
		{"j / ↓", "Move down"},
		{"k / ↑", "Move up"},
		{"g", "Go to top"},
		{"G", "Go to bottom"},
		{"Enter / l", "Select"},
		{"Esc / b / h", "Back"},
		{"?", "Show help"},
		{"q", "Quit"},
	}

	for _, k := range keys {
		s.WriteString(keyStyle.Render(fmt.Sprintf("  %-12s", k.key)))
		s.WriteString(descStyle.Render(k.desc))
		s.WriteString("\n")
	}

	s.WriteString("\n")
	s.WriteString(helpStyle.Render("Press Esc or ? to close"))

	return s.String()
}

// getHelpText returns help text appropriate for terminal size
// Per AI.md requirements
func (m tuiModel) getHelpText() string {
	switch m.sizeMode {
	case terminal.SizeModeMicro:
		return "?:help q:quit"
	case terminal.SizeModeMinimal:
		return "j/k:nav │ Enter:select │ ?:help │ q:quit"
	default:
		return "↑/↓ or j/k: Navigate │ Enter: Select │ ?: Help │ q: Quit"
	}
}

// applyTUITheme sets the lipgloss background mode from the configured TUI
// theme preference per AI.md requirements's theme-resolution chain. Explicit
// "dark"/"light" force that background so every AdaptiveColor resolves to the
// matching variant; "system"/"auto"/unset leaves lipgloss's COLORFGBG-based
// auto-detection (which itself falls back to dark) untouched.
func applyTUITheme(pref string) {
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "light":
		lipgloss.SetHasDarkBackground(false)
	case "dark":
		lipgloss.SetHasDarkBackground(true)
	}
}

// runTUI starts the TUI
func runTUI(config *CLIConfig) error {
	applyTUITheme(config.TUI.Theme)
	input, label, view, draftErr := loadTUIDraft()
	if draftErr != nil {
		slog.Warn("could not restore TUI draft", "error", draftErr)
	} else {
		config.draftInput, config.draftLabel, config.draftView = input, label, view
	}
	for {
		p := tea.NewProgram(newTUIModel(config), tea.WithAltScreen())
		finalModel, err := p.Run()
		if err != nil {
			return err
		}
		model, ok := finalModel.(tuiModel)
		if !ok || !model.relogin {
			return nil
		}
		config.draftInput, config.draftLabel, config.draftView = model.input, model.inputLabel, int(viewInput)
		config.Auth.Token = ""
		if err := handleLoginCommand(config, nil); err != nil {
			return err
		}
		tokenPath, err := TokenPath()
		if err != nil {
			return err
		}
		token, err := readClientToken(tokenPath, true)
		if err != nil {
			return err
		}
		config.Auth.Token = token
		config.tokenOrigin = "token-file"
	}
}
