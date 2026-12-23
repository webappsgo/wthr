package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

type TwoFactorHandler struct {
	DB *database.Store
}

var errUserTwoFactorDisabled = errors.New("user two-factor authentication is disabled")

type TwoFactorStatusResponse = route.UserTwoFactorStatusResponse

type TwoFactorSetupResponse struct {
	Secret    string `json:"secret"`
	QRCode    string `json:"qr_code"`
	ManualURL string `json:"manual_url"`
	Account   string `json:"account"`
	Issuer    string `json:"issuer"`
}

type RecoveryKeysResponse struct {
	Message           string   `json:"message,omitempty"`
	RecoveryKeys      []string `json:"recovery_keys"`
	AcknowledgementID string   `json:"acknowledgement_id"`
}

// LoadCurrentUserTwoFactorStatus returns the same payload used by GET /api/v1/users/security/2fa.
func LoadCurrentUserTwoFactorStatus(db *database.Store, user *model.User) (*TwoFactorStatusResponse, error) {
	h := &TwoFactorHandler{DB: db}
	return h.loadCurrentUserTwoFactorStatus(user)
}

// PrepareCurrentUserTwoFactorSetup creates the server-side pending TOTP setup used by the enrollment form.
func PrepareCurrentUserTwoFactorSetup(db *database.Store, user *model.User) (*TwoFactorSetupResponse, error) {
	h := &TwoFactorHandler{DB: db}
	return h.prepareCurrentUserTwoFactorSetup(user)
}

// EnableCurrentUserTwoFactor verifies a pending server-side TOTP setup.
func EnableCurrentUserTwoFactor(db *database.Store, user *model.User, secret string, code string) (*RecoveryKeysResponse, error) {
	h := &TwoFactorHandler{DB: db}
	return h.enableCurrentUserTwoFactor(user, secret, code)
}

// DisableCurrentUserTwoFactor applies the same 2FA disable flow used by POST /api/v1/users/security/2fa/disable.
func DisableCurrentUserTwoFactor(db *database.Store, user *model.User, currentPassword, totpCode, recoveryKey string) error {
	h := &TwoFactorHandler{DB: db}
	return h.disableCurrentUserTwoFactor(user, currentPassword, totpCode, recoveryKey)
}

// VerifyCurrentUserTwoFactorCode applies the same verification flow used by POST /api/v1/users/security/2fa/verify.
func VerifyCurrentUserTwoFactorCode(db *database.Store, user *model.User, code string) error {
	h := &TwoFactorHandler{DB: db}
	return h.verifyCurrentUserTwoFactorCode(user, code)
}

// RegenerateCurrentUserRecoveryKeys applies the same recovery-key regeneration flow used by POST /api/v1/users/security/recovery/regenerate.
func RegenerateCurrentUserRecoveryKeys(db *database.Store, user *model.User, currentPassword, totpCode string) (*RecoveryKeysResponse, error) {
	h := &TwoFactorHandler{DB: db}
	return h.regenerateCurrentUserRecoveryKeys(user, currentPassword, totpCode)
}

func (h *TwoFactorHandler) loadCurrentUserTwoFactorStatus(user *model.User) (*TwoFactorStatusResponse, error) {
	recoveryKeysCount := 0
	if user.TwoFactorEnabled {
		recoveryKeyModel := &model.RecoveryKeyModel{Store: h.DB}
		count, err := recoveryKeyModel.GetUnusedKeysCount(int(user.ID))
		if err != nil {
			return nil, err
		}
		recoveryKeysCount = count
	}

	return &TwoFactorStatusResponse{
		Enabled:           user.TwoFactorEnabled,
		RecoveryKeysCount: recoveryKeysCount,
	}, nil
}

func (h *TwoFactorHandler) prepareCurrentUserTwoFactorSetup(user *model.User) (*TwoFactorSetupResponse, error) {
	if !currentUserTwoFactorAllowed() {
		return nil, errUserTwoFactorDisabled
	}
	if user.TwoFactorEnabled {
		return nil, fmt.Errorf("two-factor authentication is already enabled")
	}

	secret, qrCodeDataURL, err := util.GenerateTOTPSecret(user.Email, "Weather")
	if err != nil {
		return nil, fmt.Errorf("failed to generate 2FA secret")
	}
	invalidateUserPasskeyRegistration(user.ID)
	if err := model.BeginUserTOTPSetup(h.DB, user.ID, secret); err != nil {
		return nil, err
	}

	return &TwoFactorSetupResponse{
		Secret:    secret,
		QRCode:    qrCodeDataURL,
		ManualURL: util.GenerateOTPAuthURL(user.Email, secret, "Weather"),
		Account:   user.Email,
		Issuer:    "Weather",
	}, nil
}

