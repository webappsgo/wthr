package handler

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/patrickmn/go-cache"
)

const (
	adminPendingSessionTTL = 15 * time.Minute
	// passkeyKindAdminLogin distinguishes admin passkey login ceremonies
	// from the user-side passkeyKindLogin / passkeyKindTwoFactor states
	// already keyed in passkeyCeremonyCache. Reusing the same cache (same
	// TTL, same eviction policy) keeps one state machine for all WebAuthn
	// ceremonies, while the owner type prevents admin/user cross-contamination.
	passkeyKindAdminLogin = "admin_login"
)

// adminPendingSession is the in-memory record kept while an admin is in the
// post-password / pre-passkey window. It is not persisted to disk because
// the admin only has 15 minutes to complete the challenge — surviving a
// restart is unnecessary, and keeping it off disk avoids leaking an
// authenticated-pending-state row if backups are restored on a different
// host.
type adminPendingSession struct {
	AdminID    int64
	IPAddress  string
	UserAgent  string
	AuthMethod string
	CreatedAt  time.Time
	Persistent bool
}

// adminPendingSessionCache holds pre-passkey admin sessions. 15-minute TTL,
// 30-minute janitor.
var adminPendingSessionCache = cache.New(adminPendingSessionTTL, 30*time.Minute)

// CreateAdminPendingSession issues a short-lived token bound to the given
// admin. The server-side partial-session record is shared by browser and API
// login flows.
func CreateAdminPendingSession(adminID int64, ipAddress, userAgent string, authMethods ...string) (string, error) {
	if adminID <= 0 {
		return "", fmt.Errorf("invalid admin id")
	}
	authMethod := "password"
	if len(authMethods) > 1 {
		return "", fmt.Errorf("invalid authentication method")
	}
	if len(authMethods) == 1 {
		authMethod = authMethods[0]
	}
	if authMethod != "password" && authMethod != "server_token" {
		return "", fmt.Errorf("invalid authentication method")
	}
	store := database.GetUsersStore()
	if store == nil {
		return "", fmt.Errorf("partial-session store is unavailable")
	}
	partial, err := (&models.PartialSessionModel{Store: store}).Create(models.OwnerTypeAdmin, adminID, apiPartialSessionTTL(), authMethod)
	if err != nil {
		return "", err
	}
	registerAdminPendingSession(partial.Token, adminID, ipAddress, userAgent, authMethod, true)
	return partial.Token, nil
}

func registerAdminPendingSession(token string, adminID int64, ipAddress, userAgent, authMethod string, persistent bool) {
	adminPendingSessionCache.Set(token, &adminPendingSession{
		AdminID:    adminID,
		IPAddress:  ipAddress,
		UserAgent:  userAgent,
		AuthMethod: authMethod,
		CreatedAt:  time.Now(),
		Persistent: persistent,
	}, adminPendingSessionTTL)
}

// LoadAdminPendingSession looks up a pending session by token. Returns an
// error if the token is unknown or expired.
func LoadAdminPendingSession(token string) (*adminPendingSession, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("invalid session token")
	}
	store := database.GetUsersStore()
	if store == nil {
		return nil, fmt.Errorf("session token expired or invalid")
	}
	partial, err := (&models.PartialSessionModel{Store: store}).Get(token)
	if err != nil || partial.OwnerType != models.OwnerTypeAdmin {
		adminPendingSessionCache.Delete(token)
		return nil, fmt.Errorf("session token expired or invalid")
	}
	authMethod := partial.Source
	if authMethod != "server_token" {
		authMethod = "password"
	}
	if raw, found := adminPendingSessionCache.Get(token); found {
		pending, ok := raw.(*adminPendingSession)
		if !ok || pending == nil || pending.AdminID != partial.OwnerID {
			adminPendingSessionCache.Delete(token)
			return nil, fmt.Errorf("invalid session token")
		}
		return &adminPendingSession{
			AdminID:    pending.AdminID,
			IPAddress:  pending.IPAddress,
			UserAgent:  pending.UserAgent,
			AuthMethod: authMethod,
			CreatedAt:  partial.CreatedAt,
			Persistent: true,
		}, nil
	}
	pending := &adminPendingSession{AdminID: partial.OwnerID, AuthMethod: authMethod, CreatedAt: partial.CreatedAt, Persistent: true}
	adminPendingSessionCache.Set(token, pending, time.Until(partial.ExpiresAt))
	return pending, nil
}

// DeleteAdminPendingSession removes the pending session — call this once
// the admin has either completed the passkey challenge (full session
// created) or explicitly cancelled.
func DeleteAdminPendingSession(token string) {
	token = strings.TrimSpace(token)
	adminPendingSessionCache.Delete(token)
	if store := database.GetUsersStore(); store != nil {
		_, _ = (&models.PartialSessionModel{Store: store}).Consume(token)
	}
}

func ConsumeAdminPendingSession(token string, stores ...*database.Store) error {
	token = strings.TrimSpace(token)
	pending, err := LoadAdminPendingSession(token)
	if err != nil {
		return err
	}
	if pending.Persistent {
		store := database.GetUsersStore()
		if len(stores) > 0 && stores[0] != nil {
			store = stores[0]
		}
		if _, err := (&models.PartialSessionModel{Store: store}).Consume(token); err != nil {
			return err
		}
	}
	adminPendingSessionCache.Delete(token)
	return nil
}

