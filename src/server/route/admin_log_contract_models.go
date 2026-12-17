package route

// AdminLogKindSettings contains the configured format and its allowed values.
// AdminLogSettingsResponse returns log format and syslog settings without
// exposing secret file contents or paths outside the configured SSL folder.
type AdminLogSettingsResponse struct {
	Log          AdminLogSettings    `json:"log"`
	AllowedTypes map[string][]string `json:"allowed_types"`
}

type AdminLogSettings struct {
	Access   AdminLogAccessSettings   `json:"access"`
	Server   AdminLogKindSettings     `json:"server"`
	Error    AdminLogKindSettings     `json:"error"`
	Audit    AdminLogKindSettings     `json:"audit"`
	Security AdminLogKindSettings     `json:"security"`
	Debug    AdminLogKindSettings     `json:"debug"`
	Custom   string                   `json:"custom"`
	Compress bool                     `json:"compress"`
	Syslog   AdminSyslogConfiguration `json:"syslog"`
}

type AdminLogKindSettings struct {
	Type string `json:"type"`
}

type AdminLogAccessSettings struct {
	Type   string `json:"type"`
	Custom string `json:"custom"`
}

// AdminLogSettingsPatch applies only the supplied format and syslog fields.
type AdminLogSettingsPatch struct {
	Log *AdminLogSettingsPatchValues `json:"log"`
}

type AdminLogSettingsPatchValues struct {
	Access   *AdminLogKindPatch        `json:"access,omitempty"`
	Server   *AdminLogKindPatch        `json:"server,omitempty"`
	Error    *AdminLogKindPatch        `json:"error,omitempty"`
	Audit    *AdminLogKindPatch        `json:"audit,omitempty"`
	Security *AdminLogKindPatch        `json:"security,omitempty"`
	Debug    *AdminLogKindPatch        `json:"debug,omitempty"`
	Custom   *string                   `json:"custom,omitempty"`
	Compress *bool                     `json:"compress,omitempty"`
	Syslog   *AdminSyslogSettingsPatch `json:"syslog,omitempty"`
}

// AdminLogKindPatch updates the format for one log kind.
type AdminLogKindPatch struct {
	Type   *string `json:"type,omitempty"`
	Custom *string `json:"custom,omitempty"`
}

// AdminSyslogSettingsPatch contains the public syslog settings accepted by
// the log settings API. TLS file fields are relative names under config/ssl.
type AdminSyslogSettingsPatch struct {
	Enabled           *bool   `json:"enabled,omitempty"`
	ForwardDebug      *bool   `json:"forward_debug,omitempty"`
	Address           *string `json:"address,omitempty"`
	Transport         *string `json:"transport,omitempty"`
	AppName           *string `json:"app_name,omitempty"`
	Facility          *string `json:"facility,omitempty"`
	TLSVerifyPeer     *bool   `json:"tls_verify_peer,omitempty"`
	TLSCAFile         *string `json:"tls_ca_file,omitempty"`
	TLSClientCertFile *string `json:"tls_client_cert_file,omitempty"`
	TLSClientKeyFile  *string `json:"tls_client_key_file,omitempty"`
}

// AdminLogExportResponse describes the entry count in a streamed export.
type AdminLogExportResponse struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// AdminFail2banFile describes generated text for operator installation.
type AdminFail2banFile struct {
	File      string `json:"file"`
	InstallTo string `json:"install_to"`
	Content   string `json:"content"`
}

// AdminFail2banResponse contains generated filter and jail file contents.
type AdminFail2banResponse struct {
	Filter AdminFail2banFile `json:"filter"`
	Jail   AdminFail2banFile `json:"jail"`
}

// AdminLogFormatTestRequest selects a format and optional custom template.
type AdminLogFormatTestRequest struct {
	Kind   string `json:"kind"`
	Type   string `json:"type"`
	Custom string `json:"custom,omitempty"`
}

// AdminLogFormatTestResponse returns the rendered, non-persisted sample line.
type AdminLogFormatTestResponse struct {
	Kind string `json:"kind"`
	Type string `json:"type"`
	Line string `json:"line"`
}
