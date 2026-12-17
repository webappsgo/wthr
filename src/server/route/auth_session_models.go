package route

import "time"

type RequiredPasswordChangeRequest struct {
	NewPassword string `json:"new_password" binding:"required"`
}

type RequiredPasswordChangeResponse struct {
	Changed bool `json:"changed"`
}

type SessionRefreshResponse struct {
	ExpiresAt time.Time `json:"expires_at"`
}
