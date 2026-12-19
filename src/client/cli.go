package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/common/display"
	"golang.org/x/term"
)

// OfficialSite is public site metadata embedded at build time.
var OfficialSite = ""

// Execute is the main entry point for the CLI
// Per AI.md requirements: Automatic mode detection, NEVER implement --tui flag
func Execute() error {
	updateReexec := os.Getenv("WTHR_CLI_UPDATE_REEXEC") == "1"
	_ = os.Unsetenv("WTHR_CLI_UPDATE_REEXEC")
	// Get actual binary name for display
	// Per AI.md requirements: Display uses filepath.Base(os.Args[0])
	binaryName := filepath.Base(os.Args[0])

	// AI.md requirements "Command-Flag Help": help for a command flag is routed before any parsing
	if name, ok := commandHelp(os.Args[1:], "shell", "update"); ok {
		printCommandHelp(binaryName, name)
		return nil
	}
	if adminHelpRequested(os.Args[1:]) {
		printAdminHelp(binaryName)
		return nil
	}

	// Check for exit-immediately flags first (before any parsing)
	// Per AI.md requirements: -h, --help, -v, --version exit immediately (never TUI)
	for _, arg := range os.Args[1:] {
		switch arg {
		case "-h", "--help":
			printUsage(binaryName)
			return nil
		case "-v", "--version":
			return printVersion(binaryName)
		}
	}

	// Handle --shell flag for completions
	// Per AI.md requirements
	for i, arg := range os.Args[1:] {
		if arg == "--shell" {
			if i+1 < len(os.Args)-1 {
				subArg := os.Args[i+2]
				switch subArg {
				case "complete":
					return runClientCompletion(os.Args[i+2:])
				case "completions":
					shell := detectShell()
					if i+2 < len(os.Args)-1 {
						shell = os.Args[i+3]
					}
					return printShellCompletions(binaryName, shell)
				case "init":
					shell := detectShell()
					if i+2 < len(os.Args)-1 {
						shell = os.Args[i+3]
					}
					return printShellInit(binaryName, shell)
				}
			}
			return NewUsageError("--shell requires 'completions' or 'init' subcommand")
		}
	}

	// Global flags
	flagSet := flag.NewFlagSet(binaryName, flag.ContinueOnError)
	flagSet.Usage = func() {
		printUsage(binaryName)
	}

	// Define global flags per AI.md requirements
	// Standard client flags are defined by PART 33.
	serverFlag := flagSet.String("server", "", serverFlagHelp())
	tokenFlag := flagSet.String("token", "", "API token for authentication")
	tokenFileFlag := flagSet.String("token-file", "", "Read token from file")
	userFlag := flagSet.String("user", "", "Target user or org (@user, +org, or auto-detect)")
	configFlag := flagSet.String("config", "", "Config profile name")
	formatFlag := flagSet.String("format", "", "Output format: table, json, plain")
	debugFlag := flagSet.Bool("debug", false, "Enable debug mode")
	colorFlag := flagSet.String("color", "auto", "Color output: auto, on, or off")
	updateFlag := flagSet.String("update", "", "Check or install CLI updates: check, yes")
	langFlag := flagSet.String("lang", "", "Language for output: auto, en, es, zh, fr, ar, de, ja")
	adminFlag := flagSet.String("admin", "", "Admin operations (server)")

	// Parse flags - supports both --flag=value and --flag value per line 45527-45540
	if err := flagSet.Parse(normalizeClientGlobalArgs(normalizeClientUpdateArgs(os.Args[1:]))); err != nil {
		return NewUsageError(err.Error())
	}
	if *formatFlag != "" && !validOutputFormat(*formatFlag) {
		return NewUsageError("--format must be table, json, or plain")
	}
	if *colorFlag != display.ColorModeAuto && *colorFlag != "on" && *colorFlag != "off" {
		return NewUsageError("--color must be auto, on, or off")
	}

	// Ensure directories exist before any file operations
	// Per AI.md requirements
	if err := EnsureDirs(); err != nil {
		return err
	}

	// Load config from profile per AI.md requirements
	// --config NAME resolves to {config_dir}/{name}.yml
	config, err := LoadConfigFromProfile(*configFlag)
	if err != nil {
		return err
	}

	// Get token using the PART 33 source priority.
	runToken, err := GetToken(*tokenFlag, *tokenFileFlag, config)
	if err != nil {
		return err
	}
	if config.tokenOrigin == "flag" || config.tokenOrigin == "flag-file" {
		config.Auth.Token = config.cachedConfigToken
	}

	// Override config with flags (CLI has highest priority per line 11712-11719)
	if *serverFlag != "" {
		config.Server.Primary = *serverFlag
	}
	if *userFlag != "" {
		return NewUsageError("--user is not supported by weather commands")
	}
	if *langFlag != "" {
		config.Defaults.Language = *langFlag
	}
	setCLIUpdateLanguage(config.Defaults.Language)

	config.configProfile = *configFlag
	serverResolved := false
	var triedServers []string
	if requiresServer(flagSet.Args()) || len(flagSet.Args()) == 0 || *updateFlag != "" || *adminFlag != "" {
		serverResolved, triedServers, err = resolveServerAddress(config, *serverFlag)
		if err != nil {
			return err
		}
	}
	config.Auth.Token = runToken
	if *tokenFlag != "" && serverResolved {
		if err := validateAndPersistTokenFlag(config, *tokenFlag); err != nil {
			return err
		}
	}
	if *updateFlag != "" {
		if *updateFlag != "check" && *updateFlag != "yes" {
			return NewUsageError("--update must be check or yes")
		}
	}
	if *updateFlag != "" && !serverResolved {
		return NewUsageError("no server passed /api/autodiscover validation; use --server to select a server")
	}
	if !updateReexec && serverResolved {
		updateInfo, updateErr := discoverCLIUpdate(config, *configFlag)
		if updateErr != nil && *updateFlag != "" {
			return updateErr
		}
		if updateErr == nil {
			if *updateFlag == "check" {
				if updateInfo.Available != "" {
					fmt.Println(cliUpdateText("cli.update.client_available", map[string]string{"version": updateInfo.Available, "current": Version}))
				} else {
					fmt.Println(cliUpdateText("cli.update.client_current", map[string]string{"version": Version}))
				}
				return nil
			}
			if *updateFlag == "yes" {
				if err := validateCLIUpdateMode(config.Update.Auto, isInteractive()); err != nil {
					return err
				}
				if updateInfo.Available == "" {
					if updateInfo.MinimumRequired {
						return NewAPIError(cliUpdateText("cli.update.client_minimum_unavailable", map[string]string{"minimum": updateInfo.Minimum}))
					}
					fmt.Println(cliUpdateText("cli.update.client_current", map[string]string{"version": Version}))
					return nil
				}
				if updateInfo.MinimumRequired && versionLessThan(updateInfo.Available, updateInfo.Minimum) {
					return NewAPIError(cliUpdateText("cli.update.client_available_below_minimum", map[string]string{"version": updateInfo.Available, "minimum": updateInfo.Minimum}))
				}
				return installCLIUpdate(config, updateInfo)
			}
			if updateInfo.MinimumRequired {
				if updateInfo.Available == "" || versionLessThan(updateInfo.Available, updateInfo.Minimum) {
					return NewAPIError(cliUpdateText("cli.update.client_minimum_unavailable", map[string]string{"minimum": updateInfo.Minimum}))
				}
				return NewAPIError(cliUpdateText("cli.update.client_too_old", map[string]string{"minimum": updateInfo.Minimum, "binary": binaryName}))
			}
			if updateInfo.Available != "" && isInteractive() {
				if confirmCLIUpdate(updateInfo.Available) {
					return installCLIUpdate(config, updateInfo)
				}
			}
		}
	}

	if *formatFlag != "" {
		config.Output.Format = *formatFlag
	}

	if *debugFlag {
		config.Debug = true
	}

	// The TTY and NO_COLOR gates are enforced centrally; this marker carries
	// only the explicit command-line flag, never the config-file preference.
	colorMode := display.ColorModeAuto
	if *colorFlag != display.ColorModeAuto {
		switch strings.ToLower(*colorFlag) {
		case "on":
			colorMode = display.ColorModeYes
		case "off":
			colorMode = display.ColorModeNo
		default:
			return NewUsageError("--color must be auto, on, or off")
		}
	}
	if err := os.Setenv(display.ColorModeEnvVar, colorMode); err != nil {
		return fmt.Errorf("set color mode: %w", err)
	}

	// Collapse the tri-state preference into the resolved answer so every
	// formatter downstream reads one already-decided value.
	if display.ColorEnabled() {
		config.Output.Color = display.ColorModeYes
	} else {
		config.Output.Color = display.ColorModeNo
	}

	// Detect mode automatically
	// Per AI.md requirements: Mode is auto-detected, NEVER use --tui/--cli/--gui flags
	mode, modeErr := resolveDisplayMode(flagSet.Args(), config.Display.Mode, display.DetectDisplayEnv())
	if modeErr != nil {
		return modeErr
	}

	if config.Debug {
		fmt.Fprintf(os.Stderr, "[DEBUG] Mode: %s\n", mode)
		fmt.Fprintf(os.Stderr, "[DEBUG] Server: %s\n", config.Server.Primary)
		fmt.Fprintf(os.Stderr, "[DEBUG] Token: %s\n", maskToken(config.Auth.Token))
	}

	// Handle based on mode
	switch mode {
	case "tui":
		// Per AI.md requirements: Check for first-run setup
		if !serverResolved {
			return runSetupWizard(config)
		}
		return runTUI(config)
	case "plain":
		// Force plain output for non-TTY
		config.Output.Color = "no"
		fallthrough
	case "cli":
		if requiresServer(flagSet.Args()) && !serverResolved {
			if !isInteractive() {
				return NewUsageError("no server passed /api/autodiscover validation; tried: " + strings.Join(triedServers, ", ") + "; use --server")
			}
			server, err := promptServerURL()
			if err != nil {
				return err
			}
			if _, err := checkServerAddress(server); err != nil {
				return NewUsageError("server failed /api/autodiscover validation")
			}
			config.resolvedServer = server
			if err := saveServerIfUnset(config, server); err != nil {
				return err
			}
		}
	if *adminFlag != "" {
		return handleAdminCommand(config, *adminFlag, flagSet.Args())
	}
	return handleCommand(config, flagSet.Args(), binaryName)
	default:
		return NewUsageError("failed to detect mode")
	}
}

