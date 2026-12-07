package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/cretz/bine/control"
	"github.com/pires/go-proxyproto"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/paths"
	"golang.org/x/net/proxy"
)

var torControlPortPattern = regexp.MustCompile(`^PORT=(127\.0\.0\.1:[0-9]{1,5})\n$`)
var torHostnamePattern = regexp.MustCompile(`^[a-z2-7]{56}\.onion$`)

type torRuntime struct {
	cmd          *exec.Cmd
	ctrl         *control.Conn
	listener     net.Listener
	httpServer   *http.Server
	processDone  chan error
	failure      chan error
	events       chan control.Event
	eventCancel  context.CancelFunc
	eventsDone   chan struct{}
	eventDrain   sync.Once
	backendPort  int
	dialer       proxy.ContextDialer
	closeOnce    sync.Once
	stopping     atomic.Bool
	shutdownWait time.Duration
	termWait     time.Duration
}

type unavailableTorTransport struct{}

func (unavailableTorTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("tor outbound networking is unavailable")
}

type torCircuitAddr string

func (a torCircuitAddr) Network() string { return "tcp" }
func (a torCircuitAddr) String() string  { return string(a) }

type torCircuitConn struct {
	net.Conn
	circuitID string
}

func (c *torCircuitConn) RemoteAddr() net.Addr {
	return torCircuitAddr("tor:" + c.circuitID)
}

type torProxyListener struct {
	listener *proxyproto.Listener
}

func (l *torProxyListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.listener.Accept()
		if err != nil {
			return nil, err
		}
		proxyConn, ok := conn.(*proxyproto.Conn)
		if !ok {
			_ = conn.Close()
			continue
		}
		header := proxyConn.ProxyHeader()
		if header == nil || header.Version != 1 {
			_ = conn.Close()
			continue
		}
		source, ok := header.SourceAddr.(*net.TCPAddr)
		if !ok || source.IP.To16() == nil || source.IP.To4() != nil {
			_ = conn.Close()
			continue
		}
		address := source.IP.To16()
		circuitID := strconv.FormatUint(uint64(binary.BigEndian.Uint32(address[12:])), 10)
		return &torCircuitConn{Conn: conn, circuitID: circuitID}, nil
	}
}

func (l *torProxyListener) Close() error   { return l.listener.Close() }
func (l *torProxyListener) Addr() net.Addr { return l.listener.Addr() }

func resolveTorBinary(cfg config.TorConfig) (string, error) {
	if binary := strings.TrimSpace(cfg.Binary); binary != "" {
		path, err := exec.LookPath(binary)
		if err != nil {
			return "", fmt.Errorf("configured Tor binary is unavailable")
		}
		return path, nil
	}
	for _, path := range []string{"/usr/bin/tor", "/usr/sbin/tor", "/usr/local/bin/tor", "/opt/homebrew/bin/tor"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return path, nil
		}
	}
	return exec.LookPath("tor")
}

func startDedicatedTor(ctx context.Context, cfg config.TorConfig, dataDir string, backend http.Handler) (*torRuntime, error) {
	runtime, err := startDedicatedTorAttempt(ctx, cfg, dataDir, backend, true)
	if err == nil || !torDataDirectoryLockFailure(err) {
		if err == nil {
			if ownerErr := writeTorOwner(filepath.Join(dataDir, "tor_owner"), os.Getpid()); ownerErr != nil {
				log.Printf("WARN: unable to persist Tor process ownership: %v", ownerErr)
			}
		}
		return runtime, err
	}
	binary, binaryErr := resolveTorBinary(cfg)
	if binaryErr != nil {
		return nil, err
	}
	configPath := filepath.Join(paths.GetConfigDir(), "tor", "torrc")
	ownerPID, ownerErr := readTorOwner(filepath.Join(dataDir, "tor_owner"))
	if ownerErr != nil || torOwnerProcessAlive(ownerPID) {
		return nil, err
	}
	recovered, recoverErr := terminateVerifiedStaleTor(filepath.Join(dataDir, "tor.pid"), binary, configPath, ownerPID)
	if recoverErr != nil {
		return nil, fmt.Errorf("recover stale Tor data-directory owner: %w", recoverErr)
	}
	if !recovered {
		return nil, err
	}
	log.Printf("WARN: removed a verified stale Tor process for this data directory; retrying startup once")
	return startDedicatedTorAttempt(ctx, cfg, dataDir, backend, false)
}

