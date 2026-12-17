package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
)

type LDAPProviderConfig = route.LDAPProviderRequest
type oidcProviderInput = route.OIDCProviderRequest

func (h *AdminAuthSettingsHandler) ListOIDCProvidersAPI(w http.ResponseWriter, r *http.Request) {
	providers := readOIDCProviderInputs()
	responses := make([]route.OIDCProviderResponse, 0, len(providers))
	for _, provider := range providers {
		responses = append(responses, route.OIDCProviderResponseFromRequest(provider))
	}
	RespondData(w, r, route.OIDCProvidersResponse{Providers: responses})
}

func (h *AdminAuthSettingsHandler) CreateOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	var provider oidcProviderInput
	if !decodeIdentityProvider(w, r, &provider) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid OIDC provider")
		return
	}
	provider.Name = strings.ToLower(strings.TrimSpace(provider.Name))
	provider.DisplayName = strings.TrimSpace(provider.DisplayName)
	if !validOIDCProviderName(provider.Name) || !validOIDCInput(provider, true) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid OIDC provider configuration")
		return
	}
	providers := readOIDCProviderInputs()
	if len(providers) >= 20 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "at most 20 OIDC providers are allowed")
		return
	}
	for _, existing := range providers {
		if existing.Name == provider.Name {
			RespondError(w, r, http.StatusConflict, "CONFLICT", "OIDC provider already exists")
			return
		}
	}
	providers = append(providers, provider)
	if err := storeOIDCProviders(r.Context(), providers); err != nil {
		InternalError(w, r, "OIDC provider could not be saved")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": route.OIDCProviderResponseFromRequest(provider)})
}

func (h *AdminAuthSettingsHandler) GetOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	provider, found := findOIDCProvider(chi.URLParam(r, "provider"))
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	RespondData(w, r, route.OIDCProviderResponseFromRequest(provider))
}

func (h *AdminAuthSettingsHandler) UpdateOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	name := chi.URLParam(r, "provider")
	providers := readOIDCProviderInputs()
	var provider oidcProviderInput
	found := false
	for _, existing := range providers {
		if existing.Name == name {
			provider, found = existing, true
			break
		}
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	var patch route.OIDCProviderPatch
	if !decodeIdentityProvider(w, r, &patch) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid OIDC provider")
		return
	}
	provider = patch.Apply(provider)
	provider.Name = name
	provider.DisplayName = strings.TrimSpace(provider.DisplayName)
	if !validOIDCProviderName(name) || !validOIDCInput(provider, false) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid OIDC provider configuration")
		return
	}
	for i := range providers {
		if providers[i].Name == name {
			if provider.ClientSecret == "" {
				provider.ClientSecret = providers[i].ClientSecret
			}
			providers[i] = provider
			found = true
			break
		}
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	if err := storeOIDCProviders(r.Context(), providers); err != nil {
		InternalError(w, r, "OIDC provider could not be saved")
		return
	}
	RespondData(w, r, route.OIDCProviderResponseFromRequest(provider))
}

func (h *AdminAuthSettingsHandler) DeleteOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	name := chi.URLParam(r, "provider")
	providers := readOIDCProviderInputs()
	var removed oidcProviderInput
	remaining := make([]oidcProviderInput, 0, len(providers))
	found := false
	for _, provider := range providers {
		if provider.Name == name {
			found = true
			removed = provider
			continue
		}
		remaining = append(remaining, provider)
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	if removed.RevokeSessionsOnDelete == nil || *removed.RevokeSessionsOnDelete {
		if err := revokeOIDCProviderState(r.Context(), name); err != nil {
			InternalError(w, r, "OIDC provider sessions could not be revoked")
			return
		}
	}
	if err := storeOIDCProviders(r.Context(), remaining); err != nil {
		InternalError(w, r, "OIDC provider could not be removed")
		return
	}
	RespondData(w, r, map[string]interface{}{})
}

func (h *AdminAuthSettingsHandler) TestOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	provider, found := findOIDCProvider(name)
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	if _, err := service.NewOIDCService().TestProvider(ctx, name); err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.OIDCProviderTestResponse{Provider: name, Reachable: false, Error: "provider discovery failed"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.OIDCProviderTestResponse{Provider: name, Reachable: true, ClientIDConfigured: provider.ClientID != ""}})
}

