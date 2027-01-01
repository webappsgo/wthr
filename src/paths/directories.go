package paths

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/privilege"
)

// AppDirectories holds all application directory paths
type AppDirectories struct {
	// Configuration directory
	Config string
	// Data directory (database, user files)
	Data string
	// Log directory
	Log string
	// Cache directory
	Cache string
	// Backup directory (AI.md requirements GetBackupDir); {data_dir}/backup when empty
	Backup string
	// SQLite database directory; {data_dir}/db when empty
	Database string
	// ResolvedPaths contains app-owned directory targets that were symlinks.
	// Root startup uses these targets to repair ownership without following links
	// found inside an app tree.
	ResolvedPaths []string
	// ResolvedBackupPath is the target of a symlinked backup directory. It is
	// repaired non-recursively because backup targets may be remote mounts.
	ResolvedBackupPath string
	// ResolvedDatabasePath is the real SQLite file path when it is symlinked.
	ResolvedDatabasePath string
	// ResolvedPathMap records source paths and targets resolved during startup.
	ResolvedPathMap map[string]string
}

// DefaultDirectories returns the platform directories of AI.md requirements for one organization
// and project name. systemMode selects the privileged table (root, Administrator or a
// service) over the user table; home and env are the user's home directory and an
// environment lookup. Backup and Database are left empty: they depend on the host.
func DefaultDirectories(goos string, systemMode bool, home string, env func(string) string, org, name string) AppDirectories {
	project := filepath.Join(org, name)

	switch goos {
	case "darwin":
		if systemMode {
			support := filepath.Join("/Library/Application Support", project)
			return AppDirectories{
				Config: support,
				Data:   filepath.Join(support, "data"),
				Cache:  filepath.Join("/Library/Caches", project),
				Log:    filepath.Join("/Library/Logs", project),
			}
		}
		support := filepath.Join(home, "Library", "Application Support", project)
		return AppDirectories{
			Config: support,
			Data:   support,
			Cache:  filepath.Join(home, "Library", "Caches", project),
			Log:    filepath.Join(home, "Library", "Logs", project),
		}
	case "windows":
		if systemMode {
			base := filepath.Join(windowsEnvDir(env, "ProgramData", `C:\ProgramData`), project)
			return AppDirectories{
				Config: base,
				Data:   filepath.Join(base, "data"),
				Cache:  filepath.Join(base, "cache"),
				Log:    filepath.Join(base, "logs"),
			}
		}
		roaming := windowsEnvDir(env, "AppData", filepath.Join(home, "AppData", "Roaming"))
		local := filepath.Join(windowsEnvDir(env, "LocalAppData", filepath.Join(home, "AppData", "Local")), project)
		return AppDirectories{
			Config: filepath.Join(roaming, project),
			Data:   local,
			Cache:  filepath.Join(local, "cache"),
			Log:    filepath.Join(local, "logs"),
		}
	case "freebsd", "openbsd", "netbsd":
		if systemMode {
			return AppDirectories{
				Config: filepath.Join("/usr/local/etc", project),
				Data:   filepath.Join("/var/db", project),
				Cache:  filepath.Join("/var/cache", project),
				Log:    filepath.Join("/var/log", project),
			}
		}
	default:
		if systemMode {
			return AppDirectories{
				Config: filepath.Join("/etc", project),
				Data:   filepath.Join("/var/lib", project),
				Cache:  filepath.Join("/var/cache", project),
				Log:    filepath.Join("/var/log", project),
			}
		}
	}

	// Linux and BSD user mode
	return AppDirectories{
		Config: filepath.Join(home, ".config", project),
		Data:   filepath.Join(home, ".local", "share", project),
		Cache:  filepath.Join(home, ".cache", project),
		Log:    filepath.Join(home, ".local", "log", project),
	}
}

// windowsEnvDir returns a Windows directory environment variable, or the fallback when unset.
func windowsEnvDir(env func(string) string, key, fallback string) string {
	if value := env(key); value != "" {
		return value
	}

	return fallback
}

