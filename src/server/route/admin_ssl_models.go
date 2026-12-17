package route

import "time"

// SSLSettings is the documented safe SSL resource. It contains configuration
// and certificate metadata only; private keys, PEM data, and DNS credentials
// are never part of this response.
type SSLSettings struct {
	Enabled           bool                 `json:"enabled"`
	LetsEncrypt       SSLLetsEncryptConfig `json:"letsencrypt"`
	Domains           []string             `json:"domains"`
	CertificateSource string               `json:"certificate_source"`
	ExpiresAt         *string              `json:"expires_at"`
	LastAttemptAt     *string              `json:"last_attempt_at"`
	LastErrorCode     *string              `json:"last_error_code"`
}

// SSLLetsEncryptConfig is the readable, non-secret ACME configuration.
type SSLLetsEncryptConfig struct {
	Enabled     bool   `json:"enabled"`
	Email       string `json:"email"`
	Challenge   string `json:"challenge"`
	DNSProvider string `json:"dns_provider"`
}

// SSLSettingsPatch contains only writable SSL settings. Nil fields are
// unchanged; read-only certificate metadata and DNS credentials are excluded.
type SSLSettingsPatch struct {
	Enabled     *bool                `json:"enabled"`
	LetsEncrypt *SSLLetsEncryptPatch `json:"letsencrypt"`
	Domains     *[]string            `json:"domains"`
}

// SSLLetsEncryptPatch contains independently optional writable ACME settings.
type SSLLetsEncryptPatch struct {
	Enabled     *bool   `json:"enabled"`
	Email       *string `json:"email"`
	Challenge   *string `json:"challenge"`
	DNSProvider *string `json:"dns_provider"`
}

// SSLSettingsSaveResponse describes persistence and listener restart needs.
type SSLSettingsSaveResponse struct {
	Saved           bool `json:"saved"`
	RestartRequired bool `json:"restart_required"`
}

// SSLDNSCredentialVariable exposes a variable name and whether it is set;
// credential values are deliberately absent.
type SSLDNSCredentialVariable struct {
	Name string `json:"name"`
	Set  bool   `json:"set"`
}

// SSLDNSCredentialsResponse reports provider and credential status only.
type SSLDNSCredentialsResponse struct {
	Provider    string                     `json:"provider"`
	Variables   []SSLDNSCredentialVariable `json:"variables"`
	ValidatedAt *string                    `json:"validated_at"`
}

// SSLDNSCredentialsPatch carries write-only credentials and the sensitive
// operation confirmation. A nil map value removes one named credential.
type SSLDNSCredentialsPatch struct {
	Credentials     map[string]*string `json:"credentials"`
	Clear           bool               `json:"clear"`
	CurrentPassword string             `json:"current_password"`
}

// SSLDNSCredentialsSaveResponse confirms the save without returning values.
type SSLDNSCredentialsSaveResponse struct {
	Saved     bool                       `json:"saved"`
	Variables []SSLDNSCredentialVariable `json:"variables"`
	Warnings  []string                   `json:"warnings"`
}

// SSLRenewResponse reports the result of a synchronous certificate renewal.
type SSLRenewResponse struct {
	Renewed   bool   `json:"renewed"`
	ExpiresAt string `json:"expires_at"`
}

// SSLCertificateInfo contains public certificate metadata without key material.
type SSLCertificateInfo struct {
	Subject       string    `json:"subject"`
	Issuer        string    `json:"issuer"`
	NotBefore     time.Time `json:"notBefore"`
	NotAfter      time.Time `json:"notAfter"`
	DNSNames      []string  `json:"dnsNames"`
	IsValid       bool      `json:"isValid"`
	DaysRemaining int       `json:"daysRemaining"`
}

// SSLStatusResponse reports active certificate status and renewal timing.
type SSLStatusResponse struct {
	Certificate *SSLCertificateInfo `json:"certificate"`
	NextCheck   string              `json:"nextCheck"`
	NextRenewal string              `json:"nextRenewal"`
	LastRenewal string              `json:"lastRenewal"`
	AutoRenewal bool                `json:"autoRenewal"`
}

// SSLDNSRecordsResponse describes the records needed for manual DNS-01 setup.
type SSLDNSRecordsResponse struct {
	OK      bool              `json:"ok"`
	Message string            `json:"message"`
	Note    string            `json:"note"`
	Records map[string]string `json:"records"`
}

// SSLAutoRenewalResponse confirms the scheduled renewal configuration.
type SSLAutoRenewalResponse struct {
	OK            bool     `json:"ok"`
	Message       string   `json:"message"`
	Domains       []string `json:"domains"`
	CheckInterval string   `json:"checkInterval"`
}

// SSLObtainResponse reports the public certificate chain returned by ACME.
type SSLObtainResponse struct {
	Message           string   `json:"message"`
	Domain            string   `json:"domain"`
	AltNames          []string `json:"altNames"`
	ChallengeType     string   `json:"challengeType"`
	Certificate       string   `json:"certificate"`
	IssuerCertificate string   `json:"issuerCertificate"`
}

// SSLRevokeResponse confirms the requested certificate revocation.
type SSLRevokeResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
	Domain  string `json:"domain"`
	Reason  string `json:"reason"`
}

// SSLVerifyResponse reports certificate validity and public certificate data.
type SSLVerifyResponse struct {
	Valid         bool      `json:"valid"`
	Error         string    `json:"error,omitempty"`
	Message       string    `json:"message,omitempty"`
	Subject       string    `json:"subject,omitempty"`
	Issuer        string    `json:"issuer,omitempty"`
	NotAfter      time.Time `json:"notAfter,omitempty"`
	DaysRemaining int       `json:"daysRemaining,omitempty"`
}
