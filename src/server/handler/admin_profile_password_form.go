package handler

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// ChangeAdminProfilePasswordForm changes the signed-in administrator's password.
func ChangeAdminProfilePasswordForm(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, "/"+chi.URLParam(r, "admin_username")+"/profile")
	err := r.ParseForm()
	current := r.PostForm.Get("current_password")
	password := r.PostForm.Get("new_password")
	confirm := r.PostForm.Get("confirm_password")
	if err != nil || current == "" || len(password) < 8 || password != confirm {
		redirectAdminForm(w, r, back, "flash.settings_saved", "errors.admin.admins.invalid_request_body", http.ErrNoCookie)
		return
	}
	db := database.GetUsersStore()
	adminID := AdminID(r)
	admin, err := (&model.AdminModel{Store: db}).GetByID(adminID)
	if err != nil || admin == nil {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", http.ErrNoCookie)
		return
	}
	valid, err := model.VerifyPassword(current, admin.PasswordHash)
	if err != nil || !valid {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", http.ErrNoCookie)
		return
	}
	if strings.TrimSpace(password) == "" || (&model.AdminModel{Store: db}).UpdatePassword(adminID, password) != nil {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", http.ErrNoCookie)
		return
	}
	if err := RevokeOtherAdminSessions(r, adminID); err != nil {
		InternalErrorCause(w, r, "revoke other administrator sessions", err)
		return
	}
	if err := RecordAdminPasswordChange(r, adminID); err != nil {
		InternalErrorCause(w, r, "record administrator password change", err)
		return
	}
	redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", nil)
}

// RevokeOtherAdminSessions retains only the authenticated browser session. A
// token-authenticated request has no session hash in context and revokes all.
func RevokeOtherAdminSessions(r *http.Request, adminID int64) error {
	return (&model.AdminSessionModel{Store: database.GetServerStore()}).DeleteOtherSessionsForAdmin(
		adminID, reqctx.GetString(r.Context(), "admin_session_hash"),
	)
}

// RecordAdminPasswordChange records the required audit event and security notice.
func RecordAdminPasswordChange(r *http.Request, adminID int64) error {
	logSecurityAudit(r, "admin.password_changed", "admin", "")
	_, err := (&model.AdminNotificationModel{Store: database.GetUsersStore()}).CreateAdminNotification(
		int(adminID), model.NotificationTypeSecurity, model.NotificationDisplayCenter,
		Translate(r, "notifications.preferences.event.password_changed"),
		Translate(r, "success.auth.password_changed"), nil,
	)
	if err == nil {
		sendAdminPasswordChangedEmail(r, adminID)
	}
	return err
}

var adminPasswordChangedEmailSend = func(smtp *service.SMTPService, to, subject, body string) error {
	return smtp.SendEmail(to, subject, body)
}

func shouldSendAdminPasswordChangedEmail(prefs *model.NotificationEventPreferences, smtpEnabled bool) bool {
	return smtpEnabled && prefs != nil && prefs.Email["password_changed"]
}

func deliverAdminPasswordChangedEmail(smtpEnabled bool, dispatch func() error) {
	if !smtpEnabled {
		return
	}
	if err := dispatch(); err != nil {
		log.Printf("WARNING: administrator password change email delivery failed")
	}
}