func (h *AdminAuthSettingsHandler) ListLDAPProvidersAPI(w http.ResponseWriter, r *http.Request) {
	providers := readLDAPProviderInputs()
	responses := make([]route.LDAPProviderResponse, 0, len(providers))
	for _, provider := range providers {
		responses = append(responses, route.LDAPProviderResponseFromRequest(provider))
	}
	RespondData(w, r, route.LDAPProvidersResponse{Providers: responses})
}

func (h *AdminAuthSettingsHandler) CreateLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	var provider LDAPProviderConfig
	if !decodeIdentityProvider(w, r, &provider) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid LDAP provider")
		return
	}
	provider.Name = strings.ToLower(strings.TrimSpace(provider.Name))
	if !validOIDCProviderName(provider.Name) || !validLDAPProviderInput(provider, true) {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid LDAP provider configuration")
		return
	}
	providers := readLDAPProviderInputs()
	if len(providers) >= 20 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "at most 20 LDAP providers are allowed")
		return
	}
	for _, existing := range providers {
		if existing.Name == provider.Name {
			RespondError(w, r, http.StatusConflict, "CONFLICT", "LDAP provider already exists")
			return
		}
	}
	providers = append(providers, provider)
	if err := storeLDAPProviders(r.Context(), providers); err != nil {
		InternalError(w, r, "LDAP provider could not be saved")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": route.LDAPProviderResponseFromRequest(provider)})
}

func (h *AdminAuthSettingsHandler) GetLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	provider, found := findLDAPProvider(chi.URLParam(r, "provider"))
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	RespondData(w, r, route.LDAPProviderResponseFromRequest(provider))
}

func (h *AdminAuthSettingsHandler) UpdateLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	name := chi.URLParam(r, "provider")
	providers := readLDAPProviderInputs()
	var provider LDAPProviderConfig
	found := false
	for _, existing := range providers {
		if existing.Name == name {
			provider, found = existing, true
			break
		}
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	var patch route.LDAPProviderPatch
	if !decodeIdentityProvider(w, r, &patch) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid LDAP provider")
		return
	}
	provider = patch.Apply(provider)
	provider.Name = name
	for i := range providers {
		if providers[i].Name == name {
			if provider.BindPassword == "" {
				provider.BindPassword = providers[i].BindPassword
			}
			if !validLDAPProviderInput(provider, false) {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid LDAP provider configuration")
				return
			}
			providers[i], found = provider, true
			break
		}
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	if err := storeLDAPProviders(r.Context(), providers); err != nil {
		InternalError(w, r, "LDAP provider could not be saved")
		return
	}
	RespondData(w, r, route.LDAPProviderResponseFromRequest(provider))
}

func (h *AdminAuthSettingsHandler) DeleteLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		InternalError(w, r, "authentication settings are unavailable")
		return
	}
	name := chi.URLParam(r, "provider")
	providers := readLDAPProviderInputs()
	remaining := make([]LDAPProviderConfig, 0, len(providers))
	found := false
	for _, provider := range providers {
		if provider.Name == name {
			found = true
			continue
		}
		remaining = append(remaining, provider)
	}
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	if err := storeLDAPProviders(r.Context(), remaining); err != nil {
		InternalError(w, r, "LDAP provider could not be removed")
		return
	}
	if err := revokeLDAPProviderState(r.Context(), name); err != nil {
		InternalError(w, r, "LDAP provider sessions could not be revoked")
		return
	}
	RespondData(w, r, map[string]interface{}{})
}

func (h *AdminAuthSettingsHandler) TestLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	provider, found := findLDAPProvider(name)
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	result, err := service.NewLDAPService().TestProvider(ctx, providerToServiceLDAP(provider))
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "PROVIDER_UNAVAILABLE", "LDAP provider test failed")
		return
	}
	RespondData(w, r, route.LDAPProviderTestResponse{Provider: name, TLSMode: provider.TLSMode, BindResult: "ok", SampleGroups: result.Groups})
}

