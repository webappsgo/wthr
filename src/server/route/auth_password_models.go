package route

// AuthEmailRequest identifies an account by email for an enumeration-safe flow.
type AuthEmailRequest struct {
	Email string `json:"email" binding:"required,email"`
}

// APIPasswordForgotRequest identifies one account without confirming whether
// it exists.
type APIPasswordForgotRequest struct {
	Email    string `json:"email,omitempty"`
	Username string `json:"username,omitempty"`
}

// APIPasswordResetRequest carries the one-time token and replacement password.
type APIPasswordResetRequest struct {
	Token    string `json:"token" binding:"required"`
	Password string `json:"password" binding:"required"`
}

// APIPasswordResetContext carries request metadata used only for reset email.
type APIPasswordResetContext struct {
	ClientIP string
	FullHost string
	Language string
}

// AuthPasswordMessageResponse is the generic response for password flows.
type AuthPasswordMessageResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}
