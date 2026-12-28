package handler

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
	"unicode"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"

	"github.com/go-chi/chi/v5"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/patrickmn/go-cache"
)

const (
	passkeyCeremonyCookieName = "weather_passkey_session"
	passkeyCeremonyTTL        = 15 * time.Minute
	passkeyChallengeTTL       = 5 * time.Minute
	passkeyKindLogin          = "login"
	passkeyKindTwoFactor      = "two_factor"
	passkeyKindRegistration   = "registration"
)

func recordPasskeyLoginFailure(db *database.Store, ownerType string, ownerID int64, clientIP string) error {
	if ownerID <= 0 || config.IsIPAllowlisted(clientIP) {
		return nil
	}
	return models.RecordAccountLoginFailure(db, ownerType, ownerID, time.Now().UTC())
}

var passkeyCeremonyCache = cache.New(passkeyCeremonyTTL, 30*time.Minute)

type PasskeyHandler struct {
	DB *database.Store
}

type passkeyCeremonyState struct {
	Kind                string
	OwnerType           string
	UserID              int64
	PendingSessionToken string
	Name                string
	RPID                string
	SessionData         webauthn.SessionData
}

type passkeyWebSessionContextKey struct{}

type passkeyWebAuthMethodContextKey struct{}

func isPasskeyWebSessionRequest(r *http.Request) bool {
	webSession, _ := r.Context().Value(passkeyWebSessionContextKey{}).(bool)
	return webSession
}

func createPasskeyUserLoginResponse(db *database.Store, user *models.User, webSession bool, clientIP string) (*AuthLoginResponse, error) {
	if webSession {
		return createFullAuthSession(db, user, clientIP)
	}
	return createFullAPIAuthToken(db, user, clientIP)
}

type passkeyRegistrationStartRequest = route.PasskeyRegistrationStartRequest
type passkeyChallengeRequest = route.PasskeyChallengeRequest
type passkeySummary = route.PasskeySummary

type passkeyUser struct {
	user        *models.User
	credentials []webauthn.Credential
	userHandle  []byte
}

func (u *passkeyUser) WebAuthnID() []byte {
	return append([]byte(nil), u.userHandle...)
}

func (u *passkeyUser) WebAuthnName() string {
	if strings.TrimSpace(u.user.DisplayName) != "" {
		return strings.TrimSpace(u.user.DisplayName)
	}
	return u.user.Username
}

func (u *passkeyUser) WebAuthnDisplayName() string {
	if strings.TrimSpace(u.user.DisplayName) != "" {
		return strings.TrimSpace(u.user.DisplayName)
	}
	return u.user.Username
}

func (u *passkeyUser) WebAuthnCredentials() []webauthn.Credential {
	return u.credentials
}

func NewPasskeyHandler(db *database.Store) *PasskeyHandler {
	return &PasskeyHandler{DB: db}
}

func (h *PasskeyHandler) loadWebAuthnUser(user *models.User, rpIDs ...string) (*passkeyUser, error) {
	rpID := ""
	if len(rpIDs) != 0 {
		rpID = rpIDs[0]
	} else {
		var err error
		rpID, err = models.DefaultPasskeyRPID()
		if err != nil {
			return nil, err
		}
	}
	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	credentials, err := passkeyModel.ListCredentialsByUserIDForRPID(user.ID, rpID)
	if err != nil {
		return nil, err
	}
	handle, err := models.EnsureWebAuthnUserHandle(h.DB, "user", user.ID, rpID)
	if err != nil {
		return nil, err
	}
	return &passkeyUser{user: user, credentials: credentials, userHandle: handle}, nil
}

func (h *PasskeyHandler) buildWebAuthn(r *http.Request) (*webauthn.WebAuthn, error) {
	return buildWebAuthnFromEnvelope(passkeyEnvelopeFromRequest(r))
}

func passkeyRequestRPID(r *http.Request) (string, error) {
	_, rpID, err := passkeyOriginParts(passkeyEnvelopeFromRequest(r))
	return rpID, err
}