func decodeIdentityProvider(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	return decoder.Decode(target) == nil
}

func validOIDCInput(provider oidcProviderInput, requireSecret bool) bool {
	if provider.ClientID == "" || len(provider.ClientID) > 512 || len(provider.ClientSecret) > 4096 || provider.IssuerURL == "" || provider.RedirectURL == "" || len(provider.IssuerURL) > 2048 || len(provider.RedirectURL) > 2048 || requireSecret && provider.ClientSecret == "" {
		return false
	}
	if provider.UsernameResolution.Mode != "" && provider.UsernameResolution.Mode != "prompt_on_first_login" && provider.UsernameResolution.Mode != "reject_if_conflict" {
		return false
	}
	if !validConfiguredDuration(provider.DiscoveryCacheTTL, false) || !validConfiguredDuration(provider.ClockSkew, true) || !validConfiguredDuration(provider.TokenRefreshInterval, true) {
		return false
	}
	return safeProviderHTTPSURL(provider.IssuerURL) && safeProviderHTTPSURL(provider.RedirectURL)
}

func validConfiguredDuration(value string, allowZero bool) bool {
	if strings.TrimSpace(value) == "" {
		return true
	}
	parsed, err := time.ParseDuration(value)
	return err == nil && parsed >= 0 && (allowZero || parsed > 0)
}

func safeProviderHTTPSURL(raw string) bool {
	parsed, err := url.ParseRequestURI(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && parsed.Fragment == ""
}

func validLDAPProviderInput(provider LDAPProviderConfig, requirePassword bool) bool {
	if !validOIDCProviderName(provider.Name) || len(provider.DisplayName) > 128 || provider.Server == "" || len(provider.Server) > 255 || strings.ContainsAny(provider.Server, " \t\r\n/\\") || provider.Port < 1 || provider.Port > 65535 || provider.BaseDN == "" || len(provider.BaseDN) > 2048 || strings.ContainsAny(provider.BindDN+provider.BaseDN, "\r\n") || len(provider.BindPassword) > 4096 || requirePassword && provider.BindPassword == "" {
		return false
	}
	if provider.TLSMode != "ldaps" && provider.TLSMode != "starttls" && provider.TLSMode != "none" {
		return false
	}
	if provider.UsernameResolution.Mode != "" && provider.UsernameResolution.Mode != "prompt_on_first_login" && provider.UsernameResolution.Mode != "reject_if_conflict" {
		return false
	}
	if provider.TLSMode == "none" && provider.Server != "localhost" && provider.Server != "127.0.0.1" && provider.Server != "::1" {
		return false
	}
	return true
}

func readOIDCProviderInputs() []oidcProviderInput {
	var providers []oidcProviderInput
	readIdentityProviderList("server.auth.oidc.providers", &providers)
	rawSetting, exists, _ := config.ReadSetting("server.auth.oidc.providers")
	encoded, _ := json.Marshal(rawSetting)
	var rawProviders []map[string]json.RawMessage
	if exists {
		_ = json.Unmarshal(encoded, &rawProviders)
	}
	for i := range providers {
		if i >= len(rawProviders) || rawProviders[i]["enabled"] == nil {
			providers[i].Enabled = true
		}
		providers[i].PKCE, providers[i].UseState, providers[i].UseNonce = true, true, true
		if providers[i].ClaimsMapping.Username == "" {
			providers[i].ClaimsMapping.Username = "preferred_username"
		}
		if providers[i].ClaimsMapping.Email == "" {
			providers[i].ClaimsMapping.Email = "email"
		}
		if providers[i].ClaimsMapping.Name == "" {
			providers[i].ClaimsMapping.Name = "name"
		}
		if providers[i].ClaimsMapping.Groups == "" {
			providers[i].ClaimsMapping.Groups = "groups"
		}
		if providers[i].UsernameResolution.Mode == "" {
			providers[i].UsernameResolution.Mode = "prompt_on_first_login"
		}
		if providers[i].UsernameResolution.AllowCustomOnFirstLogin == nil {
			allow := true
			providers[i].UsernameResolution.AllowCustomOnFirstLogin = &allow
		}
		if providers[i].DiscoveryCacheTTL == "" {
			providers[i].DiscoveryCacheTTL = "1h"
		}
		if providers[i].ClockSkew == "" {
			providers[i].ClockSkew = "2m"
		}
		if providers[i].TokenRefreshInterval == "" {
			providers[i].TokenRefreshInterval = "15m"
		}
		if providers[i].RPInitiatedLogout == nil {
			enabled := true
			providers[i].RPInitiatedLogout = &enabled
		}
		if providers[i].RevokeSessionsOnDelete == nil {
			revoke := true
			providers[i].RevokeSessionsOnDelete = &revoke
		}
		secret, _ := config.ReadSecret("server.auth.oidc.providers." + providers[i].Name + ".client_secret")
		if secret != "" {
			providers[i].ClientSecret = secret
		}
	}
	return providers
}

func revokeOIDCProviderState(ctx context.Context, provider string) error {
	source := "oidc:" + provider
	usersDB, serverDB := database.GetUsersStore(), database.GetServerStore()
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_sessions WHERE source=?`, source); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_oidc_mappings WHERE provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM admin_external_mappings WHERE provider_type='oidc' AND provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `UPDATE admins SET source='local',external_id=NULL,groups_json='[]',last_sync_at=NULL WHERE source=?`, source); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, serverDB, database.TimeoutWrite, `DELETE FROM admin_sessions WHERE source=?`, source); err != nil {
		return err
	}
	return nil
}

func revokeLDAPProviderState(ctx context.Context, provider string) error {
	source := "ldap:" + provider
	usersDB, serverDB := database.GetUsersStore(), database.GetServerStore()
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_sessions WHERE source=?`, source); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_ldap_mappings WHERE ldap_server=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM admin_external_mappings WHERE provider_type='ldap' AND provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `UPDATE admins SET source='local',external_id=NULL,groups_json='[]',last_sync_at=NULL WHERE source=?`, source); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, serverDB, database.TimeoutWrite, `DELETE FROM admin_sessions WHERE source=?`, source); err != nil {
		return err
	}
	return nil
}

