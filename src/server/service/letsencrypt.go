package service

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge"
	"github.com/go-acme/lego/v4/challenge/dns01"
	"github.com/go-acme/lego/v4/challenge/tlsalpn01"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"

	"github.com/webappsgo/wthr/src/ssl"
	"github.com/webappsgo/wthr/src/util"
)

// ChallengeCertSink receives the certificate a TLS-ALPN-01 validation handshake must be
// answered with. The HTTPS listener implements it, so the challenge is answered on the
// running server instead of a second socket on port 443.
type ChallengeCertSink interface {
	SetChallengeCertificate(domain string, cert *tls.Certificate)
	ClearChallengeCertificate(domain string)
}

// TLSALPN01Provider is the in-process TLS-ALPN-01 challenge provider (RFC 8737).
type TLSALPN01Provider struct {
	sink ChallengeCertSink
}

// Present builds the challenge certificate for domain and hands it to the listener.
func (p *TLSALPN01Provider) Present(domain, token, keyAuth string) error {
	cert, err := tlsalpn01.ChallengeCert(domain, keyAuth)
	if err != nil {
		return fmt.Errorf("failed to build the TLS-ALPN-01 certificate: %w", err)
	}
	p.sink.SetChallengeCertificate(domain, cert)
	return nil
}

// CleanUp removes the challenge certificate once validation is over.
func (p *TLSALPN01Provider) CleanUp(domain, token, keyAuth string) error {
	p.sink.ClearChallengeCertificate(domain)
	return nil
}

// LetsEncryptService manages Let's Encrypt certificates
// AI.md requirements: built-in Let's Encrypt support with all 3 challenge types
type LetsEncryptService struct {
	client           *lego.Client
	renewalTransport *renewalDeadlineTransport
	user             *LEUser
	certsDir         string
	autoRenew        bool
	renewalDays      int
	mu               sync.RWMutex

	// Challenge providers
	http01Provider    *HTTP01Provider
	dns01Provider     *DNS01Provider
	dnsSolver         challenge.Provider
	tlsALPN01Provider *TLSALPN01Provider
}

const defaultRenewalDays = 30
const sslRenewalTimeout = 60 * time.Second

// LEUser represents a Let's Encrypt user account
type LEUser struct {
	Email        string
	Registration *registration.Resource
	key          crypto.PrivateKey
}

// GetEmail returns user email
func (u *LEUser) GetEmail() string {
	return u.Email
}

// GetRegistration returns user registration resource
func (u *LEUser) GetRegistration() *registration.Resource {
	return u.Registration
}

// GetPrivateKey returns user private key
func (u *LEUser) GetPrivateKey() crypto.PrivateKey {
	return u.key
}

// globalHTTP01Provider is the package-level singleton used by the gin route handler.
// Initialized on first call to NewLetsEncryptService; safe for concurrent use.
var globalHTTP01Provider = NewHTTP01Provider()

// GetGlobalHTTP01Provider returns the singleton HTTP-01 challenge provider so that
// the application server can serve /.well-known/acme-challenge/ responses.
func GetGlobalHTTP01Provider() *HTTP01Provider {
	return globalHTTP01Provider
}

// HTTP01Provider implements HTTP-01 challenge
// AI.md requirements: HTTP-01 challenge support
type HTTP01Provider struct {
	mu     sync.RWMutex
	tokens map[string]string
}

func NewHTTP01Provider() *HTTP01Provider {
	return &HTTP01Provider{
		tokens: make(map[string]string),
	}
}

// Present implements the challenge.Provider interface
func (p *HTTP01Provider) Present(domain, token, keyAuth string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tokens[token] = keyAuth
	return nil
}

// CleanUp implements the challenge.Provider interface
func (p *HTTP01Provider) CleanUp(domain, token, keyAuth string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.tokens, token)
	return nil
}

// GetKeyAuth returns the key authorization for a token
func (p *HTTP01Provider) GetKeyAuth(token string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	keyAuth, ok := p.tokens[token]
	return keyAuth, ok
}

// DNS01Provider implements the manual DNS-01 mode: it records the TXT values the
// operator must publish themselves. It is used only when no lego DNS provider is
// configured (AI.md requirements DNS-01 Provider Configuration).
type DNS01Provider struct {
	mu      sync.RWMutex
	records map[string]string
}

func NewDNS01Provider() *DNS01Provider {
	return &DNS01Provider{
		records: make(map[string]string),
	}
}