func setPasskeyCeremonyCookie(w http.ResponseWriter, r *http.Request, token string, ttl time.Duration) {
	http.SetCookie(w, &http.Cookie{
		Name:     passkeyCeremonyCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		Secure:   requestUsesHTTPS(r),
		HttpOnly: true,
	})
}

func clearPasskeyCeremonyCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     passkeyCeremonyCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		Secure:   requestUsesHTTPS(r),
		HttpOnly: true,
	})
}

func loadPasskeyCeremonyState(r *http.Request) (*passkeyCeremonyState, string, error) {
	cookie, err := r.Cookie(passkeyCeremonyCookieName)
	if err != nil || cookie == nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, "", fmt.Errorf("passkey session not found")
	}
	token := cookie.Value

	rawState, found := passkeyCeremonyCache.Get(token)
	if !found {
		return nil, "", fmt.Errorf("passkey session expired")
	}

	state, ok := rawState.(*passkeyCeremonyState)
	if !ok || state == nil {
		return nil, "", fmt.Errorf("invalid passkey session")
	}

	return state, token, nil
}

func storePasskeyCeremonyState(w http.ResponseWriter, r *http.Request, state *passkeyCeremonyState) (string, error) {
	token, err := models.GenerateSessionID()
	if err != nil {
		return "", fmt.Errorf("failed to generate passkey session: %w", err)
	}

	ttl := passkeyCeremonyTTL
	if state.Kind == passkeyKindRegistration {
		ttl = passkeyChallengeTTL
	}
	passkeyCeremonyCache.Set(token, state, ttl)
	if state.Kind == passkeyKindRegistration {
		registerUserPasskeyCeremony(state.UserID, token)
	}
	setPasskeyCeremonyCookie(w, r, token, ttl)
	return token, nil
}

func isPasskeyFormRequest(r *http.Request) bool {
	return strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/x-www-form-urlencoded") ||
		strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/form-data")
}

func hasControlCharacters(value string) bool {
	for _, char := range value {
		if unicode.IsControl(char) {
			return true
		}
	}
	return false
}

func cloneRequestWithBody(r *http.Request, body []byte) *http.Request {
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	return req
}

func (h *PasskeyHandler) passkeyLookupForRP(rawID []byte, rpID string) (webauthn.User, error) {
	ownerType, ownerID, err := models.FindPasskeyCredentialOwner(h.DB, rpID, rawID)
	if err != nil {
		return nil, fmt.Errorf("credential not found")
	}
	if ownerType == "admin" {
		admin, err := (&models.AdminModel{Store: h.DB}).GetByID(ownerID)
		if err != nil || admin == nil || !admin.IsActive {
			return nil, fmt.Errorf("credential not found")
		}
		return loadWebAuthnAdminUser(h.DB, admin, rpID)
	}
	user, err := (&models.UserModel{Store: h.DB}).GetByID(ownerID)
	if err != nil || validateAuthUser(user) != nil {
		return nil, fmt.Errorf("credential not found")
	}
	return h.loadWebAuthnUser(user, rpID)
}

// @Summary List passkeys
// @Description List all registered passkeys for the authenticated user.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "Passkey list"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/security/passkeys [get]
func (h *PasskeyHandler) ListPasskeys(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	passkeys, err := passkeyModel.ListByUserID(user.ID)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}

	summaries := make([]route.PasskeySummary, 0, len(passkeys))
	for _, passkey := range passkeys {
		summaries = append(summaries, passkeySummary{
			ID:         passkey.ID,
			Name:       passkey.Name,
			CreatedAt:  passkey.CreatedAt,
			LastUsedAt: passkey.LastUsedAt,
			PendingAck: passkey.PendingAck,
		})
	}

	writeJSON(w, http.StatusOK, route.PasskeyListResponse{Passkeys: summaries})
}

