package cli

import (
	"github.com/webappsgo/wthr/src/privilege"
	"github.com/webappsgo/wthr/src/svcmgr"
)

type serviceStatus = svcmgr.Status
type serviceManager = svcmgr.Manager

const (
	serviceName = privilege.InternalName
	serviceOrg  = privilege.InternalOrg
	plistName   = svcmgr.PlistName
)

func systemServiceManager() (serviceManager, error) { return svcmgr.SystemServiceManager() }
func userServiceManager() (serviceManager, error)   { return svcmgr.UserServiceManager() }
func findInstalledManager() (serviceManager, error) { return svcmgr.FindInstalledManager() }
func removeServiceData(system bool) error           { return svcmgr.RemoveServiceData(system) }

func isServiceOwnedDir(path string) bool           { return svcmgr.IsServiceOwnedDir(path) }
func removeServiceDirs(paths []string) error       { return svcmgr.RemoveServiceDirs(paths) }
func readPIDFile(path string) int                  { return svcmgr.ReadPIDFile(path) }
func commandExists(name string) bool               { return svcmgr.CommandExists(name) }
func runCommand(name string, args ...string) error { return svcmgr.RunCommand(name, args...) }
func isRunitAvailable() bool                       { return svcmgr.IsRunitAvailable() }
func reloadByPID(manager serviceManager) error     { return svcmgr.ReloadByPID(manager) }
