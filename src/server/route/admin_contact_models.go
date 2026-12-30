package route

import "encoding/json"

// AdminContactSettingsPatch contains canonical contact keys only.
type AdminContactSettingsPatch map[string]json.RawMessage

// AdminContactSettingsResponse returns recipient addresses and webhook URLs.
// Webhook signing secrets are never included.
type AdminContactSettingsResponse struct {
	Settings map[string]string `json:"settings"`
}

// AdminContactTestRequest selects the contact role whose transports are tested.
type AdminContactTestRequest struct {
	Role string `json:"role"`
}

// AdminContactTestResponse reports how many transports accepted the test.
type AdminContactTestResponse struct {
	Delivered int `json:"delivered"`
}
