//go:build !windows

package banner

import (
	"os"
	"os/user"
	"strconv"
)

func effectiveIdentity() (string, string) {
	uid, gid := strconv.Itoa(os.Geteuid()), strconv.Itoa(os.Getegid())
	username := uid
	if account, err := user.LookupId(uid); err == nil && account.Username != "" {
		username = account.Username
	}
	groupname := gid
	if group, err := user.LookupGroupId(gid); err == nil && group.Name != "" {
		groupname = group.Name
	}
	return username, groupname
}

// EffectiveIdentity returns the names, or numeric IDs, for the process identity.
func EffectiveIdentity() (string, string) {
	return effectiveIdentity()
}
