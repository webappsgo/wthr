package app

import (
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/svcmgr"
	"github.com/webappsgo/wthr/src/updater"
	"github.com/webappsgo/wthr/src/util"
)

// serviceDirectories lists the trees recursively owned by the service account.
// The remote-capable backup directory is handled separately and never recursively.
func serviceDirectories(dirPaths *util.DirectoryPaths) []string {
	dirs := []string{
		dirPaths.Config,
		dirPaths.Data,
		dirPaths.Cache,
		dirPaths.Log,
		util.GetDatabaseDir(dirPaths),
		filepath.Dir(util.SystemPIDFilePath()),
	}
	dirs = append(dirs, dirPaths.ResolvedPaths...)
	return uniqueServiceDirectories(dirs)
}

func uniqueServiceDirectories(dirs []string) []string {
	seen := make(map[string]struct{}, len(dirs))
	unique := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if _, ok := seen[dir]; ok {
			continue
		}
		seen[dir] = struct{}{}
		unique = append(unique, dir)
	}
	return unique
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
var rootPhaseChownPath = privilege.ChownPath
var rootPhaseBindPorts = privilege.BindPrivilegedPorts
var rootPhaseDropPrivileges = privilege.DropPrivileges
var rootPhaseExit = os.Exit
var rootPhaseRefreshService = svcmgr.RefreshInstalledDefinition
var rootPhaseNeedsPortBinding = needsPortBinding
var rootPhaseListenHost = startupListenHost
var rootPhaseConfigureAudit = configureAuditPermissions

// runRootPhase performs AI.md requirements steps 8a-8i when the server starts as root: it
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

	account, err := rootPhaseEnsureAccount(privilege.InternalName, dirPaths.Data)
	if err != nil {
		// General startup failure (AI.md requirements: exit code 1).
		log.Printf("Failed to create the service account: %v", err)
		fmt.Fprintf(os.Stderr, "Failed to create the service account: %v\n", err)
		rootPhaseExit(1)
	}
	account.Home = dirPaths.Data

	pidDir := filepath.Dir(util.SystemPIDFilePath())
	if err := rootPhaseMakeDirAll(pidDir, 0o755); err != nil {
		// Config-directed path unusable (AI.md requirements: exit code 2).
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
	backupDir := dirPaths.ResolvedBackupPath
	if backupDir == "" {
		backupDir = util.GetBackupPath(dirPaths)
	}
	if err := rootPhaseChownPath(backupDir, account); err != nil {
		log.Printf("WARNING: failed to set backup directory ownership on %s: %v", backupDir, err)
	}
	if err := rootPhaseConfigureAudit(dirPaths.Log, account, config.LoadAuditStartupSettings(dirPaths.Config)); err != nil {
		log.Printf("Failed to set audit log permissions: %v", err)
		rootPhaseExit(2)
	}

	// Every listen port is offered to the binder: it keeps only those below 1024, and the
	// server wraps the socket in TLS later when that port serves HTTPS
	listenPorts := []int{ports.HTTP}
	if ports.HTTPS > 0 {
		listenPorts = append(listenPorts, ports.HTTPS)
	}
	if rootPhaseNeedsPortBinding() {
		if err := rootPhaseBindPorts(rootPhaseListenHost(configAddress), listenPorts); err != nil {
			// Listener bind failure (AI.md requirements: exit code 3).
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

func configureAuditPermissions(logDir string, account *privilege.Account, settings config.AuditStartupSettings) error {
	groupID := account.GID
	directoryMode := os.FileMode(0o755)
	fileMode := os.FileMode(0o600)
	if settings.Group != "" {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{0,31}$`).MatchString(settings.Group) {
			settings.Group = ""
		} else if group, err := user.LookupGroup(settings.Group); err == nil {
			if parsedID, parseErr := strconv.Atoi(group.Gid); parseErr == nil {
				groupID = parsedID
				directoryMode = 0o2750
				fileMode = 0o640
			}
		}
	}
	if err := os.Chown(logDir, account.UID, groupID); err != nil {
		return fmt.Errorf("set log directory owner and group: %w", err)
	}
	if err := os.Chmod(logDir, directoryMode); err != nil {
		return fmt.Errorf("set log directory mode: %w", err)
	}
	filename := settings.Filename
	if !regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`).MatchString(filename) {
		filename = "audit.log"
	}
	auditPath := filepath.Join(logDir, filename)
	file, err := os.OpenFile(auditPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		return fmt.Errorf("create audit log: %w", err)
	}
	closeErr := file.Close()
	if closeErr != nil {
		return fmt.Errorf("close audit log: %w", closeErr)
	}
	if err := os.Chown(auditPath, account.UID, groupID); err != nil {
		return fmt.Errorf("set audit log owner and group: %w", err)
	}
	if err := os.Chmod(auditPath, fileMode); err != nil {
		return fmt.Errorf("set audit log mode: %w", err)
	}
	return nil
}
