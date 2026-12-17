package route

import "github.com/webappsgo/wthr/src/server/service"

// OIDCProviderRequest is the writable configuration for one OIDC provider.
// ClientSecret is accepted on create and when rotating the provider secret.
type OIDCProviderRequest struct {
	Name                   string                         `json:"name"`
	DisplayName            string                         `json:"display_name"`
	Enabled                bool                           `json:"enabled"`
	ClientID               string                         `json:"client_id"`
	ClientSecret           string                         `json:"client_secret,omitempty" secret:"true"`
	IssuerURL              string                         `json:"issuer_url"`
	RedirectURL            string                         `json:"redirect_url"`
	Scopes                 []string                       `json:"scopes,omitempty"`
	AutoRegister           bool                           `json:"auto_register"`
	ClaimsMapping          service.OIDCClaimsMapping      `json:"claims_mapping"`
	UsernameResolution     service.OIDCUsernameResolution `json:"username_resolution"`
	AdminGroups            []string                       `json:"admin_groups,omitempty"`
	RoleMapping            map[string][]string            `json:"role_mapping,omitempty"`
	PKCE                   bool                           `json:"pkce"`
	UseState               bool                           `json:"use_state"`
	UseNonce               bool                           `json:"use_nonce"`
	DiscoveryCacheTTL      string                         `json:"discovery_cache_ttl"`
	ClockSkew              string                         `json:"clock_skew"`
	TokenRefreshInterval   string                         `json:"token_refresh_interval"`
	RPInitiatedLogout      *bool                          `json:"rp_initiated_logout"`
	BackchannelLogout      bool                           `json:"backchannel_logout"`
	GroupsClaim            string                         `json:"groups_claim,omitempty"`
	UsernameClaim          string                         `json:"username_claim,omitempty"`
	EmailClaim             string                         `json:"email_claim,omitempty"`
	NameClaim              string                         `json:"name_claim,omitempty"`
	RevokeSessionsOnDelete *bool                          `json:"revoke_sessions_on_delete,omitempty"`
}

// OIDCProviderResponse is the configured provider data returned by the API.
// The client secret is deliberately absent.
type OIDCProviderResponse struct {
	Name                   string                         `json:"name"`
	DisplayName            string                         `json:"display_name"`
	Enabled                bool                           `json:"enabled"`
	ClientID               string                         `json:"client_id"`
	IssuerURL              string                         `json:"issuer_url"`
	RedirectURL            string                         `json:"redirect_url"`
	Scopes                 []string                       `json:"scopes,omitempty"`
	AutoRegister           bool                           `json:"auto_register"`
	ClaimsMapping          service.OIDCClaimsMapping      `json:"claims_mapping"`
	UsernameResolution     service.OIDCUsernameResolution `json:"username_resolution"`
	AdminGroups            []string                       `json:"admin_groups,omitempty"`
	RoleMapping            map[string][]string            `json:"role_mapping,omitempty"`
	PKCE                   bool                           `json:"pkce"`
	UseState               bool                           `json:"use_state"`
	UseNonce               bool                           `json:"use_nonce"`
	DiscoveryCacheTTL      string                         `json:"discovery_cache_ttl"`
	ClockSkew              string                         `json:"clock_skew"`
	TokenRefreshInterval   string                         `json:"token_refresh_interval"`
	RPInitiatedLogout      bool                           `json:"rp_initiated_logout"`
	BackchannelLogout      bool                           `json:"backchannel_logout"`
	GroupsClaim            string                         `json:"groups_claim,omitempty"`
	UsernameClaim          string                         `json:"username_claim,omitempty"`
	EmailClaim             string                         `json:"email_claim,omitempty"`
	NameClaim              string                         `json:"name_claim,omitempty"`
	RevokeSessionsOnDelete *bool                          `json:"revoke_sessions_on_delete,omitempty"`
}

