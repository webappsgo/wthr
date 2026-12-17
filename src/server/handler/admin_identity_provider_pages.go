package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

func (h *AdminAuthSettingsHandler) ShowIdentityProviderList(w http.ResponseWriter, r *http.Request) {
	kind := identityProviderKind(r)
	if kind == "" {
		http.NotFound(w, r)
		return
	}
	var providers []map[string]interface{}
	switch kind {
	case "oidc":
		for _, provider := range readOIDCProviderInputs() {
			providers = append(providers, map[string]interface{}{"Name": provider.Name, "DisplayName": provider.DisplayName, "Enabled": provider.Enabled})
		}
	case "ldap":
		for _, provider := range readLDAPProviderInputs() {
			providers = append(providers, map[string]interface{}{"Name": provider.Name, "DisplayName": provider.DisplayName, "Enabled": provider.Enabled})
		}
	case "saml":
		for _, provider := range readAuthSettings(h.ConfigPath).SAMLProviders {
			response := route.SAMLProviderResponseFromConfig(provider)
			providers = append(providers, map[string]interface{}{"Name": response.Name, "DisplayName": response.DisplayName, "Enabled": response.Enabled})
		}
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_identity_providers.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": strings.ToUpper(kind) + " Providers", "kind": kind, "providers": providers, "flash": TakeFlash(w, r),
	}))
}

