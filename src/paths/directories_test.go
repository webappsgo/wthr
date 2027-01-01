package paths

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/privilege"
)

func TestDefaultDirectories(t *testing.T) {
	env := func(string) string { return "" }
	tests := []struct {
		name   string
		goos   string
		system bool
		home   string
		want   AppDirectories
	}{
		{"linux user", "linux", false, "/home/u", AppDirectories{Config: "/home/u/.config/acme/weather", Data: "/home/u/.local/share/acme/weather", Cache: "/home/u/.cache/acme/weather", Log: "/home/u/.local/log/acme/weather"}},
		{"linux system", "linux", true, "/home/u", AppDirectories{Config: "/etc/acme/weather", Data: "/var/lib/acme/weather", Cache: "/var/cache/acme/weather", Log: "/var/log/acme/weather"}},
		{"darwin user", "darwin", false, "/Users/u", AppDirectories{Config: "/Users/u/Library/Application Support/acme/weather", Data: "/Users/u/Library/Application Support/acme/weather", Cache: "/Users/u/Library/Caches/acme/weather", Log: "/Users/u/Library/Logs/acme/weather"}},
		{"freebsd system", "freebsd", true, "/home/u", AppDirectories{Config: "/usr/local/etc/acme/weather", Data: "/var/db/acme/weather", Cache: "/var/cache/acme/weather", Log: "/var/log/acme/weather"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DefaultDirectories(tc.goos, tc.system, tc.home, env, "acme", "weather"); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("DefaultDirectories() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestDirectoryResolution(t *testing.T) {
	envMap := map[string]string{}
	env := func(key string) string { return envMap[key] }
	if got := ResolveDatabaseDir(env, false, "/data"); got != "/data/db" {
		t.Fatalf("default database dir = %q", got)
	}
	if got := ResolveDatabaseDir(env, true, "/data"); got != "/data/db/sqlite" {
		t.Fatalf("container database dir = %q", got)
	}
	envMap["DATABASE_DIR"] = "/custom/db"
	if got := ResolveDatabaseDir(env, true, "/data"); got != "/custom/db" {
		t.Fatalf("database override = %q", got)
	}

	writable := func(string) bool { return true }
	if got := ResolveBackupDir("linux", false, "/home/u", env, writable, "acme", "weather", "/data"); got != "/mnt/Backups/acme/weather" {
		t.Fatalf("writable system backup = %q", got)
	}
	writable = func(string) bool { return false }
	if got := ResolveBackupDir("linux", true, "/root", env, writable, "acme", "weather", "/data"); got != "/data/backup" {
		t.Fatalf("system fallback = %q", got)
	}
	if got := ResolveBackupDir("linux", false, "/home/u", env, writable, "acme", "weather", "/data"); got != "/home/u/.local/share/Backups/acme/weather" {
		t.Fatalf("user fallback = %q", got)
	}
	envMap["BACKUP_DIR"] = "/custom/backups"
	if got := ResolveBackupDir("linux", true, "/root", env, writable, "acme", "weather", "/data"); got != "/custom/backups" {
		t.Fatalf("backup override = %q", got)
	}
}

func TestIsDirWritableAndCreateDirectories(t *testing.T) {
	base := t.TempDir()
	if !IsDirWritable(filepath.Join(base, "missing", "target")) {
		t.Fatal("IsDirWritable returned false when the nearest existing ancestor is writable")
	}
	if !IsDirWritable(filepath.Join(base, "target")) {
		t.Fatal("IsDirWritable returned false for a writable parent")
	}
	existing := filepath.Join(base, "existing")
	if err := os.Mkdir(existing, 0o700); err != nil {
		t.Fatal(err)
	}
	if !IsDirWritable(existing) {
		t.Fatal("IsDirWritable returned false for an existing writable directory")
	}
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if IsDirWritable(file) {
		t.Fatal("IsDirWritable returned true for an existing regular file")
	}

	readOnly := filepath.Join(base, "read-only")
	if err := os.Mkdir(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(readOnly, 0o700) }()
	probe, probeErr := os.CreateTemp(readOnly, ".permission-check-")
	if probeErr == nil {
		probeName := probe.Name()
		if err := probe.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(probeName); err != nil {
			t.Fatal(err)
		}
		t.Skip("test process can write to a directory without write permission")
	}
	if IsDirWritable(readOnly) {
		t.Fatal("IsDirWritable returned true for an existing unwritable directory")
	}
	oldMode := systemModeAtStart
	t.Cleanup(func() { systemModeAtStart = oldMode })
	for _, system := range []bool{false, true} {
		systemModeAtStart = system
		root := filepath.Join(base, map[bool]string{false: "user", true: "system"}[system])
		paths := &AppDirectories{Config: filepath.Join(root, "config"), Data: filepath.Join(root, "data"), Log: filepath.Join(root, "log"), Cache: filepath.Join(root, "cache")}
		if err := CreateDirectories(paths); err != nil {
			t.Fatalf("CreateDirectories(system=%v): %v", system, err)
		}
		if err := CreateDirectories(paths); err != nil {
			t.Fatalf("second CreateDirectories(system=%v): %v", system, err)
		}
		wantMode := os.FileMode(0700)
		if system {
			wantMode = 0755
		}
		privateDirs := map[string]struct{}{
			filepath.Join(paths.Config, "ssl"):    {},
			GetCertsPath(paths):                   {},
			filepath.Join(paths.Config, "tor"):    {},
			filepath.Join(paths.Config, "i2p"):    {},
			filepath.Join(paths.Data, "security"): {},
			filepath.Join(paths.Data, "tor"):      {},
		}
		for _, dir := range []string{paths.Config, paths.Data, paths.Log, paths.Cache, filepath.Join(paths.Config, "ssl"), GetCertsPath(paths), GetConfigDatabasesPath(paths), filepath.Join(paths.Config, "tor"), filepath.Join(paths.Config, "i2p"), GetDatabaseDir(paths), filepath.Join(paths.Data, "security"), filepath.Join(paths.Data, "tor"), GetBackupPath(paths), GetWeatherCachePath(paths)} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%q): %v", dir, err)
			}
			wantDirMode := wantMode
			if _, ok := privateDirs[dir]; ok {
				wantDirMode = 0o700
			}
			if !info.IsDir() || info.Mode().Perm() != wantDirMode {
				t.Errorf("%q mode=%v dir=%v, want mode %v directory", dir, info.Mode().Perm(), info.IsDir(), wantDirMode)
			}
		}
	}
}

func TestCreateDirectoriesResolvesAppDirectoryLinks(t *testing.T) {
	oldMode := systemModeAtStart
	systemModeAtStart = false
	t.Cleanup(func() { systemModeAtStart = oldMode })
	base := t.TempDir()
	configTarget := filepath.Join(base, "config-target")
	securityTarget := filepath.Join(base, "security-target")
	backupTarget := filepath.Join(base, "backup-target")
	configLink := filepath.Join(base, "config")
	securityLink := filepath.Join(base, "data", "security")
	backupLink := filepath.Join(base, "backup")
	if err := os.MkdirAll(filepath.Dir(securityLink), 0o700); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{configLink: configTarget, securityLink: securityTarget, backupLink: backupTarget} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("create symbolic link: %v", err)
		}
	}

	appDirs := &AppDirectories{
		Config: configLink,
		Data:   filepath.Join(base, "data"),
		Cache:  filepath.Join(base, "cache"),
		Log:    filepath.Join(base, "log"),
		Backup: backupLink,
	}
	if err := CreateDirectories(appDirs); err != nil {
		t.Fatalf("CreateDirectories(): %v", err)
	}
	if appDirs.Config != configTarget || appDirs.Backup != backupTarget || appDirs.ResolvedBackupPath != backupTarget {
		t.Fatalf("resolved app dirs = config %q, backup %q, backup target %q", appDirs.Config, appDirs.Backup, appDirs.ResolvedBackupPath)
	}
	if !containsPath(appDirs.ResolvedPaths, securityTarget) {
		t.Fatalf("resolved paths %q do not include security target %q", appDirs.ResolvedPaths, securityTarget)
	}
	for _, link := range []string{configLink, securityLink, backupLink} {
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatalf("Lstat(%q): %v", link, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("app path link %q was replaced", link)
		}
	}
}