func readTorOwner(path string) (int, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(contents)))
	if err != nil || pid <= 1 {
		return 0, errors.New("tor ownership record is invalid")
	}
	return pid, nil
}

func writeTorOwner(path string, pid int) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(strconv.Itoa(pid)+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

func torDataDirectoryLockFailure(err error) bool {
	message := strings.ToLower(err.Error())
	hasDataDirectory := strings.Contains(message, "data directory") || strings.Contains(message, "datadirectory")
	return hasDataDirectory &&
		(strings.Contains(message, "already running") || strings.Contains(message, "lock") || strings.Contains(message, "could not bind"))
}

func shouldRetryTorCookieAuth(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "515 Authentication failed") || strings.Contains(err.Error(), "invalid ServerHash"))
}

func retryTorAfterCookieFailure(authErr error, allowed bool, resetCookie func() error, retry func() (*torRuntime, error)) (*torRuntime, error, bool) {
	if !allowed || !shouldRetryTorCookieAuth(authErr) {
		return nil, nil, false
	}
	if err := resetCookie(); err != nil {
		return nil, fmt.Errorf("remove stale Tor control cookie: %w", err), true
	}
	runtime, err := retry()
	return runtime, err, true
}

func torProcessArgsMatch(args [][]byte, expectedBinary, torrcPath string) bool {
	if len(args) < 3 || string(args[0]) != expectedBinary {
		return false
	}
	for i := 1; i+1 < len(args); i++ {
		if string(args[i]) == "-f" && string(args[i+1]) == torrcPath {
			return true
		}
	}
	return false
}

func startDedicatedTorAttempt(ctx context.Context, cfg config.TorConfig, dataDir string, backend http.Handler, retryCookie bool) (*torRuntime, error) {
	torBinary, err := resolveTorBinary(cfg)
	if err != nil {
		return nil, ErrTorBinaryMissing
	}
	if backend == nil {
		return nil, errors.New("tor backend handler is not configured")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("allocate Tor backend listener: %w", err)
	}
	backendPort := listener.Addr().(*net.TCPAddr).Port
	proxyListener := &torProxyListener{listener: &proxyproto.Listener{
		Listener:          listener,
		ReadHeaderTimeout: 5 * time.Second,
		ValidateHeader: func(header *proxyproto.Header) error {
			if header.Version != 1 || header.SourceAddr == nil || header.DestinationAddr == nil {
				return errors.New("tor PROXY header must be a complete version 1 header")
			}
			return nil
		},
		ConnPolicy: func(options proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
			peer, ok := options.Upstream.(*net.TCPAddr)
			if !ok || !peer.IP.IsLoopback() {
				return proxyproto.REJECT, nil
			}
			return proxyproto.REQUIRE, nil
		},
	}}
	runtime := &torRuntime{listener: proxyListener, backendPort: backendPort, failure: make(chan error, 1)}
	runtime.httpServer = &http.Server{Handler: backend, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := runtime.httpServer.Serve(proxyListener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("WARN: Tor backend listener stopped: %v", err)
		}
	}()

	configDir := paths.GetConfigDir()
	torConfigDir := filepath.Join(configDir, "tor")
	torDataDir := dataDir
	hiddenServiceDir := filepath.Join(torDataDir, "site")
	for _, dir := range []string{torConfigDir, torDataDir, hiddenServiceDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			_ = runtime.close()
			return nil, fmt.Errorf("create private Tor directory: %w", err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			_ = runtime.close()
			return nil, fmt.Errorf("secure private Tor directory: %w", err)
		}
	}
	torrc := torrcContent(cfg, torDataDir, hiddenServiceDir, backendPort)
	torrcPath := filepath.Join(torConfigDir, "torrc")
	if err := writeTorrc(torrcPath, torrc); err != nil {
		_ = runtime.close()
		return nil, err
	}
	controlFile := filepath.Join(torDataDir, "control_port")
	if err := removeStaleTorControlPort(controlFile); err != nil {
		_ = runtime.close()
		return nil, fmt.Errorf("remove stale Tor control port file: %w", err)
	}
	cmd := exec.Command(torBinary, "-f", torrcPath)
	cmd.Dir = torDataDir
	cmd.SysProcAttr = torProcessAttributes()
	output := &boundedTorOutput{limit: 16 << 10}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		_ = runtime.close()
		return nil, fmt.Errorf("start dedicated Tor process: %w", err)
	}
	runtime.cmd = cmd
	runtime.processDone = make(chan error, 1)
	go func() {
		err := cmd.Wait()
		runtime.processDone <- err
		close(runtime.processDone)
		if !runtime.stopping.Load() {
			runtime.reportFailure(fmt.Errorf("tor process exited: %v", err))
		}
	}()
	controlAddress, err := waitTorControlPort(ctx, runtime, controlFile, time.Duration(cfg.StartupTimeout)*time.Second)
	if err != nil {
		_ = runtime.close()
		return nil, fmt.Errorf("wait for Tor control port: %w; %s", err, output.String())
	}
	controlConn, err := dialTorControl(ctx, controlAddress)
	if err != nil {
		_ = runtime.close()
		return nil, fmt.Errorf("connect to Tor control port: %w", err)
	}
	runtime.ctrl = controlConn
	if err := controlConn.Authenticate(""); err != nil {
		_ = runtime.close()
		cookiePath := filepath.Join(torDataDir, "control_auth_cookie")
		if retryRuntime, retryErr, retried := retryTorAfterCookieFailure(err, retryCookie, func() error {
			if removeErr := os.Remove(cookiePath); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return removeErr
			}
			return nil
		}, func() (*torRuntime, error) {
			return startDedicatedTorAttempt(ctx, cfg, dataDir, backend, false)
		}); retried {
			if retryErr == nil {
				log.Printf("WARN: Tor control cookie was stale; restarted once")
			}
			return retryRuntime, retryErr
		}
		return nil, fmt.Errorf("authenticate with Tor control port: %w", err)
	}
	if err := bootstrapTor(ctx, runtime, cfg, filepath.Join(hiddenServiceDir, "hostname")); err != nil {
		_ = runtime.close()
		return nil, err
	}
	if cfg.UseNetwork || cfg.AllowUserPreference {
		if address, err := torSocksAddress(controlConn); err == nil {
			if dialer, err := proxy.SOCKS5("tcp", address, nil, proxy.Direct); err == nil {
				runtime.dialer, _ = dialer.(proxy.ContextDialer)
			}
		}
		if runtime.dialer == nil {
			log.Printf("WARN: Tor outbound SOCKS listener unavailable; hidden service remains active")
		}
	}
	return runtime, nil
}

