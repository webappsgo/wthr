package app

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/svcmgr"
	"github.com/webappsgo/wthr/src/updater"
	"github.com/webappsgo/wthr/src/util"
)

// serviceDirectories lists every directory the service account owns after the drop:
// config, data (which holds the database and the backups), cache, log and the
// per-service PID directory (AI.md PART 8 step 8b).
func serviceDirectories(dirPaths *util.DirectoryPaths) []string {
	return []string{
		dirPaths.Config,
		dirPaths.Data,
		dirPaths.Cache,
		dirPaths.Log,
		util.GetDatabaseDir(dirPaths),
		util.GetBackupPath(dirPaths),
		filepath.Dir(util.SystemPIDFilePath()),
	}
}

// startupListenHost returns the host the server binds, resolved the same way the HTTP
// server resolves it later so a pre-bound privileged socket and the late bind agree.
func startupListenHost(configAddress ...string) string {
	listen := os.Getenv("LISTEN")
	if listen != "" {
		if host, _, err := net.SplitHostPort(listen); err == nil {
			return host
		}
		return listen
	}
	if len(configAddress) > 0 && strings.TrimSpace(configAddress[0]) != "" {
		return strings.Trim(strings.TrimSpace(configAddress[0]), "[]")
	}
	return getDefaultListenAddress()
}

func daemonizeRequested(configValue bool) bool {
	return configValue
}

// needsPortBinding is false for --status: it only reads the database and must work while
// the server it reports on holds the ports.
func needsPortBinding() bool {
	return os.Getenv("CLI_STATUS_FLAG") != "1"
}

var rootPhaseIsRoot = privilege.IsRoot
var rootPhaseEnsureAccount = privilege.EnsureAccount
var rootPhaseMakeDirAll = os.MkdirAll
var rootPhaseChownTree = privilege.ChownTree
var rootPhaseBindPorts = privilege.BindPrivilegedPorts
var rootPhaseDropPrivileges = privilege.DropPrivileges
var rootPhaseExit = os.Exit
var rootPhaseRefreshService = svcmgr.RefreshInstalledDefinition
var rootPhaseNeedsPortBinding = needsPortBinding
var rootPhaseListenHost = startupListenHost

// runRootPhase performs AI.md PART 8 steps 8a-8i when the server starts as root: it
// creates the service account, makes the service directories and everything in them
// owned by that account, binds every privileged port while still root and then drops
// to the account and proves the drop. It does nothing for a regular user, on Windows
// (the service runs as a Virtual Service Account) or when the port needs no root.
var runRootPhase = runRootPhaseImpl

func runRootPhaseImpl(dirPaths *util.DirectoryPaths, ports util.StartupPorts, configAddress string) {
	if runtime.GOOS == "windows" || !rootPhaseIsRoot() {
		return
	}
	if err := updater.Startup(dirPaths.Data, Version, BuildEpoch, true); err != nil {
		if errors.Is(err, updater.ErrStagedUpdateRejected) {
			log.Printf("WARNING: %v", err)
		} else {
			log.Printf("Update startup recovery failed: %v", err)
			fmt.Fprintf(os.Stderr, "Update startup recovery failed: %v\n", err)
			rootPhaseExit(1)
		}
	}

	account, err := rootPhaseEnsureAccount(privilege.InternalName, dirPaths.Config)
	if err != nil {
		// General startup failure (AI.md PART 8: exit code 1).
		log.Printf("Failed to create the service account: %v", err)
		fmt.Fprintf(os.Stderr, "Failed to create the service account: %v\n", err)
		rootPhaseExit(1)
	}

	pidDir := filepath.Dir(util.SystemPIDFilePath())
	if err := rootPhaseMakeDirAll(pidDir, 0o755); err != nil {
		// Config-directed path unusable (AI.md PART 8: exit code 2).
		log.Printf("Failed to create the PID directory %s: %v", pidDir, err)
		rootPhaseExit(2)
	}
	if err := rootPhaseRefreshService(); err != nil {
		log.Printf("WARNING: failed to refresh installed service definition: %v", err)
	}

	for _, dir := range serviceDirectories(dirPaths) {
		if err := rootPhaseChownTree(dir, account); err != nil {
			log.Printf("Failed to give the service account ownership of %s: %v", dir, err)
			rootPhaseExit(2)
		}
	}

	// Every listen port is offered to the binder: it keeps only those below 1024, and the
	// server wraps the socket in TLS later when that port serves HTTPS
	listenPorts := []int{ports.HTTP}
	if ports.HTTPS > 0 {
		listenPorts = append(listenPorts, ports.HTTPS)
	}
	if rootPhaseNeedsPortBinding() {
		if err := rootPhaseBindPorts(rootPhaseListenHost(configAddress), listenPorts); err != nil {
			// Listener bind failure (AI.md PART 8: exit code 3).
			log.Printf("Failed to bind a privileged port: %v", err)
			fmt.Fprintf(os.Stderr, "Failed to bind a privileged port: %v\n", err)
			rootPhaseExit(3)
		}
	}

	if err := rootPhaseDropPrivileges(account); err != nil {
		// A server that could not drop root must not keep running as root.
		log.Printf("Failed to drop privileges to %s: %v", account.Name, err)
		fmt.Fprintf(os.Stderr, "Failed to drop privileges to %s: %v\n", account.Name, err)
		rootPhaseExit(1)
	}
}
