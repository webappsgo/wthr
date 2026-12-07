package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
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
	provider := map[string]interface{}{"Enabled": true, "Port": 389, "TLSMode": "starttls", "UserFilter": "(uid={username})", "UsernameAttribute": "uid", "EmailAttribute": "mail", "NameAttribute": "cn", "GroupsAttribute": "memberOf", "UniqueIDAttribute": "entryUUID"}
	name := chi.URLParam(r, "provider")
	if name != "" {
		found := false
		if kind == "oidc" {
			if value, ok := findOIDCProvider(name); ok {
				value.ClientSecret = ""
				provider = map[string]interface{}{"Name": value.Name, "DisplayName": value.DisplayName, "Enabled": value.Enabled, "ClientID": value.ClientID, "IssuerURL": value.IssuerURL, "RedirectURL": value.RedirectURL, "Scopes": strings.Join(value.Scopes, " "), "AutoRegister": value.AutoRegister, "AdminGroups": strings.Join(value.AdminGroups, "\n"), "GroupsClaim": value.GroupsClaim, "UsernameClaim": value.UsernameClaim, "EmailClaim": value.EmailClaim, "NameClaim": value.NameClaim}
				found = true
			}
		} else if value, ok := findLDAPProvider(name); ok {
			value.BindPassword = ""
			provider = map[string]interface{}{"Name": value.Name, "DisplayName": value.DisplayName, "Enabled": value.Enabled, "Server": value.Server, "Port": value.Port, "TLSMode": value.TLSMode, "BindDN": value.BindDN, "BaseDN": value.BaseDN, "UserFilter": value.UserFilter, "UsernameAttribute": value.UsernameAttribute, "EmailAttribute": value.EmailAttribute, "NameAttribute": value.NameAttribute, "GroupsAttribute": value.GroupsAttribute, "UniqueIDAttribute": value.UniqueIDAttribute, "AdminGroups": strings.Join(value.AdminGroups, "\n")}
			found = true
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
	if kind == "oidc" {
		payload = oidcProviderInput{Name: strings.TrimSpace(r.FormValue("name")), DisplayName: strings.TrimSpace(r.FormValue("display_name")), Enabled: authFormChecked(r, "enabled"), ClientID: strings.TrimSpace(r.FormValue("client_id")), ClientSecret: r.FormValue("client_secret"), IssuerURL: strings.TrimSpace(r.FormValue("issuer_url")), RedirectURL: strings.TrimSpace(r.FormValue("redirect_url")), Scopes: strings.Fields(r.FormValue("scopes")), AutoRegister: authFormChecked(r, "auto_register"), AdminGroups: splitAuthList(r.FormValue("admin_groups")), GroupsClaim: strings.TrimSpace(r.FormValue("groups_claim")), UsernameClaim: strings.TrimSpace(r.FormValue("username_claim")), EmailClaim: strings.TrimSpace(r.FormValue("email_claim")), NameClaim: strings.TrimSpace(r.FormValue("name_claim"))}
	} else {
		port, err := parseAuthFormInt(r.FormValue("port"), 389)
		if err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/ldap"), http.StatusSeeOther)
			return
		}
		payload = LDAPProviderConfig{Name: strings.TrimSpace(r.FormValue("name")), DisplayName: strings.TrimSpace(r.FormValue("display_name")), Enabled: authFormChecked(r, "enabled"), AutoRegister: authFormChecked(r, "auto_register"), Server: strings.TrimSpace(r.FormValue("server")), Port: port, TLSMode: r.FormValue("tls_mode"), BindDN: strings.TrimSpace(r.FormValue("bind_dn")), BindPassword: r.FormValue("bind_password"), BaseDN: strings.TrimSpace(r.FormValue("base_dn")), UserFilter: strings.TrimSpace(r.FormValue("user_filter")), UsernameAttribute: strings.TrimSpace(r.FormValue("username_attribute")), EmailAttribute: strings.TrimSpace(r.FormValue("email_attribute")), NameAttribute: strings.TrimSpace(r.FormValue("name_attribute")), GroupsAttribute: strings.TrimSpace(r.FormValue("groups_attribute")), UniqueIDAttribute: strings.TrimSpace(r.FormValue("unique_id_attribute")), AdminGroups: splitAuthList(r.FormValue("admin_groups"))}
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
		if kind == "oidc" {
			h.CreateOIDCProviderAPI(apiResponse, apiRequest)
		} else {
			h.CreateLDAPProviderAPI(apiResponse, apiRequest)
		}
	} else if kind == "oidc" {
		h.UpdateOIDCProviderAPI(apiResponse, apiRequest)
	} else {
		h.UpdateLDAPProviderAPI(apiResponse, apiRequest)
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
		if kind == "oidc" {
			h.UpdateOIDCProviderAPI(response, apiRequest)
		} else {
			h.UpdateLDAPProviderAPI(response, apiRequest)
		}
	case "test":
		if kind == "oidc" {
			h.TestOIDCProviderAPI(response, apiRequest)
		} else {
			h.TestLDAPProviderAPI(response, apiRequest)
		}
	case "remove":
		if r.FormValue("confirm") != provider {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			http.Redirect(w, r, adminPagePath(r, "/security/auth/"+kind+"/"+provider), http.StatusSeeOther)
			return
		}
		if kind == "oidc" {
			h.DeleteOIDCProviderAPI(response, apiRequest)
		} else {
			h.DeleteLDAPProviderAPI(response, apiRequest)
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
	if kind == "oidc" || kind == "ldap" {
		return kind
	}
	return ""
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
