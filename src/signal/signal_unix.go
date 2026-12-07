//go:build !windows
// +build !windows

package signal

import (
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/webappsgo/wthr/src/util"
)

const sigRTMIN3 = syscall.Signal(37)

var restartProcessExecutable = os.Executable
var restartProcessExec = syscall.Exec

func platformSignals() []os.Signal {
	signals := []os.Signal{
		syscall.SIGTERM,
		syscall.SIGINT,
		syscall.SIGQUIT,
		syscall.SIGUSR1,
		syscall.SIGUSR2,
	}
	if runtime.GOOS == "linux" {
		signals = append(signals, sigRTMIN3)
	}
	return signals
}

func ignoreReloadSignal() {
	signal.Ignore(syscall.SIGHUP)
}

func isShutdownSignal(sig os.Signal) bool {
	switch sig {
	case syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT:
		return true
	case sigRTMIN3:
		return runtime.GOOS == "linux"
	default:
		return false
	}
}

func handlePlatformSignal(sig os.Signal, appLogger *util.Logger, dumpStatus func()) bool {
	switch sig {
	case syscall.SIGUSR1:
		if appLogger == nil {
			log.Println("WARNING: Cannot reopen log files: logger is unavailable")
			return false
		}
		if err := appLogger.RotateLogs(); err != nil {
			log.Printf("WARNING: Failed to rotate log files: %v", err)
		} else {
			log.Println("INFO: Log files reopened")
		}
	case syscall.SIGUSR2:
		log.Println("INFO: Received SIGUSR2, dumping status...")
		if dumpStatus == nil {
			log.Println("WARNING: Status dump is unavailable")
		} else {
			dumpStatus()
		}
	case sigRTMIN3:
		if runtime.GOOS == "linux" {
			log.Println("INFO: Received SIGRTMIN+3 (Docker STOPSIGNAL), initiating graceful shutdown...")
			return true
		}
	}
	return false
}

func restartProcess() error {
	executable, err := restartProcessExecutable()
	if err != nil {
		return err
	}
	return restartProcessExec(executable, os.Args, os.Environ())
}
