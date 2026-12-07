package svcmgr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsServiceOwnedDirRequiresAbsoluteOrgAndServiceComponents(t *testing.T) {
	root := t.TempDir()
	owned := filepath.Join(root, serviceOrg, serviceName)
	for _, path := range []string{
		owned,
		filepath.Join(owned, "nested"),
	} {
		if !IsServiceOwnedDir(path) {
			t.Errorf("IsServiceOwnedDir(%q) = false, want true", path)
		}
	}
	volumeRoot := filepath.VolumeName(root) + string(filepath.Separator)
	for _, path := range []string{
		filepath.Join(serviceOrg, serviceName),
		filepath.Join(volumeRoot, "service-test", serviceOrg, serviceName+"-other"),
		filepath.Join(volumeRoot, "service-test", serviceOrg+"-other", serviceName),
	} {
		if IsServiceOwnedDir(path) {
			t.Errorf("IsServiceOwnedDir(%q) = true, want false", path)
		}
	}
}

func TestRemoveServiceDirsRemovesOnlyOwnedPathsAndPreservesNonemptyOrg(t *testing.T) {
	root := t.TempDir()
	orgDir := filepath.Join(root, serviceOrg)
	owned := filepath.Join(orgDir, serviceName)
	tempRoot := os.TempDir()
	for IsServiceOwnedDir(tempRoot) {
		parent := filepath.Dir(tempRoot)
		if parent == tempRoot {
			t.Fatal("could not find an unowned temporary parent")
		}
		tempRoot = parent
	}
	tempOrgRoot := tempRoot
	if filepath.Base(tempOrgRoot) != serviceOrg {
		tempOrgRoot = filepath.Join(tempOrgRoot, serviceOrg)
	}
	if err := os.MkdirAll(tempOrgRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	otherRoot, err := os.MkdirTemp(tempOrgRoot, serviceName+"-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(otherRoot); err != nil {
			t.Errorf("remove service manager test directory: %v", err)
		}
	})
	other := filepath.Join(otherRoot, "unrelated")
	keep := filepath.Join(orgDir, "other-service")
	for _, dir := range []string{owned, other, keep} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "keep"), []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveServiceDirs([]string{owned, other}); err != nil {
		t.Fatalf("RemoveServiceDirs: %v", err)
	}
	if _, err := os.Stat(owned); !os.IsNotExist(err) {
		t.Errorf("owned path still exists or stat failed unexpectedly: %v", err)
	}
	if _, err := os.Stat(filepath.Join(other, "keep")); err != nil {
		t.Errorf("unowned path was changed: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("other service directory was removed: %v", err)
	}
}

func TestRemoveServiceDirsRemovesEmptyOrganizationParent(t *testing.T) {
	owned := filepath.Join(t.TempDir(), serviceOrg, serviceName)
	if err := os.MkdirAll(owned, 0o700); err != nil {
		t.Fatal(err)
	}
	orgDir := filepath.Dir(owned)
	if err := RemoveServiceDirs([]string{owned}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orgDir); !os.IsNotExist(err) {
		t.Errorf("empty organization directory remains: %v", err)
	}
}
