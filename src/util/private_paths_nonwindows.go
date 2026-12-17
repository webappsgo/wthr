//go:build !windows

package util

func enforceWindowsPrivateACL(string, bool) error {
	return nil
}
