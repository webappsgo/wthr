package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"gopkg.in/yaml.v3"
)

func formCheckboxValue(r *http.Request, key string) bool {
	for _, value := range r.PostForm[key] {
		if value == "1" || strings.EqualFold(value, "true") || strings.EqualFold(value, "on") {
			return true
		}
	}
	return false
}

func sortedMapKeys(values map[string]interface{}) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (h *AdminAuthSettingsHandler) validateAdminMFAEnable(w http.ResponseWriter, r *http.Request, enable bool, requestedMethods []string) bool {
	if !enable {
		return true
	}
	currentlyEnabled := false
	if value, exists, err := config.ReadSetting("security.mfa.enabled"); err != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.service_unavailable"))
		return false
	} else if exists {
		currentlyEnabled, _ = value.(bool)
	}
	if currentlyEnabled {
		return true
	}
	methods := map[string]bool{"totp": true}
	if requestedMethods != nil {
		methods = make(map[string]bool, len(requestedMethods))
		for _, method := range requestedMethods {
			methods[method] = true
		}
	} else if _, configured, _ := config.ReadSetting("security.mfa.methods"); configured {
		_, methods = adminMFASettings()
	}
	adminID := reqctx.GetInt(r.Context(), "admin_id")
	usersStore := database.GetUsersStore()
	if usersStore == nil || adminID <= 0 {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.service_unavailable"))
		return false
	}
	totpStatus, totpErr := models.AdminTOTPStatusFor(usersStore, int64(adminID))
	hasPasskey, passkeyErr := AdminHasPasskeys(usersStore, int64(adminID))
	if totpErr != nil || passkeyErr != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", Translate(r, "errors.service_unavailable"))
		return false
	}
	if methods["totp"] && totpStatus.Enabled || methods["passkeys"] && hasPasskey {
		return true
	}
	message := Translate(r, "errors.auth.own_2fa_required")
	if wantsFormSubmission(r) {
		h.renderAuthSettings(w, r, http.StatusConflict, "errors.auth.own_2fa_required")
	} else {
		RespondError(w, r, http.StatusConflict, "OWN_2FA_REQUIRED", message)
	}
	return false
}

func validatePasswordPolicyCompliance(values map[string]interface{}) error {
	cfg := config.GetGlobalConfig()
	if cfg == nil || (!cfg.Server.Compliance.HIPAA && !cfg.Server.Compliance.SOC2 && !cfg.Server.Compliance.PCIDSS) {
		return nil
	}
	for key, value := range values {
		switch key {
		case "security.password.min_length":
			if n, ok := value.(int); !ok || n < 12 {
				return fmt.Errorf("compliance requires security.password.min_length of at least 12")
			}
		case "security.password.max_age_days":
			if n, ok := value.(int); !ok || n < 90 {
				return fmt.Errorf("compliance requires security.password.max_age_days of at least 90")
			}
		case "security.password.history_count":
			if n, ok := value.(int); !ok || n < 12 {
				return fmt.Errorf("compliance requires security.password.history_count of at least 12")
			}
		case "security.password.require_uppercase", "security.password.require_lowercase", "security.password.require_number", "security.password.require_special":
			if enabled, ok := value.(bool); !ok || !enabled {
				return fmt.Errorf("compliance requires %s", key)
			}
		}
	}
	return nil
}

// AdminAuthSettingsHandler handles authentication settings
type AdminAuthSettingsHandler struct {
	ConfigPath string
}

// ShowAuthSettings displays authentication settings page
func (h *AdminAuthSettingsHandler) ShowAuthSettings(w http.ResponseWriter, r *http.Request) {
	h.renderAuthSettings(w, r, http.StatusOK, "")
}

