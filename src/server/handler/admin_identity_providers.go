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
	"github.com/webappsgo/wthr/src/server/service"
)

// LDAPProviderConfig describes one named LDAP directory.
type LDAPProviderConfig struct {
	Name              string            `json:"name"`
	DisplayName       string            `json:"display_name"`
	Enabled           bool              `json:"enabled"`
	AutoRegister      bool              `json:"auto_register"`
	Server            string            `json:"server"`
	Port              int               `json:"port"`
	TLSMode           string            `json:"tls_mode"`
	BindDN            string            `json:"bind_dn"`
	BindPassword      string            `json:"bind_password,omitempty"`
	BaseDN            string            `json:"base_dn"`
	UserFilter        string            `json:"user_filter"`
	UsernameAttribute string            `json:"username_attribute"`
	EmailAttribute    string            `json:"email_attribute"`
	NameAttribute     string            `json:"name_attribute"`
	GroupsAttribute   string            `json:"groups_attribute"`
	UniqueIDAttribute string            `json:"unique_id_attribute"`
	AdminGroups       []string          `json:"admin_groups"`
	AttributeMapping  map[string]string `json:"attribute_mapping,omitempty"`
}

type oidcProviderInput struct {
	Name                   string   `json:"name"`
	DisplayName            string   `json:"display_name"`
	Enabled                bool     `json:"enabled"`
	ClientID               string   `json:"client_id"`
	ClientSecret           string   `json:"client_secret,omitempty"`
	IssuerURL              string   `json:"issuer_url"`
	RedirectURL            string   `json:"redirect_url"`
	Scopes                 []string `json:"scopes,omitempty"`
	AutoRegister           bool     `json:"auto_register"`
	AdminGroups            []string `json:"admin_groups,omitempty"`
	GroupsClaim            string   `json:"groups_claim,omitempty"`
	UsernameClaim          string   `json:"username_claim,omitempty"`
	EmailClaim             string   `json:"email_claim,omitempty"`
	NameClaim              string   `json:"name_claim,omitempty"`
	RevokeSessionsOnDelete *bool    `json:"revoke_sessions_on_delete,omitempty"`
}

func (h *AdminAuthSettingsHandler) ListOIDCProvidersAPI(w http.ResponseWriter, r *http.Request) {
	providers := readOIDCProviderInputs()
	for i := range providers {
		providers[i].ClientSecret = ""
	}
	RespondData(w, r, map[string]interface{}{"providers": providers})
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
	provider.ClientSecret = ""
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": provider})
}

func (h *AdminAuthSettingsHandler) GetOIDCProviderAPI(w http.ResponseWriter, r *http.Request) {
	provider, found := findOIDCProvider(chi.URLParam(r, "provider"))
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "OIDC provider not found")
		return
	}
	provider.ClientSecret = ""
	RespondData(w, r, provider)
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
	var updates map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&updates) != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid OIDC provider")
		return
	}
	currentJSON, _ := json.Marshal(provider)
	merged := make(map[string]json.RawMessage)
	_ = json.Unmarshal(currentJSON, &merged)
	for key, value := range updates {
		merged[key] = value
	}
	encoded, _ := json.Marshal(merged)
	if json.Unmarshal(encoded, &provider) != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid OIDC provider configuration")
		return
	}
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
	provider.ClientSecret = ""
	RespondData(w, r, provider)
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
	if err := storeOIDCProviders(r.Context(), remaining); err != nil {
		InternalError(w, r, "OIDC provider could not be removed")
		return
	}
	if removed.RevokeSessionsOnDelete == nil || *removed.RevokeSessionsOnDelete {
		if err := revokeOIDCProviderState(r.Context(), name); err != nil {
			InternalError(w, r, "OIDC provider sessions could not be revoked")
			return
		}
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
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"provider": name, "reachable": false, "error": "provider discovery failed"}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"provider": name, "reachable": true, "client_id_configured": provider.ClientID != ""}})
}

func (h *AdminAuthSettingsHandler) ListLDAPProvidersAPI(w http.ResponseWriter, r *http.Request) {
	providers := readLDAPProviderInputs()
	for i := range providers {
		providers[i].BindPassword = ""
	}
	RespondData(w, r, map[string]interface{}{"providers": providers})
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
	provider.BindPassword = ""
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": provider})
}

func (h *AdminAuthSettingsHandler) GetLDAPProviderAPI(w http.ResponseWriter, r *http.Request) {
	provider, found := findLDAPProvider(chi.URLParam(r, "provider"))
	if !found {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "LDAP provider not found")
		return
	}
	provider.BindPassword = ""
	RespondData(w, r, provider)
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
	var updates map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&updates) != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid LDAP provider")
		return
	}
	currentJSON, _ := json.Marshal(provider)
	merged := make(map[string]json.RawMessage)
	_ = json.Unmarshal(currentJSON, &merged)
	for key, value := range updates {
		merged[key] = value
	}
	encoded, _ := json.Marshal(merged)
	if json.Unmarshal(encoded, &provider) != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "invalid LDAP provider configuration")
		return
	}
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
	provider.BindPassword = ""
	RespondData(w, r, provider)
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
	RespondData(w, r, map[string]interface{}{"provider": name, "tls_mode": provider.TLSMode, "bind_result": "ok", "sample_groups": result.Groups})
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
	return safeProviderHTTPSURL(provider.IssuerURL) && safeProviderHTTPSURL(provider.RedirectURL)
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
	if provider.TLSMode == "none" && provider.Server != "localhost" && provider.Server != "127.0.0.1" && provider.Server != "::1" {
		return false
	}
	return true
}

func readOIDCProviderInputs() []oidcProviderInput {
	var providers []oidcProviderInput
	readIdentityProviderList("server.auth.oidc.providers", &providers)
	for i := range providers {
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
	for i := range providers {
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
