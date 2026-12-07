//go:build !windows

package service

import (
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"testing"
	"time"
)

func TestTorProcessKillBackstopHelper(t *testing.T) {
	if os.Getenv("WTHR_TOR_TEST_KILL_BACKSTOP") != "1" {
		return
	}
	signal.Ignore(syscall.SIGTERM)
	for {
		time.Sleep(time.Hour)
	}
}

func TestTorRuntimeUsesKillBackstop(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestTorProcessKillBackstopHelper$")
	cmd.Env = append(os.Environ(), "WTHR_TOR_TEST_KILL_BACKSTOP=1")
	cmd.SysProcAttr = torProcessAttributes()
	if err := cmd.Start(); err != nil {
		t.Fatalf("start child process: %v", err)
	}
	runtime := &torRuntime{
		cmd:          cmd,
		processDone:  make(chan error, 1),
		shutdownWait: 100 * time.Millisecond,
		termWait:     100 * time.Millisecond,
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
			t.Fatal("Tor child process exited successfully after kill backstop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Tor child process remained after kill backstop")
	}
}
