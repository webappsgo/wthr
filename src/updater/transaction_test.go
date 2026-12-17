package updater

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestValidReleaseVersion(t *testing.T) {
	for _, version := range []string{"1.2.3", "v1.2.3", "1.2.3-beta", "devel"} {
		if !validReleaseVersion(version) {
			t.Errorf("validReleaseVersion(%q) = false", version)
		}
	}
	for _, version := range []string{"", "../../tmp", "stable", "v1"} {
		if validReleaseVersion(version) {
			t.Errorf("validReleaseVersion(%q) = true", version)
		}
	}
}

func TestIsNewerUsesSemanticVersions(t *testing.T) {
	if !isNewer("v1.3.0", "1.2.9", "1760000000", t.TempDir()) {
		t.Fatal("newer semantic version was rejected")
	}
	if isNewer("v1.2.0", "1.2.9", "1760000000", t.TempDir()) {
		t.Fatal("older semantic version was accepted")
	}
}

func TestIsNewerUsesPublishedTimeForDevelBuild(t *testing.T) {
	dir := t.TempDir()
	newer := time.Unix(1760000001, 0).UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(filepath.Join(dir, "wthr.new.published_at"), []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if !isNewer("devel", "devel", "1760000000", dir) {
		t.Fatal("newer rolling build was rejected")
	}
	older := time.Unix(1759999999, 0).UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(filepath.Join(dir, "wthr.new.published_at"), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if isNewer("devel", "devel", "1760000000", dir) {
		t.Fatal("older rolling build was accepted")
	}
}

func TestMarkReadyWritesVersionMarker(t *testing.T) {
	data := t.TempDir()
	if err := MarkReady(data, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	marker, err := os.ReadFile(filepath.Join(data, "update", "1.2.3.ready"))
	if err != nil {
		t.Fatal(err)
	}
	if string(marker) != "1.2.3\n" {
		t.Fatalf("ready marker = %q", marker)
	}
}

func TestWaitForReadyReturnsWhenCandidateBecomesReady(t *testing.T) {
	checks := 0
	if !waitForReady(time.Second, time.Millisecond, func() bool {
		checks++
		return checks == 3
	}) {
		t.Fatal("waitForReady did not observe candidate readiness")
	}
}

func TestWaitForReadyTimesOutWhenCandidateNeverBecomesReady(t *testing.T) {
	if waitForReady(5*time.Millisecond, time.Millisecond, func() bool { return false }) {
		t.Fatal("waitForReady accepted an unready candidate")
	}
}

func TestWriteEventDeduplicatesAttemptType(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "wthr")
	event := Event{Type: "update.failed", PreviousVersion: "1.2.2", AttemptedVersion: "1.2.3", FailureStage: "checksum", Reason: "checksum mismatch"}
	if err := writeEvent(executable, event); err != nil {
		t.Fatal(err)
	}
	if err := writeEvent(executable, event); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable + ".update-events.json")
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0] != event {
		t.Fatalf("events = %#v, want one %#v", events, event)
	}
}

func TestPendingUpdateEventAcknowledgementLifecycle(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	eventPath := executable + ".update-events.json"
	if _, err := os.Lstat(eventPath); err == nil {
		t.Fatal("unexpected update event sidecar already exists")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(eventPath) })

	dataDir := t.TempDir()
	first := Event{Type: "update.installed", PreviousVersion: "1.2.2", AttemptedVersion: "1.2.3"}
	second := Event{Type: "update.failed", PreviousVersion: "1.2.3", AttemptedVersion: "1.2.4", FailureStage: "checksum"}
	if err := writeEvent(executable, first); err != nil {
		t.Fatal(err)
	}
	if err := writeEvent(executable, second); err != nil {
		t.Fatal(err)
	}
	updateDir := filepath.Join(dataDir, "update")
	if err := os.Mkdir(updateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	acknowledged, err := json.Marshal([]string{eventKey(first)})
	if err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(filepath.Join(updateDir, "events.ack"), acknowledged, 0o600); err != nil {
		t.Fatal(err)
	}
	pending, err := PendingEvents(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0] != second {
		t.Fatalf("pending events = %#v, want only %#v", pending, second)
	}
	if err := AcknowledgeEvents(dataDir); err != nil {
		t.Fatal(err)
	}
	pending, err = PendingEvents(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending events after acknowledgement = %#v, want none", pending)
	}
	clearAcknowledgedEvents(updateDir)
	if _, err := os.Lstat(eventPath); !os.IsNotExist(err) {
		t.Fatalf("acknowledged event sidecar remains: %v", err)
	}
}

