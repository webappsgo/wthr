package route

import "time"

// PublicUserAPIProfile is the privacy-filtered public profile wire response.
type PublicUserAPIProfile struct {
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name,omitempty"`
	Bio         string    `json:"bio,omitempty"`
	AvatarURL   string    `json:"avatar_url,omitempty"`
	Website     string    `json:"website,omitempty"`
	Location    string    `json:"location,omitempty"`
	Email       string    `json:"email,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type ConsentChoices struct {
	Essential   bool `json:"essential"`
	Preferences bool `json:"preferences"`
	Analytics   bool `json:"analytics"`
}

type ConsentHistoryItem struct {
	Category      string    `json:"category"`
	Granted       bool      `json:"granted"`
	PolicyVersion string    `json:"policy_version"`
	Source        string    `json:"source"`
	OccurredAt    time.Time `json:"occurred_at"`
}

type UserConsentsResponse struct {
	Latest  ConsentChoices       `json:"latest"`
	History []ConsentHistoryItem `json:"history"`
}

type UpdateUserConsentsRequest struct {
	Consents map[string]bool `json:"consents"`
}

type UserConsentsMutationResponse struct {
	Consents ConsentChoices `json:"consents"`
}

type ImportCookieConsentRequest struct {
	CookieConsent string `json:"cookie_consent"`
}

type UserEmailChangeRequest struct {
	NewEmail        string `json:"new_email" binding:"required,email"`
	CurrentPassword string `json:"current_password" binding:"required"`
	TwoFactorCode   string `json:"two_factor_code,omitempty"`
}

type UserEmailChangeResponse struct {
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}

type TokenCreatedResponse struct {
	Token   string `json:"token"`
	Message string `json:"message"`
}

type TokenRotatedResponse struct {
	OK   bool `json:"ok"`
	Data struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	} `json:"data"`
}

type TokenRevokedResponse struct {
	Message string `json:"message"`
}

type UserTokenResponse struct {
	ID           int64      `json:"id"`
	Name         string     `json:"name"`
	IsLoginToken bool       `json:"is_login_token,omitempty"`
	TokenPrefix  string     `json:"token_prefix"`
	TokenMasked  string     `json:"token_masked"`
	Scopes       string     `json:"scopes"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
}

type UserTokenListResponse []UserTokenResponse

type UserSessionItem struct {
	SessionID  string    `json:"session_id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	Source     string    `json:"source"`
	Current    bool      `json:"current"`
}

type UserSessionsResponse struct {
	OK         bool                   `json:"ok"`
	Data       []UserSessionItem      `json:"data"`
	Pagination UserSessionsPagination `json:"pagination"`
}

type UserSessionsPagination struct {
	Page  int `json:"page"`
	Limit int `json:"limit"`
	Total int `json:"total"`
	Pages int `json:"pages"`
}