func (h *AdminAuthSettingsHandler) ShowIdentityProviderForm(w http.ResponseWriter, r *http.Request) {
	kind := identityProviderKind(r)
	if kind == "" {
		http.NotFound(w, r)
		return
	}
	providerValues := map[string]interface{}{"Enabled": true, "Port": 389, "TLSMode": "starttls", "UserFilter": "(uid={username})", "UsernameAttribute": "uid", "EmailAttribute": "mail", "NameAttribute": "cn", "GroupsAttribute": "memberOf", "UniqueIDAttribute": "entryUUID"}
	var provider interface{} = providerValues
	switch kind {
	case "oidc":
		allowCustom := true
		provider = map[string]interface{}{"Enabled": true, "ScopesText": "openid profile email", "AdminGroupsCSV": "", "ClaimsMapping": service.OIDCClaimsMapping{Username: "preferred_username", Email: "email", Name: "name", Groups: "groups"}, "RoleMapping": map[string][]string{"admin": {}, "moderator": {}, "user": {}}, "RoleAdminCSV": "", "RoleModeratorCSV": "", "RoleUserCSV": "", "UsernameResolution": service.OIDCUsernameResolution{Mode: "prompt_on_first_login", AllowCustomOnFirstLogin: &allowCustom}, "AllowCustomOnFirstLogin": true, "DiscoveryCacheTTL": "1h", "ClockSkew": "2m", "TokenRefreshInterval": "15m", "RPInitiatedLogoutEnabled": true, "RevokeSessionsOnDeleteEnabled": true}
	case "ldap":
		allowCustom := true
		providerValues["AdminGroupsCSV"] = ""
		providerValues["RoleAdminCSV"], providerValues["RoleModeratorCSV"], providerValues["RoleUserCSV"] = "", "", ""
		providerValues["UsernameResolution"] = service.OIDCUsernameResolution{Mode: "prompt_on_first_login", AllowCustomOnFirstLogin: &allowCustom}
		providerValues["AllowCustomOnFirstLogin"] = true
	default:
		allowCustom := true
		provider = samlIdentityProviderForm{SAMLProviderResponse: route.SAMLProviderResponse{
			Enabled: true, WantAssertionsSigned: true, SignRequests: true, ClockSkew: "2m",
			UsernameResolution: service.SAMLUsernameConfig{Mode: "prompt_on_first_login", AllowCustomOnFirstLogin: &allowCustom},
			AttributeMapping:   service.SAMLAttributeMap{Username: "urn:oid:0.9.2342.19200300.100.1.1", Email: "urn:oid:0.9.2342.19200300.100.1.3", Name: "urn:oid:2.16.840.1.113730.3.1.241", Groups: "groups"},
			NameIDFormat:       "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent", AutoGenerateCert: true,
			CertExpiryDays: 3650, SLOEnabled: true,
			RoleMapping: map[string][]string{"admin": {}, "moderator": {}, "user": {}},
		}, AllowCustomOnFirstLogin: true}
	}
	name := chi.URLParam(r, "provider")
	if name != "" {
		found := false
		if kind == "oidc" {
			if value, ok := findOIDCProvider(name); ok {
				value.ClientSecret = ""
				allowCustom := oidcAllowsCustomUsername(&service.OIDCProviderConfig{UsernameResolution: value.UsernameResolution})
				provider = map[string]interface{}{"Name": value.Name, "DisplayName": value.DisplayName, "Enabled": value.Enabled, "ClientID": value.ClientID, "IssuerURL": value.IssuerURL, "RedirectURL": value.RedirectURL, "ScopesText": strings.Join(value.Scopes, " "), "AutoRegister": value.AutoRegister, "AdminGroupsCSV": strings.Join(value.AdminGroups, "\n"), "ClaimsMapping": value.ClaimsMapping, "RoleMapping": value.RoleMapping, "RoleAdminCSV": strings.Join(value.RoleMapping["admin"], "\n"), "RoleModeratorCSV": strings.Join(value.RoleMapping["moderator"], "\n"), "RoleUserCSV": strings.Join(value.RoleMapping["user"], "\n"), "UsernameResolution": value.UsernameResolution, "AllowCustomOnFirstLogin": allowCustom, "DiscoveryCacheTTL": value.DiscoveryCacheTTL, "ClockSkew": value.ClockSkew, "TokenRefreshInterval": value.TokenRefreshInterval, "RPInitiatedLogoutEnabled": value.RPInitiatedLogout != nil && *value.RPInitiatedLogout, "BackchannelLogoutEnabled": value.BackchannelLogout, "RevokeSessionsOnDeleteEnabled": value.RevokeSessionsOnDelete == nil || *value.RevokeSessionsOnDelete}
				found = true
			}
		} else if kind == "ldap" {
			if value, ok := findLDAPProvider(name); ok {
				value.BindPassword = ""
				allowCustom := oidcAllowsLDAPCustomUsername(service.LDAPConfig{UsernameResolution: value.UsernameResolution})
				provider = map[string]interface{}{"Name": value.Name, "DisplayName": value.DisplayName, "Enabled": value.Enabled, "Server": value.Server, "Port": value.Port, "TLSMode": value.TLSMode, "BindDN": value.BindDN, "BaseDN": value.BaseDN, "UserFilter": value.UserFilter, "UsernameAttribute": value.UsernameAttribute, "EmailAttribute": value.EmailAttribute, "NameAttribute": value.NameAttribute, "GroupsAttribute": value.GroupsAttribute, "UniqueIDAttribute": value.UniqueIDAttribute, "AdminGroupsCSV": strings.Join(value.AdminGroups, "\n"), "RoleMapping": value.RoleMapping, "RoleAdminCSV": strings.Join(value.RoleMapping["admin"], "\n"), "RoleModeratorCSV": strings.Join(value.RoleMapping["moderator"], "\n"), "RoleUserCSV": strings.Join(value.RoleMapping["user"], "\n"), "UsernameResolution": value.UsernameResolution, "AllowCustomOnFirstLogin": allowCustom}
				found = true
			}
		} else if kind == "saml" {
			for _, value := range readAuthSettings(h.ConfigPath).SAMLProviders {
				if value.Name != name {
					continue
				}
				form := makeSAMLIdentityProviderForm(value, r)
				provider = form
				found = true
				break
			}
		}
		if !found {
			http.NotFound(w, r)
			return
		}
	}
	providerURL := adminPagePath(r, "/security/auth/"+kind)
	if name != "" {
		providerURL += "/" + name
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_identity_provider_form.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": strings.ToUpper(kind) + " Provider", "kind": kind, "provider": provider, "provider_url": providerURL, "flash": TakeFlash(w, r),
	}))
}

