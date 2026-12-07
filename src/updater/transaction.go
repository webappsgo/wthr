package updater

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/privilege"
	"golang.org/x/mod/semver"
)

const (
	attemptEnvironment = "WTHR_UPDATE_ATTEMPT"
	readinessTimeout   = 60 * time.Second
	updateBaseURL      = "https://api.github.com/repos/webappsgo/wthr/releases/tags/"
)

var ErrStagedUpdateRejected = errors.New("staged update was rejected")

type pendingRecord struct {
	PreviousVersion  string `json:"previous_version"`
	AttemptedVersion string `json:"attempted_version"`
	InstallPath      string `json:"install_path"`
	FailureStage     string `json:"failure_stage,omitempty"`
	Reason           string `json:"reason,omitempty"`
	Attempt          string `json:"attempt,omitempty"`
	Finalized        bool   `json:"finalized,omitempty"`
}

type Event struct {
	Type             string `json:"type"`
	PreviousVersion  string `json:"previous_version,omitempty"`
	AttemptedVersion string `json:"attempted_version,omitempty"`
	FailureStage     string `json:"failure_stage,omitempty"`
	Reason           string `json:"reason,omitempty"`
}

func PendingEvents(dataDir string) ([]Event, error) {
	executable, err := resolvedExecutable()
	if err != nil {
		return nil, err
	}
	data, err := readRegular(executable+".update-events.json", 32<<10)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		return nil, err
	}
	ack, ackErr := readRegular(filepath.Join(dataDir, "update", "events.ack"), 4<<10)
	if ackErr != nil && !os.IsNotExist(ackErr) {
		return nil, ackErr
	}
	if ackErr == nil {
		var keys []string
		if err := json.Unmarshal(ack, &keys); err != nil {
			return nil, err
		}
		delivered := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			delivered[key] = struct{}{}
		}
		pending := events[:0]
		for _, event := range events {
			if _, exists := delivered[eventKey(event)]; !exists {
				pending = append(pending, event)
			}
		}
		events = pending
	}
	return events, nil
}

func AcknowledgeEvents(dataDir string) error {
	executable, err := resolvedExecutable()
	if err != nil {
		return err
	}
	data, err := readRegular(executable+".update-events.json", 32<<10)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	ackPath := filepath.Join(dataDir, "update", "events.ack")
	if err := os.MkdirAll(filepath.Dir(ackPath), 0o700); err != nil {
		return err
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		return err
	}
	keys := make([]string, 0, len(events))
	for _, event := range events {
		keys = append(keys, eventKey(event))
	}
	ack, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	return atomicWrite(ackPath, ack, 0o600)
}

func eventKey(event Event) string { return event.Type + "\x00" + event.AttemptedVersion }

func FailedVersion() (string, error) {
	executable, err := resolvedExecutable()
	if err != nil {
		return "", err
	}
	data, err := readRegular(executable+".update-failed-version", 256)
	if os.IsNotExist(err) {
		return "", nil
	}
	return strings.TrimSpace(string(data)), err
}

func writeEvent(executable string, event Event) error {
	path := executable + ".update-events.json"
	events := []Event{}
	if data, err := readRegular(path, 32<<10); err == nil {
		if err := json.Unmarshal(data, &events); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	for _, old := range events {
		if old.Type == event.Type && old.AttemptedVersion == event.AttemptedVersion {
			return nil
		}
	}
	if len(events) >= 32 {
		events = events[len(events)-31:]
	}
	events = append(events, event)
	data, err := json.Marshal(events)
	if err != nil {
		return err
	}
	return atomicWrite(path, data, 0o644)
}

func writeFailedVersion(executable, version string) error {
	if !validReleaseVersion(version) {
		return errors.New("invalid failed update version")
	}
	return atomicWrite(executable+".update-failed-version", []byte(version+"\n"), 0o644)
}

func clearAcknowledgedEvents(updateDir string) {
	executable, err := resolvedExecutable()
	if err != nil {
		return
	}
	path := executable + ".update-events.json"
	data, err := readRegular(path, 32<<10)
	if err != nil {
		return
	}
	ack, err := readRegular(filepath.Join(updateDir, "events.ack"), 4<<10)
	if err != nil {
		return
	}
	var events []Event
	var keys []string
	if json.Unmarshal(data, &events) != nil || json.Unmarshal(ack, &keys) != nil {
		return
	}
	delivered := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		delivered[key] = struct{}{}
	}
	pending := events[:0]
	for _, event := range events {
		if _, exists := delivered[eventKey(event)]; !exists {
			pending = append(pending, event)
		}
	}
	if len(pending) == 0 {
		_ = os.Remove(path)
	} else if remaining, marshalErr := json.Marshal(pending); marshalErr == nil {
		_ = atomicWrite(path, remaining, 0o644)
	}
	_ = os.Remove(filepath.Join(updateDir, "events.ack"))
}

