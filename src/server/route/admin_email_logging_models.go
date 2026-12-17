package route

// AdminEmailProfileUpdateRequest contains the editable fields for the signed-in
// administrator's profile and email settings.
type AdminEmailProfileUpdateRequest struct {
	Username          *string `json:"username,omitempty"`
	Email             *string `json:"email,omitempty"`
	NotificationEmail *string `json:"notification_email,omitempty"`
	CurrentPassword   string  `json:"current_password,omitempty"`
	TOTPCode          string  `json:"totp_code,omitempty"`
}

// AdminEmailProfile contains the non-secret profile fields returned after an
// administrator updates their profile.
type AdminEmailProfile struct {
	Username                  string `json:"username"`
	Email                     string `json:"email"`
	EmailVerified             bool   `json:"email_verified"`
	NotificationEmail         string `json:"notification_email,omitempty"`
	NotificationEmailVerified bool   `json:"notification_email_verified"`
}

// AdminEmailPendingAddresses contains addresses awaiting verification.
type AdminEmailPendingAddresses struct {
	Account      string `json:"account,omitempty"`
	Notification string `json:"notification,omitempty"`
}

// AdminEmailProfileUpdateResponse reports the update state and safe profile
// fields. It never contains password hashes or API token material.
type AdminEmailProfileUpdateResponse struct {
	OK            bool                        `json:"ok"`
	Status        string                      `json:"status"`
	Profile       AdminEmailProfile           `json:"profile"`
	PendingEmails *AdminEmailPendingAddresses `json:"pending_emails,omitempty"`
}

// AdminEmailTemplate is one editable template's subject and body.
type AdminEmailTemplate struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// AdminEmailTemplateListItem describes an embedded default or custom override.
type AdminEmailTemplateListItem struct {
	Name   string `json:"name"`
	Status string `json:"status"`
}

// AdminEmailTemplatesResponse lists all editable templates.
type AdminEmailTemplatesResponse struct {
	Templates []AdminEmailTemplateListItem `json:"templates"`
}

// AdminEmailTemplateUpdateRequest supplies a subject and body for a template.
type AdminEmailTemplateUpdateRequest struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// AdminEmailTemplateMessageResponse reports a template action result.
type AdminEmailTemplateMessageResponse struct {
	Message string `json:"message"`
}

// AdminEmailTemplateTestRequest supplies optional unsaved editor content and
// the one required test recipient.
type AdminEmailTemplateTestRequest struct {
	To      string `json:"to"`
	Subject string `json:"subject,omitempty"`
	Body    string `json:"body,omitempty"`
}

// AdminEmailTemplateTestResponse confirms the test email sent to one address.
type AdminEmailTemplateTestResponse struct {
	SentTo   string `json:"sent_to"`
	Template string `json:"template"`
	Subject  string `json:"subject"`
}

// AdminEmailTemplatePreviewRequest supplies content rendered with sample data.
type AdminEmailTemplatePreviewRequest struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// AdminEmailTemplatePreviewResponse contains the named template and its
// rendered subject and body.
type AdminEmailTemplatePreviewResponse struct {
	Template string `json:"template"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
}

// AdminSyslogConfiguration is the redacted, file-path-only portion of the
// syslog sink configuration defined by AI.md PART 11.
type AdminSyslogConfiguration struct {
	Enabled           bool   `json:"enabled"`
	ForwardDebug      bool   `json:"forward_debug"`
	Address           string `json:"address"`
	Transport         string `json:"transport"`
	AppName           string `json:"app_name"`
	Facility          string `json:"facility"`
	TLSVerifyPeer     bool   `json:"tls_verify_peer"`
	TLSCAFile         string `json:"tls_ca_file"`
	TLSClientCertFile string `json:"tls_client_cert_file"`
	TLSClientKeyFile  string `json:"tls_client_key_file"`
}

// AdminSyslogConfigureRequest supplies the supported syslog sink settings.
type AdminSyslogConfigureRequest AdminSyslogConfiguration

// AdminSyslogConfigureResponse returns the persisted syslog settings without
// exposing private-key bytes or other credential material.
type AdminSyslogConfigureResponse struct {
	Configuration AdminSyslogConfiguration `json:"configuration"`
}
