//go:build !windows

package svcmgr

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/util"
)

// SystemServiceManager returns the system service manager of this host.
func SystemServiceManager() (Manager, error) {
	switch runtime.GOOS {
	case "linux":
		kind, err := detectLinuxInit()
		if err != nil {
			return nil, errors.New(translate("cli.service.no_manager"))
		}
		switch kind {
		case initSystemd:
			return &systemdManager{}, nil
		case initOpenRC:
			return &openRCManager{}, nil
		case initSysV:
			return &sysVManager{}, nil
		default:
			return &runitManager{}, nil
		}
	case "darwin":
		return &launchdManager{}, nil
	case "freebsd", "openbsd", "netbsd":
		return &rcdManager{}, nil
	case "windows":
		return NewWindowsManager(), nil
	default:
		return nil, fmt.Errorf(translate("cli.service.unsupported_platform"), runtime.GOOS)
	}
}

// UserServiceManager returns the user-level service manager of this host: systemd --user on
// Linux and a LaunchAgent on macOS.
func UserServiceManager() (Manager, error) {
	switch runtime.GOOS {
	case "linux":
		if !CommandExists("systemctl") {
			return nil, errors.New(translate("cli.service.no_user_manager"))
		}
		return &systemdManager{user: true}, nil
	case "darwin":
		return &launchdManager{user: true}, nil
	default:
		return nil, fmt.Errorf(translate("cli.service.user_unsupported"), runtime.GOOS)
	}
}

// FindInstalledManager returns the manager that has the service installed, the system one
// first. It returns nil when the service is not installed anywhere.
func FindInstalledManager() (Manager, error) {
	var firstErr error

	for _, build := range []func() (Manager, error){SystemServiceManager, UserServiceManager} {
		manager, err := build()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if manager.Status().Installed {
			return manager, nil
		}
	}

	return nil, firstErr
}

// runQuiet runs a command and reports whether it exited successfully.
func runQuiet(name string, args ...string) bool {
	return exec.Command(name, args...).Run() == nil
}

// commandOutput runs a command and returns its trimmed standard output.
func commandOutput(name string, args ...string) string {
	output, err := exec.Command(name, args...).Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}

// ReadPIDFile reads the process ID in a PID file; it returns 0 when the file is missing or
// does not hold a number.
func ReadPIDFile(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}

	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		return 0
	}

	return pid
}

// ReloadByPID reloads a service by sending SIGHUP to its main process. The server ignores
// SIGHUP because its config reloads automatically through the file watcher (AI.md requirements),
// so the signal is the harmless "reload via init system" for managers with no reload verb.
func ReloadByPID(manager Manager) error {
	status := manager.Status()
	if !status.Running || status.PID <= 0 {
		return errors.New(translate("cli.service.not_running"))
	}

	process, err := os.FindProcess(status.PID)
	if err != nil {
		return err
	}

	return process.Signal(syscall.SIGHUP)
}

// systemdManager manages the service through systemd, as a system unit or a user unit.
type systemdManager struct {
	user bool
}

func (m *systemdManager) Name() string {
	if m.user {
		return "systemd --user"
	}

	return "systemd"
}

func (m *systemdManager) IsSystem() bool {
	return !m.user
}

// unitPath is the unit file of this manager.
func (m *systemdManager) unitPath() (string, error) {
	if !m.user {
		return "/etc/systemd/system/" + serviceName + ".service", nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, ".config", "systemd", "user", serviceName+".service"), nil
}

// systemctlArgs prefixes --user for a user unit.
func (m *systemdManager) systemctlArgs(args ...string) []string {
	if m.user {
		return append([]string{"--user"}, args...)
	}

	return args
}

func (m *systemdManager) ctl(args ...string) error {
	return RunCommand("systemctl", m.systemctlArgs(args...)...)
}

func (m *systemdManager) RefreshDefinition() error {
	path, err := m.unitPath()
	if err != nil {
		return err
	}
	content := serviceTemplate(systemdUnitTemplate)
	if m.user {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		content = serviceTemplateFor(systemdUserUnitTemplate, executable)
	}
	if _, err := writeServiceDefinition(path, []byte(content), 0o644); err != nil {
		return err
	}
	return m.ctl("daemon-reload")
}

