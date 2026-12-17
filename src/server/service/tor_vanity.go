package service

import (
	"context"
	"crypto/ed25519"
	"crypto/sha3"
	"encoding/base32"
	"fmt"
	"hash"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// VanityGenerationStatus tracks the status of vanity address generation
type VanityGenerationStatus struct {
	State          string    `json:"state"`
	Running        bool      `json:"running"`
	Prefix         string    `json:"prefix"`
	Workers        int       `json:"workers"`
	StartTime      time.Time `json:"start_time"`
	FinishedAt     time.Time `json:"-"`
	Attempts       uint64    `json:"attempts"`
	Rate           uint64    `json:"rate"`
	ElapsedSeconds int64     `json:"elapsed_seconds"`
	Candidates     []string  `json:"candidates"`
	EstimatedTime  string    `json:"estimated_time"`
	Address        string    `json:"address,omitempty"`
	// Never expose in JSON
	PrivateKey []byte `json:"-"`
	PublicKey  []byte `json:"-"`
}

// VanityGenerator handles vanity .onion address generation
type VanityGenerator struct {
	mu      sync.RWMutex
	status  *VanityGenerationStatus
	dataDir string
	active  bool
	cancel  context.CancelFunc
	done    chan struct{}
	// Channel to notify when generation completes
	notifyCh chan string
}

var vanityAddressPattern = regexp.MustCompile(`^[a-z2-7]{56}\.onion$`)

// NewVanityGenerator creates a new vanity generator
func NewVanityGenerator(dataDir ...string) *VanityGenerator {
	generator := &VanityGenerator{
		done:     make(chan struct{}),
		notifyCh: make(chan string, 1),
	}
	if len(dataDir) > 0 {
		generator.dataDir = dataDir[0]
	}
	close(generator.done)
	return generator
}

// StartVanityGeneration begins generating a vanity address with the given prefix
// Prefix must be 1-6 characters, valid base32 chars only (a-z, 2-7)
func (vg *VanityGenerator) StartVanityGeneration(prefix string) error {
	workers := runtime.NumCPU() - 1
	if workers < 1 {
		workers = 1
	}
	return vg.StartVanityGenerationWorkers(prefix, workers)
}

// StartVanityGenerationWorkers starts a bounded worker pool for one prefix.
func (vg *VanityGenerator) StartVanityGenerationWorkers(prefix string, workers int) error {
	vg.mu.Lock()
	defer vg.mu.Unlock()

	// Validate prefix without normalizing it: uppercase is not an onion prefix.
	if len(prefix) < 1 || len(prefix) > 6 {
		return fmt.Errorf("prefix must be 1-6 characters, got %d", len(prefix))
	}

	// Validate characters (base32: a-z, 2-7)
	for _, c := range prefix {
		if (c < 'a' || c > 'z') && (c < '2' || c > '7') {
			return fmt.Errorf("invalid character in prefix: %c (use only a-z, 2-7)", c)
		}
	}
	if workers == 0 {
		workers = runtime.NumCPU() - 1
		if workers < 1 {
			workers = 1
		}
	}
	if workers < 1 || workers > runtime.NumCPU() {
		return fmt.Errorf("workers must be between 1 and %d", runtime.NumCPU())
	}

	// Check if already running
	if vg.active {
		return fmt.Errorf("vanity generation already in progress for prefix: %s", vg.status.Prefix)
	}

	// Initialize status
	vg.status = &VanityGenerationStatus{
		State:     "running",
		Running:   true,
		Prefix:    prefix,
		Workers:   workers,
		StartTime: time.Now(),
		Attempts:  0,
	}
	vg.active = true

	// Create cancellable context
	ctx, cancel := context.WithCancel(context.Background())
	vg.cancel = cancel
	vg.done = make(chan struct{})

	// Start generation in background
	go vg.generate(ctx, prefix, workers)

	log.Printf("INFO: Started vanity address generation for prefix: %s", prefix)
	return nil
}

// generate runs the actual generation algorithm
func (vg *VanityGenerator) generate(ctx context.Context, prefix string, workers int) {
	updates := time.NewTicker(time.Second)
	defer updates.Stop()
	updatesDone := make(chan struct{})
	go func() {
		defer close(updatesDone)
		for {
			select {
			case <-ctx.Done():
				return
			case <-updates.C:
				vg.updateEstimate()
			}
		}
	}()
	var group sync.WaitGroup
	for index := 0; index < workers; index++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for {
				select {
				case <-ctx.Done():
					return
				default:
					if vg.tryGenerate(ctx, prefix) {
						return
					}
				}
			}
		}()
	}
	group.Wait()
	<-updatesDone
	vg.mu.Lock()
	vg.status.FinishedAt = time.Now()
	elapsed := vg.status.FinishedAt.Sub(vg.status.StartTime).Seconds()
	if elapsed > 0 {
		vg.status.ElapsedSeconds = int64(elapsed)
		vg.status.Rate = uint64(float64(vg.status.Attempts) / elapsed)
	}
	if vg.status != nil && vg.status.Running {
		vg.status.Running = false
		vg.status.State = "idle"
		log.Printf("INFO: Vanity generation cancelled for prefix: %s (attempts: %d)", prefix, vg.status.Attempts)
	}
	address := ""
	if vg.status != nil {
		address = vg.status.Address
	}
	close(vg.done)
	vg.active = false
	vg.mu.Unlock()
	if address != "" {
		select {
		case vg.notifyCh <- address:
		default:
		}
		log.Printf("OK: Found vanity address: %s", address)
	}
}

