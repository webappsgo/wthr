package route

import (
	"encoding/json"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

type PasskeySummary struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	PendingAck bool       `json:"pending_ack,omitempty"`
}

type PasskeyListResponse struct {
	Passkeys []PasskeySummary `json:"passkeys"`
}

type PasskeyRecoveryAcknowledgeRequest struct {
	AcknowledgementID string `json:"acknowledgement_id"`
	Acknowledged      bool   `json:"acknowledged"`
}

type PasskeyRecoveryAcknowledgeResponse struct {
	Status string `json:"status"`
}

type PasskeyRegistrationStartRequest struct {
	Name            string `json:"name,omitempty"`
	CurrentPassword string `json:"current_password"`
}

type PasskeyRegistrationStartResponse struct {
	ChallengeID string                       `json:"challenge_id"`
	Options     *protocol.CredentialCreation `json:"options"`
}

type PasskeyRegistrationCompleteResponse struct {
	Message           string         `json:"message"`
	Status            string         `json:"status"`
	RecoveryKeys      []string       `json:"recovery_keys"`
	AcknowledgementID string         `json:"acknowledgement_id"`
	Passkey           PasskeySummary `json:"passkey"`
}

type PasskeyChallengeRequest struct {
	PartialToken string `json:"partial_token,omitempty"`
}

type PasskeyVerifyRequest struct {
	ChallengeID string          `json:"challenge_id"`
	Credential  json.RawMessage `json:"credential"`
}

type PasskeyChallengeResponse struct {
	Options     *protocol.CredentialAssertion `json:"options"`
	ChallengeID string                        `json:"challenge_id"`
}
