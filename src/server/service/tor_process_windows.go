//go:build windows

package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func torProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}

func signalTorProcess(cmd *exec.Cmd) error {
	return cmd.Process.Kill()
}

func torOwnerProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	output, err := exec.Command("tasklist.exe", "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
	if err != nil {
		return true
	}
	if strings.Contains(string(output), "INFO: No tasks are running") {
		return false
	}
	return strings.Contains(string(output), fmt.Sprintf("\"%d\"", pid))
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
	if !torOwnerProcessAlive(pid) {
		return removeTorPIDFile(pidPath)
	}
	const script = `$targetId = [int]$env:TOR_STALE_PID
$p = Get-CimInstance -ClassName Win32_Process -Filter ("ProcessId = " + $targetId)
if ($null -eq $p) { exit 3 }
$expected = [IO.Path]::GetFullPath($env:TOR_EXPECTED_BINARY)
$actual = [IO.Path]::GetFullPath($p.ExecutablePath)
$torrc = [IO.Path]::GetFullPath($env:TOR_EXPECTED_CONFIG)
$pattern = '(?i)(?:^|\s)-f\s+"?' + [Regex]::Escape($torrc) + '"?(?:\s|$)'
if (($actual -ine $expected) -or ($p.CommandLine -notmatch $pattern)) { exit 2 }
$result = Invoke-CimMethod -InputObject $p -MethodName Terminate
if ($result.ReturnValue -eq 0) { exit 0 }
exit 4`
	command := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	command.Env = torProcessEnvironment(os.Environ(), map[string]string{
		"TOR_STALE_PID":       strconv.Itoa(pid),
		"TOR_EXPECTED_BINARY": expectedBinary,
		"TOR_EXPECTED_CONFIG": torrcPath,
	})
	if err := command.Run(); err != nil {
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			return false, nil
		}
		switch exitError.ExitCode() {
		case 2:
			return false, nil
		case 3:
			return removeTorPIDFile(pidPath)
		default:
			return false, fmt.Errorf("verified Tor process termination failed")
		}
	}
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for torOwnerProcessAlive(pid) {
		select {
		case <-deadline.C:
			return false, errors.New("verified Tor process did not stop within 5 seconds")
		case <-ticker.C:
		}
	}
	return removeTorPIDFile(pidPath)
}

func torProcessEnvironment(base []string, overrides map[string]string) []string {
	env := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		key, _, _ := strings.Cut(entry, "=")
		if _, overridden := lookupEnvironmentOverride(overrides, key); overridden {
			continue
		}
		env = append(env, entry)
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

func lookupEnvironmentOverride(overrides map[string]string, key string) (string, bool) {
	for overrideKey, value := range overrides {
		if strings.EqualFold(overrideKey, key) {
			return value, true
		}
	}
	return "", false
}

func removeTorPIDFile(path string) (bool, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	return true, nil
}