func (m *systemdManager) Install() error {
	// the unit sandbox (ProtectSystem=strict) makes /etc read-only, so the service itself cannot
	// create its account at startup; a system unit gets the account and directories here
	if !m.user {
		if err := prepareServiceHost(); err != nil {
			return err
		}
	}

	path, err := m.unitPath()
	if err != nil {
		return err
	}

	content := serviceTemplate(systemdUnitTemplate)
	if m.user {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		content = serviceTemplateFor(systemdUserUnitTemplate, executable)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}

	for _, step := range [][]string{{"daemon-reload"}, {"enable", serviceName}, {"start", serviceName}} {
		if err := m.ctl(step...); err != nil {
			return err
		}
	}

	return nil
}

func (m *systemdManager) Uninstall() error {
	_ = m.ctl("stop", serviceName)
	_ = m.ctl("disable", serviceName)

	path, err := m.unitPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}

	return m.ctl("daemon-reload")
}

func (m *systemdManager) Disable() error {
	if err := m.ctl("stop", serviceName); err != nil {
		return err
	}

	return m.ctl("disable", serviceName)
}

func (m *systemdManager) Control(action string) error {
	if action == "reload" {
		return m.ctl("kill", "--signal=SIGHUP", "--kill-whom=main", serviceName)
	}

	return m.ctl(action, serviceName)
}

func (m *systemdManager) Status() Status {
	path, err := m.unitPath()
	if err != nil {
		return Status{}
	}
	if _, err := os.Stat(path); err != nil {
		return Status{}
	}

	status := Status{Installed: true}
	status.Running = runQuiet("systemctl", m.systemctlArgs("is-active", "--quiet", serviceName)...)
	status.Enabled = runQuiet("systemctl", m.systemctlArgs("is-enabled", "--quiet", serviceName)...)
	if status.Running {
		status.PID, _ = strconv.Atoi(commandOutput("systemctl", m.systemctlArgs("show", "-p", "MainPID", "--value", serviceName)...))
	}

	return status
}

// initScriptPath is the init script of OpenRC and SysVinit.
var initScriptPath = "/etc/init.d/" + serviceName

// prepareServiceHost creates the service account, its directories and their ownership.
// OpenRC and SysVinit scripts chown the pid and log directories to the {internal_name} user
// before the binary has ever run, so the account must exist when the script first starts.
func prepareServiceHost() error {
	dirs, err := ServiceDataDirs(true)
	if err != nil {
		return err
	}
	if len(dirs) == 0 {
		return errors.New(translate("cli.service.no_directories"))
	}
	home, err := serviceHomeDir(dirs)
	if err != nil {
		return err
	}
	home, _, err = paths.ResolveAppPath(home, true)
	if err != nil {
		return err
	}
	dirs[1] = home

	account, err := privilege.EnsureAccount(serviceName, home)
	if err != nil {
		return fmt.Errorf(translate("cli.service.account_failed"), err)
	}
	account.Home = home

	pidDir := filepath.Dir(util.SystemPIDFilePath())
	for _, dir := range append(dirs, pidDir) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := privilege.ChownTree(dir, account); err != nil {
			return err
		}
	}

	return nil
}

// openRCManager manages the service through OpenRC (Alpine, Gentoo, Devuan).
type openRCManager struct{}

func (m *openRCManager) Name() string   { return "OpenRC" }
func (m *openRCManager) IsSystem() bool { return true }

func (m *openRCManager) RefreshDefinition() error {
	_, err := writeServiceDefinition(initScriptPath, []byte(serviceTemplate(openRCScriptTemplate)), 0o755)
	return err
}

func (m *openRCManager) Install() error {
	if err := prepareServiceHost(); err != nil {
		return err
	}
	if err := os.WriteFile(initScriptPath, []byte(serviceTemplate(openRCScriptTemplate)), 0o755); err != nil {
		return err
	}
	if err := RunCommand("rc-update", "add", serviceName, "default"); err != nil {
		return err
	}

	return RunCommand("rc-service", serviceName, "start")
}

func (m *openRCManager) Uninstall() error {
	_ = RunCommand("rc-service", serviceName, "stop")
	_ = RunCommand("rc-update", "del", serviceName, "default")
	if err := os.Remove(initScriptPath); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *openRCManager) Disable() error {
	_ = RunCommand("rc-service", serviceName, "stop")

	return RunCommand("rc-update", "del", serviceName, "default")
}

func (m *openRCManager) Control(action string) error {
	if action == "reload" {
		return ReloadByPID(m)
	}

	return RunCommand("rc-service", serviceName, action)
}