func removeStaleTorControlPort(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale Tor control port file: %w", err)
	}
	return nil
}

func torrcContent(cfg config.TorConfig, dataDir, hiddenServiceDir string, backendPort int) string {
	socksPort := "0"
	if cfg.UseNetwork || cfg.AllowUserPreference {
		socksPort = "127.0.0.1:auto"
	}
	accounting := ""
	if strings.ToLower(strings.TrimSpace(cfg.MaxMonthlyBandwidth)) != "unlimited" {
		accounting = fmt.Sprintf("AccountingStart month 1 00:00\nAccountingMax %s\n", cfg.MaxMonthlyBandwidth)
	}
	return fmt.Sprintf("DataDirectory %s\nPidFile %s\nControlPort 127.0.0.1:auto\nControlPortWriteToFile %s\nCookieAuthentication 1\nDisableNetwork 1\n__OwningControllerProcess %d\nSocksPort %s\nSocksPolicy accept 127.0.0.1\nSafeLogging %d\nMaxClientCircuitsPending %d\nLearnCircuitBuildTimeout 0\nCircuitBuildTimeout %d\nHiddenServiceMaxStreams %d\nHiddenServiceMaxStreamsCloseCircuit %d\nBandwidthRate %s\nBandwidthBurst %s\n%sExitRelay 0\nExitPolicy reject *:*\nORPort 0\nPublishServerDescriptor 0\nDirPort 0\nVanguardsLiteEnabled 1\nHiddenServiceDir %s\nHiddenServiceVersion 3\nHiddenServicePort %d 127.0.0.1:%d\nHiddenServiceExportCircuitID haproxy\nHiddenServiceNumIntroductionPoints %d\n",
		quoteTorConfigValue(dataDir), quoteTorConfigValue(filepath.Join(dataDir, "tor.pid")), quoteTorConfigValue(filepath.Join(dataDir, "control_port")), os.Getpid(), socksPort, boolDigit(cfg.SafeLogging), cfg.MaxCircuits, cfg.CircuitTimeout,
		cfg.MaxStreamsPerCircuit, boolDigit(cfg.CloseCircuitOnStreamLimit), cfg.BandwidthRate, cfg.BandwidthBurst, accounting,
		quoteTorConfigValue(hiddenServiceDir), cfg.VirtualPort, backendPort, cfg.NumIntroPoints)
}

