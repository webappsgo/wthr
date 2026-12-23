package route

import "encoding/json"

// AccountSettings contains the account profile settings accepted by the API.
type AccountSettings struct {
	DisplayName string  `json:"display_name"`
	Bio         string  `json:"bio"`
	Location    string  `json:"location"`
	Website     string  `json:"website"`
	Timezone    *string `json:"timezone"`
}

// PrivacySettings contains the user's privacy preferences.
type PrivacySettings struct {
	Visibility       string `json:"visibility"`
	ShowEmail        bool   `json:"show_email"`
	ShowActivity     bool   `json:"show_activity"`
	Searchable       bool   `json:"searchable"`
	UseTorNetwork    *bool  `json:"use_tor_network"`
	UseTorNetworkSet bool   `json:"-"`
}

// UnmarshalJSON records whether use_tor_network was explicitly supplied so a
// partial update can distinguish omission from false.
func (settings *PrivacySettings) UnmarshalJSON(data []byte) error {
	type privacyAlias PrivacySettings
	var decoded privacyAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	*settings = PrivacySettings(decoded)
	_, settings.UseTorNetworkSet = fields["use_tor_network"]
	return nil
}

// AppearanceSettings contains the user's display preferences.
type AppearanceSettings struct {
	Theme        string `json:"theme"`
	FontSize     string `json:"font_size"`
	DateFormat   string `json:"date_format"`
	TimeFormat   string `json:"time_format"`
	ReduceMotion *bool  `json:"reduce_motion,omitempty"`
}

// UpdateSettingsRequest is the flat, partial account-settings payload.
type UpdateSettingsRequest = AccountSettings

// CreateTokenRequest is the request body for issuing a user API token.
type CreateTokenRequest struct {
	Name      string `json:"name" binding:"required"`
	Scope     string `json:"scope"`
	ExpiresIn string `json:"expires_in,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}
