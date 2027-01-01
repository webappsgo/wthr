package util

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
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

// DetectFirstRun checks whether the application has stored data on this node.
func DetectFirstRun(dataDir string) bool {
	serverDBPath := filepath.Join(dataDir, "db", "server.db")
	if _, err := os.Stat(serverDBPath); err == nil || !os.IsNotExist(err) {
		return false
	}
	hasFiles, err := DataDirectoryHasFiles(dataDir)
	return err == nil && !hasFiles
}

func DataDirectoryHasFiles(root string) (bool, error) {
	info, err := os.Stat(root)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() {
		return true, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			return true, nil
		}
		hasFiles, err := DataDirectoryHasFiles(filepath.Join(root, entry.Name()))
		if err != nil {
			return false, err
		}
		if hasFiles {
			return true, nil
		}
	}
	return false, nil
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
	return saveSetupToken(configDir, token, "")
}

// SaveRecoverySetupToken stores a setup token with its recovery authorization scope.
func SaveRecoverySetupToken(configDir, token, scope string) error {
	if scope != "restore" && scope != "credentials" {
		return fmt.Errorf("invalid setup recovery scope")
	}
	return saveSetupToken(configDir, token, scope)
}

func SaveCredentialRecoverySetupToken(configDir, token string, replacedRestore bool) error {
	return saveSetupTokenRecord(configDir, token, "credentials", replacedRestore)
}

func saveSetupToken(configDir, token, scope string) error {
	return saveSetupTokenRecord(configDir, token, scope, false)
}

func saveSetupTokenRecord(configDir, token, scope string, replacedRestore bool) error {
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
	storedToken := hashedToken
	if scope != "" {
		storedToken = "recovery:" + scope + ":" + hashedToken
		if scope == "credentials" && replacedRestore {
			storedToken += "\nreplaced:restore"
		}
	}
	if _, err := tempFile.WriteString(storedToken); err != nil {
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
	storedHashBytes, err := os.ReadFile(tokenPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, fmt.Errorf("setup token file not found")
		}
		return false, fmt.Errorf("failed to read setup token file: %w", err)
	}

	storedHash, _, _, parseErr := parseSetupTokenRecord(string(storedHashBytes))
	if parseErr != nil {
		return false, parseErr
	}
	if !validSetupTokenHash(storedHash) {
		return false, fmt.Errorf("setup token file has an invalid format")
	}
	// Compare fixed-length digests in constant time.
	providedHash := HashSetupToken(strings.TrimSpace(token))
	return subtle.ConstantTimeCompare([]byte(providedHash), []byte(storedHash)) == 1, nil
}

// SetupTokenRecoveryScope returns the recovery scope stored with the token.
func SetupTokenRecoveryScope(configDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "setup_token.txt"))
	if err != nil {
		return "", err
	}
	_, scope, _, err := parseSetupTokenRecord(string(data))
	return scope, err
}

func SetupTokenReplacedRestore(configDir string) (bool, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "setup_token.txt"))
	if err != nil {
		return false, err
	}
	_, _, replacedRestore, err := parseSetupTokenRecord(string(data))
	return replacedRestore, err
}

func SetupTokenRecoveryReference(configDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(configDir, "setup_token.txt"))
	if err != nil {
		return "", err
	}
	hash, _, _, err := parseSetupTokenRecord(string(data))
	if err != nil {
		return "", err
	}
	return hash[:12], nil
}

func parseSetupTokenRecord(value string) (string, string, bool, error) {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	if len(lines) > 2 {
		return "", "", false, fmt.Errorf("setup token file has an invalid format")
	}
	first := strings.TrimSpace(lines[0])
	hash := first
	scope := ""
	if strings.HasPrefix(first, "recovery:") {
		parts := strings.SplitN(first, ":", 3)
		if len(parts) == 3 && (parts[1] == "restore" || parts[1] == "credentials") {
			scope = parts[1]
			hash = parts[2]
		} else if len(parts) == 2 {
			scope = "restore"
			hash = parts[1]
		} else {
			return "", "", false, fmt.Errorf("setup recovery marker has an invalid format")
		}
	}
	if !validSetupTokenHash(hash) {
		return "", "", false, fmt.Errorf("setup token file has an invalid format")
	}
	replacedRestore := false
	if len(lines) == 2 {
		if scope != "credentials" || strings.TrimSpace(lines[1]) != "replaced:restore" {
			return "", "", false, fmt.Errorf("setup token recovery metadata has an invalid format")
		}
		replacedRestore = true
	}
	return hash, scope, replacedRestore, nil
}

func validSetupTokenHash(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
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
		scope, err := SetupTokenRecoveryScope(configDir)
		if err == nil && scope != "" {
			return "", nil
		}
		if err != nil && SetupTokenExists(configDir) {
			return "", err
		}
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
