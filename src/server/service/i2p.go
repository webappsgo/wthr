package service

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/webappsgo/wthr/src/config"
	paths "github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/util"
)

// I2PProvider identifies which backend created the eepsite.
type I2PProvider int

const (
	// I2PProviderNone means no provider was available (I2P disabled).
	I2PProviderNone I2PProvider = iota
	// I2PProviderI2PD spawns and manages a dedicated i2pd process (Model A).
	I2PProviderI2PD
	// I2PProviderSAM uses an external SAMv3 bridge (Model B).
	I2PProviderSAM
)

const (
	// i2pMinDestinationLen is the smallest valid I2P Destination in bytes.
	i2pMinDestinationLen = 387
	// i2pCertHeaderOffset is where the certificate header starts in a Destination.
	i2pCertHeaderOffset = 384
	// i2pSAMDialTimeout bounds the SAM control-connection dial.
	i2pSAMDialTimeout = 5 * time.Second
	// i2pSAMStartupTimeout bounds the managed router's startup handshake.
	i2pSAMStartupTimeout = 60 * time.Second
	// i2pSAMProbeTimeout bounds the reachability probe of a SAM bridge.
	i2pSAMProbeTimeout = 5 * time.Second
	// i2pHealthProbeTimeout is the read deadline used to detect a dead SAM connection.
	i2pHealthProbeTimeout = 50 * time.Millisecond
	// i2pMonitorInterval is how often the provider is health-checked.
	i2pMonitorInterval = 30 * time.Second
)

// errI2PNoProvider marks "I2P is opted in but neither i2pd nor a SAM bridge exists".
// The health contract (PART 13) reports that state as disabled, never unavailable.
var (
	errI2PNoProvider         = errors.New("i2p enabled but no provider available")
	errI2PManagedSAMStartup  = errors.New("managed i2pd SAM startup failed")
	errI2PManagedChildExited = errors.New("managed i2pd exited during SAM startup")
)

var i2pManagedStartupRetryDelays = []time.Duration{30 * time.Second, 60 * time.Second, 120 * time.Second}

// i2pBase64 is the I2P base64 variant used by SAM ('+' becomes '-', '/' becomes '~').
var i2pBase64 = base64.NewEncoding("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-~")

// I2PService manages the I2P eepsite. Server binary owns the provider lifecycle.
type I2PService struct {
	provider I2PProvider
	// Full .b32.i2p address, derived from the persisted destination
	eepsiteAddress string
	// Dedicated plain loopback port the eepsite forwards to
	i2pBackendPort int
	// Model A: the managed i2pd process (nil for Model B)
	i2pd *exec.Cmd
	// Live SAM control connection that owns the session (both models)
	samConn net.Conn
	// Live SAM stream-forward connection (both models)
	samForwardConn net.Conn
	// Model A: resolved i2pd binary path (empty for Model B)
	binaryPath string
	// Model B: external SAM bridge address (empty for Model A)
	samAddress string
	// When the eepsite came up
	startedAt time.Time
	// Set by the reaper goroutine once the i2pd child process has exited
	i2pdExited atomic.Bool
}

// EepsiteAddress returns the full .b32.i2p address.
func (s *I2PService) EepsiteAddress() string { return s.eepsiteAddress }

// Provider returns the provider that created the eepsite.
func (s *I2PService) Provider() I2PProvider { return s.provider }

// ProviderName returns the provider as a display string: i2pd, sam, or none.
func (s *I2PService) ProviderName() string { return providerName(s.provider) }

// BinaryPath returns the resolved i2pd binary path (empty for Model B).
func (s *I2PService) BinaryPath() string { return s.binaryPath }

// SAMAddress returns the SAM bridge address in use (empty for Model A).
func (s *I2PService) SAMAddress() string { return s.samAddress }

// BackendPort returns the dedicated plain loopback port the eepsite forwards to.
func (s *I2PService) BackendPort() int { return s.i2pBackendPort }

// StartedAt returns the time the eepsite came up.
func (s *I2PService) StartedAt() time.Time { return s.startedAt }

// Close shuts down the provider (i2pd process or SAM session).
func (s *I2PService) Close() error {
	var closeErr error
	if s.samConn != nil {
		if s.samForwardConn != nil {
			closeErr = errors.Join(closeErr, s.samForwardConn.Close())
			s.samForwardConn = nil
		}
		closeErr = errors.Join(closeErr, s.samConn.Close())
		s.samConn = nil
	} else if s.samForwardConn != nil {
		closeErr = errors.Join(closeErr, s.samForwardConn.Close())
		s.samForwardConn = nil
	}
	if s.i2pd != nil && s.i2pd.Process != nil {
		err := terminateI2PD(s.i2pd, &s.i2pdExited)
		s.i2pd = nil
		closeErr = errors.Join(closeErr, err)
	}
	return closeErr
}

// i2pdStopGrace is how long the managed i2pd gets to stop after the interrupt before it is killed.
const i2pdStopGrace = 10 * time.Second

// terminateI2PD stops the dedicated i2pd child: an interrupt first so it shuts down cleanly,
// then a kill when it is still alive after the grace period, so no orphan keeps its ports
// (the SAM bridge among them) after the server stops.
func terminateI2PD(cmd *exec.Cmd, exited *atomic.Bool) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}

	if err := stopI2PChild(cmd); err != nil {
		return cmd.Process.Kill()
	}

	deadline := time.Now().Add(i2pdStopGrace)
	for time.Now().Before(deadline) {
		if exited.Load() {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}

	return cmd.Process.Kill()
}

