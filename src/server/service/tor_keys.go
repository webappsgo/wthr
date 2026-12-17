package service

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var torOnionAddressPattern = regexp.MustCompile(`^[a-z2-7]{56}\.onion$`)

// TorKeyManager handles Tor hidden service key operations
type TorKeyManager struct {
	dataDir string
}

// NewTorKeyManager creates a new key manager
func NewTorKeyManager(dataDir string) *TorKeyManager {
	return &TorKeyManager{
		dataDir: dataDir,
	}
}

// ExportKeys exports the current Tor hidden service keys
func (km *TorKeyManager) ExportKeys() (publicKey, privateKey []byte, err error) {
	keysDir := filepath.Join(km.dataDir, "site")

	// Read private key
	privKeyPath := filepath.Join(keysDir, "hs_ed25519_secret_key")
	privKeyData, err := os.ReadFile(privKeyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read private key: %w", err)
	}

	// Read public key
	pubKeyPath := filepath.Join(keysDir, "hs_ed25519_public_key")
	pubKeyData, err := os.ReadFile(pubKeyPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read public key: %w", err)
	}

	// Tor keys have a 32-byte header, actual key starts at byte 32
	if len(privKeyData) < 96 {
		return nil, nil, fmt.Errorf("invalid private key file: too short")
	}
	if len(pubKeyData) < 64 {
		return nil, nil, fmt.Errorf("invalid public key file: too short")
	}

	// Extract actual keys (skip 32-byte header)
	actualPrivKey := privKeyData[32:96]
	actualPubKey := pubKeyData[32:64]

	return actualPubKey, actualPrivKey, nil
}

// ImportKeys imports Tor hidden service keys from raw bytes
func (km *TorKeyManager) ImportKeys(publicKey, privateKey []byte) error {
	normalizedPrivKey, err := normalizeTorPrivateKey(privateKey)
	if err != nil {
		return err
	}
	if len(publicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid public key length: got %d, want %d", len(publicKey), ed25519.PublicKeySize)
	}

	// Verify key pair consistency
	pubFromPriv := normalizedPrivKey.Public().(ed25519.PublicKey)
	for i := range publicKey {
		if publicKey[i] != pubFromPriv[i] {
			return fmt.Errorf("public key does not match private key")
		}
	}

	// Create keys directory
	keysDir := filepath.Join(km.dataDir, "site")
	if err := os.MkdirAll(keysDir, 0700); err != nil {
		return fmt.Errorf("failed to create keys directory: %w", err)
	}

	if err := km.writePrivateKey(filepath.Join(keysDir, "hs_ed25519_secret_key"), normalizedPrivKey); err != nil {
		return fmt.Errorf("failed to write private key: %w", err)
	}

	if err := km.writePublicKey(filepath.Join(keysDir, "hs_ed25519_public_key"), publicKey); err != nil {
		return fmt.Errorf("failed to write public key: %w", err)
	}

	// Write hostname file
	address := publicKeyToOnionAddress(publicKey)
	hostnameFile := filepath.Join(keysDir, "hostname")
	if err := os.WriteFile(hostnameFile, []byte(address+".onion\n"), 0600); err != nil {
		return fmt.Errorf("failed to write hostname file: %w", err)
	}

	return nil
}

// ImportCandidateDir moves one verified candidate's Tor files into the live site directory.
func (km *TorKeyManager) ImportCandidateDir(candidateDir, address string) error {
	if err := km.ValidateCandidateDir(candidateDir, address); err != nil {
		return err
	}
	resolvedCandidate, err := filepath.Abs(candidateDir)
	if err != nil {
		return err
	}
	siteDir := filepath.Join(km.dataDir, "site")
	if err := os.MkdirAll(siteDir, 0700); err != nil {
		return err
	}
	for _, name := range []string{"hs_ed25519_secret_key", "hs_ed25519_public_key", "hostname"} {
		if err := os.Rename(filepath.Join(resolvedCandidate, name), filepath.Join(siteDir, name)); err != nil {
			return fmt.Errorf("failed to move candidate file %s: %w", name, err)
		}
	}
	return nil
}

