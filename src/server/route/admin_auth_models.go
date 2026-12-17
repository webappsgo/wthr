package route

import (
	"encoding/json"

	"github.com/webappsgo/wthr/src/server/service"
)

// OIDCProvider is the operator-managed OIDC configuration accepted by the
// authentication settings form. ClientSecret is write-only and is never part
// of a provider response.
type OIDCProvider struct {
	Name                   string                         `json:"name" yaml:"name"`
	DisplayName            string                         `json:"display_name" yaml:"display_name"`
	Enabled                bool                           `json:"enabled" yaml:"enabled"`
	ClientID               string                         `json:"client_id" yaml:"client_id"`
	ClientSecret           string                         `json:"client_secret,omitempty" yaml:"client_secret,omitempty" secret:"true"`
	IssuerURL              string                         `json:"issuer_url" yaml:"issuer_url"`
	RedirectURL            string                         `json:"redirect_url" yaml:"redirect_url"`
	Scopes                 []string                       `json:"scopes,omitempty" yaml:"scopes,omitempty"`
	AutoRegister           bool                           `json:"auto_register" yaml:"auto_register"`
	ClaimsMapping          service.OIDCClaimsMapping      `json:"claims_mapping" yaml:"claims_mapping"`
	UsernameResolution     service.OIDCUsernameResolution `json:"username_resolution" yaml:"username_resolution"`
	AdminGroups            []string                       `json:"admin_groups,omitempty" yaml:"admin_groups,omitempty"`
	RoleMapping            map[string][]string            `json:"role_mapping,omitempty" yaml:"role_mapping,omitempty"`
	PKCE                   bool                           `json:"pkce" yaml:"pkce"`
	UseState               bool                           `json:"use_state" yaml:"use_state"`
	UseNonce               bool                           `json:"use_nonce" yaml:"use_nonce"`
	DiscoveryCacheTTL      string                         `json:"discovery_cache_ttl" yaml:"discovery_cache_ttl"`
	ClockSkew              string                         `json:"clock_skew" yaml:"clock_skew"`
	TokenRefreshInterval   string                         `json:"token_refresh_interval" yaml:"token_refresh_interval"`
	RPInitiatedLogout      *bool                          `json:"rp_initiated_logout" yaml:"rp_initiated_logout"`
	BackchannelLogout      bool                           `json:"backchannel_logout" yaml:"backchannel_logout"`
	RevokeSessionsOnDelete *bool                          `json:"revoke_sessions_on_delete,omitempty" yaml:"revoke_sessions_on_delete,omitempty"`
}

// AdminAuthSettingsUpdateRequest is the input accepted by the admin auth
// settings form and its JSON counterpart. Secret values are request-only.
type AdminAuthSettingsUpdateRequest struct {
	AdminIdleTimeout        string                       `json:"session.admin.idle_timeout,omitempty"`
	UserIdleTimeout         string                       `json:"session.user.idle_timeout,omitempty"`
	SessionExtendOnActivity *bool                        `json:"session.extend_on_activity,omitempty"`
	MFAEnabled              *bool                        `json:"security.mfa.enabled,omitempty"`
	MFAMethods              []string                     `json:"security.mfa.methods,omitempty"`
	OIDCEnabled             bool                         `json:"oidc_enabled"`
	OIDCProviders           []OIDCProvider               `json:"oidc_providers"`
	SAMLEnabled             bool                         `json:"saml_enabled"`
	SAMLProviders           []service.SAMLProviderConfig `json:"saml_providers"`
	LDAPEnabled             bool                         `json:"ldap_enabled"`
	LDAPServer              string                       `json:"ldap_server"`
	LDAPPort                int                          `json:"ldap_port"`
	LDAPBindDN              string                       `json:"ldap_bind_dn"`
	LDAPBindPassword        string                       `json:"ldap_bind_password,omitempty"`
	LDAPBaseDN              string                       `json:"ldap_base_dn"`
	LDAPUserFilter          string                       `json:"ldap_user_filter"`
	LDAPProviders           []LDAPProviderRequest        `json:"ldap_providers,omitempty"`
	TOTPEnabled             bool                         `json:"totp_enabled"`
	TOTPIssuer              string                       `json:"totp_issuer"`
	TOTPDigits              int                          `json:"totp_digits"`
	TOTPPeriod              int                          `json:"totp_period"`
	PasskeysEnabled         bool                         `json:"passkeys_enabled"`
	PasskeysRPID            string                       `json:"passkeys_rp_id"`
	PasskeysRPName          string                       `json:"passkeys_rp_name"`
}

// OIDCProviderSummary is safe to return from shared auth settings. It reports
// whether a secret is configured without returning the secret itself.
type OIDCProviderSummary struct {
	Name        string `json:"name"`
	ClientID    string `json:"client_id"`
	IssuerURL   string `json:"issuer_url"`
	RedirectURL string `json:"redirect_url"`
	Configured  bool   `json:"configured"`
}