func TestCreateDirectoriesDoesNotDeleteWrongTypeOverride(t *testing.T) {
	base := t.TempDir()
	configFile := filepath.Join(base, "config-file")
	if err := os.WriteFile(configFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	configLink := filepath.Join(base, "config-link")
	if err := os.Symlink(configFile, configLink); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}
	appDirs := &AppDirectories{
		Config: configLink,
		Data:   filepath.Join(base, "data"),
		Cache:  filepath.Join(base, "cache"),
		Log:    filepath.Join(base, "log"),
	}
	if err := CreateDirectories(appDirs); err == nil {
		t.Fatal("CreateDirectories() succeeded for a symlink to a file")
	}
	if info, err := os.Lstat(configLink); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("wrong-type config link was changed: info=%v error=%v", info, err)
	}
	if content, err := os.ReadFile(configFile); err != nil || string(content) != "keep" {
		t.Fatalf("wrong-type config target changed: content=%q error=%v", content, err)
	}
}

func TestCreateDirectoriesResolvesSQLiteFileTarget(t *testing.T) {
	base := t.TempDir()
	config := filepath.Join(base, "config")
	data := filepath.Join(base, "data")
	databaseDir := filepath.Join(data, "db")
	if err := os.MkdirAll(databaseDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(base, "external-database")
	target := filepath.Join(targetDir, "server.db")
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("database"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(databaseDir, "server.db")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}
	appDirs := &AppDirectories{Config: config, Data: data, Cache: filepath.Join(base, "cache"), Log: filepath.Join(base, "log")}
	if err := CreateDirectories(appDirs); err != nil {
		t.Fatalf("CreateDirectories(): %v", err)
	}
	if appDirs.ResolvedDatabasePath != target || GetDatabasePath(appDirs) != target {
		t.Fatalf("SQLite path = %q, resolved field = %q, want %q", GetDatabasePath(appDirs), appDirs.ResolvedDatabasePath, target)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("SQLite link was changed: info=%v error=%v", info, err)
	}
}

func TestCreateDirectoriesKeepsUnavailableBackupNonfatal(t *testing.T) {
	base := t.TempDir()
	data := filepath.Join(base, "data")
	backupLoop := filepath.Join(data, "backup")
	customBackupLoop := filepath.Join(base, "custom-backup")
	for _, link := range []string{backupLoop, customBackupLoop} {
		if err := os.Symlink(link, link); err != nil {
			t.Skipf("create symbolic link loop: %v", err)
		}
	}

	appDirs := &AppDirectories{
		Config: filepath.Join(base, "config"),
		Data:   data,
		Cache:  filepath.Join(base, "cache"),
		Log:    filepath.Join(base, "log"),
		Backup: customBackupLoop,
	}
	if err := CreateDirectories(appDirs); err != nil {
		t.Fatalf("CreateDirectories() rejected unavailable optional backup path: %v", err)
	}
	if appDirs.Backup != "" {
		t.Fatalf("unavailable backup path = %q, want empty", appDirs.Backup)
	}
	if err := EnforceAppDirectoryPermissions(appDirs, nil); err != nil {
		t.Fatalf("EnforceAppDirectoryPermissions() rejected unavailable backup path: %v", err)
	}
}

func TestRemoveAppOwnedFileBlockerIsLimitedToRegularFilesInOwnedTrees(t *testing.T) {
	root := t.TempDir()
	ownedFile := filepath.Join(root, "nested", "blocked")
	if err := os.MkdirAll(filepath.Dir(ownedFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ownedFile, []byte("remove"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeAppOwnedFileBlocker(filepath.Join(ownedFile, "child"), []string{root}); err != nil {
		t.Fatalf("removeAppOwnedFileBlocker(owned): %v", err)
	}
	if _, err := os.Lstat(ownedFile); !os.IsNotExist(err) {
		t.Fatalf("owned file blocker remains: %v", err)
	}

	outside := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeAppOwnedFileBlocker(outside, []string{root}); err != nil {
		t.Fatalf("removeAppOwnedFileBlocker(outside): %v", err)
	}
	if content, err := os.ReadFile(outside); err != nil || string(content) != "keep" {
		t.Fatalf("outside file changed: content=%q error=%v", content, err)
	}
}

func TestEnforceAppDirectoryPermissionsRepairsTreesAndKeepsBackupNonrecursive(t *testing.T) {
	oldMode := systemModeAtStart
	systemModeAtStart = false
	t.Cleanup(func() { systemModeAtStart = oldMode })
	base := t.TempDir()
	config := filepath.Join(base, "config")
	data := filepath.Join(base, "data")
	cache := filepath.Join(base, "cache")
	logDir := filepath.Join(base, "log")
	backup := filepath.Join(base, "backup")
	private := filepath.Join(config, "ssl")
	privateFile := filepath.Join(private, "cert.pem")
	generalFile := filepath.Join(data, "nested", "file.txt")
	backupFile := filepath.Join(backup, "archive.tar")
	for _, dir := range []string{config, data, cache, logDir, private, filepath.Dir(generalFile), filepath.Join(data, "db"), backup} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o777); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{privateFile, generalFile, backupFile} {
		if err := os.WriteFile(file, []byte("x"), 0o666); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(file, 0o666); err != nil {
			t.Fatal(err)
		}
	}
	appDirs := &AppDirectories{Config: config, Data: data, Cache: cache, Log: logDir, Backup: backup, Database: filepath.Join(data, "db")}
	if err := EnforceAppDirectoryPermissions(appDirs, []string{private}); err != nil {
		t.Fatalf("EnforceAppDirectoryPermissions(): %v", err)
	}
	for path, want := range map[string]os.FileMode{
		config: 0o700, data: 0o700, cache: 0o700, logDir: 0o700,
		filepath.Join(data, "nested"): 0o700, private: 0o700,
		privateFile: 0o600, generalFile: 0o600, backup: 0o700,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%q): %v", path, err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %04o, want %04o", path, info.Mode().Perm(), want)
		}
	}
	if info, err := os.Stat(backupFile); err != nil || info.Mode().Perm() != 0o666 {
		t.Fatalf("backup file mode changed: info=%v error=%v", info, err)
	}
}

