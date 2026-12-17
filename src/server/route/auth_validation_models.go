package route

type AuthCheckResponse struct {
	Kind string `json:"kind"`
}

type UserActivationRequest struct {
	Password string `json:"password" binding:"required"`
}

type UserActivationValidationResponse struct {
	Valid bool `json:"valid"`
}

type UserActivationResponse struct {
	Status string `json:"status"`
}
