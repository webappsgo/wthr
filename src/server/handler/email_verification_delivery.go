package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

func sendUserEmailVerification(r *http.Request, email string, verification *model.UserEmailVerification) error {
	if verification == nil {
		return fmt.Errorf("email verification is missing")
	}
	smtp := service.SharedSMTPService(database.GetServerStore())
	if err := smtp.LoadConfig(); err != nil || !smtp.IsEnabled() {
		return fmt.Errorf("email delivery is unavailable")
	}
	baseURL, ok := util.BuildAbsoluteURL(r, "")
	baseOrigin, parseErr := url.Parse(baseURL)
	if !ok || parseErr != nil || baseOrigin.Host == "" || (baseOrigin.Scheme != "http" && baseOrigin.Scheme != "https") {
		return fmt.Errorf("public URL is unavailable for email verification")
	}
	verifyLink := util.BuildURL(r, "/server/auth/verify/"+url.PathEscape(verification.Token))
	lang := "en"
	if localization := i18n.GetGlobalI18n(); localization != nil {
		lang = localization.ParseAcceptLanguage(r.Header.Get("Accept-Language"))
	}
	appName := "wthr"
	if cfg := config.GetGlobalConfig(); cfg != nil && strings.TrimSpace(cfg.Server.Branding.Title) != "" {
		appName = strings.TrimSpace(cfg.Server.Branding.Title)
	}
	fqdn := baseOrigin.Host
	subject, body, err := service.RenderEmailTemplate("email_verify", lang, map[string]any{
		"app_name":        appName,
		"app_url":         baseURL,
		"fqdn":            fqdn,
		"recipient_email": email,
		"timestamp":       time.Now().UTC().Format(time.RFC1123),
		"verify_link":     verifyLink,
		"expires":         config.EmailVerificationTTL().String(),
	})
	if err != nil {
		return fmt.Errorf("render email verification message: %w", err)
	}
	if err := smtp.SendEmail(email, subject, body); err != nil {
		return fmt.Errorf("send email verification message: %w", err)
	}
	return nil
}

func setUserRegistrationEmailState(db *database.Store, userID int64, verified bool) error {
	status := "pending_verification"
	if verified {
		status = "active"
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		UPDATE users SET email_verified = ?, account_status = ?, updated_at = ?
		WHERE id = ?
	`, verified, status, dbtime.FormatSQLTimestamp(time.Now().UTC()), userID)
	return err
}

func setAdminEmailVerified(db *database.Store, adminID int64) error {
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`UPDATE admins SET email_verified = 1, updated_at = ? WHERE id = ?`,
		dbtime.FormatSQLTimestamp(time.Now().UTC()), adminID)
	return err
}

// EmailVerificationRequired reports whether configured SMTP is enabled and
// account email verification is therefore enforceable.
func EmailVerificationRequired() bool { return requiresEmailVerification() }

// SendUserEmailVerification delivers a previously created user verification.
func SendUserEmailVerification(r *http.Request, email string, verification *model.UserEmailVerification) error {
	return sendUserEmailVerification(r, email, verification)
}

// DeliverUserInviteVerification sends the verification link or, when delivery
// fails, consumes it and activates the invited account under the invite policy.
func DeliverUserInviteVerification(db *database.Store, r *http.Request, email string, verification *model.UserEmailVerification) (bool, error) {
	if err := sendUserEmailVerification(r, email, verification); err == nil {
		return true, nil
	}
	if verification == nil {
		return false, fmt.Errorf("email verification is missing")
	}
	_, valid, err := VerifyAndConsumeUserEmailVerification(db, verification.Token, time.Now().UTC())
	if err != nil || !valid {
		return false, fmt.Errorf("activate invited account after verification delivery failure")
	}
	return false, nil
}
