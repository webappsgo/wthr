package route

import "time"

type AdminUserListItem struct {
	ID               int64      `json:"id"`
	Username         string     `json:"username"`
	DisplayName      string     `json:"display_name,omitempty"`
	Email            string     `json:"email"`
	AccountStatus    string     `json:"account_status,omitempty"`
	IsActive         bool       `json:"is_active"`
	IsBanned         bool       `json:"is_banned"`
	Role             string     `json:"role"`
	TwoFactorEnabled bool       `json:"two_factor_enabled"`
	AvatarURL        string     `json:"avatar_url,omitempty"`
	Bio              string     `json:"bio,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	LastLoginAt      *time.Time `json:"last_login_at,omitempty"`
}

type AdminUserListResponse []AdminUserListItem

type AdminCreateUserRequest struct {
	Username string `json:"username"`
	Email    string `json:"email"`
	Role     string `json:"role,omitempty"`
}

type AdminCreateUserResponse struct {
	ID            int64   `json:"id"`
	Username      string  `json:"username"`
	Email         string  `json:"email"`
	Status        string  `json:"status"`
	ActivationURL *string `json:"activation_url"`
	Delivery      string  `json:"delivery"`
}

// AdminManagementReasonRequest supplies the required audit reason for a
// server administrator state transition.
type AdminManagementReasonRequest struct {
	Reason string `json:"reason"`
}

// AdminManagementResponse reports the result of a server administrator state
// transition without exposing account details beyond the requested username.
type AdminManagementResponse struct {
	Username              string `json:"username"`
	Status                string `json:"status"`
	Changed               bool   `json:"changed"`
	ActiveSessionsRevoked int64  `json:"active_sessions_revoked"`
}

// AdminManagementDeleteResponse confirms deletion of a server administrator.
type AdminManagementDeleteResponse struct {
	OK      bool `json:"ok"`
	Deleted bool `json:"deleted"`
}

// AdminCountResponse exposes only the aggregate server-administrator count.
type AdminCountResponse struct {
	OK    bool `json:"ok"`
	Count int  `json:"count"`
}

// AdminUserSettingsRequest contains the server-wide regular-user feature
// settings editable by an administrator.
type AdminUserSettingsRequest struct {
	Enabled                              bool     `json:"enabled"`
	RegistrationMode                     string   `json:"registration_mode"`
	RegistrationRequireEmailVerification bool     `json:"registration_require_email_verification"`
	UsernameBlocklistExtra               []string `json:"username_blocklist_extra"`
}

// AdminUserSettingsResponse confirms that the settings update was applied.
type AdminUserSettingsResponse struct {
	OK bool `json:"ok"`
}
