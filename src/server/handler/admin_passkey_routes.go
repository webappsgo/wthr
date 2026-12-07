package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

func (h *AdminPasskeyHandler) ShowSetupPage(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	passkeys, err := ListAdminPasskeys(h.DB, admin.ID)
	if err != nil {
		http.Error(w, "Unable to load passkeys", http.StatusInternalServerError)
		return
	}
	data := AdminTemplateData(r, map[string]interface{}{
		"title": "Passkey Setup", "page": "profile-security", "passkeys": passkeys,
	})
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_passkey_setup.tmpl", data)
}

func (h *AdminPasskeyHandler) SecurityStatus(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false})
		return
	}
	passkeys, err := ListAdminPasskeys(h.DB, admin.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false})
		return
	}
	totp, err := model.AdminTOTPStatusFor(h.DB, admin.ID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "totp_enabled": totp.Enabled, "recovery_keys_remaining": totp.RecoveryKeysCount, "passkeys": passkeys})
}

func (h *AdminPasskeyHandler) SetupPasskey(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false})
		return
	}
	var req struct {
		CurrentPassword string `json:"current_password"`
		Name            string `json:"name"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false})
			return
		}
	} else if r.ParseForm() != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	} else {
		req.CurrentPassword = r.Form.Get("current_password")
		req.Name = r.Form.Get("name")
	}
	if req.Name == "" {
		req.Name = "Passkey"
	}
	result, err := BeginAdminPasskeyRegistrationToken(h.DB, admin, adminPasskeyEnvelope(r), req.Name, req.CurrentPassword)
	if err != nil {
		writePasskeyError(w, r, http.StatusUnauthorized, err)
		return
	}
	if err := model.ClearPendingAdminPasskey(h.DB, admin.ID); err != nil {
		passkeyCeremonyCache.Delete(result.CeremonyToken)
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false})
		return
	}
	if ceremony, err := loadPasskeyCeremonyByToken(result.CeremonyToken); err == nil {
		passkeyCeremonyCache.Set(result.CeremonyToken, ceremony, 5*time.Minute)
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "challenge_id": result.CeremonyToken, "options": result.Options})
}

func (h *AdminPasskeyHandler) RegisterPasskeyWeb(w http.ResponseWriter, r *http.Request) {
	h.RegisterPasskey(w, r)
}

func (h *AdminPasskeyHandler) RenamePasskey(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false})
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false})
		return
	}
	modelRef := &model.AdminPasskeyModel{Store: h.DB}
	old, lookupErr := modelRef.FindByPublicID(admin.ID, chi.URLParam(r, "id"))
	if lookupErr != nil {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false})
		return
	}
	passkey, err := modelRef.RenameByPublicID(admin.ID, chi.URLParam(r, "id"), req.Name)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusNotFound, map[string]interface{}{"ok": false})
		return
	}
	if errors.Is(err, model.ErrInvalidAdminPasskeyName) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]interface{}{"ok": false, "error": "Invalid passkey name"})
		return
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]interface{}{"ok": false})
		return
	}
	logAdminPasskeyAudit(h.auditDB(), "admin.passkey_renamed", admin.ID, old.ID, old.Name+" -> "+passkey.Name, "", r.UserAgent())
	writeJSON(w, http.StatusOK, map[string]interface{}{"id": passkey.ID, "name": passkey.Name, "created_at": passkey.CreatedAt, "last_used_at": passkey.LastUsedAt})
}

func (h *AdminPasskeyHandler) RenamePasskeyWeb(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if r.ParseForm() != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	modelRef := &model.AdminPasskeyModel{Store: h.DB}
	old, err := modelRef.FindByPublicID(admin.ID, chi.URLParam(r, "id"))
	if err == nil {
		_, err = modelRef.RenameByPublicID(admin.ID, chi.URLParam(r, "id"), r.Form.Get("name"))
	}
	if err == nil {
		logAdminPasskeyAudit(h.auditDB(), "admin.passkey_renamed", admin.ID, old.ID, old.Name+" -> "+strings.TrimSpace(r.Form.Get("name")), util.TrustedGetClientIP(r), r.UserAgent())
	}
	redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "success.admin.passkey.renamed", "errors.admin.passkey.rename_failed", err)
}

func (h *AdminPasskeyHandler) DeletePasskeyWeb(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if r.ParseForm() != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	passkey, err := (&model.AdminPasskeyModel{Store: h.DB}).FindByPublicID(admin.ID, chi.URLParam(r, "id"))
	if err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "", "errors.admin.passkey.delete_failed", err)
		return
	}
	if valid, _ := model.VerifyPassword(r.Form.Get("current_password"), admin.PasswordHash); !valid {
		redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "", "errors.admin.passkey.password_invalid", errors.New("invalid current password"))
		return
	}
	if err := DeleteAdminPasskey(h.DB, admin.ID, passkey.ID); err != nil {
		redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "", "errors.admin.passkey.delete_failed", err)
		return
	}
	logAdminPasskeyAudit(h.auditDB(), "admin.passkey_removed", admin.ID, passkey.ID, passkey.Name, util.TrustedGetClientIP(r), r.UserAgent())
	http.Redirect(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), http.StatusSeeOther)
}

func (h *AdminPasskeyHandler) AcknowledgeRecoveryKeys(w http.ResponseWriter, r *http.Request) {
	admin, ok := h.loadAdminFromContext(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]interface{}{"ok": false})
		return
	}
	var req struct {
		AcknowledgementID string `json:"acknowledgement_id"`
		Acknowledged      bool   `json:"acknowledged"`
	}
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			writeJSON(w, http.StatusBadRequest, map[string]interface{}{"ok": false})
			return
		}
	} else {
		if r.ParseForm() != nil {
			http.Error(w, "Invalid form", http.StatusBadRequest)
			return
		}
		req.AcknowledgementID = r.Form.Get("acknowledgement_id")
		req.Acknowledged = r.Form.Get("acknowledged") == "true" || r.Form.Get("acknowledged") == "on"
	}
	if !req.Acknowledged {
		if wantsFormSubmission(r) {
			redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "", "errors.admin.passkey.ack_required", errors.New("recovery key acknowledgement is required"))
			return
		}
		writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "Recovery key acknowledgement is required"})
		return
	}
	if err := model.AcknowledgeAdminPasskey(h.DB, admin.ID, req.AcknowledgementID); err != nil {
		if totpErr := model.AcknowledgeAdminTOTP(h.DB, admin.ID, req.AcknowledgementID); totpErr != nil {
			if wantsFormSubmission(r) {
				redirectAdminForm(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), "", "errors.admin.passkey.ack_failed", totpErr)
				return
			}
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "Invalid or expired acknowledgement"})
			return
		}
	}
	if !strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		http.Redirect(w, r, adminPagePath(r, "/"+admin.Username+"/profile/security"), http.StatusSeeOther)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}