// tryGenerate attempts to generate one key pair and check if it matches
func (vg *VanityGenerator) tryGenerate(ctx context.Context, prefix string) bool {
	// Generate ed25519 key pair
	publicKey, privateKey, err := ed25519.GenerateKey(nil)
	if err != nil {
		log.Printf("WARNING: Failed to generate key: %v", err)
		return false
	}

	// Convert to v3 onion address
	address := publicKeyToOnionAddress(publicKey)

	// Increment attempt counter
	vg.mu.Lock()
	if vg.status != nil {
		vg.status.Attempts++
	}
	vg.mu.Unlock()

	// Check if it matches the prefix
	if strings.HasPrefix(address, prefix) {
		vg.mu.Lock()
		defer vg.mu.Unlock()
		if vg.status == nil || !vg.status.Running || ctx.Err() != nil {
			return false
		}
		fullAddress := address + ".onion"
		if err := vg.persistCandidate(fullAddress, publicKey, privateKey); err != nil {
			log.Printf("WARNING: failed to save vanity candidate: %v", err)
			return false
		}
		vg.status.Address = fullAddress
		vg.status.PrivateKey = privateKey
		vg.status.PublicKey = publicKey
		vg.status.Running = false
		vg.status.State = "found"
		if vg.cancel != nil {
			vg.cancel()
		}
		return true
	}

	return false
}

// publicKeyToOnionAddress converts an ed25519 public key to a v3 onion address
func publicKeyToOnionAddress(publicKey ed25519.PublicKey) string {
	// v3 onion address format:
	// onion_address = base32(PUBKEY | CHECKSUM | VERSION) + ".onion"
	// CHECKSUM = H(".onion checksum" | PUBKEY | VERSION)[:2]
	// VERSION = 0x03

	const version = byte(0x03)
	checksumConst := []byte(".onion checksum")

	// Calculate checksum
	h := hash.Hash(sha3.New256())
	h.Write(checksumConst)
	h.Write(publicKey)
	h.Write([]byte{version})
	checksum := h.Sum(nil)[:2]

	// Construct address bytes: PUBKEY (32) | CHECKSUM (2) | VERSION (1)
	addressBytes := make([]byte, 0, 35)
	addressBytes = append(addressBytes, publicKey...)
	addressBytes = append(addressBytes, checksum...)
	addressBytes = append(addressBytes, version)

	// Encode to base32 (without padding)
	address := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(addressBytes)

	return strings.ToLower(address)
}

// updateEstimate calculates estimated time remaining based on attempts/sec
func (vg *VanityGenerator) updateEstimate() {
	vg.mu.Lock()
	defer vg.mu.Unlock()

	if !vg.status.Running {
		return
	}

	elapsed := time.Since(vg.status.StartTime).Seconds()
	if elapsed < 1 {
		return
	}

	attemptsPerSec := float64(vg.status.Attempts) / elapsed
	if attemptsPerSec < 1 {
		vg.status.EstimatedTime = "calculating..."
		return
	}

	// Estimate based on probability
	// For base32 (32 chars), each character position has 1/32 probability
	// For prefix length N, expected attempts = 32^N
	prefixLen := len(vg.status.Prefix)
	expectedAttempts := 1.0
	for i := 0; i < prefixLen; i++ {
		expectedAttempts *= 32
	}

	remainingAttempts := expectedAttempts - float64(vg.status.Attempts)
	if remainingAttempts < 0 {
		// At least 10% more
		remainingAttempts = expectedAttempts * 0.1
	}

	estimatedSeconds := remainingAttempts / attemptsPerSec
	vg.status.EstimatedTime = formatDuration(time.Duration(estimatedSeconds) * time.Second)
}

func (vg *VanityGenerator) persistCandidate(address string, publicKey ed25519.PublicKey, privateKey ed25519.PrivateKey) error {
	if vg.dataDir == "" || !vanityAddressPattern.MatchString(address) {
		return fmt.Errorf("vanity candidate destination is unavailable")
	}
	parent := filepath.Join(vg.dataDir, "vanity")
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	if err := os.Chmod(parent, 0700); err != nil {
		return err
	}
	destination := filepath.Join(parent, address)
	temporary, err := os.MkdirTemp(parent, ".candidate-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	manager := NewTorKeyManager(filepath.Dir(temporary))
	if err := manager.writePrivateKey(filepath.Join(temporary, "hs_ed25519_secret_key"), privateKey); err != nil {
		return err
	}
	if err := manager.writePublicKey(filepath.Join(temporary, "hs_ed25519_public_key"), publicKey); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(temporary, "hostname"), []byte(address+"\n"), 0600); err != nil {
		return err
	}
	if err := os.Rename(temporary, destination); err != nil {
		return err
	}
	return nil
}