func quoteTorConfigValue(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	return `"` + value + `"`
}

func boolDigit(value bool) int {
	if value {
		return 1
	}
	return 0
}

func writeTorrc(path, content string) error {
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write Tor configuration: %w", err)
	}
	if err := os.Chmod(temporary, 0o600); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("secure Tor configuration: %w", err)
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return fmt.Errorf("publish Tor configuration: %w", err)
	}
	return nil
}

type boundedTorOutput struct {
	mu    sync.Mutex
	data  bytes.Buffer
	limit int
}

func (b *boundedTorOutput) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	length := len(data)
	if b.data.Len() < b.limit {
		remaining := b.limit - b.data.Len()
		if len(data) > remaining {
			data = data[:remaining]
		}
		_, _ = b.data.Write(data)
	}
	return length, nil
}

func (b *boundedTorOutput) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.data.String())
}

func waitTorControlPort(ctx context.Context, runtime *torRuntime, path string, timeout time.Duration) (string, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if runtime.processDone != nil {
			select {
			case err := <-runtime.processDone:
				return "", fmt.Errorf("tor process exited before opening control port: %v", err)
			default:
			}
		}
		if contents, err := os.ReadFile(path); err == nil {
			if match := torControlPortPattern.FindSubmatch(contents); match != nil {
				_, portText, err := net.SplitHostPort(string(match[1]))
				if err == nil {
					port, parseErr := strconv.Atoi(portText)
					if parseErr == nil && port > 0 && port <= 65535 {
						return string(match[1]), nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-deadline.C:
			return "", fmt.Errorf("control port did not appear within %s", timeout)
		case <-ticker.C:
		}
	}
}

func dialTorControl(ctx context.Context, address string) (*control.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", address)
	if err != nil {
		return nil, err
	}
	controlConn := control.NewConn(textproto.NewConn(conn))
	return controlConn, nil
}

func bootstrapTor(ctx context.Context, runtime *torRuntime, cfg config.TorConfig, hostnamePath string) error {
	if runtime.ctrl == nil {
		return errors.New("tor control connection is unavailable")
	}
	events := make(chan control.Event, 32)
	if err := runtime.ctrl.AddEventListener(events, control.EventCodeStatusClient, control.EventCodeHSDesc); err != nil {
		return fmt.Errorf("subscribe to Tor bootstrap events: %w", err)
	}
	eventCtx, cancelEvents := context.WithCancel(ctx)
	runtime.events = events
	runtime.eventCancel = cancelEvents
	runtime.eventsDone = make(chan struct{})
	go func() {
		defer close(runtime.eventsDone)
		if err := runtime.ctrl.HandleEvents(eventCtx); err != nil && eventCtx.Err() == nil {
			runtime.reportFailure(errors.New("tor control connection lost"))
		}
	}()
	if err := runtime.ctrl.SetConf(&control.KeyVal{Key: "DisableNetwork", Val: "0"}); err != nil {
		return fmt.Errorf("enable Tor network: %w", err)
	}
	bootstrapCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.BootstrapTimeout)*time.Second)
	defer cancel()
	bootstrapped := false
	if values, err := runtime.ctrl.GetInfo("status/bootstrap-phase"); err == nil {
		for _, value := range values {
			if strings.Contains(value.Val, "PROGRESS=100") {
				bootstrapped = true
			}
		}
	}
	for !bootstrapped {
		select {
		case <-bootstrapCtx.Done():
			return fmt.Errorf("tor bootstrap did not complete: %w", bootstrapCtx.Err())
		case event := <-events:
			status, ok := event.(*control.StatusEvent)
			if ok && status.Action == "BOOTSTRAP" && status.Arguments["PROGRESS"] == "100" {
				bootstrapped = true
			}
			if ok && (status.Severity == "WARN" || status.Severity == "ERR") {
				log.Printf("DEBUG: Tor bootstrap status: %s", status.Raw)
			}
		}
	}
	if _, err := waitTorHostname(bootstrapCtx, hostnamePath); err != nil {
		return err
	}
	uploadTimer := time.NewTimer(60 * time.Second)
	defer uploadTimer.Stop()
	for {
		select {
		case <-uploadTimer.C:
			log.Printf("WARN: Tor hidden service descriptor upload did not complete within 60 seconds")
			runtime.drainEvents()
			return nil
		case event := <-events:
			description, ok := event.(*control.HSDescEvent)
			if ok && description.Action == "UPLOADED" {
				runtime.drainEvents()
				return nil
			}
			if ok && description.Action == "FAILED" {
				log.Printf("WARN: Tor hidden service descriptor upload failed: %s", description.Reason)
			}
		}
	}
}

