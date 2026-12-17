package handler

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

var errAdminReauthenticationRequired = errors.New("admin reauthentication required")
var errAdminReauthenticationPassword = errors.New("admin password is invalid")
var errAdminReauthenticationTOTP = errors.New("admin TOTP code is invalid")

// VerifyAdminCredentialProof checks the current password and exactly one
// enrolled second factor. Accounts without a second factor use the password.
func VerifyAdminCredentialProof(r *http.Request, store *database.Store, admin *model.Admin, password, totpCode, challengeID string, credential []byte) error {
	if admin == nil || strings.TrimSpace(password) == "" {
		return errAdminReauthenticationPassword
	}
	validPassword, err := model.VerifyPassword(password, admin.PasswordHash)
	if err != nil || !validPassword {
		return errAdminReauthenticationPassword
	}
	status, err := model.AdminTOTPStatusFor(store, admin.ID)
	if err != nil {
		return err
	}
	var passkeys []webauthn.Credential
	if rpID, _, rpErr := adminReauthenticationOrigin(r); rpErr == nil {
		passkeys, err = (&model.AdminPasskeyModel{Store: store}).ListCredentialsByAdminIDForRPID(admin.ID, rpID)
		if err != nil {
			return err
		}
	}
	hasPasskeyProof := strings.TrimSpace(challengeID) != "" || len(credential) != 0
	if !status.Enabled && len(passkeys) == 0 {
		if strings.TrimSpace(totpCode) != "" || hasPasskeyProof {
			return errAdminReauthenticationRequired
		}
		return nil
	}
	if (strings.TrimSpace(totpCode) != "") == hasPasskeyProof {
		return errAdminReauthenticationRequired
	}
	if strings.TrimSpace(totpCode) != "" {
		if !status.Enabled {
			return errAdminReauthenticationTOTP
		}
		valid, err := model.VerifyAdminTOTP(store, admin.ID, totpCode, false)
		if err != nil || !valid {
			return errAdminReauthenticationTOTP
		}
		return nil
	}
	if len(passkeys) == 0 || strings.TrimSpace(challengeID) == "" || len(credential) == 0 {
		return errAdminReauthenticationRequired
	}
	return VerifyAdminReauthenticationAssertion(r, store, admin, challengeID, credential)
}

func adminReauthenticationBinding(r *http.Request) (string, bool) {
	if authType, ok := reqctx.GetValue(r.Context(), "auth_type"); ok && authType == "admin_token" {
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if token == "" {
			return "", false
		}
		digest := sha256.Sum256([]byte("token:" + token))
		return hex.EncodeToString(digest[:]), true
	}
	if sessionHash, ok := reqctx.GetValue(r.Context(), "admin_session_hash"); ok {
		if value, valid := sessionHash.(string); valid && value != "" {
			digest := sha256.Sum256([]byte("session:" + value))
			return hex.EncodeToString(digest[:]), true
		}
	}
	return "", false
}

func adminReauthenticationOrigin(r *http.Request) (string, string, error) {
	envelope := adminPasskeyEnvelope(r)
	_, rpID, err := passkeyOriginParts(envelope)
	if err != nil {
		return "", "", err
	}
	scheme := "http"
	if envelope.HTTPS {
		scheme = "https"
	}
	return rpID, scheme + "://" + envelope.Host, nil
}

