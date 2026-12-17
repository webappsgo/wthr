package util

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/privilege"
)

const (
	// privateDirMode and privateFileMode apply to every private path in root AND user mode
	privateDirMode  os.FileMode = 0o700
	privateFileMode os.FileMode = 0o600
)

// privatePaths lists the private paths below the config and data directories (AI.md
// PART 8 "Directory Validation Rules"): each one, and everything below it, is owner-only.
func privatePaths(configDir, dataDir string) []string {
	return []string{
		filepath.Join(configDir, "server.yml"),
		filepath.Join(configDir, "secrets.yml"),
		filepath.Join(configDir, "server.d"),
		filepath.Join(configDir, "yaml.d"),
		filepath.Join(configDir, "ssl"),
		filepath.Join(configDir, "tor"),
		filepath.Join(configDir, "i2p"),
		filepath.Join(configDir, "assets"),
		filepath.Join(dataDir, "security"),
		filepath.Join(dataDir, "tor"),
		filepath.Join(dataDir, "assets"),
	}
}

// EnforcePrivatePaths sets directories to 0700 and files to 0600 on every private path
// that exists, with everything below it. A wrong mode is fixed, never reported as a
// config load failure; only a path that cannot be fixed stops startup, and the error
// names the path and never any content. It runs on every start, before the first read
// of server.yml and before any child process is spawned.
func EnforcePrivatePaths(configDir, dataDir string) error {
	for _, root := range privatePaths(configDir, dataDir) {
		if _, err := os.Lstat(root); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("private path %s: %w", root, err)
		}

		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			mode := privateFileMode
			if entry.IsDir() {
				mode = privateDirMode
			}
			if runtime.GOOS == "windows" {
				if !paths.IsPrivileged() {
					return nil
				}
				if err := enforceWindowsPrivateACL(path, entry.IsDir()); err != nil {
					return fmt.Errorf("protect private path ACL %s: %w", path, err)
				}
				return nil
			}
			if err := os.Chmod(path, mode); err != nil {
				info, statErr := os.Lstat(path)
				if statErr == nil && info.Mode().Perm() == mode.Perm() {
					log.Printf("WARNING: private path %s already has required mode %04o but its mode could not be changed: %v", path, mode.Perm(), err)
					return nil
				}
				if mode == privateFileMode && isConfigLayerPath(configDir, path) {
					return fmt.Errorf("%s is not private and cannot be changed to mode 0600: %w", path, err)
				}
				return fmt.Errorf("chmod %s to %04o: %w", path, mode, err)
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			if info.Mode().Perm() != mode.Perm() {
				return fmt.Errorf("%s has mode %04o after enforcing %04o", path, info.Mode().Perm(), mode.Perm())
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("private path %s cannot be made private: %w", root, err)
		}
	}
	return nil
}

func isConfigLayerPath(configDir, path string) bool {
	relative, err := filepath.Rel(configDir, path)
	if err != nil {
		return false
	}
	if relative == "server.yml" || relative == "secrets.yml" {
		return true
	}
	parent := filepath.Dir(relative)
	base := filepath.Base(relative)
	return (parent == "server.d" || parent == "yaml.d") && (strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".yaml"))
}

func windowsPrivateACLArgs(path string, directory bool) []string {
	fullControl := "F"
	if directory {
		fullControl = "(OI)(CI)F"
	}
	return []string{
		path,
		"/inheritance:r",
		"/grant:r",
		"NT SERVICE\\" + privilege.InternalName + ":" + fullControl,
		"NT AUTHORITY\\SYSTEM:" + fullControl,
		"BUILTIN\\Administrators:" + fullControl,
	}
}
