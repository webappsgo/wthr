package svcmgr

import "github.com/webappsgo/wthr/src/privilege"

const (
	serviceName   = privilege.InternalName
	serviceOrg    = privilege.InternalOrg
	serviceBinary = "/usr/local/bin/wthr"
	serviceApp    = "Wthr Weather"
	serviceDocs   = "https://webappsgo.github.io/wthr"
	PlistName     = "io.github." + serviceOrg + "." + serviceName
	plistName     = PlistName
)
