package service

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

const (
	torLifecycleStarting = "starting"
	torLifecycleBuilding = "building"
	torLifecycleRunning  = "running"
	torLifecycleFailed   = "failed"
	torLifecycleDisabled = "disabled"
)

// ErrTorBinaryMissing is returned by StartTorService when no tor binary is on
// PATH. It is informational: a missing Tor is a normal state, never a failure.
var ErrTorBinaryMissing = errors.New("tor binary not found")

// torBinaryFound reports whether a tor binary is on PATH; a missing binary is a
// normal state (disabled), never an error.
func torBinaryFound(binary ...string) bool {
	path := "tor"
	if len(binary) > 0 && strings.TrimSpace(binary[0]) != "" {
		path = strings.TrimSpace(binary[0])
	}
	_, err := exec.LookPath(path)
	return err == nil
}

// TorService manages the Tor hidden service
type TorService struct {
	runtime           *torRuntime
	dataDir           string
	db                *database.Store
	ctx               context.Context
	cancel            context.CancelFunc
	onionAddress      string
	isRunning         bool
	mu                sync.RWMutex
	startTime         time.Time
	lastHealthCheck   time.Time
	healthStatus      string
	restartCount      int
	monitorEnabled    bool
	monitorStop       chan struct{}
	monitorStopClosed bool
	stopMu            sync.Mutex
	// lifecycle is idle (never launched), starting, running or failed; it feeds Status()
	lifecycle     string
	torConfig     config.TorConfig
	binaryVersion string
	// httpPort is the local HTTP port the hidden service forwards to, kept for Restart
	httpPort           int
	backendHandler     http.Handler
	accountingPeriod   string
	accountingWarnings map[int]bool
}

// ShouldUseTor applies the nullable user override to server Tor policy.
func (ts *TorService) ShouldUseTor(userPreference *bool) bool {
	cfg := ts.Config()
	if !cfg.AllowUserPreference || userPreference == nil {
		return cfg.UseNetwork
	}
	return *userPreference
}

// GetHTTPClient selects a direct client or the app-owned Tor SOCKS client.
// A requested Tor route fails explicitly when Tor is unavailable.
func (ts *TorService) GetHTTPClient(useTor bool) *http.Client {
	if !useTor {
		return &http.Client{Timeout: 30 * time.Second}
	}
	ts.mu.RLock()
	runtime := ts.runtime
	ts.mu.RUnlock()
	if runtime == nil || runtime.dialer == nil {
		return &http.Client{Timeout: 60 * time.Second, Transport: unavailableTorTransport{}}
	}
	return &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{DialContext: runtime.dialer.DialContext}}
}

// GetHTTPClientForPreference uses the server policy and optional user override.
func (ts *TorService) GetHTTPClientForPreference(userPreference *bool) *http.Client {
	return ts.GetHTTPClient(ts.ShouldUseTor(userPreference))
}

func (ts *TorService) outboundDialer(userPreference *bool) (func(context.Context, string, string) (net.Conn, error), bool) {
	if !ts.ShouldUseTor(userPreference) {
		return nil, false
	}
	ts.mu.RLock()
	runtime := ts.runtime
	ts.mu.RUnlock()
	if runtime == nil || runtime.dialer == nil {
		return func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("tor outbound networking is unavailable")
		}, true
	}
	return runtime.dialer.DialContext, true
}

// NewTorService creates a new Tor service instance
func NewTorService(db *database.Store, dataDir string, configured ...config.TorConfig) *TorService {
	ctx, cancel := context.WithCancel(context.Background())
	torConfig := config.DefaultTorConfig()
	if len(configured) > 0 {
		torConfig = configured[0]
	}

	torDataDir := filepath.Join(dataDir, "tor")
	if err := os.MkdirAll(torDataDir, 0700); err != nil {
		log.Printf("WARNING: Failed to create Tor data directory: %v", err)
	}

	return &TorService{
		dataDir:            torDataDir,
		db:                 db,
		ctx:                ctx,
		cancel:             cancel,
		isRunning:          false,
		healthStatus:       "not_started",
		lifecycle:          torLifecycleStarting,
		monitorEnabled:     true,
		monitorStop:        make(chan struct{}),
		torConfig:          torConfig,
		accountingWarnings: make(map[int]bool),
	}
}

