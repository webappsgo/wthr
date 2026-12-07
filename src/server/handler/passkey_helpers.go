package handler

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"

	"github.com/webappsgo/wthr/src/database"

	models "github.com/webappsgo/wthr/src/server/model"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// PasskeyEnvelope carries the per-request inputs that the WebAuthn ceremony
// needs (RPID/origin) without coupling to gin.Context. Cookie-free callers
// (such as GraphQL resolvers) construct one from the request context.
type PasskeyEnvelope struct {
	Host  string
	HTTPS bool
}

var passkeyRegistrationTokens = struct {
	sync.Mutex
	byUser map[int64]string
}{byUser: make(map[int64]string)}

func registerUserPasskeyCeremony(userID int64, token string) {
	passkeyRegistrationTokens.Lock()
	defer passkeyRegistrationTokens.Unlock()
	if previous := passkeyRegistrationTokens.byUser[userID]; previous != "" {
		passkeyCeremonyCache.Delete(previous)
	}
	passkeyRegistrationTokens.byUser[userID] = token
}

func clearUserPasskeyCeremony(userID int64, token string) {
	passkeyRegistrationTokens.Lock()
	defer passkeyRegistrationTokens.Unlock()
	if passkeyRegistrationTokens.byUser[userID] == token {
		delete(passkeyRegistrationTokens.byUser, userID)
	}
}

func invalidateUserPasskeyRegistration(userID int64) {
	passkeyRegistrationTokens.Lock()
	defer passkeyRegistrationTokens.Unlock()
	if token := passkeyRegistrationTokens.byUser[userID]; token != "" {
		passkeyCeremonyCache.Delete(token)
		delete(passkeyRegistrationTokens.byUser, userID)
	}
}

func consumePasskeyCeremonyToken(token string, state *passkeyCeremonyState) {
	passkeyCeremonyCache.Delete(token)
	if state != nil && state.Kind == passkeyKindRegistration {
		clearUserPasskeyCeremony(state.UserID, token)
	}
}

// PasskeySummary mirrors the JSON shape returned by the REST passkey list
// endpoint so REST and GraphQL clients see identical data.
type PasskeySummary struct {
	ID         string              `json:"id"`
	Name       string              `json:"name"`
	CreatedAt  string              `json:"created_at"`
	LastUsedAt *string             `json:"last_used_at,omitempty"`
	PendingAck bool                `json:"pending_ack,omitempty"`
	Raw        *models.UserPasskey `json:"-"`
}

func buildWebAuthnFromEnvelope(env PasskeyEnvelope) (*webauthn.WebAuthn, error) {
	host := strings.TrimSpace(env.Host)
	if host == "" {
		return nil, ErrPasskeyMissingRequestHost
	}

	rpID := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		rpID = parsedHost
	}
	rpID = strings.TrimPrefix(strings.TrimSuffix(rpID, "]"), "[")

	scheme := "http"
	if env.HTTPS {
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
			Login:        webauthn.TimeoutConfig{Enforce: true},
			Registration: webauthn.TimeoutConfig{Enforce: true},
		},
	})
}

func buildHTTPRequestFromBody(body []byte) *http.Request {
	req, _ := http.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Body = io.NopCloser(bytes.NewReader(body))
	req.ContentLength = int64(len(body))
	if req.Header == nil {
		req.Header = http.Header{}
	}
	req.Header.Set("Content-Type", "application/json")
	return req
}

func issuePasskeyCeremonyToken(state *passkeyCeremonyState) (string, error) {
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
	return token, nil
}

func loadPasskeyCeremonyByToken(token string) (*passkeyCeremonyState, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, ErrPasskeySessionNotFound
	}
	rawState, found := passkeyCeremonyCache.Get(token)
	if !found {
		return nil, ErrPasskeySessionExpired
	}
	state, ok := rawState.(*passkeyCeremonyState)
	if !ok || state == nil {
		return nil, ErrPasskeyInvalidSession
	}
	return state, nil
}

