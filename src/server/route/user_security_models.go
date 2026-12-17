package route

import (
	"encoding/json"

	"github.com/go-webauthn/webauthn/protocol"
)

type UserTwoFactorStatusResponse struct {
	Enabled           bool `json:"enabled"`
	RecoveryKeysCount int  `json:"recovery_keys_count"`
}

type UserTOTPSetupRequest struct {
	CurrentPassword string `json:"current_password"`
}

type UserTOTPSetupResponse struct {
	Status string `json:"status"`
	Secret string `json:"secret"`
	QRCode string `json:"qr_code"`
}

type UserTOTPVerifyRequest struct {
	Code string `json:"code"`
}

type UserTOTPVerifyResponse struct {
	Status            string   `json:"status"`
	RecoveryKeys      []string `json:"recovery_keys"`
	AcknowledgementID string   `json:"acknowledgement_id"`
}

type UserTOTPDisableRequest struct {
	CurrentPassword string `json:"current_password"`
	TOTPCode        string `json:"totp_code,omitempty"`
	RecoveryKey     string `json:"recovery_key,omitempty"`
}

type UserTOTPDisableResponse struct{}

type UserRecoveryRegenerateRequest struct {
	CurrentPassword string          `json:"current_password"`
	TOTPCode        string          `json:"totp_code,omitempty"`
	ChallengeID     string          `json:"challenge_id,omitempty"`
	Credential      json.RawMessage `json:"credential,omitempty"`
}

type UserRecoveryKeysResponse struct {
	Message      string   `json:"message"`
	RecoveryKeys []string `json:"recovery_keys"`
}

type UserReauthenticationResponse struct {
	Verified  bool   `json:"verified"`
	ExpiresAt string `json:"expires_at"`
}

type UserPasskeyReauthenticationResponse struct {
	ChallengeID string                        `json:"challenge_id"`
	PublicKey   *protocol.CredentialAssertion `json:"public_key"`
}