func serverFlagHelp() string {
	if server := strings.TrimSpace(OfficialSite); server != "" {
		return "Server URL (default: " + server + ")"
	}
	return "Server URL"
}

func validOutputFormat(format string) bool {
	switch format {
	case "table", "json", "plain":
		return true
	default:
		return false
	}
}

func normalizeClientGlobalArgs(args []string) []string {
	valueFlags := map[string]bool{
		"--server": true, "--token": true, "--token-file": true, "--user": true,
		"--config": true, "--format": true, "--color": true, "--update": true,
		"--lang": true, "--shell": true, "--admin": true,
	}
	boolFlags := map[string]bool{"--debug": true, "--help": true, "-h": true, "--version": true, "-v": true}
	flags := make([]string, 0, len(args))
	positionals := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i:]...)
			break
		}
		name := arg
		if equals := strings.IndexByte(arg, '='); equals >= 0 {
			name = arg[:equals]
		}
		if valueFlags[name] || boolFlags[name] {
			flags = append(flags, arg)
			if valueFlags[name] && !strings.Contains(arg, "=") && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		positionals = append(positionals, arg)
	}
	return append(flags, positionals...)
}

func adminHelpRequested(args []string) bool {
	for i, arg := range args {
		if arg != "--admin" {
			continue
		}
		if i+1 < len(args) && (args[i+1] == "--help" || args[i+1] == "-h" || args[i+1] == "help") {
			return true
		}
		if i+2 < len(args) && args[i+1] == "server" && (args[i+2] == "--help" || args[i+2] == "-h" || args[i+2] == "help") {
			return true
		}
	}
	return false
}

