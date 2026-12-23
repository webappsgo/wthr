// Package handler provides OIDC authentication handlers per AI.md requirements.
package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// OIDCAuthHandler handles OIDC-based authentication per AI.md requirements.
type OIDCAuthHandler struct {
	DB              *database.Store
	OIDCService     *service.OIDCService
	Cache           *service.CacheManager
	SAML            *SAMLAuthHandler
	pendingMu       sync.Mutex
	pending         map[string]pendingOIDCIdentity
	apiRequests     map[string]*oidcAPIRequest
	apiStates       map[string]string
	backchannelMu   sync.Mutex
	backchannelJTIs map[string]time.Time
}

type pendingOIDCIdentity struct {
	provider            string
	identityKind        string
	externalID          string
	ldapDN              string
	issuer              string
	claims              service.OIDCClaims
	expires             time.Time
	apiRequestID        string
	admin               bool
	groups              []string
	usernameMode        string
	allowCustomUsername bool
	suggestedUsername   string
	role                string
	usernameBlocked     bool
}

type oidcAPIRequest struct {
	requestID     string
	provider      string
	state         string
	verifier      string
	nonce         string
	code          string
	presentedCode string
	sessionID     string
	twoFactor     bool
	failed        bool
	expires       time.Time
}

type oidcAPIModeKey struct{}

const (
	oidcStateCookiePrefix = "oidc_state_"
	oidcPKCECookiePrefix  = "oidc_pkce_"
	oidcNonceCookiePrefix = "oidc_nonce_"
	oidcCookieMaxAge      = 600 // 10 minutes — enough to complete the OIDC round-trip
	oidcPendingCookie     = "oidc_pending"
)

// StartLogin initiates the OIDC authorization code flow.
//
// @Summary Start OIDC login
// @Tags auth
// @Produce html
// @Param provider path string true "OIDC provider name"
// @Success 302 {string} string "Redirect to OIDC provider"
// @Failure 400 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /server/auth/oidc/{provider} [get]
// StartAPILogin starts a browser-based OIDC flow for a native API client.
//
// @Summary Start native OIDC login
// @Tags auth
// @Produce json
// @Param provider path string true "OIDC provider name"
// @Success 200 {object} map[string]string "Redirect URL and one-time request ID"
// @Failure 400 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /api/{api_version}/server/auth/oidc/{provider} [get]
func (h *OIDCAuthHandler) StartAPILogin(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(context.WithValue(r.Context(), oidcAPIModeKey{}, true))
	h.StartLogin(w, r)
}

func (h *OIDCAuthHandler) StartLogin(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")

	if !h.OIDCService.Enabled() {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusServiceUnavailable, "MAINTENANCE", Translate(r, "errors.service_unavailable"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "oidc.login_heading"),
			"provider": provider,
			"error":    Translate(r, "errors.server.oidc_authentication_is_not_enabled"),
		}))
		return
	}

	providerConfig, err := h.OIDCService.GetProviderConfig(provider)
	if err != nil {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "oidc.login_heading"),
			"provider": provider,
			"error":    Translate(r, "errors.server.unknown_oidc_provider"),
		}))
		return
	}
	if !providerConfig.Enabled {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		http.NotFound(w, r)
		return
	}

	state, err := service.GenerateState()
	if err != nil {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusInternalServerError, "SERVER_ERROR", Translate(r, "errors.common.internal_error"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "oidc.login_heading"),
			"provider": provider,
			"error":    Translate(r, "errors.server.failed_to_generate_state"),
		}))
		return
	}

	codeVerifier, err := service.GenerateCodeVerifier()
	if err != nil {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusInternalServerError, "SERVER_ERROR", Translate(r, "errors.common.internal_error"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "oidc.login_heading"),
			"provider": provider,
			"error":    Translate(r, "errors.server.failed_to_generate_pkce_verifier"),
		}))
		return
	}
	nonce, err := service.GenerateState()
	if err != nil {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusInternalServerError, "SERVER_ERROR", Translate(r, "errors.common.internal_error"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "oidc.login_heading"), "provider": provider, "error": Translate(r, "errors.server.failed_to_generate_nonce")}))
		return
	}

	redirectURL := buildOIDCCallbackURL(r, provider)
	authURL, err := h.OIDCService.AuthURL(r.Context(), provider, redirectURL, state, codeVerifier, nonce)
	if err != nil {
		if isOIDCAPIMode(r) {
			RespondError(w, r, http.StatusServiceUnavailable, "MAINTENANCE", Translate(r, "errors.service_unavailable"))
			return
		}
		middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "page/oidc_redirect.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "oidc.login_heading"),
			"provider": provider,
			"error":    Translate(r, "errors.server.failed_to_connect_to_identity_provider_please_try_ag"),
		}))
		return
	}

	if isOIDCAPIMode(r) {
		requestID, err := generateOIDCAPIRequestID()
		if err != nil {
			RespondError(w, r, http.StatusInternalServerError, "SERVER_ERROR", Translate(r, "errors.common.internal_error"))
			return
		}
		if err := h.storeOIDCAPIRequest(requestID, provider, state, codeVerifier, nonce, time.Now().Add(5*time.Minute)); err != nil {
			RespondError(w, r, http.StatusServiceUnavailable, "MAINTENANCE", Translate(r, "errors.service_unavailable"))
			return
		}
		writeAuthJSON(w, http.StatusOK, route.OIDCLoginStartResponse{RedirectURL: authURL, RequestID: requestID})
		return
	}

	secure := r.TLS != nil
	http.SetCookie(w, &http.Cookie{Name: oidcStateCookiePrefix + provider, Value: state, MaxAge: oidcCookieMaxAge, Path: "/", Secure: secure, HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: oidcPKCECookiePrefix + provider, Value: codeVerifier, MaxAge: oidcCookieMaxAge, Path: "/", Secure: secure, HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: oidcNonceCookiePrefix + provider, Value: nonce, MaxAge: oidcCookieMaxAge, Path: "/", Secure: secure, HttpOnly: true})

	http.Redirect(w, r, authURL, http.StatusFound)
}

func isOIDCAPIMode(r *http.Request) bool {
	mode, _ := r.Context().Value(oidcAPIModeKey{}).(bool)
	return mode
}

func generateOIDCAPIRequestID() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return hex.EncodeToString(secret), nil
}

func (h *OIDCAuthHandler) storeOIDCAPIRequest(requestID, provider, state, verifier, nonce string, expires time.Time) error {
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	now := time.Now()
	for id, request := range h.apiRequests {
		if now.After(request.expires) {
			delete(h.apiRequests, id)
			delete(h.apiStates, request.state)
		}
	}
	if len(h.apiRequests) >= 10000 {
		return fmt.Errorf("OIDC API transaction capacity reached")
	}
	if h.apiRequests == nil {
		h.apiRequests = make(map[string]*oidcAPIRequest)
		h.apiStates = make(map[string]string)
	}
	if _, exists := h.apiRequests[requestID]; exists {
		return fmt.Errorf("duplicate OIDC API request ID")
	}
	request := &oidcAPIRequest{requestID: requestID, provider: provider, state: state, verifier: verifier, nonce: nonce, expires: expires}
	h.apiRequests[requestID] = request
	h.apiStates[state] = requestID
	return nil
}

func (h *OIDCAuthHandler) oidcAPIRequestForState(state, provider string) *oidcAPIRequest {
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	requestID := h.apiStates[state]
	request := h.apiRequests[requestID]
	if request == nil || request.provider != provider || time.Now().After(request.expires) {
		delete(h.apiStates, state)
		delete(h.apiRequests, requestID)
		return nil
	}
	delete(h.apiStates, state)
	return request
}

func (h *OIDCAuthHandler) failOIDCAPIRequest(request *oidcAPIRequest) {
	if request == nil {
		return
	}
	h.pendingMu.Lock()
	request.failed = true
	delete(h.apiStates, request.state)
	h.pendingMu.Unlock()
}

