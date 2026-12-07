package util

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
)

// DirectoryPaths preserves the pre-paths package API.
type DirectoryPaths = paths.AppDirectories

func DefaultDirectories(goos string, systemMode bool, home string, env func(string) string, org, name string) DirectoryPaths {
	return paths.DefaultDirectories(goos, systemMode, home, env, org, name)
}

func SystemBackupDir(goos string, env func(string) string, org, name string) string {
	return paths.SystemBackupDir(goos, env, org, name)
}

func IsDirWritable(dir string) bool { return paths.IsDirWritable(dir) }

func ResolveBackupDir(goos string, systemMode bool, home string, env func(string) string, writable func(string) bool, org, name, dataDir string) string {
	return paths.ResolveBackupDir(goos, systemMode, home, env, writable, org, name, dataDir)
}

func ResolveDatabaseDir(env func(string) string, inContainer bool, dataDir string) string {
	return paths.ResolveDatabaseDir(env, inContainer, dataDir)
}

func GetDirectoryPaths() (*DirectoryPaths, error) {
	home, err := os.UserHomeDir()
	if err != nil && !IsSystemMode() {
		return nil, err
	}
	dirs := paths.DefaultDirectories(runtime.GOOS, IsSystemMode(), home, os.Getenv, privilege.InternalOrg, privilege.InternalName)
	for target, key := range map[*string]string{&dirs.Config: "CONFIG_DIR", &dirs.Data: "DATA_DIR", &dirs.Cache: "CACHE_DIR", &dirs.Log: "LOG_DIR"} {
		if value := os.Getenv(key); value != "" {
			*target = value
		}
	}
	dirs.Database = paths.ResolveDatabaseDir(os.Getenv, IsContainer(), dirs.Data)
	dirs.Backup = paths.ResolveBackupDir(runtime.GOOS, IsSystemMode(), home, os.Getenv, paths.IsDirWritable, privilege.InternalOrg, privilege.InternalName, dirs.Data)
	return &dirs, nil
}

func CreateDirectories(d *DirectoryPaths) error       { return paths.CreateDirectories(d) }
func GetDatabasePath(d *DirectoryPaths) string        { return paths.GetDatabasePath(d) }
func GetDatabaseDir(d *DirectoryPaths) string         { return paths.GetDatabaseDir(d) }
func GetBackupPath(d *DirectoryPaths) string          { return paths.GetBackupPath(d) }
func GetCertsPath(d *DirectoryPaths) string           { return paths.GetCertsPath(d) }
func GetConfigDatabasesPath(d *DirectoryPaths) string { return paths.GetConfigDatabasesPath(d) }
func GetGeoIPPath(d *DirectoryPaths) string           { return paths.GetGeoIPPath(d) }
func GetAirportDataPath(d *DirectoryPaths) string     { return paths.GetAirportDataPath(d) }
func GetWeatherCachePath(d *DirectoryPaths) string    { return paths.GetWeatherCachePath(d) }
func GetTempPath() string                             { return paths.GetTempPath() }
func GetTestDirectoryPaths() (*DirectoryPaths, error) { return paths.GetTestAppDirectories() }
func CleanupTestDirectories(d *DirectoryPaths) error  { return paths.CleanupTestDirectories(d) }

// ResolvePathFromConfig resolves relative paths against the configuration directory.
func ResolvePathFromConfig(configDir, value string) string {
	if filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(configDir, value)
}
