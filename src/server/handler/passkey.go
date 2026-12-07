package handler

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/webappsgo/wthr/src/database"

	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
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
	passkeyUserHandlePrefix   = "usr:"
)

var passkeyCeremonyCache = cache.New(passkeyCeremonyTTL, 30*time.Minute)

type PasskeyHandler struct {
	DB *database.Store
}

type passkeyCeremonyState struct {
	Kind                string
	UserID              int64
	PendingSessionToken string
	Name                string
	SessionData         webauthn.SessionData
}

type passkeyRegistrationStartRequest struct {
	Name            string `json:"name,omitempty"`
	CurrentPassword string `json:"current_password"`
}

type passkeyChallengeRequest struct {
	SessionToken string `json:"session_token"`
}

type passkeySummary struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	PendingAck bool       `json:"pending_ack,omitempty"`
}

type passkeyUser struct {
	user        *models.User
	credentials []webauthn.Credential
}

func (u *passkeyUser) WebAuthnID() []byte {
	return []byte(fmt.Sprintf("%s%d", passkeyUserHandlePrefix, u.user.ID))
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

func (h *PasskeyHandler) loadWebAuthnUser(user *models.User) (*passkeyUser, error) {
	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	credentials, err := passkeyModel.ListCredentialsByUserID(user.ID)
	if err != nil {
		return nil, err
	}

	return &passkeyUser{user: user, credentials: credentials}, nil
}

func (h *PasskeyHandler) buildWebAuthn(r *http.Request) (*webauthn.WebAuthn, error) {
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return nil, fmt.Errorf("missing request host")
	}

	rpID := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		rpID = parsedHost
	}
	rpID = strings.TrimPrefix(strings.TrimSuffix(rpID, "]"), "[")

	scheme := "http"
	if requestUsesHTTPS(r) {
		scheme = "https"
	}

	return webauthn.New(&webauthn.Config{
		RPID:          rpID,
		RPDisplayName: "Weather",
		RPOrigins:     []string{fmt.Sprintf("%s://%s", scheme, host)},
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{
			Login: webauthn.TimeoutConfig{
				Enforce: true,
			},
			Registration: webauthn.TimeoutConfig{
				Enforce: true,
			},
		},
	})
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

func parsePasskeyUserHandle(userHandle []byte) (int64, error) {
	raw := string(userHandle)
	if !strings.HasPrefix(raw, passkeyUserHandlePrefix) {
		return 0, fmt.Errorf("invalid user handle")
	}

	userID, err := strconv.ParseInt(strings.TrimPrefix(raw, passkeyUserHandlePrefix), 10, 64)
	if err != nil || userID <= 0 {
		return 0, fmt.Errorf("invalid user handle")
	}

	return userID, nil
}

func cloneRequestWithBody(r *http.Request, body []byte) *http.Request {
	req := r.Clone(r.Context())
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	return req
}

func (h *PasskeyHandler) passkeyLookup(rawID []byte, userHandle []byte) (webauthn.User, error) {
	userID, err := parsePasskeyUserHandle(userHandle)
	if err != nil {
		return nil, err
	}

	userModel := &models.UserModel{Store: h.DB}
	user, err := userModel.GetByID(userID)
	if err != nil {
		return nil, fmt.Errorf("failed to load user")
	}
	if err := validateAuthUser(user); err != nil {
		return nil, err
	}

	waUser, err := h.loadWebAuthnUser(user)
	if err != nil {
		return nil, err
	}

	for _, credential := range waUser.credentials {
		if bytes.Equal(credential.ID, rawID) {
			return waUser, nil
		}
	}

	return nil, fmt.Errorf("credential not found")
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
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.not_authenticated")})
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	passkeys, err := passkeyModel.ListByUserID(user.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
		return
	}

	summaries := make([]passkeySummary, 0, len(passkeys))
	for _, passkey := range passkeys {
		summaries = append(summaries, passkeySummary{
			ID:         passkey.ID,
			Name:       passkey.Name,
			CreatedAt:  passkey.CreatedAt,
			LastUsedAt: passkey.LastUsedAt,
			PendingAck: passkey.PendingAck,
		})
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":       true,
		"passkeys": summaries,
	})
}