// Present implements the challenge.Provider interface
func (p *DNS01Provider) Present(domain, token, keyAuth string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	info := dns01.GetChallengeInfo(domain, keyAuth)
	p.records[info.EffectiveFQDN] = info.Value

	return nil
}

// CleanUp implements the challenge.Provider interface
func (p *DNS01Provider) CleanUp(domain, token, keyAuth string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	info := dns01.GetChallengeInfo(domain, keyAuth)
	delete(p.records, info.EffectiveFQDN)

	return nil
}

// Timeout returns the timeout for DNS propagation
func (p *DNS01Provider) Timeout() (timeout, interval time.Duration) {
	return 120 * time.Second, 2 * time.Second
}

// GetDNSRecords returns all pending DNS records for manual configuration
func (p *DNS01Provider) GetDNSRecords() map[string]string {
	p.mu.RLock()
	defer p.mu.RUnlock()

	records := make(map[string]string, len(p.records))
	for k, v := range p.records {
		records[k] = v
	}
	return records
}

// NewLetsEncryptService creates a new Let's Encrypt service
func NewLetsEncryptService(email, certsDir string, staging bool) (*LetsEncryptService, error) {
	// Create certificates directory
	if err := os.MkdirAll(certsDir, 0700); err != nil {
		return nil, fmt.Errorf("failed to create certs directory: %w", err)
	}

	// Create or load user account
	user, err := loadOrCreateUser(email, certsDir)
	if err != nil {
		return nil, fmt.Errorf("failed to create/load user: %w", err)
	}

	// Create ACME client configuration
	config := lego.NewConfig(user)

	// Use Let's Encrypt staging or production
	if staging {
		config.CADirURL = lego.LEDirectoryStaging
	} else {
		config.CADirURL = lego.LEDirectoryProduction
	}

	config.Certificate.KeyType = certcrypto.RSA2048
	renewalTransport := newRenewalDeadlineTransport(config.HTTPClient.Transport)
	config.HTTPClient.Transport = renewalTransport

	// Create ACME client
	client, err := lego.NewClient(config)
	if err != nil {
		return nil, fmt.Errorf("failed to create ACME client: %w", err)
	}

	// Register user if not already registered
	if user.Registration == nil {
		reg, err := client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true})
		if err != nil {
			return nil, fmt.Errorf("failed to register user: %w", err)
		}
		user.Registration = reg

		// Save registration
		if err := saveUser(user, certsDir); err != nil {
			return nil, fmt.Errorf("failed to save registration: %w", err)
		}
	}

	service := &LetsEncryptService{
		client:           client,
		renewalTransport: renewalTransport,
		user:             user,
		certsDir:         certsDir,
		autoRenew:        true,
		// AI.md requirements: renew app-managed certificates when 30 days or fewer remain.
		renewalDays: defaultRenewalDays,
	}

	// Initialize challenge providers (reuse the global HTTP-01 provider so the gin
	// route handler at /.well-known/acme-challenge/ can serve the responses).
	service.http01Provider = globalHTTP01Provider
	service.dns01Provider = NewDNS01Provider()

	return service, nil
}

// SetChallengeCertSink connects the TLS-ALPN-01 challenge to the HTTPS listener.
func (s *LetsEncryptService) SetChallengeCertSink(sink ChallengeCertSink) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tlsALPN01Provider = &TLSALPN01Provider{sink: sink}
}

// SetupChallenges configures the challenge providers
func (s *LetsEncryptService) SetupChallenges(challengeType string) error {
	switch challengeType {
	case "http-01":
		// HTTP-01 challenge: use our in-process provider so that the gin route at
		// /.well-known/acme-challenge/ serves the key-authorization responses.
		// Using lego's http01.NewProviderServer would bind a second listener on port 80
		// which conflicts with the running app server.
		if err := s.client.Challenge.SetHTTP01Provider(s.http01Provider); err != nil {
			return fmt.Errorf("failed to setup HTTP-01: %w", err)
		}

	case "tls-alpn-01":
		// TLS-ALPN-01 is answered by the running HTTPS listener (lego's own provider server
		// would bind a second socket on port 443)
		if s.tlsALPN01Provider == nil {
			return fmt.Errorf("TLS-ALPN-01 needs the HTTPS listener: serve HTTPS first")
		}
		if err := s.client.Challenge.SetTLSALPN01Provider(s.tlsALPN01Provider); err != nil {
			return fmt.Errorf("failed to setup TLS-ALPN-01: %w", err)
		}

	case "dns-01":
		var solver challenge.Provider = s.dns01Provider
		if s.dnsSolver != nil {
			solver = s.dnsSolver
		}
		if err := s.client.Challenge.SetDNS01Provider(solver); err != nil {
			return fmt.Errorf("failed to setup DNS-01: %w", err)
		}

	default:
		return fmt.Errorf("unsupported challenge type: %s", challengeType)
	}

	return nil
}