func (h *OIDCAuthHandler) completeOIDCAPIRequest(requestID, sessionID string, twoFactor bool) (string, bool) {
	code, err := generateOIDCAPIRequestID()
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	request := h.apiRequests[requestID]
	if request == nil || time.Now().After(request.expires) {
		return "", false
	}
	delete(h.apiStates, request.state)
	if err != nil {
		request.failed = true
		return "", false
	}
	if request.presentedCode != "" && request.presentedCode != code {
		request.failed = true
		return "", false
	}
	request.code = code
	request.sessionID = sessionID
	request.twoFactor = twoFactor
	return code, true
}

func renderOIDCAPIReturn(w http.ResponseWriter, r *http.Request, provider, requestID, code string) {
	middleware.RenderHTML(w, r, http.StatusOK, "page/saml_api_complete.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title": Translate(r, "auth.saml.api_complete_title"), "provider": provider, "RequestID": requestID, "Code": code,
	}))
}

func (h *OIDCAuthHandler) handleOIDCAdminIdentity(w http.ResponseWriter, r *http.Request, provider string, cfg *service.OIDCProviderConfig, claims *service.OIDCClaims, apiRequest *oidcAPIRequest) bool {
	usersDB := database.GetUsersStore()
	var adminID int64
	err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT admin_id FROM admin_external_mappings WHERE provider_type='oidc' AND provider_name=? AND external_id=?`, provider, claims.Sub).Scan(&adminID)
	if err == sql.ErrNoRows {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM admins WHERE source=? AND external_id=?`, "oidc:"+provider, claims.Sub).Scan(&adminID)
	}
	if err == nil {
		if err := service.EnableExternalAdmin(r.Context(), usersDB, database.GetServerStore(), adminID, "oidc:"+provider, claims.Sub, provider, util.TrustedGetClientIP(r), r.UserAgent(), claims.Groups); err != nil {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return true
		}
		groupsJSON, _ := json.Marshal(claims.Groups)
		now := dbtime.FormatSQLTimestamp(time.Now())
		if _, updateErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `UPDATE admin_external_mappings SET email=?,name=?,groups_json=?,updated_at=?,last_sync_at=? WHERE provider_type='oidc' AND provider_name=? AND external_id=?`, claims.Email, claims.Name, string(groupsJSON), now, now, provider, claims.Sub); updateErr != nil {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return true
		}
		admin, loadErr := (&models.AdminModel{Store: usersDB}).GetByID(adminID)
		if loadErr != nil || !admin.IsActive {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.admin.account_unavailable"), http.StatusForbidden)
			return true
		}
		locked, lockErr := models.AccountLocked(usersDB, models.OwnerTypeAdmin, adminID, time.Now())
		if lockErr != nil || locked {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.admin.account_unavailable"), http.StatusForbidden)
			return true
		}
		mfaStatus, mfaErr := models.AdminTOTPStatusFor(usersDB, adminID)
		hasPasskeys, passkeyErr := (&models.AdminPasskeyModel{Store: usersDB}).HasPasskeys(adminID)
		if mfaErr != nil || passkeyErr != nil {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.auth.admin_mfa_unavailable"), http.StatusServiceUnavailable)
			return true
		}
		if hasPasskeys && !mfaStatus.Enabled {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.auth.passkey_local_flow_required"), http.StatusForbidden)
			return true
		}
		if mfaStatus.Enabled {
			if h.SAML == nil {
				h.failOIDCAPIRequest(apiRequest)
				http.Error(w, Translate(r, "errors.auth.admin_mfa_unavailable"), http.StatusServiceUnavailable)
				return true
			}
			requestID := ""
			if apiRequest != nil {
				requestID = apiRequest.requestID
			}
			h.SAML.beginSAMLAdminMFA(w, r, pendingSAMLIdentity{Provider: provider, ProviderType: "oidc", ExternalID: claims.Sub, Email: claims.Email, Name: claims.Name, Groups: claims.Groups, AdminID: adminID, IsAdmin: true, RequireAdminMFA: true, OIDCAPIRequestID: requestID, OIDCSessionState: &service.OIDCSessionState{Provider: provider, Subject: claims.Sub, SID: claims.SID, IDToken: claims.IDToken, RefreshToken: claims.RefreshToken, RefreshedAt: time.Now().UTC()}})
			return true
		}
		h.createOIDCAdminSession(w, r, admin, "oidc", provider, claims.Sub, claims.Groups, apiRequest, claims)
		return true
	}
	if err != sql.ErrNoRows {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return true
	}
	token, tokenErr := models.GenerateSecureToken(32)
	if tokenErr != nil {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return true
	}
	h.pendingMu.Lock()
	if h.pending == nil {
		h.pending = make(map[string]pendingOIDCIdentity)
	}
	h.pending[token] = pendingOIDCIdentity{provider: provider, claims: *claims, issuer: cfg.Issuer, expires: time.Now().Add(10 * time.Minute), admin: true, groups: append([]string(nil), claims.Groups...), usernameMode: cfg.UsernameResolution.Mode, allowCustomUsername: oidcAllowsCustomUsername(cfg)}
	if apiRequest != nil {
		identity := h.pending[token]
		identity.apiRequestID = apiRequest.requestID
		h.pending[token] = identity
	}
	h.pendingMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: token, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	if apiRequest != nil {
		http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
		return true
	}
	http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
	return true
}

func (h *OIDCAuthHandler) handleLDAPAdminIdentity(w http.ResponseWriter, r *http.Request, provider string, cfg service.LDAPConfig, identity service.LDAPIdentity) bool {
	usersDB := database.GetUsersStore()
	var adminID int64
	err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT admin_id FROM admin_external_mappings WHERE provider_type='ldap' AND provider_name=? AND external_id=?`, provider, identity.ExternalID).Scan(&adminID)
	if err == sql.ErrNoRows {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM admins WHERE source=? AND external_id=?`, "ldap:"+provider, identity.ExternalID).Scan(&adminID)
	}
	if err == nil {
		if err := service.EnableExternalAdmin(r.Context(), usersDB, database.GetServerStore(), adminID, "ldap:"+provider, identity.ExternalID, provider, util.TrustedGetClientIP(r), r.UserAgent(), identity.Groups); err != nil {
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return true
		}
		groupsJSON, _ := json.Marshal(identity.Groups)
		now := dbtime.FormatSQLTimestamp(time.Now())
		if _, err := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `UPDATE admin_external_mappings SET email=?,name=?,groups_json=?,updated_at=?,last_sync_at=? WHERE provider_type='ldap' AND provider_name=? AND external_id=?`, identity.Email, identity.DisplayName, string(groupsJSON), now, now, provider, identity.ExternalID); err != nil {
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return true
		}
		admin, loadErr := (&models.AdminModel{Store: usersDB}).GetByID(adminID)
		locked, lockErr := models.AccountLocked(usersDB, models.OwnerTypeAdmin, adminID, time.Now())
		if loadErr != nil || !admin.IsActive || lockErr != nil || locked {
			http.Error(w, Translate(r, "errors.admin.account_unavailable"), http.StatusForbidden)
			return true
		}
		mfaStatus, mfaErr := models.AdminTOTPStatusFor(usersDB, adminID)
		hasPasskeys, passkeyErr := (&models.AdminPasskeyModel{Store: usersDB}).HasPasskeys(adminID)
		if mfaErr != nil || passkeyErr != nil {
			http.Error(w, Translate(r, "errors.auth.admin_mfa_unavailable"), http.StatusServiceUnavailable)
			return true
		}
		if hasPasskeys && !mfaStatus.Enabled {
			http.Error(w, Translate(r, "errors.auth.passkey_local_flow_required"), http.StatusForbidden)
			return true
		}
		if mfaStatus.Enabled {
			if h.SAML == nil {
				http.Error(w, Translate(r, "errors.auth.admin_mfa_unavailable"), http.StatusServiceUnavailable)
				return true
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				h.beginLDAPAdminAPIMFA(w, r, provider, identity, adminID)
				return true
			}
			h.SAML.beginSAMLAdminMFA(w, r, pendingSAMLIdentity{Provider: provider, ProviderType: "ldap", ExternalID: identity.ExternalID, Email: identity.Email, Name: identity.DisplayName, Groups: identity.Groups, AdminID: adminID, IsAdmin: true, RequireAdminMFA: true})
			return true
		}
		h.createOIDCAdminSession(w, r, admin, "ldap", provider, identity.ExternalID, identity.Groups, nil, nil)
		return true
	}
	if err != sql.ErrNoRows {
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return true
	}
	token, err := models.GenerateSecureToken(32)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
		return true
	}
	apiRequestID := ""
	if strings.HasPrefix(r.URL.Path, "/api/") {
		apiRequestID, err = models.GenerateSecureToken(32)
		if err == nil {
			state, stateErr := models.GenerateSecureToken(32)
			if stateErr != nil {
				err = stateErr
			} else {
				err = h.storeOIDCAPIRequest(apiRequestID, provider, state, "", "", time.Now().Add(5*time.Minute))
			}
		}
		if err != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
			return true
		}
	}
	claims := service.OIDCClaims{Sub: identity.ExternalID, Email: identity.Email, Name: identity.DisplayName, PreferredUsername: identity.Email}
	h.pendingMu.Lock()
	if h.pending == nil {
		h.pending = make(map[string]pendingOIDCIdentity)
	}
	h.pending[token] = pendingOIDCIdentity{provider: provider, identityKind: "ldap", externalID: identity.ExternalID, ldapDN: identity.DN, issuer: provider, claims: claims, expires: time.Now().Add(5 * time.Minute), admin: true, groups: append([]string(nil), identity.Groups...), apiRequestID: apiRequestID, usernameMode: cfg.UsernameResolution.Mode, allowCustomUsername: oidcAllowsLDAPCustomUsername(cfg)}
	h.pendingMu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: token, Path: "/server/auth/external/username", MaxAge: 300, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	if apiRequestID != "" {
		redirect := util.BuildURL(r, "/server/auth/external/username") + "?request_id=" + apiRequestID
		writeJSON(w, http.StatusAccepted, map[string]interface{}{"status": "username_required", "request_id": apiRequestID, "redirect_url": redirect})
		return true
	}
	http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
	return true
}