// AcknowledgeRecoveryKeys activates the pending passkey after the user confirms
// that the one-time recovery keys were saved.
func (h *PasskeyHandler) AcknowledgeRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.not_authenticated")})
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
		var req struct {
			AcknowledgementID string `json:"acknowledgement_id"`
			Acknowledged      bool   `json:"acknowledged"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
			return
		}
		acknowledgementID = strings.TrimSpace(req.AcknowledgementID)
		acknowledged = req.Acknowledged
	}
	if !acknowledged {
		writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "Recovery key acknowledgement is required"})
		return
	}
	if err := models.AcknowledgePendingUserMFA(h.DB, user.ID, acknowledgementID); err != nil {
		writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "Invalid or expired acknowledgement"})
		return
	}
	if isPasskeyFormRequest(r) {
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "status": "active"})
}

// StartPasskeyRegistration begins a single-use WebAuthn challenge bound to
// this authenticated user. The same handler serves the session-authenticated
// form route and the Bearer-authenticated API route.
func (h *PasskeyHandler) StartPasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.not_authenticated")})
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
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
		return
	}
	h.startPasskeyRegistration(w, r, user, req)
}

func (h *PasskeyHandler) startPasskeyRegistration(w http.ResponseWriter, r *http.Request, user *models.User, req passkeyRegistrationStartRequest) {
	if strings.TrimSpace(req.CurrentPassword) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.name_and_password_are_required")})
		return
	}

	userModel := &models.UserModel{Store: h.DB}
	if !userModel.CheckPassword(user, req.CurrentPassword) {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_password")})
		return
	}
	invalidateUserPasskeyRegistration(user.ID)
	if err := models.CancelPendingUserTOTP(h.DB, user.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
		return
	}
	if err := models.CancelPendingUserPasskey(h.DB, user.ID); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
		return
	}

	waUser, err := h.loadWebAuthnUser(user)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
		return
	}

	exclusions := make([]protocol.CredentialDescriptor, 0, len(waUser.credentials))
	for _, credential := range waUser.credentials {
		exclusions = append(exclusions, credential.Descriptor())
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_initialize_passkeys")})
		return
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
		UserID:      user.ID,
		Name:        req.Name,
		SessionData: *sessionData,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_start_registration")})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":           true,
		"challenge_id": challengeID,
		"options":      options,
	})
}

// CompletePasskeyRegistration consumes the ceremony challenge and stores a
// credential as pending until the user acknowledges the recovery-key set.
func (h *PasskeyHandler) CompletePasskeyRegistration(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.not_authenticated")})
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
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
		return
	}
	if strings.TrimSpace(req.ChallengeID) == "" || len(req.Credential) == 0 || !json.Valid(req.Credential) || strings.TrimSpace(req.Name) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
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
	if state.Kind != passkeyKindRegistration || state.UserID != user.ID {
		consumePasskeyCeremonyToken(token, state)
		clearPasskeyCeremonyCookie(w, r)
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_registration_session")})
		return
	}
	if challengeID != "" && subtle.ConstantTimeCompare([]byte(token), []byte(challengeID)) != 1 {
		consumePasskeyCeremonyToken(token, state)
		clearPasskeyCeremonyCookie(w, r)
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_registration_session")})
		return
	}
	consumePasskeyCeremonyToken(token, state)
	clearPasskeyCeremonyCookie(w, r)
	if strings.TrimSpace(name) == "" {
		name = state.Name
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 64 || hasControlCharacters(name) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_name")})
		return
	}

	waUser, err := h.loadWebAuthnUser(user)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
		return
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_initialize_passkeys")})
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
	passkey, recoveryKeys, acknowledgementID, err := passkeyModel.CreatePendingUserPasskey(user.ID, name, credential)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	response := map[string]interface{}{
		"ok":                 true,
		"message":            Translate(r, "success.auth.passkey_registered"),
		"status":             "pending_ack",
		"recovery_keys":      recoveryKeys,
		"acknowledgement_id": acknowledgementID,
		"passkey": passkeySummary{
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
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.not_authenticated")})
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
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_passkey_id")})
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
// @Description Start WebAuthn authentication ceremony (login via passkey).
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body object false "Optional username hint"
// @Success 200 {object} map[string]interface{} "WebAuthn request options"
// @Failure 500 {object} map[string]interface{} "Server error"
// @Router /api/v1/server/auth/passkey/challenge [post]
func (h *PasskeyHandler) BeginPasskeyChallenge(w http.ResponseWriter, r *http.Request) {
	var req passkeyChallengeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !strings.Contains(err.Error(), "EOF") {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
		return
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_initialize_passkeys")})
		return
	}

	if strings.TrimSpace(req.SessionToken) != "" {
		pendingSession, err := loadPendingTwoFactorSession(h.DB, req.SessionToken)
		if err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}

		userModel := &models.UserModel{Store: h.DB}
		user, err := userModel.GetByID(int64(pendingSession.UserID))
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_session_token")})
			return
		}
		if err := validateAuthUser(user); err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}

		waUser, err := h.loadWebAuthnUser(user)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
			return
		}
		if len(waUser.credentials) == 0 {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.no_passkeys_registered")})
			return
		}

		options, sessionData, err := wa.BeginLogin(waUser, webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			writePasskeyError(w, r, http.StatusBadRequest, err)
			return
		}

		if _, err := storePasskeyCeremonyState(w, r, &passkeyCeremonyState{
			Kind:                passkeyKindTwoFactor,
			UserID:              user.ID,
			PendingSessionToken: pendingSession.ID,
			SessionData:         *sessionData,
		}); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_start_challenge")})
			return
		}

		writeJSON(w, http.StatusOK, map[string]interface{}{
			"ok":      true,
			"options": options,
		})
		return
	}

	options, sessionData, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	if _, err := storePasskeyCeremonyState(w, r, &passkeyCeremonyState{
		Kind:        passkeyKindLogin,
		SessionData: *sessionData,
	}); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_start_challenge")})
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"options": options,
	})
}

// @Summary Verify passkey auth
// @Description Complete WebAuthn authentication ceremony and return a session token.
// @Tags Auth
// @Accept json
// @Produce json
// @Success 200 {object} map[string]interface{} "Session token returned"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Verification failed"
// @Router /api/v1/server/auth/passkey/verify [post]
func (h *PasskeyHandler) VerifyPasskey(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_request_body")})
		return
	}

	state, token, err := loadPasskeyCeremonyState(r)
	if err != nil {
		writePasskeyError(w, r, http.StatusBadRequest, err)
		return
	}

	wa, err := h.buildWebAuthn(r)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_initialize_passkeys")})
		return
	}

	passkeyModel := &models.UserPasskeyModel{Store: h.DB}
	userModel := &models.UserModel{Store: h.DB}

	var (
		user       *models.User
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

		waResolvedUser, resolvedCredential, validateErr := wa.ValidatePasskeyLogin(h.passkeyLookup, state.SessionData, parsed)
		if validateErr != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, validateErr)
			return
		}

		resolvedUser, ok := waResolvedUser.(*passkeyUser)
		if !ok {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_resolve_user")})
			return
		}

		user = resolvedUser.user
		credential = resolvedCredential
		response, err = createFullAuthSession(h.DB, user)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_create_session")})
			return
		}
	case passkeyKindTwoFactor:
		pendingSession, sessionErr := loadPendingTwoFactorSession(h.DB, state.PendingSessionToken)
		if sessionErr != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, sessionErr)
			return
		}

		user, err = userModel.GetByID(int64(pendingSession.UserID))
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_session_token")})
			return
		}
		if err := validateAuthUser(user); err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}

		waUser, loadErr := h.loadWebAuthnUser(user)
		if loadErr != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_load_passkeys")})
			return
		}

		credential, err = wa.FinishLogin(waUser, state.SessionData, cloneRequestWithBody(r, body))
		if err != nil {
			writePasskeyError(w, r, http.StatusUnauthorized, err)
			return
		}

		response, err = createFullAuthSession(h.DB, user)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_create_session")})
			return
		}

		sessionModel := &models.SessionModel{Store: h.DB}
		_ = sessionModel.DeleteSession(pendingSession.ID)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.invalid_session")})
		return
	}

	if err := passkeyModel.UpdateCredential(user.ID, credential); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false, "error": Translate(r, "errors.passkey.failed_to_update_passkey")})
		return
	}

	_ = userModel.UpdateLastLogin(user.ID, util.TrustedGetClientIP(r))
	passkeyCeremonyCache.Delete(token)
	clearPasskeyCeremonyCookie(w, r)
	setUserSessionCookie(w, r, response.Token, *response.ExpiresAt)

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.passkey.authentication_successful"),
		"result":  response,
	})
}
