//go:build !windows

package updater

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

func openStaged(path string, ownerUID int) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(fd), path)
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.Mode().IsRegular() || stat.Uid != uint32(ownerUID) {
		_ = file.Close()
		return nil, errors.New("staged binary is not a regular file owned by the service account")
	}
	return file, nil
}

func preserveCurrent(path string) error {
	if _, err := os.Lstat(path + ".previous"); err == nil {
		return errors.New("a previous binary exists without a pending update record")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(path, path+".previous"); err != nil {
		return err
	}
	return syncDirectoryFor(path)
}

func replaceProtected(path, protected string, mode os.FileMode) error {
	if err := os.Rename(protected, path); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return syncDirectoryFor(path)
}

func restorePrevious(path string) error {
	previous := path + ".previous"
	if _, err := os.Stat(previous); err != nil {
		return err
	}
	failed := path + ".failed"
	if err := os.Remove(failed); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(path, failed); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("move failed candidate aside: %w", err)
	}
	if err := os.Rename(previous, path); err != nil {
		if _, statErr := os.Stat(failed); statErr == nil {
			_ = os.Rename(failed, path)
		}
		return fmt.Errorf("restore previous binary: %w", err)
	}
	if err := syncDirectoryFor(path); err != nil {
		return err
	}
	return nil
}

func syscallExec(path string, args, env []string) error { return syscall.Exec(path, args, env) }

func replaceRecord(temp, path string) error { return os.Rename(temp, path) }

func beginRollback(path string) error  { _ = path; return nil }
func finishRollback(path string) error { _ = path; return nil }
func consumeWindowsAttempt(updateDir, version string) error {
	_ = updateDir
	_ = version
	return nil
}
func stopWindowsService() error  { return nil }
func startWindowsService() error { return nil }

func IsWindowsElevated() bool { return false }
func ApplyPendingWindows(dataDir, version, buildEpoch string) (bool, error) {
	_ = dataDir
	_ = version
	_ = buildEpoch
	return false, nil
}
func validateServiceExecutable(path string) error { _ = path; return nil }
func PrepareWindowsStage(dataDir string) error    { _ = dataDir; return nil }
func ApplyStagedWindows(dataDir, version, buildEpoch string) (bool, error) {
	_ = dataDir
	_ = version
	_ = buildEpoch
	return false, nil
}

func syncDirectoryFor(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.Sync()
}
