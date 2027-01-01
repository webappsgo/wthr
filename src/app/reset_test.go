package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/util"
)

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
