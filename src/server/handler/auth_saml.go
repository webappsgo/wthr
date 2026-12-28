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
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"
	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

const samlStateCookie = "saml_login_state"
const samlAPIPendingSessionTTLSeconds = 300

type pendingSAMLLogin struct {
	Provider  string
	RequestID string
	Expires   time.Time
}

type pendingSAMLIdentity struct {
	Provider            string
	ProviderType        string
	ExternalID          string
	NameID              string
	Email               string
	Name                string
	Username            string
	Groups              []string
	Role                string
	IsAdmin             bool
	RequireAdminMFA     bool
	AdminID             int64
	SessionIndex        string
	APIRelayState       string
	OIDCAPIRequestID    string
	OIDCSessionState    *service.OIDCSessionState
	Expires             time.Time
	UsernameMode        string
	AllowCustomUsername bool
	SuggestedUsername   string
	UsernameBlocked     bool
}

// SAMLAuthHandler implements browser SSO and shares the existing external
// username confirmation URL with OIDC.
type SAMLAuthHandler struct {
	DB         *database.Store
	Service    *service.SAMLService
	OIDC       *OIDCAuthHandler
	mu         sync.Mutex
	requests   map[string]pendingSAMLLogin
	identities map[string]pendingSAMLIdentity
}

func (h *SAMLAuthHandler) ShowProviders(w http.ResponseWriter, r *http.Request) {
	if h.Service == nil || !h.Service.Enabled() {
		http.NotFound(w, r)
		return
	}
	providers := make([]map[string]string, 0)
	for _, provider := range h.Service.Providers() {
		if !provider.Enabled {
			continue
		}
		label := provider.DisplayName
		if label == "" {
			label = provider.Name
		}
		providers = append(providers, map[string]string{"Name": provider.Name, "DisplayName": label})
	}
	if len(providers) == 0 {
		http.NotFound(w, r)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/saml_providers.tmpl", PublicTemplateData(r, map[string]interface{}{"providers": providers}))
}

func (h *SAMLAuthHandler) StartLogin(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")
	if !h.Service.Enabled() {
		http.Error(w, Translate(r, "errors.saml.authentication_disabled"), http.StatusServiceUnavailable)
		return
	}
	cfg, err := h.Service.Provider(provider)
	if err != nil || !cfg.Enabled {
		http.NotFound(w, r)
		return
	}
	sp, err := h.Service.ServiceProvider(r.Context(), cfg, util.BuildURL(r, "/"))
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	if sp.GetSSOBindingLocation(saml.HTTPRedirectBinding) == "" {
		h.failed(w, r, provider)
		return
	}
	state, err := service.GenerateState()
	if err != nil {
		http.Error(w, Translate(r, "errors.saml.login_begin_failed"), http.StatusInternalServerError)
		return
	}
	request, err := sp.MakeAuthenticationRequest(sp.GetSSOBindingLocation(saml.HTTPRedirectBinding), saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	h.mu.Lock()
	if h.requests == nil {
		h.requests = make(map[string]pendingSAMLLogin)
	}
	h.prune()
	h.requests[state] = pendingSAMLLogin{Provider: provider, RequestID: request.ID, Expires: time.Now().Add(10 * time.Minute)}
	h.mu.Unlock()
	redirect, err := request.Redirect(state, sp)
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: samlStateCookie, Value: state, Path: "/server/auth/saml/", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

func (h *SAMLAuthHandler) StartAPILogin(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")
	if !h.Service.Enabled() {
		RespondError(w, r, http.StatusServiceUnavailable, "SAML_DISABLED", Translate(r, "errors.service_unavailable"))
		return
	}
	if cfg, err := h.Service.Provider(provider); err != nil || !cfg.Enabled {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "error.not_found"))
		return
	}
	recorder := httptest.NewRecorder()
	h.StartLogin(recorder, r)
	if recorder.Code != http.StatusFound {
		RespondNegotiatedData(w, r, recorder.Code, map[string]interface{}{"ok": false, "error": "SAML_START_FAILED"})
		return
	}
	var relayState string
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == samlStateCookie {
			relayState = cookie.Value
			break
		}
	}
	if relayState == "" {
		RespondError(w, r, http.StatusInternalServerError, "SAML_START_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	h.mu.Lock()
	pending, ok := h.requests[relayState]
	h.mu.Unlock()
	if !ok || pending.Provider != provider {
		RespondError(w, r, http.StatusInternalServerError, "SAML_START_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	requestID, err := models.GenerateSecureToken(32)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "SAML_START_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	expires := dbtime.FormatSQLTimestamp(time.Now().Add(5 * time.Minute))
	_, err = database.ExecContext(r.Context(), database.GetServerStore(), database.TimeoutWrite, `INSERT INTO saml_api_requests(request_id,authn_request_id,provider_name,relay_state,client_binding,expires_at) VALUES(?,?,?,?,?,?)`, requestID, pending.RequestID, provider, relayState, samlAPIClientBinding(r), expires)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "SAML_START_FAILED", Translate(r, "errors.common.internal_error"))
		return
	}
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": serverroute.SAMLAPILoginResponse{RedirectURL: recorder.Header().Get("Location"), RequestID: requestID}})
}

func (h *SAMLAuthHandler) ListAPIProviders(w http.ResponseWriter, r *http.Request) {
	if !h.Service.Enabled() {
		RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": []serverroute.SAMLAPIProvider{}})
		return
	}
	items := make([]serverroute.SAMLAPIProvider, 0)
	for _, provider := range h.Service.Providers() {
		if !provider.Enabled {
			continue
		}
		items = append(items, serverroute.SAMLAPIProvider{Name: provider.Name, DisplayName: provider.DisplayName})
	}
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": items})
}

func (h *SAMLAuthHandler) ExchangeAPILogin(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	provider := chi.URLParam(r, "provider")
	var request serverroute.SAMLAPIExchangeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request); err != nil || request.RequestID == "" {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.invalid_request"))
		return
	}
	var clientBinding, codeHash, sessionToken, expires string
	var completed, usernameRequired, consumed bool
	err := database.QueryRowContext(r.Context(), database.GetServerStore(), database.TimeoutSimpleSelect, `SELECT client_binding,code_hash,session_token,completed,username_required,consumed,expires_at FROM saml_api_requests WHERE request_id=? AND provider_name=?`, request.RequestID, provider).Scan(&clientBinding, &codeHash, &sessionToken, &completed, &usernameRequired, &consumed, &expires)
	if err == sql.ErrNoRows {
		RespondError(w, r, http.StatusGone, "EXPIRED", Translate(r, "errors.invalid_request"))
		return
	}
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	if !time.Now().Before(parseSAMLAPITime(expires)) {
		_, _ = database.ExecContext(r.Context(), database.GetServerStore(), database.TimeoutWrite, `DELETE FROM saml_api_requests WHERE request_id=?`, request.RequestID)
		RespondError(w, r, http.StatusGone, "EXPIRED", Translate(r, "errors.invalid_request"))
		return
	}
	if clientBinding != samlAPIClientBinding(r) {
		RespondError(w, r, http.StatusForbidden, "FORBIDDEN", Translate(r, "errors.invalid_request"))
		return
	}
	if consumed {
		RespondError(w, r, http.StatusGone, "ALREADY_EXCHANGED", Translate(r, "errors.invalid_request"))
		return
	}
	if !completed {
		RespondNegotiatedData(w, r, http.StatusAccepted, map[string]interface{}{"ok": true, "data": serverroute.SAMLAPIExchangeResponse{Status: "pending", UsernameConfirmationRequired: &usernameRequired}})
		return
	}
	if request.Code != "" {
		sum := sha256.Sum256([]byte(request.Code))
		if hex.EncodeToString(sum[:]) != codeHash {
			RespondError(w, r, http.StatusForbidden, "FORBIDDEN", Translate(r, "errors.invalid_request"))
			return
		}
	}
	clearSessionToken, decryptErr := decryptSAMLAPISessionToken(sessionToken)
	if decryptErr != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	response, responseErr := samlAPIExchangeResponse(database.GetUsersStore(), clearSessionToken)
	if responseErr != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	result, err := database.ExecContext(r.Context(), database.GetServerStore(), database.TimeoutWrite, `UPDATE saml_api_requests SET consumed=1 WHERE request_id=? AND consumed=0 AND completed=1`, request.RequestID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.common.internal_error"))
		return
	}
	if n, _ := result.RowsAffected(); n != 1 {
		RespondError(w, r, http.StatusGone, "ALREADY_EXCHANGED", Translate(r, "errors.invalid_request"))
		return
	}
	RespondNegotiatedData(w, r, http.StatusOK, map[string]interface{}{"ok": true, "data": response})
}

func samlAPIExchangeResponse(db *database.Store, token string) (serverroute.SAMLAPIExchangeResponse, error) {
	userSession, userSessionErr := (&models.SessionModel{Store: db}).GetByID(token)
	if userSessionErr == nil {
		if userSession.Data != nil && userSession.Data["auth_stage"] == authPendingStageTwoFactor {
			return serverroute.SAMLAPIExchangeResponse{RequiresTwoFactor: true, PartialToken: token, ExpiresIn: samlAPIPendingSessionTTLSeconds}, nil
		}
		return serverroute.SAMLAPIExchangeResponse{SessionToken: token}, nil
	}
	if _, adminSessionErr := (&models.AdminSessionModel{Store: db}).GetSession(token); adminSessionErr != nil {
		return serverroute.SAMLAPIExchangeResponse{}, adminSessionErr
	}
	return serverroute.SAMLAPIExchangeResponse{SessionToken: token}, nil
}

// APIAuthMiddleware accepts API tokens and the one-time session tokens issued
// by SAML API exchange for the SAML logout endpoint.
func (h *SAMLAuthHandler) APIAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := strings.TrimSpace(r.Header.Get("Authorization"))
		parts := strings.SplitN(header, " ", 2)
		if len(parts) != 2 || parts[0] != "Bearer" || parts[1] == "" {
			RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.invalid_request"))
			return
		}
		token := parts[1]
		if middleware.DetectTokenType(token) == middleware.TokenTypeAdmin || middleware.DetectTokenType(token) == middleware.TokenTypeUser {
			middleware.TokenAuthMiddleware(database.GetServerStore(), database.GetUsersStore())(next).ServeHTTP(w, r)
			return
		}
		if adminSession, err := (&models.AdminSessionModel{Store: database.GetServerStore()}).GetSession(token); err == nil {
			admin, loadErr := (&models.AdminModel{Store: database.GetUsersStore()}).GetByID(adminSession.AdminID)
			if loadErr == nil && admin.IsActive {
				ctx := reqctx.SetValue(r.Context(), "admin_id", int(admin.ID))
				ctx = reqctx.SetValue(ctx, "admin", admin)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		if userSession, err := (&models.UserSessionModel{Store: database.GetUsersStore()}).GetSession(token); err == nil {
			user, loadErr := (&models.UserModel{Store: database.GetUsersStore()}).GetByID(int64(userSession.UserID))
			if loadErr == nil && user.IsActive && !user.IsBanned {
				ctx := reqctx.SetValue(r.Context(), middleware.UserContextKey, user)
				ctx = reqctx.SetValue(ctx, middleware.UserIDContextKey, int(user.ID))
				ctx = reqctx.SetValue(ctx, middleware.SessionContextKey, &models.Session{ID: token, UserID: int(user.ID)})
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
		}
		RespondError(w, r, http.StatusUnauthorized, "TOKEN_INVALID", Translate(r, "errors.invalid_request"))
	})
}

func samlAPIClientBinding(r *http.Request) string {
	sum := sha256.Sum256([]byte(util.TrustedGetClientIP(r) + "\x00" + r.UserAgent()))
	return hex.EncodeToString(sum[:])
}

func parseSAMLAPITime(value string) time.Time {
	parsed, ok := dbtime.ParseStoredTimestampText(value)
	if !ok {
		return time.Time{}
	}
	return parsed
}

func markSAMLAPIRequest(ctx context.Context, relayState, sessionToken string) (string, error) {
	if relayState == "" {
		return "", nil
	}
	code, err := models.GenerateSecureToken(32)
	if err != nil {
		return "", err
	}
	sealedSessionToken, err := encryptSAMLAPISessionToken(sessionToken)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(code))
	result, err := database.ExecContext(ctx, database.GetServerStore(), database.TimeoutWrite, `UPDATE saml_api_requests SET completed=1,username_required=0,session_token=?,code_hash=? WHERE relay_state=? AND completed=0 AND expires_at>?`, sealedSessionToken, hex.EncodeToString(sum[:]), relayState, dbtime.FormatSQLTimestamp(time.Now()))
	if err != nil {
		return "", err
	}
	if affected, _ := result.RowsAffected(); affected != 1 {
		return "", errors.New("SAML API request is no longer active")
	}
	return code, nil
}