func (ts *TorService) SetBackendHandler(handler http.Handler) {
	ts.mu.Lock()
	ts.backendHandler = handler
	ts.mu.Unlock()
}

func (ts *TorService) SetConfig(value config.TorConfig) {
	ts.mu.Lock()
	ts.torConfig = value
	ts.mu.Unlock()
}

func (ts *TorService) Config() config.TorConfig {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.torConfig
}

// StartTorService initializes and starts the Tor hidden service
func (ts *TorService) StartTorService(httpPort int) error {
	ts.mu.Lock()
	if ts.ctx == nil || ts.ctx.Err() != nil {
		ts.ctx, ts.cancel = context.WithCancel(context.Background())
	}
	if ts.monitorStopClosed && ts.monitorEnabled {
		ts.monitorStop = make(chan struct{})
		ts.monitorStopClosed = false
	}
	ts.httpPort = httpPort
	torConfig := ts.torConfig
	_, binaryErr := resolveTorBinary(torConfig)
	ts.mu.Unlock()
	binaryPath, _ := resolveTorBinary(torConfig)
	version := torBinaryVersion(binaryPath)
	ts.mu.Lock()
	ts.binaryVersion = version
	ts.mu.Unlock()
	if binaryErr != nil {
		ts.setLifecycle(torLifecycleDisabled)
		if strings.TrimSpace(torConfig.Binary) == "" {
			return ErrTorBinaryMissing
		}
		return binaryErr
	}
	ts.setLifecycle(torLifecycleStarting)
	ts.setLifecycle(torLifecycleBuilding)
	if err := ts.startTorService(httpPort); err != nil {
		ts.setLifecycle(torLifecycleFailed)
		return err
	}
	return nil
}

// Restart stops the hidden service and starts it again on the same local port.
func (ts *TorService) Restart() error {
	ts.mu.RLock()
	httpPort := ts.httpPort
	ts.mu.RUnlock()
	if err := ts.StopTorService(); err != nil {
		return fmt.Errorf("failed to stop Tor service: %w", err)
	}
	return ts.StartTorService(httpPort)
}

// setLifecycle records the launch state used by Status().
func (ts *TorService) setLifecycle(state string) {
	ts.mu.Lock()
	ts.lifecycle = state
	ts.mu.Unlock()
}

// startTorService launches the dedicated Tor process and the hidden service.
func (ts *TorService) startTorService(_ int) error {
	ts.mu.RLock()
	ctx, backend := ts.ctx, ts.backendHandler
	cfg := ts.torConfig
	ts.mu.RUnlock()
	log.Printf("INFO: Starting dedicated Tor process")
	runtime, err := startDedicatedTor(ctx, cfg, ts.dataDir, backend)
	if err != nil {
		return err
	}
	hostname, err := os.ReadFile(filepath.Join(ts.dataDir, "site", "hostname"))
	if err != nil {
		_ = runtime.close()
		return fmt.Errorf("read Tor hidden service hostname: %w", err)
	}
	onionAddress := strings.TrimSpace(string(hostname))
	ts.mu.Lock()
	ts.runtime = runtime
	ts.onionAddress = onionAddress
	ts.isRunning = true
	ts.startTime = time.Now()
	ts.healthStatus = "healthy"
	ts.lifecycle = torLifecycleRunning
	ts.lastHealthCheck = time.Now()
	ts.mu.Unlock()
	if err := (&model.SettingsModel{Store: database.GetServerStore()}).SetSetting("tor.onion_address", onionAddress, "string"); err != nil {
		log.Printf("WARN: unable to persist Tor address")
	}
	log.Printf("Tor: %s", onionAddress)
	if ts.monitorEnabled {
		go ts.monitorHealth()
	}
	return nil
}

