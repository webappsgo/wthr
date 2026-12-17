package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// AdminTOTPHandler manages each administrator's own TOTP and recovery codes.
type AdminTOTPHandler struct{ DB *database.Store }

// NewAdminTOTPHandler creates an admin MFA handler using the admins database.
func NewAdminTOTPHandler(db *database.Store) *AdminTOTPHandler { return &AdminTOTPHandler{DB: db} }

func (h *AdminTOTPHandler) currentAdmin(r *http.Request) (*model.Admin, bool) {
	raw, ok := reqctx.GetValue(r.Context(), "admin_id")
	if !ok {
		return nil, false
	}
	var id int64
	switch v := raw.(type) {
	case int:
		id = int64(v)
	case int64:
		id = v
	default:
		return nil, false
	}
	if id <= 0 {
		return nil, false
	}
	admin, err := (&model.AdminModel{Store: h.DB}).GetByID(id)
	return admin, err == nil && admin != nil
}

// ShowSecurityPage renders the signed-in administrator's MFA profile page.
func (h *AdminTOTPHandler) ShowSecurityPage(w http.ResponseWriter, r *http.Request) {
	h.renderSecurityPage(w, r, http.StatusOK, "")
}

func (h *AdminTOTPHandler) renderSecurityPage(w http.ResponseWriter, r *http.Request, pageStatus int, errorKey string) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	status, err := model.AdminTOTPStatusFor(h.DB, admin.ID)
	if err != nil {
		http.Error(w, Translate(r, "errors.admin.totp.status_failed"), http.StatusInternalServerError)
		return
	}
	passkeys, err := ListAdminPasskeys(h.DB, admin.ID)
	if err != nil {
		http.Error(w, Translate(r, "errors.admin.totp.status_failed"), http.StatusInternalServerError)
		return
	}
	sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
	sessions, err := sessionModel.GetActiveSessions(admin.ID)
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.totp.title"), "message": Translate(r, "errors.admin.admins.failed_to_fetch_sessions")}))
		return
	}
	currentSessionID := currentAdminSessionID(r, sessionModel, admin.ID)
	items := make([]adminSecuritySession, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, adminSecuritySession{ID: session.ID, CreatedAt: session.CreatedAt, LastSeenAt: session.LastUsedAt, IP: session.IPAddress, UserAgent: session.UserAgent, Current: session.ID == currentSessionID})
	}
	formError := ""
	if errorKey != "" {
		formError = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, pageStatus, "admin/admin_totp.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.totp.title"), "page": "profile-security", "breadcrumb": Translate(r, "admin.totp.title"), "totp": status, "passkeys": passkeys, "passkeys_hostname_required": passkeyHostnameRequired(r), "sessions": items, "form_error": formError,
	}))
}

// Status returns the current administrator MFA state without exposing secrets.
func (h *AdminTOTPHandler) Status(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	status, err := model.AdminTOTPStatusFor(h.DB, admin.ID)
	if err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.status_failed"), nil)
		return
	}
	totpJSON(w, r, http.StatusOK, true, "", map[string]interface{}{"enabled": status.Enabled, "recovery_keys_remaining": status.RecoveryKeysCount})
}

// SetupTOTP stages a new encrypted TOTP secret after current-password confirmation.
func (h *AdminTOTPHandler) SetupTOTP(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	var req serverroute.AdminTOTPSetupRequest
	if !decodeAdminTOTPRequest(w, r, &req) {
		return
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.password_invalid"), nil)
		return
	}
	if valid, _ := model.VerifyPassword(req.CurrentPassword, admin.PasswordHash); !valid {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.password_invalid"), nil)
		return
	}
	status, err := model.AdminTOTPStatusFor(h.DB, admin.ID)
	if err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.status_failed"), nil)
		return
	}
	if status.Enabled {
		totpJSON(w, r, http.StatusConflict, false, Translate(r, "errors.admin.totp.already_enabled"), nil)
		return
	}
	secret, qr, err := util.GenerateTOTPSecret(admin.Username, "Weather Admin")
	if err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.setup_failed"), nil)
		return
	}
	if err := model.StorePendingAdminTOTPSecret(h.DB, admin.ID, secret); err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.setup_failed"), nil)
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_setup_started")
	setup := map[string]interface{}{"secret": secret, "qr_code": qr, "manual_url": util.GenerateOTPAuthURL(admin.Username, secret, "Weather Admin")}
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		h.renderSecurity(w, r, admin, true, setup, nil, "")
		return
	}
	totpJSON(w, r, http.StatusOK, true, "", setup)
}

