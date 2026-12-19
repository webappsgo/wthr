package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/common/display"
	"github.com/webappsgo/wthr/src/common/terminal"
)

// captureStdout redirects os.Stdout for the duration of fn and returns what
// was written to it. Used because printUsage/printVersion/etc. write
// directly to os.Stdout rather than accepting an io.Writer.
func captureStdout(t *testing.T, fn func()) string {
	t.Helper()

	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() failed: %v", err)
	}
	os.Stdout = w

	fn()

	_ = w.Close()
	os.Stdout = orig

	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("failed to read captured stdout: %v", err)
	}
	return string(out)
}

// withTempHome points HOME at a fresh temp dir for the duration of fn,
// matching the pattern used in config_test.go / paths_test.go.
func withTempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	return home
}

func TestDetectMode(t *testing.T) {
	// The test process has no terminal, so commands use plain output while an
	// interactive launch is rejected as headless.
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no command", nil, "headless"},
		{"command arg", []string{"current"}, "plain"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := detectMode(tt.args); got != tt.want {
				t.Errorf("detectMode(%v) = %q, want %q (no real TTY in test env)", tt.args, got, tt.want)
			}
		})
	}
}

func TestResolveDisplayMode(t *testing.T) {
	terminal := display.DisplayEnv{IsTerminal: true, TerminalType: "xterm"}
	pipe := display.DisplayEnv{TerminalType: "dumb"}
	forcedGUI, err := resolveDisplayMode(nil, "gui", terminal)
	if forcedGUI != "" || err == nil || !strings.Contains(err.Error(), "gui_unavailable") {
		t.Fatalf("forced GUI = %q, %v; want gui_unavailable", forcedGUI, err)
	}
	if got, err := resolveDisplayMode(nil, "tui", terminal); err != nil || got != "tui" {
		t.Fatalf("forced TUI = %q, %v; want tui", got, err)
	}
	if got, err := resolveDisplayMode([]string{"current"}, "gui", pipe); err != nil || got != "plain" {
		t.Fatalf("command with GUI preference = %q, %v; want plain", got, err)
	}
	if _, err := resolveDisplayMode(nil, "tui", pipe); err == nil {
		t.Fatal("forced TUI without a terminal unexpectedly succeeded")
	}
	if _, err := resolveDisplayMode(nil, "invalid", terminal); err == nil {
		t.Fatal("invalid display mode unexpectedly succeeded")
	}
}

func TestHandleCommand(t *testing.T) {
	withTempHome(t)

	t.Run("empty args prints usage and returns nil", func(t *testing.T) {
		out := captureStdout(t, func() {
			if err := handleCommand(DefaultConfig(), nil, "wthr-cli"); err != nil {
				t.Errorf("expected nil error, got %v", err)
			}
		})
		if !strings.Contains(out, "Usage:") {
			t.Errorf("expected usage text in output, got %q", out)
		}
	})

	t.Run("unknown command returns usage error", func(t *testing.T) {
		err := handleCommand(DefaultConfig(), []string{"bogus"}, "wthr-cli")
		if err == nil {
			t.Fatal("expected error for unknown command")
		}
		exitErr, ok := err.(*ExitError)
		if !ok {
			t.Fatalf("expected *ExitError, got %T", err)
		}
		if exitErr.Code != ExitUsageError {
			t.Errorf("expected ExitUsageError, got %d", exitErr.Code)
		}
	})

	t.Run("version is available only as a flag", func(t *testing.T) {
		if err := handleCommand(DefaultConfig(), []string{"version"}, "wthr-cli"); err == nil {
			t.Fatal("version subcommand unexpectedly succeeded")
		}
	})

	t.Run("logout routes correctly with no token file", func(t *testing.T) {
		out := captureStdout(t, func() {
			if err := handleCommand(DefaultConfig(), []string{"logout"}, "wthr-cli"); err != nil {
				t.Errorf("expected nil error, got %v", err)
			}
		})
		if !strings.Contains(out, "Already logged out") {
			t.Errorf("expected already-logged-out message, got %q", out)
		}
	})

	t.Run("config with no subcommand returns usage error", func(t *testing.T) {
		err := handleCommand(DefaultConfig(), []string{"config"}, "wthr-cli")
		if err == nil {
			t.Fatal("expected error")
		}
		if exitErr, ok := err.(*ExitError); !ok || exitErr.Code != ExitUsageError {
			t.Errorf("expected usage error, got %v", err)
		}
	})
}