func (m *openRCManager) Status() Status {
	if _, err := os.Stat(initScriptPath); err != nil {
		return Status{}
	}

	status := Status{Installed: true}
	status.Running = strings.Contains(commandOutput("rc-service", serviceName, "status"), "started")
	status.Enabled = strings.Contains(commandOutput("rc-update", "show", "default"), serviceName)
	if status.Running {
		status.PID = ReadPIDFile(util.SystemPIDFilePath())
	}

	return status
}

// sysVManager manages the service through a SysVinit script.
type sysVManager struct{}

func (m *sysVManager) Name() string   { return "SysVinit" }
func (m *sysVManager) IsSystem() bool { return true }

func (m *sysVManager) RefreshDefinition() error {
	_, err := writeServiceDefinition(initScriptPath, []byte(serviceTemplate(sysVScriptTemplate)), 0o755)
	return err
}

func (m *sysVManager) Install() error {
	if err := prepareServiceHost(); err != nil {
		return err
	}
	if err := os.WriteFile(initScriptPath, []byte(serviceTemplate(sysVScriptTemplate)), 0o755); err != nil {
		return err
	}
	if err := enableSysV(); err != nil {
		return err
	}

	return RunCommand(initScriptPath, "start")
}

func (m *sysVManager) Uninstall() error {
	_ = RunCommand(initScriptPath, "stop")
	disableSysV()
	if err := os.Remove(initScriptPath); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *sysVManager) Disable() error {
	_ = RunCommand(initScriptPath, "stop")
	disableSysV()

	return nil
}

func (m *sysVManager) Control(action string) error {
	if action == "reload" {
		return ReloadByPID(m)
	}

	return RunCommand(initScriptPath, action)
}

func (m *sysVManager) Status() Status {
	if _, err := os.Stat(initScriptPath); err != nil {
		return Status{}
	}

	status := Status{Installed: true}
	status.PID = ReadPIDFile(util.SystemPIDFilePath())
	status.Running = runQuiet(initScriptPath, "status")
	status.Enabled = sysVEnabled()
	if !status.Running {
		status.PID = 0
	}

	return status
}

// sysVEnabled reports whether the script is linked into a runlevel start directory.
func sysVEnabled() bool {
	matches, _ := filepath.Glob("/etc/rc[2-5].d/S*" + serviceName)

	return len(matches) > 0
}

// enableSysV enables the init script at boot with update-rc.d (Debian) or chkconfig (RHEL).
func enableSysV() error {
	if CommandExists("update-rc.d") {
		return RunCommand("update-rc.d", serviceName, "defaults")
	}
	if err := RunCommand("chkconfig", "--add", serviceName); err != nil {
		return err
	}

	return RunCommand("chkconfig", serviceName, "on")
}

// disableSysV removes the init script from boot.
func disableSysV() {
	if CommandExists("update-rc.d") {
		_ = exec.Command("update-rc.d", "-f", serviceName, "remove").Run()
		return
	}
	if CommandExists("chkconfig") {
		_ = exec.Command("chkconfig", serviceName, "off").Run()
		_ = exec.Command("chkconfig", "--del", serviceName).Run()
	}
}

// runitManager manages the service through runit.
type runitManager struct{}

// runitServiceDir and runitLinkDir are the service definition and its enabled link.
var (
	runitServiceDir = "/etc/sv/" + serviceName
	runitLinkDir    = "/var/service/" + serviceName
)

func (m *runitManager) Name() string   { return "runit" }
func (m *runitManager) IsSystem() bool { return true }

// IsRunitAvailable reports whether runit is the service supervisor of this host.
func IsRunitAvailable() bool {
	if _, err := os.Stat("/etc/runit"); err == nil {
		return true
	}
	if _, err := os.Stat("/var/service"); err == nil {
		return true
	}

	return CommandExists("sv")
}

func (m *runitManager) RefreshDefinition() error {
	if _, err := writeServiceDefinition(filepath.Join(runitServiceDir, "run"), []byte(serviceTemplate(runitRunTemplate)), 0o755); err != nil {
		return err
	}
	_, err := writeServiceDefinition(filepath.Join(runitServiceDir, "log", "run"), []byte(serviceTemplate(runitLogRunTemplate)), 0o755)
	return err
}

func (m *runitManager) Install() error {
	logDir := filepath.Join("/var/log", serviceOrg, serviceName)
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(runitServiceDir, "log"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runitServiceDir, "run"), []byte(serviceTemplate(runitRunTemplate)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(runitServiceDir, "log", "run"), []byte(serviceTemplate(runitLogRunTemplate)), 0o755); err != nil {
		return err
	}

	if err := os.Remove(runitLinkDir); err != nil && !os.IsNotExist(err) {
		return err
	}

	// runit supervises and starts the service as soon as the link exists
	return os.Symlink(runitServiceDir, runitLinkDir)
}

