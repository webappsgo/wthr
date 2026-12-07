package display

import "testing"

func TestColorEnabledPolicy(t *testing.T) {
	tests := []struct {
		name         string
		terminal     bool
		terminalType string
		noColor      string
		cliMode      string
		environment  string
		configured   string
		client       *bool
		want         bool
	}{
		{name: "non terminal blocks cli force", terminal: false, cliMode: ColorModeYes, want: false},
		{name: "cli no wins", terminal: true, cliMode: ColorModeNo, environment: ColorModeYes, want: false},
		{name: "no color blocks cli force", terminal: true, noColor: "1", cliMode: ColorModeYes, want: false},
		{name: "cli yes overrides dumb", terminal: true, terminalType: "dumb", cliMode: ColorModeYes, want: true},
		{name: "dumb blocks environment", terminal: true, terminalType: "dumb", environment: ColorModeYes, want: false},
		{name: "no color blocks environment", terminal: true, noColor: "1", environment: ColorModeYes, configured: ColorModeYes, want: false},
		{name: "environment overrides config", terminal: true, environment: ColorModeYes, configured: ColorModeNo, want: true},
		{name: "config enables output", terminal: true, configured: ColorModeYes, want: true},
		{name: "client config enables output", terminal: true, client: boolPointer(true), want: true},
		{name: "no color disables automatic output", terminal: true, noColor: "1", want: false},
		{name: "automatic terminal enables output", terminal: true, want: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := colorEnabled(test.terminal, test.terminalType, test.noColor, test.cliMode, test.environment, test.configured, test.client)
			if got != test.want {
				t.Fatalf("colorEnabled() = %t, want %t", got, test.want)
			}
		})
	}
}

func boolPointer(value bool) *bool { return &value }