func reapStaleI2PD(pidPath, binary, configPath string) error {
	data, err := os.ReadFile(pidPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read stale i2pd pid file: %w", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		log.Printf("WARNING: removing invalid stale i2pd pid file %s", pidPath)
		return removeI2PPIDFile(pidPath)
	}
	if !managedI2PDProcess(pid, binary, configPath, pidPath) {
		log.Printf("WARNING: stale i2pd pid %d no longer names this managed process", pid)
		return removeI2PPIDFile(pidPath)
	}

	log.Printf("WARNING: terminating stale managed i2pd process %d", pid)
	if err := stopStaleI2PD(pid); err != nil && i2pProcessAlive(pid) {
		return fmt.Errorf("terminate stale i2pd process %d: %w", pid, err)
	}
	deadline := time.Now().Add(i2pdStopGrace)
	for i2pProcessAlive(pid) && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if i2pProcessAlive(pid) {
		if err := killStaleI2PD(pid); err != nil && i2pProcessAlive(pid) {
			return fmt.Errorf("kill stale i2pd process %d: %w", pid, err)
		}
	}
	return removeI2PPIDFile(pidPath)
}

func removeI2PPIDFile(pidPath string) error {
	if err := os.Remove(pidPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove stale i2pd pid file: %w", err)
	}
	return nil
}

// providerName maps a provider to its display name.
func providerName(p I2PProvider) string {
	switch p {
	case I2PProviderI2PD:
		return "i2pd"
	case I2PProviderSAM:
		return "sam"
	default:
		return "none"
	}
}

// resolveI2PDBinary locates the i2pd executable: an explicit cfg.Binary override
// wins, then common install locations, then $PATH. An error means no i2pd is
// available and the caller should fall back to SAM (Model B).
func resolveI2PDBinary(cfg *config.I2PConfig) (string, error) {
	if cfg.Binary != "" {
		if _, err := os.Stat(cfg.Binary); err == nil {
			return cfg.Binary, nil
		}
		return "", fmt.Errorf("configured i2pd binary not found: %s", cfg.Binary)
	}
	for _, p := range []string{
		"/usr/bin/i2pd",
		"/usr/sbin/i2pd",
		"/usr/local/bin/i2pd",
		"/opt/homebrew/bin/i2pd",
	} {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath("i2pd"); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("i2pd binary not found")
}

// samReachable reports whether a SAMv3 bridge is accepting connections at addr.
func samReachable(addr string) bool {
	if addr == "" {
		return false
	}
	conn, err := net.DialTimeout("tcp", addr, i2pSAMProbeTimeout)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(i2pSAMProbeTimeout))
	if _, err := fmt.Fprintln(conn, "HELLO VERSION MIN=3.1 MAX=3.3"); err != nil {
		return false
	}
	if _, err := readSAMReply(bufio.NewReader(conn), "HELLO REPLY"); err != nil {
		return false
	}
	_, err = fmt.Fprintln(conn, "QUIT")
	return err == nil
}

// ensureI2PDirs creates all I2P directories with correct permissions BEFORE any
// file is written (mirrors ensureTorDirs).
func ensureI2PDirs() error {
	return ensureI2PDirsAt(paths.GetConfigDir(), paths.GetDataDir())
}

// ensureI2PDirsAt is the testable form of ensureI2PDirs, creating the I2P
// config/data/site directories under the supplied roots with 0700 permissions.
func ensureI2PDirsAt(configDir, dataDir string) error {
	dirs := []string{
		filepath.Join(configDir, "i2p"),
		filepath.Join(dataDir, "i2p"),
		filepath.Join(dataDir, "i2p", "site"),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("create i2p dir %s: %w", dir, err)
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return fmt.Errorf("chmod i2p dir %s: %w", dir, err)
		}
		// Ownership already matches this process, so a chown failure (Windows) is not fatal.
		if err := os.Chown(dir, os.Getuid(), os.Getgid()); err != nil {
			log.Printf("WARNING: could not chown i2p dir %s: %v", dir, err)
		}
	}
	return nil
}

func getI2PDConf(samPort int, logPath, certsDir string) string {
	return fmt.Sprintf(`daemon = false
ipv4 = true
ipv6 = false
notransit = true
floodfill = false
certsdir = %s
log = file
logfile = %s
loglevel = warn

[http]
enabled = false
[httpproxy]
enabled = false
[socksproxy]
enabled = false
[sam]
enabled = true
address = 127.0.0.1
port = %d
[bob]
enabled = false
[i2cp]
enabled = false
[i2pcontrol]
enabled = false
[upnp]
enabled = false
`, certsDir, logPath, samPort)
}

func findI2PCertificatesDir(candidates []string) (string, error) {
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err == nil && info.IsDir() {
			return candidate, nil
		}
	}
	return "", errors.New("packaged i2pd reseed certificates directory not found")
}

func i2pCertificatesDir() (string, error) {
	return findI2PCertificatesDir([]string{
		"/usr/share/i2pd/certificates",
		"/var/lib/i2pd/certificates",
		"/usr/local/share/i2pd/certificates",
	})
}

