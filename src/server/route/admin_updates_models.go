package route

// AdminUpdateSettingsResponse is the update policy and current staged state.
type AdminUpdateSettingsResponse struct {
	Current       string                     `json:"current"`
	Channel       string                     `json:"channel"`
	Staged        *string                    `json:"staged"`
	UpdatePending bool                       `json:"update_pending"`
	Settings      AdminUpdateSettingsSection `json:"settings"`
}

// AdminUpdateSettingsPatchResponse returns the updated settings subtree.
type AdminUpdateSettingsPatchResponse struct {
	Settings AdminUpdateSettingsSection `json:"settings"`
}

// AdminUpdateSettingsSection contains the persisted update policy.
type AdminUpdateSettingsSection struct {
	Update AdminUpdateSettings `json:"update"`
}

// AdminUpdateSettings contains the supported update policy fields.
type AdminUpdateSettings struct {
	Branch          string `json:"branch"`
	AutoInstall     bool   `json:"auto_install"`
	DeferDays       int    `json:"defer_days"`
	CLIMinVersion   string `json:"cli_min_version"`
	AgentMinVersion string `json:"agent_min_version"`
}

// AdminUpdateSettingsPatchRequest applies only supplied update policy fields.
type AdminUpdateSettingsPatchRequest struct {
	Update AdminUpdateSettingsPatch `json:"update"`
}

// AdminUpdateSettingsPatch contains the supported partial policy fields.
type AdminUpdateSettingsPatch struct {
	Branch          *string `json:"branch,omitempty"`
	AutoInstall     *bool   `json:"auto_install,omitempty"`
	DeferDays       *int    `json:"defer_days,omitempty"`
	CLIMinVersion   *string `json:"cli_min_version,omitempty"`
	AgentMinVersion *string `json:"agent_min_version,omitempty"`
}

// AdminUpdateCheckResponse describes the latest version check.
type AdminUpdateCheckResponse struct {
	Current         string `json:"current"`
	Latest          string `json:"latest"`
	Channel         string `json:"channel"`
	UpdateAvailable bool   `json:"update_available"`
}

// AdminUpdateActionResponse describes the version changed by an update action.
type AdminUpdateActionResponse struct {
	Message string `json:"message"`
	Version string `json:"version"`
}

// AdminUpdateDismissRequest identifies the release to dismiss.
type AdminUpdateDismissRequest struct {
	Version string `json:"version"`
}
