package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveAppPathCreatesMissingDirectory(t *testing.T) {
	want := filepath.Join(t.TempDir(), "missing", "directory")
	got, followed, err := ResolveAppPath(want, true)
	if err != nil {
		t.Fatalf("ResolveAppPath(): %v", err)
	}
	if got != want {
		t.Fatalf("resolved path = %q, want %q", got, want)
	}
	if followed {
		t.Fatal("followedLink = true for a path without links")
	}
	info, err := os.Stat(got)
	if err != nil {
		t.Fatalf("Stat(%q): %v", got, err)
	}
	if !info.IsDir() {
		t.Fatalf("resolved path is not a directory: %q", got)
	}
}

func TestResolveAppPathWithModeCreatesGeneralParentsAndPrivateLeaf(t *testing.T) {
	want := filepath.Join(t.TempDir(), "log", "wthr")
	got, followed, err := ResolveAppPathWithMode(want, true, 0o700)
	if err != nil {
		t.Fatalf("ResolveAppPathWithMode(): %v", err)
	}
	if got != want || followed {
		t.Fatalf("ResolveAppPathWithMode() = (%q, %v), want (%q, false)", got, followed, want)
	}
	for path, wantMode := range map[string]os.FileMode{
		filepath.Dir(want): defaultAppDirectoryMode(),
		want:               0o700,
	} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%q): %v", path, err)
		}
		if gotMode := info.Mode().Perm(); gotMode != wantMode {
			t.Errorf("mode for %q = %04o, want %04o", path, gotMode, wantMode)
		}
	}

	privateParent := filepath.Join(t.TempDir(), "existing-private-parent")
	if err := os.Mkdir(privateParent, 0o700); err != nil {
		t.Fatal(err)
	}
	privateLeaf := filepath.Join(privateParent, "leaf")
	if _, _, err := ResolveAppPathWithMode(privateLeaf, true, 0o700); err != nil {
		t.Fatalf("ResolveAppPathWithMode() with an existing private parent: %v", err)
	}
	parentInfo, err := os.Stat(privateParent)
	if err != nil {
		t.Fatalf("Stat(%q): %v", privateParent, err)
	}
	if gotMode := parentInfo.Mode().Perm(); gotMode != 0o700 {
		t.Errorf("existing parent mode = %04o, want 0700", gotMode)
	}
}

func TestResolveAppPathFollowsLinkChainWithoutReplacingLinks(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	if err := os.Symlink(target, first); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}
	if err := os.Symlink(first, second); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}

	got, followed, err := ResolveAppPath(second, true)
	if err != nil {
		t.Fatalf("ResolveAppPath(): %v", err)
	}
	if got != target || !followed {
		t.Fatalf("ResolveAppPath() = (%q, %v), want (%q, true)", got, followed, target)
	}
	for _, link := range []string{first, second} {
		info, err := os.Lstat(link)
		if err != nil {
			t.Fatalf("Lstat(%q): %v", link, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("%q was replaced instead of preserved", link)
		}
	}
}

func TestResolveAppPathCreatesDanglingDirectoryTarget(t *testing.T) {
	base := t.TempDir()
	link := filepath.Join(base, "app-data")
	target := filepath.Join(base, "external", "missing", "data")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}

	got, followed, err := ResolveAppPath(link, true)
	if err != nil {
		t.Fatalf("ResolveAppPath(): %v", err)
	}
	if got != target || !followed {
		t.Fatalf("ResolveAppPath() = (%q, %v), want (%q, true)", got, followed, target)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("Stat(%q): %v", target, err)
	}
	if !info.IsDir() {
		t.Fatalf("dangling target is not a directory: %q", target)
	}
	linkInfo, err := os.Lstat(link)
	if err != nil {
		t.Fatalf("Lstat(%q): %v", link, err)
	}
	if linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dangling link %q was replaced", link)
	}
}

func TestResolveAppPathRejectsLinkLoop(t *testing.T) {
	base := t.TempDir()
	first := filepath.Join(base, "first")
	second := filepath.Join(base, "second")
	if err := os.Symlink(second, first); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}
	if err := os.Symlink(first, second); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}

	if _, _, err := ResolveAppPath(first, true); err == nil || !strings.Contains(err.Error(), "loop") {
		t.Fatalf("ResolveAppPath() error = %v, want symbolic link loop", err)
	}
}

func TestResolveAppPathRejectsWrongType(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "file")
	if err := os.WriteFile(file, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(base, "directory")
	if err := os.Mkdir(directory, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name          string
		path          string
		wantDirectory bool
		wantType      string
	}{
		{name: "file used as directory", path: file, wantDirectory: true, wantType: "regular file"},
		{name: "directory used as file", path: directory, wantType: "directory"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, _, err := ResolveAppPath(test.path, test.wantDirectory); err == nil || !strings.Contains(err.Error(), test.wantType) {
				t.Fatalf("ResolveAppPath() error = %v, want wrong type %q", err, test.wantType)
			}
		})
	}
}

func TestResolveAppPathLeavesMissingFileMissing(t *testing.T) {
	want := filepath.Join(t.TempDir(), "missing", "server.yml")
	got, followed, err := ResolveAppPath(want, false)
	if err != nil {
		t.Fatalf("ResolveAppPath(): %v", err)
	}
	if got != want || followed {
		t.Fatalf("ResolveAppPath() = (%q, %v), want (%q, false)", got, followed, want)
	}
	if _, err := os.Lstat(want); !os.IsNotExist(err) {
		t.Fatalf("missing file was created or stat failed unexpectedly: %v", err)
	}
}
