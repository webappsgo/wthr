package paths

import (
	"os"
	"path/filepath"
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
			if got := DefaultDirectories(tc.goos, tc.system, tc.home, env, "acme", "weather"); got != tc.want {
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
	if IsDirWritable(filepath.Join(base, "missing", "target")) {
		t.Fatal("IsDirWritable returned true when parent does not exist")
	}
	if !IsDirWritable(filepath.Join(base, "target")) {
		t.Fatal("IsDirWritable returned false for writable parent")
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
		for _, dir := range []string{paths.Config, paths.Data, paths.Log, paths.Cache, GetCertsPath(paths), GetConfigDatabasesPath(paths), GetDatabaseDir(paths), GetBackupPath(paths), GetWeatherCachePath(paths)} {
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("Stat(%q): %v", dir, err)
			}
			if !info.IsDir() || info.Mode().Perm() != wantMode {
				t.Errorf("%q mode=%v dir=%v, want mode %v directory", dir, info.Mode().Perm(), info.IsDir(), wantMode)
			}
		}
	}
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