// OIDCProviderPatch is the partial writable configuration for an existing
// provider. The provider name is fixed by the URL path.
type OIDCProviderPatch struct {
	DisplayName            *string                         `json:"display_name,omitempty"`
	Enabled                *bool                           `json:"enabled,omitempty"`
	ClientID               *string                         `json:"client_id,omitempty"`
	ClientSecret           *string                         `json:"client_secret,omitempty" secret:"true"`
	IssuerURL              *string                         `json:"issuer_url,omitempty"`
	RedirectURL            *string                         `json:"redirect_url,omitempty"`
	Scopes                 *[]string                       `json:"scopes,omitempty"`
	AutoRegister           *bool                           `json:"auto_register,omitempty"`
	ClaimsMapping          *service.OIDCClaimsMapping      `json:"claims_mapping,omitempty"`
	UsernameResolution     *service.OIDCUsernameResolution `json:"username_resolution,omitempty"`
	AdminGroups            *[]string                       `json:"admin_groups,omitempty"`
	RoleMapping            *map[string][]string            `json:"role_mapping,omitempty"`
	PKCE                   *bool                           `json:"pkce,omitempty"`
	UseState               *bool                           `json:"use_state,omitempty"`
	UseNonce               *bool                           `json:"use_nonce,omitempty"`
	DiscoveryCacheTTL      *string                         `json:"discovery_cache_ttl,omitempty"`
	ClockSkew              *string                         `json:"clock_skew,omitempty"`
	TokenRefreshInterval   *string                         `json:"token_refresh_interval,omitempty"`
	RPInitiatedLogout      *bool                           `json:"rp_initiated_logout,omitempty"`
	BackchannelLogout      *bool                           `json:"backchannel_logout,omitempty"`
	GroupsClaim            *string                         `json:"groups_claim,omitempty"`
	UsernameClaim          *string                         `json:"username_claim,omitempty"`
	EmailClaim             *string                         `json:"email_claim,omitempty"`
	NameClaim              *string                         `json:"name_claim,omitempty"`
	RevokeSessionsOnDelete *bool                           `json:"revoke_sessions_on_delete,omitempty"`
}

// Apply overlays only the fields explicitly present in the patch.
func (patch OIDCProviderPatch) Apply(provider OIDCProviderRequest) OIDCProviderRequest {
	if patch.DisplayName != nil {
		provider.DisplayName = *patch.DisplayName
	}
	if patch.Enabled != nil {
		provider.Enabled = *patch.Enabled
	}
	if patch.ClientID != nil {
		provider.ClientID = *patch.ClientID
	}
	if patch.ClientSecret != nil {
		provider.ClientSecret = *patch.ClientSecret
	}
	if patch.IssuerURL != nil {
		provider.IssuerURL = *patch.IssuerURL
	}
	if patch.RedirectURL != nil {
		provider.RedirectURL = *patch.RedirectURL
	}
	if patch.Scopes != nil {
		provider.Scopes = *patch.Scopes
	}
	if patch.AutoRegister != nil {
		provider.AutoRegister = *patch.AutoRegister
	}
	if patch.ClaimsMapping != nil {
		provider.ClaimsMapping = *patch.ClaimsMapping
	}
	if patch.UsernameResolution != nil {
		provider.UsernameResolution = *patch.UsernameResolution
	}
	if patch.AdminGroups != nil {
		provider.AdminGroups = *patch.AdminGroups
	}
	if patch.RoleMapping != nil {
		provider.RoleMapping = *patch.RoleMapping
	}
	if patch.PKCE != nil {
		provider.PKCE = *patch.PKCE
	}
	if patch.UseState != nil {
		provider.UseState = *patch.UseState
	}
	if patch.UseNonce != nil {
		provider.UseNonce = *patch.UseNonce
	}
	if patch.DiscoveryCacheTTL != nil {
		provider.DiscoveryCacheTTL = *patch.DiscoveryCacheTTL
	}
	if patch.ClockSkew != nil {
		provider.ClockSkew = *patch.ClockSkew
	}
	if patch.TokenRefreshInterval != nil {
		provider.TokenRefreshInterval = *patch.TokenRefreshInterval
	}
	if patch.RPInitiatedLogout != nil {
		provider.RPInitiatedLogout = patch.RPInitiatedLogout
	}
	if patch.BackchannelLogout != nil {
		provider.BackchannelLogout = *patch.BackchannelLogout
	}
	if patch.GroupsClaim != nil {
		provider.GroupsClaim = *patch.GroupsClaim
	}
	if patch.UsernameClaim != nil {
		provider.UsernameClaim = *patch.UsernameClaim
	}
	if patch.EmailClaim != nil {
		provider.EmailClaim = *patch.EmailClaim
	}
	if patch.NameClaim != nil {
		provider.NameClaim = *patch.NameClaim
	}
	if patch.RevokeSessionsOnDelete != nil {
		provider.RevokeSessionsOnDelete = patch.RevokeSessionsOnDelete
	}
	return provider
}

// OIDCProvidersResponse is the provider-list payload.
type OIDCProvidersResponse struct {
	Providers []OIDCProviderResponse `json:"providers"`
}

