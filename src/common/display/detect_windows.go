//go:build windows

package display

import (
	"os"
	"strings"
)

// detectPlatformDisplay detects the display on Windows.
// Windows always has a display except when running as a service (session 0).
func (e *DisplayEnv) detectPlatformDisplay() {
	// Remote Desktop sessions have a display.
	if strings.HasPrefix(os.Getenv("SESSIONNAME"), "RDP-Tcp") {
		e.HasDisplay = true
		e.DisplayType = "windows-rdp"
		return
	}

	// Normal interactive Windows session.
	e.HasDisplay = true
	e.DisplayType = "windows"
}
