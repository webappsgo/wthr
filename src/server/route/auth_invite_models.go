package route

import "time"

type UserInviteValidationResponse struct {
	Valid     bool      `json:"valid"`
	Username  string    `json:"username"`
	ExpiresAt time.Time `json:"expires_at"`
}

type ServerInviteValidationResponse struct {
	Valid     bool      `json:"valid"`
	ExpiresAt time.Time `json:"expires_at"`
}

type UserInviteCompletionRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type UserInviteCompletionResponse struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Status   string `json:"status"`
}

type ServerInviteCompletionRequest struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type InvitedAdminSummary struct {
	Username string `json:"username"`
	Email    string `json:"email"`
}

type ServerInviteCompletionResponse struct {
	Admin  InvitedAdminSummary `json:"admin"`
	Status string              `json:"status"`
}