// OIDCProviderTestResponse contains safe discovery-test details.
type OIDCProviderTestResponse struct {
	Provider           string `json:"provider"`
	Reachable          bool   `json:"reachable"`
	Error              string `json:"error,omitempty"`
	ClientIDConfigured bool   `json:"client_id_configured,omitempty"`
}

// OIDCProviderResponseFromRequest copies provider fields except its secret.
func OIDCProviderResponseFromRequest(provider OIDCProviderRequest) OIDCProviderResponse {
	return OIDCProviderResponse{
		Name:                   provider.Name,
		DisplayName:            provider.DisplayName,
		Enabled:                provider.Enabled,
		ClientID:               provider.ClientID,
		IssuerURL:              provider.IssuerURL,
		RedirectURL:            provider.RedirectURL,
		Scopes:                 provider.Scopes,
		AutoRegister:           provider.AutoRegister,
		ClaimsMapping:          provider.ClaimsMapping,
		UsernameResolution:     provider.UsernameResolution,
		AdminGroups:            provider.AdminGroups,
		RoleMapping:            provider.RoleMapping,
		PKCE:                   provider.PKCE,
		UseState:               provider.UseState,
		UseNonce:               provider.UseNonce,
		DiscoveryCacheTTL:      provider.DiscoveryCacheTTL,
		ClockSkew:              provider.ClockSkew,
		TokenRefreshInterval:   provider.TokenRefreshInterval,
		RPInitiatedLogout:      provider.RPInitiatedLogout == nil || *provider.RPInitiatedLogout,
		BackchannelLogout:      provider.BackchannelLogout,
		GroupsClaim:            provider.GroupsClaim,
		UsernameClaim:          provider.UsernameClaim,
		EmailClaim:             provider.EmailClaim,
		NameClaim:              provider.NameClaim,
		RevokeSessionsOnDelete: provider.RevokeSessionsOnDelete,
	}
}

// LDAPProviderRequest is the writable configuration for one LDAP provider.
// BindPassword is accepted on create or when replacing the stored credential.
type LDAPProviderRequest struct {
	Name               string                         `json:"name"`
	DisplayName        string                         `json:"display_name"`
	Enabled            bool                           `json:"enabled"`
	AutoRegister       bool                           `json:"auto_register"`
	Server             string                         `json:"server"`
	Port               int                            `json:"port"`
	TLSMode            string                         `json:"tls_mode"`
	BindDN             string                         `json:"bind_dn"`
	BindPassword       string                         `json:"bind_password,omitempty" secret:"true"`
	BaseDN             string                         `json:"base_dn"`
	UserFilter         string                         `json:"user_filter"`
	UsernameAttribute  string                         `json:"username_attribute"`
	EmailAttribute     string                         `json:"email_attribute"`
	NameAttribute      string                         `json:"name_attribute"`
	GroupsAttribute    string                         `json:"groups_attribute"`
	UniqueIDAttribute  string                         `json:"unique_id_attribute"`
	AdminGroups        []string                       `json:"admin_groups"`
	RoleMapping        map[string][]string            `json:"role_mapping"`
	UsernameResolution service.OIDCUsernameResolution `json:"username_resolution"`
	AttributeMapping   map[string]string              `json:"attribute_mapping,omitempty"`
}

// LDAPProviderResponse is the configured provider data returned by the API.
// The bind password is deliberately absent.
type LDAPProviderResponse struct {
	Name               string                         `json:"name"`
	DisplayName        string                         `json:"display_name"`
	Enabled            bool                           `json:"enabled"`
	AutoRegister       bool                           `json:"auto_register"`
	Server             string                         `json:"server"`
	Port               int                            `json:"port"`
	TLSMode            string                         `json:"tls_mode"`
	BindDN             string                         `json:"bind_dn"`
	BaseDN             string                         `json:"base_dn"`
	UserFilter         string                         `json:"user_filter"`
	UsernameAttribute  string                         `json:"username_attribute"`
	EmailAttribute     string                         `json:"email_attribute"`
	NameAttribute      string                         `json:"name_attribute"`
	GroupsAttribute    string                         `json:"groups_attribute"`
	UniqueIDAttribute  string                         `json:"unique_id_attribute"`
	AdminGroups        []string                       `json:"admin_groups"`
	RoleMapping        map[string][]string            `json:"role_mapping"`
	UsernameResolution service.OIDCUsernameResolution `json:"username_resolution"`
	AttributeMapping   map[string]string              `json:"attribute_mapping,omitempty"`
}

