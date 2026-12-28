package app

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/util"
)

type rootPhaseTestExit struct{ code int }

func (e rootPhaseTestExit) Error() string { return "root phase exit" }

func installRootPhaseTestOps(t *testing.T) *rootPhaseTestOps {
	t.Helper()
	previous := rootPhaseTestHooks{
		isRoot: rootPhaseIsRoot, ensure: rootPhaseEnsureAccount, mkdirAll: rootPhaseMakeDirAll,
		chown: rootPhaseChownTree, chownPath: rootPhaseChownPath, bind: rootPhaseBindPorts, drop: rootPhaseDropPrivileges, refresh: rootPhaseRefreshService,
		exit: rootPhaseExit, needsBind: rootPhaseNeedsPortBinding, listenHost: rootPhaseListenHost, configureAudit: rootPhaseConfigureAudit,
	}
	ops := &rootPhaseTestOps{account: &privilege.Account{Name: "wthr-test", UID: 1001, GID: 1001}}
	rootPhaseIsRoot = func() bool { return true }
	rootPhaseEnsureAccount = func(name, home string) (*privilege.Account, error) {
		ops.accountName, ops.accountHome = name, home
		return ops.account, ops.ensureErr
	}
	rootPhaseMakeDirAll = func(path string, mode os.FileMode) error {
		ops.pidDir, ops.pidMode = path, mode
		ops.events = append(ops.events, "mkdir")
		return ops.mkdirErr
	}
	rootPhaseRefreshService = func() error {
		ops.refreshed = true
		ops.events = append(ops.events, "refresh")
		return ops.refreshErr
	}
	rootPhaseChownTree = func(path string, account *privilege.Account) error {
		if len(ops.chowned) == 0 {
			ops.events = append(ops.events, "chown")
		}
		ops.chowned = append(ops.chowned, path)
		if account != ops.account {
			t.Errorf("ChownTree account = %p, want %p", account, ops.account)
		}
		if ops.chownErrAt == path {
			return ops.chownErr
		}
		return nil
	}
	rootPhaseChownPath = func(path string, account *privilege.Account) error {
		ops.backupChownPath = path
		ops.backupChownUID, ops.backupChownGID = account.UID, account.GID
		return nil
	}
	rootPhaseBindPorts = func(host string, ports []int) error {
		ops.boundHost = host
		ops.boundPorts = append([]int(nil), ports...)
		return ops.bindErr
	}
	rootPhaseDropPrivileges = func(account *privilege.Account) error {
		ops.dropped = account == ops.account
		return ops.dropErr
	}
	rootPhaseExit = func(code int) { panic(rootPhaseTestExit{code: code}) }
	rootPhaseNeedsPortBinding = func() bool { return ops.needsBind }
	rootPhaseListenHost = func(address ...string) string {
		ops.listenAddress = address
		return "127.0.0.1"
	}
	rootPhaseConfigureAudit = func(string, *privilege.Account, config.AuditStartupSettings) error {
		ops.events = append(ops.events, "audit")
		return nil
	}
	t.Cleanup(func() {
		rootPhaseIsRoot, rootPhaseEnsureAccount, rootPhaseMakeDirAll = previous.isRoot, previous.ensure, previous.mkdirAll
		rootPhaseChownTree, rootPhaseChownPath = previous.chown, previous.chownPath
		rootPhaseBindPorts, rootPhaseDropPrivileges = previous.bind, previous.drop
		rootPhaseExit, rootPhaseRefreshService = previous.exit, previous.refresh
		rootPhaseNeedsPortBinding, rootPhaseListenHost = previous.needsBind, previous.listenHost
		rootPhaseConfigureAudit = previous.configureAudit
	})
	return ops
}

type rootPhaseTestHooks struct {
	isRoot         func() bool
	ensure         func(string, string) (*privilege.Account, error)
	mkdirAll       func(string, os.FileMode) error
	chown          func(string, *privilege.Account) error
	chownPath      func(string, *privilege.Account) error
	bind           func(string, []int) error
	drop           func(*privilege.Account) error
	exit           func(int)
	needsBind      func() bool
	listenHost     func(...string) string
	refresh        func() error
	configureAudit func(string, *privilege.Account, config.AuditStartupSettings) error
}

