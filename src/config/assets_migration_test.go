package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/webappsgo/wthr/src/paths"
)

func TestAssetsDirUsesRuntimeDataDirectory(t *testing.T) {
	dataDir := t.TempDir()
	previous := GetGlobalConfig()
	SetGlobalConfig(&AppConfig{Runtime: RuntimeConfig{Paths: &paths.AppDirectories{Data: dataDir}}})
	t.Cleanup(func() { SetGlobalConfig(previous) })

	if got, want := AssetsDir(), filepath.Join(dataDir, "assets"); got != want {
		t.Fatalf("AssetsDir() = %q, want %q", got, want)
	}
}

func TestMigrateBrandingAssetsMovesAndSecuresFiles(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	oldDir := filepath.Join(configDir, "assets")
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "logo.svg"), []byte("<svg/>"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := MigrateBrandingAssets(configDir, dataDir); err != nil {
		t.Fatalf("MigrateBrandingAssets: %v", err)
	}
	newPath := filepath.Join(dataDir, "assets", "logo.svg")
	data, err := os.ReadFile(newPath)
	if err != nil || string(data) != "<svg/>" {
		t.Fatalf("migrated asset = %q, err=%v", data, err)
	}
	info, err := os.Stat(newPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("migrated asset mode = %v; want 0600", info.Mode().Perm())
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("legacy assets directory still exists: err=%v", err)
	}
}

func TestMigrateBrandingAssetsKeepsConflictingLegacyCopy(t *testing.T) {
	root := t.TempDir()
	configDir := filepath.Join(root, "config")
	dataDir := filepath.Join(root, "data")
	oldDir := filepath.Join(configDir, "assets")
	newDir := filepath.Join(dataDir, "assets")
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		filepath.Join(oldDir, "logo.png"): "legacy",
		filepath.Join(newDir, "logo.png"): "current",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := MigrateBrandingAssets(configDir, dataDir); err != nil {
		t.Fatalf("MigrateBrandingAssets: %v", err)
	}
	for path, want := range map[string]string{
		filepath.Join(oldDir, "logo.png"): "legacy",
		filepath.Join(newDir, "logo.png"): "current",
	} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("%s = %q, err=%v; want %q", path, data, err, want)
		}
	}
}
