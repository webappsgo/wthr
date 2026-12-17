package route

// LockedAccount is an account with an active login lockout.
type LockedAccount struct {
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	LockedUntil string `json:"locked_until"`
}

// SecuritySettings is the complete documented security settings resource.
type SecuritySettings struct {
	Server struct {
		AdminPath string `json:"admin_path"`
	} `json:"server"`
	Limit struct {
		Read         RateLimitSettings `json:"read"`
		Write        RateLimitSettings `json:"write"`
		Health       RateLimitSettings `json:"health"`
		Strict       RateLimitSettings `json:"strict"`
		AuthFailures struct {
			Requests       int `json:"requests"`
			PrefixRequests int `json:"prefix_requests"`
			GlobalRequests int `json:"global_requests"`
			Window         int `json:"window"`
		} `json:"auth_failures"`
		FileUpload  RateLimitSettings `json:"file_upload"`
		GlobalBurst int               `json:"global_burst"`
	} `json:"limit"`
	Web struct {
		CORS string `json:"cors"`
		CSP  struct {
			Enabled bool `json:"enabled"`
		} `json:"csp"`
		HSTS struct {
			Enabled       bool `json:"enabled"`
			MaxAgeSeconds int  `json:"max_age_seconds"`
		} `json:"hsts"`
	} `json:"web"`
	Security struct {
		AccountLockout struct {
			SoftLockAttempts      int `json:"soft_lock_attempts"`
			SoftLockDuration      int `json:"soft_lock_duration"`
			SoftLockWindow        int `json:"soft_lock_window"`
			HardLockAttempts      int `json:"hard_lock_attempts"`
			HardLockDuration      int `json:"hard_lock_duration"`
			HardLockWindow        int `json:"hard_lock_window"`
			PermanentLockAttempts int `json:"permanent_lock_attempts"`
			PermanentLockWindow   int `json:"permanent_lock_window"`
		} `json:"account_lockout"`
		IPBlock struct {
			Enabled       bool `json:"enabled"`
			Escalation    bool `json:"escalation"`
			FirstDuration int  `json:"first_duration"`
			MaxDuration   int  `json:"max_duration"`
		} `json:"ip_block"`
	} `json:"security"`
}

// RateLimitSettings contains a request limit and its window in seconds.
type RateLimitSettings struct {
	Requests int `json:"requests"`
	Window   int `json:"window"`
}

// SecuritySettingsResponse is the data payload returned by the settings API.
type SecuritySettingsResponse struct {
	Settings SecuritySettings `json:"settings"`
}

// SecuritySettingsPatch is a partial nested settings object. The handler
// validates each key against the documented writable settings set.
type SecuritySettingsPatch struct {
	Server *struct {
		AdminPath *string `json:"admin_path"`
	} `json:"server"`
	Limit *struct {
		Read         *RateLimitPatch `json:"read"`
		Write        *RateLimitPatch `json:"write"`
		Health       *RateLimitPatch `json:"health"`
		Strict       *RateLimitPatch `json:"strict"`
		AuthFailures *struct {
			Requests       *int `json:"requests"`
			PrefixRequests *int `json:"prefix_requests"`
			GlobalRequests *int `json:"global_requests"`
			Window         *int `json:"window"`
		} `json:"auth_failures"`
		FileUpload  *RateLimitPatch `json:"file_upload"`
		GlobalBurst *int            `json:"global_burst"`
	} `json:"limit"`
	Web *struct {
		CORS *string `json:"cors"`
		CSP  *struct {
			Enabled *bool `json:"enabled"`
		} `json:"csp"`
		HSTS *struct {
			Enabled       *bool `json:"enabled"`
			MaxAgeSeconds *int  `json:"max_age_seconds"`
		} `json:"hsts"`
	} `json:"web"`
	Security *struct {
		AccountLockout *struct {
			SoftLockAttempts      *int `json:"soft_lock_attempts"`
			SoftLockDuration      *int `json:"soft_lock_duration"`
			SoftLockWindow        *int `json:"soft_lock_window"`
			HardLockAttempts      *int `json:"hard_lock_attempts"`
			HardLockDuration      *int `json:"hard_lock_duration"`
			HardLockWindow        *int `json:"hard_lock_window"`
			PermanentLockAttempts *int `json:"permanent_lock_attempts"`
			PermanentLockWindow   *int `json:"permanent_lock_window"`
		} `json:"account_lockout"`
		IPBlock *struct {
			Enabled       *bool `json:"enabled"`
			Escalation    *bool `json:"escalation"`
			FirstDuration *int  `json:"first_duration"`
			MaxDuration   *int  `json:"max_duration"`
		} `json:"ip_block"`
	} `json:"security"`
}

// RateLimitPatch contains optional rate-limit fields for a partial update.
type RateLimitPatch struct {
	Requests *int `json:"requests"`
	Window   *int `json:"window"`
}
