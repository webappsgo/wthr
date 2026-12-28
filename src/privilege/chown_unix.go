//go:build !windows

package privilege

import (
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"syscall"
)

// ChownTree gives the account ownership of root and everything below it (AI.md requirements
// step 8c). It repairs only changed entries and never follows or changes nested links.
func ChownTree(root string, account *Account) error {
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("inspect owner of %s: %w", path, err)
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("inspect owner of %s: unsupported file metadata", path)
		}
		if int(stat.Uid) == account.UID && int(stat.Gid) == account.GID {
			return nil
		}
		if err := os.Chown(path, account.UID, account.GID); err != nil {
			return fmt.Errorf("changing owner of %s: %w", path, err)
		}
		log.Printf("INFO: repaired app path ownership %s: %d:%d -> %d:%d", path, stat.Uid, stat.Gid, account.UID, account.GID)
		return nil
	})
}

// ChownPath repairs ownership of one resolved app path without traversing it.
func ChownPath(path string, account *Account) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect owner of %s: %w", path, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return fmt.Errorf("refusing to change ownership of unresolved symlink %s", path)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("inspect owner of %s: unsupported file metadata", path)
	}
	if int(stat.Uid) == account.UID && int(stat.Gid) == account.GID {
		return nil
	}
	if err := os.Chown(path, account.UID, account.GID); err != nil {
		return fmt.Errorf("changing owner of %s: %w", path, err)
	}
	log.Printf("INFO: repaired app path ownership %s: %d:%d -> %d:%d", path, stat.Uid, stat.Gid, account.UID, account.GID)
	return nil
}
