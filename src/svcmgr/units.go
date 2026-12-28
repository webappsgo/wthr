//go:build !windows

package svcmgr

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/util"
)

// KnownSystemManagers returns each supported system manager implementation for status display
// and platform-independent identity checks.
func KnownSystemManagers() []Manager {
	return []Manager{
		&systemdManager{}, &openRCManager{}, &sysVManager{}, &runitManager{},
		&launchdManager{}, &rcdManager{}, NewWindowsManager(),
	}
}

// KnownUserManagers returns the supported user-scoped service managers.
func KnownUserManagers() []Manager {
	return []Manager{&systemdManager{user: true}, &launchdManager{user: true}}
}

// SystemdUnitPath returns the path used for a system or user systemd unit.
func SystemdUnitPath(user bool) (string, error) {
	return (&systemdManager{user: user}).unitPath()
}

// LaunchdPlistPath returns the path used for a system daemon or user agent plist.
func LaunchdPlistPath(user bool) (string, error) {
	return (&launchdManager{user: user}).plistPath()
}

// linuxInit names the Linux service managers AI.md requirements requires.
type linuxInit string

const (
	initSystemd linuxInit = "systemd"
	initOpenRC  linuxInit = "openrc"
	initRunit   linuxInit = "runit"
	initSysV    linuxInit = "sysv"
)

// detectLinuxInit picks the service manager of this host. systemd wins when it
// is the running init, then OpenRC, runit and finally SysVinit, which is only
// chosen when /etc/init.d exists with a working update-rc.d or chkconfig.
func detectLinuxInit() (linuxInit, error) {
	if _, err := os.Stat("/run/systemd/system"); err == nil && CommandExists("systemctl") {
		return initSystemd, nil
	}
	if _, err := os.Stat("/sbin/openrc-run"); err == nil {
		if _, err := os.Stat("/run/openrc"); err == nil {
			return initOpenRC, nil
		}
	}
	if IsRunitAvailable() {
		return initRunit, nil
	}
	if CommandExists("systemctl") {
		return initSystemd, nil
	}
	if info, err := os.Stat("/etc/init.d"); err == nil && info.IsDir() &&
		(CommandExists("update-rc.d") || CommandExists("chkconfig")) {
		return initSysV, nil
	}

	return "", fmt.Errorf("no supported service manager found (systemd, OpenRC, runit or SysVinit)")
}

// serviceTemplate fills the {placeholders} of a service file template with the system
// binary path of AI.md requirements.
func serviceTemplate(text string) string {
	dataDir := ""
	if strings.Contains(text, "{data_dir") || strings.Contains(text, "{home_") {
		dataDir = serviceDataDirectory()
	}
	return serviceTemplateForData(text, serviceBinary, dataDir)
}

// serviceTemplateFor fills the {placeholders} of a service file template for a binary at
// the given path, which a user-level service takes from the running executable.
func serviceTemplateFor(text, binary string) string {
	return serviceTemplateForData(text, binary, "")
}

func serviceTemplateForData(text, binary, dataDir string) string {
	return strings.NewReplacer(
		"{internal_name}", serviceName,
		"{internal_org}", serviceOrg,
		"{project_name}", serviceName,
		"{app_name}", serviceApp,
		"{docs}", serviceDocs,
		"{plist_name}", plistName,
		"{binary}", binary,
		"{data_dir}", dataDir,
		"{home_environment}", strconv.Quote("HOME="+dataDir),
		"{home_shell}", shellQuote(dataDir),
		"{data_environment}", strconv.Quote("DATA_DIR="+dataDir),
		"{data_shell}", shellQuote(dataDir),
		"{data_dir_install_arg}", systemdPathArgument(dataDir),
		"{data_dir_read_write}", systemdPathArgument("-"+dataDir),
	).Replace(text)
}