func (h *OIDCAuthHandler) beginLDAPAdminAPIMFA(w http.ResponseWriter, r *http.Request, provider string, identity service.LDAPIdentity, adminID int64) {
	requestID, err := models.GenerateSecureToken(32)
	if err == nil {
		state, stateErr := models.GenerateSecureToken(32)
		if stateErr != nil {
			err = stateErr
		} else {
			err = h.storeOIDCAPIRequest(requestID, provider, state, "", "", time.Now().Add(5*time.Minute))
		}
	}
	if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
		return
	}
	token, err := models.GenerateSecureToken(32)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
		return
	}
	pending := pendingSAMLIdentity{Provider: provider, ProviderType: "ldap", ExternalID: identity.ExternalID, Email: identity.Email, Name: identity.DisplayName, Groups: identity.Groups, AdminID: adminID, IsAdmin: true, RequireAdminMFA: true, OIDCAPIRequestID: requestID, Expires: time.Now().Add(5 * time.Minute)}
	h.SAML.mu.Lock()
	if h.SAML.identities == nil {
		h.SAML.identities = make(map[string]pendingSAMLIdentity)
	}
	h.SAML.identities[token] = pending
	h.SAML.mu.Unlock()
	redirect := util.BuildURL(r, "/server/auth/external/username") + "?request_id=" + requestID
	writeJSON(w, http.StatusAccepted, map[string]interface{}{"requires_2fa": true, "request_id": requestID, "redirect_url": redirect, "expires_in": 300})
}

func (h *OIDCAuthHandler) createOIDCAdminSession(w http.ResponseWriter, r *http.Request, admin *models.Admin, providerType, provider, externalID string, groups []string, apiRequest *oidcAPIRequest, claims *service.OIDCClaims) {
	groupsJSON, _ := json.Marshal(groups)
	now := dbtime.FormatSQLTimestamp(time.Now())
	if _, err := database.ExecContext(r.Context(), database.GetUsersStore(), database.TimeoutWrite, `UPDATE admins SET source=?,external_id=?,groups_json=?,last_sync_at=?,updated_at=? WHERE id=?`, providerType+":"+provider, externalID, string(groupsJSON), now, now, admin.ID); err != nil {
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return
	}
	duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
	session, err := (&models.AdminSessionModel{Store: database.GetServerStore()}).CreateSessionWithSource(admin.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, providerType+":"+provider)
	if err != nil {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.admin.session_create_failed"), http.StatusInternalServerError)
		return
	}
	if providerType == "oidc" && claims != nil {
		if err := storeOIDCSessionState(database.GetServerStore(), session.SessionID, provider, claims, true); err != nil {
			_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return
		}
	}
	_ = (&models.AdminModel{Store: database.GetUsersStore()}).UpdateLastLogin(admin.ID)
	if err := accountLoginFailureClearer(database.GetUsersStore(), models.OwnerTypeAdmin, admin.ID, time.Now()); err != nil {
		_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
		logLoginPersistenceFailure("clear_admin_failures", err)
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return
	}
	if apiRequest != nil {
		code, ok := h.completeOIDCAPIRequest(apiRequest.requestID, session.SessionID, false)
		if !ok {
			_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			http.Error(w, Translate(r, "errors.auth.signin_request_expired"), http.StatusGone)
			return
		}
		renderOIDCAPIReturn(w, r, provider, apiRequest.requestID, code)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSON(w, http.StatusOK, map[string]interface{}{"token_type": "Bearer", "session_token": session.SessionID, "expires_in": int(duration.Seconds())})
		return
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, session.SessionID, duration))
	cfg := config.GetGlobalConfig()
	adminPath := "/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}
	http.Redirect(w, r, adminPath, http.StatusSeeOther)
}

func createOIDCAPIAuthSession(usersDB *database.Store, userID int64, clientIP, userAgent, source string, provider string, claims *service.OIDCClaims) (string, bool, error) {
	var twoFactorEnabled bool
	if err := database.QueryRowContext(context.Background(), usersDB, database.TimeoutSimpleSelect,
		"SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active') THEN 1 ELSE 0 END", userID).Scan(&twoFactorEnabled); err != nil {
		return "", false, err
	}
	if twoFactorEnabled {
		pending, err := createPendingTwoFactorSession(usersDB, userID, source)
		if err != nil {
			return "", true, err
		}
		return pending.ID, true, nil
	}
	sessionModel := &models.UserSessionModel{Store: usersDB}
	session, err := sessionModel.CreateSessionWithSource(userID, clientIP, userAgent, middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge, source)
	if err != nil {
		return "", false, err
	}
	if provider != "" && claims != nil {
		if err := storeOIDCSessionState(usersDB, session.SessionID, provider, claims, false); err != nil {
			_ = sessionModel.DeleteSession(session.SessionID)
			return "", false, err
		}
	}
	return session.SessionID, false, nil
}

func storeOIDCSessionState(store *database.Store, sessionToken, provider string, claims *service.OIDCClaims, admin bool) error {
	if claims == nil || claims.IDToken == "" || claims.Sub == "" {
		return fmt.Errorf("OIDC session identity is incomplete")
	}
	sealed, err := service.SealOIDCSessionState(sessionToken, service.OIDCSessionState{
		Provider: provider, Subject: claims.Sub, SID: claims.SID, IDToken: claims.IDToken,
		RefreshToken: claims.RefreshToken, RefreshedAt: time.Now().UTC(),
	})
	if err != nil {
		return err
	}
	data := map[string]interface{}{"oidc_session_state": sealed}
	if admin {
		sessions := &models.AdminSessionModel{Store: store}
		if err := sessions.UpdateData(sessionToken, data); err != nil {
			return err
		}
		return sessions.UpdateOIDCIdentity(sessionToken, claims.SID, claims.Sub)
	}
	sessions := &models.SessionModel{Store: store}
	if err := sessions.UpdateData(sessionToken, data); err != nil {
		return err
	}
	return sessions.UpdateOIDCIdentity(sessionToken, claims.SID, claims.Sub)
}

