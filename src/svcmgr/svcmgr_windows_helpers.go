//go:build windows

package svcmgr

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

var errUnsupportedUserService = errors.New("user service managers are unavailable on Windows")

// SystemServiceManager returns the Windows service manager.
func SystemServiceManager() (Manager, error) { return NewWindowsManager(), nil }

// UserServiceManager reports that Windows supports only system services.
func UserServiceManager() (Manager, error) { return nil, errUnsupportedUserService }

// FindInstalledManager returns the Windows service manager only when installed.
func FindInstalledManager() (Manager, error) {
	manager := NewWindowsManager()
	if manager.Status().Installed {
		return manager, nil
	}
	return nil, nil
}

// ReadPIDFile reads a numeric process ID from a file.
func ReadPIDFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(data)))
	return pid
}

// ReloadByPID is unsupported for Windows services.
func ReloadByPID(Manager) error { return errors.New("service reload by PID is unavailable on Windows") }

// RunCommand executes a system command and returns its error.
func RunCommand(name string, args ...string) error { return exec.Command(name, args...).Run() }

// CommandExists reports whether a command is available on PATH.
func CommandExists(name string) bool { _, err := exec.LookPath(name); return err == nil }

// IsRunitAvailable reports whether runit is available.
func IsRunitAvailable() bool { return false }