func writeI2PDConfig(configPath, tunnelsPath, tunnelsDir string, samPort int, logPath, certsDir string) error {
	if err := os.WriteFile(configPath, []byte(getI2PDConf(samPort, logPath, certsDir)), 0600); err != nil {
		return fmt.Errorf("write i2pd config: %w", err)
	}
	if err := os.WriteFile(tunnelsPath, nil, 0600); err != nil {
		return fmt.Errorf("write empty i2pd tunnels config: %w", err)
	}
	for _, path := range []string{configPath, tunnelsPath} {
		if err := os.Chmod(path, 0600); err != nil {
			return fmt.Errorf("set i2pd config permissions: %w", err)
		}
	}
	if err := os.MkdirAll(tunnelsDir, 0700); err != nil {
		return fmt.Errorf("create empty i2pd tunnels directory: %w", err)
	}
	if err := os.Chmod(tunnelsDir, 0700); err != nil {
		return fmt.Errorf("set i2pd tunnels directory permissions: %w", err)
	}
	entries, err := os.ReadDir(tunnelsDir)
	if err != nil {
		return fmt.Errorf("read i2pd tunnels directory: %w", err)
	}
	if len(entries) != 0 {
		return fmt.Errorf("i2pd tunnels directory must be empty: %s", tunnelsDir)
	}
	return nil
}

func waitForManagedSAM(ctx context.Context, address string, childExited *atomic.Bool, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if childExited.Load() {
			return fmt.Errorf("%w before its SAM bridge became ready", errI2PManagedChildExited)
		}
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			_, err = fmt.Fprintln(conn, "HELLO VERSION MIN=3.1 MAX=3.3")
			if err == nil {
				_, err = readSAMReply(bufio.NewReader(conn), "HELLO REPLY")
			}
			_ = conn.Close()
			if err == nil {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return fmt.Errorf("timed out waiting for managed i2pd SAM bridge at %s", address)
}

// startI2PD launches the dedicated router and drives its eepsite through the
// same SAM session and forwarding path used for an external bridge.
func startI2PD(ctx context.Context, cfg *config.I2PConfig, binary, keysPath string, i2pBackendPort int, svc *I2PService) (string, error) {
	configDir := paths.GetConfigDir()
	dataDir := paths.GetDataDir()
	configPath := filepath.Join(configDir, "i2p", "i2pd.conf")
	tunnelsPath := filepath.Join(configDir, "i2p", "tunnels.conf")
	tunnelsDir := filepath.Join(configDir, "i2p", "tunnels.d")
	pidPath := filepath.Join(dataDir, "i2p", "i2pd.pid")
	if err := reapStaleI2PD(pidPath, binary, configPath); err != nil {
		return "", err
	}
	certsDir, err := i2pCertificatesDir()
	if err != nil {
		return "", err
	}
	samPort, err := util.GetRandomAvailablePort()
	if err != nil {
		return "", fmt.Errorf("allocate private i2pd SAM port: %w", err)
	}
	if err := writeI2PDConfig(configPath, tunnelsPath, tunnelsDir, samPort, filepath.Join(paths.GetLogDir(), "i2pd.log"), certsDir); err != nil {
		return "", err
	}
	cmd := exec.Command(binary,
		"--conf", configPath,
		"--tunconf", tunnelsPath,
		"--tunnelsdir", tunnelsDir,
		"--datadir", filepath.Join(dataDir, "i2p"),
		"--pidfile", pidPath,
	)
	configureI2PChild(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("failed to start i2pd: %w", err)
	}
	svc.i2pd = cmd
	svc.binaryPath = binary
	svc.i2pdExited.Store(false)
	go func(c *exec.Cmd, s *I2PService) {
		_ = c.Wait()
		s.i2pdExited.Store(true)
	}(cmd, svc)
	samAddress := net.JoinHostPort("127.0.0.1", strconv.Itoa(samPort))
	if err := waitForManagedSAM(ctx, samAddress, &svc.i2pdExited, i2pSAMStartupTimeout); err != nil {
		_ = terminateI2PD(cmd, &svc.i2pdExited)
		if errors.Is(err, errI2PManagedChildExited) || ctx.Err() != nil {
			return "", err
		}
		return "", fmt.Errorf("%w; inspect %s: %v", errI2PManagedSAMStartup, filepath.Join(paths.GetLogDir(), "i2pd.log"), err)
	}
	localConfig := *cfg
	localConfig.SAMAddress = samAddress
	return startSAMEepsite(ctx, &localConfig, keysPath, i2pBackendPort, svc)
}

// i2pAddressFromKeysFile derives the .b32.i2p address from the persisted SAM
// private destination used by both I2P provider models.
func i2pAddressFromKeysFile(keysPath string) (string, error) {
	data, err := os.ReadFile(keysPath)
	if err != nil {
		return "", err
	}
	text := string(data)
	if !isI2PBase64(text) {
		return "", fmt.Errorf("persisted I2P destination is not valid I2P base64")
	}
	decoded, err := i2pBase64.DecodeString(text)
	if err != nil {
		return "", err
	}
	dest, err := i2pDestinationPrefix(decoded)
	if err != nil {
		return "", err
	}
	return b32Address(dest), nil
}

// isI2PBase64 reports whether s consists solely of I2P base64 characters, which
// distinguishes a SAM-persisted text destination from a raw binary keyfile.
func isI2PBase64(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '-', r == '~', r == '=':
		default:
			return false
		}
	}
	return true
}

