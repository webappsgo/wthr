//go:build windows

package util

import (
	"fmt"
	"os/exec"
)

func enforceWindowsPrivateACL(path string, directory bool) error {
	output, err := exec.Command("icacls", windowsPrivateACLArgs(path, directory)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("icacls failed: %w: %s", err, output)
	}
	return nil
}