func printAdminHelp(binaryName string) {
	fmt.Printf("Usage: %s --admin server request METHOD PATH [JSON]\n", binaryName)
	fmt.Println("Send one JSON API request to a configured server admin route.")
	fmt.Println("METHOD: GET, HEAD, OPTIONS, POST, PUT, PATCH, or DELETE")
	fmt.Println("PATH must be inside /api/{api_version}/server/{admin_path}/.")
	fmt.Println("JSON is an optional request body; authorization uses the configured bearer token.")
}

func handleAdminCommand(config *CLIConfig, adminScope string, args []string) error {
	if adminScope != "server" {
		return NewUsageError("--admin supports the server scope")
	}
	if len(args) != 3 && len(args) != 4 || len(args) > 0 && args[0] != "request" {
		return NewUsageError("usage: --admin server request METHOD PATH [JSON]")
	}
	method := strings.ToUpper(args[1])
	switch method {
	case "GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE":
	default:
		return NewUsageError("admin request method must be GET, HEAD, OPTIONS, POST, PUT, PATCH, or DELETE")
	}
	path, err := validateAdminAPIPath(config, args[2])
	if err != nil {
		return err
	}
	var body any
	if len(args) == 4 {
		if method == "GET" || method == "HEAD" || method == "OPTIONS" {
			return NewUsageError("admin request bodies are not allowed for this method")
		}
		if err := json.Unmarshal([]byte(args[3]), &body); err != nil {
			return NewUsageError("admin request body must be valid JSON")
		}
	}
	client := NewHTTPClient(config)
	var result json.RawMessage
	if err := client.RequestJSON(method, path, body, &result); err != nil {
		return err
	}
	var decoded any
	if len(result) > 0 && json.Unmarshal(result, &decoded) == nil {
		fmt.Println(NewFormatter(config.Output.Format, config.Output.Color == "no").FormatGeneric(decoded))
	}
	return nil
}

