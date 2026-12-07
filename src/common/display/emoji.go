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

var clientEmojiPreference atomic.Pointer[bool]
var invalidEmojiEnvironment sync.Once

// SetClientEmojiPreference sets the CLI's loaded output preference.
func SetClientEmojiPreference(preference *bool) {
	if preference == nil {
		clientEmojiPreference.Store(nil)
		return
	}
	value := *preference
	clientEmojiPreference.Store(&value)
}

// EmojiEnabled reports whether emoji output should be used.
// Per AI.md PART 8 / PART 33, non-TTY stdout, TERM=dumb and non-empty NO_COLOR
// disable emojis absolutely. This shared gate keeps server, CLI and agent
// behavior consistent. lipgloss strips ANSI color, but not emoji runes.
func EmojiEnabled() bool {
	var preference *bool
	if cfg := appconfig.GetGlobalConfig(); cfg != nil {
		preference = cfg.Server.Output.Emoji
	}
	if clientPreference := clientEmojiPreference.Load(); clientPreference != nil {
		value := *clientPreference
		preference = &value
	}
	raw := os.Getenv("WTHR_OUTPUT_EMOJI")
	if strings.TrimSpace(raw) != "" {
		if _, err := appconfig.ParseBool(raw, false); err != nil {
			invalidEmojiEnvironment.Do(func() {
				slog.Warn("invalid boolean value, using configured output policy", "setting", "WTHR_OUTPUT_EMOJI")
			})
		}
	}
	return emojiEnabled(term.IsTerminal(int(os.Stdout.Fd())), os.Getenv("TERM"), os.Getenv("NO_COLOR"), raw, preference)
}

func emojiEnabled(terminal bool, terminalType, noColor, environment string, preference *bool) bool {
	if !terminal || terminalType == "dumb" || noColor != "" {
		return false
	}
	if strings.TrimSpace(environment) != "" {
		if enabled, err := appconfig.ParseBool(environment, false); err == nil {
			return enabled
		}
	}
	if preference != nil {
		return *preference
	}
	return true
}

// Emoji returns emoji when EmojiEnabled() is true, otherwise the plain-text
// fallback. Callers pass an ASCII fallback so output stays readable on dumb
// terminals and under NO_COLOR.
func Emoji(emoji, fallback string) string {
	if EmojiEnabled() {
		return emoji
	}
	return fallback
}