// i2pDestinationPrefix extracts the public Destination prefixing a SAM private
// destination blob. Layout: a 256-byte encryption key, then a
// 128-byte signing key, then a certificate whose 3-byte header carries a type
// byte and a big-endian uint16 payload length.
func i2pDestinationPrefix(data []byte) ([]byte, error) {
	if len(data) < i2pMinDestinationLen {
		return nil, fmt.Errorf("i2p destination too short: %d bytes", len(data))
	}
	certLen := int(binary.BigEndian.Uint16(data[i2pCertHeaderOffset+1 : i2pCertHeaderOffset+3]))
	destLen := i2pMinDestinationLen + certLen
	if len(data) < destLen {
		return nil, fmt.Errorf("i2p destination truncated: have %d bytes, need %d", len(data), destLen)
	}
	return data[:destLen], nil
}

// samDestination pairs the binary public Destination with the base64 private
// destination string SAM expects in SESSION CREATE.
type samDestination struct {
	pub  []byte
	priv string
}

// startSAMEepsite opens a SAMv3 control connection, loads (or generates and
// persists) the destination, creates a STREAM session, and forwards incoming
// streams to the dedicated backend port. Returns the .b32.i2p address.
func startSAMEepsite(ctx context.Context, cfg *config.I2PConfig, keysPath string, i2pBackendPort int, svc *I2PService) (string, error) {
	dialer := &net.Dialer{Timeout: i2pSAMDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", cfg.SAMAddress)
	if err != nil {
		return "", fmt.Errorf("failed to dial SAM %s: %w", cfg.SAMAddress, err)
	}
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(conn)

	// 1. Handshake.
	if _, err := fmt.Fprintf(conn, "HELLO VERSION MIN=3.1 MAX=3.3\n"); err != nil {
		_ = conn.Close()
		return "", err
	}
	if _, err := readSAMReply(r, "HELLO REPLY"); err != nil {
		_ = conn.Close()
		return "", err
	}

	// 2. Load the persisted destination or generate and persist a new one.
	dest, err := loadOrCreateSAMDestination(conn, r, keysPath, cfg.SignatureType)
	if err != nil {
		_ = conn.Close()
		return "", err
	}
	_ = conn.SetDeadline(time.Time{})

	// 3. Create the STREAM session bound to that destination.
	_ = conn.SetDeadline(time.Now().Add(300 * time.Second))
	sessionID := fmt.Sprintf("site-%d", os.Getpid())
	if _, err := fmt.Fprintf(conn, "SESSION CREATE STYLE=STREAM ID=%s DESTINATION=%s "+
		"i2cp.leaseSetEncType=4 inbound.length=%d outbound.length=%d inbound.quantity=%d outbound.quantity=%d\n",
		sessionID, dest.priv, cfg.InboundLength, cfg.OutboundLength, cfg.InboundQuantity, cfg.OutboundQuantity); err != nil {
		_ = conn.Close()
		return "", err
	}
	if fields, err := readSAMReply(r, "SESSION STATUS"); err != nil {
		if fields["RESULT"] == "DUPLICATED_ID" {
			_ = conn.SetDeadline(time.Time{})
			sessionID = fmt.Sprintf("%s-%d", sessionID, time.Now().UnixNano())
			_ = conn.SetDeadline(time.Now().Add(300 * time.Second))
			if _, retryErr := fmt.Fprintf(conn, "SESSION CREATE STYLE=STREAM ID=%s DESTINATION=%s i2cp.leaseSetEncType=4 inbound.length=%d outbound.length=%d inbound.quantity=%d outbound.quantity=%d\n", sessionID, dest.priv, cfg.InboundLength, cfg.OutboundLength, cfg.InboundQuantity, cfg.OutboundQuantity); retryErr == nil {
				_, err = readSAMReply(r, "SESSION STATUS")
			}
		}
		if err != nil {
			_ = conn.Close()
			return "", fmt.Errorf("SESSION CREATE failed: %w", err)
		}
	}
	_ = conn.SetDeadline(time.Time{})
	if err := ctx.Err(); err != nil {
		_ = conn.Close()
		return "", err
	}

	// 4. Keep SESSION CREATE on its control socket and open a separate forward socket.
	forwardConn, err := dialer.DialContext(ctx, "tcp", cfg.SAMAddress)
	if err != nil {
		_ = conn.Close()
		return "", fmt.Errorf("failed to dial SAM forward socket: %w", err)
	}
	_ = forwardConn.SetDeadline(time.Now().Add(10 * time.Second))
	forwardReader := bufio.NewReader(forwardConn)
	if _, err := fmt.Fprintf(forwardConn, "HELLO VERSION MIN=3.1 MAX=3.3\n"); err != nil {
		_ = forwardConn.Close()
		_ = conn.Close()
		return "", err
	}
	if _, err := readSAMReply(forwardReader, "HELLO REPLY"); err != nil {
		_ = forwardConn.Close()
		_ = conn.Close()
		return "", err
	}
	if _, err := fmt.Fprintf(forwardConn, "STREAM FORWARD ID=%s PORT=%d HOST=127.0.0.1 SILENT=true\n", sessionID, i2pBackendPort); err != nil {
		_ = forwardConn.Close()
		_ = conn.Close()
		return "", err
	}
	if _, err := readSAMReply(forwardReader, "STREAM STATUS"); err != nil {
		_ = forwardConn.Close()
		_ = conn.Close()
		return "", err
	}
	_ = forwardConn.SetDeadline(time.Time{})

	// The control connection stays open for the session lifetime.
	svc.samConn = conn
	svc.samForwardConn = forwardConn
	if svc.provider == I2PProviderSAM {
		svc.samAddress = cfg.SAMAddress
	}
	return b32Address(dest.pub), nil
}

// loadOrCreateSAMDestination returns the persisted destination from keysPath, or
// asks the router to generate one and persists it with 0600 permissions so the
// .b32.i2p address survives restarts.
func loadOrCreateSAMDestination(conn net.Conn, r *bufio.Reader, keysPath string, signatureType int) (*samDestination, error) {
	if raw, err := os.ReadFile(keysPath); err == nil {
		priv := string(raw)
		if !isI2PBase64(priv) {
			return nil, fmt.Errorf("persisted i2p destination at %s is not valid I2P base64", keysPath)
		}
		decoded, decErr := i2pBase64.DecodeString(priv)
		if decErr != nil {
			return nil, fmt.Errorf("persisted i2p destination at %s is not valid I2P base64: %w", keysPath, decErr)
		}
		pub, pubErr := i2pDestinationPrefix(decoded)
		if pubErr != nil {
			return nil, fmt.Errorf("persisted i2p destination at %s is malformed: %w", keysPath, pubErr)
		}
		return &samDestination{pub: pub, priv: priv}, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read i2p destination %s: %w", keysPath, err)
	}

	if _, err := fmt.Fprintf(conn, "DEST GENERATE SIGNATURE_TYPE=%d\n", signatureType); err != nil {
		return nil, err
	}
	fields, err := readSAMReply(r, "DEST REPLY")
	if err != nil {
		return nil, err
	}
	priv := fields["PRIV"]
	if priv == "" {
		return nil, fmt.Errorf("SAM DEST REPLY did not contain a private destination")
	}
	decoded, err := i2pBase64.DecodeString(priv)
	if err != nil {
		return nil, fmt.Errorf("SAM returned an unparseable private destination: %w", err)
	}
	pub, err := i2pDestinationPrefix(decoded)
	if err != nil {
		return nil, fmt.Errorf("SAM returned a malformed destination: %w", err)
	}
	dir := filepath.Dir(keysPath)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, fmt.Errorf("create i2p site dir: %w", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, fmt.Errorf("secure i2p site dir: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".site-keys-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary i2p destination file: %w", err)
	}
	tmpPath := tmp.Name()
	installed := false
	defer func() {
		if !installed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("secure temporary i2p destination file: %w", err)
	}
	if _, err := io.WriteString(tmp, priv); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("write temporary i2p destination file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("sync temporary i2p destination file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close temporary i2p destination file: %w", err)
	}
	if err := os.Rename(tmpPath, keysPath); err != nil {
		return nil, fmt.Errorf("persist i2p destination %s: %w", keysPath, err)
	}
	installed = true
	return &samDestination{pub: pub, priv: priv}, nil
}

// readSAMReply reads one SAMv3 reply line, verifies it is the expected message
// type, parses its KEY=VALUE fields, and turns a non-OK RESULT into an error.
func readSAMReply(r *bufio.Reader, expect string) (map[string]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		if line == "" {
			return nil, fmt.Errorf("read SAM %s: %w", expect, err)
		}
		return nil, fmt.Errorf("read SAM %s: %w (partial reply %q)", expect, err, strings.TrimSpace(line))
	}
	line = strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(line, expect) {
		return nil, fmt.Errorf("unexpected SAM reply, expected %q: %s", expect, line)
	}
	fields := parseSAMFields(strings.TrimPrefix(line, expect))
	if result, ok := fields["RESULT"]; ok && result != "OK" {
		if msg := fields["MESSAGE"]; msg != "" {
			return fields, fmt.Errorf("SAM %s failed: %s (%s)", expect, result, msg)
		}
		return fields, fmt.Errorf("SAM %s failed: %s", expect, result)
	}
	return fields, nil
}

// parseSAMFields splits a SAM reply tail into KEY=VALUE pairs, honoring the
// double-quoted values SAM uses for messages containing spaces.
func parseSAMFields(tail string) map[string]string {
	fields := make(map[string]string)
	var token strings.Builder
	inQuotes := false
	flush := func() {
		part := token.String()
		token.Reset()
		if part == "" {
			return
		}
		key, value, found := strings.Cut(part, "=")
		if !found {
			return
		}
		fields[key] = strings.Trim(value, `"`)
	}
	for _, ch := range tail {
		switch {
		case ch == '"':
			inQuotes = !inQuotes
			token.WriteRune(ch)
		case ch == ' ' && !inQuotes:
			flush()
		default:
			token.WriteRune(ch)
		}
	}
	flush()
	return fields
}

// b32Address derives the .b32.i2p address: base32(sha256(destination)) without
// padding, lowercased, plus the ".b32.i2p" suffix.
func b32Address(destBinary []byte) string {
	sum := sha256.Sum256(destBinary)
	enc := base32.StdEncoding.WithPadding(base32.NoPadding)
	return strings.ToLower(enc.EncodeToString(sum[:])) + ".b32.i2p"
}

// startDedicatedI2P creates the eepsite when I2P is enabled AND a provider is
// available. It resolves the provider FIRST (i2pd binary, else a reachable SAM
// bridge); if neither is available it returns an error and NO backend port is
// allocated. Only after a provider is confirmed does it allocate a DEDICATED
// plain loopback listener, mapping .b32.i2p:{virtual_port} to that port.
func startDedicatedI2P(ctx context.Context, cfg *config.I2PConfig, backendPort int) (*I2PService, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, fmt.Errorf("i2p disabled (opt-in) - eepsite not started")
	}

	// Resolve the provider first, before allocating a port or writing files.
	var provider I2PProvider
	i2pdBinary := ""
	if b, err := resolveI2PDBinary(cfg); err == nil {
		provider, i2pdBinary = I2PProviderI2PD, b
	} else if samReachable(cfg.SAMAddress) {
		provider = I2PProviderSAM
	} else {
		return nil, fmt.Errorf("%w (no i2pd binary, SAM %s unreachable)", errI2PNoProvider, cfg.SAMAddress)
	}

	if err := ensureI2PDirs(); err != nil {
		return nil, fmt.Errorf("failed to create i2p directories: %w", err)
	}

	// The eepsite forwards to the running HTTP listener when the caller knows
	// its port. With no port supplied, fall back to the spec's dedicated
	// loopback port, using the same random-unused detection as the server's own
	// port; that port is deliberately not persisted.
	i2pBackendPort := backendPort
	if i2pBackendPort <= 0 {
		allocated, err := util.GetRandomAvailablePort()
		if err != nil {
			return nil, fmt.Errorf("failed to allocate i2p backend port: %w", err)
		}
		i2pBackendPort = allocated
	}

	dataDir := paths.GetDataDir()
	// The destination key persists here and the .b32.i2p address derives from it.
	keysPath := filepath.Join(dataDir, "i2p", "site", "site-keys.dat")

	svc := &I2PService{provider: provider, i2pBackendPort: i2pBackendPort, startedAt: time.Now()}

	switch provider {
	case I2PProviderI2PD:
		addr, err := startI2PD(ctx, cfg, i2pdBinary, keysPath, i2pBackendPort, svc)
		if err != nil {
			_ = svc.Close()
			return nil, err
		}
		svc.eepsiteAddress = addr
	case I2PProviderSAM:
		addr, err := startSAMEepsite(ctx, cfg, keysPath, i2pBackendPort, svc)
		if err != nil {
			return nil, err
		}
		svc.eepsiteAddress = addr
	}

	log.Printf("I2P eepsite started (%s): %s:%d -> 127.0.0.1:%d",
		providerName(provider), svc.eepsiteAddress, cfg.VirtualPort, i2pBackendPort)
	return svc, nil
}