func (h *TwoFactorHandler) enableCurrentUserTwoFactor(user *model.User, secret string, code string) (*RecoveryKeysResponse, error) {
	if !currentUserTwoFactorAllowed() {
		return nil, errUserTwoFactorDisabled
	}
	if user.TwoFactorEnabled {
		return nil, fmt.Errorf("two-factor authentication is already enabled")
	}

	if secret != "" {
		return nil, fmt.Errorf("client-supplied TOTP secrets are not accepted")
	}
	recoveryKeys, acknowledgementID, err := model.VerifyPendingUserTOTP(h.DB, user.ID, code)
	if err != nil {
		return nil, err
	}

	return &RecoveryKeysResponse{
		AcknowledgementID: acknowledgementID,
		RecoveryKeys:      recoveryKeys,
	}, nil
}

func (h *TwoFactorHandler) disableCurrentUserTwoFactor(user *model.User, currentPassword, totpCode, recoveryKey string) error {
	if !user.TwoFactorEnabled {
		return fmt.Errorf("two-factor authentication is not enabled")
	}
	if (strings.TrimSpace(totpCode) == "") == (strings.TrimSpace(recoveryKey) == "") {
		return fmt.Errorf("exactly one second-factor proof is required")
	}

	userModel := &model.UserModel{Store: h.DB}
	if !userModel.CheckPassword(user, currentPassword) {
		return fmt.Errorf("invalid password")
	}
	if strings.TrimSpace(recoveryKey) != "" {
		return model.DisableUserTwoFactorWithRecoveryKey(h.DB, user.ID, recoveryKey)
	}
	if err := h.verifyCurrentUserTwoFactorCode(user, strings.TrimSpace(totpCode)); err != nil {
		return err
	}
	return model.DisableUserTwoFactor(h.DB, user.ID)
}

func (h *TwoFactorHandler) verifyCurrentUserTwoFactorCode(user *model.User, code string) error {
	if !user.TwoFactorEnabled {
		return fmt.Errorf("two-factor authentication is not enabled")
	}

	secret, err := model.DecryptTwoFactorSecret(user.TwoFactorSecret)
	if err != nil {
		return fmt.Errorf("invalid verification code")
	}

	valid, err := util.VerifyTOTP(secret, code)
	if err != nil || !valid {
		return fmt.Errorf("invalid verification code")
	}

	return nil
}

func (h *TwoFactorHandler) regenerateCurrentUserRecoveryKeys(user *model.User, currentPassword, totpCode string) (*RecoveryKeysResponse, error) {
	if !(&model.UserModel{Store: h.DB}).CheckPassword(user, currentPassword) {
		return nil, fmt.Errorf("invalid password")
	}
	if user.TwoFactorEnabled {
		if err := h.verifyCurrentUserTwoFactorCode(user, totpCode); err != nil {
			return nil, err
		}
	} else {
		hasPasskeys, err := (&model.UserPasskeyModel{Store: h.DB}).HasPasskeys(user.ID)
		if err != nil {
			return nil, err
		}
		if !hasPasskeys {
			return nil, fmt.Errorf("two-factor authentication is not enabled")
		}
	}

	recoveryKeyModel := &model.RecoveryKeyModel{Store: h.DB}
	recoveryKeys, err := recoveryKeyModel.GenerateRecoveryKeys(int(user.ID))
	if err != nil {
		return nil, fmt.Errorf("failed to generate recovery keys")
	}

	return &RecoveryKeysResponse{
		Message:      "Recovery keys regenerated successfully",
		RecoveryKeys: recoveryKeys,
	}, nil
}

// GetTwoFactorStatus returns the 2FA status for the authenticated user (API endpoint)
// @Summary Get 2FA status
// @Description Get the current user's two-factor authentication status.
// @Tags User
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "2FA status"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/security/2fa [get]
func (h *TwoFactorHandler) GetTwoFactorStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.twofa.not_authenticated"))
		return
	}

	status, err := h.loadCurrentUserTwoFactorStatus(user)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.twofa.failed_to_get_two_factor_status"))
		return
	}

	RespondSuccessData(w, r, *status)
}