func TestRecoverPendingFinalizesReadyCandidate(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	pendingPath := executable + ".update-pending.json"
	previousPath := executable + ".previous"
	eventPath := executable + ".update-events.json"
	for _, path := range []string{pendingPath, previousPath, eventPath} {
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("unexpected updater sidecar already exists: %s", filepath.Base(path))
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
	}

	updateDir := t.TempDir()
	record := pendingRecord{PreviousVersion: "1.2.2", AttemptedVersion: "1.2.3", InstallPath: executable}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pendingPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(previousPath, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(updateDir, "1.2.3.ready"), []byte("1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverPending(updateDir, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{pendingPath, previousPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("finalized updater artifact %s remains: %v", filepath.Base(path), err)
		}
	}
	if _, err := os.Lstat(eventPath); err != nil {
		t.Fatalf("installed event was not written: %v", err)
	}
	events, err := PendingEvents(t.TempDir())
	if err != nil || len(events) != 1 || events[0].Type != "update.installed" {
		t.Fatalf("pending installed events = %#v, %v", events, err)
	}
}

func TestRecoverPendingCleansFinalizedRecord(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	pendingPath := executable + ".update-pending.json"
	previousPath := executable + ".previous"
	eventPath := executable + ".update-events.json"
	for _, path := range []string{pendingPath, previousPath, eventPath} {
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("unexpected updater sidecar already exists: %s", filepath.Base(path))
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		path := path
		t.Cleanup(func() { _ = os.Remove(path) })
	}
	updateDir := t.TempDir()
	record := pendingRecord{PreviousVersion: "1.2.2", AttemptedVersion: "1.2.3", InstallPath: executable, Finalized: true}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pendingPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(previousPath, []byte("previous"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".ready", ".attempt", ".attempt.consumed"} {
		if err := os.WriteFile(filepath.Join(updateDir, "1.2.3"+suffix), []byte("stale"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := recoverPending(updateDir, "1.2.3"); err != nil {
		t.Fatalf("recoverPending() error = %v", err)
	}
	for _, path := range []string{pendingPath, previousPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("finalized updater artifact %s remains: %v", filepath.Base(path), err)
		}
	}
	for _, suffix := range []string{".ready", ".attempt", ".attempt.consumed"} {
		if _, err := os.Lstat(filepath.Join(updateDir, "1.2.3"+suffix)); !os.IsNotExist(err) {
			t.Errorf("finalized attempt artifact %q remains: %v", suffix, err)
		}
	}
	data, err := os.ReadFile(eventPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err := json.Unmarshal(data, &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Type != "update.installed" || events[0].AttemptedVersion != "1.2.3" {
		t.Fatalf("finalized update events = %#v", events)
	}
}

func TestRecoverPendingRollsBackUnreadyCandidate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows recovery is covered by the elevated service integration tests")
	}
	runningExecutable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(t.TempDir(), "wthr")
	currentBinary, err := os.ReadFile(runningExecutable)
	if err != nil {
		t.Fatal(err)
	}
	currentInfo, err := os.Stat(runningExecutable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, currentBinary, currentInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	pendingPath := executable + ".update-pending.json"
	previousPath := executable + ".previous"
	failedPath := executable + ".failed"
	eventPath := executable + ".update-events.json"
	failedVersionPath := executable + ".update-failed-version"
	paths := []string{pendingPath, previousPath, failedPath, eventPath, failedVersionPath}
	for _, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("unexpected updater sidecar already exists: %s", filepath.Base(path))
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		path := path
		t.Cleanup(func() { _ = os.Remove(path) })
	}
	updateDir := t.TempDir()
	if err := os.WriteFile(previousPath, currentBinary, currentInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	record := pendingRecord{PreviousVersion: "1.2.2", AttemptedVersion: "1.2.3", InstallPath: executable}
	encoded, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pendingPath, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverPendingExecutable(executable, updateDir, "1.2.4"); err == nil {
		t.Fatal("recoverPending() accepted an unready candidate")
	}
	if data, err := os.ReadFile(executable); err != nil || string(data) != string(currentBinary) {
		t.Fatalf("restored executable differs from previous binary: err=%v", err)
	}
	for _, path := range []string{pendingPath, previousPath, failedPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("rollback artifact %s remains: %v", filepath.Base(path), err)
		}
	}
	failedVersion, err := os.ReadFile(failedVersionPath)
	if err != nil || string(failedVersion) != "1.2.3\n" {
		t.Fatalf("failed version marker = %q, %v", failedVersion, err)
	}
	eventsData, err := os.ReadFile(eventPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []Event
	if err := json.Unmarshal(eventsData, &events); err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Type != "update.rollback_started" || events[1].Type != "update.rolled_back" {
		t.Fatalf("rollback events = %#v", events)
	}
}

func TestRecoverPendingRejectsInvalidRecord(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	pendingPath := executable + ".update-pending.json"
	if _, err := os.Lstat(pendingPath); err == nil {
		t.Fatal("unexpected updater pending record already exists")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(pendingPath) })
	if err := os.WriteFile(pendingPath, []byte(`{"attempted_version":"1.2.3"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := recoverPending(t.TempDir(), "1.2.3"); err == nil {
		t.Fatal("recoverPending accepted a record without its previous version and install path")
	}
}

func TestApplyStagedRejectsMissingBinaryAndCleansMetadata(t *testing.T) {
	updateDir := t.TempDir()
	for name, value := range map[string]string{
		"wthr.new.version":      "1.2.3",
		"wthr.new.sha256":       "checksum",
		"wthr.new.published_at": time.Now().UTC().Format(time.RFC3339Nano),
	} {
		if err := os.WriteFile(filepath.Join(updateDir, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err := applyStaged(updateDir, "1.2.2", "1760000000")
	if !errors.Is(err, ErrStagedUpdateRejected) {
		t.Fatalf("applyStaged() error = %v, want ErrStagedUpdateRejected", err)
	}
	for _, name := range []string{"wthr.new", "wthr.new.version", "wthr.new.sha256", "wthr.new.published_at"} {
		if _, err := os.Lstat(filepath.Join(updateDir, name)); !os.IsNotExist(err) {
			t.Errorf("rejected staged artifact %q remains: %v", name, err)
		}
	}
}

func TestApplyStagedWithoutUpdateDirectoryIsNoop(t *testing.T) {
	updateDir := filepath.Join(t.TempDir(), "missing-update")
	if err := applyStaged(updateDir, "1.2.2", "1760000000"); err != nil {
		t.Fatalf("applyStaged() error = %v for absent update directory", err)
	}
}

func TestPendingEventsRejectsMalformedAcknowledgement(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	eventPath := executable + ".update-events.json"
	if _, err := os.Lstat(eventPath); err == nil {
		t.Fatal("unexpected update event sidecar already exists")
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(eventPath) })
	if err := writeEvent(executable, Event{Type: "update.failed", AttemptedVersion: "1.2.3"}); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	ackDir := filepath.Join(dataDir, "update")
	if err := os.Mkdir(ackDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ackDir, "events.ack"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := PendingEvents(dataDir); err == nil {
		t.Fatal("PendingEvents accepted malformed acknowledgement JSON")
	}
	clearAcknowledgedEvents(ackDir)
	if _, err := os.Stat(eventPath); err != nil {
		t.Fatalf("malformed acknowledgement removed pending event: %v", err)
	}
}

func TestFailedVersionRejectsInvalidRelease(t *testing.T) {
	executable := filepath.Join(t.TempDir(), "wthr")
	if err := writeFailedVersion(executable, "../../outside"); err == nil {
		t.Fatal("invalid failed version was accepted")
	}
	if err := writeFailedVersion(executable, "1.2.3"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(executable + ".update-failed-version")
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "1.2.3\n" {
		t.Fatalf("failed version marker = %q", data)
	}
}

func TestFailedVersionReadsBoundedMarkerAndHandlesAbsence(t *testing.T) {
	executable, err := resolvedExecutable()
	if err != nil {
		t.Fatal(err)
	}
	marker := executable + ".update-failed-version"
	t.Cleanup(func() { _ = os.Remove(marker) })
	if got, err := FailedVersion(); err != nil || got != "" {
		t.Fatalf("missing failed-version marker = %q, %v; want empty, nil", got, err)
	}
	if err := os.WriteFile(marker, []byte(" 1.2.3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := FailedVersion(); err != nil || got != "1.2.3" {
		t.Fatalf("failed-version marker = %q, %v; want 1.2.3, nil", got, err)
	}
	if err := os.WriteFile(marker, make([]byte, 257), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := FailedVersion(); err == nil {
		t.Fatal("oversized failed-version marker was accepted")
	}
}

func TestUpdaterFilesystemHelpers(t *testing.T) {
	t.Run("read bounded regular file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "record")
		if err := os.WriteFile(path, []byte("record"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := readRegular(path, 6)
		if err != nil || string(got) != "record" {
			t.Fatalf("readRegular() = %q, %v", got, err)
		}
		if _, err := readRegular(path, 5); err == nil {
			t.Fatal("readRegular accepted an oversized file")
		}
		if _, err := readRegular(filepath.Join(filepath.Dir(path), "missing"), 10); !os.IsNotExist(err) {
			t.Fatalf("readRegular missing error = %v, want not-exist", err)
		}
		link := filepath.Join(filepath.Dir(path), "link")
		if err := os.Symlink(path, link); err != nil {
			t.Fatal(err)
		}
		if _, err := readRegular(link, 10); err == nil {
			t.Fatal("readRegular followed a symbolic link")
		}
		if _, err := readRegular(filepath.Dir(path), 10); err == nil {
			t.Fatal("readRegular accepted a directory")
		}
	})

	t.Run("atomic write replaces and applies mode", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "record")
		if err := atomicWrite(path, []byte("first"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := atomicWrite(path, []byte("second"), 0o640); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "second" {
			t.Fatalf("atomicWrite() contents = %q, %v", data, err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Fatalf("atomicWrite() mode = %o, want 640", info.Mode().Perm())
		}
	})

	t.Run("reject staged update removes every staged artifact", func(t *testing.T) {
		updateDir := t.TempDir()
		staged := []string{"wthr.new", "wthr.new.sha256", "wthr.new.version", "wthr.new.published_at"}
		for _, name := range staged {
			if err := os.WriteFile(filepath.Join(updateDir, name), []byte("staged"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := rejectStaged(updateDir, errors.New("invalid update"))
		if !errors.Is(err, ErrStagedUpdateRejected) {
			t.Fatalf("rejectStaged() error = %v, want ErrStagedUpdateRejected", err)
		}
		for _, name := range staged {
			if _, err := os.Lstat(filepath.Join(updateDir, name)); !os.IsNotExist(err) {
				t.Errorf("staged artifact %q remains: %v", name, err)
			}
		}
	})
}

func TestUpdaterStartupAndVersionEdges(t *testing.T) {
	t.Setenv(attemptEnvironment, "")
	if err := Startup("", "1.2.3", "", true); err == nil {
		t.Fatal("Startup accepted an empty data directory")
	}
	if err := Startup(t.TempDir(), " ", "", true); err == nil {
		t.Fatal("Startup accepted an empty version")
	}
	if err := Startup(t.TempDir(), "1.2.3", "", false); err != nil {
		t.Fatalf("unprivileged Startup without a staged attempt: %v", err)
	}
	if err := MarkReady("", "1.2.3"); err == nil {
		t.Fatal("MarkReady accepted an empty data directory")
	}
	if err := MarkReady(t.TempDir(), " "); err == nil {
		t.Fatal("MarkReady accepted an empty version")
	}

	if validReleaseVersion("1.2") || validReleaseVersion("1.2.3/../../x") {
		t.Fatal("validReleaseVersion accepted a malformed or path-like version")
	}
	if !isNewer("devel", "1.2.3", "", t.TempDir()) {
		t.Fatal("devel release was not considered newer than a released build")
	}
	if isNewer("1.2.4", "devel", "invalid", t.TempDir()) {
		t.Fatal("released version replaced a devel build")
	}
	if isNewer("devel", "devel", "invalid", t.TempDir()) {
		t.Fatal("devel update accepted an invalid build epoch")
	}
	if versionFromBinary(" v1.2.3\n") != "v1.2.3" {
		t.Fatal("versionFromBinary did not trim surrounding whitespace")
	}
}

func TestBinaryAssetNameUsesPlatform(t *testing.T) {
	want := "wthr-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		want += ".exe"
	}
	if got := binaryAssetName(); got != want {
		t.Fatalf("binaryAssetName() = %q, want %q", got, want)
	}
}