// AcknowledgeRecoveryKeys activates the pending passkey after the user confirms
// that the one-time recovery keys were saved.
func (h *PasskeyHandler) AcknowledgeRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	var acknowledgementID string
	var acknowledged bool
	if isPasskeyFormRequest(r) {
		if err := r.ParseForm(); err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}
		acknowledgementID = strings.TrimSpace(r.FormValue("acknowledgement_id"))
		acknowledged = r.FormValue("acknowledged") == "true" || r.FormValue("acknowledged") == "on"
	} else {
		var req route.PasskeyRecoveryAcknowledgeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
			return
		}
		acknowledgementID = strings.TrimSpace(req.AcknowledgementID)
		acknowledged = req.Acknowledged
	}
	if !acknowledged {
		writeTranslatedAPIError(w, r, http.StatusConflict, "errors.server.recovery_key_acknowledgement_is_required")
		return
	}
	if err := models.AcknowledgePendingUserMFA(h.DB, user.ID, acknowledgementID); err != nil {
		writeTranslatedAPIError(w, r, http.StatusConflict, "errors.server.invalid_or_expired_acknowledgement")
		return
	}
	if isPasskeyFormRequest(r) {
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, route.PasskeyRecoveryAcknowledgeResponse{Status: "active"})
}

// StartPasskeyRegistration begins a single-use WebAuthn challenge bound to
// this authenticated user. The same handler serves the session-authenticated
// form route and the Bearer-authenticated API route.
func (h *PasskeyHandler) StartPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	var req passkeyRegistrationStartRequest
	if isPasskeyFormRequest(r) {
		if err := r.ParseForm(); err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}
		req.CurrentPassword = strings.TrimSpace(r.FormValue("current_password"))
		req.Name = strings.TrimSpace(r.FormValue("name"))
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	h.startPasskeyRegistration(w, r, user, req)
}

func (h *PasskeyHandler) startPasskeyRegistration(w http.ResponseWriter, r *http.Request, user *models.User, req passkeyRegistrationStartRequest) {
	if strings.TrimSpace(req.CurrentPassword) == "" {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.name_and_password_are_required")
		return
	}

	userModel := &models.UserModel{Store: h.DB}
	if !userModel.CheckPassword(user, req.CurrentPassword) {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_password")
		return
	}
	invalidateUserPasskeyRegistration(user.ID)
	if err := models.CancelPendingUserTOTP(h.DB, user.ID); err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}
	if err := models.CancelPendingUserPasskey(h.DB, user.ID); err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}

	rpID, err := passkeyRequestRPID(r)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}
	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}
	waUser, err := h.loadWebAuthnUser(user, rpID)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}

	exclusions := make([]protocol.CredentialDescriptor, 0, len(waUser.credentials))
	for _, credential := range waUser.credentials {
		exclusions = append(exclusions, credential.Descriptor())
	}

	options, sessionData, err := wa.BeginRegistration(
		waUser,
		webauthn.WithAuthenticatorSelection(protocol.AuthenticatorSelection{
			UserVerification: protocol.VerificationRequired,
			ResidentKey:      protocol.ResidentKeyRequirementRequired,
		}),
		webauthn.WithResidentKeyRequirement(protocol.ResidentKeyRequirementRequired),
		webauthn.WithExclusions(exclusions),
	)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	challengeID, err := storePasskeyCeremonyState(w, r, &passkeyCeremonyState{
		Kind:        passkeyKindRegistration,
		OwnerType:   models.OwnerTypeUser,
		UserID:      user.ID,
		RPID:        rpID,
		Name:        req.Name,
		SessionData: *sessionData,
	})
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_start_registration")
		return
	}

	writeJSON(w, http.StatusOK, route.PasskeyRegistrationStartResponse{ChallengeID: challengeID, Options: options})
}