// ShowSecurityPage renders the security settings page
func (h *TwoFactorHandler) ShowSecurityPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}

	// Get recovery keys count if 2FA is enabled
	var recoveryKeysCount int
	if user.TwoFactorEnabled {
		recoveryKeyModel := &model.RecoveryKeyModel{Store: h.DB}
		recoveryKeysCount, _ = recoveryKeyModel.GetUnusedKeysCount(int(user.ID))
	}

	passkeyModel := &model.UserPasskeyModel{Store: h.DB}
	passkeys, _ := passkeyModel.ListByUserID(user.ID)
	hasActivePasskeys, _ := passkeyModel.HasPasskeys(user.ID)
	if hasActivePasskeys && recoveryKeysCount == 0 {
		recoveryKeyModel := &model.RecoveryKeyModel{Store: h.DB}
		recoveryKeysCount, _ = recoveryKeyModel.GetUnusedKeysCount(int(user.ID))
	}

	NegotiateResponse(w, r, "page/user/security.tmpl", map[string]interface{}{
		"title":                    Translate(r, "user.security_settings"),
		"user":                     user,
		"recoveryKeysCount":        recoveryKeysCount,
		"passkeys":                 passkeys,
		"hasPasskeys":              hasActivePasskeys,
		"passkeysHostnameRequired": passkeyHostnameRequired(r),
		"allowTwoFactor":           currentUserTwoFactorAllowed(),
		"flash":                    TakeFlash(w, r),
	})
}

// RevokeUserPasskey removes one passkey after a current-password check.
// Route: POST /users/security/passkeys/{passkey_id}/revoke
func (h *TwoFactorHandler) RevokeUserPasskey(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security/passkeys", http.StatusSeeOther)
		return
	}
	passkeyID := strings.TrimSpace(chi.URLParam(r, "passkey_id"))
	password := r.PostForm.Get("current_password")
	if passkeyID == "" || strings.TrimSpace(password) == "" {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security/passkeys", http.StatusSeeOther)
		return
	}
	userModel := &model.UserModel{Store: h.DB}
	if !userModel.CheckPassword(user, password) {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security/passkeys", http.StatusSeeOther)
		return
	}
	passkeyModel := &model.UserPasskeyModel{Store: h.DB}
	if err := passkeyModel.DeleteByID(user.ID, passkeyID); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security/passkeys", http.StatusSeeOther)
		return
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, "/users/security/passkeys", http.StatusSeeOther)
}

// ShowTwoFactorSetupForm renders the no-JavaScript TOTP enrollment path.
func (h *TwoFactorHandler) ShowTwoFactorSetupForm(w http.ResponseWriter, r *http.Request) {
	_, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	h.renderTwoFactorForm(w, r, nil, nil, "", "")
}

// StartTwoFactorSetupForm starts TOTP enrollment after a password check.
func (h *TwoFactorHandler) StartTwoFactorSetupForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil || !(&model.UserModel{Store: h.DB}).CheckPassword(user, r.FormValue("current_password")) {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	setup, err := h.prepareCurrentUserTwoFactorSetup(user)
	if err != nil {
		if errors.Is(err, errUserTwoFactorDisabled) {
			SetFlash(w, r, "error", "errors.validation_failed")
		}
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	h.renderTwoFactorForm(w, r, setup, nil, "", "")
}

// EnableTwoFactorForm completes enrollment and displays recovery keys once.
func (h *TwoFactorHandler) EnableTwoFactorForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	code := r.PostForm.Get("code")
	if code == "" {
		h.renderTwoFactorForm(w, r, nil, nil, "", Translate(r, "errors.twofa.invalid_verification_code"))
		return
	}
	response, err := EnableCurrentUserTwoFactor(h.DB, user, "", code)
	if err != nil {
		h.renderTwoFactorForm(w, r, nil, nil, "", Translate(r, "errors.twofa.invalid_verification_code"))
		return
	}
	h.renderTwoFactorForm(w, r, nil, response.RecoveryKeys, response.AcknowledgementID, "")
}

// DisableTwoFactorForm disables 2FA through the server-rendered password form.
func (h *TwoFactorHandler) DisableTwoFactorForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("current_password") == "" {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	if err := DisableCurrentUserTwoFactor(h.DB, user, r.PostForm.Get("current_password"), r.PostForm.Get("totp_code"), r.PostForm.Get("recovery_key")); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, "/users/security", http.StatusSeeOther)
}

