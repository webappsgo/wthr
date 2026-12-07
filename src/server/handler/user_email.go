package handler

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

func (h *UserPublicHandler) redirectEmailSettings(w http.ResponseWriter, r *http.Request, level, message string) {
	SetFlash(w, r, level, message)
	http.Redirect(w, r, "/users/settings/email", http.StatusSeeOther)
}

func (h *UserPublicHandler) ChangeNotificationEmail(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if r.ParseForm() != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	email := util.NormalizeEmail(r.PostFormValue("email"))
	if util.ValidateEmail(email) != nil || util.ValidateEmailWithBlocklist(email) != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	var passwordHash string
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT password_hash FROM users WHERE id = ?`, user.ID).Scan(&passwordHash); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	password := r.PostFormValue("current_password")
	if passwordHasSurroundingWhitespace(password) {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	valid, err := util.VerifyPassword(password, passwordHash)
	if err != nil || !valid {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	var existing int64
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT id FROM users WHERE notification_email = ? AND id != ?`, email, user.ID).Scan(&existing)
	if err == nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if err != sql.ErrNoRows {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if requiresEmailVerification() {
		verification, err := (&models.UserEmailVerificationModel{Store: h.DB}).CreateVerificationForPurpose(user.ID, email, "notification")
		if err != nil {
			h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
			return
		}
		if err := sendUserEmailVerification(r, email, verification); err != nil {
			h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
			return
		}
		h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
		return
	}
	if _, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		`UPDATE users SET notification_email = ?, notification_email_verified = 1, updated_at = ? WHERE id = ?`,
		email, dbtime.FormatSQLTimestamp(time.Now()), user.ID); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
}

func (h *UserSettingsHandler) ShowEmailSettings(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	var accountEmail string
	var accountVerified, notificationVerified bool
	var notificationEmail sql.NullString
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT email, email_verified, notification_email, notification_email_verified FROM users WHERE id = ?`, user.ID).
		Scan(&accountEmail, &accountVerified, &notificationEmail, &notificationVerified); err != nil {
		InternalError(w, r, Translate(r, "errors.user.public.failed_to_load_profile"))
		return
	}
	var pendingAccount, pendingNotification string
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT email, purpose FROM email_verifications WHERE user_type = 'user' AND user_id = ? AND verified_at IS NULL AND used_at IS NULL AND expires_at > ? ORDER BY created_at DESC`,
		user.ID, dbtime.FormatSQLTimestamp(time.Now()))
	if err == nil {
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var email, purpose string
			if rows.Scan(&email, &purpose) != nil {
				continue
			}
			if purpose == "account" && pendingAccount == "" {
				pendingAccount = email
			}
			if purpose == "notification" && pendingNotification == "" {
				pendingNotification = email
			}
		}
	}
	NegotiateResponse(w, r, "page/user/settings_email.tmpl", map[string]interface{}{
		"title":       Translate(r, "user.email.settings_title"),
		"page":        "settings",
		"settingsTab": "email",
		"user":        user,
		"account": map[string]interface{}{
			"Email": accountEmail, "Verified": accountVerified, "Pending": pendingAccount,
		},
		"notification": map[string]interface{}{
			"Email": notificationEmail.String, "HasEmail": notificationEmail.Valid,
			"Verified": notificationVerified, "Pending": pendingNotification,
		},
		"flash": TakeFlash(w, r),
	})
}

func (h *UserPublicHandler) ChangeAccountEmailForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok || r.ParseForm() != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	email := util.NormalizeEmail(r.PostFormValue("email"))
	if util.ValidateEmail(email) != nil || util.ValidateEmailWithBlocklist(email) != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	var current struct {
		PasswordHash string
		TwoFactor    bool
		Secret       sql.NullString
	}
	if err := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT password_hash,
			CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active') THEN 1 ELSE 0 END,
			(SELECT secret FROM totp_secrets WHERE user_type = 'user' AND user_id = users.id AND state = 'active')
		 FROM users WHERE id = ?`, user.ID).Scan(&current.PasswordHash, &current.TwoFactor, &current.Secret); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	password := r.PostFormValue("current_password")
	valid, err := util.VerifyPassword(password, current.PasswordHash)
	if err != nil || !valid || passwordHasSurroundingWhitespace(password) {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if current.TwoFactor {
		secret, err := models.DecryptTwoFactorSecret(current.Secret.String)
		if err != nil {
			h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
			return
		}
		valid, err := util.VerifyTOTP(secret, r.PostFormValue("totp_code"))
		if err != nil || !valid {
			h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
			return
		}
	}
	var existing int64
	err = database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect,
		`SELECT id FROM users WHERE email = ? AND id != ?`, email, user.ID).Scan(&existing)
	if err == nil || err != sql.ErrNoRows {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if requiresEmailVerification() {
		verification, err := (&models.UserEmailVerificationModel{Store: h.DB}).CreateVerificationForPurpose(user.ID, email, "account")
		if err == nil {
			err = sendUserEmailVerification(r, email, verification)
		}
		if err != nil {
			h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
			return
		}
		h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
		return
	}
	if _, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		`UPDATE users SET email = ?, email_verified = 1, updated_at = ? WHERE id = ?`,
		email, dbtime.FormatSQLTimestamp(time.Now()), user.ID); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
}

func (h *UserPublicHandler) RemoveNotificationEmail(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if _, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		`UPDATE users SET notification_email = NULL, notification_email_verified = 0, updated_at = ? WHERE id = ?`,
		dbtime.FormatSQLTimestamp(time.Now()), user.ID); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
}

func (h *UserPublicHandler) UseAccountEmailForNotifications(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	if _, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite,
		`UPDATE users SET notification_email = NULL, notification_email_verified = 0, updated_at = ? WHERE id = ?`,
		dbtime.FormatSQLTimestamp(time.Now()), user.ID); err != nil {
		h.redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
		return
	}
	h.redirectEmailSettings(w, r, "success", "flash.settings_saved")
}
