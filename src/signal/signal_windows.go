//go:build windows
// +build windows

package signal

import (
	"os"
	"os/exec"

	"github.com/webappsgo/wthr/src/util"
)

var restartProcessExecutable = os.Executable
var restartProcessStart = func(name string, args ...string) error {
	command := exec.Command(name, args...)
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	return command.Start()
}

func platformSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func ignoreReloadSignal() {}

func isShutdownSignal(sig os.Signal) bool {
	return sig == os.Interrupt
}

func handlePlatformSignal(os.Signal, *util.Logger, func()) bool {
	return false
}

func restartProcess() error {
	executable, err := restartProcessExecutable()
	if err != nil {
		return err
	}
	return restartProcessStart(executable, os.Args[1:]...)
}
