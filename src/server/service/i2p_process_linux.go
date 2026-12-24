//go:build linux

package service

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func configureI2PChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}

func stopI2PChild(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}

func managedI2PDProcess(pid int, binary, configPath, pidPath string) bool {
	commandPath := fmt.Sprintf("/proc/%d/exe", pid)
	commandLinePath := fmt.Sprintf("/proc/%d/cmdline", pid)
	executable, err := os.Readlink(commandPath)
	if err != nil {
		return false
	}
	expected, err := filepath.EvalSymlinks(binary)
	if err != nil {
		expected = binary
	}
	if executable != expected {
		return false
	}
	commandLine, err := os.ReadFile(commandLinePath)
	if err != nil {
		return false
	}
	args := strings.Split(strings.TrimRight(string(commandLine), "\x00"), "\x00")
	return hasI2PDArgumentPair(args, "--conf", configPath) && hasI2PDArgumentPair(args, "--pidfile", pidPath)
}

func hasI2PDArgumentPair(args []string, name, value string) bool {
	for index := 0; index+1 < len(args); index++ {
		if args[index] == name && args[index+1] == value {
			return true
		}
	}
	return false
}

func i2pProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func stopStaleI2PD(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

func killStaleI2PD(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
