package updater

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadRegularAcceptsBoundedRegularFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(path, []byte("record"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := readRegular(path, int64(len("record")))
	if err != nil || string(got) != "record" {
		t.Fatalf("readRegular = %q, %v; want record, nil", got, err)
	}
}

func TestReadRegularRejectsNonRegularOversizedAndSymlinkFiles(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular")
	if err := os.WriteFile(regular, []byte("12345"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readRegular(regular, 4); err == nil || !strings.Contains(err.Error(), "bounded regular file") {
		t.Errorf("oversized file error = %v, want bounded-regular-file rejection", err)
	}
	if _, err := readRegular(dir, 100); err == nil || !strings.Contains(err.Error(), "bounded regular file") {
		t.Errorf("directory error = %v, want bounded-regular-file rejection", err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(regular, link); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}
	if _, err := readRegular(link, 100); err == nil || !strings.Contains(err.Error(), "bounded regular file") {
		t.Errorf("symlink error = %v, want bounded-regular-file rejection", err)
	}
	missing := filepath.Join(dir, "missing")
	if _, err := readRegular(missing, 100); !os.IsNotExist(err) {
		t.Errorf("missing-file error = %v, want not-exist", err)
	}
}

func TestAtomicWriteReplacesContentAndSetsRequestedMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "record")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(path, []byte("new"), 0o600); err != nil {
		t.Fatalf("atomicWrite: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new" || info.Mode().Perm() != 0o600 {
		t.Fatalf("replacement = %q mode %#o; want new mode 0600", data, info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "record" {
		t.Errorf("directory entries after replacement = %v; want only record", entries)
	}
}

func TestAtomicWriteReturnsErrorWhenDestinationDirectoryIsMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "record")
	if err := atomicWrite(path, []byte("data"), 0o600); err == nil {
		t.Fatal("atomicWrite succeeded with a missing destination directory")
	}
}