// LDAPProviderSummary is safe to return from shared auth settings. It reports
// whether a bind password is configured without returning the password.
type LDAPProviderSummary struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Enabled     bool   `json:"enabled"`
	Server      string `json:"server"`
	Port        int    `json:"port"`
	TLSMode     string `json:"tls_mode"`
	Configured  bool   `json:"configured"`
}

// SAMLProviderResponse exposes the provider configuration needed by the admin
// API while omitting private keys, credentials, and local filesystem paths.
type SAMLProviderResponse struct {
	Name                       string                     `json:"name"`
	DisplayName                string                     `json:"display_name"`
	Enabled                    bool                       `json:"enabled"`
	IDPMetadataURL             string                     `json:"idp_metadata_url"`
	SPEntityID                 string                     `json:"sp_entity_id"`
	ACSURL                     string                     `json:"acs_url"`
	WantAssertionsSigned       bool                       `json:"want_assertions_signed"`
	SignRequests               bool                       `json:"sign_requests"`
	ClockSkew                  string                     `json:"clock_skew"`
	AutoRegister               bool                       `json:"auto_register"`
	AttributeMapping           service.SAMLAttributeMap   `json:"attribute_mapping"`
	UsernameResolution         service.SAMLUsernameConfig `json:"username_resolution"`
	AdminGroups                []string                   `json:"admin_groups"`
	RoleMapping                map[string][]string        `json:"role_mapping"`
	NameIDFormat               string                     `json:"nameid_format"`
	AutoGenerateCert           bool                       `json:"auto_generate_cert"`
	PreviousSPCertificate      string                     `json:"sp_previous_certificate,omitempty"`
	PreviousSPCertificateUntil string                     `json:"sp_previous_certificate_until,omitempty"`
	CertExpiryDays             int                        `json:"cert_expiry_days"`
	SLOEnabled                 bool                       `json:"slo_enabled"`
	IDPSLOURL                  string                     `json:"idp_slo_url"`
	AllowIDPInitiated          bool                       `json:"allow_idp_initiated"`
}

// SAMLProvidersResponse is the data payload returned by the provider list API.
type SAMLProvidersResponse struct {
	Providers []SAMLProviderResponse `json:"providers"`
}

// SAMLProviderResponseFromConfig copies only API-safe SAML provider fields.
func SAMLProviderResponseFromConfig(provider service.SAMLProviderConfig) SAMLProviderResponse {
	return SAMLProviderResponse{
		Name:                       provider.Name,
		DisplayName:                provider.DisplayName,
		Enabled:                    provider.Enabled,
		IDPMetadataURL:             provider.IDPMetadataURL,
		SPEntityID:                 provider.SPEntityID,
		ACSURL:                     provider.ACSURL,
		WantAssertionsSigned:       provider.WantAssertionsSigned,
		SignRequests:               provider.SignRequests,
		ClockSkew:                  provider.ClockSkew,
		AutoRegister:               provider.AutoRegister,
		AttributeMapping:           provider.AttributeMapping,
		UsernameResolution:         provider.UsernameResolution,
		AdminGroups:                provider.AdminGroups,
		RoleMapping:                provider.RoleMapping,
		NameIDFormat:               provider.NameIDFormat,
		AutoGenerateCert:           provider.AutoGenerateCert,
		PreviousSPCertificate:      provider.PreviousSPCertificate,
		PreviousSPCertificateUntil: provider.PreviousSPCertificateUntil,
		CertExpiryDays:             provider.CertExpiryDays,
		SLOEnabled:                 provider.SLOEnabled,
		IDPSLOURL:                  provider.IDPSLOURL,
		AllowIDPInitiated:          provider.AllowIDPInitiated,
	}
}

// AuthSettingsResponse is the public shape of the authenticated shared auth
// settings API response. Provider credentials are represented only by the
// configured booleans in their summaries.
type AuthSettingsResponse struct {
	OIDCEnabled     bool                   `json:"oidc_enabled"`
	OIDCProviders   []OIDCProviderSummary  `json:"oidc_providers"`
	SAMLEnabled     bool                   `json:"saml_enabled"`
	SAMLProviders   []SAMLProviderResponse `json:"saml_providers"`
	LDAPEnabled     bool                   `json:"ldap_enabled"`
	LDAPProviders   []LDAPProviderSummary  `json:"ldap_providers"`
	TOTPEnabled     bool                   `json:"totp_enabled"`
	PasskeysEnabled bool                   `json:"passkeys_enabled"`
	Policy          map[string]interface{} `json:"policy"`
}

// AuthSettingsPatch is a partial flat settings object. The handler validates
// each key against its documented writable set before persistence.
type AuthSettingsPatch map[string]json.RawMessage