func (km *TorKeyManager) ValidateCandidateDir(candidateDir, address string) error {
	if !torOnionAddressPattern.MatchString(address) || candidateDir == "" {
		return fmt.Errorf("candidate address is invalid")
	}
	resolvedCandidate, err := filepath.Abs(candidateDir)
	if err != nil {
		return err
	}
	expectedCandidate, err := filepath.Abs(filepath.Join(km.dataDir, "vanity", address))
	if err != nil {
		return err
	}
	if resolvedCandidate != expectedCandidate {
		return fmt.Errorf("candidate directory does not match address")
	}
	dirInfo, err := os.Lstat(resolvedCandidate)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm() != 0700 {
		return fmt.Errorf("candidate directory is unavailable or has invalid permissions")
	}
	hostname, err := os.ReadFile(filepath.Join(resolvedCandidate, "hostname"))
	if err != nil || strings.TrimSpace(string(hostname)) != address {
		return fmt.Errorf("candidate hostname does not match address")
	}
	secret, err := os.ReadFile(filepath.Join(resolvedCandidate, "hs_ed25519_secret_key"))
	if err != nil || len(secret) != 96 || !bytes.HasPrefix(secret, torSecretKeyHeader()) {
		return fmt.Errorf("candidate secret key has an invalid Tor format")
	}
	public, err := os.ReadFile(filepath.Join(resolvedCandidate, "hs_ed25519_public_key"))
	if err != nil || len(public) != 64 || !bytes.HasPrefix(public, torPublicKeyHeader()) {
		return fmt.Errorf("candidate public key has an invalid Tor format")
	}
	privateKey := ed25519.PrivateKey(secret[32:])
	publicKey := ed25519.PublicKey(public[32:])
	if !bytes.Equal(privateKey.Public().(ed25519.PublicKey), publicKey) || publicKeyToOnionAddress(publicKey)+".onion" != address {
		return fmt.Errorf("candidate key material does not match its hostname")
	}
	for _, name := range []string{"hs_ed25519_secret_key", "hs_ed25519_public_key", "hostname"} {
		info, statErr := os.Lstat(filepath.Join(resolvedCandidate, name))
		if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return fmt.Errorf("candidate file %s is unavailable or has invalid permissions", name)
		}
	}
	return nil
}

// ImportFileToCandidate validates a Tor secret-key file or mkp224o zip and stores it as a candidate.
func (km *TorKeyManager) ImportFileToCandidate(sourcePath string) (string, error) {
	file, err := os.Open(sourcePath)
	if err != nil {
		return "", err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return "", err
	}
	var secret []byte
	var public []byte
	var hostname []byte
	if zipReader, zipErr := zip.NewReader(file, info.Size()); zipErr == nil {
		seen := make(map[string]bool, 3)
		for _, entry := range zipReader.File {
			if entry.FileInfo().IsDir() {
				continue
			}
			name := filepath.Base(entry.Name)
			if name != "hs_ed25519_secret_key" && name != "hs_ed25519_public_key" && name != "hostname" {
				continue
			}
			if seen[name] {
				_ = file.Close()
				return "", fmt.Errorf("key archive contains duplicate %s files", name)
			}
			seen[name] = true
			if entry.UncompressedSize64 > 4096 {
				_ = file.Close()
				return "", fmt.Errorf("imported Tor key file is too large")
			}
			content, openErr := entry.Open()
			if openErr != nil {
				_ = file.Close()
				return "", openErr
			}
			data, readErr := io.ReadAll(io.LimitReader(content, 4097))
			closeErr := content.Close()
			if readErr != nil || closeErr != nil || len(data) > 4096 {
				_ = file.Close()
				return "", fmt.Errorf("imported Tor key file could not be read safely")
			}
			switch name {
			case "hs_ed25519_secret_key":
				secret = data
			case "hs_ed25519_public_key":
				public = data
			case "hostname":
				hostname = data
			}
		}
		_ = file.Close()
		if len(secret) == 0 || len(public) == 0 || len(hostname) == 0 {
			return "", fmt.Errorf("key archive must contain the secret key, public key, and hostname")
		}
	} else {
		data, readErr := io.ReadAll(io.LimitReader(file, 4097))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil || len(data) > 4096 {
			return "", fmt.Errorf("imported Tor key file could not be read safely")
		}
		secret = data
	}
	privateKey, err := parseTorPrivateKey(secret)
	if err != nil {
		return "", err
	}
	publicKey := privateKey.Public().(ed25519.PublicKey)
	address := publicKeyToOnionAddress(publicKey) + ".onion"
	if len(public) > 0 {
		if len(public) != 64 || !bytes.HasPrefix(public, torPublicKeyHeader()) || !bytes.Equal(public[32:], publicKey) {
			return "", fmt.Errorf("imported public key does not match the secret key")
		}
	}
	if len(hostname) > 0 && strings.TrimSpace(string(hostname)) != address {
		return "", fmt.Errorf("imported hostname does not match the secret key")
	}
	parent := filepath.Join(km.dataDir, "vanity")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return "", err
	}
	if err := os.Chmod(parent, 0700); err != nil {
		return "", err
	}
	temporary, err := os.MkdirTemp(parent, ".candidate-import-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	if err := km.writePrivateKey(filepath.Join(temporary, "hs_ed25519_secret_key"), privateKey); err != nil {
		return "", err
	}
	if err := km.writePublicKey(filepath.Join(temporary, "hs_ed25519_public_key"), publicKey); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(temporary, "hostname"), []byte(address+"\n"), 0600); err != nil {
		return "", err
	}
	if err := os.Rename(temporary, filepath.Join(parent, address)); err != nil {
		return "", err
	}
	return address, nil
}

