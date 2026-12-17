//go:build windows

package banner

import "os/user"

func effectiveIdentity() (string, string) {
	account, err := user.Current()
	if err != nil {
		return "unknown", ""
	}
	return account.Username, ""
}

// EffectiveIdentity returns the current account name and no group on Windows.
func EffectiveIdentity() (string, string) {
	return effectiveIdentity()
}
