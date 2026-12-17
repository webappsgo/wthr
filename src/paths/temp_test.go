package paths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/privilege"
)

func TestCreateTempRunDirUsesProjectTempRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), privilege.InternalOrg, privilege.InternalName)
	t.Setenv("PROJECT_TMP_DIR", root)

	dir, err := CreateTempRunDir()
	if err != nil {
		t.Fatalf("CreateTempRunDir() error = %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	if filepath.Dir(filepath.Dir(dir)) != root {
		t.Fatalf("run directory %q is outside project temp root %q", dir, root)
	}
	if !strings.HasPrefix(filepath.Base(dir), "wthr-") {
		t.Fatalf("run directory %q has no project name prefix", dir)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat run directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("run directory mode = %04o, want 0700", info.Mode().Perm())
	}
}

func TestProjectTempPathRejectsBroadOverrideWithoutChangingPermissions(t *testing.T) {
	infoBefore, err := os.Stat(os.TempDir())
	if err != nil {
		t.Fatalf("stat system temp directory: %v", err)
	}
	t.Setenv("PROJECT_TMP_DIR", os.TempDir())
	if _, err := ProjectTempPath(); err == nil {
		t.Fatal("ProjectTempPath() accepted the shared system temp directory")
	}
	infoAfter, err := os.Stat(os.TempDir())
	if err != nil {
		t.Fatalf("stat system temp directory after rejection: %v", err)
	}
	if infoAfter.Mode().Perm() != infoBefore.Mode().Perm() {
		t.Fatalf("system temp permissions changed from %04o to %04o", infoBefore.Mode().Perm(), infoAfter.Mode().Perm())
	}
}

func TestCreateTempRunDirRejectsInsecureOverrideWithoutChangingPermissions(t *testing.T) {
	root := filepath.Join(t.TempDir(), privilege.InternalOrg, privilege.InternalName)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECT_TMP_DIR", root)
	if _, err := CreateTempRunDir(); err == nil {
		t.Fatal("CreateTempRunDir() accepted a group/world-accessible override")
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat project temp root after rejection: %v", err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("project temp override permissions changed to %04o", info.Mode().Perm())
	}
}