var watchdogOnce sync.Once

// Startup handles the staged update transaction before ordinary startup work.
// The caller invokes it before dropping privileges when elevated and for every
// candidate process so the attempt watchdog also works after a privilege drop.
func Startup(dataDir, version, buildEpoch string, elevated bool) error {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(version) == "" {
		return errors.New("update startup requires a data directory and version")
	}
	updateDir := filepath.Join(dataDir, "update")
	if !elevated {
		if runtime.GOOS == "windows" {
			if err := consumeWindowsAttempt(updateDir, version); err != nil {
				return err
			}
		}
		return startCandidateWatchdog(updateDir, version)
	}
	if runtime.GOOS == "windows" {
		executable, err := resolvedExecutable()
		if err != nil {
			return err
		}
		if err := validateServiceExecutable(executable); err != nil {
			return err
		}
	}
	if os.Getenv(attemptEnvironment) == version {
		return startCandidateWatchdog(updateDir, version)
	}
	if elevated {
		clearAcknowledgedEvents(updateDir)
	}
	if err := recoverPending(updateDir, version); err != nil {
		return err
	}
	return applyStaged(updateDir, version, buildEpoch)
}

// MarkReady records the candidate's first successful local readiness check.
func MarkReady(dataDir, version string) error {
	if strings.TrimSpace(dataDir) == "" || strings.TrimSpace(version) == "" {
		return errors.New("update readiness requires a data directory and version")
	}
	updateDir := filepath.Join(dataDir, "update")
	if err := os.MkdirAll(updateDir, 0o700); err != nil {
		return fmt.Errorf("create update readiness directory: %w", err)
	}
	if err := atomicWrite(filepath.Join(updateDir, version+".ready"), []byte(version+"\n"), 0o600); err != nil {
		return fmt.Errorf("write update readiness marker: %w", err)
	}
	return nil
}

func waitForReady(timeout, interval time.Duration, ready func() bool) bool {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if ready() {
			return true
		}
		select {
		case <-deadline.C:
			return ready()
		case <-ticker.C:
		}
	}
}

func startCandidateWatchdog(updateDir, version string) error {
	if os.Getenv(attemptEnvironment) != version {
		return nil
	}
	watchdogOnce.Do(func() {
		go func() {
			timer := time.NewTimer(readinessTimeout)
			defer timer.Stop()
			<-timer.C
			ready, err := readRegular(filepath.Join(updateDir, version+".ready"), 256)
			if err == nil && strings.TrimSpace(string(ready)) == version {
				return
			}
			fmt.Fprintln(os.Stderr, "staged update did not become ready within 60 seconds")
			os.Exit(1)
		}()
	})
	return nil
}

func recoverPending(updateDir, version string) error {
	executable, err := resolvedExecutable()
	if err != nil {
		return err
	}
	return recoverPendingExecutable(executable, updateDir, version)
}

