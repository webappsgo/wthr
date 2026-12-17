package paths

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/webappsgo/wthr/src/privilege"
)

// ProjectTempPath returns the stable project-scoped temporary root.
func ProjectTempPath() (string, error) {
	if root := os.Getenv("PROJECT_TMP_DIR"); root != "" {
		cleanRoot, err := validateProjectTempRoot(root)
		if err != nil {
			return "", err
		}
		return cleanRoot, nil
	}
	base := os.Getenv("TMPDIR")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory for project temp root: %w", err)
		}
		base = filepath.Join(home, ".local", "tmp")
	}
	return filepath.Join(base, privilege.InternalOrg, privilege.InternalName), nil
}

func validateProjectTempRoot(root string) (string, error) {
	cleanRoot, err := filepath.Abs(filepath.Clean(root))
	if err != nil {
		return "", fmt.Errorf("resolve project temp root: %w", err)
	}
	if filepath.Base(cleanRoot) != privilege.InternalName || filepath.Base(filepath.Dir(cleanRoot)) != privilege.InternalOrg {
		return "", fmt.Errorf("project temp root must end in %s/%s", privilege.InternalOrg, privilege.InternalName)
	}
	return cleanRoot, nil
}

// CreateTempRunDir creates one private, disposable directory under the project root.
func CreateTempRunDir() (string, error) {
	root, err := ProjectTempPath()
	if err != nil {
		return "", err
	}
	runs := filepath.Join(root, "runs")
	fixExisting := os.Getenv("PROJECT_TMP_DIR") == ""
	if err := ensureProjectTempRoot(root, fixExisting); err != nil {
		return "", err
	}
	if err := ensurePrivateTempDir(runs, "project temp runs directory", fixExisting); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(runs, privilege.InternalName+"-")
	if err != nil {
		return "", fmt.Errorf("create project temp run directory: %w", err)
	}
	return dir, nil
}

func ensureProjectTempRoot(root string, fixExisting bool) error {
	cleanRoot, err := validateProjectTempRoot(root)
	if err != nil {
		return err
	}
	return ensurePrivateTempDir(cleanRoot, "project temp root", fixExisting)
}

func ensurePrivateTempDir(path, name string, fixExisting bool) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", name, err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", name, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("%s must be a real directory", name)
	}
	if info.Mode().Perm()&0o077 != 0 {
		if !fixExisting {
			return fmt.Errorf("%s must be private", name)
		}
		if err := os.Chmod(path, 0o700); err != nil {
			return fmt.Errorf("set %s permissions: %w", name, err)
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return fmt.Errorf("%s must not resolve through a symbolic link", name)
	}
	return nil
}