type rootPhaseTestOps struct {
	account         *privilege.Account
	accountName     string
	accountHome     string
	pidDir          string
	pidMode         os.FileMode
	chowned         []string
	backupChownPath string
	backupChownUID  int
	backupChownGID  int
	boundHost       string
	boundPorts      []int
	listenAddress   []string
	dropped         bool
	needsBind       bool
	refreshed       bool
	events          []string
	ensureErr       error
	mkdirErr        error
	refreshErr      error
	chownErrAt      string
	chownErr        error
	bindErr         error
	dropErr         error
}

func TestRunRootPhaseBindsPortsAndDropsPrivileges(t *testing.T) {
	ops := installRootPhaseTestOps(t)
	ops.needsBind = true
	paths := &util.DirectoryPaths{Config: "/config", Data: "/resolved/data", Cache: "/cache", Log: "/log", Backup: "/backup", ResolvedBackupPath: "/backup-target", ResolvedPaths: []string{"/external/config"}}
	ports := util.StartupPorts{HTTP: 80, HTTPS: 443}

	runRootPhase(paths, ports, "[::1]:8080")

	if ops.accountName != privilege.InternalName || ops.accountHome != paths.Data {
		t.Fatalf("EnsureAccount(%q, %q), want service account HOME at resolved data directory %q", ops.accountName, ops.accountHome, paths.Data)
	}
	if ops.account.Home != paths.Data {
		t.Fatalf("service account HOME after creation = %q, want resolved data directory %q", ops.account.Home, paths.Data)
	}
	if ops.pidDir == "" || ops.pidMode != 0o755 {
		t.Fatalf("PID directory setup = %q mode %#o", ops.pidDir, ops.pidMode)
	}
	if !ops.refreshed {
		t.Fatal("installed service definition was not refreshed")
	}
	if len(ops.events) < 3 || !reflect.DeepEqual(ops.events[:3], []string{"mkdir", "refresh", "chown"}) {
		t.Fatalf("startup order before ownership = %#v, want mkdir, refresh, chown", ops.events)
	}
	wantDirectories := serviceDirectories(paths)
	if !reflect.DeepEqual(ops.chowned, wantDirectories) {
		t.Fatalf("owned directories = %#v, want %#v", ops.chowned, wantDirectories)
	}
	if ops.backupChownPath != paths.ResolvedBackupPath || ops.backupChownUID != ops.account.UID || ops.backupChownGID != ops.account.GID {
		t.Fatalf("backup ownership = (%q, %d, %d), want (%q, %d, %d)", ops.backupChownPath, ops.backupChownUID, ops.backupChownGID, paths.ResolvedBackupPath, ops.account.UID, ops.account.GID)
	}
	if ops.boundHost != "127.0.0.1" || !reflect.DeepEqual(ops.boundPorts, []int{80, 443}) {
		t.Fatalf("bound listener = %q %#v, want loopback ports 80 and 443", ops.boundHost, ops.boundPorts)
	}
	if !reflect.DeepEqual(ops.listenAddress, []string{"[::1]:8080"}) {
		t.Fatalf("listen host input = %#v", ops.listenAddress)
	}
	if !ops.dropped {
		t.Fatal("root phase did not drop privileges after binding")
	}
}

