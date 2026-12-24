//go:build !linux && !windows

package service

import (
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func configureI2PChild(cmd *exec.Cmd) {}

func stopI2PChild(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}

func managedI2PDProcess(pid int, binary, configPath, pidPath string) bool {
	output, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return false
	}
	command := strings.TrimSpace(string(output))
	if command == "" || filepath.Base(binary) != filepath.Base(strings.Fields(command)[0]) {
		return false
	}
	return strings.Contains(command, configPath) && strings.Contains(command, pidPath)
}

func i2pProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func stopStaleI2PD(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

func killStaleI2PD(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
