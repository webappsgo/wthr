package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveBrandingAreaWritesToExistingSource(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CONFIG_DIR", dir)
	serverPath := filepath.Join(dir, "server.yml")
	original := []byte("# keep this comment\nserver:\n  port: 8100\nbranding:\n  title: Before\n")
	if err := os.WriteFile(serverPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultAppConfig()
	cfg.Server.Branding.Title = "After"
	if err := SaveBrandingArea(cfg); err != nil {
		t.Fatalf("SaveBrandingArea(): %v", err)
	}
	saved, err := os.ReadFile(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "# keep this comment") || !strings.Contains(string(saved), "title: After") {
		t.Fatalf("source file comment or changed key was not preserved:\n%s", saved)
	}
	if _, err := os.Stat(filepath.Join(dir, DropinDirName, "branding.yml")); !os.IsNotExist(err) {
		t.Fatalf("save created an area file: %v", err)
	}
	if _, err := os.Stat(serverPath + ".bak"); !os.IsNotExist(err) {
		t.Fatalf("save created an unnecessary migration backup: %v", err)
	}
}
