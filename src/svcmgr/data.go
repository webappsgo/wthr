package svcmgr

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/util"
)

// ServiceDataDirs lists the directories the service owns: config first (the home of the
// service account), then data, cache, log and the backup directory. A system service on
// Windows keeps everything below one %ProgramData% directory.
func ServiceDataDirs(system bool) ([]string, error) {
	if system && runtime.GOOS == "windows" {
		return []string{windowsServiceBaseDir()}, nil
	}

	paths, err := util.GetDirectoryPaths()
	if err != nil {
		return nil, err
	}

	return []string{paths.Config, paths.Data, paths.Cache, paths.Log, util.GetBackupPath(paths)}, nil
}

// windowsServiceBaseDir is %ProgramData%\{internal_org}\{internal_name} (AI.md requirements).
func windowsServiceBaseDir() string {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}

	return filepath.Join(programData, serviceOrg, serviceName)
}

// IsServiceOwnedDir guards every recursive delete: the path must be absolute and end in, or
// sit below, {internal_org}/{internal_name}.
func IsServiceOwnedDir(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}

	clean := filepath.Clean(dir)
	parts := strings.Split(filepath.ToSlash(clean), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == serviceOrg && parts[i+1] == serviceName {
			return true
		}
	}
	return false
}

// RemoveServiceDirs deletes every directory that passes the ownership guard and then the
// organization directory above it once nothing else is in it.
func RemoveServiceDirs(dirs []string) error {
	for _, dir := range dirs {
		if !IsServiceOwnedDir(dir) {
			continue
		}
		if err := os.RemoveAll(dir); err != nil {
			return fmt.Errorf(translate("cli.service.remove_data_failed"), dir, err)
		}

		if parent := filepath.Dir(dir); filepath.Base(parent) == serviceOrg {
			_ = os.Remove(parent)
		}
	}

	return nil
}

// removeServiceData deletes the config, data, cache, log and backup directories, the PID
// file directory and, for a system service on Unix, the service user and group.
// RemoveServiceData removes the configuration, data, cache, log and backup directories and,
// for a system service on Unix, its service user and group.
func RemoveServiceData(system bool) error {
	dirs, err := ServiceDataDirs(system)
	if err != nil {
		return err
	}
	if system && runtime.GOOS != "windows" {
		dirs = append(dirs, filepath.Dir(util.SystemPIDFilePath()))
	}

	if err := RemoveServiceDirs(dirs); err != nil {
		return err
	}

	if system && runtime.GOOS != "windows" {
		if err := privilege.RemoveAccount(serviceName); err != nil {
			return fmt.Errorf(translate("cli.service.account_remove_failed"), err)
		}
	}

	return nil
}