func samConnectionHealthy(conn net.Conn) bool {
	if conn == nil {
		return false
	}
	if err := conn.SetReadDeadline(time.Now().Add(i2pHealthProbeTimeout)); err != nil {
		return false
	}
	var probe [1]byte
	_, err := conn.Read(probe[:])
	if resetErr := conn.SetReadDeadline(time.Time{}); resetErr != nil {
		return false
	}
	if err == nil {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// i2pProviderHealthy checks the managed router where present and both persistent
// SAM sockets, so loss of either session half triggers a full recreation.
func i2pProviderHealthy(service *I2PService) bool {
	if service == nil {
		return false
	}
	if service.provider == I2PProviderI2PD {
		if service.i2pd == nil || service.i2pd.Process == nil {
			return false
		}
		if service.i2pdExited.Load() {
			return false
		}
	} else if service.provider != I2PProviderSAM {
		return false
	}
	return samConnectionHealthy(service.samConn) && samConnectionHealthy(service.samForwardConn)
}

func startI2PWithBackoff(ctx context.Context, provider I2PProvider, delays []time.Duration, start func() (*I2PService, error)) (*I2PService, error) {
	for retry := 0; ; retry++ {
		service, err := start()
		if err == nil || provider != I2PProviderI2PD || !errors.Is(err, errI2PManagedSAMStartup) || retry >= len(delays) {
			return service, err
		}
		delay := delays[retry]
		log.Printf("WARNING: managed i2pd SAM startup failed; retry %d/%d in %s", retry+1, len(delays), delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// I2PManager handles all I2P lifecycle operations. It stores NO backend port:
// the dedicated port is allocated inside startDedicatedI2P, only when I2P is
// enabled AND a provider is available.
type I2PManager struct {
	// opMu serializes start, restart and stop. mu only guards the fields and is never held while
	// a provider bootstraps, so the health endpoint can always read the state (AI.md requirements).
	opMu sync.Mutex
	mu   sync.Mutex
	// starting is true while a provider bootstraps; startingProvider is the provider it uses
	starting         bool
	building         bool
	startingProvider I2PProvider
	service          *I2PService
	config           *config.I2PConfig
	dataDir          string
	ctx              context.Context
	cancel           context.CancelFunc
	lastErr          error
	samProbeFailures int
	backendPort      int
}

// NewI2PManager creates a new I2P manager with the given configuration and
// starts its background health monitor, which restarts an unresponsive
// eepsite the same way the Tor hidden service is kept running - I2P is
// opt-in, but once enabled it must never treat a provider crash as fatal to
// the server (AI.md requirements).
func NewI2PManager(ctx context.Context, cfg *config.I2PConfig) *I2PManager {
	// Close cancels this context, which also stops a provider that is still bootstrapping
	ctx, cancel := context.WithCancel(ctx)
	im := &I2PManager{
		config:  cfg,
		dataDir: filepath.Join(paths.GetDataDir(), "i2p"),
		ctx:     ctx,
		cancel:  cancel,
	}
	go im.monitorLoop(ctx)
	return im
}

// monitorLoop periodically health-checks a running eepsite and restarts it
// if it has died, until ctx is cancelled (process shutdown). Disabled or
// not-yet-started managers are simply skipped each tick - no provider means
// nothing to monitor.
func (im *I2PManager) monitorLoop(ctx context.Context) {
	ticker := time.NewTicker(i2pMonitorInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			im.opMu.Lock()
			im.mu.Lock()
			needsRestart := im.config != nil && im.config.Enabled && im.service != nil
			if needsRestart && im.service.provider == I2PProviderSAM && !samReachable(im.service.samAddress) {
				im.samProbeFailures++
			} else if needsRestart {
				im.samProbeFailures = 0
			}
			if needsRestart {
				needsRestart = !i2pProviderHealthy(im.service) ||
					im.service.provider == I2PProviderSAM && im.samProbeFailures >= 3
			}
			if needsRestart {
				log.Println("I2P provider unresponsive, restarting...")
				if err := im.service.Close(); err != nil {
					log.Printf("Failed to close unresponsive I2P provider: %v", err)
				}
				im.service = nil
				im.samProbeFailures = 0
				if err := im.startLocked(); err != nil {
					log.Printf("Failed to restart I2P: %v", err)
				}
			}
			im.mu.Unlock()
			im.opMu.Unlock()
		}
	}
}

// Restart closes the running provider and starts it again with the current config.
func (im *I2PManager) Restart() error {
	im.opMu.Lock()
	defer im.opMu.Unlock()
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		if err := im.service.Close(); err != nil {
			im.service = nil
			return fmt.Errorf("failed to close I2P provider: %w", err)
		}
		im.service = nil
	}
	if im.config == nil || !im.config.Enabled {
		return nil
	}
	return im.startLocked()
}

// SetBackendPort points the eepsite tunnel at an already-running HTTP listener.
// A zero port keeps the dedicated random loopback port behavior.
func (im *I2PManager) SetBackendPort(port int) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.backendPort = port
}

// StartI2PManager initializes the eepsite if I2P is enabled and a provider is available.
func (im *I2PManager) StartI2PManager() error {
	im.opMu.Lock()
	defer im.opMu.Unlock()
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.startLocked()
}

// resolveI2PProvider names the provider a start would use, without starting anything.
func resolveI2PProvider(cfg *config.I2PConfig) I2PProvider {
	if cfg == nil {
		return I2PProviderNone
	}
	if _, err := resolveI2PDBinary(cfg); err == nil {
		return I2PProviderI2PD
	}
	if samReachable(cfg.SAMAddress) {
		return I2PProviderSAM
	}

	return I2PProviderNone
}

// startLocked starts the provider. Callers hold opMu and mu; mu is released while the provider
// bootstraps (which can take minutes) and held again on return, so status readers never block
// behind a bootstrap.
func (im *I2PManager) startLocked() error {
	cfg, backendPort, ctx := im.config, im.backendPort, im.ctx

	im.starting = true
	im.building = true
	im.startingProvider = resolveI2PProvider(cfg)
	im.lastErr = nil
	im.mu.Unlock()

	service, err := startI2PWithBackoff(ctx, im.startingProvider, i2pManagedStartupRetryDelays, func() (*I2PService, error) {
		return startDedicatedI2P(ctx, cfg, backendPort)
	})

	im.mu.Lock()
	im.starting = false
	im.building = false
	if err != nil {
		im.lastErr = err
		return err
	}
	im.service = service
	im.lastErr = nil

	return nil
}

// UpdateConfig applies new settings and restarts I2P. startDedicatedI2P
// recreates the managed I2P provider with a freshly allocated backend port.
func (im *I2PManager) UpdateConfig(cfg *config.I2PConfig) error {
	im.opMu.Lock()
	defer im.opMu.Unlock()
	im.mu.Lock()
	defer im.mu.Unlock()
	im.config = cfg
	if im.service != nil {
		if err := im.service.Close(); err != nil {
			im.service = nil
			return fmt.Errorf("failed to close I2P provider before updating config: %w", err)
		}
		im.service = nil
	}
	// A config that disables I2P leaves the eepsite down, respecting opt-in.
	if cfg == nil || !cfg.Enabled {
		im.lastErr = nil
		return nil
	}
	return im.startLocked()
}

// RegenerateAddress creates a new random .b32.i2p destination.
func (im *I2PManager) RegenerateAddress() (string, error) {
	im.opMu.Lock()
	defer im.opMu.Unlock()
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		if err := im.service.Close(); err != nil {
			im.service = nil
			return "", fmt.Errorf("failed to close I2P provider before regenerating address: %w", err)
		}
		im.service = nil
	}
	if err := os.RemoveAll(filepath.Join(im.dataDir, "site")); err != nil {
		return "", fmt.Errorf("failed to remove old i2p keys: %w", err)
	}
	if err := im.startLocked(); err != nil {
		return "", err
	}
	return im.service.EepsiteAddress(), nil
}

// EepsiteAddress returns the current .b32.i2p address (empty if not running).
func (im *I2PManager) EepsiteAddress() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		return im.service.EepsiteAddress()
	}
	return ""
}

