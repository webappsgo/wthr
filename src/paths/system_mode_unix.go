//go:build !windows

package paths

import "github.com/webappsgo/wthr/src/privilege"

var systemModeAtStart = privilege.StartedAsRoot()
