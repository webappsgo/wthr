//go:build !windows

package util

import (
	"os"
	"syscall"
)

func preserveSetupTokenOwner(tempPath, tokenPath string) error {
	info, err := os.Lstat(tokenPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return os.ErrInvalid
	}
	if os.Geteuid() != 0 {
		return nil
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return os.ErrInvalid
	}
	return os.Chown(tempPath, int(stat.Uid), int(stat.Gid))
}