func serviceDataDirectory() string {
	var dataDir string
	if override := os.Getenv("DATA_DIR"); override != "" {
		dataDir = override
	} else if dirs, err := ServiceDataDirs(true); err == nil && len(dirs) > 1 && dirs[1] != "" {
		dataDir = dirs[1]
	} else {
		home, _ := os.UserHomeDir()
		dataDir = util.DefaultDirectories(runtime.GOOS, true, home, os.Getenv, serviceOrg, serviceName).Data
	}
	if resolved, _, err := paths.ResolveAppPath(dataDir, true); err == nil {
		return resolved
	}
	return dataDir
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func systemdPathArgument(value string) string {
	if strings.ContainsAny(value, " \t\n\"\\") {
		return strconv.Quote(value)
	}
	return value
}

func serviceHomeDir(dirs []string) (string, error) {
	if len(dirs) < 2 || dirs[1] == "" {
		return "", fmt.Errorf("service data directory is unavailable")
	}
	return dirs[1], nil
}

const systemdUnitTemplate = `[Unit]
Description={project_name} service
Documentation={docs}
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart={binary}
Restart=on-failure
RestartSec=5
StandardOutput=journal
StandardError=journal
Environment={home_environment} {data_environment}

# true keeps /etc writable for service-account creation while protecting /usr and /boot
ProtectSystem=true
ProtectHome=yes
PrivateTmp=yes
# The + prefix runs the command with full privileges outside the sandbox, creating directories before the sandbox applies
ExecStartPre=+/usr/bin/install -d -m 0755 /etc/{internal_org}/{internal_name} /var/lib/{internal_org}/{internal_name} /var/cache/{internal_org}/{internal_name} /var/log/{internal_org}/{internal_name} /var/run/{internal_org}/{internal_name}
ExecStartPre=+/usr/bin/install -d -m 0755 {data_dir_install_arg}
# A leading - makes a path optional, so a path that does not exist yet never fails the namespace setup
ReadWritePaths=-/etc/{internal_org}/{internal_name}
ReadWritePaths={data_dir_read_write}
ReadWritePaths=-/var/cache/{internal_org}/{internal_name}
ReadWritePaths=-/var/log/{internal_org}/{internal_name}
ReadWritePaths=-/var/run/{internal_org}/{internal_name}
ReadWritePaths=-/mnt/Backups/{internal_org}/{internal_name}
ReadWritePaths=-/usr/local/bin

[Install]
WantedBy=multi-user.target
`

const openRCScriptTemplate = `#!/sbin/openrc-run
name="{internal_name}"
description="{app_name}"
command="{binary}"
command_args=""
export HOME={home_shell}
export DATA_DIR={data_shell}
# OpenRC's supervisor PID file differs from the server PID file.
pidfile="/var/run/{internal_org}-{internal_name}.pid"
command_background=true
output_log="/var/log/{internal_org}/{internal_name}/server.log"
error_log="/var/log/{internal_org}/{internal_name}/error.log"

depend() {
    need net
    after firewall
    use dns logger
}

start_pre() {
    checkpath -d -m 0755 /var/run/{internal_org}
    checkpath -d -m 0755 -o {internal_name}:{internal_name} /var/run/{internal_org}/{internal_name}
    checkpath -d -m 0755 -o {internal_name}:{internal_name} /var/log/{internal_org}/{internal_name}
}
`

const sysVScriptTemplate = `#!/bin/sh
### BEGIN INIT INFO
# Provides:          {internal_name}
# Required-Start:    $network $remote_fs $syslog
# Required-Stop:     $network $remote_fs $syslog
# Default-Start:     2 3 4 5
# Default-Stop:      0 1 6
# Short-Description: {app_name}
# Description:       {app_name} daemon
### END INIT INFO

NAME={internal_name}
DAEMON={binary}
DAEMON_USER={internal_name}
# The supervisor PID file differs from the server PID file.
PIDFILE=/var/run/{internal_org}-{internal_name}.pid
LOGFILE=/var/log/{internal_org}/{internal_name}/server.log

case "$1" in
    start)
        echo "Starting $NAME..."
        mkdir -p $(dirname $PIDFILE) $(dirname $LOGFILE)
        chown -R $DAEMON_USER:$DAEMON_USER $(dirname $PIDFILE) $(dirname $LOGFILE)
        # No --chuid: the binary drops privileges itself after binding its ports (PART 8)
        start-stop-daemon --start --quiet --background --make-pidfile \
            --pidfile $PIDFILE --exec $DAEMON \
            --no-close >> $LOGFILE 2>&1
        ;;
    stop)
        echo "Stopping $NAME..."
        start-stop-daemon --stop --quiet --pidfile $PIDFILE --retry 30
        rm -f $PIDFILE
        ;;
    restart)
        $0 stop
        sleep 1
        $0 start
        ;;
    status)
        if [ -f $PIDFILE ] && kill -0 $(cat $PIDFILE) 2>/dev/null; then
            echo "$NAME is running (pid $(cat $PIDFILE))"
            exit 0
        else
            echo "$NAME is stopped"
            exit 3
        fi
        ;;
    *)
        echo "Usage: $0 {start|stop|restart|status}"
        exit 1
        ;;
esac
exit 0
`

const runitRunTemplate = `#!/bin/sh
exec {binary} 2>&1
`

const runitLogRunTemplate = `#!/bin/sh
exec svlogd -tt /var/log/{internal_org}/{internal_name}
`

const systemdUserUnitTemplate = `[Unit]
Description={project_name} service
Documentation={docs}
After=network-online.target

[Service]
Type=simple
ExecStart={binary}
Restart=on-failure
RestartSec=5

[Install]
WantedBy=default.target
`

const rcdScriptTemplate = `#!/bin/sh

# PROVIDE: {internal_name}
# REQUIRE: NETWORKING
# KEYWORD: shutdown

. /etc/rc.subr

name="{internal_name}"
rcvar="{internal_name}_enable"
# daemon(8)'s supervisor PID file differs from the server PID file.
pidfile="/var/run/{internal_org}-{internal_name}.pid"
command="/usr/sbin/daemon"
command_args="-P ${pidfile} -r -f {binary}"
start_precmd="{internal_name}_prestart"

{internal_name}_prestart()
{
    install -d -m 0755 /var/run/{internal_org}/{internal_name} /var/log/{internal_org}/{internal_name}
}

load_rc_config $name
run_rc_command "$1"
`

const launchdPlistTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>{plist_name}</string>
    <key>ProgramArguments</key>
    <array>
        <string>{binary}</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>{log_dir}/stdout.log</string>
    <key>StandardErrorPath</key>
    <string>{log_dir}/stderr.log</string>
</dict>
</plist>
`
