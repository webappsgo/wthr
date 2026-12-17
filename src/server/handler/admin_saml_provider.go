package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/crewjam/saml"
	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func (h *AdminAuthSettingsHandler) ListSAMLProvidersAPI(w http.ResponseWriter, r *http.Request) {
	settings := readAuthSettings(h.ConfigPath)
	providers := make([]route.SAMLProviderResponse, 0, len(settings.SAMLProviders))
	for _, provider := range settings.SAMLProviders {
		providers = append(providers, route.SAMLProviderResponseFromConfig(provider))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.SAMLProvidersResponse{Providers: providers}})
}

// GetAuthSettingsAPI returns shared authentication policy and redacted provider summaries.
func (h *AdminAuthSettingsHandler) GetAuthSettingsAPI(w http.ResponseWriter, r *http.Request) {
	settings := readAuthSettings(h.ConfigPath)
	oidc := make([]route.OIDCProviderSummary, 0, len(settings.OIDCProviders))
	for _, p := range settings.OIDCProviders {
		oidc = append(oidc, route.OIDCProviderSummary{Name: p.Name, ClientID: p.ClientID, IssuerURL: p.IssuerURL, RedirectURL: p.RedirectURL, Configured: p.ClientSecret != ""})
	}
	ldap := make([]route.LDAPProviderSummary, 0)
	for _, p := range service.NewLDAPService().ProviderConfigs() {
		ldap = append(ldap, route.LDAPProviderSummary{Name: p.Name, DisplayName: p.DisplayName, Enabled: p.Enabled, Server: p.Server, Port: p.Port, TLSMode: p.TLSMode, Configured: p.BindPass != ""})
	}
	saml := make([]route.SAMLProviderResponse, 0, len(settings.SAMLProviders))
	for _, provider := range settings.SAMLProviders {
		saml = append(saml, route.SAMLProviderResponseFromConfig(provider))
	}
	RespondData(w, r, route.AuthSettingsResponse{OIDCEnabled: settings.OIDCEnabled, OIDCProviders: oidc, SAMLEnabled: settings.SAMLEnabled, SAMLProviders: saml, LDAPEnabled: settings.LDAPEnabled, LDAPProviders: ldap, TOTPEnabled: settings.TOTPEnabled, PasskeysEnabled: settings.PasskeysEnabled, Policy: authPolicySettings()})
}