// RegenerateRecoveryKeysForm displays the newly issued keys in a no-store page.
func (h *TwoFactorHandler) RegenerateRecoveryKeysForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil || r.PostForm.Get("current_password") == "" || (user.TwoFactorEnabled && r.PostForm.Get("totp_code") == "") {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	response, err := RegenerateCurrentUserRecoveryKeys(h.DB, user, r.PostForm.Get("current_password"), r.PostForm.Get("totp_code"))
	if err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users/security", http.StatusSeeOther)
		return
	}
	h.renderTwoFactorForm(w, r, nil, response.RecoveryKeys, "", "")
}

func (h *TwoFactorHandler) renderTwoFactorForm(w http.ResponseWriter, r *http.Request, setup *TwoFactorSetupResponse, recoveryKeys []string, acknowledgementID string, errorMessage string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	middleware.RenderHTML(w, r, http.StatusOK, "page/user/twofa_setup.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":              Translate(r, "security.enable_2fa"),
		"page":               "security",
		"setup":              setup,
		"recovery_keys":      recoveryKeys,
		"acknowledgement_id": acknowledgementID,
		"error":              errorMessage,
	}))
}

// StartTwoFactorSetup requires a fresh password before creating encrypted pending setup state.
func (h *TwoFactorHandler) StartTwoFactorSetup(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	var req route.UserTOTPSetupRequest
	if !decodeUserSecurityJSON(w, r, &req) || strings.TrimSpace(req.CurrentPassword) == "" {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}
	if !(&model.UserModel{Store: h.DB}).CheckPassword(user, req.CurrentPassword) {
		Unauthorized(w, r, Translate(r, "errors.auth.invalid_password"))
		return
	}
	setup, err := h.prepareCurrentUserTwoFactorSetup(user)
	if err != nil {
		if errors.Is(err, errUserTwoFactorDisabled) {
			RespondError(w, r, http.StatusForbidden, "TWO_FACTOR_DISABLED", Translate(r, "errors.validation_failed"))
			return
		}
		BadRequest(w, r, Translate(r, "errors.twofa.failed_to_prepare_setup"))
		return
	}
	RespondSuccessData(w, r, route.UserTOTPSetupResponse{Status: "pending_setup", Secret: setup.Secret, QRCode: setup.QRCode})
}

// EnableTwoFactor verifies the server-side pending TOTP setup and returns recovery keys once.
// The credential remains inactive until the acknowledgement endpoint consumes its ID.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body Enable2FARequest true "Six-digit code for the pending TOTP setup"
// @Success 200 {object} map[string]interface{} "One-time recovery keys and acknowledgement ID"
// @Failure 400 {object} map[string]interface{} "Invalid code"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Failure 409 {object} map[string]interface{} "No pending TOTP setup"
// @Router /api/v1/users/security/2fa/verify [post]
type Enable2FARequest = route.UserTOTPVerifyRequest

func (h *TwoFactorHandler) EnableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req Enable2FARequest

	if !decodeUserSecurityJSON(w, r, &req) || strings.TrimSpace(req.Code) == "" {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}
	response, err := h.enableCurrentUserTwoFactor(user, "", strings.TrimSpace(req.Code))
	if err != nil {
		if errors.Is(err, errUserTwoFactorDisabled) {
			RespondError(w, r, http.StatusForbidden, "TWO_FACTOR_DISABLED", Translate(r, "errors.validation_failed"))
			return
		}
		if errors.Is(err, model.ErrPendingMFASetupNotFound) || errors.Is(err, model.ErrPendingMFASetupExpired) || errors.Is(err, model.ErrPendingMFASetupVerified) || errors.Is(err, model.ErrPendingMFAAcknowledge) || err.Error() == "two-factor authentication is already enabled" {
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "TOTP_SETUP_MISSING", "message": Translate(r, "errors.twofa.failed_to_prepare_setup")})
			return
		}
		if err.Error() == "invalid verification code" {
			BadRequest(w, r, Translate(r, "errors.twofa.invalid_verification_code"))
			return
		}
		log.Printf("twofa enable error: %v", err)
		InternalError(w, r, Translate(r, "errors.twofa.failed_to_enable_two_factor"))
		return
	}

	RespondSuccessData(w, r, route.UserTOTPVerifyResponse{Status: "pending_ack", RecoveryKeys: response.RecoveryKeys, AcknowledgementID: response.AcknowledgementID})
}

