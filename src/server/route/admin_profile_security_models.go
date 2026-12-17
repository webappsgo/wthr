package route

import (
	"encoding/json"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

type AdminProfileSecurityResponse struct {
	OK                    bool             `json:"ok"`
	TOTPEnabled           bool             `json:"totp_enabled"`
	RecoveryKeysRemaining int              `json:"recovery_keys_remaining"`
	Passkeys              []PasskeySummary `json:"passkeys"`
}

type AdminProfileSecuritySessionsResponse struct {
	OK       bool                          `json:"ok"`
	Sessions []AdminProfileSecuritySession `json:"sessions"`
}

type AdminProfileSecuritySession struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	Current    bool      `json:"current"`
}

type AdminTOTPStatusResponse struct {
	OK                    bool   `json:"ok"`
	Enabled               bool   `json:"enabled"`
	RecoveryKeysRemaining int    `json:"recovery_keys_remaining"`
	Message               string `json:"message,omitempty"`
	Error                 string `json:"error,omitempty"`
}

type AdminTOTPSetupResponse struct {
	OK        bool   `json:"ok"`
	Secret    string `json:"secret"`
	QRCode    string `json:"qr_code"`
	ManualURL string `json:"manual_url"`
}

type AdminTOTPSetupRequest struct {
	CurrentPassword string `json:"current_password"`
}

type AdminTOTPVerifyRequest struct {
	Code string `json:"code"`
}

type AdminTOTPVerifyResponse struct {
	OK                bool     `json:"ok"`
	RecoveryKeys      []string `json:"recovery_keys"`
	AcknowledgementID string   `json:"acknowledgement_id"`
	Message           string   `json:"message,omitempty"`
}

type AdminRecoveryKeysRequest struct {
	CurrentPassword string          `json:"current_password"`
	TOTPCode        string          `json:"totp_code,omitempty"`
	ChallengeID     string          `json:"challenge_id,omitempty"`
	Credential      json.RawMessage `json:"credential,omitempty"`
}

type AdminRecoveryKeysResponse struct {
	OK           bool     `json:"ok"`
	RecoveryKeys []string `json:"recovery_keys"`
}

type AdminTOTPDisableRequest struct {
	CurrentPassword string `json:"current_password"`
	TOTPCode        string `json:"totp_code,omitempty"`
	RecoveryKey     string `json:"recovery_key,omitempty"`
}

type AdminTOTPDisableResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type AdminPasskeySetupRequest struct {
	CurrentPassword string `json:"current_password"`
	Name            string `json:"name,omitempty"`
}

type AdminPasskeySetupResponse struct {
	OK          bool                         `json:"ok"`
	ChallengeID string                       `json:"challenge_id"`
	Options     *protocol.CredentialCreation `json:"options"`
}

type AdminPasskeyRegisterRequest struct {
	ChallengeID string          `json:"challenge_id"`
	Credential  json.RawMessage `json:"credential"`
	Name        string          `json:"name,omitempty"`
}

type AdminPasskeyRegisterResponse struct {
	OK                bool           `json:"ok"`
	Message           string         `json:"message"`
	Passkey           PasskeySummary `json:"passkey"`
	RecoveryKeys      []string       `json:"recovery_keys"`
	AcknowledgementID string         `json:"acknowledgement_id"`
	Status            string         `json:"status"`
}

type AdminPasskeyRenameRequest struct {
	Name string `json:"name"`
}

type AdminPasskeyRenameResponse struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

type AdminRecoveryKeysAcknowledgeRequest struct {
	AcknowledgementID string `json:"acknowledgement_id"`
	Acknowledged      bool   `json:"acknowledged"`
}

type AdminRecoveryKeysAcknowledgeResponse struct {
	OK bool `json:"ok"`
}