// BackchannelLogout processes a provider-signed server-to-server logout token.
func (h *OIDCAuthHandler) BackchannelLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	provider := chi.URLParam(r, "provider")
	providerConfig, err := h.OIDCService.GetProviderConfig(provider)
	if err != nil || !h.OIDCService.Enabled() || !providerConfig.Enabled || !providerConfig.BackchannelLogout {
		h.writeBackchannelLogoutError(w, r, http.StatusNotFound)
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" {
		h.writeBackchannelLogoutError(w, r, http.StatusUnsupportedMediaType)
		return
	}
	if r.URL.RawQuery != "" {
		h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			h.writeBackchannelLogoutError(w, r, http.StatusRequestEntityTooLarge)
		} else {
			h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		}
		return
	}
	tokens := r.PostForm["logout_token"]
	if len(tokens) != 1 || tokens[0] == "" || len(tokens[0]) > 4<<10 {
		h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		return
	}
	claims, err := h.OIDCService.VerifyBackchannelLogout(r.Context(), provider, tokens[0])
	if err != nil {
		log.Printf("WARN oidc.backchannel_logout_rejected provider=%q reason=validation_failed", provider)
		h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		return
	}
	replayKey := "oidc:bcl:" + provider + ":" + claims.JTI
	tokenID := fmt.Sprintf("%x", sha256.Sum256([]byte(claims.JTI)))[:16]
	if h.backchannelReplaySeen(provider, claims.JTI, tokenID) {
		h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		return
	}
	serverDB, usersDB := database.GetServerStore(), database.GetUsersStore()
	if serverDB == nil || usersDB == nil {
		h.writeBackchannelUnavailable(w, r)
		return
	}
	matchColumn, matchValue := "idp_sub", claims.Sub
	if claims.SID != "" {
		matchColumn, matchValue = "idp_sid", claims.SID
	}
	source := "oidc:" + provider
	adminCount, err := countBackchannelSessions(r.Context(), serverDB, "admin_sessions", matchColumn, source, matchValue)
	if err != nil {
		h.writeBackchannelUnavailable(w, r)
		return
	}
	userCount, err := countBackchannelSessions(r.Context(), usersDB, "user_sessions", matchColumn, source, matchValue)
	if err != nil {
		h.writeBackchannelUnavailable(w, r)
		return
	}
	subHash := fmt.Sprintf("%x", sha256.Sum256([]byte(claims.Sub)))[:16]
	detail := fmt.Sprintf("provider=%s revoked=%d sub=%s token_id=%s", provider, adminCount+userCount, subHash, tokenID)
	if err := writeSecurityAudit(r, "oidc.backchannel_logout", provider, detail); err != nil {
		h.writeBackchannelUnavailable(w, r)
		return
	}
	_, adminErr := database.ExecContext(r.Context(), serverDB, database.TimeoutWrite, `DELETE FROM admin_sessions WHERE source = ? AND `+matchColumn+` = ?`, source, matchValue)
	_, userErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `DELETE FROM user_sessions WHERE source = ? AND `+matchColumn+` = ?`, source, matchValue)
	if adminErr != nil || userErr != nil {
		h.writeBackchannelUnavailable(w, r)
		return
	}
	if !h.rememberBackchannelJTI(provider, claims.JTI, replayKey, tokenID) {
		h.writeBackchannelLogoutError(w, r, http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *OIDCAuthHandler) backchannelReplaySeen(provider, jti, tokenID string) bool {
	key := provider + ":" + jti
	now := time.Now()
	h.backchannelMu.Lock()
	for storedKey, expiry := range h.backchannelJTIs {
		if !now.Before(expiry) {
			delete(h.backchannelJTIs, storedKey)
		}
	}
	_, seen := h.backchannelJTIs[key]
	h.backchannelMu.Unlock()
	if seen {
		return true
	}
	if h.Cache != nil && h.Cache.IsEnabled() {
		if _, err := h.Cache.GetCachedValue("oidc:bcl:" + provider + ":" + jti); err == nil {
			return true
		} else if !errors.Is(err, redis.Nil) {
			log.Printf("WARN oidc.backchannel_logout_replay_cache_read_failed provider=%q token_id=%q", provider, tokenID)
		}
	}
	return false
}

func (h *OIDCAuthHandler) rememberBackchannelJTI(provider, jti, cacheKey, tokenID string) bool {
	accepted := true
	if h.Cache != nil && h.Cache.IsEnabled() {
		var err error
		accepted, err = h.Cache.SetCachedValueIfAbsent(cacheKey, "1", 10*time.Minute)
		if err != nil {
			log.Printf("WARN oidc.backchannel_logout_replay_cache_write_failed provider=%q token_id=%q", provider, tokenID)
			accepted = true
		}
	} else if h.Cache != nil && !h.Cache.IsConfiguredNone() {
		log.Printf("WARN oidc.backchannel_logout_replay_cache_write_failed provider=%q token_id=%q", provider, tokenID)
	}
	if !accepted {
		return false
	}
	h.backchannelMu.Lock()
	if h.backchannelJTIs == nil {
		h.backchannelJTIs = make(map[string]time.Time)
	}
	h.backchannelJTIs[provider+":"+jti] = time.Now().Add(10 * time.Minute)
	h.backchannelMu.Unlock()
	return true
}

func countBackchannelSessions(ctx context.Context, store *database.Store, table, matchColumn, source, matchValue string) (int64, error) {
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect, `SELECT id FROM `+table+` WHERE source = ? AND `+matchColumn+` = ?`, source, matchValue)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	var count int64
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return 0, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	return count, nil
}

func (h *OIDCAuthHandler) writeBackchannelUnavailable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "30")
	writeAuthJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "temporarily_unavailable", "error_description": Translate(r, "errors.service_unavailable")})
}

func (h *OIDCAuthHandler) writeBackchannelLogoutError(w http.ResponseWriter, r *http.Request, status int) {
	writeAuthJSON(w, status, map[string]string{"error": "invalid_request", "error_description": Translate(r, "errors.invalid_request")})
}

