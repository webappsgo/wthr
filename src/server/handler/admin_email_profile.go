package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

// AdminEmailProfileHandler implements the signed-in administrator's email settings.
type AdminEmailProfileHandler struct{ DB *database.Store }

type adminEmailProfileRequest struct {
	Username          *string `json:"username"`
	Email             *string `json:"email"`
	NotificationEmail *string `json:"notification_email"`
	CurrentPassword   string  `json:"current_password"`
	TOTPCode          string  `json:"totp_code"`
}

func (h *AdminEmailProfileHandler) update(r *http.Request, req adminEmailProfileRequest) (*model.Admin, bool, string) {
	id := AdminID(r)
	adminModel := &model.AdminModel{Store: h.DB}
	admin, err := adminModel.GetByID(id)
	if err != nil || admin == nil {
		return nil, false, "not_authenticated"
	}
	username := admin.Username
	if req.Username != nil {
		username = util.NormalizeUsername(*req.Username)
		if util.ValidateAdminUsername(username) != nil {
			return nil, false, "invalid_username"
		}
	}
	if req.Email == nil && req.NotificationEmail == nil {
		if req.Username == nil {
			return nil, false, "no_profile_fields"
		}
		if err := adminModel.UpdateAdminAccount(id, username, admin.Email); err != nil {
			return nil, false, "update_failed"
		}
		updated, err := adminModel.GetByID(id)
		if err != nil {
			return nil, false, "update_failed"
		}
		return updated, true, "updated"
	}
	if passwordHasSurroundingWhitespace(req.CurrentPassword) {
		return nil, false, "invalid_password"
	}
	valid, err := model.VerifyPassword(req.CurrentPassword, admin.PasswordHash)
	if err != nil || !valid {
		return nil, false, "invalid_password"
	}
	type emailChange struct {
		purpose string
		address string
	}
	changes := make([]emailChange, 0, 2)
	if req.Email != nil {
		changes = append(changes, emailChange{purpose: "account", address: util.NormalizeEmail(*req.Email)})
	}
	if req.NotificationEmail != nil {
		changes = append(changes, emailChange{purpose: "notification", address: util.NormalizeEmail(*req.NotificationEmail)})
	}
	for _, change := range changes {
		if change.purpose == "account" && change.address == "" || change.address != "" && (util.ValidateEmail(change.address) != nil || util.ValidateEmailWithBlocklist(change.address) != nil) {
			return nil, false, "invalid_email"
		}
	}
	accountChangeRequested := req.Email != nil
	if accountChangeRequested {
		status, err := model.AdminTOTPStatusFor(h.DB, id)
		if err != nil {
			return nil, false, "update_failed"
		}
		if status.Enabled {
			valid, err := VerifyAdminTOTP(h.DB, id, req.TOTPCode, false)
			if err != nil || !valid {
				return nil, false, "invalid_totp"
			}
		}
	}
	for _, change := range changes {
		if change.address == "" {
			continue
		}
		column := "email"
		if change.purpose == "notification" {
			column = "notification_email"
		}
		var existing int64
		err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
			"SELECT id FROM admins WHERE "+column+" = ? AND id <> ?", change.address, id).Scan(&existing)
		if err == nil || err != sql.ErrNoRows {
			return nil, false, "email_unavailable"
		}
	}
	if req.Username != nil {
		if err := adminModel.UpdateAdminAccount(id, username, admin.Email); err != nil {
			return nil, false, "update_failed"
		}
	}
	verificationRequired := requiresEmailVerification()
	pending := make([]emailChange, 0, len(changes))
	for _, change := range changes {
		if change.address != "" && verificationRequired {
			verification, err := (&model.UserEmailVerificationModel{Store: h.DB}).CreateVerificationForOwner("admin", id, change.address, change.purpose)
			if err != nil || sendUserEmailVerification(r, change.address, verification) != nil {
				return nil, false, "email_delivery_failed"
			}
			pending = append(pending, change)
			continue
		}
		column := "email"
		verifiedColumn := "email_verified"
		if change.purpose == "notification" {
			column = "notification_email"
			verifiedColumn = "notification_email_verified"
		}
		value := any(change.address)
		verified := 1
		if change.purpose == "notification" && change.address == "" {
			value = nil
			verified = 0
		}
		if _, err := database.ExecContext(r.Context(), h.DB, database.TimeoutWrite,
			"UPDATE admins SET "+column+" = ?, "+verifiedColumn+" = ?, updated_at = ? WHERE id = ?",
			value, verified, dbtime.FormatSQLTimestamp(time.Now().UTC()), id); err != nil {
			return nil, false, "update_failed"
		}
	}
	updated, err := adminModel.GetByID(id)
	if err == nil && len(pending) > 0 {
		return updated, true, "verification_pending"
	}
	return updated, err == nil, "updated"
}

// UpdateAPI accepts profile fields and either or both email address changes.
func (h *AdminEmailProfileHandler) UpdateAPI(w http.ResponseWriter, r *http.Request) {
	var req adminEmailProfileRequest
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		RespondError(w, r, http.StatusBadRequest, "BAD_REQUEST", Translate(r, "errors.admin.admins.invalid_request_body"))
		return
	}
	admin, ok, state := h.update(r, req)
	if !ok {
		status := http.StatusBadRequest
		if state == "not_authenticated" {
			status = http.StatusUnauthorized
		}
		RespondError(w, r, status, "PROFILE_UPDATE_FAILED", Translate(r, "errors.admin.admins.failed_to_update_profile"))
		return
	}
	admin.PasswordHash = ""
	admin.APITokenPrefix = ""
	response := map[string]interface{}{"ok": true, "status": state, "profile": admin}
	if state == "verification_pending" {
		pending := map[string]string{}
		if req.Email != nil {
			pending["account"] = util.NormalizeEmail(*req.Email)
		}
		if req.NotificationEmail != nil {
			pending["notification"] = util.NormalizeEmail(*req.NotificationEmail)
		}
		response["pending_emails"] = pending
	}
	writeJSON(w, http.StatusOK, response)
}

// UpdateForm is the CSRF-protected browser form endpoint.
func (h *AdminEmailProfileHandler) UpdateForm(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		http.Redirect(w, r, "profile", http.StatusSeeOther)
		return
	}
	req := adminEmailProfileRequest{CurrentPassword: r.PostFormValue("current_password"), TOTPCode: r.PostFormValue("totp_code")}
	if value, ok := r.Form["username"]; ok {
		req.Username = &value[0]
	}
	if value, ok := r.Form["email"]; ok {
		req.Email = &value[0]
	}
	if value, ok := r.Form["notification_email"]; ok {
		req.NotificationEmail = &value[0]
	}
	_, ok, state := h.update(r, req)
	level := "success"
	if !ok {
		level = "error"
	}
	message := "flash.settings_saved"
	if !ok {
		message = "flash.settings_save_failed"
	}
	if state == "verification_pending" {
		message = "user.email.pending"
	}
	SetFlash(w, r, level, message)
	adminPath := config.DefaultAdminPath
	if cfg := config.GetGlobalConfig(); cfg != nil {
		adminPath = cfg.GetAdminPath()
	}
	http.Redirect(w, r, "/server/"+adminPath+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
}
