package route

type SAMLAPIProvider struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
}

type SAMLAPILoginResponse struct {
	RedirectURL string `json:"redirect_url"`
	RequestID   string `json:"request_id"`
}

type SAMLAPIExchangeRequest struct {
	RequestID string `json:"request_id"`
	Code      string `json:"code,omitempty"`
}

type SAMLAPIExchangeResponse struct {
	Status                       string `json:"status,omitempty"`
	UsernameConfirmationRequired *bool  `json:"username_confirmation_required,omitempty"`
	SessionToken                 string `json:"session_token,omitempty"`
	RequiresTwoFactor            bool   `json:"requires_2fa,omitempty"`
	PartialToken                 string `json:"partial_token,omitempty"`
	ExpiresIn                    int    `json:"expires_in,omitempty"`
}

type SAMLAPILogoutResponse struct {
	Status      string `json:"status,omitempty"`
	RedirectURL string `json:"redirect_url,omitempty"`
}
