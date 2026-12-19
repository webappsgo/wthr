package route

// SetupVerifyResponse confirms that the setup Bearer token is valid.
type SetupVerifyResponse struct {
	OK   bool            `json:"ok"`
	Data SetupVerifyData `json:"data"`
}

type SetupVerifyData struct {
	Valid bool   `json:"valid"`
	Scope string `json:"scope,omitempty"`
}

// SetupRecoveryRequest supplies the new primary-admin password.
type SetupRecoveryRequest struct {
	Password string `json:"password"`
}

// SetupRecoveryResponse discloses the replacement profile token once.
type SetupRecoveryResponse struct {
	OK   bool              `json:"ok"`
	Data SetupRecoveryData `json:"data"`
}

type SetupRecoveryData struct {
	Token string `json:"token"`
}

// SetupStatusResponse reports durable setup progress for every required step.
type SetupStatusResponse struct {
	OK   bool            `json:"ok"`
	Data SetupStatusData `json:"data"`
}

type SetupStatusData struct {
	Steps SetupSteps `json:"steps"`
}

type SetupSteps struct {
	Account  string `json:"account"`
	Token    string `json:"token"`
	Config   string `json:"config"`
	Security string `json:"security"`
	Services string `json:"services"`
}

// SetupAccountRequest contains the primary administrator's initial credentials.
type SetupAccountRequest struct {
	Username        string `json:"username"`
	Email           string `json:"email"`
	Password        string `json:"password"`
	ConfirmPassword string `json:"confirm_password"`
}

// SetupAccountResponse confirms account creation without disclosing credentials.
type SetupAccountResponse struct {
	OK   bool             `json:"ok"`
	Data SetupAccountData `json:"data"`
}

type SetupAccountData struct {
	Next              string `json:"next"`
	Username          string `json:"username"`
	GeneratedPassword string `json:"generated_password,omitempty"`
}

type SetupNextData struct {
	Next string `json:"next"`
}

// SetupStepResponse is the canonical response for a successfully saved step.
type SetupStepResponse struct {
	OK   bool          `json:"ok"`
	Data SetupNextData `json:"data"`
}

// SetupTokenResponse is the single disclosure of the newly generated token.
type SetupTokenResponse struct {
	OK   bool           `json:"ok"`
	Data SetupTokenData `json:"data"`
}

type SetupTokenData struct {
	Token        string `json:"token"`
	Acknowledged bool   `json:"acknowledged"`
}

// SetupConfigRequest carries setup-time server configuration values.
type SetupConfigRequest struct {
	AppName string `json:"app_name,omitempty"`
	Domain  string `json:"domain,omitempty"`
	Mode    string `json:"mode,omitempty"`
}

// SetupSecurityRequest carries the pending security choices.
type SetupSecurityRequest struct {
	BackupPassword  string `json:"backup_password,omitempty"`
	ConfirmPassword string `json:"confirm_password,omitempty"`
	TwoFactor       bool   `json:"two_factor"`
}

// SetupSecurityResponse records the submitted security choice and optional TOTP continuation.
type SetupSecurityResponse struct {
	OK   bool              `json:"ok"`
	Data SetupSecurityData `json:"data"`
}

type SetupSecurityData struct {
	TwoFactorRequired bool   `json:"two_factor_required"`
	Next              string `json:"next,omitempty"`
}

// SetupTOTPSetupResponse contains setup-scoped enrollment material.
type SetupTOTPSetupResponse struct {
	OK   bool               `json:"ok"`
	Data SetupTOTPSetupData `json:"data"`
}

type SetupTOTPSetupData struct {
	Secret    string `json:"secret"`
	QRCode    string `json:"qr_code"`
	ManualURL string `json:"manual_url"`
}

// SetupTOTPVerifyRequest submits the authenticator code.
type SetupTOTPVerifyRequest struct {
	Code string `json:"code"`
}

// SetupTOTPVerifyResponse discloses recovery keys and their opaque ack ID once.
type SetupTOTPVerifyResponse struct {
	OK   bool                `json:"ok"`
	Data SetupTOTPVerifyData `json:"data"`
}

type SetupTOTPVerifyData struct {
	RecoveryKeys      []string `json:"recovery_keys"`
	AcknowledgementID string   `json:"acknowledgement_id"`
}

// SetupTOTPRecoveryAckRequest confirms that recovery keys were saved.
type SetupTOTPRecoveryAckRequest struct {
	AcknowledgementID string `json:"acknowledgement_id"`
}

// SetupTOTPRecoveryAckResponse confirms activation of pending TOTP.
type SetupTOTPRecoveryAckResponse struct {
	OK   bool                     `json:"ok"`
	Data SetupTOTPRecoveryAckData `json:"data"`
}

type SetupTOTPRecoveryAckData struct {
	Enabled bool `json:"enabled"`
}

// SetupServicesRequest carries the setup service choices.
type SetupServicesRequest struct {
	EnableSSL         bool   `json:"enable_ssl"`
	EnableLetsEncrypt bool   `json:"enable_letsencrypt"`
	SSLDomain         string `json:"ssl_domain,omitempty"`
	SSLEmail          string `json:"ssl_email,omitempty"`
}

// SetupCompleteResponse confirms that setup completed and gives the login path.
type SetupCompleteResponse struct {
	OK   bool              `json:"ok"`
	Data SetupCompleteData `json:"data"`
}

type SetupCompleteData struct {
	Complete bool   `json:"complete"`
	Redirect string `json:"redirect"`
}