// StopTorService shuts down the Tor service gracefully
func (ts *TorService) StopTorService() error {
	ts.stopMu.Lock()
	defer ts.stopMu.Unlock()

	ts.mu.Lock()
	runtime := ts.runtime
	ts.runtime = nil
	if runtime == nil {
		cancel := ts.cancel
		ts.mu.Unlock()
		// Nothing runs yet; cancelling also stops a start that is still launching the process
		if cancel != nil {
			cancel()
		}
		return nil
	}
	if ts.monitorEnabled {
		ts.stopMonitorLocked()
	}
	ts.mu.Unlock()

	log.Println("INFO: Stopping Tor hidden service...")

	err := runtime.close()
	if err != nil {
		log.Printf("WARNING: Error stopping Tor: %v", err)
	}

	ts.mu.Lock()
	ts.isRunning = false
	ts.healthStatus = "stopped"
	if ts.lifecycle == torLifecycleRunning {
		ts.lifecycle = torLifecycleFailed
	}
	cancel := ts.cancel
	ts.mu.Unlock()
	if cancel != nil {
		cancel()
	}

	log.Println("OK: Tor hidden service stopped")
	return err
}

// stopMonitorLocked closes the monitor signal at most once. The caller must
// hold ts.mu; startup failure and server shutdown can stop Tor concurrently.
func (ts *TorService) stopMonitorLocked() {
	if ts.monitorStop != nil && !ts.monitorStopClosed {
		close(ts.monitorStop)
		ts.monitorStopClosed = true
	}
}

// GetOnionAddress returns the current .onion address
func (ts *TorService) GetOnionAddress() string {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.onionAddress
}

// IsRunning returns true if Tor service is running
func (ts *TorService) IsRunning() bool {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.isRunning
}

// Enabled reports whether the hidden service is active on this instance: a tor
// binary was found and the service was not switched off by an admin.
func (ts *TorService) Enabled() bool {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	return ts.lifecycle != torLifecycleDisabled && torBinaryFound(ts.torConfig.Binary)
}

func (ts *TorService) BinaryAvailable() bool {
	ts.mu.RLock()
	binary := ts.torConfig.Binary
	ts.mu.RUnlock()
	return torBinaryFound(binary)
}

// Status returns one of the four health-contract words: disabled, starting,
// healthy or unavailable. Failure detail goes to the log, never to this value.
func (ts *TorService) Status() string {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	if ts.lifecycle == torLifecycleDisabled || !torBinaryFound(ts.torConfig.Binary) {
		return "disabled"
	}
	switch {
	case ts.isRunning && ts.healthStatus != "unhealthy":
		return "healthy"
	case ts.lifecycle == torLifecycleFailed || ts.isRunning:
		return "unavailable"
	default:
		return "starting"
	}
}

// LifecycleState exposes the safe lifecycle value used by public health output.
func (ts *TorService) LifecycleState() string {
	ts.mu.RLock()
	defer ts.mu.RUnlock()
	if !ts.torConfig.UseNetwork {
		return "disabled"
	}
	if !torBinaryFound(ts.torConfig.Binary) {
		return "no_provider"
	}
	switch ts.lifecycle {
	case torLifecycleRunning:
		return "running"
	case torLifecycleBuilding:
		return "building"
	case torLifecycleFailed:
		return "error"
	case torLifecycleDisabled:
		return "disabled"
	default:
		return "starting"
	}
}

// GetStatus returns the current Tor service status
func (ts *TorService) GetStatus() map[string]interface{} {
	ts.mu.RLock()
	running := ts.isRunning
	onionAddress := ts.onionAddress
	startTime := ts.startTime
	version := ts.binaryVersion
	runtime := ts.runtime
	config := ts.torConfig
	lifecycle := ts.lifecycle
	ts.mu.RUnlock()
	state := "disconnected"
	if running {
		state = "connected"
	} else if lifecycle == torLifecycleStarting {
		state = "starting"
	} else if lifecycle == torLifecycleFailed {
		state = "unavailable"
	} else if lifecycle == torLifecycleDisabled {
		state = "disabled"
	}
	binaryPath := strings.TrimSpace(config.Binary)
	if binaryPath == "" {
		binaryPath, _ = resolveTorBinary(config)
	}
	if version == "" && torBinaryFound(config.Binary) {
		version = torBinaryVersion(binaryPath)
	}
	activeCircuits := 0
	if running && runtime != nil && runtime.ctrl != nil {
		if values, err := runtime.ctrl.GetInfo("circuit-status"); err == nil {
			for _, value := range values {
				for _, line := range strings.Split(value.Val, "\n") {
					if strings.TrimSpace(line) != "" {
						activeCircuits++
					}
				}
			}
		}
	}
	var uptime int64
	if running {
		uptime = int64(time.Since(startTime).Seconds())
	}
	return map[string]interface{}{
		"state":           state,
		"binary_path":     binaryPath,
		"binary_version":  version,
		"onion_address":   onionAddress,
		"uptime_seconds":  uptime,
		"circuits_active": activeCircuits,
	}
}

