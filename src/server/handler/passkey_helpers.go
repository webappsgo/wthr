package handler

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/util"

	models "github.com/webappsgo/wthr/src/server/model"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// PasskeyEnvelope carries the resolved URL inputs that the WebAuthn ceremony
// needs without coupling to a router context. Request callers resolve it with
// passkeyEnvelopeFromRequest so trusted-proxy and configured-host rules apply.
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
	host, rpID, err := passkeyOriginParts(env)
	if err != nil {
		return nil, err
	}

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

func passkeyOriginParts(env PasskeyEnvelope) (string, string, error) {
	host := strings.TrimSpace(env.Host)
	if host == "" {
		return "", "", ErrPasskeyMissingRequestHost
	}
	rpID := host
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		rpID = parsedHost
	}
	rpID = strings.TrimPrefix(strings.TrimSuffix(rpID, "]"), "[")
	if net.ParseIP(rpID) != nil {
		return "", "", ErrPasskeyHostnameRequired
	}
	return host, rpID, nil
}

func passkeyEnvelopeFromRequest(r *http.Request) PasskeyEnvelope {
	if r == nil {
		return PasskeyEnvelope{}
	}
	resolved, ok := util.BuildAbsoluteURL(r, "")
	if !ok {
		return PasskeyEnvelope{}
	}
	parsed, err := url.Parse(resolved)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return PasskeyEnvelope{}
	}
	return PasskeyEnvelope{Host: parsed.Host, HTTPS: parsed.Scheme == "https"}
}

func passkeyHostnameRequired(r *http.Request) bool {
	_, _, err := passkeyOriginParts(passkeyEnvelopeFromRequest(r))
	return errors.Is(err, ErrPasskeyHostnameRequired) || errors.Is(err, ErrPasskeyMissingRequestHost)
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

func loadWebAuthnUserForPasskey(db *database.Store, user *models.User, rpID string) (*passkeyUser, error) {
	model := &models.UserPasskeyModel{Store: db}
	credentials, err := model.ListCredentialsByUserIDForRPID(user.ID, rpID)
	if err != nil {
		return nil, err
	}
	handle, err := models.EnsureWebAuthnUserHandle(db, models.OwnerTypeUser, user.ID, rpID)
	if err != nil {
		return nil, err
	}
	return &passkeyUser{user: user, credentials: credentials, userHandle: handle}, nil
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

	_, rpID, err := passkeyOriginParts(env)
	if err != nil {
		return nil, err
	}
	waUser, err := loadWebAuthnUserForPasskey(db, user, rpID)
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
		OwnerType:   models.OwnerTypeUser,
		UserID:      user.ID,
		RPID:        rpID,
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
	_, rpID, rpErr := passkeyOriginParts(env)
	if rpErr != nil || state.Kind != passkeyKindRegistration || state.OwnerType != models.OwnerTypeUser || state.UserID != user.ID || state.RPID != rpID {
		return nil, ErrPasskeyInvalidRegistrationSession
	}

	waUser, err := loadWebAuthnUserForPasskey(db, user, rpID)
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
	passkey, recoveryKeys, acknowledgementID, err := passkeyModel.CreatePendingUserPasskeyForRPID(user.ID, state.Name, rpID, credential)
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
	_, rpID, err := passkeyOriginParts(env)
	if err != nil {
		return nil, err
	}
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
		waUser, err := loadWebAuthnUserForPasskey(db, user, rpID)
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
			OwnerType:           models.OwnerTypeUser,
			UserID:              user.ID,
			RPID:                rpID,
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
		RPID:        rpID,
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
	_, rpID, err := passkeyOriginParts(env)
	if err != nil || state.RPID != rpID {
		return nil, ErrPasskeyInvalidSession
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

		lookup := func(rawID []byte, _ []byte) (webauthn.User, error) {
			ownerType, ownerID, err := models.FindPasskeyCredentialOwner(db, rpID, rawID)
			if err != nil {
				return nil, err
			}
			if ownerType == models.OwnerTypeAdmin {
				admin, err := (&models.AdminModel{Store: db}).GetByID(ownerID)
				if err != nil || admin == nil || !admin.IsActive {
					return nil, ErrPasskeyCredentialNotFound
				}
				return loadWebAuthnAdminUser(db, admin, rpID)
			}
			candidate, err := userModel.GetByID(ownerID)
			if err != nil {
				return nil, ErrPasskeyCredentialNotFound
			}
			if err := validateAuthUser(candidate); err != nil {
				return nil, err
			}
			return loadWebAuthnUserForPasskey(db, candidate, rpID)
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
		locked, lockErr := accountLockedForIP(db, models.OwnerTypeUser, user.ID, clientIP, time.Now())
		if lockErr != nil {
			return nil, fmt.Errorf("failed to check account lockout: %w", lockErr)
		}
		if locked {
			return nil, ErrPasskeyInvalidSessionToken
		}

		response, err = createFullAuthSession(db, user, clientIP)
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
		locked, lockErr := accountLockedForIP(db, models.OwnerTypeUser, user.ID, clientIP, time.Now())
		if lockErr != nil {
			return nil, fmt.Errorf("failed to check account lockout: %w", lockErr)
		}
		if locked {
			return nil, ErrPasskeyInvalidSessionToken
		}

		waUser, loadErr := loadWebAuthnUserForPasskey(db, user, rpID)
		if loadErr != nil {
			return nil, fmt.Errorf("failed to load passkeys: %w", loadErr)
		}

		credential, err = wa.FinishLogin(waUser, state.SessionData, req)
		if err != nil {
			if persistErr := recordPasskeyLoginFailure(db, models.OwnerTypeUser, user.ID, clientIP); persistErr != nil {
				logLoginPersistenceFailure("record_user_passkey_failure", persistErr)
				return nil, fmt.Errorf("failed to record authentication failure")
			}
			return nil, err
		}

		response, err = createFullAuthSession(db, user, clientIP)
		if err != nil {
			return nil, fmt.Errorf("failed to create session")
		}

		_ = consumePendingTwoFactorSession(db, pendingSession)

	default:
		return nil, ErrPasskeyInvalidSession
	}

	if err := passkeyModel.UpdateCredentialForRPID(user.ID, rpID, credential); err != nil {
		return nil, fmt.Errorf("failed to update passkey: %w", err)
	}

	passkeyCeremonyCache.Delete(ceremonyToken)

	return response, nil
}