func (h *AdminAuthSettingsHandler) SaveIdentityProviderForm(w http.ResponseWriter, r *http.Request) {
	kind := identityProviderKind(r)
	if kind == "" {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind), http.StatusSeeOther)
		return
	}
	var payload any
	switch kind {
	case "oidc":
		allowCustom := authFormChecked(r, "username_resolution.allow_custom_on_first_login")
		rpLogout := authFormChecked(r, "rp_initiated_logout")
		revoke := authFormChecked(r, "revoke_sessions_on_delete")
		payload = oidcProviderInput{Name: strings.TrimSpace(r.FormValue("name")), DisplayName: strings.TrimSpace(r.FormValue("display_name")), Enabled: authFormChecked(r, "enabled"), ClientID: strings.TrimSpace(r.FormValue("client_id")), ClientSecret: r.FormValue("client_secret"), IssuerURL: strings.TrimSpace(r.FormValue("issuer_url")), RedirectURL: strings.TrimSpace(r.FormValue("redirect_url")), Scopes: strings.Fields(r.FormValue("scopes")), AutoRegister: authFormChecked(r, "auto_register"), ClaimsMapping: service.OIDCClaimsMapping{Username: strings.TrimSpace(r.FormValue("claims_mapping.username")), Email: strings.TrimSpace(r.FormValue("claims_mapping.email")), Name: strings.TrimSpace(r.FormValue("claims_mapping.name")), Groups: strings.TrimSpace(r.FormValue("claims_mapping.groups"))}, RoleMapping: map[string][]string{"admin": splitAuthList(r.FormValue("role_mapping.admin")), "moderator": splitAuthList(r.FormValue("role_mapping.moderator")), "user": splitAuthList(r.FormValue("role_mapping.user"))}, UsernameResolution: service.OIDCUsernameResolution{Mode: strings.TrimSpace(r.FormValue("username_resolution.mode")), AllowCustomOnFirstLogin: &allowCustom}, PKCE: true, UseState: true, UseNonce: true, DiscoveryCacheTTL: strings.TrimSpace(r.FormValue("discovery_cache_ttl")), ClockSkew: strings.TrimSpace(r.FormValue("clock_skew")), TokenRefreshInterval: strings.TrimSpace(r.FormValue("token_refresh_interval")), RPInitiatedLogout: &rpLogout, BackchannelLogout: authFormChecked(r, "backchannel_logout"), RevokeSessionsOnDelete: &revoke}
	case "ldap":
		port, err := parseAuthFormInt(r.FormValue("port"), 389)
		if err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/ldap"), http.StatusSeeOther)
			return
		}
		allowCustom := authFormChecked(r, "username_resolution.allow_custom_on_first_login")
		payload = LDAPProviderConfig{Name: strings.TrimSpace(r.FormValue("name")), DisplayName: strings.TrimSpace(r.FormValue("display_name")), Enabled: authFormChecked(r, "enabled"), AutoRegister: authFormChecked(r, "auto_register"), Server: strings.TrimSpace(r.FormValue("server")), Port: port, TLSMode: r.FormValue("tls_mode"), BindDN: strings.TrimSpace(r.FormValue("bind_dn")), BindPassword: r.FormValue("bind_password"), BaseDN: strings.TrimSpace(r.FormValue("base_dn")), UserFilter: strings.TrimSpace(r.FormValue("user_filter")), UsernameAttribute: strings.TrimSpace(r.FormValue("username_attribute")), EmailAttribute: strings.TrimSpace(r.FormValue("email_attribute")), NameAttribute: strings.TrimSpace(r.FormValue("name_attribute")), GroupsAttribute: strings.TrimSpace(r.FormValue("groups_attribute")), UniqueIDAttribute: strings.TrimSpace(r.FormValue("unique_id_attribute")), AdminGroups: splitAuthList(r.FormValue("admin_groups")), RoleMapping: map[string][]string{"admin": splitAuthList(r.FormValue("role_mapping.admin")), "moderator": splitAuthList(r.FormValue("role_mapping.moderator")), "user": splitAuthList(r.FormValue("role_mapping.user"))}, UsernameResolution: service.OIDCUsernameResolution{Mode: strings.TrimSpace(r.FormValue("username_resolution.mode")), AllowCustomOnFirstLogin: &allowCustom}}
	default:
		allowCustom := authFormChecked(r, "username_resolution.allow_custom_on_first_login")
		usernameMode := strings.TrimSpace(r.FormValue("username_resolution.mode"))
		if usernameMode == "" {
			usernameMode = "prompt_on_first_login"
		}
		if usernameMode != "prompt_on_first_login" && usernameMode != "reject_if_conflict" {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/saml/new"), http.StatusSeeOther)
			return
		}
		certExpiryDays, err := parseAuthFormInt(r.FormValue("cert_expiry_days"), 3650)
		if err != nil || certExpiryDays < 1 || certExpiryDays > 36500 {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/saml/new"), http.StatusSeeOther)
			return
		}
		payload = route.SAMLProviderRequest{
			Name: strings.TrimSpace(r.FormValue("name")), DisplayName: strings.TrimSpace(r.FormValue("display_name")),
			Enabled: authFormChecked(r, "enabled"), IDPMetadataURL: strings.TrimSpace(r.FormValue("idp_metadata_url")),
			IDPMetadataXML: strings.TrimSpace(r.FormValue("idp_metadata_xml")), SPEntityID: strings.TrimSpace(r.FormValue("sp_entity_id")),
			ACSURL: strings.TrimSpace(r.FormValue("acs_url")), WantAssertionsSigned: true,
			SignRequests: authFormChecked(r, "sign_requests"), ClockSkew: strings.TrimSpace(r.FormValue("clock_skew")),
			AutoRegister:       authFormChecked(r, "auto_register"),
			AttributeMapping:   service.SAMLAttributeMap{Username: strings.TrimSpace(r.FormValue("attribute_mapping.username")), Email: strings.TrimSpace(r.FormValue("attribute_mapping.email")), Name: strings.TrimSpace(r.FormValue("attribute_mapping.name")), Groups: strings.TrimSpace(r.FormValue("attribute_mapping.groups")), ExternalID: strings.TrimSpace(r.FormValue("attribute_mapping.external_id"))},
			UsernameResolution: service.SAMLUsernameConfig{Mode: usernameMode, AllowCustomOnFirstLogin: &allowCustom},
			AdminGroups:        splitAuthList(r.FormValue("admin_groups")), RoleMapping: map[string][]string{"admin": splitAuthList(r.FormValue("role_mapping.admin")), "moderator": splitAuthList(r.FormValue("role_mapping.moderator")), "user": splitAuthList(r.FormValue("role_mapping.user"))},
			NameIDFormat: strings.TrimSpace(r.FormValue("nameid_format")),
			SPCertPath:   strings.TrimSpace(r.FormValue("sp_cert_path")), SPKeyPath: strings.TrimSpace(r.FormValue("sp_key_path")),
			AutoGenerateCert: strings.TrimSpace(r.FormValue("sp_cert_path")) == "" && strings.TrimSpace(r.FormValue("sp_key_path")) == "", CertExpiryDays: certExpiryDays,
			SLOEnabled: authFormChecked(r, "slo_enabled"), IDPSLOURL: strings.TrimSpace(r.FormValue("idp_slo_url")),
			AllowIDPInitiated: authFormChecked(r, "allow_idp_initiated"),
		}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind), http.StatusSeeOther)
		return
	}
	provider := chi.URLParam(r, "provider")
	apiRequest := providerAPIRequest(r, encoded, provider)
	apiResponse := httptest.NewRecorder()
	if provider == "" {
		switch kind {
		case "oidc":
			h.CreateOIDCProviderAPI(apiResponse, apiRequest)
		case "ldap":
			h.CreateLDAPProviderAPI(apiResponse, apiRequest)
		default:
			h.CreateSAMLProviderAPI(apiResponse, apiRequest)
		}
	} else if kind == "oidc" {
		h.UpdateOIDCProviderAPI(apiResponse, apiRequest)
	} else if kind == "ldap" {
		h.UpdateLDAPProviderAPI(apiResponse, apiRequest)
	} else {
		h.UpdateSAMLProviderAPI(apiResponse, apiRequest)
	}
	if apiResponse.Code < 200 || apiResponse.Code >= 300 {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		if provider != "" {
			http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind+"/"+provider), http.StatusSeeOther)
		} else {
			http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind+"/new"), http.StatusSeeOther)
		}
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind), http.StatusSeeOther)
}