func validateAdminAPIPath(config *CLIConfig, value string) (string, error) {
	parsed, err := url.ParseRequestURI(value)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Fragment != "" || !strings.HasPrefix(parsed.Path, "/") {
		return "", NewUsageError("admin PATH must be a versioned server-admin API path")
	}
	adminPath := strings.Trim(config.Server.AdminPath, "/")
	if adminPath == "" || strings.ContainsAny(adminPath, "?#\\") {
		adminPath = "administration"
	}
	prefix := config.GetAPIPath() + "/server/" + url.PathEscape(adminPath) + "/"
	if !strings.HasPrefix(parsed.EscapedPath(), prefix) {
		return "", NewUsageError("admin PATH must stay under " + prefix)
	}
	for _, segment := range strings.Split(parsed.Path, "/") {
		if segment == "." || segment == ".." {
			return "", NewUsageError("admin PATH cannot contain dot segments")
		}
	}
	return parsed.RequestURI(), nil
}

func requiresServer(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "current", "forecast", "alerts", "moon", "moon-calendar", "sun", "locations", "severe-weather", "history", "earthquakes", "hurricanes", "login":
		return true
	default:
		return false
	}
}

func promptServerURL() (string, error) {
	reader := bufio.NewReader(os.Stdin)
	fmt.Fprint(os.Stderr, "Server URL: ")
	value, err := reader.ReadString('\n')
	if err != nil && value == "" {
		return "", NewUsageError("no server URL entered; use --server")
	}
	value = strings.TrimSpace(value)
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", NewUsageError("invalid server URL; use an http or https URL")
	}
	return strings.TrimRight(parsed.String(), "/"), nil
}

func normalizeClientUpdateArgs(args []string) []string {
	normalized := make([]string, 0, len(args))
	for index, argument := range args {
		if argument == "--update" && (index+1 == len(args) || args[index+1] != "check" && args[index+1] != "yes") {
			normalized = append(normalized, "--update=yes")
			continue
		}
		normalized = append(normalized, argument)
	}
	return normalized
}

