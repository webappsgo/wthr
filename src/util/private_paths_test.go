package util

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTreeFile(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// TestEnforcePrivatePathsFixesAWorldReadableTree builds the tree at 0755/0644 and asserts
// every private path ends 0700/0600, tor/site and server.yml included (AI.md requirements).
func TestEnforcePrivatePathsFixesAWorldReadableTree(t *testing.T) {
	config := t.TempDir()
	data := t.TempDir()

	files := []string{
		filepath.Join(config, "server.yml"),
		filepath.Join(config, "secrets.yml"),
		filepath.Join(config, "server.d", "10-extra.yml"),
		filepath.Join(config, "yaml.d", "10-extra.yml"),
		filepath.Join(config, "ssl", "local", "host", "cert.pem"),
		filepath.Join(config, "tor", "torrc"),
		filepath.Join(config, "i2p", "i2pd.conf"),
		filepath.Join(data, "security", "geoip", "country.mmdb"),
		filepath.Join(data, "tor", "site", "hs_ed25519_secret_key"),
	}
	for _, file := range files {
		writeTreeFile(t, file, 0o644)
	}
	for _, dir := range []string{
		filepath.Join(config, "server.d"), filepath.Join(config, "yaml.d"), filepath.Join(config, "ssl"), filepath.Join(config, "tor"),
		filepath.Join(config, "i2p"), filepath.Join(data, "security"), filepath.Join(data, "tor"),
		filepath.Join(data, "tor", "site"),
	} {
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := EnforcePrivatePaths(config, data); err != nil {
		t.Fatalf("EnforcePrivatePaths: %v", err)
	}

	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %o, want 600", file, info.Mode().Perm())
		}
	}
	for _, dir := range []string{
		filepath.Join(config, "yaml.d"), filepath.Join(config, "ssl", "local"), filepath.Join(config, "tor"),
		filepath.Join(config, "i2p"), filepath.Join(data, "security", "geoip"), filepath.Join(data, "tor", "site"),
	} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Errorf("%s mode = %o, want 700", dir, info.Mode().Perm())
		}
	}
}

func TestEnforcePrivatePathsLeavesOtherPathsAlone(t *testing.T) {
	config := t.TempDir()
	data := t.TempDir()
	other := filepath.Join(data, "db", "server.db")
	writeTreeFile(t, other, 0o644)

	if err := EnforcePrivatePaths(config, data); err != nil {
		t.Fatalf("EnforcePrivatePaths: %v", err)
	}
	info, err := os.Stat(other)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("a non-private path was changed to %o", info.Mode().Perm())
	}
}

func TestEnforcePrivatePathsDoesNotFollowSymlinks(t *testing.T) {
	config := t.TempDir()
	data := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeTreeFile(t, outside, 0o644)
	if err := os.MkdirAll(filepath.Join(config, "tor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(config, "tor", "link")); err != nil {
		t.Fatal(err)
	}

	if err := EnforcePrivatePaths(config, data); err != nil {
		t.Fatalf("EnforcePrivatePaths: %v", err)
	}
	info, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Errorf("a file behind a symlink was changed to %o", info.Mode().Perm())
	}
}

func TestEnforcePrivatePathsFollowsPrivateRootSymlinks(t *testing.T) {
	config := t.TempDir()
	data := t.TempDir()
	target := filepath.Join(t.TempDir(), "private-config")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(target, "10-extra.yml")
	if err := os.WriteFile(file, []byte("value: true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(config, "server.d")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}

	if err := EnforcePrivatePaths(config, data); err != nil {
		t.Fatalf("EnforcePrivatePaths: %v", err)
	}
	for path, want := range map[string]os.FileMode{target: 0o700, file: 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("Stat(%q): %v", path, err)
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s mode = %04o, want %04o", path, info.Mode().Perm(), want)
		}
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("private path link %q was replaced", link)
	}
}

func TestResolvePrivatePathTargetsCreatesParentForDanglingFileLink(t *testing.T) {
	config := t.TempDir()
	data := t.TempDir()
	target := filepath.Join(t.TempDir(), "external", "nested", "server.yml")
	link := filepath.Join(config, "server.yml")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("create symbolic link: %v", err)
	}

	_, resolvedTargets, err := ResolvePrivatePathTargets(config, data, nil)
	if err != nil {
		t.Fatalf("ResolvePrivatePathTargets(): %v", err)
	}
	parent := filepath.Dir(target)
	if !containsPrivatePath(resolvedTargets, parent) {
		t.Fatalf("resolved targets %q do not include target parent %q", resolvedTargets, parent)
	}
	info, err := os.Stat(parent)
	if err != nil {
		t.Fatalf("Stat(%q): %v", parent, err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("target parent mode/type = %v/%v, want 0700 directory", info.Mode().Perm(), info.IsDir())
	}
	linkInfo, err := os.Lstat(link)
	if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("server.yml link was changed: info=%v error=%v", linkInfo, err)
	}
}

func containsPrivatePath(paths []string, want string) bool {
	for _, path := range paths {
		if path == want {
			return true
		}
	}
	return false
}

func TestWindowsPrivateACLArgumentsRestrictAccess(t *testing.T) {
	for _, test := range []struct {
		name      string
		directory bool
		inherit   string
	}{
		{name: "directory", directory: true, inherit: "(OI)(CI)F"},
		{name: "file", directory: false, inherit: "F"},
	} {
		t.Run(test.name, func(t *testing.T) {
			args := windowsPrivateACLArgs(`C:\ProgramData\webappsgo\wthr\server.yml`, test.directory)
			joined := strings.Join(args, " ")
			for _, expected := range []string{
				`C:\ProgramData\webappsgo\wthr\server.yml`,
				"/inheritance:r",
				"/grant:r",
				"NT SERVICE\\wthr:" + test.inherit,
				"NT AUTHORITY\\SYSTEM:" + test.inherit,
				"BUILTIN\\Administrators:" + test.inherit,
			} {
				if !strings.Contains(joined, expected) {
					t.Errorf("ACL arguments %q do not include %q", joined, expected)
				}
			}
			if strings.Contains(joined, `BUILTIN\Users`) {
				t.Fatalf("ACL arguments retain broad Users access: %q", joined)
			}
		})
	}
}
