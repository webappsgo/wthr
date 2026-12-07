//go:build !windows

package service

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func torProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func signalTorProcess(cmd *exec.Cmd) error {
	return cmd.Process.Signal(syscall.SIGTERM)
}

func torOwnerProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func terminateVerifiedStaleTor(pidPath, expectedBinary, torrcPath string, ownerPID int) (bool, error) {
	if ownerPID <= 1 || torOwnerProcessAlive(ownerPID) {
		return false, nil
	}
	contents, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil || pid <= 1 || pid == os.Getpid() {
		return false, nil
	}
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		if removeErr := os.Remove(pidPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return false, removeErr
		}
		return true, nil
	}
	if err := verifyTorProcess(pid, expectedBinary, torrcPath); err != nil {
		return false, nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return false, fmt.Errorf("signal verified Tor process: %w", err)
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			if removeErr := os.Remove(pidPath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return false, removeErr
			}
			return true, nil
		}
		select {
		case <-deadline.C:
			return false, errors.New("verified Tor process did not stop within 5 seconds")
		case <-ticker.C:
		}
	}
}

func verifyTorProcess(pid int, expectedBinary, torrcPath string) error {
	cmdline, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err == nil {
		args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
		if len(args) == 0 || !torProcessArgsMatch(args, expectedBinary, torrcPath) {
			return errors.New("PID does not match the app Tor command")
		}
		if executable, readErr := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "exe")); readErr == nil {
			expectedExecutable, evalErr := filepath.EvalSymlinks(expectedBinary)
			if evalErr != nil || executable != expectedExecutable {
				return errors.New("PID executable does not match the configured Tor binary")
			}
		}
		return nil
	}
	output, err := exec.Command("ps", "-p", strconv.Itoa(pid), "-o", "command=").Output()
	if err != nil {
		return errors.New("could not inspect process command line")
	}
	command := strings.TrimSpace(string(output))
	if !strings.HasPrefix(command, expectedBinary+" ") || !strings.Contains(command, "-f "+torrcPath) {
		return errors.New("PID does not match the app Tor command")
	}
	return nil
}