func detectShell() string {
	if shell := strings.TrimSpace(os.Getenv("SHELL")); shell != "" {
		return filepath.Base(shell)
	}
	return "bash"
}

// detectMode determines if we should use TUI or CLI mode
// Per AI.md requirements: Mode is auto-detected, NEVER implement --tui flag
func detectMode(args []string) string {
	mode, err := resolveDisplayMode(args, "auto", display.DetectDisplayEnv())
	if err != nil {
		return "headless"
	}
	return mode
}

func resolveDisplayMode(args []string, configuredMode string, env display.DisplayEnv) (string, error) {
	if len(args) != 0 {
		if !env.IsTerminal || env.TerminalType == "dumb" {
			return "plain", nil
		}
		return "cli", nil
	}

	mode := strings.ToLower(strings.TrimSpace(configuredMode))
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != "gui" && mode != "tui" {
		return "", NewConfigError("display.mode must be auto, gui, or tui")
	}
	switch mode {
	case "gui":
		return "", NewExitError("gui_unavailable: this client build does not include GUI support", ExitUnavailable)
	case "tui":
		if !env.IsTerminal {
			return "", NewUsageError("display.mode tui requires an interactive terminal")
		}
		return "tui", nil
	default:
		if env.IsTerminal {
			return "tui", nil
		}
		return "", NewUsageError("the interactive client requires a terminal; set server.primary in cli.yml or run a CLI command")
	}
}

// handleCommand routes to the appropriate command handler
func handleCommand(config *CLIConfig, args []string, binaryName string) error {
	if len(args) == 0 {
		printUsage(binaryName)
		return nil
	}

	command := args[0]
	commandArgs := args[1:]

	// Route to appropriate command handler
	// Per AI.md requirements: No "tui" subcommand - TUI is auto-launched when no args
	switch command {
	case "login":
		return handleLoginCommand(config, commandArgs)
	case "logout":
		return handleLogoutCommand()
	case "current":
		return handleCurrentCommand(config, commandArgs)
	case "forecast":
		return handleForecastCommand(config, commandArgs)
	case "alerts":
		return handleAlertsCommand(config, commandArgs)
	case "moon":
		return handleMoonCommand(config, commandArgs)
	case "moon-calendar":
		return handlePublicWeatherCommand(config, "moon/calendar", commandArgs, []string{"location", "lat", "lon", "year", "month"})
	case "sun":
		return handlePublicWeatherCommand(config, "sun", commandArgs, []string{"location", "lat", "lon", "date"})
	case "locations":
		return handlePublicWeatherCommand(config, "weather/locations", commandArgs, nil)
	case "severe-weather":
		path := "severe-weather"
		if len(commandArgs) > 0 && !strings.HasPrefix(commandArgs[0], "-") {
			path += "/" + url.PathEscape(commandArgs[0])
			commandArgs = commandArgs[1:]
		}
		return handlePublicWeatherCommand(config, path, commandArgs, []string{"location"})
	case "history":
		return handleHistoryCommand(config, commandArgs)
	case "earthquakes":
		return handleEarthquakesCommand(config, commandArgs)
	case "hurricanes":
		return handleHurricanesCommand(config, commandArgs)
	default:
		return NewUsageError(fmt.Sprintf("unknown command: %s", command))
	}
}