func recoverPendingExecutable(executable, updateDir, version string) error {
	pendingPath := executable + ".update-pending.json"
	data, err := readRegular(pendingPath, 16<<10)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read pending update record: %w", err)
	}
	var record pendingRecord
	if err := json.Unmarshal(data, &record); err != nil || record.AttemptedVersion == "" || record.PreviousVersion == "" || filepath.Clean(record.InstallPath) != executable {
		return errors.New("pending update record is invalid; manual recovery is required")
	}
	if record.Finalized {
		if err := writeEvent(executable, Event{Type: "update.installed", PreviousVersion: record.PreviousVersion, AttemptedVersion: record.AttemptedVersion}); err != nil {
			return err
		}
		if err := os.Remove(executable + ".previous"); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("finish update cleanup: %w", err)
		}
		if err := os.Remove(pendingPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove finalized update record: %w", err)
		}
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".ready"))
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt"))
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt.consumed"))
		return nil
	}
	ready, readyErr := readRegular(filepath.Join(updateDir, record.AttemptedVersion+".ready"), 256)
	if readyErr == nil && strings.TrimSpace(string(ready)) == record.AttemptedVersion && version == record.AttemptedVersion {
		if err := writeEvent(executable, Event{Type: "update.installed", PreviousVersion: record.PreviousVersion, AttemptedVersion: record.AttemptedVersion}); err != nil {
			return err
		}
		record.Finalized = true
		encoded, err := json.Marshal(record)
		if err != nil {
			return err
		}
		if err := atomicWrite(pendingPath, encoded, 0o600); err != nil {
			return fmt.Errorf("finalize pending update record: %w", err)
		}
		if err := os.Remove(executable + ".previous"); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove finalized update backup: %w", err)
		}
		if err := os.Remove(pendingPath); err != nil {
			return fmt.Errorf("remove finalized update record: %w", err)
		}
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".ready"))
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt"))
		_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt.consumed"))
		return nil
	}
	if err := beginRollback(executable); err != nil {
		return fmt.Errorf("stop service for update rollback: %w", err)
	}
	if err := writeEvent(executable, Event{Type: "update.rollback_started", PreviousVersion: record.PreviousVersion, AttemptedVersion: record.AttemptedVersion, FailureStage: "readiness", Reason: "candidate did not write a matching ready marker"}); err != nil {
		return err
	}
	if err := restorePrevious(executable); err != nil {
		return fmt.Errorf("pending update rollback failed; manual recovery is required: %w", err)
	}
	if err := writeEvent(executable, Event{Type: "update.rolled_back", PreviousVersion: record.PreviousVersion, AttemptedVersion: record.AttemptedVersion, FailureStage: "readiness", Reason: "candidate did not write a matching ready marker"}); err != nil {
		return err
	}
	_ = os.Remove(pendingPath)
	_ = os.Remove(executable + ".failed")
	_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".ready"))
	_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt"))
	_ = os.Remove(filepath.Join(updateDir, record.AttemptedVersion+".attempt.consumed"))
	_ = writeFailedVersion(executable, record.AttemptedVersion)
	if err := finishRollback(executable); err != nil {
		return fmt.Errorf("restart service after update rollback: %w", err)
	}
	return fmt.Errorf("staged update %s failed readiness; restored %s; restart required", record.AttemptedVersion, record.PreviousVersion)
}

