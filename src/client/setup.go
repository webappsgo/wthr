package main

import (
	"bufio"
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"golang.org/x/term"

	"github.com/webappsgo/wthr/src/common/display"
)

// Setup wizard per AI.md requirements
// Launched on first run when no server is configured

// setupModel is the bubbletea model for the setup wizard
type setupModel struct {
	config        *CLIConfig
	serverURL     string
	token         string
	focusedField  int
	testing       bool
	testResult    string
	testSuccess   bool
	cancelled     bool
	done          bool
	saveToConfig  bool
	setDefault    bool
	customProfile bool
	width         int
	height        int
}

// setupMsg is a message type for setup wizard events
type setupMsg struct {
	testSuccess bool
	testResult  string
}

// newSetupModel creates a new setup model
func newSetupModel() setupModel {
	return setupModel{
		serverURL:    "",
		saveToConfig: true,
		focusedField: 0,
	}
}

// Init initializes the setup model
func (m setupModel) Init() tea.Cmd {
	return nil
}

// Update handles messages for the setup wizard
func (m setupModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case setupMsg:
		m.testing = false
		m.testSuccess = msg.testSuccess
		m.testResult = msg.testResult
		if msg.testSuccess {
			// Auto-proceed after successful test
			m.done = true
		}
		return m, nil

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "esc":
			m.cancelled = true
			return m, tea.Quit

		case "enter":
			if (m.focusedField == 0 || m.focusedField == 4) && m.serverURL != "" {
				// Test connection
				m.testing = true
				return m, testSetupConnection(m.serverURL, m.token, m.config)
			} else if m.focusedField == 1 {
				m.focusedField = 2
			} else if m.focusedField == 2 {
				// Toggle save to config
				m.saveToConfig = !m.saveToConfig
			} else if m.focusedField == 3 && m.customProfile {
				m.setDefault = !m.setDefault
			}

		case "tab", "down":
			m.focusedField = (m.focusedField + 1) % 5

		case "shift+tab", "up":
			m.focusedField = (m.focusedField + 4) % 5

		case "backspace":
			if m.focusedField == 0 && len(m.serverURL) > 0 {
				m.serverURL = m.serverURL[:len(m.serverURL)-1]
			} else if m.focusedField == 1 && len(m.token) > 0 {
				m.token = m.token[:len(m.token)-1]
			}

		case " ":
			switch m.focusedField {
			case 1:
				m.token += " "
			case 2:
				m.saveToConfig = !m.saveToConfig
			case 3:
				m.setDefault = !m.setDefault
			case 0:
				m.serverURL += " "
			}

		default:
			if m.focusedField == 0 && len(msg.String()) == 1 {
				m.serverURL += msg.String()
			} else if m.focusedField == 1 && len(msg.String()) == 1 {
				m.token += msg.String()
			}
		}
	}

	return m, nil
}