// ObtainCertificate obtains a new certificate
func (s *LetsEncryptService) ObtainCertificate(domain string, altNames []string, challengeType string) (*certificate.Resource, error) {
	if !util.IsValidSSLHost(domain) {
		return nil, fmt.Errorf("certificate domain is invalid")
	}
	for _, altName := range altNames {
		if !util.IsValidSSLHost(altName) {
			return nil, fmt.Errorf("certificate alternate domain is invalid")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	// Setup challenge
	if err := s.SetupChallenges(challengeType); err != nil {
		return nil, err
	}

	// Prepare domains list
	domains := []string{domain}
	if len(altNames) > 0 {
		domains = append(domains, altNames...)
	}

	// Request certificate
	request := certificate.ObtainRequest{
		Domains: domains,
		Bundle:  true,
	}

	cert, err := s.client.Certificate.Obtain(request)
	if err != nil {
		return nil, fmt.Errorf("failed to obtain certificate: %w", err)
	}

	// Save certificate to disk
	if err := s.saveCertificate(domain, cert); err != nil {
		return nil, fmt.Errorf("failed to save certificate: %w", err)
	}

	return cert, nil
}

// RenewCertificate renews an existing certificate
func (s *LetsEncryptService) RenewCertificate(domain string, challengeType string) (*certificate.Resource, error) {
	if !util.IsValidSSLHost(domain) {
		return nil, fmt.Errorf("certificate domain is invalid")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.renewalTransport != nil {
		defer s.renewalTransport.end(s.renewalTransport.begin(sslRenewalTimeout))
	}

	// Load existing certificate
	cert, err := s.loadCertificate(domain)
	if err != nil {
		return nil, fmt.Errorf("failed to load certificate: %w", err)
	}

	// Setup challenge
	if err := s.SetupChallenges(challengeType); err != nil {
		return nil, err
	}

	// Renew certificate
	renewed, err := s.client.Certificate.RenewWithOptions(*cert, &certificate.RenewOptions{
		Bundle: true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to renew certificate: %w", err)
	}

	// Save renewed certificate
	if err := s.saveCertificate(domain, renewed); err != nil {
		return nil, fmt.Errorf("failed to save renewed certificate: %w", err)
	}
	return renewed, nil
}

// RevokeCertificate revokes a certificate
func (s *LetsEncryptService) RevokeCertificate(domain string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	cert, err := s.loadCertificate(domain)
	if err != nil {
		return fmt.Errorf("failed to load certificate: %w", err)
	}

	if err := s.client.Certificate.Revoke(cert.Certificate); err != nil {
		return fmt.Errorf("failed to revoke certificate: %w", err)
	}

	return nil
}

// CheckRenewal checks if a certificate needs renewal
// AI.md requirements: auto-renewal system
func (s *LetsEncryptService) CheckRenewal(domain string) (bool, int, error) {
	cert, err := s.loadCertificate(domain)
	if err != nil {
		return false, 0, err
	}

	// Parse certificate to get expiry
	block, _ := pem.Decode(cert.Certificate)
	if block == nil {
		return false, 0, fmt.Errorf("failed to decode certificate")
	}

	x509Cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return false, 0, fmt.Errorf("failed to parse certificate: %w", err)
	}

	// Calculate days remaining
	daysRemaining := int(time.Until(x509Cert.NotAfter).Hours() / 24)

	// Need renewal if less than configured days remaining
	needsRenewal := daysRemaining <= s.renewalDays

	return needsRenewal, daysRemaining, nil
}

// NextRenewalCheck returns the next 03:00 local time strictly after now.
// AI.md requirements: the ssl_renewal check runs daily at 03:00, not on an
// arbitrary offset from process start.
func NextRenewalCheck(now time.Time) time.Time {
	next := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, now.Location())
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// StartAutoRenewal starts the auto-renewal background service
// AI.md requirements: check daily at 03:00, renew when 30 days or fewer remain.
func (s *LetsEncryptService) StartAutoRenewal(domains []string, challengeType string) {
	go func() {
		for {
			timer := time.NewTimer(time.Until(NextRenewalCheck(time.Now())))
			<-timer.C
			timer.Stop()

			for _, domain := range domains {
				needsRenewal, daysRemaining, err := s.CheckRenewal(domain)
				if err != nil {
					fmt.Printf("Error checking renewal for %s: %v\n", domain, err)
					continue
				}

				if needsRenewal {
					fmt.Printf("Certificate for %s needs renewal (%d days remaining)\n", domain, daysRemaining)
					if _, err := s.RenewCertificate(domain, challengeType); err != nil {
						fmt.Printf("Failed to renew certificate for %s: %v\n", domain, err)
					} else {
						fmt.Printf("Successfully renewed certificate for %s\n", domain)
					}
				}
			}
		}
	}()
}

// GetHTTP01Provider returns the HTTP-01 challenge provider for webhook handling
func (s *LetsEncryptService) GetHTTP01Provider() *HTTP01Provider {
	return s.http01Provider
}

// GetPendingDNSRecords returns the TXT records the operator must publish when running
// DNS-01 in manual mode. It is empty when a lego DNS provider handles the records.
func (s *LetsEncryptService) GetPendingDNSRecords() map[string]string {
	return s.dns01Provider.GetDNSRecords()
}

// Helper: Per-domain certificate directory
// AI.md requirements: app-managed certificates live in {config_dir}/ssl/letsencrypt/{fqdn}/,
// mirroring the certbot layout, with fullchain.pem and privkey.pem inside.
func (s *LetsEncryptService) certPaths(domain string) (certPath, keyPath, dir string) {
	dir = filepath.Join(s.certsDir, sanitizeDomain(domain))
	return filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem"), dir
}

// Helper: Save certificate to disk
func (s *LetsEncryptService) saveCertificate(domain string, cert *certificate.Resource) error {
	certPath, keyPath, dir := s.certPaths(domain)

	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}

	// Save certificate
	if err := os.WriteFile(certPath, cert.Certificate, 0600); err != nil {
		return err
	}

	// Save private key
	if err := os.WriteFile(keyPath, cert.PrivateKey, 0600); err != nil {
		return err
	}

	return nil
}

// Helper: Load certificate from disk
func (s *LetsEncryptService) loadCertificate(domain string) (*certificate.Resource, error) {
	certPath, keyPath, _ := s.certPaths(domain)

	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}

	keyPEM, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, err
	}

	return &certificate.Resource{
		Domain:      domain,
		Certificate: certPEM,
		PrivateKey:  keyPEM,
	}, nil
}

