package route

import "time"

type APILoginRequest struct {
	Identifier    string `json:"identifier" binding:"required"`
	Password      string `json:"password" binding:"required"`
	TwoFactorCode string `json:"two_factor_code,omitempty"`
	RecoveryKey   string `json:"recovery_key,omitempty"`
}

type APIRegisterRequest struct {
	Username string `json:"username" binding:"required"`
	Email    string `json:"email" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type API2FARequest struct {
	PartialToken  string `json:"partial_token" binding:"required"`
	TwoFactorCode string `json:"two_factor_code" binding:"required"`
}

type AuthUserSummary struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role"`
}

type AuthLoginResponse struct {
	RequiresTwoFactor      bool             `json:"requires_2fa"`
	PartialToken           string           `json:"partial_token,omitempty"`
	PasswordChangeRequired bool             `json:"password_change_required,omitempty"`
	Redirect               string           `json:"redirect,omitempty"`
	Token                  string           `json:"token,omitempty"`
	LoginTokenID           int64            `json:"-"`
	User                   *AuthUserSummary `json:"user,omitempty"`
	ExpiresAt              *time.Time       `json:"expires_at,omitempty"`
	RemainingKeys          *int             `json:"remaining_keys,omitempty"`
}

type AuthRegisterResponse struct {
	Status string `json:"status"`
}