// I2PCLIStatus reports the eepsite state for the `--status` CLI output
// (AI.md requirements CLI table) without starting anything.
// The returned status is "Running ({provider})", "Disabled", "No Provider", or
// "Error"; address is the persisted .b32.i2p address, empty when none exists.
func I2PCLIStatus(cfg *config.I2PConfig) (string, string) {
	if cfg == nil || !cfg.Enabled {
		return "Disabled", ""
	}

	provider := ""
	if _, err := resolveI2PDBinary(cfg); err == nil {
		provider = providerName(I2PProviderI2PD)
	} else if samReachable(cfg.SAMAddress) {
		provider = providerName(I2PProviderSAM)
	}

	keysPath := filepath.Join(paths.GetDataDir(), "i2p", "site", "site-keys.dat")
	address, addrErr := i2pAddressFromKeysFile(keysPath)

	if provider == "" {
		return "No Provider", address
	}
	if addrErr != nil || address == "" {
		return "Error", ""
	}
	return fmt.Sprintf("Running (%s)", provider), address
}

// IsRunning reports whether an eepsite is currently up.
func (im *I2PManager) IsRunning() bool {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.service != nil && i2pProviderHealthy(im.service)
}

// Enabled reports whether I2P is active on this instance: opted in AND a
// provider was found (PART 13 "Overlay Network Health").
func (im *I2PManager) Enabled() bool {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.enabledLocked()
}