func parseTorPrivateKey(data []byte) (ed25519.PrivateKey, error) {
	if len(data) == 96 && bytes.HasPrefix(data, torSecretKeyHeader()) {
		return ed25519.PrivateKey(data[32:]), nil
	}
	if len(data) == 64 && bytes.HasPrefix(data, torSecretKeyHeader()) {
		return ed25519.NewKeyFromSeed(data[32:]), nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); err == nil {
		if len(decoded) == ed25519.PrivateKeySize {
			return ed25519.PrivateKey(decoded), nil
		}
		if len(decoded) == ed25519.SeedSize {
			return ed25519.NewKeyFromSeed(decoded), nil
		}
	}
	return nil, fmt.Errorf("unsupported Tor secret key format")
}

// writePrivateKey writes a private key in Tor's format
func (km *TorKeyManager) writePrivateKey(path string, key []byte) error {
	// Tor private key format: a 32-byte header followed by the expanded key.
	header := torSecretKeyHeader()

	data := make([]byte, 0, len(header)+len(key))
	data = append(data, header[:32]...)
	data = append(data, key...)

	return os.WriteFile(path, data, 0600)
}

// writePublicKey writes a public key in Tor's format
func (km *TorKeyManager) writePublicKey(path string, key []byte) error {
	// Tor public key format:
	// 32 bytes: "== ed25519v1-public: type0 =="
	// 32 bytes: actual public key
	header := torPublicKeyHeader()

	data := make([]byte, 0, 64)
	data = append(data, header[:32]...)
	data = append(data, key...)

	return os.WriteFile(path, data, 0600)
}

func torSecretKeyHeader() []byte {
	header := []byte("== ed25519v1-secret: type0 ==")
	return append(header, make([]byte, 32-len(header))...)
}

func torPublicKeyHeader() []byte {
	header := []byte("== ed25519v1-public: type0 ==")
	return append(header, make([]byte, 32-len(header))...)
}

// ImportFromFile imports keys from a Tor key file
func (km *TorKeyManager) ImportFromFile(filepath string) error {
	data, err := os.ReadFile(filepath)
	if err != nil {
		return fmt.Errorf("failed to read file: %w", err)
	}

	// Check if it's a PEM file
	if block, _ := pem.Decode(data); block != nil {
		// Handle PEM format
		return fmt.Errorf("PEM format not yet supported")
	}

	if bytes.HasPrefix(data, torSecretKeyHeader()) {
		privKey, parseErr := parseTorPrivateKey(data)
		if parseErr != nil {
			return parseErr
		}
		return km.ImportKeys(privKey.Public().(ed25519.PublicKey), privKey)
	}
	if bytes.HasPrefix(data, torPublicKeyHeader()) {
		return fmt.Errorf("cannot import public key alone, need private key")
	}

	// Try base64 decode
	decoded, err := base64.StdEncoding.DecodeString(string(data))
	if err == nil && len(decoded) == ed25519.PrivateKeySize {
		privKey := ed25519.PrivateKey(decoded)
		pubKey := privKey.Public().(ed25519.PublicKey)
		return km.ImportKeys(pubKey, decoded)
	}

	return fmt.Errorf("unsupported key file format")
}

func normalizeTorPrivateKey(privateKey []byte) (ed25519.PrivateKey, error) {
	switch len(privateKey) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(privateKey), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(privateKey), nil
	default:
		return nil, fmt.Errorf(
			"invalid private key length: got %d, want %d-byte seed or %d-byte private key",
			len(privateKey),
			ed25519.SeedSize,
			ed25519.PrivateKeySize,
		)
	}
}

// GetCurrentAddress returns the current .onion address
func (km *TorKeyManager) GetCurrentAddress() (string, error) {
	hostnameFile := filepath.Join(km.dataDir, "site", "hostname")
	data, err := os.ReadFile(hostnameFile)
	if err != nil {
		return "", fmt.Errorf("failed to read hostname file: %w", err)
	}

	return string(data), nil
}

// DeleteKeys removes all Tor hidden service keys
func (km *TorKeyManager) DeleteKeys() error {
	keysDir := filepath.Join(km.dataDir, "site")
	return os.RemoveAll(keysDir)
}

// DeleteSiteIdentity removes only the three Tor hidden-service identity files.
func (km *TorKeyManager) DeleteSiteIdentity() error {
	for _, name := range []string{"hs_ed25519_secret_key", "hs_ed25519_public_key", "hostname"} {
		if err := os.Remove(filepath.Join(km.dataDir, "site", name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to remove Tor identity file %s: %w", name, err)
		}
	}
	return nil
}

// KeysExist checks if Tor keys already exist
func (km *TorKeyManager) KeysExist() bool {
	privKeyPath := filepath.Join(km.dataDir, "site", "hs_ed25519_secret_key")
	pubKeyPath := filepath.Join(km.dataDir, "site", "hs_ed25519_public_key")

	_, err1 := os.Stat(privKeyPath)
	_, err2 := os.Stat(pubKeyPath)

	return err1 == nil && err2 == nil
}
