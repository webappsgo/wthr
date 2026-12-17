package route

// AdminTorStatus is the safe Tor status exposed on the authenticated admin API.
type AdminTorStatus struct {
	State          string `json:"state"`
	BinaryPath     string `json:"binary_path"`
	BinaryVersion  string `json:"binary_version"`
	OnionAddress   string `json:"onion_address"`
	UptimeSeconds  int64  `json:"uptime_seconds"`
	CircuitsActive int    `json:"circuits_active"`
}

// AdminTorConfig contains only the settings editable in the Tor admin UI.
type AdminTorConfig struct {
	Enabled             bool `json:"enabled"`
	UseNetwork          bool `json:"use_network"`
	AllowUserPreference bool `json:"allow_user_preference"`
}

// AdminTorSettingsResponse is the Tor status and editable configuration resource.
type AdminTorSettingsResponse struct {
	Status AdminTorStatus `json:"status"`
	Config AdminTorConfig `json:"config"`
}

// AdminTorSettingsPatch contains the only Tor settings editable through the API.
type AdminTorSettingsPatch struct {
	Enabled             *bool `json:"enabled"`
	UseNetwork          *bool `json:"use_network"`
	AllowUserPreference *bool `json:"allow_user_preference"`
}

// AdminTorSettingsUpdateResponse reports a saved settings update.
type AdminTorSettingsUpdateResponse struct {
	Success bool           `json:"success"`
	Status  AdminTorStatus `json:"status"`
}

type AdminTorRestartResponse struct {
	Status AdminTorStatus `json:"status"`
}

type TorValidationIssue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

type AdminTorValidationResponse struct {
	Valid  bool                 `json:"valid"`
	Errors []TorValidationIssue `json:"errors"`
}

type AdminTorAddressResponse struct {
	Message string `json:"message"`
	Address string `json:"address"`
}

type TorVanityStatus struct {
	State          string   `json:"state"`
	Prefix         string   `json:"prefix"`
	Workers        int      `json:"workers"`
	Attempts       uint64   `json:"attempts"`
	Rate           uint64   `json:"rate"`
	ElapsedSeconds int64    `json:"elapsed_seconds"`
	Candidates     []string `json:"candidates"`
}

type TorVanityRequest struct {
	Prefix  string `json:"prefix"`
	Workers *int   `json:"workers,omitempty"`
}

type TorVanityApplyRequest struct {
	Address string `json:"address"`
}

type TorVanityActionResponse struct {
	Message string `json:"message"`
	Address string `json:"address,omitempty"`
}

// AdminI2PStatus is the read-only status visible on the authenticated admin API.
type AdminI2PStatus struct {
	State          string `json:"state"`
	Provider       string `json:"provider"`
	BinaryPath     string `json:"binary_path"`
	SAMAddress     string `json:"sam_address"`
	EepsiteAddress string `json:"eepsite_address"`
	UptimeSeconds  int64  `json:"uptime_seconds"`
}

// AdminI2PConfig contains only the settings documented for the I2P admin API.
type AdminI2PConfig struct {
	Enabled    bool   `json:"enabled"`
	Binary     string `json:"binary"`
	SAMAddress string `json:"sam_address"`
}

// AdminI2PSettingsResponse is the I2P status and editable configuration resource.
type AdminI2PSettingsResponse struct {
	Status AdminI2PStatus `json:"status"`
	Config AdminI2PConfig `json:"config"`
}

// AdminI2PSettingsPatch contains the writable I2P admin API settings.
type AdminI2PSettingsPatch struct {
	Enabled          *bool   `json:"enabled"`
	Binary           *string `json:"binary"`
	SAMAddress       *string `json:"sam_address"`
	VirtualPort      *int    `json:"virtual_port"`
	InboundLength    *int    `json:"inbound_length"`
	OutboundLength   *int    `json:"outbound_length"`
	InboundQuantity  *int    `json:"inbound_quantity"`
	OutboundQuantity *int    `json:"outbound_quantity"`
	SignatureType    *int    `json:"signature_type"`
	BootstrapTimeout *int    `json:"bootstrap_timeout"`
}

type AdminI2PSettingsUpdateResponse struct {
	Message string         `json:"message"`
	Status  AdminI2PStatus `json:"status"`
	Config  AdminI2PConfig `json:"config"`
}

type AdminI2PValidationResponse struct {
	Message string         `json:"message"`
	Config  AdminI2PConfig `json:"config"`
}

type AdminI2PRegenerateResponse struct {
	Message string         `json:"message"`
	Address string         `json:"address"`
	Status  AdminI2PStatus `json:"status"`
}

type AdminI2PRestartResponse struct {
	Message string         `json:"message"`
	Status  AdminI2PStatus `json:"status"`
}