func torBinaryVersion(path string) string {
	if path == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		for i, field := range fields {
			if strings.EqualFold(field, "version") && i+1 < len(fields) {
				return strings.TrimRight(fields[i+1], ".")
			}
		}
	}
	return ""
}

// RegenerateAddress stops the service, deletes keys, and restarts with new address
func (ts *TorService) RegenerateAddress(httpPort int) error {
	log.Println("INFO: Regenerating Tor .onion address...")

	// Stop current service
	if err := ts.StopTorService(); err != nil {
		return fmt.Errorf("failed to stop Tor service: %w", err)
	}

	// Delete existing keys
	for _, name := range []string{"hs_ed25519_secret_key", "hs_ed25519_public_key", "hostname"} {
		if err := os.Remove(filepath.Join(ts.dataDir, "site", name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to remove the previous onion identity: %w", err)
		}
	}

	// Restart with new keys
	return ts.StartTorService(httpPort)
}

// monitorHealth runs periodic health checks on the Tor service
func (ts *TorService) monitorHealth() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		ts.mu.RLock()
		runtime := ts.runtime
		stop := ts.monitorStop
		ts.mu.RUnlock()
		var failures <-chan error
		var processDone <-chan error
		if runtime != nil {
			failures = runtime.failure
			processDone = runtime.processDone
		}
		select {
		case <-stop:
			return
		case err := <-failures:
			if !ts.restartAfterRuntimeFailure(runtime, err) {
				return
			}
		case processErr := <-processDone:
			if processErr == nil {
				processErr = errors.New("tor process exited")
			}
			if !ts.restartAfterRuntimeFailure(runtime, processErr) {
				return
			}
		case <-ticker.C:
			ts.performHealthCheck()
			ts.mu.RLock()
			unhealthy := ts.runtime == runtime && ts.isRunning && ts.healthStatus == "unhealthy"
			ts.mu.RUnlock()
			if unhealthy && !ts.restartAfterRuntimeFailure(runtime, errors.New("tor health check failed")) {
				return
			}
		}
	}
}

func (ts *TorService) restartAfterRuntimeFailure(failedRuntime *torRuntime, cause error) bool {
	ts.stopMu.Lock()
	defer ts.stopMu.Unlock()
	ts.mu.Lock()
	if failedRuntime == nil || ts.runtime != failedRuntime || ts.monitorStopClosed {
		ts.mu.Unlock()
		return ts.monitorEnabled && !ts.monitorStopClosed
	}
	ts.runtime = nil
	ts.isRunning = false
	ts.healthStatus = "unavailable"
	ts.lifecycle = torLifecycleFailed
	ctx, cfg, backend, dataDir := ts.ctx, ts.torConfig, ts.backendHandler, ts.dataDir
	ts.mu.Unlock()

	log.Printf("WARN: Tor runtime failed (%v), attempting restart", cause)
	_ = failedRuntime.close()
	for attempt, delay := range []time.Duration{5 * time.Second, 15 * time.Second, 45 * time.Second} {
		timer := time.NewTimer(delay)
		select {
		case <-ts.monitorStop:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return false
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return false
		case <-timer.C:
		}
		runtime, err := startDedicatedTor(ctx, cfg, dataDir, backend)
		if err == nil {
			var address []byte
			address, err = os.ReadFile(filepath.Join(dataDir, "site", "hostname"))
			if err == nil {
				ts.mu.Lock()
				if ts.monitorStopClosed || ctx.Err() != nil {
					ts.mu.Unlock()
					_ = runtime.close()
					return false
				}
				ts.runtime = runtime
				ts.onionAddress = strings.TrimSpace(string(address))
				ts.isRunning = true
				ts.startTime = time.Now()
				ts.healthStatus = "healthy"
				ts.lifecycle = torLifecycleRunning
				ts.lastHealthCheck = time.Now()
				ts.restartCount++
				ts.mu.Unlock()
				log.Printf("INFO: Tor runtime restarted")
				return true
			}
			_ = runtime.close()
		}
		log.Printf("WARN: Tor restart failed (attempt %d/3): %v", attempt+1, err)
	}
	return false
}