// SystemBackupDir is the system-level backup directory of this platform (AI.md requirements).
func SystemBackupDir(goos string, env func(string) string, org, name string) string {
	switch goos {
	case "darwin":
		return filepath.Join("/Library/Backups", org, name)
	case "windows":
		return filepath.Join(windowsEnvDir(env, "ProgramData", `C:\ProgramData`), "Backups", org, name)
	case "freebsd", "openbsd", "netbsd":
		return filepath.Join("/var/backups", org, name)
	default:
		return filepath.Join("/mnt/Backups", org, name)
	}
}

// userBackupDir is the user-level backup directory. It is for user mode only: after a
// privilege drop $HOME belongs to the service account (AI.md requirements GetBackupDir).
func userBackupDir(goos, home string, env func(string) string, org, name string) string {
	switch goos {
	case "darwin":
		return filepath.Join(home, "Library", "Backups", org, name)
	case "windows":
		return filepath.Join(windowsEnvDir(env, "LocalAppData", filepath.Join(home, "AppData", "Local")), "Backups", org, name)
	default:
		return filepath.Join(home, ".local", "share", "Backups", org, name)
	}
}

// IsDirWritable reports whether a directory accepts a temporary file or its
// existing parent accepts one so the directory can be created later.
func IsDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	probeDir := filepath.Clean(dir)
	for {
		info, err := os.Stat(probeDir)
		if err == nil {
			if !info.IsDir() {
				return false
			}
			break
		}
		if !os.IsNotExist(err) {
			return false
		}
		if linkInfo, linkErr := os.Lstat(probeDir); linkErr == nil && linkInfo.Mode()&os.ModeSymlink != 0 {
			return false
		}
		parent := filepath.Dir(probeDir)
		if parent == probeDir {
			return false
		}
		probeDir = parent
	}

	probe, err := os.CreateTemp(probeDir, ".write_test_")
	if err != nil {
		return false
	}
	name := probe.Name()
	closeErr := probe.Close()
	removeErr := os.Remove(name)
	if closeErr != nil {
		log.Printf("WARNING: close directory writability probe %s: %v", name, closeErr)
	}
	if removeErr != nil {
		log.Printf("WARNING: remove directory writability probe %s: %v", name, removeErr)
	}

	return closeErr == nil && removeErr == nil
}

// RemoveAppOwnedFileBlocker removes only regular files that occupy a directory
// path inside one of this application's default data trees.
func RemoveAppOwnedFileBlocker(path string) error {
	return removeAppOwnedFileBlocker(path, defaultAppDirectoryRoots())
}

func removeAppOwnedFileBlocker(path string, appRoots []string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve app directory path %q: %w", path, err)
	}
	for _, root := range appRoots {
		absRoot, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		relative, err := filepath.Rel(absRoot, absPath)
		if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			continue
		}
		current := absRoot
		components := []string{}
		if relative != "." {
			components = strings.Split(relative, string(os.PathSeparator))
		}
		for _, component := range append([]string{"."}, components...) {
			if component != "." {
				current = filepath.Join(current, component)
			}
			info, statErr := os.Lstat(current)
			if statErr != nil {
				if os.IsNotExist(statErr) {
					return nil
				}
				return fmt.Errorf("inspect app directory path %s: %w", current, statErr)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return nil
			}
			if info.Mode().IsRegular() {
				if err := os.Remove(current); err != nil {
					return fmt.Errorf("remove regular file where app directory belongs %s: %w", current, err)
				}
				log.Printf("WARNING: removed regular file where app directory belongs: %s", current)
				return nil
			}
			if !info.IsDir() {
				return fmt.Errorf("app directory path %s expects a directory, found %s", current, pathType(info.Mode()))
			}
		}
		return nil
	}
	return nil
}