// printUsage prints the usage information
// Per AI.md requirements: Shows actual binary name
func printUsage(binaryName string) {
	fmt.Printf("%s - Weather CLI\n", binaryName)
	fmt.Println()
	fmt.Println("Usage:")
	fmt.Printf("  %s [flags] <command> [args]\n", binaryName)
	fmt.Printf("  %s                          # Launch interactive TUI\n", binaryName)
	fmt.Println()
	fmt.Println("Commands:")
	for _, command := range clientCompletionCommands {
		fmt.Printf("  %-14s %s\n", command, clientCommandDescriptions[command])
	}
	fmt.Println()
	fmt.Println("Global Flags:")
	fmt.Println("  --server URL          " + strings.TrimPrefix(serverFlagHelp(), "Server URL"))
	fmt.Println("  --token TOKEN         API token for authentication")
	fmt.Println("  --token-file FILE     Read token from file")
	fmt.Println("  --user NAME           Target user or org (@user, +org, or auto-detect)")
	fmt.Println("  --config NAME         Config profile name")
	fmt.Println("  --format FORMAT       Output format: table, json, plain")
	fmt.Println("  --debug               Enable debug mode")
	fmt.Println("  --color MODE          Color output: auto|on|off (default: auto)")
	fmt.Println("  --update MODE         Check for updates or install one (check, yes)")
	fmt.Println("  --lang CODE           Language for output (default: auto)")
	fmt.Println("  --shell completions   Print shell completions")
	fmt.Println("  --shell init          Print shell init command")
	fmt.Println("  -v, --version         Show version information")
	fmt.Println("  -h, --help            Show this help message")
	fmt.Println()
	fmt.Println("CLI commands print plain text for accessible terminal use.")
	fmt.Println()
	fmt.Println("Examples:")
	fmt.Printf("  %s                                    # Launch TUI\n", binaryName)
	fmt.Printf("  %s current --location \"New York\"      # Current weather\n", binaryName)
	fmt.Printf("  %s forecast --zip 10001               # 7-day forecast\n", binaryName)
	fmt.Printf("  %s moon                               # Moon phase today\n", binaryName)
	fmt.Printf("  %s --format json current              # JSON output\n", binaryName)
	fmt.Println()
	fmt.Println("Environment Variables:")
	fmt.Println("  WTHR_TOKEN              API token")
	fmt.Println("  TOKEN                   Generic fallback API token")
	fmt.Println("  WTHR_SERVER_PRIMARY     Server URL")
	fmt.Println("  DOMAIN                  Server host or URL")
	fmt.Println("  PORT                    Optional port for DOMAIN")
	fmt.Println("  WTHR_SERVER_TIMEOUT     Request timeout")
	fmt.Println("  WTHR_OUTPUT_FORMAT      Output format")
	fmt.Println("  WTHR_OUTPUT_COLOR       Color output mode")
	fmt.Println("  WTHR_OUTPUT_EMOJI      Emoji output mode")
	fmt.Println("  WTHR_DEBUG              Enable debug output")
	fmt.Println("  NO_COLOR                Disable colors when set")
	fmt.Println()
}