func containsPath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestAppDirectoryHelpersAndCleanup(t *testing.T) {
	paths := &AppDirectories{Config: "/app/config", Data: "/app/data", Cache: "/app/cache", Database: "/app/sqlite", Backup: "/app/backups"}
	if got, want := GetDatabasePath(paths), "/app/sqlite/server.db"; got != want {
		t.Errorf("GetDatabasePath() = %q, want %q", got, want)
	}
	if got, want := GetGeoIPPath(paths), "/app/config/databases/geoip.mmdb"; got != want {
		t.Errorf("GetGeoIPPath() = %q, want %q", got, want)
	}
	if got, want := GetAirportDataPath(paths), "/app/config/databases/airports.json"; got != want {
		t.Errorf("GetAirportDataPath() = %q, want %q", got, want)
	}
	if got, want := GetWeatherCachePath(paths), "/app/cache/wthr"; got != want {
		t.Errorf("GetWeatherCachePath() = %q, want %q", got, want)
	}
	tempRoot := filepath.Join(t.TempDir(), privilege.InternalOrg, privilege.InternalName)
	t.Setenv("PROJECT_TMP_DIR", tempRoot)
	if got := GetTempPath(); got != tempRoot {
		t.Errorf("GetTempPath() = %q, want %q", got, tempRoot)
	}

	base := t.TempDir()
	config := filepath.Join(base, "config")
	if err := os.Mkdir(config, 0700); err != nil {
		t.Fatal(err)
	}
	if err := CleanupTestDirectories(&AppDirectories{Config: config}); err != nil {
		t.Fatalf("CleanupTestDirectories(): %v", err)
	}
	if _, err := os.Stat(base); !os.IsNotExist(err) {
		t.Errorf("cleanup left test directory in place (stat err=%v)", err)
	}
}

func TestContainerPathHelpers(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"/usr/bin/wthr", "wthr"}, {`C:\Program Files\wthr.exe`, "wthr.exe"}, {"wthr", "wthr"}, {"/trailing/", ""}} {
		if got := baseName(tc.input); got != tc.want {
			t.Errorf("baseName(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
	if got := executableBaseName(); got == "" {
		t.Error("executableBaseName() returned empty string")
	}
	t.Setenv("container", "test")
	if !containerDetected() {
		t.Error("containerDetected() did not recognize container environment")
	}
	if got := parentProcessName(); got != strings.TrimSpace(got) {
		t.Errorf("parentProcessName() is not trimmed: %q", got)
	}
}
