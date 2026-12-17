//go:build !windows

package updater

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestOpenStagedEnforcesRegularFileOwnershipAndNoSymlinks(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(executable)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("executable stat does not expose Unix ownership")
	}
	file, err := openStaged(executable, int(stat.Uid))
	if err != nil {
		t.Fatalf("open regular executable owned by requested UID: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	directory := t.TempDir()
	if _, err := openStaged(directory, int(stat.Uid)); err == nil {
		t.Fatal("openStaged accepted a directory")
	}
	symlink := filepath.Join(t.TempDir(), "staged")
	if err := os.Symlink(executable, symlink); err != nil {
		t.Fatal(err)
	}
	if _, err := openStaged(symlink, int(stat.Uid)); err == nil {
		t.Fatal("openStaged followed a symlink")
	}
}

func TestPreserveCurrentRejectsExistingBackupAndMovesCurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wthr")
	if err := os.WriteFile(path, []byte("current"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := preserveCurrent(path); err != nil {
		t.Fatalf("preserve current binary: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("current path stat error = %v; want not exist", err)
	}
	previous, err := os.ReadFile(path + ".previous")
	if err != nil || string(previous) != "current" {
		t.Fatalf("previous binary = %q, %v", previous, err)
	}
	if err := os.WriteFile(path, []byte("next"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := preserveCurrent(path); err == nil {
		t.Fatal("preserveCurrent overwrote an existing previous binary")
	}
}

func TestReplaceProtectedAndRestorePrevious(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wthr")
	protected := filepath.Join(filepath.Dir(path), "candidate")
	if err := os.WriteFile(protected, []byte("candidate"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := replaceProtected(path, protected, 0o700); err != nil {
		t.Fatalf("replace protected binary: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("replacement mode = %v, %v", info, err)
	}
	if err := os.WriteFile(path+".previous", []byte("previous"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := restorePrevious(path); err != nil {
		t.Fatalf("restore previous binary: %v", err)
	}
	current, err := os.ReadFile(path)
	if err != nil || string(current) != "previous" {
		t.Fatalf("restored binary = %q, %v", current, err)
	}
	failed, err := os.ReadFile(path + ".failed")
	if err != nil || string(failed) != "candidate" {
		t.Fatalf("failed candidate = %q, %v", failed, err)
	}
}
