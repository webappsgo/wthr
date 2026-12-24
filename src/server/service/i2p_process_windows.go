//go:build windows

package service

import (
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func configureI2PChild(cmd *exec.Cmd) {}

func stopI2PChild(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

func managedI2PDProcess(pid int, binary, _, _ string) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, 32768)
	size := uint32(len(buffer))
	if err := windows.QueryFullProcessImageName(handle, 0, &buffer[0], &size); err != nil {
		return false
	}
	executable := windows.UTF16ToString(buffer[:size])
	expected, err := filepath.Abs(binary)
	if err != nil {
		expected = binary
	}
	return strings.EqualFold(filepath.Clean(executable), filepath.Clean(expected))
}

func i2pProcessAlive(pid int) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	result, err := windows.WaitForSingleObject(handle, 0)
	return err == nil && result == uint32(windows.WAIT_TIMEOUT)
}

func stopStaleI2PD(pid int) error { return terminateStaleI2PDProcess(pid) }

func killStaleI2PD(pid int) error { return terminateStaleI2PDProcess(pid) }

func terminateStaleI2PDProcess(pid int) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	return windows.TerminateProcess(handle, 1)
}
