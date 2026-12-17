package util

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/privilege"
)

// FirstRunConfig represents first-run auto-detected configuration
type FirstRunConfig struct {
	SMTPHost     string
	SMTPPort     int
	HTTPPort     int
	SetupToken   string
	IsFirstRun   bool
	IsDockerized bool
	TorEnabled   bool
	OnionAddress string
}

// DetectFirstRun checks if this is the first time the server is running
// AI.md: Database path is {data_dir}/db/server.db
func DetectFirstRun(dataDir string) bool {
	serverDBPath := filepath.Join(dataDir, "db", "server.db")
	_, err := os.Stat(serverDBPath)
	return os.IsNotExist(err)
}

// GenerateSetupToken generates a cryptographically secure one-time setup token
// AI.md: 32 hex characters (128 bits)
func GenerateSetupToken() (string, error) {
	// 128 bits = 16 bytes = 32 hex chars
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return hex.EncodeToString(bytes), nil
}

// HashSetupToken returns SHA-256 hash of the setup token
// AI.md: Setup token stored as SHA-256 hash in {config_dir}/setup_token.txt
func HashSetupToken(token string) string {
	hash := sha256.Sum256([]byte(token))
	return hex.EncodeToString(hash[:])
}

// SaveSetupToken saves the setup token hash to {config_dir}/setup_token.txt
// AI.md: File contains SHA-256 hash of token, not plaintext
func SaveSetupToken(configDir, token string) error {
	// Ensure config directory exists
	dirPerm := os.FileMode(0700)
	if privilege.StartedAsRoot() {
		dirPerm = 0755
	}
	if err := os.MkdirAll(configDir, dirPerm); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	// Hash the token
	hashedToken := HashSetupToken(token)

	// Replace the hash atomically so a crash cannot leave a partial credential.
	tokenPath := filepath.Join(configDir, "setup_token.txt")
	tempFile, err := os.CreateTemp(configDir, ".setup-token-*.tmp")
	if err != nil {
		return fmt.Errorf("failed to create setup token file: %w", err)
	}
	tempPath := tempFile.Name()
	defer func() { _ = os.Remove(tempPath) }()
	if err := tempFile.Chmod(0600); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to secure setup token file: %w", err)
	}
	if _, err := tempFile.WriteString(hashedToken); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to write setup token file: %w", err)
	}
	if err := tempFile.Sync(); err != nil {
		_ = tempFile.Close()
		return fmt.Errorf("failed to sync setup token file: %w", err)
	}
	if err := tempFile.Close(); err != nil {
		return fmt.Errorf("failed to close setup token file: %w", err)
	}
	if err := preserveSetupTokenOwner(tempPath, tokenPath); err != nil {
		return fmt.Errorf("failed to preserve setup token ownership: %w", err)
	}
	if err := os.Rename(tempPath, tokenPath); err != nil {
		return fmt.Errorf("failed to replace setup token file: %w", err)
	}

	return nil
}

// ValidateSetupToken validates a setup token against the stored hash
// AI.md: Compare SHA-256 hash of provided token with stored hash
func ValidateSetupToken(configDir, token string) (bool, error) {
	tokenPath := filepath.Join(configDir, "setup_token.txt")

	// Read stored hash
	storedHash, err := os.ReadFile(tokenPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, fmt.Errorf("setup token file not found")
		}
		return false, fmt.Errorf("failed to read setup token file: %w", err)
	}

	// Hash the provided token and compare
	providedHash := HashSetupToken(strings.TrimSpace(token))
	return providedHash == strings.TrimSpace(string(storedHash)), nil
}

// DeleteSetupToken removes the setup token file after successful setup
// AI.md: File deleted after successful setup completion
func DeleteSetupToken(configDir string) error {
	tokenPath := filepath.Join(configDir, "setup_token.txt")
	if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("failed to delete setup token file: %w", err)
	}
	return nil
}

// SetupTokenExists checks if a setup token file exists
func SetupTokenExists(configDir string) bool {
	tokenPath := filepath.Join(configDir, "setup_token.txt")
	_, err := os.Stat(tokenPath)
	return err == nil
}