// PatchAuthSettingsAPI updates only known shared authentication switches.
func (h *AdminAuthSettingsHandler) PatchAuthSettingsAPI(w http.ResponseWriter, r *http.Request) {
	var values route.AuthSettingsPatch
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(&values); err != nil || values == nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", Translate(r, "errors.invalid_request"))
		return
	}
	if raw, supplied := values["security.mfa.enabled"]; supplied {
		var enable bool
		if json.Unmarshal(raw, &enable) == nil && enable {
			var methods []string
			validMethods := true
			if rawMethods, hasMethods := values["security.mfa.methods"]; hasMethods {
				if json.Unmarshal(rawMethods, &methods) != nil || len(methods) == 0 {
					validMethods = false
				} else {
					seen := make(map[string]bool, len(methods))
					for _, method := range methods {
						if (method != "totp" && method != "passkeys") || seen[method] {
							validMethods = false
							break
						}
						seen[method] = true
					}
				}
			}
			if validMethods && !h.validateAdminMFAEnable(w, r, true, methods) {
				return
			}
		}
	}
	keys := map[string]string{
		"session.admin.idle_timeout":          "session.admin.idle_timeout",
		"session.user.idle_timeout":           "session.user.idle_timeout",
		"session.extend_on_activity":          "session.extend_on_activity",
		"security.mfa.enabled":                "security.mfa.enabled",
		"security.mfa.methods":                "security.mfa.methods",
		"security.password.min_length":        "security.password.min_length",
		"security.password.require_uppercase": "security.password.require_uppercase",
		"security.password.require_lowercase": "security.password.require_lowercase",
		"security.password.require_number":    "security.password.require_number",
		"security.password.require_special":   "security.password.require_special",
		"security.password.max_age_days":      "security.password.max_age_days",
		"security.password.history_count":     "security.password.history_count",
	}
	for key, raw := range values {
		dest, ok := keys[key]
		if !ok {
			RespondError(w, r, http.StatusBadRequest, "UNKNOWN_KEY", Translate(r, "errors.validation_failed"))
			return
		}
		var value interface{}
		if strings.HasSuffix(key, "_enabled") || key == "session.extend_on_activity" || key == "security.mfa.enabled" || strings.HasPrefix(key, "security.password.require_") {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			value = b
		} else if key == "security.mfa.methods" {
			var methods []string
			if json.Unmarshal(raw, &methods) != nil || len(methods) == 0 {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			seen := make(map[string]bool, len(methods))
			for _, method := range methods {
				if (method != "totp" && method != "passkeys") || seen[method] {
					RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
					return
				}
				seen[method] = true
			}
			value = methods
		} else if strings.HasSuffix(key, ".idle_timeout") {
			var duration string
			if json.Unmarshal(raw, &duration) != nil || strings.TrimSpace(duration) == "" {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			parsed, err := config.ParseDuration(duration)
			if err != nil || parsed <= 0 {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			value = strings.TrimSpace(duration)
		} else if strings.HasSuffix(key, "_length") || strings.HasSuffix(key, "_days") || strings.HasSuffix(key, "_count") {
			var n int
			min, max := 0, 3650
			if key == "security.password.min_length" {
				min, max = 8, 256
			} else if strings.HasSuffix(key, "_count") {
				max = 100
			}
			if json.Unmarshal(raw, &n) != nil || n < min || n > max {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			value = n
		} else {
			var s string
			if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", Translate(r, "errors.validation_failed"), map[string]interface{}{"field": key})
				return
			}
			value = s
		}
		if strings.HasPrefix(key, "security.password.") {
			if err := validatePasswordPolicyCompliance(map[string]interface{}{key: value}); err != nil {
				RespondValidationError(w, r, http.StatusUnprocessableEntity, ErrInvalidInput, err)
				return
			}
		}
		if err := config.WriteSetting(dest, value); err != nil {
			InternalErrorCause(w, r, "save SAML provider setting", err)
			return
		}
		settingsModel := &models.SettingsModel{Store: database.GetServerStore()}
		var persistErr error
		switch typed := value.(type) {
		case bool:
			persistErr = settingsModel.SetBool(dest, typed)
		case int:
			persistErr = settingsModel.SetInt(dest, typed)
		case []string:
			persistErr = settingsModel.SetJSON(dest, typed)
		case string:
			persistErr = settingsModel.SetString(dest, typed)
		}
		if persistErr != nil {
			InternalErrorCause(w, r, "persist authentication setting", persistErr)
			return
		}
	}
	h.GetAuthSettingsAPI(w, r)
}

func authPolicySettings() map[string]interface{} {
	defaults := map[string]interface{}{
		"session.admin.idle_timeout": "24h", "session.user.idle_timeout": "24h", "session.extend_on_activity": true,
		"security.mfa.enabled": false, "security.mfa.methods": []string{"totp"},
		"security.password.min_length": 8, "security.password.require_uppercase": false,
		"security.password.require_lowercase": false, "security.password.require_number": false,
		"security.password.require_special": false, "security.password.max_age_days": 0,
		"security.password.history_count": 0,
	}
	result := make(map[string]interface{}, len(defaults))
	for key, fallback := range defaults {
		value, ok, err := config.ReadSetting(key)
		if err != nil || !ok {
			value = fallback
		}
		result[key] = value
	}
	policy := config.CurrentPasswordPolicy()
	result["security.password.min_length"] = policy.MinLength
	result["security.password.require_uppercase"] = policy.RequireUppercase
	result["security.password.require_lowercase"] = policy.RequireLowercase
	result["security.password.require_number"] = policy.RequireNumber
	result["security.password.require_special"] = policy.RequireSpecial
	result["security.password.max_age_days"] = policy.MaxAgeDays
	result["security.password.history_count"] = policy.HistoryCount
	return result
}

func (h *AdminAuthSettingsHandler) GetSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	for _, provider := range readAuthSettings(h.ConfigPath).SAMLProviders {
		if provider.Name == name {
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.SAMLProviderResponseFromConfig(provider)})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": Translate(r, "errors.server.saml_provider_not_found")})
}

func (h *AdminAuthSettingsHandler) CreateSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	var request route.SAMLProviderRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "INVALID_JSON", "message": Translate(r, "errors.server.invalid_saml_provider")})
		return
	}
	provider := route.SAMLProviderConfigFromRequest(request)
	provider.Name = strings.ToLower(strings.TrimSpace(provider.Name))
	provider.PreviousSPCertificate = ""
	provider.PreviousSPCertificateUntil = ""
	if !validOIDCProviderName(provider.Name) || !validSAMLProviderInput(provider) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.server.saml_provider_name_and_valid_idp_metadata_are_requir")})
		return
	}
	settings := readAuthSettings(h.ConfigPath)
	for _, existing := range settings.SAMLProviders {
		if existing.Name == provider.Name {
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "CONFLICT", "message": Translate(r, "errors.server.saml_provider_already_exists")})
			return
		}
	}
	if provider.CertExpiryDays == 0 {
		provider.CertExpiryDays = 365
	}
	if strings.TrimSpace(provider.SPCertPath) == "" && strings.TrimSpace(provider.SPKeyPath) == "" {
		provider.AutoGenerateCert = true
	} else {
		provider.AutoGenerateCert = false
	}
	if err := ensureSAMLProviderKeypair(settings.SAMLEnabled, &provider); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_signing_certificate_could_not_be_initialized")})
		return
	}
	settings.SAMLProviders = append(settings.SAMLProviders, provider)
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, settings.SAMLProviders); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_provider_could_not_be_saved")})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": route.SAMLProviderResponseFromConfig(provider)})
}