func defaultAppDirectoryRoots() []string {
	home, _ := os.UserHomeDir()
	defaults := DefaultDirectories(runtime.GOOS, systemModeAtStart, home, os.Getenv, privilege.InternalOrg, privilege.InternalName)
	return []string{
		defaults.Config,
		defaults.Data,
		defaults.Cache,
		defaults.Log,
		SystemBackupDir(runtime.GOOS, os.Getenv, privilege.InternalOrg, privilege.InternalName),
		userBackupDir(runtime.GOOS, home, os.Getenv, privilege.InternalOrg, privilege.InternalName),
		filepath.Join("/config", privilege.InternalName),
		filepath.Join("/data", privilege.InternalName),
	}
}

// ResolveBackupDir picks the backup directory (AI.md requirements GetBackupDir): BACKUP_DIR, then
// the system backup directory when writable, then {data_dir}/backup in system mode (never a
// $HOME path) or the user backup directory in user mode.
func ResolveBackupDir(goos string, systemMode bool, home string, env func(string) string, writable func(string) bool, org, name, dataDir string) string {
	if value := env("BACKUP_DIR"); value != "" {
		return value
	}

	system := SystemBackupDir(goos, env, org, name)
	if writable(system) {
		return system
	}

	if systemMode {
		return filepath.Join(dataDir, "backup")
	}

	return userBackupDir(goos, home, env, org, name)
}

// ResolveDatabaseDir picks the SQLite directory: DATABASE_DIR, then /data/db/sqlite in a
// container, then {data_dir}/db.
func ResolveDatabaseDir(env func(string) string, inContainer bool, dataDir string) string {
	if value := env("DATABASE_DIR"); value != "" {
		return value
	}
	if inContainer {
		return "/data/db/sqlite"
	}

	return filepath.Join(dataDir, "db")
}

// GetAppDirectories returns the application directories for this host: the platform table
// of AI.md requirements for the mode decided at process start, then the CONFIG_DIR, DATA_DIR,
// CACHE_DIR, LOG_DIR, DATABASE_DIR and BACKUP_DIR overrides (the --config, --data, --cache,
// --log and --backup flags set the same variables).
func GetAppDirectories() (*AppDirectories, error) {
	home, err := os.UserHomeDir()
	if err != nil && !systemModeAtStart {
		return nil, fmt.Errorf("failed to get home directory: %w", err)
	}

	paths := DefaultDirectories(runtime.GOOS, systemModeAtStart, home, os.Getenv, privilege.InternalOrg, privilege.InternalName)

	for target, key := range map[*string]string{
		&paths.Config: "CONFIG_DIR",
		&paths.Data:   "DATA_DIR",
		&paths.Cache:  "CACHE_DIR",
		&paths.Log:    "LOG_DIR",
	} {
		if value := os.Getenv(key); value != "" {
			*target = value
		}
	}

	paths.Database = ResolveDatabaseDir(os.Getenv, containerDetected(), paths.Data)
	paths.Backup = ResolveBackupDir(runtime.GOOS, systemModeAtStart, home, os.Getenv, IsDirWritable,
		privilege.InternalOrg, privilege.InternalName, paths.Data)

	return &paths, nil
}

