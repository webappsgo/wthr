package route

import (
	"encoding/json"
	"time"
)

// PrivacyRequest is the request state exposed to the authenticated subject.
type PrivacyRequest struct {
	ID               string     `json:"request_id"`
	Kind             string     `json:"kind"`
	Status           string     `json:"status"`
	SubjectID        string     `json:"subject_id,omitempty"`
	QueuedAt         time.Time  `json:"queued_at"`
	AvailableAt      time.Time  `json:"available_at,omitempty"`
	UserID           int64      `json:"-"`
	Attempts         int        `json:"-"`
	ClaimedBy        string     `json:"-"`
	ReadyAt          *time.Time `json:"ready_at,omitempty"`
	TerminalAt       *time.Time `json:"terminal_at,omitempty"`
	ExportBytes      int64      `json:"export_bytes,omitempty"`
	ErrorCode        string     `json:"error_code,omitempty"`
	StatusCapability string     `json:"status_capability,omitempty"`
}

// PrivacyReauthenticateRequest is the exact password and optional second-factor payload.
type PrivacyReauthenticateRequest struct {
	Password     string               `json:"password"`
	SecondFactor *PrivacySecondFactor `json:"second_factor,omitempty"`
}

// PrivacySecondFactor carries the submitted proof without interpreting its shape here.
type PrivacySecondFactor struct {
	Type        string          `json:"type"`
	Proof       json.RawMessage `json:"proof"`
	ChallengeID string          `json:"challenge_id,omitempty"`
}

// PrivacyDeleteRequest requires explicit confirmation for account deletion.
type PrivacyDeleteRequest struct {
	Confirm bool `json:"confirm"`
}

// PrivacyRequestAccepted is the response data returned when a request is queued.
type PrivacyRequestAccepted struct {
	RequestID        string `json:"request_id"`
	Status           string `json:"status"`
	StatusURL        string `json:"status_url"`
	StatusCapability string `json:"status_capability,omitempty"`
}

// PrivacyRequestStatus is the authenticated request-status response data.
type PrivacyRequestStatus struct {
	RequestID   string     `json:"request_id"`
	Kind        string     `json:"kind"`
	Status      string     `json:"status"`
	QueuedAt    time.Time  `json:"queued_at"`
	AvailableAt time.Time  `json:"available_at"`
	ReadyAt     *time.Time `json:"ready_at"`
	ErrorCode   string     `json:"error_code"`
}

// CanceledPrivacyRequestResponse is returned after a queued deletion is canceled.
type CanceledPrivacyRequestResponse struct {
	RequestID string `json:"request_id"`
	Status    string `json:"status"`
}