// printVersion prints version information per AI.md requirements
func printVersion(binaryName string) error {
	commit := strings.TrimSpace(CommitID)
	if len(commit) > 7 {
		commit = commit[:7]
	}
	fmt.Printf("%s %s (%s)\n", binaryName, Version, commit)
	fmt.Printf("Built: %s\n", BuildDate)
	fmt.Printf("Go: %s\n", runtime.Version())
	fmt.Printf("OS/Arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	return nil
}

// commandHelp returns the command flag whose help was requested, matching both
// "--shell --help" and "--shell help"; it runs before the flag set parses so the
// command flag cannot consume the help word as its value.
func commandHelp(args []string, commands ...string) (string, bool) {
	for i := 0; i+1 < len(args); i++ {
		next := args[i+1]
		if next != "--help" && next != "-h" && next != "help" {
			continue
		}
		for _, command := range commands {
			if args[i] == "--"+command {
				return command, true
			}
		}
	}
	return "", false
}

// printCommandHelp prints the help for one command flag
func printCommandHelp(binaryName, name string) {
	switch name {
	case "shell":
		fmt.Printf("Usage: %s --shell {completions|init} [SHELL]\n", binaryName)
		fmt.Println("  --shell completions   Print shell completions")
		fmt.Println("  --shell init          Print shell init command")
	case "update":
		fmt.Printf("Usage: %s --update {check|yes}\n", binaryName)
		fmt.Println("  --update check        Check whether a newer client release exists")
		fmt.Println("  --update yes          Download, verify and install the newest client release")
	}
}

// printShellCompletions prints shell completion script
func printShellCompletions(binaryName, shell string) error {
	switch shell {
	case "bash":
		fmt.Printf(`# Bash completion for %s
_%s_completions() {
    mapfile -t COMPREPLY < <(%s --shell complete bash "$COMP_LINE" "$COMP_POINT")
}
complete -F _%s_completions %s
`, binaryName, binaryName, binaryName, binaryName, binaryName)
	case "zsh":
		fmt.Printf(`#compdef %s
_%s_completions() { compadd -- "${(@f)$('%s' --shell complete zsh "$BUFFER" "$CURSOR")}" }
compdef _%s_completions %s
`, binaryName, binaryName, binaryName, binaryName, binaryName)
	case "fish":
		fmt.Printf(`# Fish completion for %s
complete -c %s -f -a '(%s --shell complete fish (commandline --current-process) (commandline --cursor))'
`, binaryName, binaryName, binaryName)
	case "powershell", "pwsh":
		fmt.Printf(`Register-ArgumentCompleter -Native -CommandName '%s' -ScriptBlock {
    param($wordToComplete, $commandAst, $cursorPosition)
    & '%s' --shell complete powershell $commandAst.ToString() $cursorPosition | ForEach-Object { [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_) }
}
`, binaryName, binaryName)
	case "sh", "dash", "ksh":
		return NewUsageError(fmt.Sprintf("shell completions are unavailable for %s", shell))
	default:
		return NewUsageError(fmt.Sprintf("unsupported shell: %s", shell))
	}
	return nil
}

// printShellInit prints shell init command
func printShellInit(binaryName, shell string) error {
	switch shell {
	case "bash":
		fmt.Printf("eval \"$(%s --shell completions bash)\"\n", binaryName)
	case "zsh":
		fmt.Printf("eval \"$(%s --shell completions zsh)\"\n", binaryName)
	case "fish":
		fmt.Printf("%s --shell completions fish | source\n", binaryName)
	case "powershell", "pwsh":
		fmt.Printf("Invoke-Expression (& %s --shell completions %s)\n", binaryName, shell)
	case "sh", "dash", "ksh":
		fmt.Printf("# %s: %s has no programmable completion\n", binaryName, shell)
	default:
		return NewUsageError(fmt.Sprintf("unsupported shell: %s", shell))
	}
	return nil
}

// handleConfigCommand handles config subcommands
func handleConfigCommand(args []string, binaryName string) error {
	if len(args) == 0 {
		return NewUsageError("config command requires a subcommand (init, show, get, set)")
	}

	subcommand := args[0]

	switch subcommand {
	case "init":
		return InitConfig()

	case "show":
		configPath, err := ConfigPath()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(configPath)
		if err == nil {
			fmt.Println(string(data))
		} else {
			fmt.Println("# No config file found, showing defaults")
			fmt.Println("server:")
			fmt.Printf("  primary: %s\n", OfficialSite)
			fmt.Println("output:")
			fmt.Println("  format: table")
			fmt.Println("  color: auto")
		}
		return nil

	case "get":
		if len(args) < 2 {
			return NewUsageError("config get requires a key (e.g., server.primary, output.format)")
		}
		value, err := GetConfigValue(args[1])
		if err != nil {
			return err
		}
		fmt.Println(value)
		return nil

	case "set":
		if len(args) < 3 {
			return NewUsageError("config set requires a key and value")
		}
		if err := SetConfigValue(args[1], strings.Join(args[2:], " ")); err != nil {
			return err
		}
		fmt.Printf("Configuration updated: %s = %s\n", args[1], strings.Join(args[2:], " "))
		return nil

	case "path":
		configPath, err := ConfigPath()
		if err != nil {
			return err
		}
		fmt.Println(configPath)
		return nil

	default:
		return NewUsageError(fmt.Sprintf("unknown config subcommand: %s", subcommand))
	}
}

// handleLoginCommand handles the login command
func handleLoginCommand(config *CLIConfig, args []string) error {
	fmt.Printf("Server: %s\n", config.Server.Primary)
	fmt.Println()

	// Get username/email
	fmt.Print("Username or email: ")
	reader := bufio.NewReader(os.Stdin)
	identifier, err := reader.ReadString('\n')
	if err != nil {
		return NewAPIError(fmt.Sprintf("failed to read input: %v", err))
	}
	identifier = strings.TrimSpace(identifier)

	// Get password (hidden)
	fmt.Print("Password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	if err != nil {
		return NewAPIError(fmt.Sprintf("failed to read password: %v", err))
	}
	fmt.Println()

	// Make login request
	client := NewHTTPClient(config)
	loginReq := map[string]string{
		"identifier": identifier,
		"password":   string(password),
	}

	var result map[string]interface{}
	if err := client.PostJSON(config.GetAPIPath()+"/server/auth/login", loginReq, &result); err != nil {
		return err
	}

	// Extract token from response (handle unified JSON response per line 12750-12770)
	var token string
	if data, ok := result["data"].(map[string]interface{}); ok {
		token, _ = data["token"].(string)
	} else {
		token, _ = result["token"].(string)
	}
	if token == "" {
		return NewAPIError("login successful but no token in response")
	}

	// Save token
	if err := SaveToken(token); err != nil {
		return err
	}

	tokenPath, _ := TokenPath()
	fmt.Printf("\nLogin successful! Token saved to %s\n", tokenPath)
	return nil
}

// handleLogoutCommand handles the logout command
func handleLogoutCommand() error {
	tokenPath, err := TokenPath()
	if err != nil {
		return err
	}

	// Remove token file
	if err := os.Remove(tokenPath); err != nil {
		if os.IsNotExist(err) {
			fmt.Println("No token file found. Already logged out.")
			return nil
		}
		return NewConfigError(fmt.Sprintf("failed to remove token: %v", err))
	}

	fmt.Println("Logged out. Token removed.")
	return nil
}

// handleEarthquakesCommand handles the earthquakes command
func handleEarthquakesCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("earthquakes", flag.ContinueOnError)
	minMagnitude := flagSet.Float64("min-mag", 0, "Minimum magnitude")
	limit := flagSet.Int("limit", 10, "Number of results")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	path := fmt.Sprintf("%s/earthquakes?min_magnitude=%f&limit=%d", config.GetAPIPath(), *minMagnitude, *limit)

	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatJSON(result))

	return nil
}

