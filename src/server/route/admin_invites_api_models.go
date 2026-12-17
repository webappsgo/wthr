package route

import "time"

// AdminInviteCreateRequest defines an anonymous Server Admin invitation.
type AdminInviteCreateRequest struct {
	ExpiresAt *time.Time `json:"expires_at"`
	MaxUses   *int       `json:"max_uses"`
}

// AdminInviteCreateResponse reveals the invite URL only in the create response.
type AdminInviteCreateResponse struct {
	ID        int64     `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
	MaxUses   int       `json:"max_uses"`
}

// AdminInviteMetadata contains safe history fields for an administrator's own invite.
type AdminInviteMetadata struct {
	ID        int64     `json:"id"`
	Status    string    `json:"status"`
	UseCount  int       `json:"use_count"`
	MaxUses   int       `json:"max_uses"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// AdminInvitesListResponse lists only invites created by the current admin.
type AdminInvitesListResponse struct {
	Invites []AdminInviteMetadata `json:"invites"`
}

// AdminInviteRevokeResponse confirms an invite revocation.
type AdminInviteRevokeResponse struct {
	Status string `json:"status"`
}