func TestPrintUsage(t *testing.T) {
	out := captureStdout(t, func() {
		printUsage("wthr-cli")
	})
	for _, want := range []string{"wthr-cli", "current", "forecast", "--server URL", "--format FORMAT", "Environment Variables:", "accessible terminal use"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected usage output to contain %q", want)
		}
	}
	for _, forbidden := range []string{"--output", "yaml, csv", "config       Manage", "version      Show", "screen reader users can set display.mode: tui"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("usage output contains unsupported text %q", forbidden)
		}
	}
}

func TestNormalizeClientGlobalArgs(t *testing.T) {
	got := normalizeClientGlobalArgs([]string{"current", "--location", "Boston", "--format", "json"})
	want := []string{"--format", "json", "current", "--location", "Boston"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("normalized args = %q, want %q", got, want)
	}
}

func TestPrintVersion(t *testing.T) {
	out := captureStdout(t, func() {
		if err := printVersion("wthr-cli"); err != nil {
			t.Errorf("expected nil error, got %v", err)
		}
	})
	for _, want := range []string{"wthr-cli ", "Built:", "Go:", "OS/Arch:"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected version output to contain %q, got %q", want, out)
		}
	}
}

func TestPrintShellCompletions(t *testing.T) {
	tests := []struct {
		shell   string
		wantErr bool
		want    string
	}{
		{"bash", false, "--shell complete bash"},
		{"zsh", false, "--shell complete zsh"},
		{"fish", false, "--shell complete fish"},
		{"powershell", false, "--shell complete powershell"},
		{"pwsh", false, "--shell complete powershell"},
		{"sh", true, ""},
	}

	for _, tt := range tests {
		t.Run(tt.shell, func(t *testing.T) {
			var err error
			out := captureStdout(t, func() {
				err = printShellCompletions("wthr-cli", tt.shell)
			})
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error for shell without completion support")
				}
				if exitErr, ok := err.(*ExitError); !ok || exitErr.Code != ExitUsageError {
					t.Errorf("expected usage error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("expected output to contain %q, got %q", tt.want, out)
			}
		})
	}
}

func TestClientCompletionWholeLineAndNoRepeat(t *testing.T) {
	for _, line := range []string{"wthr-cli current --", "wthr-cli --format json current --"} {
		got := completeClientLine("wthr-cli", line, len(line))
		if !containsString(got, "--lat") || !containsString(got, "--location") {
			t.Errorf("completion for %q omitted current-command flags: %v", line, got)
		}
	}
	line := "wthr-cli current --lat 40 --"
	got := completeClientLine("wthr-cli", line, len(line))
	if containsString(got, "--lat") {
		t.Errorf("already-used flag was offered again: %v", got)
	}
	for _, test := range []struct{ line, want string }{
		{"wthr-cli --format ", "json"},
		{"wthr-cli --shell completions ", "powershell"},
	} {
		got := completeClientLine("wthr-cli", test.line, len(test.line))
		if !containsString(got, test.want) {
			t.Errorf("completion for %q omitted %q: %v", test.line, test.want, got)
		}
	}
}

func TestClientCompletionTokenizationAndCursorPositions(t *testing.T) {
	tokens, partial := completionTokens(`wthr-cli current --location "New York" --format js`)
	if partial != "js" || strings.Join(tokens, "|") != "wthr-cli|current|--location|New York|--format|js" {
		t.Fatalf("completionTokens() = (%q, %q)", tokens, partial)
	}
	tokens, partial = completionTokens("wthr-cli current --location New\\ York ")
	if partial != "" || strings.Join(tokens, "|") != "wthr-cli|current|--location|New York" {
		t.Fatalf("escaped completionTokens() = (%q, %q)", tokens, partial)
	}
	tests := []struct {
		name     string
		line     string
		shell    string
		position int
		want     int
	}{
		{"start", "abc", "bash", 0, 0},
		{"bash byte offset", "abc", "bash", 9, 3},
		{"zsh rune offset", "a界b", "zsh", 2, len("a界")},
		{"PowerShell UTF-16 offset", "a😀b", "powershell", 3, len("a😀")},
		{"PowerShell clamp", "abc", "pwsh", 99, 3},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := completionCursorByteIndex(test.line, test.shell, test.position); got != test.want {
				t.Fatalf("completionCursorByteIndex() = %d, want %d", got, test.want)
			}
		})
	}
}