func (h *AdminAuthSettingsHandler) IdentityProviderActionForm(w http.ResponseWriter, r *http.Request) {
	kind, provider, action := identityProviderKind(r), chi.URLParam(r, "provider"), chi.URLParam(r, "action")
	if kind == "" || provider == "" {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind+"/"+provider), http.StatusSeeOther)
		return
	}
	apiRequest := providerAPIRequest(r, nil, provider)
	response := httptest.NewRecorder()
	switch action {
	case "enabled":
		var body []byte
		body, _ = json.Marshal(map[string]bool{"enabled": r.FormValue("enabled") == "1"})
		apiRequest = providerAPIRequest(r, body, provider)
		switch kind {
		case "oidc":
			h.UpdateOIDCProviderAPI(response, apiRequest)
		case "ldap":
			h.UpdateLDAPProviderAPI(response, apiRequest)
		default:
			provider, found := h.findSAMLIdentityProvider(provider)
			if !found {
				response.WriteHeader(http.StatusNotFound)
			} else {
				provider.Enabled = r.FormValue("enabled") == "1"
				settings := readAuthSettings(h.ConfigPath)
				for i := range settings.SAMLProviders {
					if settings.SAMLProviders[i].Name == provider.Name {
						settings.SAMLProviders[i] = provider
					}
				}
				if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, settings.SAMLProviders); err != nil {
					response.WriteHeader(http.StatusInternalServerError)
				} else {
					response.WriteHeader(http.StatusOK)
				}
			}
		}
	case "test":
		switch kind {
		case "oidc":
			h.TestOIDCProviderAPI(response, apiRequest)
		case "ldap":
			h.TestLDAPProviderAPI(response, apiRequest)
		default:
			h.TestSAMLProvider(response, apiRequest)
		}
	case "remove":
		if r.FormValue("confirm") != provider {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind+"/"+provider), http.StatusSeeOther)
			return
		}
		switch kind {
		case "oidc":
			h.DeleteOIDCProviderAPI(response, apiRequest)
		case "ldap":
			h.DeleteLDAPProviderAPI(response, apiRequest)
		default:
			h.DeleteSAMLProvider(response, apiRequest)
		}
	default:
		http.NotFound(w, r)
		return
	}
	if response.Code < 200 || response.Code >= 300 {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind), http.StatusSeeOther)
}