// CompletePasskeyRegistration consumes the ceremony challenge and stores a
// credential as pending until the user acknowledges the recovery-key set.
func (h *PasskeyHandler) CompletePasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	var req struct {
		ChallengeID string          `json:"challenge_id"`
		Credential  json.RawMessage `json:"credential"`
		Name        string          `json:"name"`
	}
	if isPasskeyFormRequest(r) {
		if err := r.ParseForm(); err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}
		req.ChallengeID = strings.TrimSpace(r.FormValue("challenge_id"))
		req.Name = strings.TrimSpace(r.FormValue("name"))
		req.Credential = json.RawMessage(r.FormValue("credential"))
	} else if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	if strings.TrimSpace(req.ChallengeID) == "" || len(req.Credential) == 0 || !json.Valid(req.Credential) || strings.TrimSpace(req.Name) == "" {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	h.finishPasskeyRegistration(w, r, user, req.ChallengeID, req.Name, req.Credential)
}

func (h *PasskeyHandler) finishPasskeyRegistration(w http.ResponseWriter, r *http.Request, user *models.User, challengeID, name string, body []byte) {
	state, token, err := loadPasskeyCeremonyState(r)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}
	rpID, rpErr := passkeyRequestRPID(r)
	if rpErr != nil || state.Kind != passkeyKindRegistration || state.OwnerType != models.OwnerTypeUser || state.UserID != user.ID || state.RPID != rpID {
		consumePasskeyCeremonyToken(token, state)
		clearPasskeyCeremonyCookie(w, r)
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_registration_session")
		return
	}
	if challengeID != "" && subtle.ConstantTimeCompare([]byte(token), []byte(challengeID)) != 1 {
		consumePasskeyCeremonyToken(token, state)
		clearPasskeyCeremonyCookie(w, r)
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_registration_session")
		return
	}
	consumePasskeyCeremonyToken(token, state)
	clearPasskeyCeremonyCookie(w, r)
	if strings.TrimSpace(name) == "" {
		name = state.Name
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 || hasControlCharacters(name) {
		writeTranslatedAPIError(w, r, http.StatusUnprocessableEntity, "errors.passkey.invalid_name")
		return
	}

	waUser, err := h.loadWebAuthnUser(user, rpID)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
		return
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_initialize_passkeys")
		return
	}

	credentialRequest := cloneRequestWithBody(r, body)
	credentialRequest.Header.Set("Content-Type", "application/json")
	credential, err := wa.FinishRegistration(waUser, state.SessionData, credentialRequest)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	passkey, recoveryKeys, acknowledgementID, err := passkeyModel.CreatePendingUserPasskeyForRPID(user.ID, name, rpID, credential)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	response := route.PasskeyRegistrationCompleteResponse{
		Message:           Translate(r, "success.auth.passkey_registered"),
		Status:            "pending_ack",
		RecoveryKeys:      recoveryKeys,
		AcknowledgementID: acknowledgementID,
		Passkey: route.PasskeySummary{
			ID:         passkey.ID,
			Name:       passkey.Name,
			CreatedAt:  passkey.CreatedAt,
			LastUsedAt: passkey.LastUsedAt,
			PendingAck: passkey.PendingAck,
		},
	}
	writeJSON(w, http.StatusOK, response)
}

