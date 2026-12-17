package handler

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

// AdminEmailProfileHandler implements the signed-in administrator's email settings.
type AdminEmailProfileHandler struct{ DB *database.Store }

type adminEmailProfileRequest = route.AdminEmailProfileUpdateRequest

func (h *AdminEmailProfileHandler) ShowPage(w http.ResponseWriter, r *http.Request) {
	h.renderPage(w, r, http.StatusOK, "", nil)
}

func (h *AdminEmailProfileHandler) renderPage(w http.ResponseWriter, r *http.Request, status int, errorKey string, values map[string]string) {
	admin, err := (&model.AdminModel{Store: h.DB}).GetByID(AdminID(r))
	if err != nil || admin == nil {
		http.Error(w, Translate(r, "errors.admin.admins.failed_to_load_profile"), http.StatusInternalServerError)
		return
	}
	var pendingAccount, pendingNotification string
	pendingRows, pendingErr := database.QueryContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		`SELECT email, purpose FROM email_verifications WHERE user_type = 'admin' AND user_id = ? AND verified_at IS NULL AND used_at IS NULL AND expires_at > ? ORDER BY created_at DESC`,
		admin.ID, dbtime.FormatSQLTimestamp(time.Now().UTC()))
	if pendingErr == nil {
		for pendingRows.Next() {
			var email, purpose string
			if pendingRows.Scan(&email, &purpose) == nil {
				if purpose == "account" && pendingAccount == "" {
					pendingAccount = email
				}
				if purpose == "notification" && pendingNotification == "" {
					pendingNotification = email
				}
			}
		}
		_ = pendingRows.Close()
	}
	var registered bool
	var publicKey sql.NullString
	if err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		"SELECT personal_pgp_public_key FROM admins WHERE id = ?", AdminID(r)).Scan(&publicKey); err == nil {
		registered = publicKey.Valid && strings.TrimSpace(publicKey.String) != ""
	}
	var tokenPrefix, tokenScope sql.NullString
	if err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect,
		"SELECT token_prefix, scope FROM tokens WHERE owner_type = 'admin' AND owner_id = ? AND name = 'profile'", AdminID(r)).Scan(&tokenPrefix, &tokenScope); err != nil {
		tokenPrefix = sql.NullString{}
		tokenScope = sql.NullString{}
	}
	var tokenMetadata map[string]interface{}
	if tokenPrefix.Valid {
		tokenMetadata = map[string]interface{}{"prefix": tokenPrefix.String, "scope": tokenScope.String}
	}
	hasAdminPasskeys, passkeyErr := (&model.AdminPasskeyModel{Store: h.DB}).HasPasskeys(admin.ID)
	formActive := values != nil
	if values == nil {
		values = map[string]string{}
	}
	middleware.RenderHTML(w, r, status, "admin/admin_profile.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": "Admin Profile", "page": "profile", "admin": admin,
		"pending_account_email": pendingAccount, "pending_notification_email": pendingNotification,
		"pgp_registered": registered, "profile_token_metadata": tokenMetadata,
		"has_admin_passkeys": passkeyErr == nil && hasAdminPasskeys,
		"profile_form_error": errorKey, "profile_form_active": formActive,
		"profile_form_username": values["username"], "profile_form_email": values["email"],
		"profile_form_notification_email": values["notification_email"],
		"flash":                           TakeFlash(w, r),
	}))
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
	profile := route.AdminEmailProfile{
		Username:                  admin.Username,
		Email:                     admin.Email,
		EmailVerified:             admin.EmailVerified,
		NotificationEmail:         admin.NotificationEmail,
		NotificationEmailVerified: admin.NotificationEmailVerified,
	}
	response := route.AdminEmailProfileUpdateResponse{OK: true, Status: state, Profile: profile}
	if state == "verification_pending" {
		pending := &route.AdminEmailPendingAddresses{}
		if req.Email != nil {
			pending.Account = util.NormalizeEmail(*req.Email)
		}
		if req.NotificationEmail != nil {
			pending.Notification = util.NormalizeEmail(*req.NotificationEmail)
		}
		response.PendingEmails = pending
	}
	RespondData(w, r, response)
}

// UpdateForm is the CSRF-protected browser form endpoint.
func (h *AdminEmailProfileHandler) UpdateForm(w http.ResponseWriter, r *http.Request) {
	if r.ParseForm() != nil {
		h.renderPage(w, r, http.StatusBadRequest, "errors.admin.admins.invalid_request_body", nil)
		return
	}
	for field := range r.PostForm {
		if field != "csrf_token" && field != "username" && field != "email" && field != "notification_email" && field != "current_password" && field != "totp_code" {
			h.renderPage(w, r, http.StatusUnprocessableEntity, "errors.admin.admins.invalid_request_body", profileFormValues(r))
			return
		}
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
	if !ok {
		status := http.StatusBadRequest
		if state == "not_authenticated" {
			status = http.StatusUnauthorized
		}
		h.renderPage(w, r, status, profileFormErrorKey(state), profileFormValues(r))
		return
	}
	if state == "verification_pending" {
		SetFlash(w, r, "success", "user.email.pending")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	adminPath := config.DefaultAdminPath
	if cfg := config.GetGlobalConfig(); cfg != nil {
		adminPath = cfg.GetAdminPath()
	}
	http.Redirect(w, r, "/server/"+adminPath+"/"+chi.URLParam(r, "admin_username")+"/profile", http.StatusSeeOther)
}

func profileFormValues(r *http.Request) map[string]string {
	return map[string]string{
		"username": r.PostFormValue("username"), "email": r.PostFormValue("email"),
		"notification_email": r.PostFormValue("notification_email"),
	}
}

func profileFormErrorKey(state string) string {
	switch state {
	case "not_authenticated":
		return "errors.admin.admins.not_authenticated"
	case "invalid_username":
		return "errors.admin.admins.invalid_username"
	case "invalid_password":
		return "errors.admin.admins.failed_to_verify_password"
	case "invalid_email":
		return "errors.admin.admins.invalid_email"
	case "invalid_totp":
		return "errors.admin.totp.code_invalid"
	case "email_unavailable":
		return "errors.admin.admins.email_in_use"
	case "email_delivery_failed":
		return "errors.common.internal_error"
	default:
		return "errors.admin.admins.failed_to_update_profile"
	}
}