// Helper: Load or create user account
func loadOrCreateUser(email, certsDir string) (*LEUser, error) {
	accountPath := filepath.Join(certsDir, "account.key")

	var privateKey crypto.PrivateKey

	// Try to load existing key
	if keyPEM, err := os.ReadFile(accountPath); err == nil {
		block, _ := pem.Decode(keyPEM)
		if block != nil {
			privateKey, err = x509.ParseECPrivateKey(block.Bytes)
			if err != nil {
				return nil, fmt.Errorf("failed to parse private key: %w", err)
			}
		}
	}

	// Create new key if not found
	if privateKey == nil {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("failed to generate private key: %w", err)
		}
		privateKey = key

		// Save key
		keyBytes, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal private key: %w", err)
		}

		keyPEM := pem.EncodeToMemory(&pem.Block{
			Type:  "EC PRIVATE KEY",
			Bytes: keyBytes,
		})

		if err := os.WriteFile(accountPath, keyPEM, 0600); err != nil {
			return nil, fmt.Errorf("failed to save private key: %w", err)
		}
	}

	return &LEUser{
		Email: email,
		key:   privateKey,
	}, nil
}

// Helper: Save user registration
func saveUser(user *LEUser, certsDir string) error {
	// Registration is saved by the ACME client automatically
	return nil
}

// Helper: Sanitize domain name for file system
// Replaces the wildcard marker and neutralizes any character that is not
// valid in a hostname, so a malformed/hostile domain can never introduce
// path separators or traversal sequences into the certificate file path.
func sanitizeDomain(domain string) string {
	return ssl.CertDirName(domain)
}