func TestClientCompletionProfilesAndFlagValues(t *testing.T) {
	home := withTempHome(t)
	configDir := filepath.Join(home, ".config", "webappsgo", "wthr")
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cli.yml", "work.yml", "shared.yaml", "ignored.txt"} {
		if err := os.WriteFile(filepath.Join(configDir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		line string
		want string
	}{
		{"wthr-cli --format ", "table"},
		{"wthr-cli --color o", "on"},
		{"wthr-cli --shell completions ", "pwsh"},
		{"wthr-cli hurricanes --active ", "false"},
		{"wthr-cli --config work", "work"},
	}
	for _, test := range tests {
		got := completeClientLine("wthr-cli", test.line, len(test.line))
		if !containsString(got, test.want) {
			t.Errorf("completion for %q omitted %q: %v", test.line, test.want, got)
		}
	}
	if got := completeClientLine("wthr-cli", "wthr-cli --config ", len("wthr-cli --config ")); !containsString(got, "shared") {
		t.Fatalf("profile completion omitted shared.yaml: %v", got)
	}
	if completionFlagTakesValue("--debug") || completionFlagTakesValue("--help") || completionFlagTakesValue("--version") || !completionFlagTakesValue("--unknown") {
		t.Fatal("completionFlagTakesValue() returned incorrect boolean behavior")
	}
}

func TestRunClientCompletionInvalidArgumentsAreNoOp(t *testing.T) {
	output := captureStdout(t, func() {
		if err := runClientCompletion([]string{"complete", "bash"}); err != nil {
			t.Errorf("runClientCompletion() error = %v", err)
		}
	})
	if output != "" {
		t.Fatalf("invalid completion arguments printed %q", output)
	}
}

func TestTUIDraftPersistenceAndMinimumSizing(t *testing.T) {
	withTempHome(t)
	if err := saveTUIDraft("NYC,2026-12-18", "Location,Date", int(viewInput)); err != nil {
		t.Fatalf("saveTUIDraft() failed: %v", err)
	}
	input, label, view, err := loadTUIDraft()
	if err != nil {
		t.Fatalf("loadTUIDraft() failed: %v", err)
	}
	if input != "NYC,2026-12-18" || label != "Location,Date" || view != int(viewInput) {
		t.Fatalf("restored draft = (%q, %q, %d)", input, label, view)
	}
	if got := clientSizeMode(39, 24); got != terminal.SizeModeMicro {
		t.Errorf("39-column terminal mode = %v, want micro", got)
	}
	if got := clientSizeMode(80, 24); got != terminal.SizeModeStandard {
		t.Errorf("80x24 terminal mode = %v, want standard", got)
	}
}

func TestPrintShellInit(t *testing.T) {
	tests := []struct {
		shell   string
		wantErr bool
		want    string
	}{
		{"bash", false, "eval \"$(wthr-cli --shell completions bash)\""},
		{"zsh", false, "eval \"$(wthr-cli --shell completions zsh)\""},
		{"fish", false, "wthr-cli --shell completions fish | source"},
		{"csh", true, ""},
	}

	for _, tt := range tests {
		t.Run(tt.shell, func(t *testing.T) {
			var err error
			out := captureStdout(t, func() {
				err = printShellInit("wthr-cli", tt.shell)
			})
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error for unsupported shell")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("expected output to contain %q, got %q", tt.want, out)
			}
		})
	}
}

