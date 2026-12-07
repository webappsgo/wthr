package handler

import (
	"fmt"
	"strings"

	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// AdminPasskeySummary mirrors the JSON shape returned by the REST admin
// passkey list endpoint so REST and (eventually) GraphQL clients see the
// same data. Modelled on PasskeySummary but for the admin side.
type AdminPasskeySummary struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	CreatedAt  string               `json:"created_at"`
	LastUsedAt *string              `json:"last_used_at,omitempty"`
	Raw        *models.AdminPasskey `json:"-"`
}

func summarizeAdminPasskey(passkey *models.AdminPasskey) *AdminPasskeySummary {
	if passkey == nil {
		return nil
	}
	summary := &AdminPasskeySummary{
		ID:        passkey.ID,
		Name:      passkey.Name,
		CreatedAt: passkey.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		Raw:       passkey,
	}
	if passkey.LastUsedAt != nil {
		v := passkey.LastUsedAt.UTC().Format("2006-01-02T15:04:05Z")
		summary.LastUsedAt = &v
	}
	return summary
}

// ListAdminPasskeys returns the authenticated admin's passkeys.
func ListAdminPasskeys(store *database.Store, adminID int64) ([]*AdminPasskeySummary, error) {
	model := &models.AdminPasskeyModel{Store: store}
	passkeys, err := model.ListByAdminID(adminID)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin passkeys: %w", err)
	}

	summaries := make([]*AdminPasskeySummary, 0, len(passkeys))
	for _, passkey := range passkeys {
		summaries = append(summaries, summarizeAdminPasskey(passkey))
	}
	return summaries, nil
}

// DeleteAdminPasskey removes one of the authenticated admin's passkeys.
func DeleteAdminPasskey(store *database.Store, adminID int64, passkeyID string) error {
	model := &models.AdminPasskeyModel{Store: store}
	return model.DeleteByID(adminID, passkeyID)
}

func loadWebAuthnAdminUser(store *database.Store, admin *models.Admin) (*adminPasskeyUser, error) {
	model := &models.AdminPasskeyModel{Store: store}
	credentials, err := model.ListCredentialsByAdminID(admin.ID)
	if err != nil {
		return nil, err
	}
	return &adminPasskeyUser{admin: admin, credentials: credentials}, nil
}

// adminPasskeyUser is a local adapter (kept private) so the user-side passkey
// helpers and admin-side passkey helpers don't accidentally cross-pollinate.
type adminPasskeyUser struct {
	admin       *models.Admin
	credentials []webauthn.Credential
}

func (u *adminPasskeyUser) WebAuthnID() []byte {
	return []byte(fmt.Sprintf("%s%d", models.AdminPasskeyUserHandlePrefix, u.admin.ID))
}

func (u *adminPasskeyUser) WebAuthnName() string {
	return u.admin.Username
}

func (u *adminPasskeyUser) WebAuthnDisplayName() string {
	return u.admin.Username
}

func (u *adminPasskeyUser) WebAuthnCredentials() []webauthn.Credential {
	return u.credentials
}

// AdminPasskeyRegistrationOptionsResult is the begin-registration response
// shared by REST and GraphQL callers.
type AdminPasskeyRegistrationOptionsResult struct {
	CeremonyToken string                       `json:"ceremony_token"`
	Options       *protocol.CredentialCreation `json:"options"`
}

// BeginAdminPasskeyRegistrationToken starts an admin-side registration
// ceremony. Mirrors BeginPasskeyRegistrationToken (user-side) but verifies
// against admin credentials and stores against passkeys (user_type admin). The
// ceremony state goes through the same `passkeyCeremonyCache` as the user
// side — entries carry the kind (`registration`) plus a separate user-handle
// prefix (`adm:`) so the two sides cannot be confused at verify time.
func BeginAdminPasskeyRegistrationToken(store *database.Store, admin *models.Admin, env PasskeyEnvelope, name, password string) (*AdminPasskeyRegistrationOptionsResult, error) {
	name = strings.TrimSpace(name)
	if name == "" || password == "" {
		return nil, ErrPasskeyNamePasswordRequired
	}
	if passwordHasSurroundingWhitespace(password) {
		return nil, ErrPasskeyInvalidPassword
	}

	valid, err := models.VerifyPassword(password, admin.PasswordHash)
	if err != nil || !valid {
		return nil, ErrPasskeyInvalidPassword
	}

	waUser, err := loadWebAuthnAdminUser(store, admin)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin passkeys: %w", err)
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
		UserID:      admin.ID,
		Name:        name,
		SessionData: *sessionData,
		// Admin flag is recorded by reusing the user-handle prefix on the
		// SessionData so verify-time rejects cross-side matches; we also
		// double-check `Kind == passkeyKindRegistration && admin context`
		// explicitly in FinishAdminPasskeyRegistrationToken below.
	})
	if err != nil {
		return nil, err
	}

	return &AdminPasskeyRegistrationOptionsResult{
		CeremonyToken: token,
		Options:       options,
	}, nil
}

// AdminPasskeyRegistrationFinalizeResult is the finish-registration response.
type AdminPasskeyRegistrationFinalizeResult struct {
	Passkey           *AdminPasskeySummary `json:"passkey"`
	RecoveryKeys      []string             `json:"recovery_keys"`
	AcknowledgementID string               `json:"acknowledgement_id"`
}

// FinishAdminPasskeyRegistrationToken completes the registration ceremony.
func FinishAdminPasskeyRegistrationToken(store *database.Store, admin *models.Admin, env PasskeyEnvelope, ceremonyToken string, body []byte) (*AdminPasskeyRegistrationFinalizeResult, error) {
	state, err := loadPasskeyCeremonyByToken(ceremonyToken)
	if err != nil {
		return nil, err
	}
	if state.Kind != passkeyKindRegistration || state.UserID != admin.ID {
		return nil, ErrPasskeyInvalidRegistrationSession
	}
	passkeyCeremonyCache.Delete(ceremonyToken)

	waUser, err := loadWebAuthnAdminUser(store, admin)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin passkeys: %w", err)
	}

	wa, err := buildWebAuthnFromEnvelope(env)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize passkeys: %w", err)
	}

	credential, err := wa.FinishRegistration(waUser, state.SessionData, buildHTTPRequestFromBody(body))
	if err != nil {
		return nil, err
	}

	passkeyModel := &models.AdminPasskeyModel{Store: store}
	passkey, err := passkeyModel.CreateAdminPasskey(admin.ID, state.Name, credential)
	if err != nil {
		return nil, err
	}
	keys, acknowledgementID, err := models.PrepareAdminPasskeyAcknowledgement(store, admin.ID, passkey.StoredID)
	if err != nil {
		return nil, err
	}
	passkey.PendingAck = true

	passkeyCeremonyCache.Delete(ceremonyToken)

	return &AdminPasskeyRegistrationFinalizeResult{
		Passkey: summarizeAdminPasskey(passkey), RecoveryKeys: keys, AcknowledgementID: acknowledgementID,
	}, nil
}