func (h *AdminAuthSettingsHandler) UpdateSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	var request route.SAMLProviderRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "INVALID_JSON", "message": Translate(r, "errors.server.invalid_saml_provider")})
		return
	}
	provider := route.SAMLProviderConfigFromRequest(request)
	provider.Name = name
	if !validSAMLProviderInput(provider) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.server.saml_provider_metadata_is_invalid")})
		return
	}
	settings := readAuthSettings(h.ConfigPath)
	found := false
	for i := range settings.SAMLProviders {
		if settings.SAMLProviders[i].Name == name {
			existing := settings.SAMLProviders[i]
			preserveSAMLRotationState(existing, &provider)
			if provider.CertExpiryDays == 0 {
				provider.CertExpiryDays = existing.CertExpiryDays
				if provider.CertExpiryDays == 0 {
					provider.CertExpiryDays = 365
				}
			}
			if strings.TrimSpace(provider.SPCertPath) == "" && strings.TrimSpace(provider.SPKeyPath) == "" {
				if strings.TrimSpace(existing.SPCertPath) != "" || strings.TrimSpace(existing.SPKeyPath) != "" {
					provider.SPCertPath = existing.SPCertPath
					provider.SPKeyPath = existing.SPKeyPath
					provider.AutoGenerateCert = false
				} else {
					provider.AutoGenerateCert = true
				}
			} else {
				provider.AutoGenerateCert = false
			}
			settings.SAMLProviders[i] = provider
			found = true
			break
		}
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": Translate(r, "errors.server.saml_provider_not_found")})
		return
	}
	if err := ensureSAMLProviderKeypair(settings.SAMLEnabled, &provider); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_signing_certificate_could_not_be_initialized")})
		return
	}
	for i := range settings.SAMLProviders {
		if settings.SAMLProviders[i].Name == name {
			settings.SAMLProviders[i] = provider
			break
		}
	}
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, settings.SAMLProviders); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_provider_could_not_be_saved")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.SAMLProviderResponseFromConfig(provider)})
}

