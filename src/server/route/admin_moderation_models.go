package route

import (
	"encoding/json"
	"time"
)

type AdminModerationLoginEvent struct {
	Event     string `json:"event"`
	Result    string `json:"result"`
	Timestamp string `json:"timestamp"`
}

type AdminModerationUserProfile struct {
	ID            int64      `json:"id"`
	Username      string     `json:"username"`
	DisplayName   string     `json:"display_name"`
	Email         string     `json:"email"`
	AccountStatus string     `json:"account_status"`
	Status        string     `json:"status"`
	Role          string     `json:"role"`
	IsActive      bool       `json:"is_active"`
	IsBanned      bool       `json:"is_banned"`
	EmailVerified bool       `json:"email_verified"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	LastLoginAt   *time.Time `json:"last_login_at"`
}

type AdminModerationUserDetailResponse struct {
	User              AdminModerationUserProfile  `json:"user"`
	RecentLoginEvents []AdminModerationLoginEvent `json:"recent_login_events"`
	DailyAPIRequests  map[string]int              `json:"daily_api_requests"`
}

type AdminModerationUserListProfile struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name"`
	Email       string     `json:"email"`
	Status      string     `json:"status"`
	Role        string     `json:"role"`
	IsActive    bool       `json:"is_active"`
	IsBanned    bool       `json:"is_banned"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
}

type AdminModerationUserListResponse []AdminModerationUserListProfile

type AdminModerationUserStateResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type AdminModerationSessionsRevokedResponse struct {
	Revoked int64 `json:"revoked"`
}

type AdminModerationUserRoleRequest struct {
	Role string `json:"role"`
}

type AdminModerationPasswordResetRequest struct {
	Reason string `json:"reason"`
}

type AdminModerationPasswordResetResponse struct {
	Sent bool `json:"sent"`
}

type AdminModerationTwoFactorDisableRequest struct {
	Confirm         bool            `json:"confirm"`
	Username        string          `json:"username"`
	Reason          string          `json:"reason"`
	CurrentPassword string          `json:"current_password"`
	TOTPCode        string          `json:"totp_code,omitempty"`
	ChallengeID     string          `json:"challenge_id,omitempty"`
	Credential      json.RawMessage `json:"credential,omitempty"`
}

type AdminModerationTwoFactorDisableResponse struct {
	TOTPEnabled  bool `json:"totp_enabled"`
	PasskeyCount int  `json:"passkey_count"`
	MFAEnabled   bool `json:"mfa_enabled"`
}

type AdminModerationUserDeleteRequest struct {
	Confirm  bool   `json:"confirm"`
	Username string `json:"username"`
	Reason   string `json:"reason"`
}

type AdminModerationUserDeleteResponse struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	PurgeAfter string `json:"purge_after"`
}
