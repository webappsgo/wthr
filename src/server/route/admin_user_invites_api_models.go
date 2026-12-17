package route

import "time"

// AdminUserInviteCreateRequest creates a single-use invite for a fixed user.
type AdminUserInviteCreateRequest struct {
	Username  string     `json:"username"`
	ExpiresAt *time.Time `json:"expires_at"`
	Role      string     `json:"role,omitempty"`
}

// AdminUserInviteCreateResponse includes the raw code only in the create response.
type AdminUserInviteCreateResponse struct {
	ID        int64     `json:"id"`
	Code      string    `json:"code"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
	MaxUses   int       `json:"max_uses"`
}

// AdminUserInviteMetadata contains fields safe to return after creation.
type AdminUserInviteMetadata struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	ExpiresAt time.Time `json:"expires_at"`
	UseCount  int       `json:"use_count"`
	Status    string    `json:"status"`
}

// AdminUserInviteListResponse lists invite metadata without codes or hashes.
type AdminUserInviteListResponse struct {
	Invites []AdminUserInviteMetadata `json:"invites"`
}

// AdminUserInviteRevokeResponse confirms that an invite was revoked.
type AdminUserInviteRevokeResponse struct {
	Status string `json:"status"`
}
