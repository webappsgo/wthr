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

func loadWebAuthnAdminUser(store *database.Store, admin *models.Admin, rpIDs ...string) (*adminPasskeyUser, error) {
	rpID := ""
	if len(rpIDs) > 0 {
		rpID = rpIDs[0]
	} else {
		var err error
		rpID, err = models.DefaultPasskeyRPID()
		if err != nil {
			return nil, err
		}
	}
	model := &models.AdminPasskeyModel{Store: store}
	credentials, err := model.ListCredentialsByAdminIDForRPID(admin.ID, rpID)
	if err != nil {
		return nil, err
	}
	handle, err := models.EnsureWebAuthnUserHandle(store, models.OwnerTypeAdmin, admin.ID, rpID)
	if err != nil {
		return nil, err
	}
	return &adminPasskeyUser{admin: admin, credentials: credentials, userHandle: handle}, nil
}

// adminPasskeyUser is a local adapter (kept private) so the user-side passkey
// helpers and admin-side passkey helpers don't accidentally cross-pollinate.
type adminPasskeyUser struct {
	admin       *models.Admin
	credentials []webauthn.Credential
	userHandle  []byte
}

func (u *adminPasskeyUser) WebAuthnID() []byte {
	return append([]byte(nil), u.userHandle...)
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
// side and carries the account kind and request-resolved RP ID.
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

	_, rpID, err := passkeyOriginParts(env)
	if err != nil {
		return nil, err
	}
	waUser, err := loadWebAuthnAdminUser(store, admin, rpID)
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
		OwnerType:   models.OwnerTypeAdmin,
		UserID:      admin.ID,
		RPID:        rpID,
		Name:        name,
		SessionData: *sessionData,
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
	_, rpID, rpErr := passkeyOriginParts(env)
	if rpErr != nil || state.Kind != passkeyKindRegistration || state.OwnerType != models.OwnerTypeAdmin || state.UserID != admin.ID || state.RPID != rpID {
		return nil, ErrPasskeyInvalidRegistrationSession
	}
	passkeyCeremonyCache.Delete(ceremonyToken)

	waUser, err := loadWebAuthnAdminUser(store, admin, rpID)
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
	passkey, err := passkeyModel.CreateAdminPasskeyForRPID(admin.ID, state.Name, rpID, credential)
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