func findOIDCProvider(name string) (oidcProviderInput, bool) {
	for _, provider := range readOIDCProviderInputs() {
		if provider.Name == name {
			return provider, true
		}
	}
	return oidcProviderInput{}, false
}

func readLDAPProviderInputs() []LDAPProviderConfig {
	var providers []LDAPProviderConfig
	readIdentityProviderList("server.auth.ldap.providers", &providers)
	rawSetting, exists, _ := config.ReadSetting("server.auth.ldap.providers")
	encoded, _ := json.Marshal(rawSetting)
	var rawProviders []map[string]json.RawMessage
	if exists {
		_ = json.Unmarshal(encoded, &rawProviders)
	}
	for i := range providers {
		if i >= len(rawProviders) || rawProviders[i]["enabled"] == nil {
			providers[i].Enabled = true
		}
		if providers[i].UsernameResolution.Mode == "" {
			providers[i].UsernameResolution.Mode = "prompt_on_first_login"
		}
		if providers[i].UsernameResolution.AllowCustomOnFirstLogin == nil {
			allow := true
			providers[i].UsernameResolution.AllowCustomOnFirstLogin = &allow
		}
		if providers[i].RoleMapping == nil {
			providers[i].RoleMapping = map[string][]string{}
		}
		secret, _ := config.ReadSecret("server.auth.ldap.providers." + providers[i].Name + ".bind_password")
		providers[i].BindPassword = secret
		if providers[i].Port == 0 {
			if providers[i].TLSMode == "ldaps" {
				providers[i].Port = 636
			} else {
				providers[i].Port = 389
			}
		}
		if providers[i].UserFilter == "" {
			providers[i].UserFilter = "(uid=%s)"
		}
		if providers[i].UsernameAttribute == "" {
			providers[i].UsernameAttribute = "uid"
		}
		if providers[i].EmailAttribute == "" {
			providers[i].EmailAttribute = "mail"
		}
		if providers[i].NameAttribute == "" {
			providers[i].NameAttribute = "cn"
		}
		if providers[i].GroupsAttribute == "" {
			providers[i].GroupsAttribute = "memberOf"
		}
		if providers[i].UniqueIDAttribute == "" {
			providers[i].UniqueIDAttribute = "entryUUID"
		}
	}
	return providers
}

