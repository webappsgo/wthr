package route

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/service"
)

func TestIdentityProviderResponsesOmitCredentialsAndPaths(t *testing.T) {
	tests := []struct {
		name      string
		value     interface{}
		forbidden []string
	}{
		{
			name: "OIDC",
			value: OIDCProviderResponseFromRequest(OIDCProviderRequest{
				Name: "example", ClientID: "client", ClientSecret: "oidc-secret",
			}),
			forbidden: []string{"oidc-secret", "client_secret"},
		},
		{
			name: "LDAP",
			value: LDAPProviderResponseFromRequest(LDAPProviderRequest{
				Name: "directory", BindPassword: "ldap-secret",
			}),
			forbidden: []string{"ldap-secret", "bind_password"},
		},
		{
			name: "SAML",
			value: SAMLProviderResponseFromConfig(service.SAMLProviderConfig{
				Name: "sso", IDPMetadataXML: "metadata-secret",
				SPCertPath: "/private/cert.pem", SPKeyPath: "/private/key.pem",
			}),
			forbidden: []string{"metadata-secret", "/private/cert.pem", "/private/key.pem", "sp_cert_path", "sp_key_path", "sp_private_key_pem"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			encoded, err := json.Marshal(test.value)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range test.forbidden {
				if strings.Contains(string(encoded), secret) {
					t.Errorf("response contains forbidden credential or path %q: %s", secret, encoded)
				}
			}
		})
	}
}

func TestSAMLProvidersResponseUsesProvidersEnvelope(t *testing.T) {
	encoded, err := json.Marshal(SAMLProvidersResponse{Providers: []SAMLProviderResponse{{Name: "sso"}}})
	if err != nil {
		t.Fatal(err)
	}
	var decoded SAMLProvidersResponse
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Providers) != 1 || decoded.Providers[0].Name != "sso" {
		t.Fatalf("response = %s, want providers envelope with one SSO provider", encoded)
	}
}

func TestOIDCProviderPatchPreservesOmittedFields(t *testing.T) {
	secret := "existing-secret"
	provider := OIDCProviderRequest{Name: "example", ClientID: "old-client", ClientSecret: secret, Enabled: true}
	updated := (OIDCProviderPatch{ClientID: stringPointer("new-client"), Enabled: boolPointer(false)}).Apply(provider)
	if updated.Name != provider.Name || updated.ClientID != "new-client" || updated.ClientSecret != secret || updated.Enabled {
		t.Fatalf("patched OIDC provider = %#v", updated)
	}
}

func TestOIDCProviderPatchUpdatesProtocolAndClaimSettings(t *testing.T) {
	provider := OIDCProviderRequest{
		Name:                 "example",
		PKCE:                 true,
		UseState:             true,
		UseNonce:             true,
		DiscoveryCacheTTL:    "1h",
		ClockSkew:            "2m",
		TokenRefreshInterval: "15m",
		RPInitiatedLogout:    boolPointer(true),
		ClaimsMapping:        service.OIDCClaimsMapping{Username: "preferred_username", Email: "email"},
	}
	claims := service.OIDCClaimsMapping{Username: "sub", Groups: "roles"}
	resolution := service.OIDCUsernameResolution{Mode: "reject_if_conflict"}
	updated := (OIDCProviderPatch{
		ClaimsMapping:        &claims,
		UsernameResolution:   &resolution,
		PKCE:                 boolPointer(false),
		UseState:             boolPointer(false),
		UseNonce:             boolPointer(false),
		DiscoveryCacheTTL:    stringPointer("30m"),
		ClockSkew:            stringPointer("1m"),
		TokenRefreshInterval: stringPointer("0"),
		RPInitiatedLogout:    boolPointer(false),
		BackchannelLogout:    boolPointer(true),
	}).Apply(provider)
	if updated.ClaimsMapping != claims || updated.UsernameResolution != resolution || updated.PKCE || updated.UseState || updated.UseNonce {
		t.Fatalf("OIDC claim/protocol patch was not applied: %#v", updated)
	}
	if updated.DiscoveryCacheTTL != "30m" || updated.ClockSkew != "1m" || updated.TokenRefreshInterval != "0" || updated.RPInitiatedLogout == nil || *updated.RPInitiatedLogout || !updated.BackchannelLogout {
		t.Fatalf("OIDC lifecycle patch was not applied: %#v", updated)
	}
	response := OIDCProviderResponseFromRequest(updated)
	if response.ClaimsMapping != updated.ClaimsMapping || response.UsernameResolution != updated.UsernameResolution || response.BackchannelLogout != updated.BackchannelLogout {
		t.Fatalf("OIDC response omitted configured public metadata: %#v", response)
	}
}

func TestLDAPProviderPatchPreservesOmittedFields(t *testing.T) {
	password := "existing-password"
	provider := LDAPProviderRequest{Name: "directory", BindPassword: password, Server: "localhost", Enabled: true}
	updated := (LDAPProviderPatch{Enabled: boolPointer(false)}).Apply(provider)
	if updated.Name != provider.Name || updated.BindPassword != password || updated.Server != provider.Server || updated.Enabled {
		t.Fatalf("patched LDAP provider = %#v", updated)
	}
}

func stringPointer(value string) *string { return &value }

func boolPointer(value bool) *bool { return &value }
