//go:build windows

package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/privilege"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func openStaged(path string, ownerUID int) (*os.File, error) {
	_ = ownerUID
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(pathPtr, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		file.Close()
		return nil, errors.New("staged binary is not a regular file")
	}
	sd, err := windows.GetSecurityInfo(windows.Handle(file.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		file.Close()
		return nil, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		file.Close()
		return nil, err
	}
	serviceSID, _, _, err := windows.LookupSID("", "NT SERVICE\\"+privilege.InternalName)
	if err != nil || !owner.Equals(serviceSID) {
		file.Close()
		return nil, errors.New("staged binary is not owned by the wthr service account")
	}
	return file, nil
}

func preserveCurrent(path string) error {
	if _, err := os.Lstat(path + ".previous"); err == nil {
		return errors.New("a previous binary exists without a pending update record")
	} else if !os.IsNotExist(err) {
		return err
	}
	return os.Rename(path, path+".previous")
}

func replaceProtected(path, protected string, mode os.FileMode) error {
	if err := os.Rename(protected, path); err != nil {
		return err
	}
	if err := os.Chmod(path, mode); err != nil {
		return err
	}
	return copyWindowsACL(path+".previous", path)
}

func restorePrevious(path string) error {
	previous := path + ".previous"
	if _, err := os.Stat(previous); err != nil {
		return err
	}
	failed := path + ".failed"
	if err := os.Remove(failed); err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(path, failed); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("move failed candidate aside: %w", err)
	}
	if err := os.Rename(previous, path); err != nil {
		if _, statErr := os.Stat(failed); statErr == nil {
			_ = os.Rename(failed, path)
		}
		return fmt.Errorf("restore previous binary: %w", err)
	}
	return nil
}

func syscallExec(path string, args, env []string) error {
	return errors.New("Windows update replacement requires the service control manager")
}

func IsWindowsElevated() bool {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}

func ApplyPendingWindows(dataDir, version, buildEpoch string) (bool, error) {
	if !IsWindowsElevated() {
		return false, nil
	}
	executable, err := resolvedExecutable()
	if err != nil {
		return false, err
	}
	if err := validateServiceExecutable(executable); err != nil {
		return false, err
	}
	if _, err := os.Lstat(executable + ".update-pending.json"); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, Startup(dataDir, version, buildEpoch, true)
}

func ApplyStagedWindows(dataDir, version, buildEpoch string) (bool, error) {
	if !IsWindowsElevated() {
		return false, nil
	}
	executable, err := resolvedExecutable()
	if err != nil {
		return false, err
	}
	if err := validateServiceExecutable(executable); err != nil {
		return false, err
	}
	if _, err := os.Lstat(filepath.Join(dataDir, "update", "wthr.new")); os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	startupErr := Startup(dataDir, version, buildEpoch, true)
	executable, err = resolvedExecutable()
	if err != nil {
		return true, err
	}
	record, pending := readPendingRecord(executable)
	if !pending {
		return true, startupErr
	}
	if startupErr != nil {
		recoveryErr := Startup(dataDir, record.AttemptedVersion, buildEpoch, true)
		if recoveryErr != nil {
			return true, fmt.Errorf("start updated Windows service: %v; elevated recovery failed: %w", startupErr, recoveryErr)
		}
		return true, startupErr
	}
	updateDir := filepath.Join(dataDir, "update")
	ready := waitForReady(readinessTimeout, 250*time.Millisecond, func() bool {
		marker, markerErr := readRegular(filepath.Join(updateDir, record.AttemptedVersion+".ready"), 256)
		return markerErr == nil && strings.TrimSpace(string(marker)) == record.AttemptedVersion
	})
	if !ready {
		recoveryErr := Startup(dataDir, record.AttemptedVersion, buildEpoch, true)
		if recoveryErr != nil {
			return true, fmt.Errorf("Windows update %s did not become ready; elevated rollback failed: %w", record.AttemptedVersion, recoveryErr)
		}
		return true, fmt.Errorf("Windows update %s did not become ready; previous version %s was restored", record.AttemptedVersion, record.PreviousVersion)
	}
	err = Startup(dataDir, record.AttemptedVersion, buildEpoch, true)
	return true, err
}

func readPendingRecord(executable string) (pendingRecord, bool) {
	data, err := readRegular(executable+".update-pending.json", 16<<10)
	if err != nil {
		return pendingRecord{}, false
	}
	var record pendingRecord
	if json.Unmarshal(data, &record) != nil || record.AttemptedVersion == "" || record.Attempt != record.AttemptedVersion || filepath.Clean(record.InstallPath) != executable {
		return pendingRecord{}, false
	}
	return record, true
}

