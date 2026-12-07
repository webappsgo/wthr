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
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func (h *AdminAuthSettingsHandler) ListSAMLProvidersAPI(w http.ResponseWriter, r *http.Request) {
	settings := readAuthSettings(h.ConfigPath)
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"providers": settings.SAMLProviders}})
}

// GetAuthSettingsAPI returns shared authentication policy and redacted provider summaries.
func (h *AdminAuthSettingsHandler) GetAuthSettingsAPI(w http.ResponseWriter, r *http.Request) {
	settings := readAuthSettings(h.ConfigPath)
	oidc := make([]map[string]interface{}, 0, len(settings.OIDCProviders))
	for _, p := range settings.OIDCProviders {
		oidc = append(oidc, map[string]interface{}{"name": p.Name, "client_id": p.ClientID, "issuer_url": p.IssuerURL, "redirect_url": p.RedirectURL, "configured": p.ClientSecret != ""})
	}
	ldap := make([]map[string]interface{}, 0)
	for _, p := range service.NewLDAPService().ProviderConfigs() {
		ldap = append(ldap, map[string]interface{}{"name": p.Name, "display_name": p.DisplayName, "enabled": p.Enabled, "server": p.Server, "port": p.Port, "tls_mode": p.TLSMode, "configured": p.BindPass != ""})
	}
	data := map[string]interface{}{"oidc_enabled": settings.OIDCEnabled, "oidc_providers": oidc, "saml_enabled": settings.SAMLEnabled, "saml_providers": settings.SAMLProviders, "ldap_enabled": settings.LDAPEnabled, "ldap_providers": ldap, "totp_enabled": settings.TOTPEnabled, "passkeys_enabled": settings.PasskeysEnabled, "policy": authPolicySettings()}
	RespondData(w, r, data)
}

// PatchAuthSettingsAPI updates only known shared authentication switches.
func (h *AdminAuthSettingsHandler) PatchAuthSettingsAPI(w http.ResponseWriter, r *http.Request) {
	var values map[string]json.RawMessage
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&values); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_JSON", "invalid authentication settings")
		return
	}
	keys := map[string]string{"oidc_enabled": "server.auth.oidc.enabled", "saml_enabled": "server.auth.saml.enabled", "ldap_enabled": "server.auth.ldap.enabled", "totp_enabled": "server.auth.totp.enabled", "passkeys_enabled": "server.auth.passkeys.enabled", "session_timeout": "server.auth.session.timeout", "session_extend_on_activity": "server.auth.session.extend_on_activity", "mfa_enabled": "server.auth.mfa.enabled", "mfa_methods": "server.auth.mfa.methods", "password_min_length": "server.security.password.min_length", "password_require_uppercase": "server.security.password.require_uppercase", "password_require_lowercase": "server.security.password.require_lowercase", "password_require_number": "server.security.password.require_number", "password_require_special": "server.security.password.require_special"}
	for key, raw := range values {
		dest, ok := keys[key]
		if !ok {
			RespondError(w, r, http.StatusBadRequest, "UNKNOWN_KEY", "unknown authentication setting")
			return
		}
		var value interface{}
		if strings.HasSuffix(key, "_enabled") || key == "session_extend_on_activity" || strings.HasPrefix(key, "password_require_") {
			var b bool
			if json.Unmarshal(raw, &b) != nil {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "setting must be boolean")
				return
			}
			value = b
		} else if key == "mfa_methods" {
			var methods []string
			if json.Unmarshal(raw, &methods) != nil || len(methods) == 0 {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "mfa_methods must be a non-empty list")
				return
			}
			for _, method := range methods {
				if method != "totp" && method != "passkeys" {
					RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "unsupported MFA method")
					return
				}
			}
			value = methods
		} else if key == "session_timeout" {
			var seconds int
			if json.Unmarshal(raw, &seconds) != nil || seconds < 60 || seconds > 31536000 {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "session timeout must be between 60 and 31536000 seconds")
				return
			}
			value = (time.Duration(seconds) * time.Second).String()
		} else if strings.HasSuffix(key, "_length") || strings.HasSuffix(key, "_days") || strings.HasSuffix(key, "_count") {
			var n int
			if json.Unmarshal(raw, &n) != nil || n < 0 || n > 36500 {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "numeric setting is outside the allowed range")
				return
			}
			value = n
		} else {
			var s string
			if json.Unmarshal(raw, &s) != nil || strings.TrimSpace(s) == "" {
				RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "setting must be a non-empty string")
				return
			}
			value = s
		}
		if err := config.WriteSetting(dest, value); err != nil {
			InternalError(w, r, err.Error())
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
			InternalError(w, r, persistErr.Error())
			return
		}
	}
	h.GetAuthSettingsAPI(w, r)
}