// LDAPProviderPatch is the partial writable configuration for an existing
// directory. The provider name is fixed by the URL path.
type LDAPProviderPatch struct {
	DisplayName        *string                         `json:"display_name,omitempty"`
	Enabled            *bool                           `json:"enabled,omitempty"`
	AutoRegister       *bool                           `json:"auto_register,omitempty"`
	Server             *string                         `json:"server,omitempty"`
	Port               *int                            `json:"port,omitempty"`
	TLSMode            *string                         `json:"tls_mode,omitempty"`
	BindDN             *string                         `json:"bind_dn,omitempty"`
	BindPassword       *string                         `json:"bind_password,omitempty" secret:"true"`
	BaseDN             *string                         `json:"base_dn,omitempty"`
	UserFilter         *string                         `json:"user_filter,omitempty"`
	UsernameAttribute  *string                         `json:"username_attribute,omitempty"`
	EmailAttribute     *string                         `json:"email_attribute,omitempty"`
	NameAttribute      *string                         `json:"name_attribute,omitempty"`
	GroupsAttribute    *string                         `json:"groups_attribute,omitempty"`
	UniqueIDAttribute  *string                         `json:"unique_id_attribute,omitempty"`
	AdminGroups        *[]string                       `json:"admin_groups,omitempty"`
	RoleMapping        *map[string][]string            `json:"role_mapping,omitempty"`
	UsernameResolution *service.OIDCUsernameResolution `json:"username_resolution,omitempty"`
	AttributeMapping   *map[string]string              `json:"attribute_mapping,omitempty"`
}

// Apply overlays only the fields explicitly present in the patch.
func (patch LDAPProviderPatch) Apply(provider LDAPProviderRequest) LDAPProviderRequest {
	if patch.DisplayName != nil {
		provider.DisplayName = *patch.DisplayName
	}
	if patch.Enabled != nil {
		provider.Enabled = *patch.Enabled
	}
	if patch.AutoRegister != nil {
		provider.AutoRegister = *patch.AutoRegister
	}
	if patch.Server != nil {
		provider.Server = *patch.Server
	}
	if patch.Port != nil {
		provider.Port = *patch.Port
	}
	if patch.TLSMode != nil {
		provider.TLSMode = *patch.TLSMode
	}
	if patch.BindDN != nil {
		provider.BindDN = *patch.BindDN
	}
	if patch.BindPassword != nil {
		provider.BindPassword = *patch.BindPassword
	}
	if patch.BaseDN != nil {
		provider.BaseDN = *patch.BaseDN
	}
	if patch.UserFilter != nil {
		provider.UserFilter = *patch.UserFilter
	}
	if patch.UsernameAttribute != nil {
		provider.UsernameAttribute = *patch.UsernameAttribute
	}
	if patch.EmailAttribute != nil {
		provider.EmailAttribute = *patch.EmailAttribute
	}
	if patch.NameAttribute != nil {
		provider.NameAttribute = *patch.NameAttribute
	}
	if patch.GroupsAttribute != nil {
		provider.GroupsAttribute = *patch.GroupsAttribute
	}
	if patch.UniqueIDAttribute != nil {
		provider.UniqueIDAttribute = *patch.UniqueIDAttribute
	}
	if patch.AdminGroups != nil {
		provider.AdminGroups = *patch.AdminGroups
	}
	if patch.RoleMapping != nil {
		provider.RoleMapping = *patch.RoleMapping
	}
	if patch.UsernameResolution != nil {
		provider.UsernameResolution = *patch.UsernameResolution
	}
	if patch.AttributeMapping != nil {
		provider.AttributeMapping = *patch.AttributeMapping
	}
	return provider
}

// LDAPProvidersResponse is the provider-list payload.
type LDAPProvidersResponse struct {
	Providers []LDAPProviderResponse `json:"providers"`
}

// LDAPProviderTestResponse contains safe connection-test details.
type LDAPProviderTestResponse struct {
	Provider     string   `json:"provider"`
	TLSMode      string   `json:"tls_mode"`
	BindResult   string   `json:"bind_result"`
	SampleGroups []string `json:"sample_groups"`
}