// @Summary Delete passkey
// @Description Delete a registered passkey by ID.
// @Tags User
// @Security BearerAuth
// @Param passkey_id path string true "Passkey ID"
// @Param body body object true "Current password"
// @Success 204 "Passkey deleted"
// @Failure 401 {object} map[string]interface{} "Wrong password or not authenticated"
// @Failure 404 {object} map[string]interface{} "Passkey not found"
// @Router /api/v1/users/security/passkeys/{passkey_id} [delete]
func (h *PasskeyHandler) DeletePasskey(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	var currentPassword string
	if isPasskeyFormRequest(r) {
		if err := r.ParseForm(); err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}
		currentPassword = strings.TrimSpace(r.FormValue("current_password"))
	} else {
		var req struct {
			CurrentPassword string `json:"current_password"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, fmt.Errorf("current password is required"))
			return
		}
		currentPassword = strings.TrimSpace(req.CurrentPassword)
	}
	if currentPassword == "" {
		writePasskeyError(w, r, http.StatusBadRequest, fmt.Errorf("current password is required"))
		return
	}
	if !(&models.UserModel{Store: h.DB}).CheckPassword(user, currentPassword) {
		writePasskeyError(w, r, http.StatusUnauthorized, fmt.Errorf("invalid password"))
		return
	}

	passkeyID := strings.TrimSpace(chi.URLParam(r, "passkey_id"))
	if _, err := uuid.Parse(passkeyID); err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_passkey_id")
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	if err := passkeyModel.DeleteByID(user.ID, passkeyID); err != nil {
		status := http.StatusInternalServerError
		if isPasskeyNotFound(err) {
			status = http.StatusNotFound
		}
		writePasskeyError(w, r, status, err)
		return
	}

	if isPasskeyFormRequest(r) {
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// @Summary Begin passkey auth challenge
// @Description Start a passwordless passkey login challenge or continue a password login with its single-use partial_token.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body route.PasskeyChallengeRequest false "Optional partial token for passkey MFA after password login"
// @Success 200 {object} map[string]interface{} "WebAuthn request options"
// @Failure 500 {object} map[string]interface{} "Server error"
// @Router /api/v1/server/auth/passkey/challenge [post]
func (h *PasskeyHandler) BeginPasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/server/auth/passkey/challenge" {
		if !middleware.ValidateCSRFRequest(r) {
			http.Error(w, Translate(r, "errors.forbidden"), http.StatusForbidden)
			return
		}
	}
	var req passkeyChallengeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !strings.Contains(err.Error(), "EOF") {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	if r.URL.Path == "/server/auth/passkey/challenge" && strings.TrimSpace(req.PartialToken) == "" {
		if partialCookie, cookieErr := r.Cookie(authPartialSessionCookieName); cookieErr == nil {
			req.PartialToken = partialCookie.Value
		}
	}

	rpID, err := passkeyRequestRPID(r)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}
	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_initialize_passkeys")
		return
	}

	if strings.TrimSpace(req.PartialToken) != "" {
		partial, err := (&models.PartialSessionModel{Store: h.DB}).Get(req.PartialToken)
		if err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}
		var owner webauthn.User
		var ownerErr error
		switch partial.OwnerType {
		case models.OwnerTypeUser:
			user, loadErr := (&models.UserModel{Store: h.DB}).GetByID(partial.OwnerID)
			if loadErr != nil || validateAuthUser(user) != nil {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			owner, ownerErr = h.loadWebAuthnUser(user, rpID)
		case models.OwnerTypeAdmin:
			_, allowed := adminMFASettings()
			if !allowed["passkeys"] {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			admin, loadErr := (&models.AdminModel{Store: h.DB}).GetByID(partial.OwnerID)
			if loadErr != nil || admin == nil || !admin.IsActive {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			owner, ownerErr = loadWebAuthnAdminUser(h.DB, admin, rpID)
		default:
			ownerErr = fmt.Errorf("invalid partial-session owner")
		}
		if ownerErr != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
			return
		}
		if len(owner.WebAuthnCredentials()) == 0 {
			writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.no_passkeys_registered")
			return
		}
		options, sessionData, err := wa.BeginLogin(owner, webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}

		challengeID, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
			Kind:                passkeyKindTwoFactor,
			OwnerType:           partial.OwnerType,
			UserID:              partial.OwnerID,
			RPID:                rpID,
			PendingSessionToken: req.PartialToken,
			SessionData:         *sessionData,
		})
		if err != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_start_challenge")
			return
		}

		writeJSON(w, http.StatusOK, route.PasskeyChallengeResponse{Options: options, ChallengeID: challengeID})
		return
	}

	options, sessionData, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	challengeID, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
		Kind:        passkeyKindLogin,
		RPID:        rpID,
		SessionData: *sessionData,
	})
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_start_challenge")
		return
	}

	writeJSON(w, http.StatusOK, route.PasskeyChallengeResponse{Options: options, ChallengeID: challengeID})
}

// @Summary Verify passkey auth
// @Description Complete WebAuthn authentication and return the resolved account's 24-hour login Bearer token.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body route.PasskeyVerifyRequest true "Challenge ID and WebAuthn assertion"
// @Success 200 {object} map[string]interface{} "24-hour login Bearer token returned in data.token"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Verification failed"
// @Router /api/v1/server/auth/passkey/verify [post]
func (h *PasskeyHandler) VerifyPasskey(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request route.PasskeyVerifyRequest
	if err := decoder.Decode(&request); err != nil || strings.TrimSpace(request.ChallengeID) == "" || len(request.Credential) == 0 || !json.Valid(request.Credential) {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_request_body")
		return
	}
	body := request.Credential
	token := strings.TrimSpace(request.ChallengeID)
	state, err := loadPasskeyCeremonyByToken(token)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.passkey_sign_in_failed")
		return
	}
	rpID, rpErr := passkeyRequestRPID(r)
	if rpErr != nil || state.RPID != rpID {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.passkey_sign_in_failed")
		return
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_initialize_passkeys")
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	userModel := &models.UserModel{Store: h.DB}

	var (
		user       *models.User
		admin      *models.Admin
		credential *webauthn.Credential
		response   *AuthLoginResponse
	)

	switch state.Kind {
	case passkeyKindLogin:
		parsed, parseErr := protocol.ParseCredentialRequestResponse(cloneRequestWithBody(r, body))
		if parseErr != nil {
			writePasskeyError(w, r, http.StatusBadRequest, parseErr)
			return
		}

		waResolvedUser, resolvedCredential, validateErr := wa.ValidatePasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
			return h.passkeyLookupForRP(rawID, rpID)
		}, state.SessionData, parsed)
		if validateErr != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, validateErr)
			return
		}

		credential = resolvedCredential
		switch resolvedOwner := waResolvedUser.(type) {
		case *passkeyUser:
			user = resolvedOwner.user
			locked, lockErr := accountLockedForIP(h.DB, models.OwnerTypeUser, user.ID, util.TrustedGetClientIP(r), time.Now())
			if lockErr != nil || locked {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.authentication_failed_please_try_again")
				return
			}
			response, err = createPasskeyUserLoginResponse(h.DB, user, isPasskeyWebSessionRequest(r), util.TrustedGetClientIP(r))
		case *adminPasskeyUser:
			admin = resolvedOwner.admin
			locked, lockErr := accountLockedForIP(h.DB, models.OwnerTypeAdmin, admin.ID, util.TrustedGetClientIP(r), time.Now())
			if lockErr != nil || locked {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.authentication_failed_please_try_again")
				return
			}
			if required, _ := adminMFASettings(); required {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.reauthentication_required")
				return
			}
			response, err = createFullAPIAdminToken(h.DB, admin, util.TrustedGetClientIP(r))
		default:
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_resolve_user")
			return
		}
		if err != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_create_session")
			return
		}
	case passkeyKindTwoFactor:
		if state.OwnerType == models.OwnerTypeAdmin {
			_, allowed := adminMFASettings()
			if !allowed["passkeys"] {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			partial, partialErr := (&models.PartialSessionModel{Store: h.DB}).Get(state.PendingSessionToken)
			if partialErr != nil || partial.OwnerType != models.OwnerTypeAdmin || partial.OwnerID != state.UserID {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			if isPasskeyWebSessionRequest(r) {
				if authMethod, ok := r.Context().Value(passkeyWebAuthMethodContextKey{}).(*string); ok && authMethod != nil {
					*authMethod = partial.Source
				}
			}
			admin, adminErr := (&models.AdminModel{Store: h.DB}).GetByID(partial.OwnerID)
			if adminErr != nil || admin == nil || !admin.IsActive {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			locked, lockErr := accountLockedForIP(h.DB, models.OwnerTypeAdmin, admin.ID, util.TrustedGetClientIP(r), time.Now())
			if lockErr != nil || locked {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			waAdmin, loadErr := loadWebAuthnAdminUser(h.DB, admin, rpID)
			if loadErr != nil {
				writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
				return
			}
			credential, err = wa.FinishLogin(waAdmin, state.SessionData, cloneRequestWithBody(r, body))
			if err != nil {
				if persistErr := recordPasskeyLoginFailure(h.DB, models.OwnerTypeAdmin, admin.ID, util.TrustedGetClientIP(r)); persistErr != nil {
					logLoginPersistenceFailure("record_admin_passkey_failure", persistErr)
					writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.authentication_is_unavailable")
					return
				}
				writePasskeyError(w, r, http.StatusUnauthorized, err)
				return
			}
			response, err = completePasskeyTwoFactorAdminAPILogin(h.DB, partial, admin, util.TrustedGetClientIP(r))
			if err != nil {
				writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
				return
			}
			break
		}
		pendingSession, sessionErr := loadPendingTwoFactorSession(h.DB, state.PendingSessionToken)
		if sessionErr != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, sessionErr)
			return
		}

		user, err = userModel.GetByID(int64(pendingSession.UserID))
		if err != nil {
			writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
			return
		}
		if err := validateAuthUser(user); err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}
		locked, lockErr := accountLockedForIP(h.DB, models.OwnerTypeUser, user.ID, util.TrustedGetClientIP(r), time.Now())
		if lockErr != nil || locked {
			writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.invalid_session_token")
			return
		}

		waUser, loadErr := h.loadWebAuthnUser(user, rpID)
		if loadErr != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_load_passkeys")
			return
		}

		credential, err = wa.FinishLogin(waUser, state.SessionData, cloneRequestWithBody(r, body))
		if err != nil {
			if persistErr := recordPasskeyLoginFailure(h.DB, models.OwnerTypeUser, user.ID, util.TrustedGetClientIP(r)); persistErr != nil {
				logLoginPersistenceFailure("record_user_passkey_failure", persistErr)
				writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.authentication_is_unavailable")
				return
			}
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}
		if err := passkeyModel.UpdateCredentialForRPID(user.ID, rpID, credential); err != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_update_passkey")
			return
		}

		if isPasskeyWebSessionRequest(r) {
			response, err = completePasskeyTwoFactorSession(h.DB, pendingSession, user, util.TrustedGetClientIP(r), attachSAMLMappingAfterTwoFactor)
		} else {
			response, err = completePasskeyTwoFactorAPILogin(h.DB, pendingSession, user, util.TrustedGetClientIP(r))
		}
		if err != nil {
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_create_session")
			return
		}
	default:
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.passkey.invalid_session")
		return
	}

	if state.Kind == passkeyKindLogin && user != nil {
		if err := passkeyModel.UpdateCredentialForRPID(user.ID, rpID, credential); err != nil {
			if response.LoginTokenID > 0 {
				_ = (&models.TokenModelV2{Store: h.DB}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID)
			} else {
				_ = (&models.SessionModel{Store: h.DB}).DeleteSession(response.Token)
			}
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_update_passkey")
			return
		}
	}

	if admin != nil {
		if err := (&models.AdminPasskeyModel{Store: h.DB}).UpdateCredentialForRPID(admin.ID, rpID, credential); err != nil {
			if response.LoginTokenID > 0 {
				_ = (&models.TokenModelV2{Store: h.DB}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID)
			}
			writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.passkey.failed_to_update_passkey")
			return
		}
	}
	passkeyCeremonyCache.Delete(token)
	writeJSON(w, http.StatusOK, response)
}

func (h *PasskeyHandler) VerifyPasskeyWeb(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	if !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		http.Error(w, Translate(r, "errors.forbidden"), http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var request route.PasskeyVerifyRequest
	if err := decoder.Decode(&request); err != nil || strings.TrimSpace(request.ChallengeID) == "" || len(request.Credential) == 0 || !json.Valid(request.Credential) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	apiBody, err := json.Marshal(request)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	authMethod := "password"
	apiRequest := cloneRequestWithBody(r, apiBody)
	apiRequest.Header.Set("Content-Type", "application/json")
	apiContext := context.WithValue(apiRequest.Context(), passkeyWebSessionContextKey{}, true)
	apiContext = context.WithValue(apiContext, passkeyWebAuthMethodContextKey{}, &authMethod)
	apiRequest = apiRequest.WithContext(apiContext)
	recorder := httptest.NewRecorder()
	h.VerifyPasskey(recorder, apiRequest)
	if recorder.Code != http.StatusOK {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	var envelope struct {
		OK   bool                    `json:"ok"`
		Data route.AuthLoginResponse `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil || !envelope.OK {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	if envelope.Data.ExpiresAt == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": Translate(r, "errors.server.passkey_sign_in_failed")})
		return
	}
	redirect := envelope.Data.Redirect
	if summary := envelope.Data.User; summary != nil && summary.Role == "server_admin" {
		duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
		sessions := &models.AdminSessionModel{Store: database.GetServerStore()}
		session, err := sessions.CreateSessionWithAuthMethod(summary.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, "local", authMethod)
		if err != nil {
			_ = (&models.TokenModelV2{Store: h.DB}).DeleteTokenByValue(envelope.Data.Token, models.OwnerTypeAdmin, summary.ID)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": Translate(r, "errors.passkey.failed_to_create_session")})
			return
		}
		if err := (&models.TokenModelV2{Store: h.DB}).DeleteTokenByValue(envelope.Data.Token, models.OwnerTypeAdmin, summary.ID); err != nil {
			_ = sessions.DeleteSession(session.SessionID)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": Translate(r, "errors.passkey.failed_to_create_session")})
			return
		}
		cfg := config.GetGlobalConfig()
		if cfg == nil {
			_ = sessions.DeleteSession(session.SessionID)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": Translate(r, "errors.passkey.failed_to_create_session")})
			return
		}
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, session.SessionID, duration))
		redirect = "/server/" + cfg.GetAdminPath()
	} else {
		setUserSessionCookie(w, r, envelope.Data.Token, *envelope.Data.ExpiresAt)
		if redirect == "" {
			redirect = "/users/dashboard"
		}
	}
	clearPasskeyCeremonyCookie(w, r)
	clearAuthPartialSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"redirect": redirect})
}