func encryptSAMLAPISessionToken(token string) (string, error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil || strings.TrimSpace(cfg.Server.Security.EncryptionKey) == "" {
		return "", errors.New("SAML API token encryption is not configured")
	}
	return util.EncryptAtRest(cfg.Server.Security.EncryptionKey, token)
}

func decryptSAMLAPISessionToken(token string) (string, error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil || strings.TrimSpace(cfg.Server.Security.EncryptionKey) == "" {
		return "", errors.New("SAML API token encryption is not configured")
	}
	return util.DecryptAtRest(cfg.Server.Security.EncryptionKey, token)
}

func markSAMLAPIUsernameRequired(ctx context.Context, relayState string) error {
	if relayState == "" {
		return nil
	}
	_, err := database.ExecContext(ctx, database.GetServerStore(), database.TimeoutWrite, `UPDATE saml_api_requests SET username_required=1 WHERE relay_state=? AND completed=0`, relayState)
	return err
}

func (h *SAMLAuthHandler) Metadata(w http.ResponseWriter, r *http.Request) {
	provider := chi.URLParam(r, "provider")
	cfg, err := h.Service.Provider(provider)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	sp, err := h.Service.ServiceProvider(r.Context(), cfg, util.BuildURL(r, "/"))
	if err != nil {
		http.Error(w, Translate(r, "errors.saml.metadata_unavailable"), http.StatusServiceUnavailable)
		return
	}
	data, err := service.MarshalSAMLMetadataWithPreviousCertificate(sp, cfg.ActivePreviousSPCertificate(time.Now()))
	if err != nil {
		http.Error(w, Translate(r, "errors.saml.metadata_unavailable"), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/samlmetadata+xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(data)
}

func (h *SAMLAuthHandler) ACS(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	provider := chi.URLParam(r, "provider")
	if !h.Service.Enabled() {
		http.Error(w, Translate(r, "errors.saml.authentication_disabled"), http.StatusServiceUnavailable)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, Translate(r, "errors.common.post_required"), http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	if err := r.ParseForm(); err != nil {
		h.failed(w, r, provider)
		return
	}
	cfg, err := h.Service.Provider(provider)
	if err != nil || !cfg.Enabled {
		h.failed(w, r, provider)
		return
	}
	state := r.Form.Get("RelayState")
	apiRelayState := ""
	possibleRequestIDs := []string{}
	if state != "" {
		apiRequestID := ""
		stateCookie, cookieErr := r.Cookie(samlStateCookie)
		if cookieErr != nil || stateCookie.Value != state {
			apiErr := database.QueryRowContext(r.Context(), database.GetServerStore(), database.TimeoutSimpleSelect, `SELECT request_id FROM saml_api_requests WHERE provider_name=? AND relay_state=? AND completed=0`, provider, state).Scan(&apiRequestID)
			if apiErr != nil {
				h.failed(w, r, provider)
				return
			}
			apiRelayState = state
		}
		h.mu.Lock()
		request, ok := h.requests[state]
		delete(h.requests, state)
		h.mu.Unlock()
		if !ok && apiRelayState != "" {
			var authnRequestID, expiry string
			if dbErr := database.QueryRowContext(r.Context(), database.GetServerStore(), database.TimeoutSimpleSelect, `SELECT authn_request_id,expires_at FROM saml_api_requests WHERE request_id=? AND provider_name=?`, apiRequestID, provider).Scan(&authnRequestID, &expiry); dbErr == nil && time.Now().Before(parseSAMLAPITime(expiry)) {
				request = pendingSAMLLogin{Provider: provider, RequestID: authnRequestID, Expires: parseSAMLAPITime(expiry)}
				ok = true
			}
		}
		if !ok || request.Provider != provider || time.Now().After(request.Expires) {
			h.failed(w, r, provider)
			return
		}
		possibleRequestIDs = append(possibleRequestIDs, request.RequestID)
		http.SetCookie(w, &http.Cookie{Name: samlStateCookie, Value: "", Path: "/server/auth/saml/", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	} else if !cfg.AllowIDPInitiated {
		h.failed(w, r, provider)
		return
	}
	sp, err := h.Service.ServiceProvider(r.Context(), cfg, util.BuildURL(r, "/"))
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	acsRequest := r.Clone(r.Context())
	acsRequest.URL, err = url.Parse(util.BuildURL(r, r.URL.Path))
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	assertion, err := h.Service.ParseResponse(sp, cfg, acsRequest, possibleRequestIDs)
	if err != nil || assertion == nil || assertion.Subject == nil || assertion.Subject.NameID == nil || assertion.Subject.NameID.Value == "" {
		h.failed(w, r, provider)
		return
	}
	externalID := assertion.Subject.NameID.Value
	if cfg.WantAssertionsSigned && !assertion.SignaturePresent {
		h.failed(w, r, provider)
		return
	}
	attributes := make(map[string][]string)
	for _, statement := range assertion.AttributeStatements {
		for _, attr := range statement.Attributes {
			attributes[attr.Name] = append(attributes[attr.Name], attr.Values...)
		}
	}
	get := func(name string) string {
		if v := attributes[name]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if assertion.Subject.NameID.Format == string(saml.TransientNameIDFormat) {
		externalID = get(cfg.AttributeMapping.ExternalID)
		if externalID == "" {
			h.failed(w, r, provider)
			return
		}
	}
	if !models.ValidExternalIdentityID(externalID) {
		h.failed(w, r, provider)
		return
	}
	username := get(cfg.AttributeMapping.Username)
	email := get(cfg.AttributeMapping.Email)
	name := get(cfg.AttributeMapping.Name)
	groups := attributes[cfg.AttributeMapping.Groups]
	role := mappedSAMLRole(groups, cfg.RoleMapping)
	sessionIndex := ""
	if len(assertion.AuthnStatements) > 0 {
		sessionIndex = assertion.AuthnStatements[0].SessionIndex
	}
	usersDB := database.GetUsersStore()
	var demotedUserID int64
	var demotedAdminUsername string
	duplicateIdentity, identityErr := (&models.AdminModel{Store: usersDB}).HasDuplicateExternalIdentity("saml:"+provider, externalID)
	if identityErr != nil || duplicateIdentity {
		h.failed(w, r, provider)
		return
	}
	if samlGroupMatch(groups, cfg.AdminGroups) {
		var adminID int64
		adminErr := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT admin_id FROM admin_saml_mappings WHERE provider_name=? AND external_id=?`, provider, externalID).Scan(&adminID)
		if adminErr == sql.ErrNoRows {
			adminErr = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM admins WHERE source=? AND external_id=?`, "saml:"+provider, externalID).Scan(&adminID)
		}
		if adminErr == sql.ErrNoRows {
			if err := markSAMLAPIUsernameRequired(r.Context(), apiRelayState); err != nil {
				h.failed(w, r, provider)
				return
			}
			pending, tokenErr := models.GenerateSecureToken(32)
			if tokenErr != nil {
				h.failed(w, r, provider)
				return
			}
			h.mu.Lock()
			if h.identities == nil {
				h.identities = make(map[string]pendingSAMLIdentity)
			}
			h.prune()
			h.identities[pending] = pendingSAMLIdentity{Provider: provider, ExternalID: externalID, NameID: assertion.Subject.NameID.Value, Email: email, Name: name, Username: username, Groups: groups, IsAdmin: true, SessionIndex: sessionIndex, APIRelayState: apiRelayState, Expires: time.Now().Add(10 * time.Minute), UsernameMode: cfg.UsernameResolution.Mode, AllowCustomUsername: samlAllowsCustomUsername(cfg)}
			h.mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: pending, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
			http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
			return
		}
		if adminErr != nil {
			h.failed(w, r, provider)
			return
		}
		if err := service.EnableExternalAdmin(r.Context(), usersDB, database.GetServerStore(), adminID, "saml:"+provider, externalID, provider, util.TrustedGetClientIP(r), r.UserAgent(), groups); err != nil {
			h.failed(w, r, provider)
			return
		}
		admin, loadErr := (&models.AdminModel{Store: usersDB}).GetByID(adminID)
		if loadErr != nil || !admin.IsActive {
			http.Error(w, Translate(r, "errors.admin.account_unavailable"), http.StatusForbidden)
			return
		}
		mfaStatus, mfaErr := models.AdminTOTPStatusFor(usersDB, adminID)
		hasPasskeys, passkeyErr := (&models.AdminPasskeyModel{Store: usersDB}).HasPasskeys(adminID)
		if mfaErr != nil || passkeyErr != nil {
			h.failed(w, r, provider)
			return
		}
		if hasPasskeys && !mfaStatus.Enabled {
			http.Error(w, Translate(r, "errors.auth.passkey_local_flow_required"), http.StatusForbidden)
			return
		}
		if mfaStatus.Enabled {
			h.beginSAMLAdminMFA(w, r, pendingSAMLIdentity{Provider: provider, ExternalID: externalID, NameID: assertion.Subject.NameID.Value, Email: email, Name: name, Groups: groups, IsAdmin: true, RequireAdminMFA: true, AdminID: adminID, SessionIndex: sessionIndex, APIRelayState: apiRelayState})
			return
		}
		groupsJSON, _ := json.Marshal(groups)
		now := dbtime.FormatSQLTimestamp(time.Now())
		if _, syncErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `UPDATE admin_saml_mappings SET email=?,name=?,groups_json=?,last_sync_at=?,updated_at=? WHERE provider_name=? AND external_id=? AND admin_id=?`, email, name, string(groupsJSON), now, now, provider, externalID, adminID); syncErr != nil {
			h.failed(w, r, provider)
			return
		}
		h.createAdminSession(w, r, usersDB, admin, pendingSAMLIdentity{Provider: provider, ExternalID: externalID, NameID: assertion.Subject.NameID.Value, SessionIndex: sessionIndex, APIRelayState: apiRelayState})
		return
	}
	transition, transitionErr := service.DemoteExternalAdmin(r.Context(), usersDB, database.GetServerStore(), "saml:"+provider, externalID, provider, util.TrustedGetClientIP(r), r.UserAgent())
	if transitionErr != nil {
		h.failed(w, r, provider)
		return
	}
	if transition.AdminFound {
		demotedUserID = transition.UserID
		demotedAdminUsername = transition.AdminUsername
	}
	duplicateUserIdentity, userIdentityErr := (&models.UserModel{Store: usersDB}).HasDuplicateExternalIdentity("saml:"+provider, externalID)
	if userIdentityErr != nil || duplicateUserIdentity {
		h.failed(w, r, provider)
		return
	}
	userID := demotedUserID
	if userID == 0 {
		err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT user_id FROM user_saml_mappings WHERE provider_name = ? AND external_id = ?`, provider, externalID).Scan(&userID)
		if err == sql.ErrNoRows {
			err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE source=? AND external_id=?`, "saml:"+provider, externalID).Scan(&userID)
		}
	}
	if err == sql.ErrNoRows {
		if !cfg.AutoRegister {
			http.Error(w, Translate(r, "errors.saml.account_not_provisioned"), http.StatusForbidden)
			return
		}
		if err := markSAMLAPIUsernameRequired(r.Context(), apiRelayState); err != nil {
			h.failed(w, r, provider)
			return
		}
		pending, tokenErr := models.GenerateSecureToken(32)
		if tokenErr != nil {
			h.failed(w, r, provider)
			return
		}
		if demotedAdminUsername != "" {
			username = demotedAdminUsername
		}
		h.mu.Lock()
		if h.identities == nil {
			h.identities = make(map[string]pendingSAMLIdentity)
		}
		h.prune()
		h.identities[pending] = pendingSAMLIdentity{Provider: provider, ExternalID: externalID, NameID: assertion.Subject.NameID.Value, Email: email, Name: name, Username: username, Groups: groups, Role: role, SessionIndex: sessionIndex, APIRelayState: apiRelayState, Expires: time.Now().Add(10 * time.Minute), UsernameMode: cfg.UsernameResolution.Mode, AllowCustomUsername: samlAllowsCustomUsername(cfg)}
		h.mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: pending, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
		http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
		return
	}
	if err != nil {
		h.failed(w, r, provider)
		return
	}
	var active, banned bool
	if err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, "SELECT is_active, is_banned FROM users WHERE id = ?", userID).Scan(&active, &banned); err != nil || !active || banned {
		http.Error(w, Translate(r, "errors.auth.account_unavailable"), http.StatusForbidden)
		return
	}
	if err := h.syncMapping(r.Context(), usersDB, userID, provider, externalID, email, name, groups, role); err != nil {
		h.failed(w, r, provider)
		return
	}
	h.createSAMLUserSession(w, r, usersDB, userID, pendingSAMLIdentity{Provider: provider, ExternalID: externalID, NameID: assertion.Subject.NameID.Value, SessionIndex: sessionIndex, APIRelayState: apiRelayState})
}