func ensureSAMLProviderKeypair(enabled bool, provider *service.SAMLProviderConfig) error {
	if !enabled || provider == nil || !provider.AutoGenerateCert || strings.TrimSpace(provider.SPCertPath) != "" || strings.TrimSpace(provider.SPKeyPath) != "" {
		return nil
	}
	if err := service.EnsureSAMLSPKeyPair(provider.Name, provider.CertExpiryDays); err != nil {
		return fmt.Errorf("ensure SAML provider keypair: %w", err)
	}
	return nil
}

func preserveSAMLRotationState(existing service.SAMLProviderConfig, provider *service.SAMLProviderConfig) {
	if provider == nil {
		return
	}
	provider.PreviousSPCertificate = existing.PreviousSPCertificate
	provider.PreviousSPCertificateUntil = existing.PreviousSPCertificateUntil
}

func validSAMLProviderInput(provider service.SAMLProviderConfig) bool {
	return provider.Name != "" && len(provider.Name) <= 64 && validSAMLMetadataURL(provider.IDPMetadataURL) && len(provider.IDPMetadataURL) <= 2048 && len(provider.SPEntityID) <= 2048 && len(provider.ACSURL) <= 2048 && (provider.SPEntityID == "" || validProviderURL(provider.SPEntityID)) && (provider.ACSURL == "" || validProviderURL(provider.ACSURL)) && ((provider.SPCertPath == "") == (provider.SPKeyPath == ""))
}

