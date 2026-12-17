package route

// AdminRateLimitSettings contains the complete rate limit settings resource.
type AdminRateLimitSettings struct {
	GlobalBurst  int                           `json:"global_burst"`
	Strict       RateLimitSettings             `json:"strict"`
	AuthFailures AuthFailuresRateLimitSettings `json:"auth_failures"`
	FileUpload   RateLimitSettings             `json:"file_upload"`
	Read         RateLimitSettings             `json:"read"`
	Write        RateLimitSettings             `json:"write"`
	Health       RateLimitSettings             `json:"health"`
}

// AuthFailuresRateLimitSettings contains auth failure limits and their scopes.
type AuthFailuresRateLimitSettings struct {
	Requests       int `json:"requests"`
	Window         int `json:"window"`
	PrefixRequests int `json:"prefix_requests"`
	GlobalRequests int `json:"global_requests"`
}

// RateLimitSettingsPatch represents a partial update. Nil fields are omitted.
type RateLimitSettingsPatch struct {
	Limit *RateLimitSettingsPatchLimit `json:"limit"`
}

// RateLimitSettingsPatchLimit contains the writable partial limit values.
type RateLimitSettingsPatchLimit struct {
	GlobalBurst  *int                                `json:"global_burst"`
	Strict       *RateLimitSettingsPatchBucket       `json:"strict"`
	AuthFailures *AuthFailuresRateLimitSettingsPatch `json:"auth_failures"`
	FileUpload   *RateLimitSettingsPatchBucket       `json:"file_upload"`
	Read         *RateLimitSettingsPatchBucket       `json:"read"`
	Write        *RateLimitSettingsPatchBucket       `json:"write"`
	Health       *RateLimitSettingsPatchBucket       `json:"health"`
}

// RateLimitSettingsPatchBucket contains optional bucket values.
type RateLimitSettingsPatchBucket struct {
	Requests *int `json:"requests"`
	Window   *int `json:"window"`
}

// AuthFailuresRateLimitSettingsPatch contains optional auth failure values.
type AuthFailuresRateLimitSettingsPatch struct {
	Requests       *int `json:"requests"`
	Window         *int `json:"window"`
	PrefixRequests *int `json:"prefix_requests"`
	GlobalRequests *int `json:"global_requests"`
}

// RateLimitSettingsResponse is the settings member of the API data envelope.
type RateLimitSettingsResponse struct {
	Settings struct {
		Limit AdminRateLimitSettings `json:"limit"`
	} `json:"settings"`
	RequiresRestart *bool `json:"requires_restart,omitempty"`
}
