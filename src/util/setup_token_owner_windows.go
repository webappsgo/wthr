//go:build windows

package util

func preserveSetupTokenOwner(string, string) error {
	return nil
}