func completePasskeyTwoFactorSession(db *database.Store, pending *models.Session, user *models.User, clientIP string, attachMapping func(*database.Store, *models.Session, string) error) (*AuthLoginResponse, error) {
	source, _ := pending.Data["session_source"].(string)
	response, err := createFullAuthSession(db, user, clientIP, source)
	if err != nil {
		return nil, err
	}
	sessions := &models.SessionModel{Store: db}
	if err := attachMapping(db, pending, response.Token); err != nil {
		if rollbackErr := sessions.DeleteSession(response.Token); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to attach external session mapping: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to attach external session mapping: %w", err)
	}
	if err := consumePendingTwoFactorSession(db, pending); err != nil {
		if rollbackErr := sessions.DeleteSession(response.Token); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume pending session: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to consume pending session: %w", err)
	}
	return response, nil
}

func completePasskeyTwoFactorAPILogin(db *database.Store, pending *models.Session, user *models.User, clientIP string) (*AuthLoginResponse, error) {
	response, err := createFullAPIAuthToken(db, user, clientIP)
	if err != nil {
		return nil, err
	}
	if err := consumePendingTwoFactorSession(db, pending); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume pending session: %w", err), fmt.Errorf("failed to revoke new login token: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to consume pending session: %w", err)
	}
	return response, nil
}

func completePasskeyTwoFactorAdminAPILogin(db *database.Store, partial *models.PartialSession, admin *models.Admin, clientIP string) (*AuthLoginResponse, error) {
	response, err := createFullAPIAdminToken(db, admin, clientIP)
	if err != nil {
		return nil, err
	}
	if _, err := (&models.PartialSessionModel{Store: db}).Consume(partial.Token); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume partial session: %w", err), fmt.Errorf("failed to revoke new login token: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to consume partial session: %w", err)
	}
	adminPendingSessionCache.Delete(partial.Token)
	return response, nil
}