// handleHurricanesCommand handles the hurricanes command
func handleHurricanesCommand(config *CLIConfig, args []string) error {
	flagSet := flag.NewFlagSet("hurricanes", flag.ContinueOnError)
	active := flagSet.Bool("active", true, "Show only active storms")

	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}

	path := config.GetAPIPath() + "/hurricanes"
	if *active {
		path += "?active=true"
	}

	client := NewHTTPClient(config)
	var result map[string]interface{}
	if err := client.GetJSON(path, &result); err != nil {
		return err
	}

	formatter := NewFormatter(config.Output.Format, config.Output.Color == "no")
	fmt.Println(formatter.FormatJSON(result))

	return nil
}

func handlePublicWeatherCommand(config *CLIConfig, route string, args []string, optionNames []string) error {
	flagSet := flag.NewFlagSet(route, flag.ContinueOnError)
	values := make(map[string]*string, len(optionNames))
	for _, name := range optionNames {
		values[name] = flagSet.String(name, "", "")
	}
	if err := flagSet.Parse(args); err != nil {
		return NewUsageError(err.Error())
	}
	if flagSet.NArg() != 0 {
		return NewUsageError("unexpected argument: " + flagSet.Arg(0))
	}
	query := url.Values{}
	for name, value := range values {
		if *value != "" {
			query.Set(name, *value)
		}
	}
	path := config.GetAPIPath() + "/" + route
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var result json.RawMessage
	if err := NewHTTPClient(config).GetJSON(path, &result); err != nil {
		return err
	}
	var decoded any
	if err := json.Unmarshal(result, &decoded); err != nil {
		return NewAPIError("server returned invalid JSON")
	}
	fmt.Println(NewFormatter(config.Output.Format, config.Output.Color == "no").FormatGeneric(decoded))
	return nil
}

// maskToken masks a token for debug output
func maskToken(token string) string {
	if token == "" {
		return "(empty)"
	}
	if len(token) < 8 {
		return "***"
	}
	return token[:4] + "..." + token[len(token)-4:]
}
