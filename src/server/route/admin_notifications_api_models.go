package route

import "encoding/json"

// AdminNotificationSettingsPatch contains allowlisted dotted notification keys
// and their JSON values. Unknown keys are rejected by the handler.
type AdminNotificationSettingsPatch map[string]json.RawMessage

// AdminNotificationSettings is the effective server-wide notification policy.
type AdminNotificationSettings map[string]interface{}

// AdminNotificationSettingsResponse is the data payload returned by the
// server-wide notification settings API.
type AdminNotificationSettingsResponse struct {
	Notifications AdminNotificationSettings `json:"notifications"`
}
