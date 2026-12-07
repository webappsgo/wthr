package svcmgr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteServiceDefinitionOnlyWhenGeneratedContentChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.conf")
	first := []byte("generated service definition\n")
	changed, err := writeServiceDefinition(path, first, 0o644)
	if err != nil || !changed {
		t.Fatalf("initial write = %t, %v; want true, nil", changed, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat generated file: %v", err)
	}
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %#o, want 0644", info.Mode().Perm())
	}
	changed, err = writeServiceDefinition(path, first, 0o755)
	if err != nil || changed {
		t.Fatalf("identical refresh = %t, %v; want false, nil", changed, err)
	}
	second := []byte("updated service definition\n")
	changed, err = writeServiceDefinition(path, second, 0o755)
	if err != nil || !changed {
		t.Fatalf("changed refresh = %t, %v; want true, nil", changed, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read refreshed file: %v", err)
	}
	if string(data) != string(second) {
		t.Fatalf("refreshed content = %q, want %q", data, second)
	}
}