func (m *runitManager) Uninstall() error {
	if err := os.Remove(runitLinkDir); err != nil && !os.IsNotExist(err) {
		return err
	}
	if CommandExists("sv") {
		_ = RunCommand("sv", "stop", serviceName)
	}
	if err := os.RemoveAll(runitServiceDir); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *runitManager) Disable() error {
	if CommandExists("sv") {
		_ = RunCommand("sv", "stop", serviceName)
	}
	if err := os.Remove(runitLinkDir); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *runitManager) Control(action string) error {
	if action == "reload" {
		return RunCommand("sv", "hup", serviceName)
	}

	return RunCommand("sv", action, serviceName)
}

func (m *runitManager) Status() Status {
	if _, err := os.Stat(runitServiceDir); err != nil {
		return Status{}
	}

	status := Status{Installed: true}
	if _, err := os.Lstat(runitLinkDir); err == nil {
		status.Enabled = true
	}

	output := commandOutput("sv", "status", serviceName)
	status.Running = strings.HasPrefix(output, "run:")
	if status.Running {
		if open := strings.Index(output, "(pid "); open >= 0 {
			status.PID, _ = strconv.Atoi(strings.TrimRight(strings.Fields(output[open+len("(pid "):])[0], ")"))
		}
	}

	return status
}

// launchdManager manages the service through launchd, as a LaunchDaemon or a LaunchAgent.
type launchdManager struct {
	user bool
}

func (m *launchdManager) Name() string {
	if m.user {
		return "launchd agent"
	}

	return "launchd"
}

func (m *launchdManager) IsSystem() bool {
	return !m.user
}

// plistPath is the property list of this manager.
func (m *launchdManager) plistPath() (string, error) {
	if !m.user {
		return "/Library/LaunchDaemons/" + plistName + ".plist", nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, "Library", "LaunchAgents", plistName+".plist"), nil
}

// logDir is the directory of the stdout and stderr logs.
func (m *launchdManager) logDir() (string, error) {
	if !m.user {
		return filepath.Join("/var/log", serviceOrg, serviceName), nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	return filepath.Join(home, "Library", "Logs", serviceOrg, serviceName), nil
}

// domain is the launchctl domain used for print-disabled queries.
func (m *launchdManager) domain() string {
	if !m.user {
		return "system"
	}

	return "gui/" + strconv.Itoa(os.Getuid())
}

func (m *launchdManager) RefreshDefinition() error {
	path, err := m.plistPath()
	if err != nil {
		return err
	}
	logDir, err := m.logDir()
	if err != nil {
		return err
	}
	binary := serviceBinary
	if m.user {
		binary, err = os.Executable()
		if err != nil {
			return err
		}
	}
	content := strings.NewReplacer("{log_dir}", logDir).Replace(serviceTemplateFor(launchdPlistTemplate, binary))
	// launchd has no non-disruptive reload operation; unloading and loading a
	// KeepAlive job would stop and restart the running server.
	_, err = writeServiceDefinition(path, []byte(content), 0o644)
	return err
}

func (m *launchdManager) Install() error {
	path, err := m.plistPath()
	if err != nil {
		return err
	}
	logDir, err := m.logDir()
	if err != nil {
		return err
	}

	binary := serviceBinary
	if m.user {
		if binary, err = os.Executable(); err != nil {
			return err
		}
	}

	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	content := strings.NewReplacer("{log_dir}", logDir).Replace(serviceTemplateFor(launchdPlistTemplate, binary))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}

	// load -w also clears a disabled override, and RunAtLoad starts the service
	return RunCommand("launchctl", "load", "-w", path)
}

func (m *launchdManager) Uninstall() error {
	path, err := m.plistPath()
	if err != nil {
		return err
	}

	_ = RunCommand("launchctl", "unload", "-w", path)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *launchdManager) Disable() error {
	path, err := m.plistPath()
	if err != nil {
		return err
	}

	return RunCommand("launchctl", "unload", "-w", path)
}

// Control stops with unload and starts with load: the plist has KeepAlive, so
// "launchctl stop" alone would start the service again immediately.
func (m *launchdManager) Control(action string) error {
	path, err := m.plistPath()
	if err != nil {
		return err
	}

	switch action {
	case "start":
		return RunCommand("launchctl", "load", path)
	case "stop":
		return RunCommand("launchctl", "unload", path)
	case "restart":
		_ = RunCommand("launchctl", "unload", path)
		return RunCommand("launchctl", "load", path)
	default:
		return ReloadByPID(m)
	}
}