// View renders the setup wizard
func (m setupModel) View() string {
	// Styles using the shared theme-aware ANSI palette (AI.md requirements)
	titleStyle := lipgloss.NewStyle().
		Foreground(colorPurple).
		Bold(true).
		Align(lipgloss.Center)

	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.DoubleBorder()).
		BorderForeground(colorPurple).
		Padding(1, 2)

	labelStyle := lipgloss.NewStyle().
		Foreground(colorForeground)

	inputStyle := lipgloss.NewStyle().
		Border(lipgloss.NormalBorder()).
		BorderForeground(colorComment).
		Padding(0, 1).
		Width(50)

	focusedInputStyle := inputStyle.
		BorderForeground(colorCyan)

	buttonStyle := lipgloss.NewStyle().
		Foreground(colorForeground).
		Background(colorSelection).
		Padding(0, 2)

	focusedButtonStyle := buttonStyle.
		Background(colorPurple).
		Foreground(colorBackground)

	successStyle := lipgloss.NewStyle().
		Foreground(colorGreen)

	errorStyle := lipgloss.NewStyle().
		Foreground(colorRed)

	var b strings.Builder

	// Title
	b.WriteString(titleStyle.Render("WEATHER CLI SETUP"))
	b.WriteString("\n\n")

	// Description
	b.WriteString(labelStyle.Render("No server configured. Let's set one up!"))
	b.WriteString("\n\n")

	// Server URL input
	b.WriteString(labelStyle.Render("Server URL:"))
	b.WriteString("\n")

	inputVal := m.serverURL
	if inputVal == "" {
		inputVal = "https://"
	}

	if m.focusedField == 0 {
		b.WriteString(focusedInputStyle.Render(inputVal + "_"))
	} else {
		b.WriteString(inputStyle.Render(inputVal))
	}
	b.WriteString("\n\n")
	b.WriteString(labelStyle.Render("API Token (optional):"))
	b.WriteString("\n")
	tokenVal := strings.Repeat("*", len(m.token))
	if tokenVal == "" {
		tokenVal = "(press Enter to skip)"
	}
	if m.focusedField == 1 {
		b.WriteString(focusedInputStyle.Render(tokenVal + "_"))
	} else {
		b.WriteString(inputStyle.Render(tokenVal))
	}
	b.WriteString("\n\n")

	// Save to config checkbox
	checkbox := "[ ]"
	if m.saveToConfig {
		checkbox = "[x]"
	}
	checkboxText := fmt.Sprintf("%s Save to configuration (recommended)", checkbox)
	if m.focusedField == 2 {
		b.WriteString(focusedButtonStyle.Render(checkboxText))
	} else {
		b.WriteString(labelStyle.Render(checkboxText))
	}
	b.WriteString("\n\n")
	if m.customProfile {
		defaultChoice := "[ ]"
		if m.setDefault {
			defaultChoice = "[x]"
		}
		if m.focusedField == 3 {
			b.WriteString(focusedButtonStyle.Render(defaultChoice + " Set as default server"))
		} else {
			b.WriteString(labelStyle.Render(defaultChoice + " Set as default server"))
		}
		b.WriteString("\n\n")
	}

	// Test result
	if m.testing {
		b.WriteString(labelStyle.Render("Testing connection..."))
		b.WriteString("\n\n")
	} else if m.testResult != "" {
		if m.testSuccess {
			b.WriteString(successStyle.Render(display.Emoji("✓", "[OK]") + " " + m.testResult))
		} else {
			b.WriteString(errorStyle.Render(display.Emoji("✗", "[X]") + " " + m.testResult))
		}
		b.WriteString("\n\n")
	}

	// Buttons
	connectBtn := "[Test Connection]"
	if m.focusedField == 4 {
		b.WriteString(focusedButtonStyle.Render(connectBtn))
	} else {
		b.WriteString(buttonStyle.Render(connectBtn))
	}
	b.WriteString("\n\n")

	// Help text
	helpStyle := lipgloss.NewStyle().
		Foreground(colorComment)
	b.WriteString(helpStyle.Render("Tab/↑↓: navigate • Enter: select • Esc: cancel"))

	// Wrap in box
	return boxStyle.Render(b.String())
}

// testConnection tests the connection to the server
func testConnection(serverURL string) tea.Cmd {
	return testSetupConnection(serverURL, "", nil)
}

func testSetupConnection(serverURL, token string, config *CLIConfig) tea.Cmd {
	return func() tea.Msg {
		if !strings.Contains(serverURL, "://") {
			serverURL = "https://" + serverURL
		}
		serverURL = strings.TrimSuffix(serverURL, "/")
		serverURL, err := normalizeServerAddress(serverURL)
		if err != nil {
			return setupMsg{testResult: "Invalid server URL"}
		}
		discovery, err := checkServerAddress(serverURL)
		if err == nil && token != "" && config != nil {
			config.resolvedServer = serverURL
			config.Server.APIVersion = discovery.Data.API.CurrentVersion
			var valid bool
			valid, err = checkAPIToken(config, token)
			if err == nil && !valid {
				err = NewAuthError("your API token was rejected (revoked, expired or no longer valid)")
			}
		}
		if err == nil {
			return setupMsg{
				testSuccess: true,
				testResult:  fmt.Sprintf("Connected to %s", serverURL),
			}
		}

		return setupMsg{testResult: "Server failed /api/autodiscover validation"}
	}
}