func TestConfigureAuditPermissionsUsesPrivateDefaultsAndOptionalGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix group ownership is not available on Windows")
	}
	current, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	uid, err := strconv.Atoi(current.Uid)
	if err != nil {
		t.Fatal(err)
	}
	gid, err := strconv.Atoi(current.Gid)
	if err != nil {
		t.Fatal(err)
	}
	account := &privilege.Account{UID: uid, GID: gid}
	tests := []struct {
		name     string
		group    string
		dirMode  os.FileMode
		fileMode os.FileMode
	}{
		{name: "private default", dirMode: 0o755, fileMode: 0o600},
	}
	groupIDs, err := current.GroupIds()
	if err == nil && len(groupIDs) > 0 {
		group, lookupErr := user.LookupGroupId(groupIDs[0])
		if lookupErr == nil {
			tests = append(tests, struct {
				name     string
				group    string
				dirMode  os.FileMode
				fileMode os.FileMode
			}{name: "group readable", group: group.Name, dirMode: 0o2750, fileMode: 0o640})
		}
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logDir := t.TempDir()
			if err := os.Chmod(logDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := configureAuditPermissions(logDir, account, config.AuditStartupSettings{Filename: "audit.log", Group: tt.group}); err != nil {
				t.Fatalf("configureAuditPermissions: %v", err)
			}
			dirInfo, err := os.Stat(logDir)
			if err != nil {
				t.Fatal(err)
			}
			if dirInfo.Mode().Perm() != tt.dirMode.Perm() || dirInfo.Mode()&os.ModeSetgid != tt.dirMode&os.ModeSetgid {
				t.Fatalf("log directory mode = %v, err=%v; want %v", dirInfo.Mode(), err, tt.dirMode)
			}
			fileInfo, err := os.Stat(filepath.Join(logDir, "audit.log"))
			if err != nil {
				t.Fatal(err)
			}
			if fileInfo.Mode().Perm() != tt.fileMode.Perm() {
				t.Fatalf("audit file mode = %v, err=%v; want %v", fileInfo.Mode(), err, tt.fileMode)
			}
		})
	}
}

func TestRunRootPhaseSkipsPortBindingForStatus(t *testing.T) {
	ops := installRootPhaseTestOps(t)
	ops.needsBind = false
	runRootPhase(&util.DirectoryPaths{Config: "/config", Data: "/data", Cache: "/cache", Log: "/log"}, util.StartupPorts{HTTP: 80}, "0.0.0.0:80")
	if ops.boundHost != "" || len(ops.boundPorts) != 0 {
		t.Fatalf("status startup bound ports: %q %#v", ops.boundHost, ops.boundPorts)
	}
	if !ops.dropped {
		t.Fatal("status startup did not drop privileges")
	}
}

func TestRunRootPhaseContinuesWhenServiceRefreshFails(t *testing.T) {
	ops := installRootPhaseTestOps(t)
	ops.refreshErr = errors.New("manager unavailable")
	runRootPhase(&util.DirectoryPaths{Config: "/config", Data: "/data", Cache: "/cache", Log: "/log"}, util.StartupPorts{HTTP: 80}, "127.0.0.1:80")
	if !ops.refreshed || !ops.dropped {
		t.Fatalf("service refresh failure stopped startup: refreshed=%t dropped=%t", ops.refreshed, ops.dropped)
	}
}

func TestRunRootPhaseExitsOnPrivilegedStartupFailures(t *testing.T) {
	tests := []struct {
		name      string
		configure func(*rootPhaseTestOps)
		wantExit  int
	}{
		{name: "account creation", configure: func(ops *rootPhaseTestOps) { ops.ensureErr = errors.New("account failure") }, wantExit: 1},
		{name: "PID directory", configure: func(ops *rootPhaseTestOps) { ops.mkdirErr = errors.New("directory failure") }, wantExit: 2},
		{name: "ownership", configure: func(ops *rootPhaseTestOps) { ops.chownErrAt = "/data"; ops.chownErr = errors.New("ownership failure") }, wantExit: 2},
		{name: "listener bind", configure: func(ops *rootPhaseTestOps) { ops.needsBind = true; ops.bindErr = errors.New("bind failure") }, wantExit: 3},
		{name: "privilege drop", configure: func(ops *rootPhaseTestOps) { ops.dropErr = errors.New("drop failure") }, wantExit: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ops := installRootPhaseTestOps(t)
			tt.configure(ops)
			defer func() {
				recovered := recover()
				exit, ok := recovered.(rootPhaseTestExit)
				if !ok || exit.code != tt.wantExit {
					t.Fatalf("runRootPhase exit = %#v, want code %d", recovered, tt.wantExit)
				}
			}()
			runRootPhase(&util.DirectoryPaths{Config: "/config", Data: "/data", Cache: "/cache", Log: "/log"}, util.StartupPorts{HTTP: 80}, "127.0.0.1:80")
			t.Fatalf("runRootPhase returned; want exit %d", tt.wantExit)
		})
	}
}