// LDAPProviderResponseFromRequest copies provider fields except its password.
func LDAPProviderResponseFromRequest(provider LDAPProviderRequest) LDAPProviderResponse {
	return LDAPProviderResponse{
		Name:               provider.Name,
		DisplayName:        provider.DisplayName,
		Enabled:            provider.Enabled,
		AutoRegister:       provider.AutoRegister,
		Server:             provider.Server,
		Port:               provider.Port,
		TLSMode:            provider.TLSMode,
		BindDN:             provider.BindDN,
		BaseDN:             provider.BaseDN,
		UserFilter:         provider.UserFilter,
		UsernameAttribute:  provider.UsernameAttribute,
		EmailAttribute:     provider.EmailAttribute,
		NameAttribute:      provider.NameAttribute,
		GroupsAttribute:    provider.GroupsAttribute,
		UniqueIDAttribute:  provider.UniqueIDAttribute,
		AdminGroups:        provider.AdminGroups,
		RoleMapping:        provider.RoleMapping,
		UsernameResolution: provider.UsernameResolution,
		AttributeMapping:   provider.AttributeMapping,
	}
}

// SAMLProviderRequest contains writable SAML provider configuration. It
// excludes server-managed rotation state and accepts certificate file paths
// only as inputs; those paths never appear in SAMLProviderResponse.
type SAMLProviderRequest struct {
	Name                 string                     `json:"name"`
	DisplayName          string                     `json:"display_name"`
	Enabled              bool                       `json:"enabled"`
	IDPMetadataURL       string                     `json:"idp_metadata_url"`
	IDPMetadataXML       string                     `json:"idp_metadata_xml,omitempty"`
	SPEntityID           string                     `json:"sp_entity_id"`
	ACSURL               string                     `json:"acs_url"`
	WantAssertionsSigned bool                       `json:"want_assertions_signed"`
	SignRequests         bool                       `json:"sign_requests"`
	ClockSkew            string                     `json:"clock_skew"`
	AutoRegister         bool                       `json:"auto_register"`
	AttributeMapping     service.SAMLAttributeMap   `json:"attribute_mapping"`
	UsernameResolution   service.SAMLUsernameConfig `json:"username_resolution"`
	AdminGroups          []string                   `json:"admin_groups"`
	RoleMapping          map[string][]string        `json:"role_mapping"`
	NameIDFormat         string                     `json:"nameid_format"`
	AutoGenerateCert     bool                       `json:"auto_generate_cert"`
	SPCertPath           string                     `json:"sp_cert_path,omitempty"`
	SPKeyPath            string                     `json:"sp_key_path,omitempty"`
	CertExpiryDays       int                        `json:"cert_expiry_days"`
	SLOEnabled           bool                       `json:"slo_enabled"`
	IDPSLOURL            string                     `json:"idp_slo_url"`
	AllowIDPInitiated    bool                       `json:"allow_idp_initiated"`
}

// SAMLProviderTestResponse reports the safe results of metadata validation.
type SAMLProviderTestResponse struct {
	Provider     string `json:"provider"`
	Metadata     string `json:"metadata"`
	AuthnRequest string `json:"authn_request"`
}

// SAMLProviderConfigFromRequest copies client-writable SAML fields into the
// service configuration without accepting server-managed rotation state.
func SAMLProviderConfigFromRequest(provider SAMLProviderRequest) service.SAMLProviderConfig {
	return service.SAMLProviderConfig{
		Name:                 provider.Name,
		DisplayName:          provider.DisplayName,
		Enabled:              provider.Enabled,
		IDPMetadataURL:       provider.IDPMetadataURL,
		IDPMetadataXML:       provider.IDPMetadataXML,
		SPEntityID:           provider.SPEntityID,
		ACSURL:               provider.ACSURL,
		WantAssertionsSigned: provider.WantAssertionsSigned,
		SignRequests:         provider.SignRequests,
		ClockSkew:            provider.ClockSkew,
		AutoRegister:         provider.AutoRegister,
		AttributeMapping:     provider.AttributeMapping,
		UsernameResolution:   provider.UsernameResolution,
		AdminGroups:          provider.AdminGroups,
		RoleMapping:          provider.RoleMapping,
		NameIDFormat:         provider.NameIDFormat,
		AutoGenerateCert:     provider.AutoGenerateCert,
		SPCertPath:           provider.SPCertPath,
		SPKeyPath:            provider.SPKeyPath,
		CertExpiryDays:       provider.CertExpiryDays,
		SLOEnabled:           provider.SLOEnabled,
		IDPSLOURL:            provider.IDPSLOURL,
		AllowIDPInitiated:    provider.AllowIDPInitiated,
	}
}
