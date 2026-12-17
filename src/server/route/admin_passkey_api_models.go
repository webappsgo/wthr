package route

import (
	"time"

	"github.com/go-webauthn/webauthn/protocol"
)

// AdminPasskeyChallengeRequest carries the pending administrator session.
type AdminPasskeyChallengeRequest struct {
	SessionToken string `json:"session_token"`
}

// AdminPasskeyChallengeResponse contains the one-time assertion ceremony.
type AdminPasskeyChallengeResponse struct {
	OK            bool                          `json:"ok"`
	CeremonyToken string                        `json:"ceremony_token"`
	Options       *protocol.CredentialAssertion `json:"options"`
}

// AdminPasskeyVerifyRequest is the flattened WebAuthn assertion plus its
// one-time server ceremony token.
type AdminPasskeyVerifyRequest struct {
	CeremonyToken           string                                         `json:"ceremony_token"`
	ID                      string                                         `json:"id"`
	Type                    string                                         `json:"type"`
	RawID                   protocol.URLEncodedBase64                      `json:"rawId"`
	ClientExtensionResults  protocol.AuthenticationExtensionsClientOutputs `json:"clientExtensionResults,omitempty"`
	AuthenticatorAttachment string                                         `json:"authenticatorAttachment,omitempty"`
	Response                protocol.AuthenticatorAssertionResponse        `json:"response"`
}

// AdminPasskeyLoginIdentity contains only public administrator identity data.
type AdminPasskeyLoginIdentity struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
}

// AdminPasskeyVerifyData contains the Bearer token issued after passkey login.
type AdminPasskeyVerifyData struct {
	Token     string                    `json:"token"`
	Admin     AdminPasskeyLoginIdentity `json:"admin"`
	ExpiresAt time.Time                 `json:"expires_at"`
}

// AdminPasskeyVerifyResponse confirms authentication and returns the token.
type AdminPasskeyVerifyResponse struct {
	OK   bool                   `json:"ok"`
	Data AdminPasskeyVerifyData `json:"data"`
}

// AdminPasskeyDeleteRequest optionally confirms deletion with the password.
type AdminPasskeyDeleteRequest struct {
	CurrentPassword string `json:"current_password,omitempty"`
}

// AdminPasskeyDeleteResponse confirms a successful passkey deletion.
type AdminPasskeyDeleteResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}