// InitializeSetupToken reconciles the file-based setup credential at startup.
// It returns plaintext only when it has just created the hash file; callers
// may disclose that value once only when an interactive operator TTY exists.
func InitializeSetupToken(configDir string, activePrimaryAdmin bool) (string, error) {
	if activePrimaryAdmin {
		if err := DeleteSetupToken(configDir); err != nil {
			return "", err
		}
		return "", nil
	}
	if SetupTokenExists(configDir) {
		return "", nil
	}
	token, err := GenerateSetupToken()
	if err != nil {
		return "", fmt.Errorf("generate setup token: %w", err)
	}
	if err := SaveSetupToken(configDir, token); err != nil {
		return "", fmt.Errorf("save setup token: %w", err)
	}
	return token, nil
}

// smtpDetectTimeout bounds a single TCP connect during auto-detection.
const smtpDetectTimeout = 2 * time.Second

// smtpDetectPorts is the port set AI.md requirements probes for every candidate host.
var smtpDetectPorts = []int{25, 465, 587}

// smtpCandidateHosts returns the AI.md requirements auto-detection host list, in
// priority order, skipping hosts that cannot be resolved on this machine.
func smtpCandidateHosts() []string {
	fqdn := GetFQDN()
	hosts := []string{"127.0.0.1", "172.17.0.1"}
	if gwIP := GetDockerGatewayIP(); gwIP != "" {
		hosts = append(hosts, gwIP)
	}
	if fqdn != "" {
		hosts = append(hosts, fqdn)
	}
	if globalIP := getGlobalIPv4(); globalIP != "" {
		hosts = append(hosts, globalIP)
	}
	if fqdn != "" {
		hosts = append(hosts, "mail."+fqdn, "smtp."+fqdn)
	}

	seen := make(map[string]bool, len(hosts))
	unique := make([]string, 0, len(hosts))
	for _, host := range hosts {
		if host == "" || seen[host] {
			continue
		}
		seen[host] = true
		unique = append(unique, host)
	}
	return unique
}

// smtpHandshake verifies that a reachable endpoint actually speaks SMTP, by
// reading the greeting banner and exchanging an EHLO/HELO command, so a
// non-SMTP listener on port 25 is never reported as a mail server.
func smtpHandshake(addr string) error {
	conn, err := net.DialTimeout("tcp", addr, smtpDetectTimeout)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	if err := conn.SetDeadline(time.Now().Add(smtpDetectTimeout)); err != nil {
		return err
	}

	banner := make([]byte, 512)
	n, err := conn.Read(banner)
	if err != nil {
		return err
	}
	if n == 0 || banner[0] != '2' {
		return fmt.Errorf("no SMTP greeting from %s", addr)
	}

	if _, err := conn.Write([]byte("EHLO wthr\r\n")); err != nil {
		return err
	}
	n, err = conn.Read(banner)
	if err != nil {
		return err
	}
	if n == 0 || banner[0] != '2' {
		return fmt.Errorf("SMTP EHLO rejected by %s", addr)
	}
	return nil
}

// AutoDetectSMTP attempts to auto-detect an available SMTP server
// AI.md requirements: probe each host in priority order, require an SMTP handshake,
// and report no server at all when every candidate fails.
func AutoDetectSMTP() (string, int) {
	for _, host := range smtpCandidateHosts() {
		for _, port := range smtpDetectPorts {
			addr := net.JoinHostPort(host, strconv.Itoa(port))
			if err := smtpHandshake(addr); err == nil {
				return host, port
			}
		}
	}
	return "", 0
}

// SelectRandomPort selects a random port in the 64000-64999 range
func SelectRandomPort() int {
	// Try random ports until we find an available one
	for attempts := 0; attempts < 100; attempts++ {
		port := MinPort + (int(time.Now().UnixNano()) % (MaxPort - MinPort + 1))
		if IsPortAvailable(port) {
			return port
		}
	}
	// Fallback to 64948 if we can't find a random one
	return 64948
}

// NOTE: IsDockerized is defined in host.go

// CreateDefaultServerYML creates server.yml with auto-detected settings
func CreateDefaultServerYML(configPath string, smtpHost string, smtpPort int) error {
	_ = smtpHost
	_ = smtpPort
	return config.GenerateDefaultServerYML(filepath.Dir(configPath), "")
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