func PrepareWindowsStage(dataDir string) error {
	path := filepath.Join(dataDir, "update", "wthr.new")
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("staged binary is not a regular file")
	}
	serviceSID, _, _, err := windows.LookupSID("", "NT SERVICE\\"+privilege.InternalName)
	if err != nil {
		return err
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, serviceSID, nil, nil, nil); err != nil {
		return fmt.Errorf("set staged binary owner to service identity: %w", err)
	}
	return nil
}

func stopWindowsService() error              { return controlWindowsService(false) }
func startWindowsService() error             { return controlWindowsService(true) }
func beginRollback(executable string) error  { _ = executable; return stopWindowsService() }
func finishRollback(executable string) error { _ = executable; return startWindowsService() }

func controlWindowsService(start bool) error {
	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service control manager: %w", err)
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(privilege.InternalName)
	if err != nil {
		return fmt.Errorf("open wthr service: %w", err)
	}
	defer service.Close()
	status, err := service.Query()
	if err != nil {
		return err
	}
	target := svc.Stopped
	if start {
		target = svc.Running
	}
	if status.State == target {
		return nil
	}
	if !start {
		if _, err := service.Control(svc.Stop); err != nil && status.State != svc.Stopped {
			return err
		}
	} else if err := service.Start(); err != nil && status.State != svc.Running {
		return err
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		status, err = service.Query()
		if err != nil {
			return err
		}
		if status.State == target {
			return nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("%s service did not reach state %s", privilege.InternalName, target)
}

func validateServiceExecutable(executable string) error {
	manager, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to service control manager: %w", err)
	}
	defer manager.Disconnect()
	service, err := manager.OpenService(privilege.InternalName)
	if err != nil {
		return fmt.Errorf("open %s service: %w", privilege.InternalName, err)
	}
	defer service.Close()
	configuration, err := service.Config()
	if err != nil {
		return fmt.Errorf("read %s service configuration: %w", privilege.InternalName, err)
	}
	command := strings.TrimSpace(configuration.BinaryPathName)
	if strings.HasPrefix(command, "\"") {
		end := strings.IndexByte(command[1:], '"')
		if end < 0 {
			return errors.New("Windows service binary path is malformed")
		}
		command = command[1 : end+1]
	} else if fields := strings.Fields(command); len(fields) > 0 {
		command = fields[0]
	}
	serviceBinary, err := filepath.Abs(command)
	if err != nil {
		return err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(serviceBinary); resolveErr == nil {
		serviceBinary = resolved
	}
	if !strings.EqualFold(filepath.Clean(serviceBinary), filepath.Clean(executable)) {
		return errors.New("current executable does not match the installed Windows service binary")
	}
	return nil
}

func copyWindowsACL(source, destination string) error {
	security := windows.SECURITY_INFORMATION(windows.OWNER_SECURITY_INFORMATION | windows.GROUP_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION)
	sd, err := windows.GetNamedSecurityInfo(source, windows.SE_FILE_OBJECT, security)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	group, _, err := sd.Group()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(destination, windows.SE_FILE_OBJECT, security, owner, group, dacl, nil)
}

func replaceRecord(temp, path string) error {
	tempPtr, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(tempPtr, pathPtr, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

func consumeWindowsAttempt(updateDir, version string) error {
	pendingPath, err := resolvedExecutable()
	if err != nil {
		return err
	}
	data, err := readRegular(pendingPath+".update-pending.json", 16<<10)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Windows pending update record: %w", err)
	}
	var record pendingRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return errors.New("Windows pending update record is invalid")
	}
	if filepath.Clean(record.InstallPath) != pendingPath || record.Attempt == "" {
		return errors.New("Windows pending update record does not match the installed executable")
	}
	if record.AttemptedVersion != version || record.Attempt != version {
		ready, readyErr := readRegular(filepath.Join(updateDir, record.AttemptedVersion+".ready"), 256)
		if readyErr == nil && strings.TrimSpace(string(ready)) == record.AttemptedVersion {
			return nil
		}
		return errors.New("Windows update attempt requires elevated recovery")
	}
	ready, readyErr := readRegular(filepath.Join(updateDir, version+".ready"), 256)
	if readyErr == nil && strings.TrimSpace(string(ready)) == version {
		return nil
	}
	marker := filepath.Join(updateDir, version+".attempt")
	markerBytes, err := readRegular(marker, 256)
	if os.IsNotExist(err) {
		if _, consumedErr := os.Lstat(marker + ".consumed"); consumedErr == nil {
			return errors.New("Windows update attempt already ran and requires elevated recovery")
		}
		return errors.New("Windows update attempt marker is missing")
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(markerBytes)) != version {
		return errors.New("Windows update attempt marker does not match the pending version")
	}
	consumed := marker + ".consumed"
	if err := os.Rename(marker, consumed); err != nil {
		return fmt.Errorf("consume one-shot update marker: %w", err)
	}
	return os.Setenv(attemptEnvironment, version)
}