func identityProviderKind(r *http.Request) string {
	kind := chi.URLParam(r, "kind")
	if !validIdentityProviderKind(kind) {
		const routeMarker = "/security/auth/"
		if index := strings.LastIndex(r.URL.Path, routeMarker); index >= 0 {
			remainder := r.URL.Path[index+len(routeMarker):]
			kind = strings.SplitN(remainder, "/", 2)[0]
		}
	}
	if validIdentityProviderKind(kind) {
		return kind
	}
	return ""
}

func validIdentityProviderKind(kind string) bool {
	return kind == "oidc" || kind == "ldap" || kind == "saml"
}

type samlIdentityProviderForm struct {
	route.SAMLProviderResponse
	IDPMetadataXML           string
	AdminGroupsCSV           string
	RoleAdminCSV             string
	RoleModeratorCSV         string
	RoleUserCSV              string
	AllowCustomOnFirstLogin  bool
	CertificateFingerprint   string
	CertificateExpiry        string
	MetadataDownloadURL      string
	CertificateRegenerateURL string
}

func makeSAMLIdentityProviderForm(provider service.SAMLProviderConfig, r *http.Request) samlIdentityProviderForm {
	allowCustom := true
	if provider.UsernameResolution.AllowCustomOnFirstLogin != nil {
		allowCustom = *provider.UsernameResolution.AllowCustomOnFirstLogin
	}
	response := route.SAMLProviderResponseFromConfig(provider)
	form := samlIdentityProviderForm{
		SAMLProviderResponse:     response,
		IDPMetadataXML:           provider.IDPMetadataXML,
		AdminGroupsCSV:           strings.Join(provider.AdminGroups, "\n"),
		RoleAdminCSV:             strings.Join(provider.RoleMapping["admin"], "\n"),
		RoleModeratorCSV:         strings.Join(provider.RoleMapping["moderator"], "\n"),
		RoleUserCSV:              strings.Join(provider.RoleMapping["user"], "\n"),
		AllowCustomOnFirstLogin:  allowCustom,
		MetadataDownloadURL:      "/server/auth/saml/" + url.PathEscape(provider.Name) + "/metadata",
		CertificateRegenerateURL: adminPagePath(r, "/security/auth/saml/"+url.PathEscape(provider.Name)+"/certificate"),
	}
	if certificate, err := service.GetSAMLSPCertificateInfoForConfig(&provider); err == nil {
		form.CertificateFingerprint = certificate.Fingerprint
		form.CertificateExpiry = certificate.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return form
}

func (h *AdminAuthSettingsHandler) findSAMLIdentityProvider(name string) (service.SAMLProviderConfig, bool) {
	for _, provider := range readAuthSettings(h.ConfigPath).SAMLProviders {
		if provider.Name == name {
			return provider, true
		}
	}
	return service.SAMLProviderConfig{}, false
}

func providerAPIRequest(r *http.Request, body []byte, provider string) *http.Request {
	request := r.Clone(r.Context())
	request.Body = io.NopCloser(bytes.NewReader(body))
	if provider != "" {
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("provider", provider)
		request = request.WithContext(context.WithValue(request.Context(), chi.RouteCtxKey, ctx))
	}
	return request
}

func authFormChecked(r *http.Request, name string) bool {
	for _, value := range r.PostForm[name] {
		if value == "1" || value == "true" {
			return true
		}
	}
	return false
}