func (h *AdminAuthSettingsHandler) SAMLProviderMetadataAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	provider, err := service.NewSAMLService().Provider(name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": Translate(r, "errors.server.saml_provider_not_found")})
		return
	}
	sp, err := service.NewSAMLService().ServiceProvider(r.Context(), provider, util.BuildURL(r, "/"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.server.saml_service_provider_metadata_could_not_be_built")})
		return
	}
	metadata, err := service.MarshalSAMLMetadataWithPreviousCertificate(sp, provider.ActivePreviousSPCertificate(time.Now()))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_metadata_could_not_be_generated")})
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`-metadata.xml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(metadata)
}

func (h *AdminAuthSettingsHandler) DeleteSAMLProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	if wantsFormSubmission(r) && r.FormValue("confirm") != name {
		h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
		return
	}
	settings := readAuthSettings(h.ConfigPath)
	providers := make([]service.SAMLProviderConfig, 0, len(settings.SAMLProviders))
	found := false
	for _, provider := range settings.SAMLProviders {
		if provider.Name == name {
			found = true
			continue
		}
		providers = append(providers, provider)
	}
	if !found {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusNotFound, "errors.server.saml_provider_not_found")
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": Translate(r, "errors.server.saml_provider_not_found")})
		return
	}
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, providers); err != nil {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
		return
	}
	if err := revokeSAMLProviderState(r.Context(), name); err != nil {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{}})
}

func revokeSAMLProviderState(ctx context.Context, provider string) error {
	usersDB, serverDB := database.GetUsersStore(), database.GetServerStore()
	userRows, err := database.QueryContext(ctx, usersDB, database.TimeoutSimpleSelect, `SELECT session_id FROM user_saml_sessions WHERE provider_name=?`, provider)
	if err != nil {
		return err
	}
	var userSessionIDs []int64
	for userRows.Next() {
		var id int64
		if err := userRows.Scan(&id); err != nil {
			_ = userRows.Close()
			return err
		}
		userSessionIDs = append(userSessionIDs, id)
	}
	if err := userRows.Err(); err != nil {
		_ = userRows.Close()
		return err
	}
	if err := userRows.Close(); err != nil {
		return err
	}
	adminRows, err := database.QueryContext(ctx, serverDB, database.TimeoutSimpleSelect, `SELECT session_id FROM admin_saml_sessions WHERE provider_name=?`, provider)
	if err != nil {
		return err
	}
	var adminSessionIDs []string
	for adminRows.Next() {
		var id string
		if err := adminRows.Scan(&id); err != nil {
			_ = adminRows.Close()
			return err
		}
		adminSessionIDs = append(adminSessionIDs, id)
	}
	if err := adminRows.Err(); err != nil {
		_ = adminRows.Close()
		return err
	}
	if err := adminRows.Close(); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_saml_sessions WHERE provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, serverDB, database.TimeoutWrite, `DELETE FROM admin_saml_sessions WHERE provider_name=?`, provider); err != nil {
		return err
	}
	for _, id := range userSessionIDs {
		if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_sessions WHERE id=?`, id); err != nil {
			return err
		}
	}
	for _, id := range adminSessionIDs {
		if err := database.DeleteAdminSessionByID(ctx, serverDB, id); err != nil {
			return err
		}
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM user_saml_mappings WHERE provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `DELETE FROM admin_saml_mappings WHERE provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, usersDB, database.TimeoutWrite, `UPDATE admins SET source='local',external_id=NULL,groups_json='[]',last_sync_at=NULL WHERE source=?`, "saml:"+provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, serverDB, database.TimeoutWrite, `DELETE FROM saml_logout_requests WHERE provider_name=?`, provider); err != nil {
		return err
	}
	if _, err := database.ExecContext(ctx, serverDB, database.TimeoutWrite, `DELETE FROM saml_api_requests WHERE provider_name=?`, provider); err != nil {
		return err
	}
	prefix := "server.auth.saml.providers." + provider + "."
	for _, field := range []string{"sp_private_key_pem", "sp_private_key"} {
		if err := config.DeleteSecret(prefix + field); err != nil {
			return err
		}
	}
	if err := config.DeleteSecret(prefix + "sp_certificate"); err != nil {
		return err
	}
	return nil
}

func (h *AdminAuthSettingsHandler) TestSAMLProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	samlService := service.NewSAMLService()
	provider, err := samlService.Provider(name)
	if err == nil {
		var sp *saml.ServiceProvider
		sp, err = samlService.ServiceProvider(r.Context(), provider, util.BuildURL(r, "/"))
		if err == nil {
			location := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
			if location == "" {
				err = fmt.Errorf("provider metadata has no Redirect SSO service")
			} else {
				var request *saml.AuthnRequest
				request, err = sp.MakeAuthenticationRequest(location, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
				if err == nil {
					_, err = request.Redirect("saml-provider-test", sp)
				}
			}
		}
	}
	if err == nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": route.SAMLProviderTestResponse{Provider: provider.Name, Metadata: "valid", AuthnRequest: "valid"}})
		return
	}
	if wantsFormSubmission(r) {
		h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.server.saml_provider_metadata_could_not_be_validated")})
}

func (h *AdminAuthSettingsHandler) RegenerateSAMLSPCertificate(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	settings := readAuthSettings(h.ConfigPath)
	for _, provider := range settings.SAMLProviders {
		if provider.Name != name {
			continue
		}
		if strings.TrimSpace(provider.SPCertPath) != "" || strings.TrimSpace(provider.SPKeyPath) != "" {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusConflict, "errors.server.operator_supplied_saml_certificates_must_be_rotated")
				return
			}
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "CONFLICT", "message": Translate(r, "errors.server.operator_supplied_saml_certificates_must_be_rotated")})
			return
		}
		if err := service.NewSAMLService().RotateSAMLSPProvider(name); err != nil {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.server.saml_signing_certificate_could_not_be_regenerated")})
			return
		}
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{}})
		return
	}
	if wantsFormSubmission(r) {
		h.renderAuthSettings(w, r, http.StatusNotFound, "errors.server.saml_provider_not_found")
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": Translate(r, "errors.server.saml_provider_not_found")})
}

func (h *AdminAuthSettingsHandler) storeSAMLSettings(ctx context.Context, enabled bool, providers []service.SAMLProviderConfig) error {
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		return err
	}
	if err := config.WriteSetting("server.auth.saml.enabled", enabled); err != nil {
		return err
	}
	if err := config.WriteSetting("server.auth.saml.providers", providers); err != nil {
		return err
	}
	model := &models.SettingsModel{Store: database.GetServerStore()}
	if err := model.SetBool("server.auth.saml.enabled", enabled); err != nil {
		return err
	}
	return model.SetJSON("server.auth.saml.providers", providers)
}
