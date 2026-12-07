//go:build windows

package paths

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

var systemModeAtStart = detectSystemMode()

func detectSystemMode() bool {
	if windows.GetCurrentProcessToken().IsElevated() {
		return true
	}
	isService, err := svc.IsWindowsService()
	return err == nil && isService
}