func summarizePasskey(passkey *models.UserPasskey) *PasskeySummary {
	if passkey == nil {
		return nil
	}
	summary := &PasskeySummary{
		ID:         passkey.ID,
		Name:       passkey.Name,
		CreatedAt:  passkey.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		PendingAck: passkey.PendingAck,
		Raw:        passkey,
	}
	if passkey.LastUsedAt != nil {
		v := passkey.LastUsedAt.UTC().Format("2006-01-02T15:04:05Z")
		summary.LastUsedAt = &v
	}
	return summary
}

// ListUserPasskeys returns the authenticated user's passkeys in the same
// order/shape as GET /api/v1/users/security/passkeys.
func ListUserPasskeys(db *database.Store, userID int64) ([]*PasskeySummary, error) {
	model := &models.UserPasskeyModel{Store: db}
	passkeys, err := model.ListByUserID(userID)
	if err != nil {
		return nil, fmt.Errorf("failed to load passkeys: %w", err)
	}

	summaries := make([]*PasskeySummary, 0, len(passkeys))
	for _, passkey := range passkeys {
		summaries = append(summaries, summarizePasskey(passkey))
	}
	return summaries, nil
}

// DeleteUserPasskey removes one of the authenticated user's passkeys.
// Mirrors DELETE /api/v1/users/security/passkeys/:passkey_id.
func DeleteUserPasskey(db *database.Store, userID int64, passkeyID string) error {
	model := &models.UserPasskeyModel{Store: db}
	return model.DeleteByID(userID, passkeyID)
}

func loadWebAuthnUserForPasskey(db *database.Store, user *models.User) (*passkeyUser, error) {
	model := &models.UserPasskeyModel{Store: db}
	credentials, err := model.ListCredentialsByUserID(user.ID)
	if err != nil {
		return nil, err
	}
	return &passkeyUser{user: user, credentials: credentials}, nil
}

// PasskeyRegistrationOptionsResult is the begin-registration response shared
// by REST and GraphQL callers.
type PasskeyRegistrationOptionsResult struct {
	CeremonyToken string                       `json:"ceremony_token"`
	Options       *protocol.CredentialCreation `json:"options"`
}

// BeginPasskeyRegistrationToken starts a passkey registration ceremony and
// returns an opaque ceremony token plus the WebAuthn options the browser
// should pass to navigator.credentials.create(). The caller is responsible
// for transporting the token (cookie for REST, mutation argument for GraphQL).
func BeginPasskeyRegistrationToken(db *database.Store, user *models.User, env PasskeyEnvelope, name, password string) (*PasskeyRegistrationOptionsResult, error) {
	name = strings.TrimSpace(name)
	if name == "" || password == "" {
		return nil, ErrPasskeyNamePasswordRequired
	}
	if passwordHasSurroundingWhitespace(password) {
		return nil, ErrPasskeyInvalidPassword
	}

	userModel := &models.UserModel{Store: db}
	if !userModel.CheckPassword(user, password) {
		return nil, ErrPasskeyInvalidPassword
	}

	waUser, err := loadWebAuthnUserForPasskey(db, user)
	if err != nil {
		return nil, fmt.Errorf("failed to load passkeys: %w", err)
	}

	exclusions := make([]protocol.CredentialDescriptor, 0, len(waUser.credentials))
	for _, credential := range waUser.credentials {
		exclusions = append(exclusions, credential.Descriptor())
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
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
		return nil, err
	}

	token, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
		Kind:        passkeyKindRegistration,
		UserID:      user.ID,
		Name:        name,
		SessionData: *sessionData,
	})
	if err != nil {
		return nil, err
	}

	return &PasskeyRegistrationOptionsResult{
		CeremonyToken: token,
		Options:       options,
	}, nil
}