// VerifyTOTP verifies the staged code and returns recovery keys once while the
// TOTP credential remains pending acknowledgement.
func (h *AdminTOTPHandler) VerifyTOTP(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	var req struct {
		Code string `json:"code"`
	}
	if !decodeAdminTOTPRequest(w, r, &req) {
		return
	}
	keys, acknowledgementID, err := model.VerifyPendingAdminTOTP(h.DB, admin.ID, req.Code)
	if err != nil {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.code_invalid"), nil)
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_verified_pending_ack")
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		h.renderSecurity(w, r, admin, false, nil, keys, "", acknowledgementID)
		return
	}
	totpJSON(w, r, http.StatusOK, true, "", map[string]interface{}{"recovery_keys": keys, "acknowledgement_id": acknowledgementID})
}

// AcknowledgeRecoveryKeys activates pending TOTP after recovery-key storage is
// acknowledged with its one-time ID.
func (h *AdminTOTPHandler) AcknowledgeRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	var req struct {
		AcknowledgementID string `json:"acknowledgement_id"`
		Acknowledged      bool   `json:"acknowledged"`
	}
	if !decodeAdminTOTPRequest(w, r, &req) {
		return
	}
	if !req.Acknowledged {
		totpJSON(w, r, http.StatusBadRequest, false, Translate(r, "errors.admin.totp.recovery_ack_required"), nil)
		return
	}
	if err := model.AcknowledgeAdminTOTP(h.DB, admin.ID, req.AcknowledgementID); err != nil {
		totpJSON(w, r, http.StatusConflict, false, Translate(r, "errors.admin.totp.setup_missing"), nil)
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_enabled")
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		http.Redirect(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), http.StatusSeeOther)
		return
	}
	totpJSON(w, r, http.StatusOK, true, "", map[string]interface{}{"enabled": true})
}

