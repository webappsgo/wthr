package route

import "time"

type AdminTokenMetadata struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	IsLoginToken bool       `json:"is_login_token,omitempty"`
	Prefix       string     `json:"prefix"`
	Scopes       []string   `json:"scopes"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
}

type AdminTokenRotationResponse struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	IsLoginToken bool       `json:"is_login_token,omitempty"`
	Prefix       string     `json:"prefix"`
	Scopes       []string   `json:"scopes"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
	RevokedAt    *time.Time `json:"revoked_at"`
	Token        string     `json:"token"`
}
