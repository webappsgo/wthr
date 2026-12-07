//go:build windows

package svcmgr

import "errors"

// KnownSystemManagers returns the service manager supported on Windows.
func KnownSystemManagers() []Manager { return []Manager{NewWindowsManager()} }

// KnownUserManagers returns no user-scoped managers on Windows.
func KnownUserManagers() []Manager { return nil }

// SystemdUnitPath is unavailable on Windows.
func SystemdUnitPath(bool) (string, error) {
	return "", errors.New("systemd is unavailable on Windows")
}

// LaunchdPlistPath is unavailable on Windows.
func LaunchdPlistPath(bool) (string, error) {
	return "", errors.New("launchd is unavailable on Windows")
}