func (im *I2PManager) enabledLocked() bool {
	if im.config == nil || !im.config.Enabled {
		return false
	}
	if errors.Is(im.lastErr, errI2PNoProvider) {
		return false
	}
	// Not started yet: with no provider a start would fail, so the network is not enabled
	if im.service == nil && !im.starting && im.lastErr == nil && resolveI2PProvider(im.config) == I2PProviderNone {
		return false
	}

	return true
}

// Status returns one of the four health-contract words: disabled, starting,
// healthy or unavailable. It never carries error text; details go to the log.
func (im *I2PManager) Status() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if !im.enabledLocked() {
		return "disabled"
	}
	if im.service != nil && i2pProviderHealthy(im.service) {
		return "healthy"
	}
	if im.starting {
		return "starting"
	}
	if im.lastErr != nil || im.service != nil {
		return "unavailable"
	}
	return "starting"
}

// LifecycleState exposes the safe lifecycle value used by public health output.
func (im *I2PManager) LifecycleState() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.config == nil || !im.config.Enabled {
		return "disabled"
	}
	if im.building {
		return "building"
	}
	if im.starting {
		return "starting"
	}
	if im.service != nil && i2pProviderHealthy(im.service) {
		return "running"
	}
	if errors.Is(im.lastErr, errI2PNoProvider) || im.service == nil && resolveI2PProvider(im.config) == I2PProviderNone {
		return "no_provider"
	}
	if im.lastErr != nil || im.service != nil {
		return "error"
	}
	return "starting"
}