func applyStaged(updateDir, currentVersion, buildEpoch string) error {
	if _, err := os.Lstat(updateDir); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	executable, err := resolvedExecutable()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(executable + ".update-pending.json"); err == nil {
		return errors.New("a prior staged update is still pending")
	} else if !os.IsNotExist(err) {
		return err
	}
	serviceUID := -1
	if runtime.GOOS != "windows" {
		account, err := privilege.LookupAccount(privilege.InternalName)
		if err != nil {
			return rejectStaged(updateDir, fmt.Errorf("resolve service account: %w", err))
		}
		serviceUID = account.UID
	}
	stagedPath := filepath.Join(updateDir, "wthr.new")
	staged, err := openStaged(stagedPath, serviceUID)
	if err != nil {
		return rejectStaged(updateDir, fmt.Errorf("validate staged update: %w", err))
	}
	defer func() { _ = staged.Close() }()
	versionBytes, err := readRegular(filepath.Join(updateDir, "wthr.new.version"), 256)
	if err != nil {
		return rejectStaged(updateDir, fmt.Errorf("read staged update version: %w", err))
	}
	newVersion := strings.TrimSpace(string(versionBytes))
	if !validReleaseVersion(newVersion) || !isNewer(newVersion, currentVersion, buildEpoch, updateDir) {
		return rejectStaged(updateDir, errors.New("staged update version is invalid or is not newer than the running version"))
	}
	if failedBytes, failedErr := readRegular(executable+".update-failed-version", 256); failedErr == nil && strings.TrimSpace(string(failedBytes)) == newVersion {
		return rejectStaged(updateDir, errors.New("this release previously failed and is suppressed until a newer release is published"))
	}
	if _, err := os.Lstat(filepath.Join(updateDir, newVersion+".ready")); err == nil {
		if err := os.Remove(filepath.Join(updateDir, newVersion+".ready")); err != nil {
			return rejectStaged(updateDir, fmt.Errorf("clear stale update readiness marker: %w", err))
		}
	} else if !os.IsNotExist(err) {
		return rejectStaged(updateDir, err)
	}
	for _, suffix := range []string{".attempt", ".attempt.consumed"} {
		if err := os.Remove(filepath.Join(updateDir, newVersion+suffix)); err != nil && !os.IsNotExist(err) {
			return rejectStaged(updateDir, err)
		}
	}
	digest, err := officialDigest(newVersion, binaryAssetName())
	if err != nil {
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "checksum", Reason: "official release checksum could not be verified"})
		return rejectStaged(updateDir, fmt.Errorf("fetch official update checksum: %w", err))
	}
	tmp, err := os.CreateTemp(filepath.Dir(executable), ".wthr-update-*")
	if err != nil {
		return rejectStaged(updateDir, fmt.Errorf("create protected update copy: %w", err))
	}
	protectedPath := tmp.Name()
	defer func() { _ = os.Remove(protectedPath) }()
	if err := tmp.Chmod(0o700); err != nil {
		_ = tmp.Close()
		return rejectStaged(updateDir, err)
	}
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), staged); err != nil {
		_ = tmp.Close()
		return rejectStaged(updateDir, fmt.Errorf("copy staged update: %w", err))
	}
	got := hex.EncodeToString(hasher.Sum(nil))
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size || subtle.ConstantTimeCompare(hasher.Sum(nil), want) != 1 {
		_ = tmp.Close()
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "checksum", Reason: "staged binary did not match the official checksum"})
		return rejectStaged(updateDir, errors.New("staged update checksum does not match the official release"))
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return rejectStaged(updateDir, fmt.Errorf("sync protected update copy: %w", err))
	}
	if err := tmp.Close(); err != nil {
		return rejectStaged(updateDir, fmt.Errorf("close protected update copy: %w", err))
	}
	if got == "" {
		return rejectStaged(updateDir, errors.New("protected update checksum is empty"))
	}
	currentInfo, err := os.Stat(executable)
	if err != nil || !currentInfo.Mode().IsRegular() {
		return rejectStaged(updateDir, errors.New("installed executable is not a regular file"))
	}
	previous := versionFromBinary(currentVersion)
	record := pendingRecord{PreviousVersion: previous, AttemptedVersion: newVersion, InstallPath: executable}
	if runtime.GOOS == "windows" {
		record.Attempt = newVersion
		if err := atomicWrite(filepath.Join(updateDir, newVersion+".attempt"), []byte(newVersion+"\n"), 0o600); err != nil {
			return fmt.Errorf("write one-shot update attempt marker: %w", err)
		}
		if err := stopWindowsService(); err != nil {
			_ = os.Remove(filepath.Join(updateDir, newVersion+".attempt"))
			return rejectStaged(updateDir, fmt.Errorf("stop Windows service: %w", err))
		}
	}
	if err := preserveCurrent(executable); err != nil {
		if runtime.GOOS == "windows" {
			_ = startWindowsService()
			_ = os.Remove(filepath.Join(updateDir, newVersion+".attempt"))
		}
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "replace", Reason: "could not preserve the current binary"})
		return rejectStaged(updateDir, fmt.Errorf("preserve current binary: %w", err))
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	if err := atomicWrite(executable+".update-pending.json", encoded, 0o600); err != nil {
		_ = restorePrevious(executable)
		if runtime.GOOS == "windows" {
			_ = startWindowsService()
		}
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "replace", Reason: "could not write the protected pending update record"})
		return rejectStaged(updateDir, fmt.Errorf("write pending update record: %w", err))
	}
	if err := replaceProtected(executable, protectedPath, currentInfo.Mode().Perm()); err != nil {
		_ = restorePrevious(executable)
		_ = os.Remove(executable + ".update-pending.json")
		if runtime.GOOS == "windows" {
			_ = startWindowsService()
		}
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "replace", Reason: "atomic binary replacement failed"})
		return rejectStaged(updateDir, fmt.Errorf("replace installed binary: %w", err))
	}
	_ = os.Remove(stagedPath)
	_ = os.Remove(filepath.Join(updateDir, "wthr.new.sha256"))
	_ = os.Remove(filepath.Join(updateDir, "wthr.new.version"))
	if runtime.GOOS == "windows" {
		return startWindowsService()
	}
	env := append(os.Environ(), attemptEnvironment+"="+newVersion)
	if err := syscallExec(executable, os.Args, env); err != nil {
		if rollbackErr := restorePrevious(executable); rollbackErr != nil {
			return fmt.Errorf("re-execute candidate failed: %v; rollback failed: %w", err, rollbackErr)
		}
		_ = os.Remove(executable + ".update-pending.json")
		_ = writeFailedVersion(executable, newVersion)
		_ = writeEvent(executable, Event{Type: "update.failed", PreviousVersion: currentVersion, AttemptedVersion: newVersion, FailureStage: "restart", Reason: "candidate process could not be started"})
		return rejectStaged(updateDir, fmt.Errorf("re-execute candidate: %w", err))
	}
	return nil
}

