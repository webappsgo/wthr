package app

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/util"
)

type rootPhaseTestExit struct{ code int }

func (e rootPhaseTestExit) Error() string { return "root phase exit" }

func installRootPhaseTestOps(t *testing.T) *rootPhaseTestOps {
	t.Helper()
	previous := rootPhaseTestHooks{
		isRoot: rootPhaseIsRoot, ensure: rootPhaseEnsureAccount, mkdirAll: rootPhaseMakeDirAll,
		chown: rootPhaseChownTree, bind: rootPhaseBindPorts, drop: rootPhaseDropPrivileges, refresh: rootPhaseRefreshService,
		exit: rootPhaseExit, needsBind: rootPhaseNeedsPortBinding, listenHost: rootPhaseListenHost,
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
	t.Cleanup(func() {
		rootPhaseIsRoot, rootPhaseEnsureAccount, rootPhaseMakeDirAll = previous.isRoot, previous.ensure, previous.mkdirAll
		rootPhaseChownTree, rootPhaseBindPorts, rootPhaseDropPrivileges = previous.chown, previous.bind, previous.drop
		rootPhaseExit, rootPhaseRefreshService = previous.exit, previous.refresh
		rootPhaseNeedsPortBinding, rootPhaseListenHost = previous.needsBind, previous.listenHost
	})
	return ops
}

type rootPhaseTestHooks struct {
	isRoot     func() bool
	ensure     func(string, string) (*privilege.Account, error)
	mkdirAll   func(string, os.FileMode) error
	chown      func(string, *privilege.Account) error
	bind       func(string, []int) error
	drop       func(*privilege.Account) error
	exit       func(int)
	needsBind  func() bool
	listenHost func(...string) string
	refresh    func() error
}

type rootPhaseTestOps struct {
	account       *privilege.Account
	accountName   string
	accountHome   string
	pidDir        string
	pidMode       os.FileMode
	chowned       []string
	boundHost     string
	boundPorts    []int
	listenAddress []string
	dropped       bool
	needsBind     bool
	refreshed     bool
	events        []string
	ensureErr     error
	mkdirErr      error
	refreshErr    error
	chownErrAt    string
	chownErr      error
	bindErr       error
	dropErr       error
}

func TestRunRootPhaseBindsPortsAndDropsPrivileges(t *testing.T) {
	ops := installRootPhaseTestOps(t)
	ops.needsBind = true
	paths := &util.DirectoryPaths{Config: "/config", Data: "/data", Cache: "/cache", Log: "/log"}
	ports := util.StartupPorts{HTTP: 80, HTTPS: 443}

	runRootPhase(paths, ports, "[::1]:8080")

	if ops.accountName != privilege.InternalName || ops.accountHome != paths.Config {
		t.Fatalf("EnsureAccount(%q, %q), want service account at %q", ops.accountName, ops.accountHome, paths.Config)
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