// Provider returns the active provider name: i2pd, sam, or none.
func (im *I2PManager) Provider() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		return providerName(im.service.provider)
	}
	if im.starting {
		return providerName(im.startingProvider)
	}
	// Opted in but not started yet (or the start failed): name the provider a start would use
	if im.enabledLocked() {
		return providerName(resolveI2PProvider(im.config))
	}
	return providerName(I2PProviderNone)
}

// BinaryPath returns the resolved i2pd binary path (empty unless Model A runs).
func (im *I2PManager) BinaryPath() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		return im.service.binaryPath
	}
	return ""
}

// SAMAddress returns the SAM bridge address in use (empty unless Model B runs).
func (im *I2PManager) SAMAddress() string {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		return im.service.samAddress
	}
	return ""
}

// StartedAt returns when the eepsite came up (zero time when not running).
func (im *I2PManager) StartedAt() time.Time {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		return im.service.startedAt
	}
	return time.Time{}
}

// UptimeSeconds returns how long the eepsite has been up, 0 when not running.
func (im *I2PManager) UptimeSeconds() int64 {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service == nil || im.service.startedAt.IsZero() {
		return 0
	}
	return int64(time.Since(im.service.startedAt).Seconds())
}

// Close shuts down the provider.
func (im *I2PManager) Close() error {
	if im.cancel != nil {
		im.cancel()
	}
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.service != nil {
		err := im.service.Close()
		im.service = nil
		return err
	}
	return nil
}

// I2P config validation lives solely in config.ValidateI2PConfig (src/config/config.go)
// per AI.md requirements — that is the version production code (admin_i2p.go, config.go's
// own save path) actually calls. A duplicate validator used to live here but only its
// own test ever called it, so it was removed to eliminate the drift risk of two
// independently-maintained copies of the same validation rules.