// ExchangeAPILogin polls for browser-side OIDC completion and returns the
// session token once, bound to the 256-bit request ID created by StartAPILogin.
//
// @Summary Exchange native OIDC login
// @Tags auth
// @Accept json
// @Produce json
// @Param provider path string true "OIDC provider name"
// @Param request body map[string]string true "Request ID and optional one-time code"
// @Success 200 {object} map[string]interface{} "Bearer session token"
// @Success 202 {object} map[string]interface{} "Browser authentication is pending"
// @Failure 400 {object} map[string]interface{}
// @Router /api/{api_version}/server/auth/oidc/{provider}/callback [post]
func (h *OIDCAuthHandler) ExchangeAPILogin(w http.ResponseWriter, r *http.Request) {
	var requestBody route.OIDCLoginExchangeRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&requestBody); err != nil || requestBody.RequestID == "" {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	h.pendingMu.Lock()
	request := h.apiRequests[requestBody.RequestID]
	if request == nil || time.Now().After(request.expires) || request.provider != chi.URLParam(r, "provider") {
		if request != nil {
			delete(h.apiStates, request.state)
			delete(h.apiRequests, requestBody.RequestID)
		}
		h.pendingMu.Unlock()
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if requestBody.Code != "" && request.code != "" && requestBody.Code != request.code {
		delete(h.apiStates, request.state)
		delete(h.apiRequests, requestBody.RequestID)
		h.pendingMu.Unlock()
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if requestBody.Code != "" {
		if request.presentedCode != "" && request.presentedCode != requestBody.Code {
			delete(h.apiStates, request.state)
			delete(h.apiRequests, requestBody.RequestID)
			h.pendingMu.Unlock()
			RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
			return
		}
		request.presentedCode = requestBody.Code
	}
	if request.failed {
		delete(h.apiStates, request.state)
		delete(h.apiRequests, requestBody.RequestID)
		h.pendingMu.Unlock()
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	if request.sessionID == "" {
		h.pendingMu.Unlock()
		writeAuthJSON(w, http.StatusAccepted, route.OIDCLoginExchangeResponse{OK: true, Status: "pending"})
		return
	}
	sessionID := request.sessionID
	twoFactor := request.twoFactor
	delete(h.apiStates, request.state)
	delete(h.apiRequests, requestBody.RequestID)
	h.pendingMu.Unlock()
	data := &route.OIDCLoginSessionData{Token: sessionID}
	if twoFactor {
		data = &route.OIDCLoginSessionData{RequiresTwoFA: true, PartialToken: sessionID}
	}
	writeAuthJSON(w, http.StatusOK, route.OIDCLoginExchangeResponse{OK: true, Data: data})
}

// Callback handles the OIDC provider callback, verifies the response, and creates a session.
//
// @Summary OIDC callback
// @Tags auth
// @Produce html
// @Param provider path string true "OIDC provider name"
// @Param code query string true "Authorization code"
// @Param state query string true "State parameter"
// @Success 302 {string} string "Redirect to dashboard"
// @Failure 400 {object} map[string]string
// @Router /server/auth/oidc/{provider}/callback [get]
func (h *OIDCAuthHandler) Callback(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")

	if !h.OIDCService.Enabled() {
		middleware.RenderHTML(w, r, http.StatusServiceUnavailable, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.oidc_authentication_is_not_enabled"),
		}))
		return
	}

	// Browser logins bind state and PKCE to HttpOnly cookies. Native API
	// logins bind them to the short-lived server-side transaction instead.
	receivedState := r.URL.Query().Get("state")
	apiRequest := h.oidcAPIRequestForState(receivedState, provider)
	expectedState := ""
	var stateErr error
	if apiRequest != nil {
		expectedState = apiRequest.state
	} else {
		expectedStateCookie, err := r.Cookie(oidcStateCookiePrefix + provider)
		stateErr = err
		if expectedStateCookie != nil {
			expectedState = expectedStateCookie.Value
		}
	}
	if stateErr != nil || expectedState == "" {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.missing_or_expired_state_please_start_the_login_proc"),
		}))
		return
	}

	if receivedState != expectedState {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.state_mismatch_please_start_the_login_process_again"),
		}))
		return
	}

	// Get PKCE verifier
	var codeVerifier string
	var nonce string
	var verifierErr error
	if apiRequest != nil {
		codeVerifier = apiRequest.verifier
		nonce = apiRequest.nonce
	} else {
		codeVerifierCookie, err := r.Cookie(oidcPKCECookiePrefix + provider)
		verifierErr = err
		if codeVerifierCookie != nil {
			codeVerifier = codeVerifierCookie.Value
		}
		nonceCookie, nonceErr := r.Cookie(oidcNonceCookiePrefix + provider)
		if nonceCookie != nil {
			nonce = nonceCookie.Value
		}
		if nonceErr != nil {
			verifierErr = nonceErr
		}
	}
	if verifierErr != nil || codeVerifier == "" || nonce == "" {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.missing_pkce_verifier_please_start_the_login_process"),
		}))
		return
	}

	// Browser OIDC cookies are one-use; the API request state is retired when
	// the browser flow finishes or the native client exchanges the result.
	if apiRequest == nil {
		secure := r.TLS != nil
		http.SetCookie(w, &http.Cookie{Name: oidcStateCookiePrefix + provider, Value: "", MaxAge: -1, Path: "/", Secure: secure, HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: oidcPKCECookiePrefix + provider, Value: "", MaxAge: -1, Path: "/", Secure: secure, HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: oidcNonceCookiePrefix + provider, Value: "", MaxAge: -1, Path: "/", Secure: secure, HttpOnly: true})
	}

	// Check for error from provider
	if errParam := r.URL.Query().Get("error"); errParam != "" {
		h.failOIDCAPIRequest(apiRequest)
		errDesc := r.URL.Query().Get("error_description")
		if errDesc == "" {
			errDesc = errParam
		}
		middleware.RenderHTML(w, r, http.StatusUnauthorized, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.authentication_declined_by_identity_provider") + errDesc,
		}))
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		h.failOIDCAPIRequest(apiRequest)
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.no_authorization_code_received"),
		}))
		return
	}

	redirectURL := buildOIDCCallbackURL(r, provider)
	claims, err := h.OIDCService.ExchangeAndVerify(r.Context(), provider, redirectURL, code, codeVerifier, nonce)
	if err != nil {
		h.failOIDCAPIRequest(apiRequest)
		middleware.RenderHTML(w, r, http.StatusUnauthorized, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.authentication_failed_please_try_again"),
		}))
		return
	}
	if !models.ValidExternalIdentityID(claims.Sub) {
		h.failOIDCAPIRequest(apiRequest)
		middleware.RenderHTML(w, r, http.StatusUnauthorized, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider,
			"error": Translate(r, "errors.server.authentication_failed_please_try_again"),
		}))
		return
	}

	cfg, err := h.OIDCService.GetProviderConfig(provider)
	if err != nil || !cfg.Enabled {
		h.failOIDCAPIRequest(apiRequest)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.provider_configuration_error"),
		}))
		return
	}

	usersDB := database.GetUsersStore()
	duplicateIdentity, identityErr := (&models.AdminModel{Store: usersDB}).HasDuplicateExternalIdentity("oidc:"+provider, claims.Sub)
	if identityErr != nil {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return
	}
	if duplicateIdentity {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.server.authentication_failed_please_try_again"), http.StatusUnauthorized)
		return
	}
	var demotedUserID int64
	if h.OIDCService.IsAdminGroup(cfg, claims.Groups) {
		if h.handleOIDCAdminIdentity(w, r, provider, cfg, claims, apiRequest) {
			return
		}
	} else {
		transition, transitionErr := service.DemoteExternalAdmin(r.Context(), usersDB, database.GetServerStore(), "oidc:"+provider, claims.Sub, provider, util.TrustedGetClientIP(r), r.UserAgent())
		if transitionErr != nil {
			h.failOIDCAPIRequest(apiRequest)
			http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
			return
		}
		if transition.AdminFound {
			demotedUserID = transition.UserID
		}
	}
	duplicateUserIdentity, userIdentityErr := (&models.UserModel{Store: usersDB}).HasDuplicateExternalIdentity("oidc:"+provider, claims.Sub)
	if userIdentityErr != nil {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusInternalServerError)
		return
	}
	if duplicateUserIdentity {
		h.failOIDCAPIRequest(apiRequest)
		http.Error(w, Translate(r, "errors.server.authentication_failed_please_try_again"), http.StatusUnauthorized)
		return
	}

	// Look up existing user by external identity mapping
	userID := demotedUserID
	if userID == 0 {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `
		SELECT user_id FROM user_oidc_mappings
		WHERE provider_name = ? AND provider_user_id = ?
		`, provider, claims.Sub).Scan(&userID)
		if err == sql.ErrNoRows {
			err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE source=? AND external_id=?`, "oidc:"+provider, claims.Sub).Scan(&userID)
		}
	}

	if err == sql.ErrNoRows {
		// New accounts require explicit username confirmation before provisioning.
		if !cfg.AutoRegister {
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusForbidden, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title":    Translate(r, "admin.pages.oidc_callback"),
				"provider": provider,
				"error":    Translate(r, "errors.server.automatic_registration_is_disabled_for_this_provider"),
			}))
			return
		}
		token, tokenErr := models.GenerateSecureToken(32)
		if tokenErr != nil {
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.failed_to_begin_account_setup")}))
			return
		}
		h.pendingMu.Lock()
		if h.pending == nil {
			h.pending = make(map[string]pendingOIDCIdentity)
		}
		for key, pending := range h.pending {
			if time.Now().After(pending.expires) {
				delete(h.pending, key)
			}
		}
		suggestedUsername := ""
		if demotedUserID == 0 {
			var adminUsername string
			_ = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT username FROM admins WHERE source=? AND external_id=?`, "oidc:"+provider, claims.Sub).Scan(&adminUsername)
			suggestedUsername = adminUsername
		}
		h.pending[token] = pendingOIDCIdentity{provider: provider, issuer: cfg.Issuer, claims: *claims, expires: time.Now().Add(10 * time.Minute), usernameMode: cfg.UsernameResolution.Mode, allowCustomUsername: oidcAllowsCustomUsername(cfg), role: service.MapExternalRole(claims.Groups, cfg.RoleMapping), suggestedUsername: suggestedUsername}
		if apiRequest != nil {
			pendingIdentity := h.pending[token]
			pendingIdentity.apiRequestID = apiRequest.requestID
			h.pending[token] = pendingIdentity
		}
		h.pendingMu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: token, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
		return

	} else if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.database_error"),
		}))
		return
	} else {
		// Existing user — update last login and sync identity mapping.
		// last_login_at/updated_at are bound as canonical UTC text rather than
		// produced by SQL's CURRENT_TIMESTAMP, which yields a different type and
		// zone on PostgreSQL, MySQL and SQL Server than it does on SQLite.
		now := dbtime.FormatSQLTimestamp(time.Now())
		groupsJSON, marshalErr := json.Marshal(claims.Groups)
		if marshalErr != nil {
			logLoginPersistenceFailure("sync_oidc_identity", marshalErr)
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
			return
		}
		if _, updateErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `
			UPDATE user_oidc_mappings SET last_login_at = ?, email = ?, name = ?, claims = ?, updated_at = ?
			WHERE provider_name = ? AND provider_user_id = ?
		`, now, claims.Email, claims.Name, string(groupsJSON), now, provider, claims.Sub); updateErr != nil {
			logLoginPersistenceFailure("sync_oidc_identity", updateErr)
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
			return
		}
		if _, updateErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite,
			`UPDATE users SET source=?,external_id=?,groups=?,last_sync=?,updated_at=? WHERE id=?`,
			"oidc:"+provider, claims.Sub, string(groupsJSON), now, now, userID); updateErr != nil {
			logLoginPersistenceFailure("sync_oidc_user_identity", updateErr)
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
			return
		}
		if roleErr := updateExternalUserRole(r.Context(), usersDB, userID, service.MapExternalRole(claims.Groups, cfg.RoleMapping)); roleErr != nil {
			logLoginPersistenceFailure("sync_oidc_role", roleErr)
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
			return
		}

		// Verify user is still active and not banned
		var isActive, isBanned bool
		err = database.QueryRowContext(context.Background(), usersDB, database.TimeoutSimpleSelect,
			"SELECT is_active, is_banned FROM users WHERE id = ?", userID,
		).Scan(&isActive, &isBanned)
		if err != nil || !isActive || isBanned {
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusForbidden, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title":    Translate(r, "admin.pages.oidc_callback"),
				"provider": provider,
				"error":    Translate(r, "errors.server.account_is_not_available_please_contact_your_adminis"),
			}))
			return
		}
		locked, lockErr := models.AccountLocked(usersDB, models.OwnerTypeUser, userID, time.Now())
		if lockErr != nil || locked {
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusForbidden, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.account_is_not_available_please_contact_your_adminis")}))
			return
		}
	}

	if apiRequest != nil {
		sessionID, twoFactor, err := createOIDCAPIAuthSession(usersDB, userID, util.TrustedGetClientIP(r), r.UserAgent(), "oidc:"+provider, provider, claims)
		if err != nil {
			h.failOIDCAPIRequest(apiRequest)
			middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.failed_to_create_session")}))
			return
		}
		code, ok := h.completeOIDCAPIRequest(apiRequest.requestID, sessionID, twoFactor)
		if !ok {
			middleware.RenderHTML(w, r, http.StatusGone, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.the_sign_in_request_expired_start_again_in_your_app")}))
			return
		}
		if !twoFactor {
			if err := persistLoginSuccess(usersDB, userID); err != nil {
				logLoginPersistenceFailure("record_success", err)
				middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
				return
			}
		}
		renderOIDCAPIReturn(w, r, provider, apiRequest.requestID, code)
		return
	}
	// Create session
	sessionModel := &models.UserSessionModel{Store: usersDB}
	session, err := sessionModel.CreateSessionWithSource(userID, util.TrustedGetClientIP(r), r.UserAgent(), middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge, "oidc:"+provider)
	if err != nil {
		h.failOIDCAPIRequest(apiRequest)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title":    Translate(r, "admin.pages.oidc_callback"),
			"provider": provider,
			"error":    Translate(r, "errors.server.failed_to_create_session"),
		}))
		return
	}
	if err := storeOIDCSessionState(usersDB, session.SessionID, provider, claims, false); err != nil {
		_ = sessionModel.DeleteSession(session.SessionID)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
		return
	}

	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.SessionID, middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge))
	if err := persistLoginSuccess(usersDB, userID); err != nil {
		_ = sessionModel.DeleteSession(session.SessionID)
		logLoginPersistenceFailure("record_success", err)
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/oidc_callback.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.oidc_callback"), "provider": provider, "error": Translate(r, "errors.server.authentication_is_unavailable")}))
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

// ShowExternalUsername confirms the proposed username before a new OIDC user is created.
func (h *OIDCAuthHandler) ShowExternalUsername(w http.ResponseWriter, r *http.Request) {
	pending, ok := h.getPendingIdentity(r)
	if requestID := r.URL.Query().Get("request_id"); requestID != "" && (!ok || pending.apiRequestID != requestID) {
		ok = false
		h.pendingMu.Lock()
		for token, candidate := range h.pending {
			if candidate.apiRequestID == requestID && time.Now().Before(candidate.expires) {
				pending, ok = candidate, true
				http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: token, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
				break
			}
		}
		h.pendingMu.Unlock()
		if ok {
			http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
			return
		}
	}
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	candidate := deriveUsernameFromClaims(&pending.claims, pending.provider)
	if pending.suggestedUsername != "" {
		candidate = pending.suggestedUsername
	}
	username := candidate
	message := ""
	pending.usernameBlocked = false
	available := oidcUsernameAvailable(r.Context(), database.GetUsersStore(), candidate)
	if pending.admin {
		available = util.ValidateAdminUsername(candidate) == nil && availableSAMLAdminUsername(r.Context(), database.GetUsersStore(), candidate)
	}
	if pending.usernameMode != "reject_if_conflict" {
		if pending.admin {
			username = suggestSAMLAdminUsername(r.Context(), database.GetUsersStore(), candidate)
		} else {
			username = suggestOIDCUsername(r.Context(), database.GetUsersStore(), candidate)
		}
	} else if !available {
		username = ""
		message = "This account cannot be created automatically; contact the administrator"
		pending.usernameBlocked = true
		logSecurityAudit(r, "user.external_username_conflict", pending.provider, "candidate unavailable")
	}
	pending.suggestedUsername = username
	if cookie, err := r.Cookie(oidcPendingCookie); err == nil {
		h.pendingMu.Lock()
		h.pending[cookie.Value] = pending
		h.pendingMu.Unlock()
	}
	h.renderExternalUsername(w, r, pending, username, message, http.StatusOK)
}

// CompleteExternalUsername creates the local account with the username the user selected.
func (h *OIDCAuthHandler) CompleteExternalUsername(w http.ResponseWriter, r *http.Request) {
	pending, ok := h.getPendingIdentity(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	usersDB := database.GetUsersStore()
	if !pending.allowCustomUsername && username != pending.suggestedUsername {
		h.renderExternalUsername(w, r, pending, pending.suggestedUsername, "This account cannot be created automatically; contact the administrator", http.StatusBadRequest)
		return
	}
	if pending.admin {
		h.completeOIDCAdminUsername(w, r, pending, username, usersDB)
		return
	}
	if pending.identityKind == "ldap" {
		ldapService := service.NewLDAPService()
		cfg, err := ldapService.ProviderConfig(pending.provider)
		if err != nil || !ldapService.Enabled() || !cfg.Enabled || !cfg.AutoRegister {
			h.consumePendingIdentity(r)
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
	} else {
		cfg, err := h.OIDCService.GetProviderConfig(pending.provider)
		if err != nil || !h.OIDCService.Enabled() || !cfg.Enabled || !cfg.AutoRegister {
			h.consumePendingIdentity(r)
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
	}
	if err := util.ValidateUsername(username); err != nil {
		h.renderExternalUsername(w, r, pending, suggestOIDCUsername(r.Context(), usersDB, username), Translate(r, "errors.auth.external_username_invalid"), http.StatusBadRequest)
		return
	}
	var exists int
	err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, "SELECT 1 FROM users WHERE username = ?", username).Scan(&exists)
	if err == nil {
		h.renderExternalUsername(w, r, pending, suggestOIDCUsername(r.Context(), usersDB, username), Translate(r, "errors.auth.external_username_taken"), http.StatusConflict)
		return
	}
	if err != sql.ErrNoRows {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_unavailable"), http.StatusInternalServerError)
		return
	}

	// Recheck identity before creation so a duplicate callback cannot create a second account.
	var linkedUserID int64
	if pending.identityKind == "ldap" {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect,
			"SELECT user_id FROM user_ldap_mappings WHERE ldap_server = ? AND ldap_uid = ?", pending.provider, pending.externalID,
		).Scan(&linkedUserID)
	} else {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect,
			"SELECT user_id FROM user_oidc_mappings WHERE provider_name = ? AND provider_user_id = ?", pending.provider, pending.claims.Sub,
		).Scan(&linkedUserID)
	}
	if err != sql.ErrNoRows {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}

	randToken, err := models.GenerateSecureToken(32)
	if err != nil {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_create_failed"), http.StatusInternalServerError)
		return
	}
	pwHash, err := models.HashPassword(randToken)
	if err != nil {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_create_failed"), http.StatusInternalServerError)
		return
	}
	claims := pending.claims
	email := claims.Email
	if email == "" {
		suffix := "oidc"
		if pending.identityKind == "ldap" {
			suffix = "ldap"
		}
		email = username + "@" + pending.provider + "." + suffix
	}
	displayName := claims.Name
	if displayName == "" {
		displayName = username
	}
	verified := 0
	if claims.EmailVerified || pending.identityKind == "ldap" {
		verified = 1
	}
	now := dbtime.FormatSQLTimestamp(time.Now())
	identitySource := "oidc:" + pending.provider
	identityID := claims.Sub
	identityGroups := claims.Groups
	if pending.identityKind == "ldap" {
		identitySource = "ldap:" + pending.provider
		identityID = pending.externalID
		identityGroups = pending.groups
	}
	identityGroupsJSON, err := json.Marshal(identityGroups)
	if err != nil {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_create_failed"), http.StatusInternalServerError)
		return
	}
	role := pending.role
	if role == "" {
		defaultRole, roleErr := models.ConfiguredDefaultRole()
		if roleErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.oidc.failed_to_create_account"))
			return
		}
		role = defaultRole
	}
	roleID, roleErr := (&models.RoleModel{Store: usersDB}).IDByName(role)
	if roleErr != nil {
		InternalError(w, r, Translate(r, "errors.auth.oidc.failed_to_create_account"))
		return
	}
	var userID int64
	writeStage := "user"
	err = usersDB.Write(r.Context(), func(tx *sql.Tx) error {
		result, err := tx.ExecContext(r.Context(), `
			INSERT INTO users (username,email,display_name,password_hash,role,role_id,is_active,email_verified,created_at,updated_at,source,external_id,groups,last_sync)
			VALUES (?,?,?,?,?,?,1,?,?,?,?,?,?,?)
		`, username, email, displayName, pwHash, role, roleID, verified, now, now, identitySource, identityID, string(identityGroupsJSON), now)
		if err != nil {
			return err
		}
		userID, err = result.LastInsertId()
		if err != nil {
			writeStage = "id"
			return err
		}
		writeStage = "mapping"
		if pending.identityKind == "ldap" {
			groupsJSON, _ := json.Marshal(pending.groups)
			ldapDN := pending.ldapDN
			if ldapDN == "" {
				ldapDN = pending.externalID
			}
			_, err = tx.ExecContext(r.Context(), `
				INSERT INTO user_ldap_mappings (user_id, ldap_server, ldap_dn, ldap_uid, groups, attributes, created_at, updated_at, last_sync_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
			`, userID, pending.provider, ldapDN, pending.externalID, string(groupsJSON), "{}", now, now, now)
			return err
		}
		groupsJSON, _ := json.Marshal(claims.Groups)
		_, err = tx.ExecContext(r.Context(), `
			INSERT INTO user_oidc_mappings (user_id, provider_name, provider_user_id, issuer, email, name, claims, created_at, updated_at, last_login_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, userID, pending.provider, claims.Sub, pending.issuer, claims.Email, claims.Name, string(groupsJSON), now, now, now)
		return err
	})
	if err != nil && writeStage == "user" {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_taken"), http.StatusConflict)
		return
	}
	if err != nil {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_create_failed"), http.StatusInternalServerError)
		return
	}
	h.consumePendingIdentity(r)
	http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	if pending.apiRequestID != "" {
		source := "oidc:"
		if pending.identityKind == "ldap" {
			source = "ldap:"
		}
		sessionID, twoFactor, err := createOIDCAPIAuthSession(usersDB, userID, util.TrustedGetClientIP(r), r.UserAgent(), source+pending.provider, func() string {
			if source == "oidc:" {
				return pending.provider
			}
			return ""
		}(), &pending.claims)
		if err != nil {
			h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_session_failed"), http.StatusInternalServerError)
			return
		}
		code, ok := h.completeOIDCAPIRequest(pending.apiRequestID, sessionID, twoFactor)
		if !ok {
			h.renderExternalUsername(w, r, pending, username, "The sign-in request expired. Start again in your app.", http.StatusGone)
			return
		}
		if !twoFactor {
			if err := persistLoginSuccess(usersDB, userID); err != nil {
				logLoginPersistenceFailure("record_success", err)
				h.renderExternalUsername(w, r, pending, username, "Authentication is unavailable.", http.StatusInternalServerError)
				return
			}
		}
		h.consumePendingIdentity(r)
		http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
		renderOIDCAPIReturn(w, r, pending.provider, pending.apiRequestID, code)
		return
	}
	sessionModel := &models.UserSessionModel{Store: usersDB}
	source := "oidc:"
	if pending.identityKind == "ldap" {
		source = "ldap:"
	}
	session, err := sessionModel.CreateSessionWithSource(userID, util.TrustedGetClientIP(r), r.UserAgent(), middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge, source+pending.provider)
	if err != nil {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_username_session_failed"), http.StatusInternalServerError)
		return
	}
	if source == "oidc:" {
		if err := storeOIDCSessionState(usersDB, session.SessionID, pending.provider, &pending.claims, false); err != nil {
			_ = sessionModel.DeleteSession(session.SessionID)
			h.renderExternalUsername(w, r, pending, username, "Authentication is unavailable.", http.StatusInternalServerError)
			return
		}
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.SessionID, middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge))
	if err := persistLoginSuccess(usersDB, userID); err != nil {
		_ = sessionModel.DeleteSession(session.SessionID)
		logLoginPersistenceFailure("record_success", err)
		h.renderExternalUsername(w, r, pending, username, "Authentication is unavailable.", http.StatusInternalServerError)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h *OIDCAuthHandler) getPendingIdentity(r *http.Request) (pendingOIDCIdentity, bool) {
	cookie, err := r.Cookie(oidcPendingCookie)
	if err != nil || cookie.Value == "" {
		return pendingOIDCIdentity{}, false
	}
	h.pendingMu.Lock()
	defer h.pendingMu.Unlock()
	pending, ok := h.pending[cookie.Value]
	if !ok || time.Now().After(pending.expires) {
		delete(h.pending, cookie.Value)
		return pendingOIDCIdentity{}, false
	}
	return pending, true
}

func (h *OIDCAuthHandler) consumePendingIdentity(r *http.Request) {
	cookie, err := r.Cookie(oidcPendingCookie)
	if err != nil {
		return
	}
	h.pendingMu.Lock()
	delete(h.pending, cookie.Value)
	h.pendingMu.Unlock()
}

func (h *OIDCAuthHandler) renderExternalUsername(w http.ResponseWriter, r *http.Request, pending pendingOIDCIdentity, username, message string, status int) {
	middleware.RenderHTML(w, r, status, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title": Translate(r, "auth.external_username.title"), "username": username, "provider": pending.provider, "IsAdmin": pending.admin, "AllowCustomUsername": pending.allowCustomUsername, "UsernameBlocked": pending.usernameBlocked, "error": message,
	}))
}

func (h *OIDCAuthHandler) completeOIDCAdminUsername(w http.ResponseWriter, r *http.Request, pending pendingOIDCIdentity, username string, db *database.Store) {
	password, confirmPassword := r.PostFormValue("password"), r.PostFormValue("confirm_password")
	if util.ValidateAdminUsername(username) != nil || !availableSAMLAdminUsername(r.Context(), db, username) {
		h.renderExternalUsername(w, r, pending, suggestSAMLAdminUsername(r.Context(), db, username), Translate(r, "errors.auth.external_admin_username_invalid"), http.StatusBadRequest)
		return
	}
	if models.ValidatePassword(password) != nil || password != confirmPassword {
		messageKey := "errors.auth.external_admin_password_mismatch"
		if password == confirmPassword {
			messageKey = "errors.common.password_policy_invalid"
		}
		h.renderExternalUsername(w, r, pending, username, Translate(r, messageKey), http.StatusBadRequest)
		return
	}
	providerType := pending.identityKind
	if providerType == "" {
		providerType = "oidc"
	}
	groupsAllowed := false
	switch providerType {
	case "oidc":
		if cfg, err := h.OIDCService.GetProviderConfig(pending.provider); err == nil {
			groupsAllowed = h.OIDCService.Enabled() && cfg.Enabled && h.OIDCService.IsAdminGroup(cfg, pending.groups)
		}
	case "ldap":
		ldapService := service.NewLDAPService()
		if cfg, err := ldapService.ProviderConfig(pending.provider); err == nil {
			groupsAllowed = ldapService.Enabled() && cfg.Enabled && samlGroupMatch(pending.groups, cfg.AdminGroups)
		}
	}
	if !groupsAllowed {
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_admin_create_failed"), http.StatusForbidden)
		return
	}
	var existing int
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT 1 FROM admin_external_mappings WHERE provider_type=? AND provider_name=? AND external_id=?`, providerType, pending.provider, pending.claims.Sub).Scan(&existing); err == nil {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	email := strings.TrimSpace(pending.claims.Email)
	if email == "" {
		email = username + "@" + pending.provider + "." + providerType
	}
	var emailExists int
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT 1 FROM admins WHERE email=?`, email).Scan(&emailExists); err == nil {
		email = username + "@" + pending.provider + "." + providerType
	}
	admin, err := (&models.AdminModel{Store: db}).CreateAdminAccount(username, email, password, false)
	if err != nil {
		h.renderExternalUsername(w, r, pending, suggestSAMLAdminUsername(r.Context(), db, username), Translate(r, "errors.auth.external_admin_create_failed"), http.StatusConflict)
		return
	}
	if !requiresEmailVerification() {
		if err := setAdminEmailVerified(db, admin.ID); err != nil {
			_ = (&models.AdminModel{Store: db}).DeleteAdminAccount(admin.ID)
			h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_admin_create_failed"), http.StatusInternalServerError)
			return
		}
		admin.EmailVerified = true
	}
	groups, _ := json.Marshal(pending.groups)
	now := dbtime.FormatSQLTimestamp(time.Now())
	if _, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `INSERT INTO admin_external_mappings (admin_id,provider_type,provider_name,external_id,email,name,groups_json,created_at,updated_at,last_sync_at) VALUES (?,?,?,?,?,?,?,?,?,?)`, admin.ID, providerType, pending.provider, pending.claims.Sub, email, pending.claims.Name, string(groups), now, now, now); err != nil {
		_ = (&models.AdminModel{Store: db}).DeleteAdminAccount(admin.ID)
		h.renderExternalUsername(w, r, pending, username, Translate(r, "errors.auth.external_admin_create_failed"), http.StatusConflict)
		return
	}
	h.consumePendingIdentity(r)
	http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	externalID := pending.claims.Sub
	if pending.identityKind == "ldap" {
		externalID = pending.externalID
	}
	h.createOIDCAdminSession(w, r, admin, providerType, pending.provider, externalID, pending.groups, func() *oidcAPIRequest {
		if pending.apiRequestID == "" {
			return nil
		}
		h.pendingMu.Lock()
		defer h.pendingMu.Unlock()
		return h.apiRequests[pending.apiRequestID]
	}(), func() *service.OIDCClaims {
		if providerType == "oidc" {
			return &pending.claims
		}
		return nil
	}())
}

func suggestOIDCUsername(ctx context.Context, db *database.Store, raw string) string {
	base := normalizeOIDCUsernameCandidate(raw)
	if oidcUsernameAvailable(ctx, db, base) {
		return base
	}
	for i := 0; i < 32; i++ {
		digits, err := rand.Int(rand.Reader, big.NewInt(9000))
		if err != nil {
			break
		}
		suffix := digits.Int64() + 1000
		trimmed := base
		if len(trimmed)+4 > util.MaxUsernameLength {
			trimmed = trimmed[:util.MaxUsernameLength-4]
		}
		candidate := trimmed + fmt.Sprint(suffix)
		if oidcUsernameAvailable(ctx, db, candidate) {
			return candidate
		}
	}
	return "user"
}

func normalizeOIDCUsernameCandidate(raw string) string {
	base := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(raw, "@")))
	if strings.Contains(base, "@") {
		base = strings.SplitN(base, "@", 2)[0]
	}
	base = strings.ToLower(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return -1
	}, base))
	base = strings.Trim(base, "-")
	if len(base) > util.MaxUsernameLength {
		base = base[:util.MaxUsernameLength]
	}
	if len(base) < util.MinUsernameLength {
		base = "user"
	}
	return base
}

func oidcUsernameAvailable(ctx context.Context, db *database.Store, username string) bool {
	if util.ValidateUsername(username) != nil || util.IsReservedName(username) {
		return false
	}
	var exists int
	err := database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, "SELECT 1 FROM users WHERE username = ?", username).Scan(&exists)
	return err == sql.ErrNoRows
}

// buildOIDCCallbackURL constructs the absolute callback URL for this request.
// It goes through BuildURL (AI.md requirements) rather than reading Host and
// X-Forwarded-Proto directly: this URL is registered with the external identity
// provider, so a forged Host header from an untrusted peer would otherwise send
// the provider's redirect - and the authorization code in it - to an attacker.
func buildOIDCCallbackURL(r *http.Request, provider string) string {
	return util.BuildURL(r, "/server/auth/oidc/"+provider+"/callback")
}

// deriveUsernameFromClaims creates a sanitized username candidate from OIDC claims.
func deriveUsernameFromClaims(claims *service.OIDCClaims, provider string) string {
	if claims.PreferredUsername != "" {
		return normalizeOIDCUsernameCandidate(claims.PreferredUsername)
	}
	if claims.Email != "" {
		return normalizeOIDCUsernameCandidate(claims.Email)
	}
	if claims.Name != "" {
		return normalizeOIDCUsernameCandidate(claims.Name)
	}
	return normalizeOIDCUsernameCandidate(provider + "_user")
}

func oidcAllowsCustomUsername(cfg *service.OIDCProviderConfig) bool {
	if cfg == nil || cfg.UsernameResolution.AllowCustomOnFirstLogin == nil {
		return true
	}
	return *cfg.UsernameResolution.AllowCustomOnFirstLogin
}

func updateExternalUserRole(ctx context.Context, db *database.Store, userID int64, role string) error {
	role, err := models.NormalizeRoleName(role)
	if err != nil {
		return err
	}
	roleID, err := (&models.RoleModel{Store: db}).IDByName(role)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, db, database.TimeoutWrite, `UPDATE users SET role=?,role_id=?,updated_at=? WHERE id=?`, role, roleID, dbtime.FormatSQLTimestamp(time.Now()), userID)
	return err
}

// sanitizeUsername lowercases ASCII letters and keeps alphanumeric + safe punctuation.
func sanitizeUsername(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		// lowercase ASCII upper
		if ch >= 'A' && ch <= 'Z' {
			ch |= 0x20
		}
		if ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_' || ch == '-' || ch == '.' {
			out = append(out, ch)
		}
	}
	if len(out) == 0 {
		return "user"
	}
	return string(out)
}

// splitEmail returns [localPart, domain] for an email address.
func splitEmail(email string) []string {
	idx := len(email) - 1
	for idx >= 0 && email[idx] != '@' {
		idx--
	}
	if idx <= 0 {
		return []string{email, ""}
	}
	return []string{email[:idx], email[idx+1:]}
}