// CreateDirectories creates all required directories with appropriate permissions
// AI.md requirements: Permissions - root: 0755, user: 0700
func CreateDirectories(paths *AppDirectories) error {
	if paths == nil {
		return fmt.Errorf("application directories are nil")
	}

	if paths.Database == "" {
		paths.Database = GetDatabaseDir(paths)
	}
	if paths.Backup == "" {
		paths.Backup = GetBackupPath(paths)
	}
	pathFields := []*string{&paths.Config, &paths.Data, &paths.Log, &paths.Cache, &paths.Database}
	paths.ResolvedPaths = nil
	paths.ResolvedBackupPath = ""
	paths.ResolvedDatabasePath = ""
	paths.ResolvedPathMap = make(map[string]string)
	for _, pathField := range pathFields {
		original := *pathField
		if err := RemoveAppOwnedFileBlocker(original); err != nil {
			return err
		}
		_, statErr := os.Lstat(original)
		resolved, followedLink, err := ResolveAppPath(*pathField, true)
		if err != nil {
			return err
		}
		if os.IsNotExist(statErr) {
			log.Printf("INFO: created app directory %s", resolved)
		}
		if followedLink {
			log.Printf("INFO: resolved app path %s -> %s", original, resolved)
			paths.ResolvedPaths = append(paths.ResolvedPaths, resolved)
			paths.ResolvedPathMap[filepath.Clean(original)] = resolved
		}
		*pathField = resolved
	}

	dirs := []string{
		paths.Config,
		paths.Data,
		paths.Log,
		paths.Cache,
		// Config subdirectories
		filepath.Join(paths.Config, "ssl"),
		GetCertsPath(paths),
		GetConfigDatabasesPath(paths),
		filepath.Join(paths.Config, "tor"),
		filepath.Join(paths.Config, "i2p"),
		// Data subdirectories
		GetDatabaseDir(paths),
		filepath.Join(paths.Data, "security"),
		filepath.Join(paths.Data, "security", "geoip"),
		filepath.Join(paths.Data, "security", "blocklists"),
		filepath.Join(paths.Data, "security", "cve"),
		filepath.Join(paths.Data, "security", "trivy"),
		filepath.Join(paths.Data, "update"),
		filepath.Join(paths.Data, "tor"),
		filepath.Join(paths.Data, "tor", "site"),
		// Cache subdirectories
		filepath.Join(paths.Cache, "tmp"),
		GetWeatherCachePath(paths),
	}

	// Determine permissions based on privilege level
	// Root: 0755 (world-readable), User: 0700 (private)
	perm := os.FileMode(0700)
	if isRoot() {
		perm = 0755
	}

	for _, dir := range dirs {
		if err := RemoveAppOwnedFileBlocker(dir); err != nil {
			return err
		}
		_, statErr := os.Lstat(dir)
		dirPerm := perm
		if isPrivateDirectoryPath(paths.Config, paths.Data, dir) {
			dirPerm = 0o700
		}
		resolved, followedLink, err := ResolveAppPathWithMode(dir, true, dirPerm)
		if err != nil {
			return err
		}
		if os.IsNotExist(statErr) {
			log.Printf("INFO: created app directory %s", resolved)
		}
		if followedLink {
			log.Printf("INFO: resolved app path %s -> %s", dir, resolved)
			paths.ResolvedPathMap[filepath.Clean(dir)] = resolved
			if filepath.Clean(dir) == filepath.Clean(paths.Backup) {
				paths.ResolvedBackupPath = resolved
				paths.Backup = resolved
			} else {
				paths.ResolvedPaths = append(paths.ResolvedPaths, resolved)
			}
		}
		// Enforce permissions even if directory already existed.
		if runtime.GOOS != "windows" {
			if err := setDirectoryMode(resolved, dirPerm); err != nil {
				return fmt.Errorf("failed to set permissions on %s: %w", resolved, err)
			}
		}
	}
	databaseFile := GetDatabasePath(paths)
	resolvedDatabaseFile, followedDatabaseLink, err := ResolveAppPath(databaseFile, false)
	if err != nil {
		return err
	}
	if followedDatabaseLink {
		log.Printf("INFO: resolved app path %s -> %s", databaseFile, resolvedDatabaseFile)
		paths.ResolvedDatabasePath = resolvedDatabaseFile
		paths.ResolvedPathMap[filepath.Clean(databaseFile)] = resolvedDatabaseFile
		if _, err := os.Lstat(resolvedDatabaseFile); os.IsNotExist(err) {
			databaseTargetDir := filepath.Dir(resolvedDatabaseFile)
			if err := os.MkdirAll(databaseTargetDir, perm); err != nil {
				return fmt.Errorf("create SQLite target directory %s: %w", databaseTargetDir, err)
			}
			if err := setDirectoryMode(databaseTargetDir, perm); err != nil {
				return fmt.Errorf("set SQLite target directory permissions %s: %w", databaseTargetDir, err)
			}
			paths.ResolvedPaths = append(paths.ResolvedPaths, databaseTargetDir)
		} else if err != nil {
			return fmt.Errorf("inspect SQLite target %s: %w", resolvedDatabaseFile, err)
		} else {
			paths.ResolvedPaths = append(paths.ResolvedPaths, resolvedDatabaseFile)
		}
	}

	backupDir := paths.Backup
	if err := RemoveAppOwnedFileBlocker(backupDir); err != nil {
		log.Printf("WARNING: cannot prepare backup directory %s: %v", backupDir, err)
		backupDir = filepath.Join(paths.Data, "backup")
	}
	_, backupStatErr := os.Lstat(backupDir)
	resolvedBackup, followedBackupLink, backupErr := ResolveAppPath(backupDir, true)
	if backupErr != nil {
		log.Printf("WARNING: cannot create backup directory %s: %v", backupDir, backupErr)
		backupDir = filepath.Join(paths.Data, "backup")
		backupStatErr = nil
		if _, err := os.Lstat(backupDir); err != nil {
			backupStatErr = err
		}
		resolvedBackup, followedBackupLink, backupErr = ResolveAppPath(backupDir, true)
	}
	if backupErr == nil {
		paths.Backup = resolvedBackup
		if os.IsNotExist(backupStatErr) {
			log.Printf("INFO: created app directory %s", resolvedBackup)
		}
		if followedBackupLink {
			paths.ResolvedBackupPath = resolvedBackup
			paths.ResolvedPathMap[filepath.Clean(backupDir)] = resolvedBackup
			log.Printf("INFO: resolved app path %s -> %s", backupDir, resolvedBackup)
		}
		if runtime.GOOS != "windows" {
			if err := setDirectoryMode(resolvedBackup, perm); err != nil {
				log.Printf("WARNING: cannot set backup directory permissions on %s: %v", resolvedBackup, err)
			}
		}
	} else {
		log.Printf("WARNING: backup directory fallback %s is unavailable: %v", backupDir, backupErr)
		paths.Backup = ""
	}
	paths.ResolvedPaths = uniquePaths(paths.ResolvedPaths)

	return nil
}