func TestHandleConfigCommand(t *testing.T) {
	t.Run("no subcommand errors", func(t *testing.T) {
		err := handleConfigCommand(nil, "wthr-cli")
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("unknown subcommand errors", func(t *testing.T) {
		withTempHome(t)
		err := handleConfigCommand([]string{"bogus"}, "wthr-cli")
		if err == nil {
			t.Fatal("expected error")
		}
	})

	t.Run("init creates config file", func(t *testing.T) {
		withTempHome(t)
		if err := handleConfigCommand([]string{"init"}, "wthr-cli"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		configPath, err := ConfigPath()
		if err != nil {
			t.Fatalf("ConfigPath() failed: %v", err)
		}
		if _, err := os.Stat(configPath); err != nil {
			t.Errorf("expected config file to exist after init: %v", err)
		}
	})

	t.Run("show prints defaults when no config exists", func(t *testing.T) {
		withTempHome(t)
		out := captureStdout(t, func() {
			if err := handleConfigCommand([]string{"show"}, "wthr-cli"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if !strings.Contains(out, "No config file found") {
			t.Errorf("expected default-config message, got %q", out)
		}
	})

	t.Run("show prints file contents when config exists", func(t *testing.T) {
		withTempHome(t)
		if err := handleConfigCommand([]string{"init"}, "wthr-cli"); err != nil {
			t.Fatalf("init failed: %v", err)
		}
		out := captureStdout(t, func() {
			if err := handleConfigCommand([]string{"show"}, "wthr-cli"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if strings.Contains(out, "No config file found") {
			t.Errorf("expected actual config contents, got default message: %q", out)
		}
	})

	t.Run("get requires a key", func(t *testing.T) {
		withTempHome(t)
		err := handleConfigCommand([]string{"get"}, "wthr-cli")
		if err == nil {
			t.Fatal("expected error for missing key")
		}
	})

	t.Run("get returns value after init", func(t *testing.T) {
		withTempHome(t)
		if err := handleConfigCommand([]string{"init"}, "wthr-cli"); err != nil {
			t.Fatalf("init failed: %v", err)
		}
		out := captureStdout(t, func() {
			if err := handleConfigCommand([]string{"get", "output.format"}, "wthr-cli"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if strings.TrimSpace(out) == "" {
			t.Error("expected a non-empty value")
		}
	})

	t.Run("set requires key and value", func(t *testing.T) {
		withTempHome(t)
		if err := handleConfigCommand([]string{"init"}, "wthr-cli"); err != nil {
			t.Fatalf("init failed: %v", err)
		}
		if err := handleConfigCommand([]string{"set", "output.format"}, "wthr-cli"); err == nil {
			t.Fatal("expected error for missing value")
		}
	})

	t.Run("set updates value", func(t *testing.T) {
		withTempHome(t)
		if err := handleConfigCommand([]string{"init"}, "wthr-cli"); err != nil {
			t.Fatalf("init failed: %v", err)
		}
		out := captureStdout(t, func() {
			if err := handleConfigCommand([]string{"set", "output.format", "json"}, "wthr-cli"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if !strings.Contains(out, "output.format = json") {
			t.Errorf("expected confirmation message, got %q", out)
		}
	})

	t.Run("path prints config file location", func(t *testing.T) {
		withTempHome(t)
		out := captureStdout(t, func() {
			if err := handleConfigCommand([]string{"path"}, "wthr-cli"); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if !strings.Contains(out, "cli.yml") {
			t.Errorf("expected config path in output, got %q", out)
		}
	})
}

func TestHandleLogoutCommand(t *testing.T) {
	t.Run("no token file present", func(t *testing.T) {
		withTempHome(t)
		out := captureStdout(t, func() {
			if err := handleLogoutCommand(); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if !strings.Contains(out, "Already logged out") {
			t.Errorf("expected already-logged-out message, got %q", out)
		}
	})

	t.Run("removes existing token file", func(t *testing.T) {
		withTempHome(t)
		tokenPath, err := TokenPath()
		if err != nil {
			t.Fatalf("TokenPath() failed: %v", err)
		}
		if err := os.MkdirAll(filepath.Dir(tokenPath), 0700); err != nil {
			t.Fatalf("failed to create token dir: %v", err)
		}
		if err := os.WriteFile(tokenPath, []byte("secret-token"), 0600); err != nil {
			t.Fatalf("failed to write token file: %v", err)
		}

		out := captureStdout(t, func() {
			if err := handleLogoutCommand(); err != nil {
				t.Errorf("unexpected error: %v", err)
			}
		})
		if !strings.Contains(out, "Logged out") {
			t.Errorf("expected logged-out message, got %q", out)
		}
		if _, err := os.Stat(tokenPath); !os.IsNotExist(err) {
			t.Errorf("expected token file to be removed, stat err=%v", err)
		}
	})
}

func TestMaskToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  string
	}{
		{"empty", "", "(empty)"},
		{"short", "abc123", "***"},
		{"exactly 8 chars", "abcd1234", "abcd...1234"},
		{"long token", "sk_live_abcdefgh1234", "sk_l...1234"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := maskToken(tt.token); got != tt.want {
				t.Errorf("maskToken(%q) = %q, want %q", tt.token, got, tt.want)
			}
		})
	}
}

func TestHandleEarthquakesAndHurricanesCommandFlags(t *testing.T) {
	// These commands are also exercised in commands_test.go with an
	// httptest.Server. Here we only verify flag-parsing error paths that
	// don't require a live server since flag.ContinueOnError returns
	// before any network call is attempted.
	t.Run("earthquakes rejects unknown flag", func(t *testing.T) {
		err := handleEarthquakesCommand(DefaultConfig(), []string{"--bogus"})
		if err == nil {
			t.Fatal("expected usage error for unknown flag")
		}
		if exitErr, ok := err.(*ExitError); !ok || exitErr.Code != ExitUsageError {
			t.Errorf("expected usage error, got %v", err)
		}
	})

	t.Run("hurricanes rejects unknown flag", func(t *testing.T) {
		err := handleHurricanesCommand(DefaultConfig(), []string{"--bogus"})
		if err == nil {
			t.Fatal("expected usage error for unknown flag")
		}
		if exitErr, ok := err.(*ExitError); !ok || exitErr.Code != ExitUsageError {
			t.Errorf("expected usage error, got %v", err)
		}
	})
}

func TestPublicWeatherCommandRejectsUnknownFlags(t *testing.T) {
	for _, route := range []string{"moon/calendar", "sun", "weather/locations", "severe-weather"} {
		err := handlePublicWeatherCommand(DefaultConfig(), route, []string{"--unknown"}, nil)
		if err == nil {
			t.Errorf("route %q accepted an unknown flag", route)
			continue
		}
		if exitErr, ok := err.(*ExitError); !ok || exitErr.Code != ExitUsageError {
			t.Errorf("route %q error = %v, want usage error", route, err)
		}
	}
}

func TestValidateAdminAPIPath(t *testing.T) {
	config := DefaultConfig()
	valid := config.GetAPIPath() + "/server/administration/logs"
	if _, err := validateAdminAPIPath(config, valid); err != nil {
		t.Fatalf("valid admin path rejected: %v", err)
	}
	for _, invalid := range []string{
		"https://example.invalid" + valid,
		"/api/v1/server/administration/../auth/check",
		"/api/v1/server/administration%2flogs",
	} {
		if _, err := validateAdminAPIPath(config, invalid); err == nil {
			t.Errorf("invalid admin path %q accepted", invalid)
		}
	}
}

func TestAdminCommandValidationAndRequest(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"other", "GET", "/api/v1/server/administration/logs"},
		{"request", "TRACE", "/api/v1/server/administration/logs"},
		{"request", "GET", "/api/v1/server/administration/logs", "{}"},
		{"request", "POST", "/api/v1/server/administration/logs", "{"},
	} {
		if err := handleAdminCommand(DefaultConfig(), "server", args); err == nil {
			t.Errorf("handleAdminCommand(%q) succeeded, want validation error", args)
		}
	}
	if err := handleAdminCommand(DefaultConfig(), "user", []string{"request", "GET", "/api/v1/server/administration/logs"}); err == nil {
		t.Fatal("handleAdminCommand accepted a non-server admin scope")
	}
	for _, args := range [][]string{{"request", "GET"}, {"request", "GET", "/api/v1/server/administration/logs", "{}", "extra"}} {
		if err := handleAdminCommand(DefaultConfig(), "server", args); err == nil {
			t.Errorf("handleAdminCommand(%q) succeeded with invalid argument count", args)
		}
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/server/administration/logs/settings" {
			t.Errorf("request = %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer admin-token" {
			t.Errorf("Authorization = %q", r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		if body["enabled"] != true {
			t.Errorf("request body = %#v", body)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"data":{"enabled":true}}`)
	}))
	defer server.Close()
	config := DefaultConfig()
	config.Server.Primary = server.URL
	config.Auth.Token = "admin-token"
	config.Server.Retry = 0
	output := captureStdout(t, func() {
		if err := handleAdminCommand(config, "server", []string{
			"request", "POST", "/api/v1/server/administration/logs/settings", `{"enabled":true}`,
		}); err != nil {
			t.Errorf("handleAdminCommand() error = %v", err)
		}
	})
	if !strings.Contains(output, "enabled") {
		t.Fatalf("admin request output = %q, want decoded JSON data", output)
	}
}

func TestAdminHelpRequestedAndPrinted(t *testing.T) {
	for _, args := range [][]string{
		{"--admin", "--help"},
		{"--admin", "help"},
		{"--admin", "server", "--help"},
		{"--admin", "server", "help"},
	} {
		if !adminHelpRequested(args) {
			t.Errorf("adminHelpRequested(%q) = false", args)
		}
	}
	for _, args := range [][]string{{"--help"}, {"--admin"}, {"--admin", "server"}} {
		if adminHelpRequested(args) {
			t.Errorf("adminHelpRequested(%q) = true", args)
		}
	}
	output := captureStdout(t, func() { printAdminHelp("renamed-cli") })
	if !strings.Contains(output, "renamed-cli --admin server request") || !strings.Contains(output, "authorization uses the configured bearer token") {
		t.Fatalf("admin help omitted usage details: %q", output)
	}
}

// TestClientCommandHelp covers the command-flag help pre-scan (AI.md requirements).
func TestClientCommandHelp(t *testing.T) {
	if name, ok := commandHelp([]string{"--shell", "--help"}, "shell", "update"); !ok || name != "shell" {
		t.Errorf("shell --help = %q,%v", name, ok)
	}
	if _, ok := commandHelp([]string{"--help"}, "shell", "update"); ok {
		t.Error("plain --help must not match a command flag")
	}
}