func (r *torRuntime) drainEvents() {
	if r.events == nil || r.eventsDone == nil {
		return
	}
	r.eventDrain.Do(func() {
		go func() {
			for {
				select {
				case <-r.eventsDone:
					return
				case <-r.events:
				}
			}
		}()
	})
}

func (r *torRuntime) reportFailure(err error) {
	select {
	case r.failure <- err:
	default:
	}
}

func waitTorHostname(ctx context.Context, path string) (string, error) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		if contents, err := os.ReadFile(path); err == nil {
			address := strings.TrimSpace(string(contents))
			if torHostnamePattern.MatchString(address) {
				return address, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("tor hostname did not become available: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func torSocksAddress(conn *control.Conn) (string, error) {
	values, err := conn.GetInfo("net/listeners/socks")
	if err != nil {
		return "", err
	}
	for _, value := range values {
		for _, candidate := range strings.Fields(strings.Trim(value.Val, "[]\"")) {
			if host, port, err := net.SplitHostPort(candidate); err == nil && net.ParseIP(host) != nil {
				if net.ParseIP(host).IsLoopback() {
					return net.JoinHostPort(host, port), nil
				}
			}
		}
	}
	return "", errors.New("tor did not report a loopback SOCKS listener")
}

func (r *torRuntime) close() error {
	var closeErr error
	r.closeOnce.Do(func() {
		r.stopping.Store(true)
		if r.eventCancel != nil {
			r.eventCancel()
		}
		if r.httpServer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = r.httpServer.Shutdown(ctx)
			cancel()
		}
		if r.ctrl != nil {
			_ = r.ctrl.Signal("SHUTDOWN")
			_ = r.ctrl.Close()
		}
		if r.cmd != nil && r.cmd.Process != nil {
			shutdownWait := r.shutdownWait
			if shutdownWait <= 0 {
				shutdownWait = 10 * time.Second
			}
			termWait := r.termWait
			if termWait <= 0 {
				termWait = 5 * time.Second
			}
			select {
			case processErr := <-r.processDone:
				if processErr != nil {
					log.Printf("WARN: Tor process exited during shutdown: %v", processErr)
				}
			case <-time.After(shutdownWait):
				_ = signalTorProcess(r.cmd)
				select {
				case processErr := <-r.processDone:
					if processErr != nil {
						log.Printf("WARN: Tor process exited during shutdown: %v", processErr)
					}
				case <-time.After(termWait):
					_ = r.cmd.Process.Kill()
					if processErr := <-r.processDone; processErr != nil {
						log.Printf("WARN: Tor process exited after kill: %v", processErr)
					}
				}
			}
		}
		if r.listener != nil {
			if err := r.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
				closeErr = err
			}
		}
	})
	return closeErr
}

func (r *torRuntime) accounting() (uint64, error) {
	if r.ctrl == nil {
		return 0, errors.New("tor control connection unavailable")
	}
	values, err := r.ctrl.GetInfo("accounting/bytes")
	if err != nil {
		return 0, err
	}
	var readBytes, writtenBytes uint64
	for _, value := range values {
		for _, line := range strings.Split(value.Val, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			amount, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil {
				continue
			}
			switch strings.ToLower(fields[0]) {
			case "read":
				readBytes = amount
			case "written":
				writtenBytes = amount
			}
		}
	}
	return readBytes + writtenBytes, nil
}

var _ net.Listener = (*torProxyListener)(nil)
