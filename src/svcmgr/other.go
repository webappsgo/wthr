//go:build !windows

package svcmgr

import "errors"

// NewWindowsManager is never reached on this platform: only the Windows build selects it.
func NewWindowsManager() Manager {
	return unsupportedWindowsManager{}
}

// unsupportedWindowsManager satisfies Manager on platforms that have no Windows service.
type unsupportedWindowsManager struct{}

var errWindowsOnly = errors.New("the Windows service manager is only available on Windows")

func (unsupportedWindowsManager) Name() string             { return "Windows Service" }
func (unsupportedWindowsManager) IsSystem() bool           { return true }
func (unsupportedWindowsManager) RefreshDefinition() error { return errWindowsOnly }
func (unsupportedWindowsManager) Install() error           { return errWindowsOnly }
func (unsupportedWindowsManager) Uninstall() error         { return errWindowsOnly }
func (unsupportedWindowsManager) Disable() error           { return errWindowsOnly }
func (unsupportedWindowsManager) Control(string) error     { return errWindowsOnly }
func (unsupportedWindowsManager) Status() Status           { return Status{} }