func (h *SAMLAuthHandler) beginSAMLAdminMFA(w http.ResponseWriter, r *http.Request, pending pendingSAMLIdentity) {
	token, err := models.GenerateSecureToken(32)
	if err != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	pending.Expires = time.Now().Add(10 * time.Minute)
	h.mu.Lock()
	if h.identities == nil {
		h.identities = make(map[string]pendingSAMLIdentity)
	}
	h.prune()
	h.identities[token] = pending
	h.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: token, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
}

func (h *SAMLAuthHandler) ShowExternalUsername(w http.ResponseWriter, r *http.Request) {
	pending, ok := h.pendingIdentity(r)
	if requestID := r.URL.Query().Get("request_id"); requestID != "" && (!ok || pending.OIDCAPIRequestID != requestID) {
		ok = false
		h.mu.Lock()
		for token, candidate := range h.identities {
			if candidate.OIDCAPIRequestID == requestID && time.Now().Before(candidate.Expires) {
				pending, ok = candidate, true
				http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: token, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
				break
			}
		}
		h.mu.Unlock()
		if ok {
			http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
			return
		}
	}
	if !ok {
		h.OIDC.ShowExternalUsername(w, r)
		return
	}
	username := normalizeSAMLUsername(pending.Username, pending.Email)
	available := availableSAMLUsername(r.Context(), database.GetUsersStore(), username)
	if pending.IsAdmin {
		available = util.ValidateAdminUsername(username) == nil && availableSAMLAdminUsername(r.Context(), database.GetUsersStore(), username)
	}
	message := ""
	pending.UsernameBlocked = false
	if pending.UsernameMode == "reject_if_conflict" {
		if !available {
			username = ""
			message = "This account cannot be created automatically; contact the administrator"
			pending.UsernameBlocked = true
			logSecurityAudit(r, "user.external_username_conflict", pending.Provider, "candidate unavailable")
		}
	} else if !available {
		if pending.IsAdmin {
			username = suggestSAMLAdminUsername(r.Context(), database.GetUsersStore(), username)
		} else {
			username = suggestSAMLUsername(r.Context(), database.GetUsersStore(), username)
		}
	}
	pending.SuggestedUsername = username
	if cookie, err := r.Cookie("saml_pending_identity"); err == nil {
		h.mu.Lock()
		h.identities[cookie.Value] = pending
		h.mu.Unlock()
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": username, "RequireAdminMFA": pending.RequireAdminMFA, "IsAdmin": pending.IsAdmin, "AllowCustomUsername": pending.AllowCustomUsername, "UsernameBlocked": pending.UsernameBlocked, "error": message}))
}

func samlAllowsCustomUsername(cfg *service.SAMLProviderConfig) bool {
	if cfg == nil || cfg.UsernameResolution.AllowCustomOnFirstLogin == nil {
		return true
	}
	return *cfg.UsernameResolution.AllowCustomOnFirstLogin
}

func (h *SAMLAuthHandler) CompleteExternalUsername(w http.ResponseWriter, r *http.Request) {
	pending, ok := h.pendingIdentity(r)
	if !ok {
		h.OIDC.CompleteExternalUsername(w, r)
		return
	}
	if pending.RequireAdminMFA {
		h.completeSAMLAdminMFA(w, r, pending)
		return
	}
	username := strings.TrimSpace(r.PostFormValue("username"))
	usersDB := database.GetUsersStore()
	if !pending.AllowCustomUsername && username != pending.SuggestedUsername {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": pending.SuggestedUsername, "IsAdmin": pending.IsAdmin, "AllowCustomUsername": false, "UsernameBlocked": pending.UsernameBlocked, "error": Translate(r, "errors.server.this_account_cannot_be_created_automatically_contact")}))
		return
	}
	if pending.IsAdmin {
		h.completeSAMLAdminUsername(w, r, pending, username, r.PostFormValue("password"), r.PostFormValue("confirm_password"), usersDB)
		return
	}
	if util.ValidateUsername(username) != nil || !availableSAMLUsername(r.Context(), usersDB, username) {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": username, "error": Translate(r, "errors.server.choose_a_valid_available_username")}))
		return
	}
	ctx := r.Context()
	token, err := models.GenerateSecureToken(32)
	if err != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	hash, err := models.HashPassword(token)
	if err != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	now := dbtime.FormatSQLTimestamp(time.Now())
	email := pending.Email
	if email == "" {
		email = username + "@" + pending.Provider + ".saml"
	}
	name := pending.Name
	if name == "" {
		name = username
	}
	role := pending.Role
	var roleErr error
	if role == "" {
		role, roleErr = models.ConfiguredDefaultRole()
		if roleErr != nil {
			h.failed(w, r, pending.Provider)
			return
		}
	}
	role, roleErr = models.NormalizeRoleName(role)
	if roleErr != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	roleID, roleErr := (&models.RoleModel{Store: usersDB}).IDByName(role)
	if roleErr != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	var userID int64
	writeStage := "user"
	err = usersDB.Write(ctx, func(tx *sql.Tx) error {
		groups, _ := json.Marshal(pending.Groups)
		result, err := tx.ExecContext(ctx, `INSERT INTO users (username,email,display_name,password_hash,role,role_id,is_active,created_at,updated_at,source,external_id,groups,last_sync) VALUES (?,?,?,?,?,?,1,?,?,?,?,?,?)`, username, email, name, hash, role, roleID, now, now, "saml:"+pending.Provider, pending.ExternalID, string(groups), now)
		if err != nil {
			return err
		}
		userID, err = result.LastInsertId()
		if err != nil {
			writeStage = "id"
			return err
		}
		writeStage = "mapping"
		_, err = tx.ExecContext(ctx, `INSERT INTO user_saml_mappings (user_id,provider_name,external_id,email,name,groups_json,last_sync_at) VALUES (?,?,?,?,?,?,?)`, userID, pending.Provider, pending.ExternalID, email, name, string(groups), now)
		return err
	})
	if err != nil && writeStage == "user" {
		middleware.RenderHTML(w, r, http.StatusConflict, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": suggestSAMLUsername(ctx, usersDB, username), "error": Translate(r, "errors.server.that_username_is_unavailable_choose_another")}))
		return
	}
	if err != nil {
		h.failed(w, r, pending.Provider)
		return
	}
	h.consumePending(r)
	http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	h.createSAMLUserSession(w, r, usersDB, userID, pending)
}

func (h *SAMLAuthHandler) completeSAMLAdminMFA(w http.ResponseWriter, r *http.Request, pending pendingSAMLIdentity) {
	valid, err := VerifyAdminTOTP(database.GetUsersStore(), pending.AdminID, strings.TrimSpace(r.PostFormValue("two_factor_code")), r.PostFormValue("use_recovery_key") == "true")
	if err != nil || !valid {
		middleware.RenderHTML(w, r, http.StatusUnauthorized, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.pages.verify_administrator_sign_in"), "RequireAdminMFA": true, "error": Translate(r, "errors.user.public.invalid_two_factor_code")}))
		return
	}
	h.consumePending(r)
	http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	admin, err := (&models.AdminModel{Store: database.GetUsersStore()}).GetByID(pending.AdminID)
	if err != nil || !admin.IsActive {
		http.Error(w, Translate(r, "errors.admin.account_unavailable"), http.StatusForbidden)
		return
	}
	h.createAdminSession(w, r, database.GetUsersStore(), admin, pending)
}

func (h *SAMLAuthHandler) completeSAMLAdminUsername(w http.ResponseWriter, r *http.Request, pending pendingSAMLIdentity, username, password, confirmPassword string, db *database.Store) {
	if util.ValidateAdminUsername(username) != nil || !availableSAMLAdminUsername(r.Context(), db, username) {
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": suggestSAMLAdminUsername(r.Context(), db, username), "IsAdmin": true, "error": Translate(r, "errors.auth.external_admin_username_invalid")}))
		return
	}
	if models.ValidatePassword(password) != nil || password != confirmPassword {
		messageKey := "errors.auth.external_admin_password_mismatch"
		if password == confirmPassword {
			messageKey = "errors.common.password_policy_invalid"
		}
		middleware.RenderHTML(w, r, http.StatusBadRequest, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": username, "IsAdmin": true, "error": Translate(r, messageKey)}))
		return
	}
	if !samlGroupMatch(pending.Groups, func() []string {
		cfg, _ := h.Service.Provider(pending.Provider)
		if cfg == nil {
			return nil
		}
		return cfg.AdminGroups
	}()) {
		h.failed(w, r, pending.Provider)
		return
	}
	var existing int
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT 1 FROM admin_saml_mappings WHERE provider_name=? AND external_id=?`, pending.Provider, pending.ExternalID).Scan(&existing); err == nil {
		h.failed(w, r, pending.Provider)
		return
	}
	email := strings.TrimSpace(pending.Email)
	if email == "" {
		email = username + "@" + pending.Provider + ".saml"
	}
	var emailExists int
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT 1 FROM admins WHERE email=?`, email).Scan(&emailExists); err == nil {
		email = username + "@" + pending.Provider + ".saml"
	}
	admin, err := (&models.AdminModel{Store: db}).CreateAdminAccount(username, email, password, false)
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusConflict, "page/external_username.tmpl", PublicTemplateData(r, map[string]interface{}{"title": Translate(r, "auth.external_username.title"), "username": suggestSAMLAdminUsername(r.Context(), db, username), "IsAdmin": true, "error": Translate(r, "errors.auth.external_admin_create_failed")}))
		return
	}
	if !requiresEmailVerification() {
		if err := setAdminEmailVerified(db, admin.ID); err != nil {
			_ = (&models.AdminModel{Store: db}).DeleteAdminAccount(admin.ID)
			h.failed(w, r, pending.Provider)
			return
		}
		admin.EmailVerified = true
	}
	groups, _ := json.Marshal(pending.Groups)
	now := dbtime.FormatSQLTimestamp(time.Now())
	if _, err = database.ExecContext(r.Context(), db, database.TimeoutWrite, `INSERT INTO admin_saml_mappings (admin_id,provider_name,external_id,email,name,groups_json,created_at,updated_at,last_sync_at) VALUES (?,?,?,?,?,?,?,?,?)`, admin.ID, pending.Provider, pending.ExternalID, email, pending.Name, string(groups), now, now, now); err != nil {
		_ = (&models.AdminModel{Store: db}).DeleteAdminAccount(admin.ID)
		h.failed(w, r, pending.Provider)
		return
	}
	h.consumePending(r)
	http.SetCookie(w, &http.Cookie{Name: "saml_pending_identity", Value: "", Path: "/server/auth/external/username", MaxAge: -1, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
	h.createAdminSession(w, r, db, admin, pending)
}

func availableSAMLAdminUsername(ctx context.Context, db *database.Store, name string) bool {
	if util.ValidateAdminUsername(name) != nil {
		return false
	}
	var exists int
	return database.QueryRowContext(ctx, db, database.TimeoutSimpleSelect, `SELECT 1 FROM admins WHERE username=?`, name).Scan(&exists) == sql.ErrNoRows
}

func suggestSAMLAdminUsername(ctx context.Context, db *database.Store, raw string) string {
	base := normalizeOIDCUsernameCandidate(raw)
	if availableSAMLAdminUsername(ctx, db, base) {
		return base
	}
	for i := 0; i < 32; i++ {
		n, err := rand.Int(rand.Reader, big.NewInt(9000))
		if err != nil {
			break
		}
		suffix := fmt.Sprint(n.Int64() + 1000)
		trimmed := base
		if len(trimmed)+len(suffix) > util.MaxUsernameLength {
			trimmed = trimmed[:util.MaxUsernameLength-len(suffix)]
		}
		candidate := strings.TrimRight(trimmed, "-") + suffix
		if availableSAMLAdminUsername(ctx, db, candidate) {
			return candidate
		}
	}
	return "serveradmin"
}

func samlGroupMatch(actual, allowed []string) bool {
	for _, group := range actual {
		for _, candidate := range allowed {
			if group == candidate {
				return true
			}
		}
	}
	return false
}

func (h *SAMLAuthHandler) pendingIdentity(r *http.Request) (pendingSAMLIdentity, bool) {
	cookie, err := r.Cookie("saml_pending_identity")
	if err != nil {
		return pendingSAMLIdentity{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.identities[cookie.Value]
	if !ok || time.Now().After(p.Expires) {
		delete(h.identities, cookie.Value)
		return pendingSAMLIdentity{}, false
	}
	return p, true
}
func (h *SAMLAuthHandler) consumePending(r *http.Request) {
	if c, e := r.Cookie("saml_pending_identity"); e == nil {
		h.mu.Lock()
		delete(h.identities, c.Value)
		h.mu.Unlock()
	}
}
func (h *SAMLAuthHandler) prune() {
	now := time.Now()
	for k, v := range h.requests {
		if now.After(v.Expires) {
			delete(h.requests, k)
		}
	}
	for k, v := range h.identities {
		if now.After(v.Expires) {
			delete(h.identities, k)
		}
	}
}
func (h *SAMLAuthHandler) failed(w http.ResponseWriter, r *http.Request, provider string) {
	now := dbtime.FormatSQLTimestamp(time.Now())
	_, _ = database.ExecContext(r.Context(), database.GetServerStore(), database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,user_agent,source,status,error) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`, ulid.Make().String(), now, "external", provider, "saml.login_failed", "saml_provider", provider, util.TrustedGetClientIP(r), r.UserAgent(), "web", "failure", "SAML authentication failed")
	http.Error(w, Translate(r, "errors.saml.authentication_failed"), http.StatusUnauthorized)
}
func (h *SAMLAuthHandler) syncMapping(ctx context.Context, db *database.Store, userID int64, provider, externalID, email, name string, groups []string, role string) error {
	b, _ := json.Marshal(groups)
	now := dbtime.FormatSQLTimestamp(time.Now())
	if _, err := database.ExecContext(ctx, db, database.TimeoutWrite, `UPDATE user_saml_mappings SET email=?,name=?,groups_json=?,last_sync_at=? WHERE provider_name=? AND external_id=? AND user_id=?`, email, name, string(b), now, provider, externalID, userID); err != nil {
		return err
	}
	roleID, err := (&models.RoleModel{Store: db}).IDByName(role)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(ctx, db, database.TimeoutWrite,
		`UPDATE users SET role=?,role_id=?,source=?,external_id=?,groups=?,last_sync=?,updated_at=? WHERE id=?`,
		role, roleID, "saml:"+provider, externalID, string(b), now, now, userID)
	return err
}
func (h *SAMLAuthHandler) createSAMLUserSession(w http.ResponseWriter, r *http.Request, db *database.Store, userID int64, identity pendingSAMLIdentity) {
	locked, lockErr := accountLockedForIP(db, models.OwnerTypeUser, userID, util.TrustedGetClientIP(r), time.Now())
	if lockErr != nil {
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusServiceUnavailable)
		return
	}
	if locked {
		h.failed(w, r, identity.Provider)
		return
	}
	if identity.APIRelayState != "" {
		user, err := (&models.UserModel{Store: db}).GetByID(userID)
		if err != nil {
			h.failed(w, r, identity.Provider)
			return
		}
		hasPasskeys, err := userHasPasskeys(db, userID)
		if err != nil {
			h.failed(w, r, identity.Provider)
			return
		}
		if user.TwoFactorEnabled || hasPasskeys {
			pending, err := createPendingTwoFactorSessionWithTTL(db, userID, samlAPIPendingSessionTTLSeconds, "saml:"+identity.Provider)
			if err != nil {
				h.failed(w, r, identity.Provider)
				return
			}
			pending.Data["saml_provider"] = identity.Provider
			pending.Data["saml_external_id"] = identity.ExternalID
			pending.Data["saml_name_id"] = identity.NameID
			pending.Data["saml_session_index"] = identity.SessionIndex
			if err := (&models.SessionModel{Store: db}).UpdateData(pending.ID, pending.Data); err != nil {
				_ = (&models.SessionModel{Store: db}).DeleteSession(pending.ID)
				h.failed(w, r, identity.Provider)
				return
			}
			code, err := markSAMLAPIRequest(r.Context(), identity.APIRelayState, pending.ID)
			if err != nil {
				_ = (&models.SessionModel{Store: db}).DeleteSession(pending.ID)
				h.failed(w, r, identity.Provider)
				return
			}
			h.renderSAMLAPIComplete(w, r, identity.APIRelayState, code)
			return
		}
	}
	duration := middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge
	sessionModel := &models.SessionModel{Store: db}
	session, err := sessionModel.CreateUserLoginSessionWithMetadata(userID, int(duration.Seconds()), "saml:"+identity.Provider, util.TrustedGetClientIP(r), r.UserAgent())
	if err != nil {
		http.Error(w, Translate(r, "errors.auth.session_create_failed"), http.StatusInternalServerError)
		return
	}
	tokenHash := sha256.Sum256([]byte(session.ID))
	var sessionRowID int64
	err = database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT id FROM user_sessions WHERE token_hash=?`, hex.EncodeToString(tokenHash[:])).Scan(&sessionRowID)
	if err != nil {
		_ = sessionModel.DeleteSession(session.ID)
		http.Error(w, Translate(r, "errors.auth.session_create_failed"), http.StatusInternalServerError)
		return
	}
	nameID := identity.NameID
	if nameID == "" {
		nameID = identity.ExternalID
	}
	_, err = database.ExecContext(r.Context(), db, database.TimeoutWrite, `INSERT INTO user_saml_sessions(session_id,provider_name,external_id,name_id,session_index) VALUES(?,?,?,?,?)`, sessionRowID, identity.Provider, identity.ExternalID, nameID, identity.SessionIndex)
	if err != nil {
		_ = sessionModel.DeleteSession(session.ID)
		http.Error(w, Translate(r, "errors.auth.session_create_failed"), http.StatusInternalServerError)
		return
	}
	code, err := markSAMLAPIRequest(r.Context(), identity.APIRelayState, session.ID)
	if err != nil {
		_ = sessionModel.DeleteSession(session.ID)
		http.Error(w, Translate(r, "errors.auth.session_create_failed"), http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, duration))
	if identity.APIRelayState != "" {
		h.renderSAMLAPIComplete(w, r, identity.APIRelayState, code)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func attachSAMLMappingAfterTwoFactor(db *database.Store, pending *models.Session, token string) error {
	if pending == nil || pending.Data == nil || pending.Data["saml_provider"] == nil {
		return nil
	}
	provider, _ := pending.Data["saml_provider"].(string)
	externalID, _ := pending.Data["saml_external_id"].(string)
	nameID, _ := pending.Data["saml_name_id"].(string)
	sessionIndex, _ := pending.Data["saml_session_index"].(string)
	if provider == "" || externalID == "" {
		return errors.New("invalid SAML pending session metadata")
	}
	tokenHash := sha256.Sum256([]byte(token))
	var sessionRowID int64
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `SELECT id FROM user_sessions WHERE token_hash=?`, hex.EncodeToString(tokenHash[:])).Scan(&sessionRowID); err != nil {
		return err
	}
	if nameID == "" {
		nameID = externalID
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `INSERT INTO user_saml_sessions(session_id,provider_name,external_id,name_id,session_index) VALUES(?,?,?,?,?)`, sessionRowID, provider, externalID, nameID, sessionIndex)
	return err
}

func (h *SAMLAuthHandler) createAdminSession(w http.ResponseWriter, r *http.Request, db *database.Store, admin *models.Admin, identity pendingSAMLIdentity) {
	locked, lockErr := accountLockedForIP(db, models.OwnerTypeAdmin, admin.ID, util.TrustedGetClientIP(r), time.Now())
	if lockErr != nil {
		http.Error(w, Translate(r, "errors.auth.unavailable"), http.StatusServiceUnavailable)
		return
	}
	if locked {
		h.failed(w, r, identity.Provider)
		return
	}
	duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
	providerType := identity.ProviderType
	if providerType == "" {
		providerType = "saml"
	}
	groupsJSON, _ := json.Marshal(identity.Groups)
	now := dbtime.FormatSQLTimestamp(time.Now())
	if _, err := database.ExecContext(r.Context(), db, database.TimeoutWrite, `UPDATE admins SET source=?,external_id=?,groups_json=?,last_sync_at=?,updated_at=? WHERE id=?`, providerType+":"+identity.Provider, identity.ExternalID, string(groupsJSON), now, now, admin.ID); err != nil {
		http.Error(w, Translate(r, "errors.admin.identity_sync_failed"), http.StatusInternalServerError)
		return
	}
	session, err := createFullAdminSession(db, database.GetServerStore(), admin.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, providerType+":"+identity.Provider, "password")
	if err != nil {
		http.Error(w, Translate(r, "errors.admin.session_create_failed"), http.StatusInternalServerError)
		return
	}
	if providerType == "oidc" && identity.OIDCSessionState != nil {
		sealed, sealErr := service.SealOIDCSessionState(session.SessionID, *identity.OIDCSessionState)
		if sealErr != nil || (&models.AdminSessionModel{Store: database.GetServerStore()}).UpdateData(session.SessionID, map[string]interface{}{"oidc_session_state": sealed}) != nil {
			_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			http.Error(w, Translate(r, "errors.admin.session_create_failed"), http.StatusInternalServerError)
			return
		}
	}
	if providerType == "saml" {
		nameID := identity.NameID
		if nameID == "" {
			nameID = identity.ExternalID
		}
		_, err = database.ExecContext(r.Context(), database.GetServerStore(), database.TimeoutWrite, `INSERT INTO admin_saml_sessions(session_id,provider_name,external_id,name_id,session_index) VALUES(?,?,?,?,?)`, session.ID, identity.Provider, identity.ExternalID, nameID, identity.SessionIndex)
		if err != nil {
			_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			http.Error(w, Translate(r, "errors.admin.session_create_failed"), http.StatusInternalServerError)
			return
		}
	}
	code, err := markSAMLAPIRequest(r.Context(), identity.APIRelayState, session.SessionID)
	if err != nil {
		_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
		http.Error(w, Translate(r, "errors.admin.session_create_failed"), http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, session.SessionID, duration))
	if identity.OIDCAPIRequestID != "" && h.OIDC != nil {
		h.OIDC.pendingMu.Lock()
		request := h.OIDC.apiRequests[identity.OIDCAPIRequestID]
		h.OIDC.pendingMu.Unlock()
		code, ok := h.OIDC.completeOIDCAPIRequest(identity.OIDCAPIRequestID, session.SessionID, false)
		if !ok {
			_ = (&models.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			http.Error(w, Translate(r, "errors.auth.signin_request_expired"), http.StatusGone)
			return
		}
		h.OIDC.consumePendingIdentity(r)
		if request != nil {
			renderOIDCAPIReturn(w, r, identity.Provider, identity.OIDCAPIRequestID, code)
			return
		}
		http.Error(w, Translate(r, "errors.auth.signin_request_expired"), http.StatusGone)
		return
	}
	if identity.APIRelayState != "" {
		h.renderSAMLAPIComplete(w, r, identity.APIRelayState, code)
		return
	}
	cfg := config.GetGlobalConfig()
	adminPath := "/server/administration"
	if cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}
	http.Redirect(w, r, adminPath, http.StatusSeeOther)
}

func (h *SAMLAuthHandler) renderSAMLAPIComplete(w http.ResponseWriter, r *http.Request, relayState, code string) {
	var requestID string
	if err := database.QueryRowContext(r.Context(), database.GetServerStore(), database.TimeoutSimpleSelect, `SELECT request_id FROM saml_api_requests WHERE relay_state=?`, relayState).Scan(&requestID); err != nil {
		http.Error(w, Translate(r, "errors.saml.signin_complete"), http.StatusOK)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	title := Translate(r, "auth.saml.api_complete_title")
	middleware.RenderHTML(w, r, http.StatusOK, "page/saml_api_complete.tmpl", PublicTemplateData(r, map[string]interface{}{"title": title, "RequestID": requestID, "Code": code}))
}
func normalizeSAMLUsername(candidate, email string) string {
	if strings.TrimSpace(candidate) == "" {
		candidate = email
	}
	return normalizeOIDCUsernameCandidate(candidate)
}
func mappedSAMLRole(groups []string, mapping map[string][]string) string {
	groupSet := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		groupSet[group] = struct{}{}
	}
	for _, role := range []string{"admin", "moderator", "user"} {
		for _, group := range mapping[role] {
			if _, ok := groupSet[group]; ok {
				return role
			}
		}
	}
	return "user"
}
func availableSAMLUsername(ctx context.Context, db *database.Store, name string) bool {
	return oidcUsernameAvailable(ctx, db, name)
}
func suggestSAMLUsername(ctx context.Context, db *database.Store, base string) string {
	return suggestOIDCUsername(ctx, db, normalizeSAMLUsername(base, ""))
}