// CandidatePrivateKeyPath returns the private-key file of a stored candidate.
func (vg *VanityGenerator) CandidatePrivateKeyPath(address string) (string, error) {
	dir := vg.CandidateDirectory(address)
	if dir == "" {
		return "", fmt.Errorf("candidate address is invalid")
	}
	if err := NewTorKeyManager(vg.dataDir).ValidateCandidateDir(dir, address); err != nil {
		return "", fmt.Errorf("candidate is not available")
	}
	keyPath := filepath.Join(dir, "hs_ed25519_secret_key")
	return keyPath, nil
}

func (vg *VanityGenerator) CandidateDirectory(address string) string {
	if !vanityAddressPattern.MatchString(address) {
		return ""
	}
	return filepath.Join(vg.dataDir, "vanity", address)
}

// DeleteCandidate removes only the named generated vanity candidate directory.
func (vg *VanityGenerator) DeleteCandidate(address string) error {
	if !vanityAddressPattern.MatchString(address) {
		return fmt.Errorf("candidate address is invalid")
	}
	return os.RemoveAll(filepath.Join(vg.dataDir, "vanity", address))
}

// formatDuration formats a duration in human-readable form
func formatDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d seconds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d minutes", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%d hours %d minutes", int(d.Hours()), int(d.Minutes())%60)
	}
	days := int(d.Hours() / 24)
	hours := int(d.Hours()) % 24
	return fmt.Sprintf("%d days %d hours", days, hours)
}

// Cancel stops the vanity generation
func (vg *VanityGenerator) Cancel() error {
	vg.mu.Lock()
	defer vg.mu.Unlock()

	if vg.status == nil || !vg.status.Running {
		return fmt.Errorf("no vanity generation in progress")
	}

	if vg.cancel != nil {
		vg.cancel()
	}

	return nil
}

// GetStatus returns the current generation status
func (vg *VanityGenerator) GetStatus() *VanityGenerationStatus {
	vg.mu.RLock()
	defer vg.mu.RUnlock()

	if vg.status == nil {
		return nil
	}

	// Return a copy to avoid race conditions
	statusCopy := *vg.status
	vg.populateProgress(&statusCopy)
	return &statusCopy
}

func (vg *VanityGenerator) populateProgress(status *VanityGenerationStatus) {
	now := status.FinishedAt
	if now.IsZero() {
		now = time.Now()
	}
	if !status.StartTime.IsZero() {
		status.ElapsedSeconds = int64(now.Sub(status.StartTime).Seconds())
		if status.ElapsedSeconds > 0 {
			status.Rate = status.Attempts / uint64(status.ElapsedSeconds)
		}
	}
	status.Candidates = vg.candidateAddresses()
}

func (vg *VanityGenerator) candidateAddresses() []string {
	entries, err := os.ReadDir(filepath.Join(vg.dataDir, "vanity"))
	if err != nil {
		return []string{}
	}
	addresses := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() && vanityAddressPattern.MatchString(entry.Name()) {
			if _, err := vg.CandidatePrivateKeyPath(entry.Name()); err == nil {
				addresses = append(addresses, entry.Name())
			}
		}
	}
	sort.Strings(addresses)
	return addresses
}

func (vg *VanityGenerator) CandidateAddresses() []string {
	return vg.candidateAddresses()
}

// Wait waits for generation to complete or be cancelled
func (vg *VanityGenerator) Wait() {
	<-vg.done
}

// GetNotificationChannel returns a channel that receives the address when generation completes
func (vg *VanityGenerator) GetNotificationChannel() <-chan string {
	return vg.notifyCh
}

// GetKeys returns the generated keys (only if generation completed successfully)
func (vg *VanityGenerator) GetKeys() (publicKey, privateKey []byte, err error) {
	vg.mu.RLock()
	defer vg.mu.RUnlock()

	if vg.status == nil {
		return nil, nil, fmt.Errorf("no generation has been performed")
	}

	if vg.status.Running {
		return nil, nil, fmt.Errorf("generation still in progress")
	}

	if vg.status.Address == "" {
		return nil, nil, fmt.Errorf("generation did not complete successfully")
	}

	return vg.status.PublicKey, vg.status.PrivateKey, nil
}

// EstimateTime provides time estimates for different prefix lengths
func EstimateTime(prefixLength int, attemptsPerSec float64) string {
	if attemptsPerSec == 0 {
		// Default estimate: 100k attempts/sec
		attemptsPerSec = 100000
	}

	expectedAttempts := 1.0
	for i := 0; i < prefixLength; i++ {
		expectedAttempts *= 32
	}

	estimatedSeconds := expectedAttempts / attemptsPerSec
	return formatDuration(time.Duration(estimatedSeconds) * time.Second)
}