// RegenerateRecoveryKeys replaces all codes after current-password and
// second-factor verification.
func (h *AdminTOTPHandler) RegenerateRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	var req struct {
		CurrentPassword string          `json:"current_password"`
		TOTPCode        string          `json:"totp_code"`
		ChallengeID     string          `json:"challenge_id"`
		Credential      json.RawMessage `json:"credential"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			totpJSON(w, r, http.StatusBadRequest, false, Translate(r, "errors.admin.totp.invalid_request"), nil)
			return
		}
	} else {
		if err := r.ParseForm(); err != nil {
			totpJSON(w, r, http.StatusBadRequest, false, Translate(r, "errors.admin.totp.invalid_request"), nil)
			return
		}
		req.CurrentPassword = r.PostForm.Get("current_password")
		req.TOTPCode = r.PostForm.Get("totp_code")
		req.ChallengeID = r.PostForm.Get("challenge_id")
		req.Credential = json.RawMessage(r.PostForm.Get("credential"))
	}
	if err := VerifyAdminCredentialProof(r, h.DB, admin, req.CurrentPassword, req.TOTPCode, req.ChallengeID, req.Credential); err != nil {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.server.reauthentication_required"), nil)
		return
	}
	keys, err := model.RegenerateAdminRecoveryKeys(h.DB, admin.ID)
	if err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.recovery_failed"), nil)
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_recovery_regenerated")
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		h.renderSecurity(w, r, admin, false, nil, keys, Translate(r, "success.admin.totp.recovery_regenerated"))
		return
	}
	totpJSON(w, r, http.StatusOK, true, "", map[string]interface{}{"recovery_keys": keys})
}

// DisableTOTP requires a valid TOTP code or an unused recovery key.
func (h *AdminTOTPHandler) DisableTOTP(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.currentAdmin(r)
	if !ok {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.passkey.not_authenticated"), nil)
		return
	}
	var req serverroute.AdminTOTPDisableRequest
	if !decodeAdminTOTPRequest(w, r, &req) {
		return
	}
	if (req.TOTPCode == "") == (req.RecoveryKey == "") {
		totpJSON(w, r, http.StatusUnprocessableEntity, false, Translate(r, "errors.admin.totp.invalid_request"), nil)
		return
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.password_invalid"), nil)
		return
	}
	if valid, _ := model.VerifyPassword(req.CurrentPassword, admin.PasswordHash); !valid {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.password_invalid"), nil)
		return
	}
	proof, useRecoveryKey := req.TOTPCode, false
	if req.RecoveryKey != "" {
		proof, useRecoveryKey = req.RecoveryKey, true
	}
	valid, err := model.VerifyAdminTOTP(h.DB, admin.ID, proof, useRecoveryKey)
	if err != nil || !valid {
		totpJSON(w, r, http.StatusUnauthorized, false, Translate(r, "errors.admin.totp.code_invalid"), nil)
		return
	}
	if err := model.DisableAdminTOTP(h.DB, admin.ID); err != nil {
		totpJSON(w, r, http.StatusInternalServerError, false, Translate(r, "errors.admin.totp.disable_failed"), nil)
		return
	}
	logAdminTOTPEvent(r, admin.ID, "admin.totp_disabled")
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		http.Redirect(w, r, strings.TrimSuffix(r.URL.Path, "/totp/disable"), http.StatusSeeOther)
		return
	}
	totpJSON(w, r, http.StatusOK, true, Translate(r, "success.admin.totp.disabled"), nil)
}

func logAdminTOTPEvent(r *http.Request, adminID int64, action string) {
	db := database.GetServerStore()
	if db == nil {
		log.Printf("audit log unavailable: action=%s admin_id=%d", action, adminID)
		return
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `INSERT INTO audit_log (ulid,timestamp,actor_type,actor_id,action,resource_type,resource_id,ip_address,user_agent,status) VALUES (?,?,'admin',?,?,'admin_totp',?,?,?,'success')`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now()), fmt.Sprintf("%d", adminID), action, fmt.Sprintf("%d", adminID), util.TrustedGetClientIP(r), r.UserAgent())
	if err != nil {
		log.Printf("audit log write failed: action=%s admin_id=%d error=%v", action, adminID, err)
	}
}

func (h *AdminTOTPHandler) renderSecurity(w http.ResponseWriter, r *http.Request, admin *model.Admin, showSetup bool, setup map[string]interface{}, keys []string, message string, acknowledgementIDs ...string) {
	status, err := model.AdminTOTPStatusFor(h.DB, admin.ID)
	if err != nil {
		http.Error(w, Translate(r, "errors.admin.totp.status_failed"), http.StatusInternalServerError)
		return
	}
	passkeys, err := ListAdminPasskeys(h.DB, admin.ID)
	if err != nil {
		http.Error(w, Translate(r, "errors.admin.totp.status_failed"), http.StatusInternalServerError)
		return
	}
	acknowledgementID := ""
	if len(acknowledgementIDs) > 0 {
		acknowledgementID = acknowledgementIDs[0]
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_totp.tmpl", AdminTemplateData(r, map[string]interface{}{"title": Translate(r, "admin.totp.title"), "page": "profile-security", "breadcrumb": Translate(r, "admin.totp.title"), "totp": status, "passkeys": passkeys, "passkeys_hostname_required": passkeyHostnameRequired(r), "show_setup": showSetup, "setup": setup, "recovery_keys": keys, "acknowledgement_id": acknowledgementID, "success": message}))
}

// VerifyAdminTOTP is the login-flow verification entry point.
func VerifyAdminTOTP(store *database.Store, adminID int64, code string, useRecoveryKey bool) (bool, error) {
	return model.VerifyAdminTOTP(store, adminID, code, useRecoveryKey)
}

func decodeAdminTOTPRequest(w http.ResponseWriter, r *http.Request, dst interface{}) bool {
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
			totpJSON(w, r, http.StatusBadRequest, false, Translate(r, "errors.admin.totp.invalid_request"), nil)
			return false
		}
		return true
	}
	if err := r.ParseForm(); err != nil {
		totpJSON(w, r, http.StatusBadRequest, false, Translate(r, "errors.admin.totp.invalid_request"), nil)
		return false
	}
	switch req := dst.(type) {
	case *serverroute.AdminTOTPSetupRequest:
		req.CurrentPassword = r.Form.Get("current_password")
	case *struct {
		Code          string `json:"code"`
		RecoverySaved bool   `json:"recovery_saved"`
	}:
		req.Code = r.Form.Get("code")
		req.RecoverySaved = r.Form.Get("recovery_saved") == "true" || r.Form.Get("recovery_saved") == "on"
	case *struct {
		Code string `json:"code"`
	}:
		req.Code = r.Form.Get("code")
	case *struct {
		AcknowledgementID string `json:"acknowledgement_id"`
		Acknowledged      bool   `json:"acknowledged"`
	}:
		req.AcknowledgementID = r.Form.Get("acknowledgement_id")
		req.Acknowledged = r.Form.Get("acknowledged") == "true" || r.Form.Get("acknowledged") == "on"
	case *serverroute.AdminTOTPDisableRequest:
		req.CurrentPassword = r.Form.Get("current_password")
		req.TOTPCode = r.Form.Get("totp_code")
		req.RecoveryKey = r.Form.Get("recovery_key")
	}
	return true
}

func totpJSON(w http.ResponseWriter, r *http.Request, status int, ok bool, message string, data interface{}) {
	payload := map[string]interface{}{}
	if message != "" {
		payload["message"] = message
	}
	if data != nil {
		for k, v := range data.(map[string]interface{}) {
			payload[k] = v
		}
	}
	if ok {
		writeJSON(w, status, APIResponse{OK: true, Data: payload}, Lang(r))
		return
	}
	RespondError(w, r, status, totpErrorCode(status), message)
}

func totpErrorCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return ErrBadRequest
	case http.StatusUnauthorized:
		return ErrUnauthorized
	case http.StatusForbidden:
		return ErrForbidden
	case http.StatusNotFound:
		return ErrNotFound
	case http.StatusConflict:
		return ErrConflict
	case http.StatusUnprocessableEntity:
		return ErrValidationFailed
	case http.StatusTooManyRequests:
		return ErrRateLimited
	case http.StatusServiceUnavailable:
		return ErrServiceUnavail
	default:
		return ErrInternal
	}
}