func rejectStaged(updateDir string, cause error) error {
	for _, name := range []string{"wthr.new", "wthr.new.sha256", "wthr.new.version", "wthr.new.published_at"} {
		if err := os.Remove(filepath.Join(updateDir, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("%w: %v; failed to discard staged %s: %v", ErrStagedUpdateRejected, cause, name, err)
		}
	}
	return fmt.Errorf("%w: %v", ErrStagedUpdateRejected, cause)
}

func officialDigest(version, asset string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, updateBaseURL+version, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release metadata returned HTTP %d", resp.StatusCode)
	}
	var release struct {
		TagName string                                      `json:"tag_name"`
		Assets  []struct{ Name, BrowserDownloadURL string } `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return "", err
	}
	if release.TagName != version {
		return "", errors.New("release metadata tag does not match the staged version")
	}
	var checksumURL string
	for _, item := range release.Assets {
		if item.Name == "sha256.txt" {
			checksumURL = item.BrowserDownloadURL
			break
		}
	}
	if !strings.HasPrefix(checksumURL, "https://github.com/webappsgo/wthr/releases/download/") {
		return "", errors.New("release checksum URL is not official HTTPS")
	}
	ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, checksumURL, nil)
	if err != nil {
		return "", err
	}
	resp, err = (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release checksum returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return "", err
	}
	if len(body) > 1<<20 {
		return "", errors.New("release checksum exceeds size limit")
	}
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == asset {
			if len(fields[0]) != sha256.Size*2 {
				break
			}
			if _, err := hex.DecodeString(fields[0]); err == nil {
				return strings.ToLower(fields[0]), nil
			}
		}
	}
	return "", errors.New("official checksum does not contain the platform binary")
}

func validReleaseVersion(v string) bool {
	if v == "devel" {
		return true
	}
	version := strings.TrimPrefix(v, "v")
	if strings.Count(strings.SplitN(version, "-", 2)[0], ".") != 2 {
		return false
	}
	return semver.IsValid("v" + version)
}

func isNewer(next, current, buildEpoch, updateDir string) bool {
	if current == "devel" {
		publishedBytes, err := readRegular(filepath.Join(updateDir, "wthr.new.published_at"), 256)
		if err != nil {
			return false
		}
		publishedAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(publishedBytes)))
		if err != nil {
			return false
		}
		epoch, err := strconv.ParseInt(buildEpoch, 10, 64)
		if err != nil || epoch <= 0 {
			return false
		}
		return publishedAt.Unix() > epoch
	}
	if next == "devel" {
		return true
	}
	return semver.Compare("v"+strings.TrimPrefix(next, "v"), "v"+strings.TrimPrefix(current, "v")) > 0
}

func versionFromBinary(version string) string { return strings.TrimSpace(version) }

func binaryAssetName() string {
	name := "wthr-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

func resolvedExecutable() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	return filepath.Abs(path)
}

func readRegular(path string, max int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > max {
		return nil, errors.New("file is not a bounded regular file")
	}
	return os.ReadFile(path)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	file, err := os.CreateTemp(dir, ".wthr-update-record-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() { _ = os.Remove(temp) }()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := replaceRecord(temp, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
