package display

import "testing"

func TestEmojiEnabledPolicy(t *testing.T) {
	configured := true
	disabled := false
	tests := []struct {
		name         string
		terminal     bool
		terminalType string
		noColor      string
		environment  string
		preference   *bool
		want         bool
	}{
		{name: "non terminal blocks explicit config", terminal: false, preference: &configured, want: false},
		{name: "dumb terminal blocks environment", terminal: true, terminalType: "dumb", environment: "true", want: false},
		{name: "no color blocks environment and config", terminal: true, noColor: "1", environment: "true", preference: &configured, want: false},
		{name: "environment can disable configured emoji", terminal: true, environment: "false", preference: &configured, want: false},
		{name: "configured emoji disabled", terminal: true, preference: &disabled, want: false},
		{name: "automatic no color", terminal: true, noColor: "1", want: false},
		{name: "automatic terminal", terminal: true, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := emojiEnabled(test.terminal, test.terminalType, test.noColor, test.environment, test.preference)
			if got != test.want {
				t.Fatalf("emojiEnabled() = %t, want %t", got, test.want)
			}
		})
	}
}
