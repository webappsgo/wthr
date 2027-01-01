package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/gofrs/flock"
	"github.com/webappsgo/wthr/src/util"
)

func TestStartupInstanceLockBlocksResetWhileAnotherInstanceRuns(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "instance.lock")
	first := flock.New(lockPath, flock.SetPermissions(0o600))
	second := flock.New(lockPath, flock.SetPermissions(0o600))
	if err := first.RLock(); err != nil {
		t.Fatal(err)
	}
	defer first.Unlock()
	if err := second.RLock(); err != nil {
		t.Fatal(err)
	}
	defer second.Unlock()

	locked, err := first.TryLock()
	if err != nil {
		t.Fatal(err)
	}
	if locked {
		t.Fatal("exclusive reset lock acquired while another instance holds a shared lock")
	}
}

func TestResetDataDirectoryHasFiles(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	if hasFiles, err := util.DataDirectoryHasFiles(root); err != nil || hasFiles {
		t.Fatalf("missing data directory = (%v, %v), want (false, nil)", hasFiles, err)
	}
	if err := os.MkdirAll(filepath.Join(root, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if hasFiles, err := util.DataDirectoryHasFiles(root); err != nil || hasFiles {
		t.Fatalf("empty data directory = (%v, %v), want (false, nil)", hasFiles, err)
	}
	if err := os.WriteFile(filepath.Join(root, "db", "users.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if hasFiles, err := util.DataDirectoryHasFiles(root); err != nil || !hasFiles {
		t.Fatalf("data directory with a nested database = (%v, %v), want (true, nil)", hasFiles, err)
	}
}