// EnforceAppDirectoryPermissions repairs directory and file modes recursively.
// Backup targets are handled at the directory itself and are never traversed.
func EnforceAppDirectoryPermissions(appDirs *AppDirectories, privateRoots []string) error {
	if appDirs == nil {
		return fmt.Errorf("application directories are nil")
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	dirMode := os.FileMode(0o700)
	fileMode := os.FileMode(0o600)
	if systemModeAtStart {
		dirMode = 0o755
		fileMode = 0o644
	}
	roots := []string{appDirs.Config, appDirs.Data, appDirs.Cache, appDirs.Log, appDirs.Database}
	roots = append(roots, appDirs.ResolvedPaths...)
	for _, root := range uniquePaths(roots) {
		if root == "" {
			continue
		}
		if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&os.ModeSymlink != 0 {
				return nil
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			mode := fileMode
			if info.IsDir() {
				mode = dirMode
			}
			if pathIsWithinAny(path, privateRoots) {
				mode = privateFileModeFor(info.IsDir())
			}
			return setPathMode(path, info.Mode(), mode)
		}); err != nil {
			return fmt.Errorf("repair app path permissions under %s: %w", root, err)
		}
	}
	backup := appDirs.Backup
	if backup != "" {
		info, err := os.Stat(backup)
		if err != nil {
			return fmt.Errorf("check backup directory %s: %w", backup, err)
		}
		if !info.IsDir() {
			return fmt.Errorf("backup path %s expects a directory, found %s", backup, pathType(info.Mode()))
		}
		if err := setPathMode(backup, info.Mode(), dirMode); err != nil {
			return fmt.Errorf("repair backup directory permissions %s: %w", backup, err)
		}
	}
	return nil
}

func privateFileModeFor(directory bool) os.FileMode {
	if directory {
		return 0o700
	}
	return 0o600
}