// PasskeyRegistrationFinalizeResult is the finish-registration response shared
// by REST and GraphQL callers. RecoveryKeys is non-nil only when this is the
// user's first passkey AND no recovery keys exist yet.
type PasskeyRegistrationFinalizeResult struct {
	Passkey           *PasskeySummary `json:"passkey"`
	RecoveryKeys      []string        `json:"recovery_keys"`
	AcknowledgementID string          `json:"acknowledgement_id"`
	Status            string          `json:"status"`
}

// FinishPasskeyRegistrationToken completes the registration ceremony begun by
// BeginPasskeyRegistrationToken. The body must be the JSON body produced by
// the browser's PublicKeyCredential.toJSON() call.
func FinishPasskeyRegistrationToken(db *database.Store, user *models.User, env PasskeyEnvelope, ceremonyToken string, body []byte) (*PasskeyRegistrationFinalizeResult, error) {
	state, err := loadPasskeyCeremonyByToken(ceremonyToken)
	if err != nil {
		return nil, err
	}
	consumePasskeyCeremonyToken(ceremonyToken, state)
	if state.Kind != passkeyKindRegistration || state.UserID != user.ID {
		return nil, ErrPasskeyInvalidRegistrationSession
	}

	waUser, err := loadWebAuthnUserForPasskey(db, user)
	if err != nil {
		return nil, fmt.Errorf("failed to load passkeys: %w", err)
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	credential, err := wa.FinishRegistration(waUser, state.SessionData, buildHTTPRequestFromBody(body))
	if err != nil {
		return nil, err
	}

	passkeyModel := &models.UserPasskeyModel{Store: db}
	passkey, recoveryKeys, acknowledgementID, err := passkeyModel.CreatePendingUserPasskey(user.ID, state.Name, credential)
	if err != nil {
		return nil, err
	}
	return &PasskeyRegistrationFinalizeResult{
		Passkey:           summarizePasskey(passkey),
		RecoveryKeys:      recoveryKeys,
		AcknowledgementID: acknowledgementID,
		Status:            "pending_ack",
	}, nil
}

// PasskeyChallengeOptionsResult is the begin-login-challenge response shared
// by REST and GraphQL callers.
type PasskeyChallengeOptionsResult struct {
	CeremonyToken string                        `json:"ceremony_token"`
	Options       *protocol.CredentialAssertion `json:"options"`
}

// BeginPasskeyChallengeToken starts a passkey login challenge. If
// pendingSessionToken is non-empty, the challenge is bound to that pending
// 2FA session (passkey-as-second-factor). Otherwise it begins a discoverable
// login (passkey-as-first-factor).
func BeginPasskeyChallengeToken(db *database.Store, env PasskeyEnvelope, pendingSessionToken string) (*PasskeyChallengeOptionsResult, error) {
	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	if strings.TrimSpace(pendingSessionToken) != "" {
		pendingSession, err := loadPendingTwoFactorSession(db, pendingSessionToken)
		if err != nil {
			return nil, err
		}

		userModel := &models.UserModel{Store: db}
		user, err := userModel.GetByID(int64(pendingSession.UserID))
		if err != nil {
			return nil, ErrPasskeyInvalidSessionToken
		}
		if err := validateAuthUser(user); err != nil {
			return nil, err
		}

		waUser, err := loadWebAuthnUserForPasskey(db, user)
		if err != nil {
			return nil, fmt.Errorf("failed to load passkeys: %w", err)
		}
		if len(waUser.credentials) == 0 {
			return nil, ErrPasskeyNoCredentials
		}

		options, sessionData, err := wa.BeginLogin(waUser, webauthn.WithUserVerification(protocol.VerificationRequired))
		if err != nil {
			return nil, err
		}

		token, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
			Kind:                passkeyKindTwoFactor,
			UserID:              user.ID,
			PendingSessionToken: pendingSession.ID,
			SessionData:         *sessionData,
		})
		if err != nil {
			return nil, err
		}

		return &PasskeyChallengeOptionsResult{CeremonyToken: token, Options: options}, nil
	}

	options, sessionData, err := wa.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}

	token, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
		Kind:        passkeyKindLogin,
		SessionData: *sessionData,
	})
	if err != nil {
		return nil, err
	}

	return &PasskeyChallengeOptionsResult{CeremonyToken: token, Options: options}, nil
}