// DisableTwoFactor disables TOTP after the current password and exactly one second-factor proof.
// @Summary Disable 2FA
// @Description Disable two-factor authentication. Requires current password.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body object true "current_password and exactly one of totp_code or recovery_key"
// @Success 200 {object} map[string]interface{} "2FA disabled"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Wrong password or not authenticated"
// @Router /api/v1/users/security/2fa/disable [post]
func (h *TwoFactorHandler) DisableTwoFactor(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req route.UserTOTPDisableRequest
	if !decodeUserSecurityJSON(w, r, &req) || req.CurrentPassword == "" {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}
	if (strings.TrimSpace(req.TOTPCode) == "") == (strings.TrimSpace(req.RecoveryKey) == "") {
		writeTranslatedAPIError(w, r, http.StatusUnprocessableEntity, "errors.twofa.invalid_verification_code")
		return
	}
	if err := h.disableCurrentUserTwoFactor(user, req.CurrentPassword, req.TOTPCode, req.RecoveryKey); err != nil {
		switch err.Error() {
		case "two-factor authentication is not enabled":
			BadRequest(w, r, Translate(r, "errors.twofa.two_factor_authentication_is_not_enabled"))
			return
		case "invalid password":
			Unauthorized(w, r, Translate(r, "errors.twofa.invalid_password"))
			return
		case "invalid verification code":
			Unauthorized(w, r, Translate(r, "errors.twofa.invalid_verification_code"))
			return
		case "exactly one second-factor proof is required":
			writeTranslatedAPIError(w, r, http.StatusUnprocessableEntity, "errors.twofa.invalid_verification_code")
			return
		default:
			log.Printf("twofa disable error: %v", err)
			InternalError(w, r, Translate(r, "errors.twofa.failed_to_disable_two_factor"))
			return
		}
	}

	RespondSuccessData(w, r, route.UserTOTPDisableResponse{})
}

// RegenerateRecoveryKeys generates new recovery keys for a user
// @Summary Regenerate recovery keys
// @Description Invalidate existing recovery keys and generate new ones. Requires the current password and TOTP when TOTP is enabled.
// @Tags User
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body object true "current_password and totp_code when TOTP is enabled"
// @Success 200 {object} map[string]interface{} "New recovery keys"
// @Failure 400 {object} map[string]interface{} "Invalid code"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/users/security/recovery/regenerate [post]
func (h *TwoFactorHandler) RegenerateRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}

	var req route.UserRecoveryRegenerateRequest
	if !decodeUserSecurityJSON(w, r, &req) || strings.TrimSpace(req.CurrentPassword) == "" {
		BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
		return
	}
	if !(&model.UserModel{Store: h.DB}).CheckPassword(user, req.CurrentPassword) {
		Unauthorized(w, r, Translate(r, "errors.twofa.invalid_password"))
		return
	}
	if user.TwoFactorEnabled {
		if strings.TrimSpace(req.TOTPCode) == "" || req.ChallengeID != "" || len(req.Credential) != 0 {
			BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
			return
		}
		if err := h.verifyCurrentUserTwoFactorCode(user, req.TOTPCode); err != nil {
			Unauthorized(w, r, Translate(r, "errors.twofa.invalid_verification_code"))
			return
		}
	} else {
		hasPasskeys, err := (&model.UserPasskeyModel{Store: h.DB}).HasPasskeys(user.ID)
		if err != nil {
			InternalError(w, r, Translate(r, "errors.twofa.failed_to_regenerate_recovery_keys"))
			return
		}
		if hasPasskeys {
			_, binding, identityOK := privacyIdentity(r)
			factor := &privacySecondFactor{Type: "passkey", ChallengeID: req.ChallengeID, Proof: req.Credential}
			if strings.TrimSpace(req.TOTPCode) != "" || !identityOK || !(&PrivacyRequestHandler{Users: h.DB}).verifyPrivacySecondFactor(r, user, binding, factor) {
				privacyReauthFailure(w, r)
				return
			}
		} else if req.TOTPCode != "" || req.ChallengeID != "" || len(req.Credential) != 0 {
			BadRequest(w, r, Translate(r, "errors.notifications.channels.invalid_request"))
			return
		}
	}
	keys, err := (&model.RecoveryKeyModel{Store: h.DB}).GenerateRecoveryKeys(int(user.ID))
	if err != nil {
		log.Printf("twofa regenerate recovery keys error: %v", err)
		InternalError(w, r, Translate(r, "errors.twofa.failed_to_regenerate_recovery_keys"))
		return
	}
	RespondSuccessData(w, r, route.UserRecoveryKeysResponse{Message: Translate(r, "success.twofa.recovery_keys_regenerated_successfully"), RecoveryKeys: keys})
}

func decodeUserSecurityJSON(w http.ResponseWriter, r *http.Request, destination interface{}) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return false
	}
	var trailing interface{}
	return decoder.Decode(&trailing) == io.EOF
}
