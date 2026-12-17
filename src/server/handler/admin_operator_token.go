package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// operatorTokenRegeneratedEvent is the audit event of AI.md requirements "Operator Token".
const operatorTokenRegeneratedEvent = "security.operator_token_regenerated"

// AdminOperatorTokenHandler manages the operator token on the admin security page.
type AdminOperatorTokenHandler struct{}

// NewAdminOperatorTokenHandler creates the handler.
func NewAdminOperatorTokenHandler() *AdminOperatorTokenHandler {
	return &AdminOperatorTokenHandler{}
}

// securityPageData is the data of the admin security page; extra carries the one-time
// new token after a regeneration.
func securityPageData(r *http.Request, extra map[string]interface{}) map[string]interface{} {
	token := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		token = cfg.Server.Token
	}
	data := map[string]interface{}{
		"title":               Translate(r, "admin.security.title"),
		"page":                "security",
		"breadcrumb":          Translate(r, "admin.security.title"),
		"OperatorTokenMasked": middleware.MaskOperatorToken(token),
		"AdminAuthMethod":     reqctx.GetString(r.Context(), "admin_auth_method"),
	}
	if rawID, ok := reqctx.GetValue(r.Context(), "admin_id"); ok {
		if id, valid := rawID.(int); valid && id > 0 {
			if status, err := model.AdminTOTPStatusFor(database.GetUsersStore(), int64(id)); err == nil {
				data["AdminTOTPEnabled"] = status.Enabled
			}
			if hasPasskeys, err := (&model.AdminPasskeyModel{Store: database.GetUsersStore()}).HasPasskeys(int64(id)); err == nil {
				data["has_admin_passkeys"] = hasPasskeys
			}
		}
	}
	for key, value := range extra {
		data[key] = value
	}
	return data
}

// ShowSecurityPage renders the admin security page with the masked operator token.
// GET /server/{admin_path}/security
func (h *AdminOperatorTokenHandler) ShowSecurityPage(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_security.tmpl", AdminTemplateData(r, securityPageData(r, map[string]interface{}{
		"flash": TakeFlash(w, r),
	})))
}

// confirmAdminPassword re-prompts the current admin's password, the sensitive-operation
// flow of AI.md requirements. It writes the failure response itself and returns false.
func confirmAdminPassword(w http.ResponseWriter, r *http.Request, password string) (adminID int64, ok bool) {
	if password == "" || passwordHasSurroundingWhitespace(password) {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return 0, false
	}
	rawID, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return 0, false
	}
	idValue, isInt := rawID.(int)
	if !isInt {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return 0, false
	}
	adminID = int64(idValue)

	var hash string
	err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect,
		"SELECT password_hash FROM admins WHERE id = ?", adminID).Scan(&hash)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.admins.failed_to_verify_password"))
		return 0, false
	}
	if valid, _ := model.VerifyPassword(password, hash); !valid {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return 0, false
	}
	return adminID, true
}

func verifyOperatorTokenRotationProof(r *http.Request, adminID int64, code, challengeID string, credential []byte) error {
	if !middleware.IsOperatorToken(strings.TrimSpace(r.PostForm.Get("server_token"))) {
		return errAdminReauthenticationPassword
	}
	store := database.GetUsersStore()
	status, err := model.AdminTOTPStatusFor(store, adminID)
	if err != nil {
		return err
	}
	hasPasskeys, err := (&model.AdminPasskeyModel{Store: store}).HasPasskeys(adminID)
	if err != nil {
		return err
	}
	if status.Enabled {
		if strings.TrimSpace(challengeID) != "" || len(credential) != 0 || strings.TrimSpace(code) == "" {
			return errAdminReauthenticationRequired
		}
		valid, err := model.VerifyAdminTOTP(store, adminID, strings.TrimSpace(code), false)
		if err != nil || !valid {
			return errAdminReauthenticationTOTP
		}
		return nil
	}
	if hasPasskeys {
		if strings.TrimSpace(code) != "" {
			return errAdminReauthenticationRequired
		}
		admin, err := (&model.AdminModel{Store: store}).GetByID(adminID)
		if err != nil || admin == nil {
			return errAdminReauthenticationRequired
		}
		return VerifyAdminReauthenticationAssertion(r, store, admin, challengeID, credential)
	}
	if strings.TrimSpace(code) != "" || strings.TrimSpace(challengeID) != "" || len(credential) != 0 {
		return errAdminReauthenticationRequired
	}
	return nil
}

// regenerateOperatorToken replaces server.token: it saves the new secret with mode 0600,
// makes it the only value the gate accepts and writes the audit event.
func regenerateOperatorToken(r *http.Request, adminID int64) (string, error) {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return "", http.ErrNotSupported
	}
	token, err := middleware.NewOperatorToken()
	if err != nil {
		return "", err
	}

	previous := cfg.Server.Token
	cfg.Server.Token = token
	if err := config.SaveConfig(cfg); err != nil {
		cfg.Server.Token = previous
		return "", err
	}
	middleware.SetOperatorToken(token)
	if err := (&model.AdminSessionModel{Store: database.GetServerStore()}).DeleteSessionsByAuthMethod("server_token"); err != nil {
		cfg.Server.Token = previous
		_ = config.SaveConfig(cfg)
		middleware.SetOperatorToken(previous)
		return "", err
	}

	if auditLogger, exists := reqctx.GetValue(r.Context(), "auditLogger"); exists {
		if logger, isLogger := auditLogger.(*service.AuditLogger); isLogger {
			_ = logger.LogSuccess(operatorTokenRegeneratedEvent, "security", "admin", strconv.FormatInt(adminID, 10),
				util.TrustedGetClientIP(r), map[string]interface{}{"endpoint": r.URL.Path})
		}
	}
	return token, nil
}

// RegenerateOperatorToken replaces the operator token after session-specific reauthentication.
// The new value is shown exactly once in the no-store HTML response.
// POST /server/{admin_path}/security/token/regenerate
func (h *AdminOperatorTokenHandler) RegenerateOperatorToken(w http.ResponseWriter, r *http.Request) {
	if !wantsFormSubmission(r) {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request"))
		return
	}
	adminIDRaw, exists := reqctx.GetValue(r.Context(), "admin_id")
	adminIDValue, validID := adminIDRaw.(int)
	method := reqctx.GetString(r.Context(), "admin_auth_method")
	if !exists || !validID || adminIDValue < 1 {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	adminID := int64(adminIDValue)
	var proofErr error
	switch method {
	case "local", "password":
		admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(adminID)
		if err != nil || admin == nil {
			Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
			return
		}
		proofErr = VerifyAdminCredentialProof(r, database.GetUsersStore(), admin, r.PostForm.Get("current_password"), r.PostForm.Get("totp_code"), r.PostForm.Get("challenge_id"), []byte(r.PostForm.Get("credential")))
	case "server_token":
		proofErr = verifyOperatorTokenRotationProof(r, adminID, r.PostForm.Get("totp_code"), r.PostForm.Get("challenge_id"), []byte(r.PostForm.Get("credential")))
	default:
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}
	if proofErr != nil {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}
	token, err := regenerateOperatorToken(r, adminID)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.security.operator_token_failed"))
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_security.tmpl", AdminTemplateData(r, securityPageData(r, map[string]interface{}{
		"NewOperatorToken": token,
		"AdminAuthMethod":  method,
	})))
}
