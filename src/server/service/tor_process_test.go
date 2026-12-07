package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWaitTorControlPortAcceptsLateCompleteLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control_port")
	if err := os.WriteFile(path, []byte("PORT=127.0.0.1:"), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(5 * time.Second)
		_ = os.WriteFile(path, []byte("PORT=127.0.0.1:12345\n"), 0o600)
	}()

	started := time.Now()
	address, err := waitTorControlPort(context.Background(), &torRuntime{}, path, 6*time.Second)
	if err != nil {
		t.Fatalf("waitTorControlPort() error = %v", err)
	}
	if address != "127.0.0.1:12345" {
		t.Fatalf("control address = %q, want 127.0.0.1:12345", address)
	}
	if elapsed := time.Since(started); elapsed < 5*time.Second {
		t.Fatalf("partial control file was accepted after %s", elapsed)
	}
}

func TestWaitTorControlPortStopsWhenChildExits(t *testing.T) {
	runtime := &torRuntime{processDone: make(chan error, 1)}
	runtime.processDone <- errors.New("fixture exit")
	close(runtime.processDone)

	started := time.Now()
	_, err := waitTorControlPort(context.Background(), runtime, filepath.Join(t.TempDir(), "missing"), time.Minute)
	if err == nil {
		t.Fatal("waitTorControlPort() succeeded after the Tor child exited")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("child exit took %s to detect", elapsed)
	}
}

func TestRemoveStaleTorControlPort(t *testing.T) {
	path := filepath.Join(t.TempDir(), "control_port")
	if err := os.WriteFile(path, []byte("PORT=127.0.0.1:19051\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := removeStaleTorControlPort(path); err != nil {
		t.Fatalf("removeStaleTorControlPort() error = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale control file still exists, stat error = %v", err)
	}
}

func TestTorCookieAuthRetryRecognition(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{name: "control rejected cookie", err: errors.New("515 Authentication failed"), want: true},
		{name: "safe cookie mismatch", err: errors.New("invalid ServerHash: mismatch"), want: true},
		{name: "unrelated control error", err: errors.New("connection refused"), want: false},
		{name: "nil error", want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRetryTorCookieAuth(tc.err); got != tc.want {
				t.Fatalf("shouldRetryTorCookieAuth() = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestTorCookieAuthRetryRunsOnlyOnce(t *testing.T) {
	resetCalls := 0
	retryCalls := 0
	runtime, err, retried := retryTorAfterCookieFailure(
		errors.New("515 Authentication failed"),
		true,
		func() error {
			resetCalls++
			return nil
		},
		func() (*torRuntime, error) {
			retryCalls++
			return &torRuntime{}, nil
		},
	)
	if err != nil || !retried || runtime == nil || resetCalls != 1 || retryCalls != 1 {
		t.Fatalf("retry result runtime=%v err=%v retried=%t reset=%d start=%d", runtime, err, retried, resetCalls, retryCalls)
	}
	_, _, retried = retryTorAfterCookieFailure(errors.New("515 Authentication failed"), false, func() error {
		resetCalls++
		return nil
	}, func() (*torRuntime, error) {
		retryCalls++
		return &torRuntime{}, nil
	})
	if retried || resetCalls != 1 || retryCalls != 1 {
		t.Fatal("cookie authentication retry exceeded its one-retry budget")
	}
}

func TestTorDataDirectoryLockFailureClassification(t *testing.T) {
	if !torDataDirectoryLockFailure(errors.New("Tor data directory is already running")) {
		t.Fatal("expected a data-directory conflict to be recognized")
	}
	if torDataDirectoryLockFailure(errors.New("control port could not bind")) {
		t.Fatal("control port conflicts must not trigger stale-process termination")
	}
}

func TestTorProcessArgsMatchRequiresTorrcPath(t *testing.T) {
	valid := [][]byte{[]byte("/usr/bin/tor"), []byte("-f"), []byte("/etc/wthr/tor/torrc")}
	wrongBinary := [][]byte{[]byte("/usr/bin/other"), []byte("-f"), []byte("/etc/wthr/tor/torrc")}
	wrongConfig := [][]byte{[]byte("/usr/bin/tor"), []byte("-f"), []byte("/etc/tor/torrc")}
	if !torProcessArgsMatch(valid, "/usr/bin/tor", "/etc/wthr/tor/torrc") {
		t.Fatal("expected the app-owned Tor invocation to match")
	}
	if torProcessArgsMatch(wrongBinary, "/usr/bin/tor", "/etc/wthr/tor/torrc") {
		t.Fatal("a different executable must not be treated as app-owned Tor")
	}
	if torProcessArgsMatch(wrongConfig, "/usr/bin/tor", "/etc/wthr/tor/torrc") {
		t.Fatal("a different torrc must not be treated as app-owned Tor")
	}
}

func TestTorOwnerProcessAliveForCurrentTest(t *testing.T) {
	if !torOwnerProcessAlive(os.Getpid()) {
		t.Fatal("the current server process must not be treated as a stale Tor owner")
	}
}

func TestTorProcessChildHelper(t *testing.T) {
	if os.Getenv("WTHR_TOR_TEST_CHILD") != "1" {
		return
	}
	for {
		time.Sleep(time.Hour)
	}
}

func TestTorRuntimeCloseStopsChild(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestTorProcessChildHelper$")
	cmd.Env = append(os.Environ(), "WTHR_TOR_TEST_CHILD=1")
	cmd.SysProcAttr = torProcessAttributes()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child process: %v", err)
	}
	runtime := &torRuntime{
		cmd:          cmd,
		processDone:  make(chan error, 1),
		shutdownWait: 100 * time.Millisecond,
		termWait:     time.Second,
	}
	waitDone := make(chan struct{})
	go func() {
		runtime.processDone <- cmd.Wait()
		close(runtime.processDone)
		close(waitDone)
	}()
	if err := runtime.close(); err != nil {
		t.Fatalf("runtime close: %v", err)
	}
	select {
	case <-waitDone:
		if cmd.ProcessState == nil || cmd.ProcessState.Success() {
			t.Fatal("Tor child process exited successfully after termination")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Tor child process remained after runtime close")
	}
}
