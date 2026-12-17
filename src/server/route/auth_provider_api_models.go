package route

type OIDCBackchannelLogoutRequest struct {
	LogoutToken string `json:"logout_token" maxLength:"4096"`
}

type OIDCBackchannelLogoutError struct {
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

type OIDCLoginStartResponse struct {
	RedirectURL string `json:"redirect_url"`
	RequestID   string `json:"request_id"`
}

type OIDCLoginExchangeRequest struct {
	RequestID string `json:"request_id" binding:"required"`
	Code      string `json:"code,omitempty"`
}

type OIDCLoginSessionData struct {
	Token         string `json:"token,omitempty"`
	RequiresTwoFA bool   `json:"requires_2fa,omitempty"`
	PartialToken  string `json:"partial_token,omitempty"`
}

type OIDCLoginExchangeResponse struct {
	OK     bool                  `json:"ok"`
	Status string                `json:"status,omitempty"`
	Data   *OIDCLoginSessionData `json:"data,omitempty"`
}

type LDAPLoginProvider struct {
	ID          string `json:"id"`
	DisplayName string `json:"display_name"`
}

type LDAPLoginProvidersResponse struct {
	Providers []LDAPLoginProvider `json:"providers"`
}

type LDAPLoginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

type LDAPLoginResponse struct {
	TokenType     string `json:"token_type,omitempty"`
	SessionToken  string `json:"session_token,omitempty"`
	ExpiresIn     int    `json:"expires_in,omitempty"`
	RequiresTwoFA bool   `json:"requires_2fa,omitempty"`
	PartialToken  string `json:"partial_token,omitempty"`
}
