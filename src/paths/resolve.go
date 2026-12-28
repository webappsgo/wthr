package paths

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveAppPath resolves every symlink in an app-owned path and checks its
// final type. Missing directory targets are created with private permissions.
// A missing file path is returned without creating the file.
func ResolveAppPath(path string, wantDirectory bool) (string, bool, error) {
	if strings.TrimSpace(path) == "" {
		return "", false, fmt.Errorf("resolve app path %q: path is empty", path)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return "", false, fmt.Errorf("resolve app path %q: %w", path, err)
	}

	resolved, followedLink, err := resolveAppPath(filepath.Clean(absPath), path, wantDirectory, make(map[string]struct{}))
	if err != nil {
		return "", followedLink, err
	}
	return resolved, followedLink, nil
}

func resolveAppPath(path, original string, wantDirectory bool, links map[string]struct{}) (string, bool, error) {
	volume := filepath.VolumeName(path)
	root := volume + string(os.PathSeparator)
	remainder := strings.TrimPrefix(path, root)
	if remainder == path && volume == "" {
		root = string(os.PathSeparator)
		remainder = strings.TrimPrefix(path, root)
	}

	current := root
	followedLink := false
	components := strings.Split(remainder, string(os.PathSeparator))
	for index, component := range components {
		if component == "" || component == "." {
			continue
		}
		candidate := filepath.Join(current, component)
		info, err := os.Lstat(candidate)
		if err != nil {
			if !os.IsNotExist(err) {
				return "", followedLink, fmt.Errorf("resolve app path %q at %q: %w", original, candidate, err)
			}

			missing := filepath.Join(append([]string{candidate}, components[index+1:]...)...)
			if wantDirectory {
				if err := os.MkdirAll(missing, 0o700); err != nil {
					return "", followedLink, fmt.Errorf("create app directory target for %q at %q: %w", original, missing, err)
				}
				info, err = os.Stat(missing)
				if err != nil {
					return "", followedLink, fmt.Errorf("check app directory target for %q at %q: %w", original, missing, err)
				}
				if !info.IsDir() {
					return "", followedLink, fmt.Errorf("app path %q expects a directory, found %s at %q", original, pathType(info.Mode()), missing)
				}
			} else {
				return filepath.Clean(missing), followedLink, nil
			}
			return filepath.Clean(missing), followedLink, nil
		}

		if info.Mode()&os.ModeSymlink != 0 {
			followedLink = true
			if _, seen := links[candidate]; seen {
				return "", true, fmt.Errorf("resolve app path %q: symbolic link loop at %q", original, candidate)
			}
			links[candidate] = struct{}{}

			target, err := os.Readlink(candidate)
			if err != nil {
				return "", true, fmt.Errorf("read symbolic link for app path %q at %q: %w", original, candidate, err)
			}
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(candidate), target)
			}
			if index+1 < len(components) {
				target = filepath.Join(append([]string{target}, components[index+1:]...)...)
			}

			resolved, _, err := resolveAppPath(filepath.Clean(target), original, wantDirectory, links)
			return resolved, true, err
		}

		isLast := true
		for _, later := range components[index+1:] {
			if later != "" && later != "." {
				isLast = false
				break
			}
		}
		if !isLast && !info.IsDir() {
			return "", followedLink, fmt.Errorf("app path %q expects a directory component, found %s at %q", original, pathType(info.Mode()), candidate)
		}
		current = candidate
	}

	info, err := os.Stat(current)
	if err != nil {
		return "", followedLink, fmt.Errorf("check app path %q at %q: %w", original, current, err)
	}
	if wantDirectory && !info.IsDir() {
		return "", followedLink, fmt.Errorf("app path %q expects a directory, found %s", original, pathType(info.Mode()))
	}
	if !wantDirectory && !info.Mode().IsRegular() {
		return "", followedLink, fmt.Errorf("app path %q expects a regular file, found %s", original, pathType(info.Mode()))
	}
	return filepath.Clean(current), followedLink, nil
}

func pathType(mode os.FileMode) string {
	switch {
	case mode.IsDir():
		return "directory"
	case mode.IsRegular():
		return "regular file"
	case mode&os.ModeNamedPipe != 0:
		return "named pipe"
	case mode&os.ModeSocket != 0:
		return "socket"
	case mode&os.ModeDevice != 0:
		return "device"
	case mode&os.ModeSymlink != 0:
		return "symbolic link"
	default:
		return "special file"
	}
}