// AdminHasPasskeys returns true if the given admin has at least one
// registered passkey. Used by the login handler to decide whether to issue
// a pending session or complete the login outright.
func AdminHasPasskeys(store *database.Store, adminID int64) (bool, error) {
	model := &models.AdminPasskeyModel{Store: store}
	return model.HasPasskeys(adminID)
}

// AdminPasskeyLoginOptionsResult is the begin-login-challenge response
// shared by REST and (future) GraphQL admin callers.
type AdminPasskeyLoginOptionsResult struct {
	CeremonyToken string                        `json:"ceremony_token"`
	Options       *protocol.CredentialAssertion `json:"options"`
}

// BeginAdminPasskeyLoginToken starts a passkey login challenge for the
// admin identified by the pending-session token. Returns an opaque
// ceremony token + the WebAuthn options the browser should pass to
// navigator.credentials.get().
func BeginAdminPasskeyLoginToken(store *database.Store, env PasskeyEnvelope, pendingSessionToken string) (*AdminPasskeyLoginOptionsResult, error) {
	pending, err := LoadAdminPendingSession(pendingSessionToken)
	if err != nil {
		return nil, err
	}

	adminModel := &models.AdminModel{Store: store}
	admin, err := adminModel.GetByID(pending.AdminID)
	if err != nil || admin == nil {
		return nil, fmt.Errorf("invalid session token")
	}
	if !admin.IsActive {
		return nil, fmt.Errorf("admin account is disabled")
	}

	_, rpID, err := passkeyOriginParts(env)
	if err != nil {
		return nil, err
	}
	waUser, err := loadWebAuthnAdminUser(store, admin, rpID)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin passkeys: %w", err)
	}
	if len(waUser.credentials) == 0 {
		return nil, fmt.Errorf("no passkeys registered for this account")
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	options, sessionData, err := wa.BeginLogin(waUser, webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}

	token, err := issuePasskeyCeremonyToken(&passkeyCeremonyState{
		Kind:                passkeyKindAdminLogin,
		OwnerType:           models.OwnerTypeAdmin,
		UserID:              admin.ID,
		RPID:                rpID,
		PendingSessionToken: pendingSessionToken,
		SessionData:         *sessionData,
	})
	if err != nil {
		return nil, err
	}

	return &AdminPasskeyLoginOptionsResult{
		CeremonyToken: token,
		Options:       options,
	}, nil
}

// AdminPasskeyLoginResult contains the Bearer credential issued after
// passkey verification.
type AdminPasskeyLoginResult struct {
	Token        string
	LoginTokenID int64
	ExpiresAt    time.Time
	Admin        *models.Admin
}

// FinishAdminPasskeyLoginToken completes the admin login challenge.
// Verifies the WebAuthn credential, mints a revocable Bearer token, and
// invalidates the pending partial session.
func FinishAdminPasskeyLoginToken(store *database.Store, env PasskeyEnvelope, ceremonyToken string, body []byte, clientIP string) (*AdminPasskeyLoginResult, error) {
	if len(body) == 0 {
		return nil, fmt.Errorf("invalid request body")
	}

	state, err := loadPasskeyCeremonyByToken(ceremonyToken)
	if err != nil {
		return nil, err
	}
	_, rpID, rpErr := passkeyOriginParts(env)
	if rpErr != nil || state.Kind != passkeyKindAdminLogin || state.OwnerType != models.OwnerTypeAdmin || state.RPID != rpID {
		return nil, fmt.Errorf("invalid passkey ceremony")
	}

	pending, err := LoadAdminPendingSession(state.PendingSessionToken)
	if err != nil {
		return nil, err
	}
	if pending.AdminID != state.UserID {
		return nil, fmt.Errorf("invalid session token")
	}

	adminModel := &models.AdminModel{Store: store}
	admin, err := adminModel.GetByID(pending.AdminID)
	if err != nil || admin == nil {
		return nil, fmt.Errorf("invalid session token")
	}
	if !admin.IsActive {
		return nil, fmt.Errorf("admin account is disabled")
	}

	waUser, err := loadWebAuthnAdminUser(store, admin, rpID)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin passkeys: %w", err)
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	credential, err := wa.FinishLogin(waUser, state.SessionData, buildHTTPRequestFromBody(body))
	if err != nil {
		return nil, err
	}

	// Verify the resolved credential actually belongs to this admin —
	// guards against a cross-admin replay if cache state ever leaks.
	matched := false
	for _, candidate := range waUser.credentials {
		if bytes.Equal(candidate.ID, credential.ID) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, fmt.Errorf("credential not found")
	}

	passkeyModel := &models.AdminPasskeyModel{Store: store}
	if err := passkeyModel.UpdateCredentialForRPID(admin.ID, rpID, credential); err != nil {
		return nil, fmt.Errorf("failed to update passkey: %w", err)
	}

	apiToken, err := createFullAPIAdminToken(store, admin, clientIP)
	if err != nil {
		return nil, fmt.Errorf("failed to create login token: %w", err)
	}
	if err := ConsumeAdminPendingSession(state.PendingSessionToken, store); err != nil {
		if revokeErr := (&models.TokenModelV2{Store: store}).DeleteToken(apiToken.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume partial admin session: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
		}
		return nil, fmt.Errorf("failed to consume partial admin session: %w", err)
	}
	passkeyCeremonyCache.Delete(ceremonyToken)

	return &AdminPasskeyLoginResult{
		Token:        apiToken.Token,
		LoginTokenID: apiToken.LoginTokenID,
		ExpiresAt:    *apiToken.ExpiresAt,
		Admin:        admin,
	}, nil
}