// BeginReauthenticationChallenge issues a five-minute assertion challenge
// bound to the authenticated admin session or API token.
// @Summary Begin administrator passkey reauthentication
// @Description Issue a five-minute WebAuthn assertion challenge bound to the authenticated admin credential.
// @Tags Admin security
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} map[string]interface{} "Challenge ID and WebAuthn request options"
// @Failure 401 {object} map[string]interface{} "Reauthentication required"
// @Router /api/v1/server/{admin_path}/{admin_username}/profile/security/reauthenticate/passkey/challenge [post]
func (h *AdminPasskeyHandler) BeginReauthenticationChallenge(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	binding, ok := adminReauthenticationBinding(r)
	if !ok {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.passkey.not_authenticated")
		return
	}
	rpID, origin, err := adminReauthenticationOrigin(r)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusBadRequest, "errors.server.passkey_reauthentication_is_unavailable")
		return
	}
	waUser, err := loadWebAuthnAdminUser(h.DB, admin, rpID)
	if err != nil || len(waUser.credentials) == 0 {
		writeTranslatedAPIError(w, r, http.StatusUnauthorized, "errors.server.reauthentication_required")
		return
	}
	wa, err := buildWebAuthnFromEnvelope(adminPasskeyEnvelope(r))
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.passkey_reauthentication_is_unavailable")
		return
	}
	options, sessionData, err := wa.BeginLogin(waUser)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.failed_to_begin_passkey_reauthentication")
		return
	}
	serialized, err := json.Marshal(sessionData)
	if err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.failed_to_save_passkey_challenge")
		return
	}
	id := uuid.NewString()
	if _, err := database.ExecContext(r.Context(), h.DB, database.TimeoutWrite,
		`INSERT INTO webauthn_challenges (id,purpose,user_type,user_id,binding,challenge,rp_id,origin,session_data,expires_at,used_at) VALUES (?,'reauth','admin',?,?,?,?,?,?,?,NULL)`,
		id, admin.ID, binding, sessionData.Challenge, rpID, origin, string(serialized), time.Now().UTC().Add(5*time.Minute).Unix()); err != nil {
		writeTranslatedAPIError(w, r, http.StatusInternalServerError, "errors.server.failed_to_save_passkey_challenge")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": map[string]interface{}{"challenge_id": id, "public_key": options}})
}

// VerifyAdminReauthenticationAssertion consumes and verifies one admin
// assertion challenge against the same session or API token that requested it.
func VerifyAdminReauthenticationAssertion(r *http.Request, store *database.Store, admin *model.Admin, challengeID string, credential []byte) error {
	challengeID = strings.TrimSpace(challengeID)
	if admin == nil || admin.ID <= 0 || challengeID == "" || len(credential) == 0 {
		return errAdminReauthenticationRequired
	}
	binding, ok := adminReauthenticationBinding(r)
	if !ok {
		return errAdminReauthenticationRequired
	}
	ctx, cancel := context.WithTimeout(r.Context(), database.TimeoutWrite)
	defer cancel()
	now := time.Now().UTC()
	var stored, storedRPID, storedOrigin, storedChallenge string
	err := database.WithTransaction(ctx, store, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx,
			`SELECT session_data,rp_id,origin,challenge FROM webauthn_challenges WHERE id=? AND purpose='reauth' AND user_type='admin' AND user_id=? AND binding=? AND used_at IS NULL AND expires_at>?`,
			challengeID, admin.ID, binding, now.Unix()).Scan(&stored, &storedRPID, &storedOrigin, &storedChallenge); err != nil {
			return errAdminReauthenticationRequired
		}
		result, err := tx.ExecContext(ctx,
			`UPDATE webauthn_challenges SET used_at=? WHERE id=? AND purpose='reauth' AND user_type='admin' AND user_id=? AND binding=? AND used_at IS NULL AND expires_at>?`,
			now.Unix(), challengeID, admin.ID, binding, now.Unix())
		if err != nil {
			return err
		}
		deleted, err := result.RowsAffected()
		if err != nil || deleted != 1 {
			return errAdminReauthenticationRequired
		}
		return nil
	})
	if err != nil {
		return errAdminReauthenticationRequired
	}
	var sessionData webauthn.SessionData
	if json.Unmarshal([]byte(stored), &sessionData) != nil {
		return errAdminReauthenticationRequired
	}
	rpID, origin, originErr := adminReauthenticationOrigin(r)
	if originErr != nil {
		return errAdminReauthenticationRequired
	}
	if subtle.ConstantTimeCompare([]byte(storedRPID), []byte(rpID)) != 1 ||
		subtle.ConstantTimeCompare([]byte(storedOrigin), []byte(origin)) != 1 ||
		subtle.ConstantTimeCompare([]byte(storedChallenge), []byte(sessionData.Challenge)) != 1 {
		return errAdminReauthenticationRequired
	}
	waUser, err := loadWebAuthnAdminUser(store, admin, rpID)
	if err != nil {
		return errAdminReauthenticationRequired
	}
	wa, err := buildWebAuthnFromEnvelope(adminPasskeyEnvelope(r))
	if err != nil {
		return errAdminReauthenticationRequired
	}
	verified, err := wa.FinishLogin(waUser, sessionData, cloneRequestWithBody(r, credential))
	if err != nil || verified == nil {
		return errAdminReauthenticationRequired
	}
	return (&model.AdminPasskeyModel{Store: store}).UpdateCredentialForRPID(admin.ID, rpID, verified)
}