// FinishPasskeyChallengeToken completes the login challenge begun by
// BeginPasskeyChallengeToken and returns a fully-authenticated AuthLoginResponse.
// The body must be the JSON body produced by the browser's
// PublicKeyCredential.toJSON() call.
func FinishPasskeyChallengeToken(db *database.Store, env PasskeyEnvelope, ceremonyToken string, body []byte, clientIP string) (*AuthLoginResponse, error) {
	if len(body) == 0 {
		return nil, ErrPasskeyInvalidRequestBody
	}

	state, err := loadPasskeyCeremonyByToken(ceremonyToken)
	if err != nil {
		return nil, err
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	passkeyModel := &models.UserPasskeyModel{Store: db}
	userModel := &models.UserModel{Store: db}

	var (
		user       *models.User
		credential *webauthn.Credential
		response   *AuthLoginResponse
		req        = buildHTTPRequestFromBody(body)
	)

	switch state.Kind {
	case passkeyKindLogin:
		parsed, parseErr := protocol.ParseCredentialRequestResponse(req)
		if parseErr != nil {
			return nil, parseErr
		}

		lookup := func(rawID []byte, userHandle []byte) (webauthn.User, error) {
			userID, err := parsePasskeyUserHandle(userHandle)
			if err != nil {
				return nil, err
			}

			candidate, err := userModel.GetByID(userID)
			if err != nil {
				return nil, fmt.Errorf("failed to load user")
			}
			if err := validateAuthUser(candidate); err != nil {
				return nil, err
			}

			waUser, err := loadWebAuthnUserForPasskey(db, candidate)
			if err != nil {
				return nil, err
			}
			for _, credential := range waUser.credentials {
				if bytes.Equal(credential.ID, rawID) {
					return waUser, nil
				}
			}
			return nil, ErrPasskeyCredentialNotFound
		}

		waResolvedUser, resolvedCredential, validateErr := wa.ValidatePasskeyLogin(lookup, state.SessionData, parsed)
		if validateErr != nil {
			return nil, validateErr
		}

		resolvedUser, ok := waResolvedUser.(*passkeyUser)
		if !ok {
			return nil, fmt.Errorf("failed to resolve passkey user")
		}
		user = resolvedUser.user
		credential = resolvedCredential

		response, err = createFullAuthSession(db, user)
		if err != nil {
			return nil, fmt.Errorf("failed to create session")
		}

	case passkeyKindTwoFactor:
		pendingSession, sessionErr := loadPendingTwoFactorSession(db, state.PendingSessionToken)
		if sessionErr != nil {
			return nil, sessionErr
		}

		user, err = userModel.GetByID(int64(pendingSession.UserID))
		if err != nil {
			return nil, ErrPasskeyInvalidSessionToken
		}
		if err := validateAuthUser(user); err != nil {
			return nil, err
		}

		waUser, loadErr := loadWebAuthnUserForPasskey(db, user)
		if loadErr != nil {
			return nil, fmt.Errorf("failed to load passkeys: %w", loadErr)
		}

		credential, err = wa.FinishLogin(waUser, state.SessionData, req)
		if err != nil {
			return nil, err
		}

		response, err = createFullAuthSession(db, user)
		if err != nil {
			return nil, fmt.Errorf("failed to create session")
		}

		sessionModel := &models.SessionModel{Store: db}
		_ = sessionModel.DeleteSession(pendingSession.ID)

	default:
		return nil, ErrPasskeyInvalidSession
	}

	if err := passkeyModel.UpdateCredential(user.ID, credential); err != nil {
		return nil, fmt.Errorf("failed to update passkey: %w", err)
	}

	_ = userModel.UpdateLastLogin(user.ID, clientIP)
	passkeyCeremonyCache.Delete(ceremonyToken)

	return response, nil
}