func pathIsWithinAny(path string, roots []string) bool {
	for _, root := range roots {
		relative, err := filepath.Rel(root, path)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func setDirectoryMode(path string, mode os.FileMode) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return setPathMode(path, info.Mode(), mode)
}

func setPathMode(path string, oldMode, newMode os.FileMode) error {
	special := oldMode & (os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	if oldMode.Perm() == newMode.Perm() && special == 0 {
		return nil
	}
	if err := os.Chmod(path, newMode); err != nil {
		return err
	}
	log.Printf("INFO: repaired app path mode %s: %04o -> %04o", path, oldMode.Perm(), newMode.Perm())
	return nil
}

func isPrivateDirectoryPath(configDir, dataDir, path string) bool {
	for _, root := range []string{
		filepath.Join(configDir, "server.d"),
		filepath.Join(configDir, "ssl"),
		filepath.Join(configDir, "tor"),
		filepath.Join(configDir, "i2p"),
		filepath.Join(configDir, "assets"),
		filepath.Join(dataDir, "security"),
		filepath.Join(dataDir, "tor"),
		filepath.Join(dataDir, "assets"),
	} {
		relative, err := filepath.Rel(root, path)
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
			return true
		}
	}
	return false
}

func uniquePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	unique := make([]string, 0, len(paths))
	for _, path := range paths {
		if _, ok := seen[path]; ok {
			continue
		}
		seen[path] = struct{}{}
		unique = append(unique, path)
	}
	return unique
}

// isRoot reports whether the directory mode decided at process start is the system mode.
func isRoot() bool {
	return systemModeAtStart
}

// GetDatabasePath returns the full path to the SQLite database file
func GetDatabasePath(paths *AppDirectories) string {
	if paths.ResolvedDatabasePath != "" {
		return paths.ResolvedDatabasePath
	}
	return filepath.Join(GetDatabaseDir(paths), "server.db")
}

// GetDatabaseDir returns the directory containing database files
func GetDatabaseDir(paths *AppDirectories) string {
	if paths.Database != "" {
		return paths.Database
	}

	return filepath.Join(paths.Data, "db")
}

// GetBackupPath returns the full path to the backup directory
func GetBackupPath(paths *AppDirectories) string {
	if paths.Backup != "" {
		return paths.Backup
	}

	return filepath.Join(paths.Data, "backup")
}

// GetCertsPath returns the full path to the SSL directory, {config_dir}/ssl (AI.md requirements)
func GetCertsPath(paths *AppDirectories) string {
	return filepath.Join(paths.Config, "ssl")
}

// GetConfigDatabasesPath returns the full path to config databases (GeoIP, JSON, etc.)
func GetConfigDatabasesPath(paths *AppDirectories) string {
	return filepath.Join(paths.Config, "databases")
}

// GetGeoIPPath returns the full path to the GeoIP database
func GetGeoIPPath(paths *AppDirectories) string {
	return filepath.Join(paths.Config, "databases", "geoip.mmdb")
}

// GetAirportDataPath returns the full path to the airport database JSON
func GetAirportDataPath(paths *AppDirectories) string {
	return filepath.Join(paths.Config, "databases", "airports.json")
}

// GetWeatherCachePath returns the full path to weather cache directory
func GetWeatherCachePath(paths *AppDirectories) string {
	return filepath.Join(paths.Cache, "wthr")
}

// GetTempPath returns the full path to temporary files directory
// Use this only for truly temporary files (should be cleaned up immediately)
// For persistent cache, use Cache directory instead
func GetTempPath() string {
	path, err := ProjectTempPath()
	if err != nil {
		return ""
	}
	return path
}

// GetTestAppDirectories returns directory paths for testing (uses temp directory)
// This should be used by all tests to avoid polluting system directories
func GetTestAppDirectories() (*AppDirectories, error) {
	tempBase, err := CreateTempRunDir()
	if err != nil {
		return nil, err
	}

	paths := &AppDirectories{
		Config: filepath.Join(tempBase, "config"),
		Data:   filepath.Join(tempBase, "data"),
		Log:    filepath.Join(tempBase, "logs"),
		Cache:  filepath.Join(tempBase, "cache"),
	}

	return paths, nil
}

// CleanupTestDirectories removes test directories
func CleanupTestDirectories(paths *AppDirectories) error {
	// Remove the parent temp directory
	tempBase := filepath.Dir(paths.Config)
	return os.RemoveAll(tempBase)
}
