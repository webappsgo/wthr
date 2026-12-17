package route

import (
	"encoding/json"
	"time"
)

type AdminProfileData struct {
	ID                        int64      `json:"id"`
	Username                  string     `json:"username"`
	Email                     string     `json:"email"`
	EmailVerified             bool       `json:"email_verified"`
	NotificationEmail         string     `json:"notification_email,omitempty"`
	NotificationEmailVerified bool       `json:"notification_email_verified"`
	IsSuperAdmin              bool       `json:"is_super_admin"`
	IsActive                  bool       `json:"is_active"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
	LastLoginAt               *time.Time `json:"last_login_at,omitempty"`
	PersonalPGPPublicKey      string     `json:"personal_pgp_public_key,omitempty"`
}

type AdminProfileResponse struct {
	OK      bool             `json:"ok"`
	Profile AdminProfileData `json:"profile"`
}

type AdminProfilePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	NewPassword     string `json:"new_password"`
}

type AdminProfileTokenMetadata struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	TokenPrefix string  `json:"token_prefix"`
	Scope       string  `json:"scope"`
	CreatedAt   string  `json:"created_at"`
	ExpiresAt   *string `json:"expires_at"`
}

type AdminProfileTokenResponse struct {
	OK   bool                      `json:"ok"`
	Data AdminProfileTokenMetadata `json:"data"`
}

type AdminProfileTokenCreateRequest struct {
	CurrentPassword string          `json:"current_password"`
	TOTPCode        string          `json:"totp_code,omitempty"`
	ChallengeID     string          `json:"challenge_id,omitempty"`
	Credential      json.RawMessage `json:"credential,omitempty"`
}

type AdminProfileTokenCreateData struct {
	ID    int64  `json:"id"`
	Token string `json:"token"`
}

type AdminProfileTokenCreateResponse struct {
	OK   bool                        `json:"ok"`
	Data AdminProfileTokenCreateData `json:"data"`
}

type AdminProfileSession struct {
	ID         string    `json:"id"`
	AdminID    int64     `json:"admin_id"`
	IPAddress  string    `json:"ip_address"`
	UserAgent  string    `json:"user_agent"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	Source     string    `json:"source"`
}

type AdminProfileSessionsResponse struct {
	OK       bool                  `json:"ok"`
	Sessions []AdminProfileSession `json:"sessions"`
}

type AdminAppearancePreferences struct {
	Theme        string `json:"theme"`
	FontSize     string `json:"font_size"`
	ReduceMotion bool   `json:"reduce_motion"`
	DateFormat   string `json:"date_format"`
	TimeFormat   string `json:"time_format"`
}

type AdminAppearancePreferencesResponse struct {
	OK          bool                       `json:"ok"`
	Preferences AdminAppearancePreferences `json:"preferences"`
}

type AdminAppearancePreferencesPatch struct {
	Theme        *string `json:"theme,omitempty"`
	FontSize     *string `json:"font_size,omitempty"`
	ReduceMotion *bool   `json:"reduce_motion,omitempty"`
	DateFormat   *string `json:"date_format,omitempty"`
	TimeFormat   *string `json:"time_format,omitempty"`
}

type AdminAppearancePreferencesUpdateResponse struct {
	OK          bool                       `json:"ok"`
	Message     string                     `json:"message"`
	Preferences AdminAppearancePreferences `json:"preferences"`
}

type AdminProfileMessageResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}
