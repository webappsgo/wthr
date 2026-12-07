//go:build !windows

package util

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSaveSetupTokenPreservesExistingOwner(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("ownership preservation requires root")
	}
	configDir := t.TempDir()
	if err := SaveSetupToken(configDir, "initial-token"); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(configDir, "setup_token.txt")
	if err := os.Chown(tokenPath, 65534, 65534); err != nil {
		t.Skipf("cannot assign the test file to the service uid: %v", err)
	}
	if err := SaveSetupToken(configDir, "rotated-token"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("setup token file has no Unix stat metadata")
	}
	if stat.Uid != 65534 || stat.Gid != 65534 {
		t.Fatalf("setup token owner = %d:%d, want 65534:65534", stat.Uid, stat.Gid)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("setup token mode = %o, want 600", info.Mode().Perm())
	}
	valid, err := ValidateSetupToken(configDir, "rotated-token")
	if err != nil || !valid {
		t.Fatalf("rotated token validation = %t, %v; want valid", valid, err)
	}
}