func findLDAPProvider(name string) (LDAPProviderConfig, bool) {
	for _, provider := range readLDAPProviderInputs() {
		if provider.Name == name {
			return provider, true
		}
	}
	return LDAPProviderConfig{}, false
}

func readIdentityProviderList(key string, target any) {
	value, exists, err := config.ReadSetting(key)
	if err != nil || !exists {
		return
	}
	encoded, err := json.Marshal(value)
	if err == nil {
		_ = json.Unmarshal(encoded, target)
	}
}

func storeOIDCProviders(ctx context.Context, providers []oidcProviderInput) error {
	old := readOIDCProviderInputs()
	stored := make([]oidcProviderInput, len(providers))
	copy(stored, providers)
	for i := range stored {
		secret := stored[i].ClientSecret
		stored[i].ClientSecret = ""
		if secret != "" {
			if err := config.WriteSecret("server.auth.oidc.providers."+stored[i].Name+".client_secret", secret); err != nil {
				return fmt.Errorf("store OIDC credential: %w", err)
			}
		}
	}
	if err := writeProviderConfig(ctx, "server.auth.oidc.providers", stored); err != nil {
		return err
	}
	remaining := make(map[string]bool, len(providers))
	for _, provider := range providers {
		remaining[provider.Name] = true
	}
	for _, provider := range old {
		if !remaining[provider.Name] {
			if err := config.DeleteSecret("server.auth.oidc.providers." + provider.Name + ".client_secret"); err != nil {
				return fmt.Errorf("remove OIDC credential: %w", err)
			}
		}
	}
	return nil
}

func storeLDAPProviders(ctx context.Context, providers []LDAPProviderConfig) error {
	old := readLDAPProviderInputs()
	stored := make([]LDAPProviderConfig, len(providers))
	copy(stored, providers)
	for i := range providers {
		password := stored[i].BindPassword
		stored[i].BindPassword = ""
		if password != "" {
			if err := config.WriteSecret("server.auth.ldap.providers."+stored[i].Name+".bind_password", password); err != nil {
				return fmt.Errorf("store LDAP credential: %w", err)
			}
		}
	}
	if err := writeProviderConfig(ctx, "server.auth.ldap.providers", stored); err != nil {
		return err
	}
	remaining := make(map[string]bool, len(providers))
	for _, provider := range providers {
		remaining[provider.Name] = true
	}
	for _, provider := range old {
		if !remaining[provider.Name] {
			if err := config.DeleteSecret("server.auth.ldap.providers." + provider.Name + ".bind_password"); err != nil {
				return fmt.Errorf("remove LDAP credential: %w", err)
			}
		}
	}
	return nil
}

func writeProviderConfig(ctx context.Context, key string, providers any) error {
	if err := config.WriteSetting(key, providers); err != nil {
		return err
	}
	return (&models.SettingsModel{Store: database.GetServerStore()}).SetJSON(key, providers)
}

func providerToServiceLDAP(provider LDAPProviderConfig) service.LDAPConfig {
	return service.LDAPConfig{Enabled: provider.Enabled, AutoRegister: provider.AutoRegister, Name: provider.Name, DisplayName: provider.DisplayName, Server: provider.Server, Port: provider.Port, TLSMode: provider.TLSMode, BindDN: provider.BindDN, BindPass: provider.BindPassword, BaseDN: provider.BaseDN, UserFilter: provider.UserFilter, UsernameAttribute: provider.UsernameAttribute, EmailAttribute: provider.EmailAttribute, NameAttribute: provider.NameAttribute, GroupsAttribute: provider.GroupsAttribute, UniqueIDAttribute: provider.UniqueIDAttribute, AdminGroups: provider.AdminGroups, AttributeMapping: provider.AttributeMapping}
}
