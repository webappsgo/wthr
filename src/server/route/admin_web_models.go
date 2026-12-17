package route

// AdminWebSettingsResponse reports the web feature toggles from the settings API.
type AdminWebSettingsResponse struct {
	RobotsTxt        bool                     `json:"robots_txt"`
	SecurityTxt      bool                     `json:"security_txt"`
	Healthz          AdminWebHealthzSettings  `json:"healthz"`
	WellKnownEntries []AdminWebWellKnownEntry `json:"well_known_entries"`
}

// AdminWebHealthzSettings reports the configured health endpoint aliases.
type AdminWebHealthzSettings struct {
	Root AdminWebHealthzRootSettings `json:"root"`
}

// AdminWebHealthzRootSettings reports whether /healthz is mounted.
type AdminWebHealthzRootSettings struct {
	Enabled bool `json:"enabled"`
}

// AdminWebSettingsPatchRequest changes the supported web feature toggles.
type AdminWebSettingsPatchRequest struct {
	RobotsTxt   *bool `json:"robots_txt,omitempty"`
	SecurityTxt *bool `json:"security_txt,omitempty"`
}

// AdminWebSettingsUpdateResponse confirms a successful web settings update.
type AdminWebSettingsUpdateResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

// AdminWebFeedSettingsRequest updates syndication feed limits.
type AdminWebFeedSettingsRequest struct {
	MaxItems int    `json:"max_items" binding:"min=1,max=200"`
	Title    string `json:"title" binding:"max=140"`
}

// AdminWebFeedSettingsResponse is the saved feed configuration.
type AdminWebFeedSettingsResponse struct {
	MaxItems int    `json:"max_items"`
	Title    string `json:"title"`
}

// AdminWebRobotsResponse returns robots.txt settings and the rendered preview.
type AdminWebRobotsResponse struct {
	Allow   []string `json:"allow"`
	Deny    []string `json:"deny"`
	Preview string   `json:"preview"`
}

// AdminWebRobotsUpdateRequest replaces the robots allow and deny path lists.
type AdminWebRobotsUpdateRequest struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// AdminWebRobotsUpdateData is the successful robots update result.
type AdminWebRobotsUpdateData struct {
	Message string                 `json:"message"`
	Robots  AdminWebRobotsResponse `json:"robots"`
}

// AdminWebRobotsPreviewResponse contains the generated robots.txt body.
type AdminWebRobotsPreviewResponse struct {
	Preview string `json:"preview"`
}

// AdminWebCORSPreview contains the actual preflight headers for the selected policy.
type AdminWebCORSPreview struct {
	AllowOrigin      string `json:"Access-Control-Allow-Origin,omitempty"`
	AllowMethods     string `json:"Access-Control-Allow-Methods,omitempty"`
	AllowHeaders     string `json:"Access-Control-Allow-Headers,omitempty"`
	AllowCredentials string `json:"Access-Control-Allow-Credentials,omitempty"`
	MaxAge           string `json:"Access-Control-Max-Age,omitempty"`
	Vary             string `json:"Vary,omitempty"`
}

// AdminWebCORSResponse returns the configured policy and its preview.
type AdminWebCORSResponse struct {
	CORS     string              `json:"cors"`
	AllowAll bool                `json:"allow_all"`
	Origins  string              `json:"origins"`
	Preview  AdminWebCORSPreview `json:"preview"`
}

// AdminWebCORSUpdateRequest supplies the admin editor's CORS controls.
type AdminWebCORSUpdateRequest struct {
	AllowAll bool   `json:"allow_all"`
	Origins  string `json:"origins"`
}

// AdminWebCORSUpdateData is the successful CORS update result.
type AdminWebCORSUpdateData struct {
	Message string               `json:"message"`
	CORS    AdminWebCORSResponse `json:"cors"`
}

// AdminWebSecurityResponse returns the canonical settings and rendered security.txt preview.
type AdminWebSecurityResponse struct {
	Contact    []string `json:"contact"`
	Expires    string   `json:"expires"`
	Keyservers []string `json:"keyservers"`
	Preview    string   `json:"preview"`
}

// AdminWebSecurityUpdateRequest changes the generated security.txt inputs.
type AdminWebSecurityUpdateRequest struct {
	Contact    *[]string `json:"contact,omitempty"`
	Expires    *string   `json:"expires,omitempty"`
	Keyservers *[]string `json:"keyservers,omitempty"`
}

// AdminWebSecurityPreviewResponse contains the generated security.txt body.
type AdminWebSecurityPreviewResponse struct {
	Preview string `json:"preview"`
}

// AdminWebSecurityUpdateResponse reports a successful security.txt update.
type AdminWebSecurityUpdateResponse struct {
	OK         bool     `json:"ok"`
	Message    string   `json:"message"`
	Contact    []string `json:"contact"`
	Expires    string   `json:"expires"`
	Keyservers []string `json:"keyservers"`
	Preview    string   `json:"preview"`
}

// AdminWebWellKnownEntry describes one supported well-known resource.
type AdminWebWellKnownEntry struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Status string `json:"status"`
}

// AdminWebWellKnownResponse returns supported well-known resource metadata.
type AdminWebWellKnownResponse struct {
	Entries []AdminWebWellKnownEntry `json:"entries"`
}

// AdminWebWellKnownPreviewResponse returns the exact rendered preview.
type AdminWebWellKnownPreviewResponse struct {
	Name     string `json:"name"`
	Body     string `json:"body"`
	Source   string `json:"source"`
	Status   int    `json:"status,omitempty"`
	Location string `json:"location,omitempty"`
}
