package display

import (
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"

	appconfig "github.com/webappsgo/wthr/src/config"
	"golang.org/x/term"
)

// ColorModeEnvVar carries the explicit shared `--color` flag between the
// parser and this gate. It holds "auto", "yes" or "no".
const ColorModeEnvVar = "CLI_COLOR_MODE"

// ColorModeAuto leaves the decision to NO_COLOR, TTY and TERM.
const ColorModeAuto = "auto"

// ColorModeYes forces color on after the stdout and NO_COLOR gates.
const ColorModeYes = "yes"

// ColorModeNo forces color off.
const ColorModeNo = "no"

var invalidColorEnvironment sync.Once
var clientColorPreference atomic.Pointer[bool]

// SetClientColorPreference installs the CLI's config-file or environment setting.
func SetClientColorPreference(preference *bool) {
	if preference == nil {
		clientColorPreference.Store(nil)
		return
	}
	value := *preference
	clientColorPreference.Store(&value)
}

// ColorEnabled reports whether ANSI color output should be used. A non-TTY
// always disables color. On a TTY, precedence is NO_COLOR, CLI flag, TERM=dumb,
// project environment, client config, server config, then automatic enablement.
func ColorEnabled() bool {
	configured := ""
	if cfg := appconfig.GetGlobalConfig(); cfg != nil {
		configured = cfg.Server.Output.Color
	}
	environment := os.Getenv("WTHR_OUTPUT_COLOR")
	if environment != "" && !validColorMode(environment) {
		invalidColorEnvironment.Do(func() {
			slog.Warn("invalid color mode, using configured output policy", "setting", "WTHR_OUTPUT_COLOR")
		})
	}
	return colorEnabled(
		term.IsTerminal(int(os.Stdout.Fd())),
		os.Getenv("TERM"),
		os.Getenv("NO_COLOR"),
		os.Getenv(ColorModeEnvVar),
		environment,
		configured,
		clientColorPreference.Load(),
	)
}

func validColorMode(mode string) bool {
	_, valid := parseColorPreference(mode)
	return valid || strings.EqualFold(strings.TrimSpace(mode), ColorModeAuto)
}

func parseColorPreference(value string) (bool, bool) {
	if strings.TrimSpace(value) == "" || strings.EqualFold(strings.TrimSpace(value), ColorModeAuto) {
		return false, false
	}
	parsed, err := appconfig.ParseBool(value, false)
	return parsed, err == nil
}

func colorEnabled(terminal bool, terminalType, noColor, cliMode, environment, configured string, clientPreference *bool) bool {
	if !terminal {
		return false
	}
	if noColor != "" {
		return false
	}
	if enabled, explicit := parseColorPreference(cliMode); explicit {
		return enabled
	}
	if terminalType == "dumb" {
		return false
	}
	if strings.TrimSpace(environment) != "" && validColorMode(environment) {
		if enabled, explicit := parseColorPreference(environment); explicit {
			return enabled
		}
		return true
	}
	if clientPreference != nil {
		return *clientPreference
	}
	if enabled, explicit := parseColorPreference(configured); explicit {
		return enabled
	}
	return true
}