func (h *AdminAuthSettingsHandler) renderAuthSettings(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	settings := readAuthSettings(h.ConfigPath)
	providers := make([]oidcProviderForm, 0, len(settings.OIDCProviders)+1)
	for _, provider := range settings.OIDCProviders {
		providers = append(providers, makeOIDCProviderForm(provider))
	}
	providers = append(providers, makeOIDCProviderForm(OIDCProvider{}))
	ldapProviders := readLDAPProviderInputs()
	for i := range ldapProviders {
		ldapProviders[i].BindPassword = ""
	}
	ldapProviders = append(ldapProviders, LDAPProviderConfig{Enabled: true, Port: 389, TLSMode: "starttls", UserFilter: "(uid={username})", UsernameAttribute: "uid", EmailAttribute: "mail", NameAttribute: "cn", GroupsAttribute: "memberOf", UniqueIDAttribute: "entryUUID"})
	samlProviders := make([]samlProviderForm, 0, len(settings.SAMLProviders)+1)
	for _, provider := range settings.SAMLProviders {
		form := makeSAMLProviderForm(provider)
		if cert, err := service.GetSAMLSPCertificateInfoForConfig(&provider); err == nil {
			form.CertificateFingerprint = cert.Fingerprint
			form.CertificateExpiry = cert.ExpiresAt.UTC().Format(time.RFC3339)
		}
		samlProviders = append(samlProviders, form)
	}
	samlProviders = append(samlProviders, makeSAMLProviderForm(service.SAMLProviderConfig{}))
	data := map[string]interface{}{
		"title":                   Translate(r, "admin.auth.title"),
		"OIDCEnabled":             settings.OIDCEnabled,
		"OIDCProviders":           providers,
		"SAMLEnabled":             settings.SAMLEnabled,
		"SAMLProviders":           samlProviders,
		"LDAPEnabled":             settings.LDAPEnabled,
		"LDAPProviders":           ldapProviders,
		"LDAPServer":              settings.LDAPServer,
		"LDAPPort":                settings.LDAPPort,
		"LDAPBindDN":              settings.LDAPBindDN,
		"LDAPBaseDN":              settings.LDAPBaseDN,
		"LDAPUserFilter":          settings.LDAPUserFilter,
		"TOTPEnabled":             settings.TOTPEnabled,
		"TOTPIssuer":              settings.TOTPIssuer,
		"TOTPDigits":              settings.TOTPDigits,
		"TOTPPeriod":              settings.TOTPPeriod,
		"PasskeysEnabled":         settings.PasskeysEnabled,
		"PasskeysRPID":            settings.PasskeysRPID,
		"PasskeysRPName":          settings.PasskeysRPName,
		"AdminIdleTimeout":        "24h",
		"UserIdleTimeout":         "24h",
		"SessionExtendOnActivity": true,
		"MFAEnabled":              false,
		"MFAMethods":              []string{"totp"},
		"MFATOTPEnabled":          true,
		"MFAPasskeysEnabled":      false,
		"PasswordPolicy": map[string]interface{}{
			"security.password.min_length":        config.CurrentPasswordPolicy().MinLength,
			"security.password.require_uppercase": config.CurrentPasswordPolicy().RequireUppercase,
			"security.password.require_lowercase": config.CurrentPasswordPolicy().RequireLowercase,
			"security.password.require_number":    config.CurrentPasswordPolicy().RequireNumber,
			"security.password.require_special":   config.CurrentPasswordPolicy().RequireSpecial,
			"security.password.max_age_days":      config.CurrentPasswordPolicy().MaxAgeDays,
			"security.password.history_count":     config.CurrentPasswordPolicy().HistoryCount,
		},
		"flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	if cfg := config.GetGlobalConfig(); cfg != nil {
		data["AdminIdleTimeout"] = cfg.Server.Session.Admin.IdleTimeout
		data["UserIdleTimeout"] = cfg.Server.Session.User.IdleTimeout
		data["SessionExtendOnActivity"] = cfg.Server.Session.ExtendOnActivity
	}
	for key, target := range map[string]string{
		"session.admin.idle_timeout": "AdminIdleTimeout",
		"session.user.idle_timeout":  "UserIdleTimeout",
	} {
		if value, exists, err := config.ReadSetting(key); err == nil && exists {
			if text, ok := value.(string); ok && strings.TrimSpace(text) != "" {
				data[target] = text
			}
		} else if legacy, legacyExists, legacyErr := config.ReadSetting("server.auth.session.timeout"); legacyErr == nil && legacyExists {
			if text, ok := legacy.(string); ok && strings.TrimSpace(text) != "" {
				data[target] = text
			}
		}
	}
	if value, exists, err := config.ReadSetting("session.extend_on_activity"); err == nil && exists {
		if enabled, ok := value.(bool); ok {
			data["SessionExtendOnActivity"] = enabled
		}
	} else if legacy, legacyExists, legacyErr := config.ReadSetting("server.auth.session.extend_on_activity"); legacyErr == nil && legacyExists {
		if enabled, ok := legacy.(bool); ok {
			data["SessionExtendOnActivity"] = enabled
		}
	}
	if value, exists, err := config.ReadSetting("security.mfa.enabled"); err == nil && exists {
		if enabled, ok := value.(bool); ok {
			data["MFAEnabled"] = enabled
		}
	}
	if value, exists, err := config.ReadSetting("security.mfa.methods"); err == nil && exists {
		setMFAMethods(data, value)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_auth_settings.tmpl", AdminTemplateData(r, data))
}

func setMFAMethods(data map[string]interface{}, value interface{}) {
	var methods []string
	switch items := value.(type) {
	case []string:
		methods = append(methods, items...)
	case []interface{}:
		for _, item := range items {
			if name, ok := item.(string); ok {
				methods = append(methods, name)
			}
		}
	}
	if len(methods) == 0 {
		return
	}
	data["MFAMethods"] = methods
	data["MFATOTPEnabled"] = containsString(methods, "totp")
	data["MFAPasskeysEnabled"] = containsString(methods, "passkeys")
}

func adminMFASettings() (bool, map[string]bool) {
	required := false
	if value, exists, err := config.ReadSetting("security.mfa.enabled"); err == nil && exists {
		required, _ = value.(bool)
	}
	methods := []string{"totp"}
	if value, exists, err := config.ReadSetting("security.mfa.methods"); err == nil && exists {
		var configured []string
		switch items := value.(type) {
		case []string:
			configured = items
		case []interface{}:
			for _, item := range items {
				if method, ok := item.(string); ok {
					configured = append(configured, method)
				}
			}
		}
		if len(configured) > 0 {
			methods = configured
		}
	}
	allowed := make(map[string]bool, len(methods))
	for _, method := range methods {
		if method == "totp" || method == "passkeys" {
			allowed[method] = true
		}
	}
	return required, allowed
}

// UpdateAuthSettings updates authentication settings in server.yml
func (h *AdminAuthSettingsHandler) UpdateAuthSettings(w http.ResponseWriter, r *http.Request) {
	passwordPolicyUpdates := map[string]interface{}{}
	var req route.AdminAuthSettingsUpdateRequest

	if wantsFormSubmission(r) {
		if err := r.ParseForm(); err != nil {
			h.renderAuthSettings(w, r, http.StatusBadRequest, "errors.invalid_request")
			return
		}
		req.OIDCEnabled = r.PostForm.Get("oidc_enabled") != ""
		req.LDAPEnabled = r.PostForm.Get("ldap_enabled") != ""
		req.LDAPServer = r.PostForm.Get("ldap_server")
		req.LDAPBindDN = r.PostForm.Get("ldap_bind_dn")
		req.LDAPBindPassword = r.PostForm.Get("ldap_bind_password")
		req.LDAPBaseDN = r.PostForm.Get("ldap_base_dn")
		req.LDAPUserFilter = r.PostForm.Get("ldap_user_filter")
		req.TOTPEnabled = r.PostForm.Get("totp_enabled") != ""
		req.TOTPIssuer = r.PostForm.Get("totp_issuer")
		req.PasskeysEnabled = r.PostForm.Get("passkeys_enabled") != ""
		req.PasskeysRPID = r.PostForm.Get("passkeys_rp_id")
		req.PasskeysRPName = r.PostForm.Get("passkeys_rp_name")
		req.AdminIdleTimeout = strings.TrimSpace(r.PostForm.Get("session.admin.idle_timeout"))
		req.UserIdleTimeout = strings.TrimSpace(r.PostForm.Get("session.user.idle_timeout"))
		if req.AdminIdleTimeout == "" {
			req.AdminIdleTimeout = "24h"
		}
		if req.UserIdleTimeout == "" {
			req.UserIdleTimeout = "24h"
		}
		extendOnActivity := formCheckboxValue(r, "session.extend_on_activity")
		req.SessionExtendOnActivity = &extendOnActivity
		mfaEnabled := formCheckboxValue(r, "security.mfa.enabled")
		req.MFAEnabled = &mfaEnabled
		req.MFAMethods = make([]string, 0, len(r.PostForm["security.mfa.methods"]))
		for _, method := range r.PostForm["security.mfa.methods"] {
			if method = strings.TrimSpace(method); method != "" {
				req.MFAMethods = append(req.MFAMethods, method)
			}
		}
		if _, supplied := r.PostForm["security.mfa.methods"]; !supplied {
			req.MFAMethods = []string{"totp"}
		}
		for _, value := range []string{req.AdminIdleTimeout, req.UserIdleTimeout} {
			duration, err := config.ParseDuration(value)
			if err != nil || duration <= 0 {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
		}
		validMethods := map[string]bool{"totp": true, "passkeys": true}
		seenMethods := map[string]bool{}
		for _, method := range req.MFAMethods {
			method = strings.TrimSpace(method)
			if !validMethods[method] || seenMethods[method] {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			seenMethods[method] = true
		}
		if len(req.MFAMethods) == 0 {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		policyFields := []struct {
			key string
			min int
			max int
		}{
			{"security.password.min_length", 8, 256},
			{"security.password.max_age_days", 0, 3650},
			{"security.password.history_count", 0, 100},
		}
		for _, field := range policyFields {
			value, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get(field.key)))
			if err != nil || value < field.min || value > field.max {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			passwordPolicyUpdates[field.key] = value
		}
		for _, key := range []string{"security.password.require_uppercase", "security.password.require_lowercase", "security.password.require_number", "security.password.require_special"} {
			passwordPolicyUpdates[key] = formCheckboxValue(r, key)
		}
		if err := validatePasswordPolicyCompliance(passwordPolicyUpdates); err != nil {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		var err error
		req.LDAPPort, err = parseAuthFormInt(r.PostForm.Get("ldap_port"), 389)
		if err == nil {
			req.TOTPDigits, err = parseAuthFormInt(r.PostForm.Get("totp_digits"), 6)
		}
		if err == nil {
			req.TOTPPeriod, err = parseAuthFormInt(r.PostForm.Get("totp_period"), 30)
		}
		if err != nil || req.LDAPPort < 1 || req.LDAPPort > 65535 || req.TOTPDigits < 6 || req.TOTPDigits > 8 || req.TOTPPeriod < 15 || req.TOTPPeriod > 120 {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		req.OIDCProviders = make([]OIDCProvider, 0, len(r.PostForm["oidc_provider_name"]))
		req.SAMLEnabled = r.PostForm.Get("saml_enabled") != ""
		removeSAML := make(map[string]bool)
		for _, name := range r.PostForm["saml_provider_remove"] {
			removeSAML[name] = true
		}
		for i, name := range r.PostForm["saml_provider_name"] {
			autoRegister := false
			for _, selected := range r.PostForm["saml_provider_auto_register"] {
				if selected == name {
					autoRegister = true
				}
			}
			if name == "" {
				for _, selected := range r.PostForm["saml_provider_auto_register"] {
					if selected == "true" {
						autoRegister = true
					}
				}
			}
			certPath := strings.TrimSpace(formValueAt(r, "saml_provider_certificate_path", i))
			keyPath := strings.TrimSpace(formValueAt(r, "saml_provider_private_key_path", i))
			allowCustom := formCheckboxHasValue(r, "saml_provider_allow_custom_on_first_login", strings.TrimSpace(name), strings.TrimSpace(name) == "")
			usernameMode := strings.TrimSpace(formValueAt(r, "saml_provider_username_resolution_mode", i))
			if usernameMode == "" {
				usernameMode = "prompt_on_first_login"
			}
			if usernameMode != "prompt_on_first_login" && usernameMode != "reject_if_conflict" {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			p := service.SAMLProviderConfig{Name: strings.ToLower(strings.TrimSpace(name)), DisplayName: strings.TrimSpace(formValueAt(r, "saml_provider_display_name", i)), Enabled: formCheckboxHasValue(r, "saml_provider_enabled", strings.TrimSpace(name), strings.TrimSpace(name) == ""), IDPMetadataURL: strings.TrimSpace(formValueAt(r, "saml_provider_metadata_url", i)), SPEntityID: strings.TrimSpace(formValueAt(r, "saml_provider_entity_id", i)), ACSURL: strings.TrimSpace(formValueAt(r, "saml_provider_acs_url", i)), SPCertPath: certPath, SPKeyPath: keyPath, AutoRegister: autoRegister, AutoGenerateCert: certPath == "" && keyPath == "", WantAssertionsSigned: true, SignRequests: true, AttributeMapping: service.SAMLAttributeMap{Username: strings.TrimSpace(formValueAt(r, "saml_provider_username_attribute", i)), Email: strings.TrimSpace(formValueAt(r, "saml_provider_email_attribute", i)), Name: strings.TrimSpace(formValueAt(r, "saml_provider_name_attribute", i)), Groups: strings.TrimSpace(formValueAt(r, "saml_provider_groups_attribute", i)), ExternalID: strings.TrimSpace(formValueAt(r, "saml_provider_external_id_attribute", i))}, UsernameResolution: service.SAMLUsernameConfig{Mode: usernameMode, AllowCustomOnFirstLogin: &allowCustom}}
			p.AdminGroups = splitAuthList(formValueAt(r, "saml_provider_admin_groups", i))
			p.RoleMapping = map[string][]string{"admin": splitAuthList(formValueAt(r, "saml_provider_role_admin", i)), "moderator": splitAuthList(formValueAt(r, "saml_provider_role_moderator", i)), "user": splitAuthList(formValueAt(r, "saml_provider_role_user", i))}
			if removeSAML[p.Name] {
				continue
			}
			if p.Name == "" && p.IDPMetadataURL == "" && p.SPEntityID == "" && p.ACSURL == "" {
				continue
			}
			if p.Name == "" || p.IDPMetadataURL == "" || !validOIDCProviderName(p.Name) || !validSAMLMetadataURL(p.IDPMetadataURL) || len(p.IDPMetadataURL) > 2048 || len(p.SPEntityID) > 2048 || len(p.ACSURL) > 2048 || (p.SPEntityID != "" && !validProviderURL(p.SPEntityID)) || (p.ACSURL != "" && !validProviderURL(p.ACSURL)) || ((p.SPCertPath == "") != (p.SPKeyPath == "")) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			req.SAMLProviders = append(req.SAMLProviders, p)
		}
		remove := make(map[string]bool)
		for _, name := range r.PostForm["oidc_provider_remove"] {
			remove[name] = true
		}
		for i, name := range r.PostForm["oidc_provider_name"] {
			provider := OIDCProvider{Name: name}
			provider.ClientID = formValueAt(r, "oidc_provider_client_id", i)
			provider.ClientSecret = formValueAt(r, "oidc_provider_client_secret", i)
			provider.IssuerURL = formValueAt(r, "oidc_provider_issuer_url", i)
			provider.RedirectURL = formValueAt(r, "oidc_provider_redirect_url", i)
			provider.Enabled = formCheckboxHasValue(r, "oidc_provider_enabled", strings.TrimSpace(name), strings.TrimSpace(name) == "")
			if name == "" {
				provider.Enabled = true
			}
			provider.Scopes = strings.Fields(formValueAt(r, "oidc_provider_scopes", i))
			provider.AutoRegister = formCheckboxHasValue(r, "oidc_provider_auto_register", strings.TrimSpace(name), false)
			provider.ClaimsMapping = service.OIDCClaimsMapping{Username: formValueAt(r, "oidc_provider_claim_username", i), Email: formValueAt(r, "oidc_provider_claim_email", i), Name: formValueAt(r, "oidc_provider_claim_name", i), Groups: formValueAt(r, "oidc_provider_claim_groups", i)}
			provider.AdminGroups = splitAuthList(formValueAt(r, "oidc_provider_admin_groups", i))
			provider.RoleMapping = map[string][]string{"admin": splitAuthList(formValueAt(r, "oidc_provider_role_admin", i)), "moderator": splitAuthList(formValueAt(r, "oidc_provider_role_moderator", i)), "user": splitAuthList(formValueAt(r, "oidc_provider_role_user", i))}
			usernameMode := strings.TrimSpace(formValueAt(r, "oidc_provider_username_resolution_mode", i))
			if usernameMode == "" {
				usernameMode = "prompt_on_first_login"
			}
			if usernameMode != "prompt_on_first_login" && usernameMode != "reject_if_conflict" {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			allowCustom := formCheckboxHasValue(r, "oidc_provider_allow_custom_on_first_login", strings.TrimSpace(name), strings.TrimSpace(name) == "")
			provider.UsernameResolution = service.OIDCUsernameResolution{Mode: usernameMode, AllowCustomOnFirstLogin: &allowCustom}
			provider.PKCE, provider.UseState, provider.UseNonce = true, true, true
			provider.DiscoveryCacheTTL = strings.TrimSpace(formValueAt(r, "oidc_provider_discovery_cache_ttl", i))
			if provider.DiscoveryCacheTTL == "" {
				provider.DiscoveryCacheTTL = "1h"
			}
			provider.ClockSkew = strings.TrimSpace(formValueAt(r, "oidc_provider_clock_skew", i))
			if provider.ClockSkew == "" {
				provider.ClockSkew = "2m"
			}
			provider.TokenRefreshInterval = strings.TrimSpace(formValueAt(r, "oidc_provider_token_refresh_interval", i))
			if provider.TokenRefreshInterval == "" {
				provider.TokenRefreshInterval = "15m"
			}
			provider.RPInitiatedLogout = boolPtr(formCheckboxHasValue(r, "oidc_provider_rp_initiated_logout", strings.TrimSpace(name), true))
			provider.BackchannelLogout = formCheckboxHasValue(r, "oidc_provider_backchannel_logout", strings.TrimSpace(name), false)
			provider.RevokeSessionsOnDelete = boolPtr(formCheckboxHasValue(r, "oidc_provider_revoke_sessions_on_delete", strings.TrimSpace(name), true))
			if remove[name] {
				continue
			}
			if provider.Name == "" && provider.ClientID == "" && provider.IssuerURL == "" && provider.RedirectURL == "" {
				continue
			}
			if provider.Name == "" || provider.ClientID == "" || provider.IssuerURL == "" || provider.RedirectURL == "" {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			req.OIDCProviders = append(req.OIDCProviders, provider)
		}
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	if req.MFAEnabled != nil && !h.validateAdminMFAEnable(w, r, *req.MFAEnabled, req.MFAMethods) {
		return
	}
	for _, value := range []string{req.AdminIdleTimeout, req.UserIdleTimeout} {
		if value == "" {
			continue
		}
		duration, err := config.ParseDuration(value)
		if err != nil || duration <= 0 {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			} else {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "session.idle_timeout", "rule": "positive_duration"})
			}
			return
		}
	}
	if req.MFAMethods != nil {
		validMethods := map[string]bool{"totp": true, "passkeys": true}
		seenMethods := map[string]bool{}
		for _, method := range req.MFAMethods {
			if !validMethods[method] || seenMethods[method] {
				if wantsFormSubmission(r) {
					h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				} else {
					RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "security.mfa.methods", "rule": "supported_value"})
				}
				return
			}
			seenMethods[method] = true
		}
		if len(req.MFAMethods) == 0 {
			RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.validation_failed"), map[string]interface{}{"field": "security.mfa.methods", "rule": "required"})
			return
		}
	}
	if !wantsFormSubmission(r) && req.SAMLProviders == nil {
		currentSAML := readAuthSettings(h.ConfigPath)
		req.SAMLProviders = currentSAML.SAMLProviders
		req.SAMLEnabled = currentSAML.SAMLEnabled
	}
	if len(req.SAMLProviders) > 20 {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	existingSAMLProviders := make(map[string]service.SAMLProviderConfig)
	for _, provider := range readAuthSettings(h.ConfigPath).SAMLProviders {
		existingSAMLProviders[provider.Name] = provider
	}
	seenSAML := make(map[string]bool)
	for i := range req.SAMLProviders {
		p := &req.SAMLProviders[i]
		p.Name = strings.ToLower(strings.TrimSpace(p.Name))
		preserveSAMLRotationState(existingSAMLProviders[p.Name], p)
		if !validOIDCProviderName(p.Name) || seenSAML[p.Name] || len(p.IDPMetadataURL) > 2048 || !validSAMLMetadataURL(p.IDPMetadataURL) || ((p.SPCertPath == "") != (p.SPKeyPath == "")) {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
			return
		}
		if p.SPCertPath != "" {
			if _, _, err := service.LoadSAMLSPKeyPairFiles(p.SPCertPath, p.SPKeyPath); err != nil {
				if wantsFormSubmission(r) {
					h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
					return
				}
				writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
				return
			}
			p.AutoGenerateCert = false
		}
		seenSAML[p.Name] = true
	}
	for _, p := range req.SAMLProviders {
		if !req.SAMLEnabled || !p.AutoGenerateCert || p.SPCertPath != "" {
			continue
		}
		if err := service.EnsureSAMLSPKeyPair(p.Name, p.CertExpiryDays); err != nil {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
			return
		}
	}

	providerCount := 0
	for _, provider := range req.OIDCProviders {
		if strings.TrimSpace(provider.Name) != "" || strings.TrimSpace(provider.ClientID) != "" || strings.TrimSpace(provider.ClientSecret) != "" || strings.TrimSpace(provider.IssuerURL) != "" || strings.TrimSpace(provider.RedirectURL) != "" {
			providerCount++
		}
	}
	if providerCount > 20 {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	current := readAuthSettings(h.ConfigPath)
	currentProviders := make(map[string]OIDCProvider, len(current.OIDCProviders))
	for _, provider := range current.OIDCProviders {
		currentProviders[provider.Name] = provider
	}
	secretWrites := make(map[string]string)
	seenProviderNames := make(map[string]bool, len(req.OIDCProviders))
	providers := make([]OIDCProvider, 0, len(req.OIDCProviders))
	for i := range req.OIDCProviders {
		provider := &req.OIDCProviders[i]
		provider.Name = strings.ToLower(strings.TrimSpace(provider.Name))
		provider.ClientID = strings.TrimSpace(provider.ClientID)
		provider.IssuerURL = strings.TrimSpace(provider.IssuerURL)
		provider.RedirectURL = strings.TrimSpace(provider.RedirectURL)
		if provider.Name == "" && provider.ClientID == "" && provider.IssuerURL == "" && provider.RedirectURL == "" && provider.ClientSecret == "" {
			continue
		}
		if !validOIDCProviderName(provider.Name) || seenProviderNames[provider.Name] || provider.ClientID == "" || len(provider.ClientID) > 512 || len(provider.IssuerURL) > 2048 || len(provider.RedirectURL) > 2048 || !validProviderURL(provider.IssuerURL) || !validProviderURL(provider.RedirectURL) {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
			return
		}
		seenProviderNames[provider.Name] = true
		secretKey := "server.auth.oidc.providers." + provider.Name + ".client_secret"
		secret := provider.ClientSecret
		if len(secret) > 4096 {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
			return
		}
		if secret == "" {
			var err error
			secret, err = config.ReadSecret(secretKey)
			if err != nil {
				if wantsFormSubmission(r) {
					h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
					return
				}
				writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
				return
			}
		}
		if secret == "" {
			secret = currentProviders[provider.Name].ClientSecret
		}
		if secret == "" {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
			return
		}
		secretWrites[secretKey] = secret
		provider.ClientSecret = ""
		providers = append(providers, *provider)
	}
	req.OIDCProviders = providers
	req.LDAPServer = strings.TrimSpace(req.LDAPServer)
	req.LDAPBindDN = strings.TrimSpace(req.LDAPBindDN)
	req.LDAPBaseDN = strings.TrimSpace(req.LDAPBaseDN)
	req.LDAPUserFilter = strings.TrimSpace(req.LDAPUserFilter)
	ldapSecret := strings.TrimSpace(req.LDAPBindPassword)
	if ldapSecret == "" {
		var err error
		ldapSecret, err = config.ReadSecret("server.auth.ldap.bind_password")
		if err != nil {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
			return
		}
	}
	if ldapSecret == "" {
		ldapSecret = current.LDAPBindPassword
	}
	if req.LDAPPort == 0 {
		req.LDAPPort = 389
	}
	if req.LDAPEnabled && (req.LDAPServer == "" || req.LDAPBaseDN == "" || req.LDAPBindDN == "" || ldapSecret == "") {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	if len(req.LDAPServer) > 255 || strings.ContainsAny(req.LDAPServer, " \t\r\n/") || len(req.LDAPBindDN) > 2048 || strings.ContainsAny(req.LDAPBindDN+req.LDAPBaseDN, "\r\n") || len(req.LDAPBaseDN) > 2048 || len(ldapSecret) > 4096 {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	if req.LDAPPort < 1 || req.LDAPPort > 65535 {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	if req.LDAPUserFilter == "" {
		req.LDAPUserFilter = "(uid=%s)"
	}
	filterRemainder := strings.Replace(req.LDAPUserFilter, "%s", "", 1)
	if len(req.LDAPUserFilter) > 512 || strings.ContainsAny(req.LDAPUserFilter, "\r\n") || strings.Count(req.LDAPUserFilter, "%s") != 1 || strings.Contains(filterRemainder, "%") {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusUnprocessableEntity, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": "VALIDATION_FAILED", "message": Translate(r, "errors.admin.auth_settings.invalid_request")})
		return
	}
	if ldapSecret != "" {
		secretWrites["server.auth.ldap.bind_password"] = ldapSecret
	}
	if err := validateAuthSettingsPath(h.ConfigPath); err != nil {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
		return
	}
	for key, value := range secretWrites {
		if err := config.WriteSecret(key, value); err != nil {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
			return
		}
	}

	updates := map[string]interface{}{
		"server.auth.saml.enabled":       req.SAMLEnabled,
		"server.auth.saml.providers":     req.SAMLProviders,
		"server.auth.oidc.enabled":       req.OIDCEnabled,
		"server.auth.oidc.providers":     req.OIDCProviders,
		"server.auth.ldap.enabled":       req.LDAPEnabled,
		"server.auth.ldap.server":        req.LDAPServer,
		"server.auth.ldap.port":          req.LDAPPort,
		"server.auth.ldap.bind_dn":       req.LDAPBindDN,
		"server.auth.ldap.bind_password": "",
		"server.auth.ldap.base_dn":       req.LDAPBaseDN,
		"server.auth.ldap.user_filter":   req.LDAPUserFilter,
		"server.auth.totp.enabled":       req.TOTPEnabled,
		"server.auth.totp.issuer":        req.TOTPIssuer,
		"server.auth.totp.digits":        req.TOTPDigits,
		"server.auth.totp.period":        req.TOTPPeriod,
		"server.auth.passkeys.enabled":   req.PasskeysEnabled,
		"server.auth.passkeys.rp_id":     req.PasskeysRPID,
		"server.auth.passkeys.rp_name":   req.PasskeysRPName,
	}
	if req.AdminIdleTimeout != "" {
		updates["session.admin.idle_timeout"] = req.AdminIdleTimeout
	}
	if req.UserIdleTimeout != "" {
		updates["session.user.idle_timeout"] = req.UserIdleTimeout
	}
	if req.SessionExtendOnActivity != nil {
		updates["session.extend_on_activity"] = *req.SessionExtendOnActivity
	}
	if req.MFAEnabled != nil {
		updates["security.mfa.enabled"] = *req.MFAEnabled
	}
	if req.MFAMethods != nil {
		updates["security.mfa.methods"] = req.MFAMethods
	}
	for key, value := range passwordPolicyUpdates {
		updates[key] = value
	}

	delete(updates, "server.auth.ldap.bind_password")
	for key, value := range updates {
		if err := config.WriteSetting(key, value); err != nil {
			if wantsFormSubmission(r) {
				h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
			return
		}
	}
	if len(passwordPolicyUpdates) > 0 {
		logSecurityAudit(r, "security.password_policy_changed", "password_policy", fmt.Sprintf("fields=%s", strings.Join(sortedMapKeys(passwordPolicyUpdates), ",")))
	}
	settingsModel := &models.SettingsModel{Store: database.GetServerStore()}
	settingsErr := settingsModel.SetBool("server.auth.saml.enabled", req.SAMLEnabled)
	if settingsErr == nil {
		settingsErr = settingsModel.SetJSON("server.auth.saml.providers", req.SAMLProviders)
	}
	if settingsErr != nil {
		if wantsFormSubmission(r) {
			h.renderAuthSettings(w, r, http.StatusInternalServerError, "flash.settings_save_failed")
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": "INTERNAL_ERROR", "message": Translate(r, "errors.admin.auth_settings.failed_to_update_settings")})
		return
	}

	if wantsFormSubmission(r) {
		redirectAdminForm(w, r, adminPagePath(r, "/security/auth"), "flash.settings_saved", "flash.settings_save_failed", nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{}})
}

func validOIDCProviderName(name string) bool {
	if len(name) < 1 || len(name) > 48 || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, char := range name {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9', char == '-', char == '_':
		default:
			return false
		}
	}
	return true
}

func validProviderURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Host != "" && parsed.User == nil && parsed.Fragment == "" && (parsed.Scheme == "https" || parsed.Scheme == "http")
}

func validSAMLMetadataURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host != "" && parsed.User == nil && parsed.Fragment == ""
}

func validateAuthSettingsPath(path string) error {
	if path == "" {
		return fmt.Errorf("authentication configuration path is not set")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read authentication configuration: %w", err)
	}
	var root map[string]interface{}
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("parse authentication configuration: %w", err)
	}
	return nil
}

type OIDCProvider = route.OIDCProvider

type oidcProviderForm struct {
	route.OIDCProvider
	AdminGroupsCSV                string
	ScopesText                    string
	RoleAdminCSV                  string
	RoleModeratorCSV              string
	RoleUserCSV                   string
	AllowCustomOnFirstLogin       bool
	RPInitiatedLogoutEnabled      bool
	BackchannelLogoutEnabled      bool
	RevokeSessionsOnDeleteEnabled bool
}

func makeOIDCProviderForm(provider route.OIDCProvider) oidcProviderForm {
	if provider.Name == "" {
		provider.Enabled = true
	}
	if provider.ClaimsMapping.Username == "" {
		provider.ClaimsMapping.Username = "preferred_username"
	}
	if provider.ClaimsMapping.Email == "" {
		provider.ClaimsMapping.Email = "email"
	}
	if provider.ClaimsMapping.Name == "" {
		provider.ClaimsMapping.Name = "name"
	}
	if provider.ClaimsMapping.Groups == "" {
		provider.ClaimsMapping.Groups = "groups"
	}
	if provider.UsernameResolution.Mode == "" {
		provider.UsernameResolution.Mode = "prompt_on_first_login"
	}
	allowCustom := true
	if provider.UsernameResolution.AllowCustomOnFirstLogin != nil {
		allowCustom = *provider.UsernameResolution.AllowCustomOnFirstLogin
	}
	provider.UsernameResolution.AllowCustomOnFirstLogin = &allowCustom
	if provider.DiscoveryCacheTTL == "" {
		provider.DiscoveryCacheTTL = "1h"
	}
	if provider.ClockSkew == "" {
		provider.ClockSkew = "2m"
	}
	if provider.TokenRefreshInterval == "" {
		provider.TokenRefreshInterval = "15m"
	}
	if provider.RPInitiatedLogout == nil {
		enabled := true
		provider.RPInitiatedLogout = &enabled
	}
	if provider.RevokeSessionsOnDelete == nil {
		enabled := true
		provider.RevokeSessionsOnDelete = &enabled
	}
	provider.PKCE, provider.UseState, provider.UseNonce = true, true, true
	return oidcProviderForm{
		OIDCProvider:                  provider,
		AdminGroupsCSV:                strings.Join(provider.AdminGroups, ", "),
		ScopesText:                    strings.Join(provider.Scopes, " "),
		RoleAdminCSV:                  strings.Join(provider.RoleMapping["admin"], ", "),
		RoleModeratorCSV:              strings.Join(provider.RoleMapping["moderator"], ", "),
		RoleUserCSV:                   strings.Join(provider.RoleMapping["user"], ", "),
		AllowCustomOnFirstLogin:       allowCustom,
		RPInitiatedLogoutEnabled:      provider.RPInitiatedLogout != nil && *provider.RPInitiatedLogout,
		BackchannelLogoutEnabled:      provider.BackchannelLogout,
		RevokeSessionsOnDeleteEnabled: provider.RevokeSessionsOnDelete != nil && *provider.RevokeSessionsOnDelete,
	}
}

type samlProviderForm struct {
	service.SAMLProviderConfig
	AdminGroupsCSV          string
	RoleAdminCSV            string
	RoleModeratorCSV        string
	RoleUserCSV             string
	CertificateFingerprint  string
	CertificateExpiry       string
	AllowCustomOnFirstLogin bool
}

func makeSAMLProviderForm(provider service.SAMLProviderConfig) samlProviderForm {
	if provider.Name == "" {
		provider.Enabled = true
	}
	if provider.UsernameResolution.Mode == "" {
		provider.UsernameResolution.Mode = "prompt_on_first_login"
	}
	allowCustom := true
	if provider.UsernameResolution.AllowCustomOnFirstLogin != nil {
		allowCustom = *provider.UsernameResolution.AllowCustomOnFirstLogin
	}
	provider.UsernameResolution.AllowCustomOnFirstLogin = &allowCustom
	return samlProviderForm{SAMLProviderConfig: provider, AdminGroupsCSV: strings.Join(provider.AdminGroups, ", "), RoleAdminCSV: strings.Join(provider.RoleMapping["admin"], ", "), RoleModeratorCSV: strings.Join(provider.RoleMapping["moderator"], ", "), RoleUserCSV: strings.Join(provider.RoleMapping["user"], ", "), AllowCustomOnFirstLogin: allowCustom}
}

type authSettingsPageConfig struct {
	OIDCEnabled      bool                         `yaml:"-"`
	OIDCProviders    []OIDCProvider               `yaml:"-"`
	SAMLEnabled      bool                         `yaml:"-"`
	SAMLProviders    []service.SAMLProviderConfig `yaml:"-"`
	LDAPEnabled      bool                         `yaml:"-"`
	LDAPServer       string                       `yaml:"-"`
	LDAPPort         int                          `yaml:"-"`
	LDAPBindDN       string                       `yaml:"-"`
	LDAPBindPassword string                       `yaml:"-"`
	LDAPBaseDN       string                       `yaml:"-"`
	LDAPUserFilter   string                       `yaml:"-"`
	TOTPEnabled      bool                         `yaml:"-"`
	TOTPIssuer       string                       `yaml:"-"`
	TOTPDigits       int                          `yaml:"-"`
	TOTPPeriod       int                          `yaml:"-"`
	PasskeysEnabled  bool                         `yaml:"-"`
	PasskeysRPID     string                       `yaml:"-"`
	PasskeysRPName   string                       `yaml:"-"`
}

func readAuthSettings(path string) authSettingsPageConfig {
	defaults := authSettingsPageConfig{LDAPPort: 389, LDAPUserFilter: "(uid=%s)", TOTPIssuer: "Weather", TOTPDigits: 6, TOTPPeriod: 30, PasskeysRPName: "Weather"}
	if path == "" {
		return defaults
	}
	if _, err := os.Stat(path); err != nil {
		return defaults
	}
	load := func(key string, target any) {
		value, exists, err := config.ReadSetting(key)
		if err != nil || !exists {
			return
		}
		encoded, err := json.Marshal(value)
		if err == nil {
			_ = json.Unmarshal(encoded, target)
		}
	}
	load("server.auth.oidc.enabled", &defaults.OIDCEnabled)
	load("server.auth.oidc.providers", &defaults.OIDCProviders)
	load("server.auth.saml.enabled", &defaults.SAMLEnabled)
	load("server.auth.saml.providers", &defaults.SAMLProviders)
	load("server.auth.ldap.enabled", &defaults.LDAPEnabled)
	load("server.auth.ldap.server", &defaults.LDAPServer)
	load("server.auth.ldap.port", &defaults.LDAPPort)
	load("server.auth.ldap.bind_dn", &defaults.LDAPBindDN)
	load("server.auth.ldap.bind_password", &defaults.LDAPBindPassword)
	load("server.auth.ldap.base_dn", &defaults.LDAPBaseDN)
	load("server.auth.ldap.user_filter", &defaults.LDAPUserFilter)
	load("server.auth.totp.enabled", &defaults.TOTPEnabled)
	load("server.auth.totp.issuer", &defaults.TOTPIssuer)
	load("server.auth.totp.digits", &defaults.TOTPDigits)
	load("server.auth.totp.period", &defaults.TOTPPeriod)
	load("server.auth.passkeys.enabled", &defaults.PasskeysEnabled)
	load("server.auth.passkeys.rp_id", &defaults.PasskeysRPID)
	load("server.auth.passkeys.rp_name", &defaults.PasskeysRPName)
	return defaults
}

func parseAuthFormInt(value string, fallback int) (int, error) {
	if value == "" {
		return fallback, nil
	}
	return strconv.Atoi(value)
}

func formValueAt(r *http.Request, key string, index int) string {
	values := r.PostForm[key]
	if index >= len(values) {
		return ""
	}
	return values[index]
}

func formCheckboxHasValue(r *http.Request, key, value string, defaultValue bool) bool {
	if value == "" {
		return defaultValue
	}
	for _, submitted := range r.PostForm[key] {
		if strings.TrimSpace(submitted) == value || strings.EqualFold(strings.TrimSpace(submitted), "true") || strings.TrimSpace(submitted) == "1" {
			return true
		}
	}
	return false
}

func boolPtr(value bool) *bool { return &value }

func splitAuthList(value string) []string {
	items := strings.Split(value, ",")
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}
