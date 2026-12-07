//go:build windows
// +build windows

package signal

import (
	"os"
	"reflect"
	"testing"
)

func TestWindowsRegistersOnlyInterrupt(t *testing.T) {
	if got := PlatformSignals(); !reflect.DeepEqual(got, []os.Signal{os.Interrupt}) {
		t.Fatalf("PlatformSignals() = %v, want only os.Interrupt", got)
	}
	if !IsShutdownSignal(os.Interrupt) {
		t.Fatal("os.Interrupt must request shutdown")
	}
}

func TestWindowsRestartStartsFreshProcess(t *testing.T) {
	originalExecutable, originalStart := restartProcessExecutable, restartProcessStart
	t.Cleanup(func() {
		restartProcessExecutable, restartProcessStart = originalExecutable, originalStart
	})

	oldArgs := os.Args
	os.Args = []string{"wthr.exe", "--serve", "--debug"}
	t.Cleanup(func() { os.Args = oldArgs })

	var gotName string
	var gotArgs []string
	restartProcessExecutable = func() (string, error) { return "C:\\wthr.exe", nil }
	restartProcessStart = func(name string, args ...string) error {
		gotName, gotArgs = name, args
		return nil
	}
	if err := RestartProcess(); err != nil {
		t.Fatalf("RestartProcess() error = %v", err)
	}
	if gotName != "C:\\wthr.exe" || !reflect.DeepEqual(gotArgs, []string{"--serve", "--debug"}) {
		t.Fatalf("started %q %q", gotName, gotArgs)
	}
}
