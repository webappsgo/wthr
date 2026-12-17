package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/config"
)

// Version information (set via ldflags during build per AI.md requirements)
var (
	Version   = "dev"
	BuildDate = "unknown"
	CommitID  = "unknown"
	// CGOEnabled is set at build time to show CGO_ENABLED status
	// Default to 0 (static binary requirement)
	CGOEnabled = "0"
)

// Command represents a CLI command
type Command struct {
	Name        string
	Description string
	// Requires root/admin
	Privileged bool
	Handler    func(args []string) error
}

// CLI manages command-line interface
type CLI struct {
	commands map[string]*Command
	flags    *flag.FlagSet
}

// NewCLI creates a new CLI instance
func NewCLI() *CLI {
	return &CLI{
		commands: make(map[string]*Command),
		// AI.md requirements: usage/error output must carry the actual (possibly
		// renamed) binary name, never a hardcoded project name
		flags: flag.NewFlagSet(filepath.Base(os.Args[0]), flag.ExitOnError),
	}
}

// RegisterCommand registers a new CLI command
func (c *CLI) RegisterCommand(cmd *Command) {
	c.commands[cmd.Name] = cmd
}

// Parse parses command line arguments
func (c *CLI) Parse(args []string) error {
	cfg, err := config.Load(args)
	if err != nil {
		return err
	}
	return c.ExecuteOptions(cfg.Runtime.CLI)
}

// ExecuteOptions handles commands after config.Load has parsed process flags.
func (c *CLI) ExecuteOptions(options config.CLIOptions) error {
	c.flags = options.Flags
	setEnv := func(key, value string) error {
		if err := os.Setenv(key, value); err != nil {
			return fmt.Errorf("failed to set %s: %w", key, err)
		}
		return nil
	}
	if options.CommandHelp != "" {
		c.printCommandHelp(options.CommandHelp)
		return setEnv("CLI_COMMAND_HANDLED", "1")
	}
	if options.Help {
		c.ShowHelp()
		return setEnv("CLI_COMMAND_HANDLED", "1")
	}
	if options.Version {
		c.ShowVersion()
		return setEnv("CLI_COMMAND_HANDLED", "1")
	}
	if options.Status {
		return setEnv("CLI_STATUS_FLAG", "1")
	}
	if options.Shell != "" {
		if err := c.handleShellCommand(options.Shell, options.Args); err != nil {
			return err
		}
		return setEnv("CLI_COMMAND_HANDLED", "1")
	}
	for _, command := range []struct {
		name string
		arg  string
		args []string
	}{
		{name: "service", arg: options.Service, args: []string{options.Service}},
		{name: "maintenance", arg: options.Maintenance, args: commandWithArgs(options.Maintenance, options.Args)},
		{name: "update", arg: options.Update, args: commandWithArgs(options.Update, options.Args)},
	} {
		if command.arg == "" {
			continue
		}
		registered, ok := c.commands[command.name]
		if !ok {
			return fmt.Errorf("%s command not registered", command.name)
		}
		if err := registered.Handler(command.args); err != nil {
			return err
		}
		return setEnv("CLI_COMMAND_HANDLED", "1")
	}
	return nil
}

func (c *CLI) printCommandHelp(name string) {
	switch name {
	case "shell":
		c.showShellHelp(filepath.Base(os.Args[0]))
	case "service":
		showServiceHelp()
	case "maintenance":
		printMaintenanceHelp()
	case "update":
		printUpdateHelp()
	}
}

func commandWithArgs(command string, args []string) []string {
	result := make([]string, 1, len(args)+1)
	result[0] = command
	return append(result, args...)
}

// ShowHelp displays help information per AI.md requirements spec
// AI.md requirements: Must show actual binary name (if renamed)
func (c *CLI) ShowHelp() {
	binaryName := filepath.Base(os.Args[0])

	// AI.md requirements: First line format
	fmt.Printf(T("cli.help.title")+"\n", binaryName, Version)
	fmt.Println()

	// Usage section
	fmt.Println(T("cli.help.usage_heading"))
	fmt.Printf(T("cli.help.usage_line")+"\n", binaryName)
	fmt.Println()

	// Information section
	fmt.Println(T("cli.help.information_heading"))
	fmt.Println(T("cli.help.flag_help"))
	fmt.Println(T("cli.help.flag_version"))
	fmt.Println(T("cli.help.flag_status"))
	fmt.Println()

	// Shell Integration section
	fmt.Println(T("cli.help.shell_integration_heading"))
	fmt.Println(T("cli.help.flag_shell_completions"))
	fmt.Println(T("cli.help.flag_shell_init"))
	fmt.Println(T("cli.help.flag_shell_help"))
	fmt.Println()

	// Server Configuration section
	fmt.Println(T("cli.help.server_configuration_heading"))
	fmt.Println(T("cli.help.flag_mode"))
	fmt.Println(T("cli.help.flag_config"))
	fmt.Println(T("cli.help.flag_data"))
	fmt.Println(T("cli.help.flag_cache"))
	fmt.Println(T("cli.help.flag_log"))
	fmt.Println(T("cli.help.flag_backup"))
	fmt.Println(T("cli.help.flag_pid"))
	fmt.Println(T("cli.help.flag_address"))
	fmt.Println(T("cli.help.flag_port"))
	fmt.Println(T("cli.help.flag_baseurl"))
	fmt.Println(T("cli.help.flag_daemon"))
	fmt.Println(T("cli.help.flag_debug"))
	fmt.Println(T("cli.help.flag_i2p"))
	fmt.Println(T("cli.help.flag_color"))
	fmt.Println(T("cli.help.flag_lang"))
	fmt.Println()

	// Service Management section
	fmt.Println(T("cli.help.service_management_heading"))
	fmt.Println(T("cli.help.flag_service"))
	fmt.Println(T("cli.help.flag_maintenance"))
	fmt.Println(T("cli.help.flag_update"))
	fmt.Println()

	// Final line per spec
	fmt.Printf(T("cli.help.footer")+"\n", binaryName)
}

// shortCommit returns the first 7 characters of a commit id (AI.md requirements "--version Output")
func shortCommit(commit string) string {
	commit = strings.TrimSpace(commit)
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// ShowVersion displays version information per AI.md requirements "--version Output"
// AI.md: Must show actual binary name (if renamed)
// Format per spec:
//
//	{binaryName} {version} ({short_commit})
//	Built: {timestamp}
//	Go: {go_version}
//	OS/Arch: {os}/{arch}
func (c *CLI) ShowVersion() {
	binaryName := filepath.Base(os.Args[0])
	fmt.Printf(T("cli.version.name_version"), binaryName, Version, shortCommit(CommitID))
	fmt.Printf(T("cli.version.built"), BuildDate)
	fmt.Printf(T("cli.version.go"), runtime.Version())
	fmt.Printf(T("cli.version.os_arch"), runtime.GOOS, runtime.GOARCH)
}

// GetFlag returns a flag value
func (c *CLI) GetFlag(name string) interface{} {
	return c.flags.Lookup(name)
}

// IsFlagSet checks if a flag was set
func (c *CLI) IsFlagSet(name string) bool {
	found := false
	c.flags.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}