func (m *launchdManager) Status() Status {
	path, err := m.plistPath()
	if err != nil {
		return Status{}
	}
	if _, err := os.Stat(path); err != nil {
		return Status{}
	}

	status := Status{Installed: true, Enabled: true}
	disabled := commandOutput("launchctl", "print-disabled", m.domain())
	for _, marker := range []string{`"` + plistName + `" => disabled`, `"` + plistName + `" => true`} {
		if strings.Contains(disabled, marker) {
			status.Enabled = false
		}
	}

	listing := commandOutput("launchctl", "list", plistName)
	if listing != "" {
		for _, line := range strings.Split(listing, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, `"PID"`) {
				value := strings.Trim(strings.TrimSpace(strings.SplitN(line, "=", 2)[1]), "; ")
				status.PID, _ = strconv.Atoi(value)
				status.Running = status.PID > 0
			}
		}
	}

	return status
}

// rcdManager manages the service through the BSD rc.d system.
type rcdManager struct{}

// rcdScriptPath and rcdConfPath are the rc.d script and its rc.conf.d enable file.
var (
	rcdScriptPath = "/usr/local/etc/rc.d/" + serviceName
	rcdConfPath   = "/etc/rc.conf.d/" + serviceName
)

func (m *rcdManager) Name() string   { return "rc.d" }
func (m *rcdManager) IsSystem() bool { return true }

func (m *rcdManager) RefreshDefinition() error {
	_, err := writeServiceDefinition(rcdScriptPath, []byte(serviceTemplate(rcdScriptTemplate)), 0o755)
	return err
}

// setEnabled writes the rc.conf.d file that turns the service on or off at boot.
func (m *rcdManager) setEnabled(enabled bool) error {
	value := "NO"
	if enabled {
		value = "YES"
	}

	if err := os.MkdirAll(filepath.Dir(rcdConfPath), 0o755); err != nil {
		return err
	}

	return os.WriteFile(rcdConfPath, []byte(serviceName+"_enable=\""+value+"\"\n"), 0o644)
}

func (m *rcdManager) Install() error {
	if err := os.MkdirAll(filepath.Dir(rcdScriptPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(rcdScriptPath, []byte(serviceTemplate(rcdScriptTemplate)), 0o755); err != nil {
		return err
	}
	if err := m.setEnabled(true); err != nil {
		return err
	}

	// the rc.d script runs the binary in the foreground, so the start is detached
	start := exec.Command("service", serviceName, "start")
	if err := start.Start(); err != nil {
		return err
	}
	go func() { _ = start.Wait() }()

	return nil
}

func (m *rcdManager) Uninstall() error {
	_ = RunCommand("service", serviceName, "onestop")
	if err := os.Remove(rcdConfPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Remove(rcdScriptPath); err != nil && !os.IsNotExist(err) {
		return err
	}

	return nil
}

func (m *rcdManager) Disable() error {
	_ = RunCommand("service", serviceName, "onestop")

	return m.setEnabled(false)
}

func (m *rcdManager) Control(action string) error {
	if action == "reload" {
		return ReloadByPID(m)
	}
	if action == "start" || action == "restart" {
		command := exec.Command("service", serviceName, action)
		if err := command.Start(); err != nil {
			return err
		}
		go func() { _ = command.Wait() }()

		return nil
	}

	return RunCommand("service", serviceName, action)
}

func (m *rcdManager) Status() Status {
	if _, err := os.Stat(rcdScriptPath); err != nil {
		return Status{}
	}

	status := Status{Installed: true}
	if data, err := os.ReadFile(rcdConfPath); err == nil {
		status.Enabled = strings.Contains(string(data), `"YES"`)
	}

	output := commandOutput("service", serviceName, "onestatus")
	status.Running = strings.Contains(output, "is running")
	if status.Running {
		if open := strings.Index(output, "pid "); open >= 0 {
			status.PID, _ = strconv.Atoi(strings.TrimRight(strings.Fields(output[open+len("pid "):])[0], ")."))
		}
	}

	return status
}

// RunCommand runs a command with its output attached to the terminal.
func RunCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	return cmd.Run()
}

// CommandExists reports whether an executable is on PATH.
func CommandExists(name string) bool {
	_, err := exec.LookPath(name)

	return err == nil
}
