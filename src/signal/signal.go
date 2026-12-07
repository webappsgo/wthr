// Package signal provides platform-specific process signal handling.
package signal

import (
	"os"
	osSignal "os/signal"

	"github.com/webappsgo/wthr/src/util"
)

// Notify registers the signals supported by the current platform and ignores
// SIGHUP on Unix, where configuration changes are applied by the file watcher.
func Notify(channel chan<- os.Signal) {
	ignoreReloadSignal()
	osSignal.Notify(channel, platformSignals()...)
}

// Stop stops signal delivery to channel.
func Stop(channel chan<- os.Signal) {
	osSignal.Stop(channel)
}

// PlatformSignals returns the signals registered by Notify.
func PlatformSignals() []os.Signal {
	return platformSignals()
}

// IsShutdownSignal reports whether sig requests a graceful process shutdown.
func IsShutdownSignal(sig os.Signal) bool {
	return isShutdownSignal(sig)
}

// HandlePlatformSignal handles a platform-specific non-shutdown signal. It
// returns true when the caller should begin graceful shutdown.
func HandlePlatformSignal(sig os.Signal, appLogger *util.Logger, dumpStatus func()) bool {
	return handlePlatformSignal(sig, appLogger, dumpStatus)
}

// RestartProcess starts a fresh process image using the current command line.
func RestartProcess() error {
	return restartProcess()
}
