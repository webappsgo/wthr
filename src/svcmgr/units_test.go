package svcmgr

import (
	"strings"
	"testing"
)

func TestServiceTemplatesHaveNoUnresolvedPlaceholders(t *testing.T) {
	templates := map[string]string{
		"systemd": systemdUnitTemplate,
		"openrc":  openRCScriptTemplate,
		"sysv":    sysVScriptTemplate,
		"freebsd": rcdScriptTemplate,
		"runit":   runitRunTemplate,
		"runit-l": runitLogRunTemplate,
	}
	for name, text := range templates {
		out := serviceTemplate(text)
		for _, marker := range []string{
			"{internal_name}", "{internal_org}", "{project_name}", "{app_name}", "{binary}", "{docs}",
			"{data_dir}", "{home_environment}", "{home_shell}", "{data_environment}", "{data_shell}",
			"{data_dir_install_arg}", "{data_dir_read_write}",
		} {
			if strings.Contains(out, marker) {
				t.Errorf("%s: placeholder %s left unresolved", name, marker)
			}
		}
	}
}

// AI.md requirements: the service starts as root and the binary drops privileges
// itself, so no template may switch user.
func TestServiceTemplatesDoNotSwitchUser(t *testing.T) {
	for name, text := range map[string]string{
		"systemd": systemdUnitTemplate,
		"openrc":  openRCScriptTemplate,
		"sysv":    sysVScriptTemplate,
		"runit":   runitRunTemplate,
	} {
		code := withoutCommentLines(text)
		for _, forbidden := range []string{"command_user", "--chuid", "chpst -u", "\nUser=", "\nGroup="} {
			if strings.Contains(code, forbidden) {
				t.Errorf("%s template contains %q", name, forbidden)
			}
		}
	}
}

// withoutCommentLines drops shell and unit comment lines so a comment that explains
// why an option is absent is not mistaken for the option itself.
func withoutCommentLines(text string) string {
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func TestSystemdUnitHardening(t *testing.T) {
	out := serviceTemplate(systemdUnitTemplate)
	for _, want := range []string{
		"ProtectSystem=true", "ProtectHome=yes", "PrivateTmp=yes",
		"ReadWritePaths=-/etc/webappsgo/wthr", "ReadWritePaths=-/var/lib/webappsgo/wthr",
		"ReadWritePaths=-/var/cache/webappsgo/wthr", "ReadWritePaths=-/var/log/webappsgo/wthr",
		"ReadWritePaths=-/var/run/webappsgo/wthr", "ReadWritePaths=-/mnt/Backups/webappsgo/wthr",
		"ReadWritePaths=-/usr/local/bin",
		"ExecStartPre=+/usr/bin/install -d -m 0755 /etc/webappsgo/wthr",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("systemd unit missing %q", want)
		}
	}
	if strings.Contains(out, "ProtectSystem=strict") || strings.Contains(out, "ProtectSystem=full") {
		t.Error("systemd unit must keep /etc writable for startup account creation")
	}
}

func TestSystemServiceTemplatesUseResolvedDataDirectory(t *testing.T) {
	dataDir := "/srv/weather data/owner's files"
	systemd := serviceTemplateForData(systemdUnitTemplate, serviceBinary, dataDir)
	if !strings.Contains(systemd, `Environment="HOME=/srv/weather data/owner's files" "DATA_DIR=/srv/weather data/owner's files"`) {
		t.Errorf("systemd unit HOME does not use the resolved data directory:\n%s", systemd)
	}
	if !strings.Contains(systemd, `ReadWritePaths="-/srv/weather data/owner's files"`) {
		t.Errorf("systemd unit does not allow writes to the resolved data directory:\n%s", systemd)
	}
	if !strings.Contains(systemd, `ExecStartPre=+/usr/bin/install -d -m 0755 "/srv/weather data/owner's files"`) {
		t.Errorf("systemd unit does not create the resolved data directory:\n%s", systemd)
	}

	openRC := serviceTemplateForData(openRCScriptTemplate, serviceBinary, dataDir)
	if !strings.Contains(openRC, `export HOME='/srv/weather data/owner'\''s files'`) {
		t.Errorf("OpenRC script HOME does not safely quote the resolved data directory:\n%s", openRC)
	}
	if !strings.Contains(openRC, `export DATA_DIR='/srv/weather data/owner'\''s files'`) {
		t.Errorf("OpenRC script does not retain the resolved data directory:\n%s", openRC)
	}
}

func TestServiceHomeDirUsesResolvedDataDirectory(t *testing.T) {
	home, err := serviceHomeDir([]string{"/etc/webappsgo/wthr", "/srv/wthr-data", "/var/cache/webappsgo/wthr"})
	if err != nil {
		t.Fatalf("serviceHomeDir(): %v", err)
	}
	if home != "/srv/wthr-data" {
		t.Fatalf("serviceHomeDir() = %q, want resolved data directory", home)
	}
	if _, err := serviceHomeDir([]string{"/etc/webappsgo/wthr"}); err == nil {
		t.Fatal("serviceHomeDir() succeeded without a data directory")
	}
}

// /var/run is cleared at boot and checkpath creates only the last path component, so the
// organization directory is created before the per-service one.
func TestOpenRCScriptCreatesRunParentFirst(t *testing.T) {
	out := serviceTemplate(openRCScriptTemplate)
	parent := strings.Index(out, "checkpath -d -m 0755 /var/run/webappsgo\n")
	child := strings.Index(out, "-o wthr:wthr /var/run/webappsgo/wthr")
	if parent < 0 || child < 0 || parent > child {
		t.Errorf("start_pre must create /var/run/webappsgo before /var/run/webappsgo/wthr:\n%s", out)
	}
}

func TestSupervisorPIDFilesAreDistinctFromServerPIDFile(t *testing.T) {
	serverPID := "/var/run/webappsgo/wthr/wthr.pid"
	supervisorPID := "/var/run/webappsgo-wthr.pid"
	for name, template := range map[string]string{
		"openrc":  openRCScriptTemplate,
		"sysv":    sysVScriptTemplate,
		"freebsd": rcdScriptTemplate,
	} {
		out := serviceTemplate(template)
		if !strings.Contains(out, supervisorPID) {
			t.Errorf("%s supervisor PID file missing %q:\n%s", name, supervisorPID, out)
		}
		if strings.Contains(out, "pidfile=\""+serverPID+"\"") || strings.Contains(out, "PIDFILE="+serverPID) {
			t.Errorf("%s supervisor PID file overlaps server PID file %q", name, serverPID)
		}
	}
	freebsd := serviceTemplate(rcdScriptTemplate)
	if !strings.Contains(freebsd, "command=\"/usr/sbin/daemon\"") || !strings.Contains(freebsd, "command_args=\"-P ${pidfile} -r -f /usr/local/bin/wthr\"") {
		t.Errorf("FreeBSD service must supervise the foreground server with daemon(8):\n%s", freebsd)
	}
}