// runSetupWizard launches the setup wizard
// Per AI.md requirements
func runSetupWizard(config *CLIConfig) error {
	env := display.DetectDisplayEnv()
	if !env.IsTerminal || env.TerminalType == "dumb" || useInlineSetup(env.Cols, env.Rows) {
		return runInlineSetupWizard(config)
	}
	applyTUITheme(config.TUI.Theme)
	m := newSetupModel()
	m.config = config
	m.customProfile = config.configProfile != ""

	p := tea.NewProgram(m, tea.WithAltScreen())
	finalModel, err := p.Run()
	if err != nil {
		return fmt.Errorf("setup wizard error: %w", err)
	}

	model := finalModel.(setupModel)

	if model.cancelled {
		return NewUsageError("setup cancelled")
	}

	if model.done && model.testSuccess {
		// Normalize URL
		serverURL := model.serverURL
		if !strings.HasPrefix(serverURL, "http://") && !strings.HasPrefix(serverURL, "https://") {
			serverURL = "https://" + serverURL
		}
		serverURL = strings.TrimSuffix(serverURL, "/")

		// Update config
		config.Server.Primary = serverURL
		config.resolvedServer = serverURL
		if model.token != "" {
			config.Auth.Token = model.token
			config.tokenOrigin = "config"
		}

		// Save to config file if requested
		if model.saveToConfig {
			if err := SaveConfig(config); err != nil {
				fmt.Printf("Warning: could not save config: %v\n", err)
			} else {
				configPath, _ := ConfigPath()
				fmt.Printf("Configuration saved to %s\n", configPath)
			}
		}
		if model.setDefault && model.customProfile {
			defaultConfig := *config
			defaultConfig.configPath = ""
			defaultConfig.configReadOnly = false
			defaultConfig.configProfile = ""
			if err := SaveConfigToProfile(&defaultConfig, ""); err != nil {
				return err
			}
		}

		// Launch TUI
		return runTUI(config)
	}

	return nil
}

func useInlineSetup(columns, rows int) bool {
	return columns < 60 || rows < 16
}

func runInlineSetupWizard(config *CLIConfig) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return NewUsageError("no server configured; set server.primary in cli.yml or pass --server")
	}
	reader := bufio.NewReader(os.Stdin)
	fmt.Fprintln(os.Stderr, "Connect to a wthr server")
	fmt.Fprint(os.Stderr, "Server URL: ")
	server, err := reader.ReadString('\n')
	if err != nil {
		return NewUsageError("no server URL entered; set server.primary in cli.yml")
	}
	server, err = normalizeServerAddress(strings.TrimSpace(server))
	if err != nil {
		return NewUsageError("invalid server URL; use an http or https URL")
	}
	discovery, err := checkServerAddress(server)
	if err != nil {
		return NewUsageError("server failed /api/autodiscover validation")
	}
	fmt.Fprint(os.Stderr, "API token (optional, press Enter to skip): ")
	secret, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return NewUsageError("failed to read API token")
	}
	token := strings.TrimSpace(string(secret))
	save, err := promptSetupChoice(reader, "Save to configuration [Y/n]: ", true)
	if err != nil {
		return err
	}
	setDefault := false
	if config.configProfile != "" {
		setDefault, err = promptSetupChoice(reader, "Set as default server [y/N]: ", false)
		if err != nil {
			return err
		}
	}
	if token != "" {
		config.Server.APIVersion = discovery.Data.API.CurrentVersion
		config.resolvedServer = server
		valid, checkErr := checkAPIToken(config, token)
		if checkErr != nil {
			return checkErr
		}
		if !valid {
			return NewAuthError("your API token was rejected (revoked, expired or no longer valid)")
		}
	}
	config.Server.Primary = server
	config.resolvedServer = server
	if token != "" {
		config.Auth.Token = token
	}
	if save {
		if err := SaveConfig(config); err != nil {
			return err
		}
	}
	if setDefault {
		defaultConfig := *config
		defaultConfig.configPath = ""
		defaultConfig.configReadOnly = false
		defaultConfig.configProfile = ""
		if err := SaveConfigToProfile(&defaultConfig, ""); err != nil {
			return err
		}
	}
	config.tokenOrigin = "config"
	return runTUI(config)
}

func promptSetupChoice(reader *bufio.Reader, prompt string, defaultYes bool) (bool, error) {
	fmt.Fprint(os.Stderr, prompt)
	answer, err := reader.ReadString('\n')
	if err != nil && answer == "" {
		return false, NewUsageError("setup cancelled")
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	if answer == "" {
		return defaultYes, nil
	}
	return answer == "y" || answer == "yes", nil
}