func sendAdminPasswordChangedEmail(r *http.Request, adminID int64) {
	usersDB := database.GetUsersStore()
	prefs, err := (&model.NotificationPreferencesModel{UserStore: usersDB}).GetAdminEventPreferences(int(adminID))
	if err != nil || prefs == nil || !prefs.Email["password_changed"] {
		return
	}

	admin, err := (&model.AdminModel{Store: usersDB}).GetByID(adminID)
	if err != nil || admin == nil {
		log.Printf("WARNING: administrator password change email recipient lookup failed")
		return
	}
	to := ""
	if admin.NotificationEmailVerified && strings.TrimSpace(admin.NotificationEmail) != "" {
		to = strings.TrimSpace(admin.NotificationEmail)
	} else if admin.EmailVerified {
		to = strings.TrimSpace(admin.Email)
	}
	if to == "" {
		return
	}

	smtp := service.SharedSMTPService(database.GetServerStore())
	if err := smtp.LoadConfig(); err != nil || !shouldSendAdminPasswordChangedEmail(prefs, smtp.IsEnabled()) {
		return
	}
	cfg := config.GetGlobalConfig()
	appName := "Weather"
	adminEmail := ""
	if cfg != nil {
		if title := strings.TrimSpace(cfg.Server.Branding.Title); title != "" {
			appName = title
		}
		adminEmail = strings.TrimSpace(cfg.Server.Contact.Admin.Email)
	}
	appURL, _ := util.BuildPublicOriginURL("")
	fqdn := ""
	if parsed, parseErr := url.Parse(appURL); parseErr == nil {
		fqdn = parsed.Hostname()
	}
	method := "web"
	if reqctx.GetString(r.Context(), "admin_session_hash") == "" {
		method = "api"
	}
	data := map[string]any{
		"recipient_email": to, "recipient_username": admin.Username,
		"app_name": appName, "fqdn": fqdn,
		"timestamp": time.Now().UTC().Format(time.RFC1123),
		"method":    method, "ip": util.TrustedGetClientIP(r),
		"app_url": appURL, "admin_email": adminEmail,
	}
	subject, body, err := service.RenderEmailTemplate("password_changed", Lang(r), data)
	if err != nil {
		log.Printf("WARNING: administrator password change email template rendering failed")
		return
	}
	deliverAdminPasswordChangedEmail(true, func() error {
		return adminPasswordChangedEmailSend(smtp, to, subject, body)
	})
}

// AdoptAdminProfileTokenForm adopts an existing token belonging to this admin.
func AdoptAdminProfileTokenForm(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, "/"+chi.URLParam(r, "admin_username")+"/profile")
	if r.ParseForm() != nil {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", sql.ErrNoRows)
		return
	}
	db := database.GetUsersStore()
	admin, err := (&model.AdminModel{Store: db}).GetByID(AdminID(r))
	if err != nil || admin == nil || VerifyAdminCredentialProof(r, db, admin, r.PostForm.Get("current_password"), r.PostForm.Get("totp_code"), r.PostForm.Get("challenge_id"), []byte(r.PostForm.Get("credential"))) != nil {
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", sql.ErrNoRows)
		return
	}
	token := strings.TrimSpace(r.PostForm.Get("existing_token"))
	if !strings.HasPrefix(token, "adm_") || len(token) != 36 {
		middleware.RecordAuthenticationFailure(r)
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", sql.ErrNoRows)
		return
	}
	adopted := false
	err = database.WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		var id int64
		var scope string
		var expiresAt interface{}
		var storedHash string
		var name string
		if err := tx.QueryRow(`SELECT id, scope, expires_at, token_hash, name FROM tokens WHERE owner_type='admin' AND owner_id=? AND token_hash=?`, admin.ID, model.HashAPIToken(token)).Scan(&id, &scope, &expiresAt, &storedHash, &name); err != nil {
			return err
		}
		if subtle.ConstantTimeCompare([]byte(storedHash), []byte(model.HashAPIToken(token))) != 1 {
			return sql.ErrNoRows
		}
		if expiry, ok := dbtime.ParseStoredTimestamp(expiresAt); ok && !time.Now().UTC().Before(expiry) {
			return sql.ErrNoRows
		}
		if scope == "agent" {
			return sql.ErrNoRows
		}
		if name == "profile" {
			return nil
		}
		if _, err := tx.Exec(`DELETE FROM tokens WHERE owner_type='admin' AND owner_id=? AND name='profile'`, admin.ID); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE tokens SET name='profile' WHERE id=? AND owner_type='admin' AND owner_id=?`, id, admin.ID)
		adopted = err == nil
		return err
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			middleware.RecordAuthenticationFailure(r)
		}
		redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", sql.ErrNoRows)
		return
	}
	if adopted {
		logSecurityAudit(r, "admin.profile_token_adopted", "admin", "")
	}
	redirectAdminForm(w, r, back, "flash.settings_saved", "flash.settings_save_failed", nil)
}