// performHealthCheck checks if Tor is still running and responsive
func (ts *TorService) performHealthCheck() {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if !ts.isRunning {
		return
	}

	runtime := ts.runtime
	if runtime == nil || runtime.ctrl == nil {
		ts.healthStatus = "unhealthy"
		log.Printf("WARN: Tor control connection is unavailable")
		return
	}
	select {
	case processErr := <-runtime.processDone:
		ts.healthStatus = "unhealthy"
		ts.lifecycle = torLifecycleFailed
		if processErr != nil {
			log.Printf("WARN: Tor process exited: %v", processErr)
		}
		return
	default:
	}
	if _, err := runtime.ctrl.GetInfo("status/bootstrap-phase"); err != nil {
		ts.healthStatus = "unhealthy"
		ts.lifecycle = torLifecycleFailed
		return
	}
	ts.checkAccountingLocked(runtime)

	// Update last health check time
	ts.lastHealthCheck = time.Now()
	ts.healthStatus = "healthy"
}

func (ts *TorService) checkAccountingLocked(runtime *torRuntime) {
	limit, enabled := torMonthlyLimit(ts.torConfig.MaxMonthlyBandwidth)
	if !enabled {
		return
	}
	used, err := runtime.accounting()
	if err != nil {
		return
	}
	period := time.Now().UTC().Format("2006-01")
	if ts.accountingPeriod != period {
		ts.accountingPeriod = period
		ts.accountingWarnings = make(map[int]bool)
		if data, err := os.ReadFile(filepath.Join(ts.dataDir, "accounting-warnings")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				fields := strings.Fields(line)
				if len(fields) != 2 || fields[0] != period {
					continue
				}
				if level, err := strconv.Atoi(fields[1]); err == nil {
					ts.accountingWarnings[level] = true
				}
			}
		}
	}
	for _, threshold := range []int{80, 90, 95} {
		thresholdBytes := limit/100*uint64(threshold) + limit%100*uint64(threshold)/100
		if ts.accountingWarnings[threshold] || used < thresholdBytes {
			continue
		}
		log.Printf("WARN: Tor monthly bandwidth usage reached %d%% of the configured limit", threshold)
		ts.accountingWarnings[threshold] = true
		file, err := os.OpenFile(filepath.Join(ts.dataDir, "accounting-warnings"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = fmt.Fprintf(file, "%s %d\n", period, threshold)
			_ = file.Close()
		}
	}
}

func torMonthlyLimit(value string) (uint64, bool) {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(value)))
	if len(fields) != 2 {
		return 0, false
	}
	amount, err := strconv.ParseUint(fields[0], 10, 64)
	if err != nil || amount == 0 {
		return 0, false
	}
	multiplier := uint64(0)
	switch fields[1] {
	case "GB":
		multiplier = 1 << 30
	case "TB":
		multiplier = 1 << 40
	default:
		return 0, false
	}
	if amount > ^uint64(0)/multiplier {
		return 0, false
	}
	return amount * multiplier, true
}

// GetHealthStatus returns the current health status
func (ts *TorService) GetHealthStatus() map[string]interface{} {
	ts.mu.RLock()
	defer ts.mu.RUnlock()

	return map[string]interface{}{
		"status":            ts.healthStatus,
		"last_check":        ts.lastHealthCheck.Format(time.RFC3339),
		"is_running":        ts.isRunning,
		"uptime":            time.Since(ts.startTime).String(),
		"restart_count":     ts.restartCount,
		"monitoring_active": ts.monitorEnabled,
	}
}

// EnableMonitoring enables health monitoring
func (ts *TorService) EnableMonitoring() {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if !ts.monitorEnabled {
		ts.monitorEnabled = true
		ts.monitorStop = make(chan struct{})
		ts.monitorStopClosed = false
		if ts.isRunning {
			go ts.monitorHealth()
		}
	}
}

// DisableMonitoring disables health monitoring
func (ts *TorService) DisableMonitoring() {
	ts.mu.Lock()
	defer ts.mu.Unlock()

	if ts.monitorEnabled {
		ts.monitorEnabled = false
		ts.stopMonitorLocked()
	}
}
