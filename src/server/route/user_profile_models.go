package route

type CurrentUserProfileResponse struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Phone    string `json:"phone,omitempty"`
	Role     string `json:"role"`
}

type UpdateCurrentUserProfileRequest struct {
	DisplayName string `json:"display_name"`
	Phone       string `json:"phone"`
}

type MessageResponse struct {
	Message string `json:"message"`
}