func authPolicySettings() map[string]interface{} {
	defaults := map[string]interface{}{"session.timeout": "24h", "session.extend_on_activity": true, "mfa.enabled": false, "mfa.methods": []string{"totp"}, "password.min_length": 8, "password.require_uppercase": false, "password.require_lowercase": false, "password.require_number": false, "password.require_special": false}
	result := make(map[string]interface{}, len(defaults))
	for key, fallback := range defaults {
		storageKey := "server.auth." + key
		if strings.HasPrefix(key, "password.") {
			storageKey = "server.security." + key
		}
		value, ok, err := config.ReadSetting(storageKey)
		if err != nil || !ok {
			value = fallback
		}
		result[key] = value
	}
	return result
}

func (h *AdminAuthSettingsHandler) GetSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	for _, provider := range readAuthSettings(h.ConfigPath).SAMLProviders {
		if provider.Name == name {
			writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": provider})
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": "SAML provider not found"})
}

func (h *AdminAuthSettingsHandler) CreateSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	var provider service.SAMLProviderConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&provider); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "INVALID_JSON", "message": "Invalid SAML provider"})
		return
	}
	provider.Name = strings.ToLower(strings.TrimSpace(provider.Name))
	provider.PreviousSPCertificate = ""
	provider.PreviousSPCertificateUntil = ""
	if !validOIDCProviderName(provider.Name) || !validSAMLProviderInput(provider) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": "SAML provider name and valid IdP metadata are required"})
		return
	}
	settings := readAuthSettings(h.ConfigPath)
	for _, existing := range settings.SAMLProviders {
		if existing.Name == provider.Name {
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "CONFLICT", "message": "SAML provider already exists"})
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
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML signing certificate could not be initialized"})
		return
	}
	settings.SAMLProviders = append(settings.SAMLProviders, provider)
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, settings.SAMLProviders); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML provider could not be saved"})
		return
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{"ok": true, "data": provider})
}

func (h *AdminAuthSettingsHandler) UpdateSAMLProviderAPI(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	var provider service.SAMLProviderConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&provider); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "INVALID_JSON", "message": "Invalid SAML provider"})
		return
	}
	provider.Name = name
	if !validSAMLProviderInput(provider) {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": "SAML provider metadata is invalid"})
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
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": "SAML provider not found"})
		return
	}
	if err := ensureSAMLProviderKeypair(settings.SAMLEnabled, &provider); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML signing certificate could not be initialized"})
		return
	}
	for i := range settings.SAMLProviders {
		if settings.SAMLProviders[i].Name == name {
			settings.SAMLProviders[i] = provider
			break
		}
	}
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, settings.SAMLProviders); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML provider could not be saved"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": provider})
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
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": "SAML provider not found"})
		return
	}
	sp, err := service.NewSAMLService().ServiceProvider(r.Context(), provider, util.BuildURL(r, "/"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": "SAML service provider metadata could not be built"})
		return
	}
	metadata, err := service.MarshalSAMLMetadataWithPreviousCertificate(sp, provider.ActivePreviousSPCertificate(time.Now()))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML metadata could not be generated"})
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`-metadata.xml"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(metadata)
}

func (h *AdminAuthSettingsHandler) DeleteSAMLProvider(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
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
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("SAML provider not found"))
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": "SAML provider not found"})
		return
	}
	if err := h.storeSAMLSettings(r.Context(), settings.SAMLEnabled, providers); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", err)
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
		return
	}
	if err := revokeSAMLProviderState(r.Context(), name); err != nil {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", err)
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
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"provider": provider.Name, "metadata": "valid", "authn_request": "valid"}})
		return
	}
	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("SAML provider validation failed"))
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": "SAML provider metadata could not be validated"})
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
				redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", fmt.Errorf("operator-supplied SAML certificates must be rotated at their configured file paths"))
				return
			}
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "CONFLICT", "message": "Operator-supplied SAML certificates must be rotated at their configured file paths"})
			return
		}
		if err := service.NewSAMLService().RotateSAMLSPProvider(name); err != nil {
			if wantsFormSubmission(r) {
				redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", err)
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": "SAML signing certificate could not be regenerated"})
			return
		}
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/security/auth/saml"), "flash.settings_saved", "flash.settings_save_failed", nil)
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{}})
		return
	}
	writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false, "error": "NOT_FOUND", "message": "SAML provider not found"})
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
