//go:build !windows
// +build !windows

package signal

import (
	"errors"
	"os"
	"reflect"
	"runtime"
	"syscall"
	"testing"
)

func TestPlatformSignals(t *testing.T) {
	got := PlatformSignals()
	want := []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT, syscall.SIGUSR1, syscall.SIGUSR2}
	if runtime.GOOS == "linux" {
		want = append(want, sigRTMIN3)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PlatformSignals() = %v, want %v", got, want)
	}
}

func TestShutdownSignalClassification(t *testing.T) {
	for _, sig := range []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT} {
		if !IsShutdownSignal(sig) {
			t.Errorf("IsShutdownSignal(%v) = false, want true", sig)
		}
	}
	if runtime.GOOS == "linux" && !IsShutdownSignal(sigRTMIN3) {
		t.Fatal("IsShutdownSignal(SIGRTMIN+3) = false on Linux")
	}
	if IsShutdownSignal(syscall.SIGUSR1) || IsShutdownSignal(syscall.SIGUSR2) || IsShutdownSignal(syscall.SIGHUP) {
		t.Fatal("maintenance or ignored signal classified as shutdown")
	}
}

func TestHandlePlatformSignal(t *testing.T) {
	if HandlePlatformSignal(syscall.SIGUSR1, nil, nil) {
		t.Fatal("SIGUSR1 requested shutdown")
	}
	called := false
	if HandlePlatformSignal(syscall.SIGUSR2, nil, func() { called = true }) {
		t.Fatal("SIGUSR2 requested shutdown")
	}
	if !called {
		t.Fatal("SIGUSR2 did not invoke status dump callback")
	}
	if HandlePlatformSignal(syscall.SIGHUP, nil, nil) {
		t.Fatal("SIGHUP requested shutdown")
	}
}

func TestRestartProcessUsesCurrentCommand(t *testing.T) {
	originalExecutable, originalExec := restartProcessExecutable, restartProcessExec
	t.Cleanup(func() {
		restartProcessExecutable, restartProcessExec = originalExecutable, originalExec
	})

	args := []string{"wthr", "--serve"}
	oldArgs := os.Args
	os.Args = args
	t.Cleanup(func() { os.Args = oldArgs })

	var gotPath string
	var gotArgs, gotEnv []string
	restartProcessExecutable = func() (string, error) { return "/usr/local/bin/wthr", nil }
	restartProcessExec = func(path string, argv, env []string) error {
		gotPath, gotArgs, gotEnv = path, argv, env
		return nil
	}
	if err := RestartProcess(); err != nil {
		t.Fatalf("RestartProcess() error = %v", err)
	}
	if gotPath != "/usr/local/bin/wthr" || !reflect.DeepEqual(gotArgs, args) || len(gotEnv) == 0 {
		t.Fatalf("restart args = %q %q with %d environment entries", gotPath, gotArgs, len(gotEnv))
	}

	wantErr := errors.New("executable unavailable")
	restartProcessExecutable = func() (string, error) { return "", wantErr }
	if err := RestartProcess(); !errors.Is(err, wantErr) {
		t.Fatalf("RestartProcess() error = %v, want %v", err, wantErr)
	}
}
