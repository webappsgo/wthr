package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

func enforceMFAEnrollment(w http.ResponseWriter, r *http.Request, accountType string, accountID int64, store *database.Store) bool {
	setting := "security.mfa.enabled"
	if accountType == "user" {
		setting = "user.auth.require_2fa"
	}
	value, exists, err := config.ReadSetting(setting)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", setupTranslate(r, "errors.service_unavailable"))
		return false
	}
	required, _ := value.(bool)
	if !exists || !required || isMFAEnrollmentExemptPath(r) {
		return true
	}
	hasFactor, err := accountHasActiveMFAFactor(r.Context(), store, accountType, accountID)
	if err != nil {
		writeAPIError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", setupTranslate(r, "errors.service_unavailable"))
		return false
	}
	if hasFactor {
		return true
	}
	securityPath := mfaSecurityPath(r, accountType, accountID)
	securityURL := util.BuildURL(r, securityPath)
	message := setupTranslate(r, "errors.auth.mfa_enrollment_required")
	if strings.Contains(r.Header.Get("Accept"), "text/html") && RenderHTML != nil {
		data := util.TemplateData(r, map[string]interface{}{
			"StatusCode":  http.StatusForbidden,
			"StatusText":  http.StatusText(http.StatusForbidden),
			"Message":     message,
			"SecurityURL": securityPath,
		})
		RenderHTML(w, r, http.StatusForbidden, "page/error.tmpl", data)
		return false
	}
	writeAPIErrorDetails(w, http.StatusForbidden, "MFA_ENROLLMENT_REQUIRED", message, map[string]any{"security_url": securityURL})
	return false
}

func accountHasActiveMFAFactor(ctx context.Context, store *database.Store, accountType string, accountID int64) (bool, error) {
	if store == nil || store.DB() == nil || accountID <= 0 || (accountType != "admin" && accountType != "user") {
		return false, errors.New("MFA account store is unavailable")
	}
	var hasTOTP bool
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect,
		`SELECT EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = ? AND user_id = ? AND state = 'active')`, accountType, accountID).Scan(&hasTOTP); err != nil {
		return false, err
	}
	if hasTOTP {
		return true, nil
	}
	var hasPasskey bool
	if err := database.QueryRowContext(ctx, store, database.TimeoutSimpleSelect,
		`SELECT EXISTS (SELECT 1 FROM passkeys WHERE user_type = ? AND user_id = ? AND state = 'active')`, accountType, accountID).Scan(&hasPasskey); err != nil {
		return false, err
	}
	return hasPasskey, nil
}

func isMFAEnrollmentExemptPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	path := r.URL.EscapedPath()
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) >= 2 && parts[0] == "api" {
		parts = parts[2:]
	}
	if len(parts) >= 3 && parts[0] == "server" && parts[1] == "auth" && parts[2] == "logout" {
		return true
	}
	if len(parts) >= 2 && parts[0] == "users" && (parts[1] == "security" || parts[1] == "reauthenticate") {
		return true
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || len(parts) < 3 || parts[0] != "server" || parts[1] != cfg.GetAdminPath() {
		return false
	}
	if parts[2] == "setup" && len(parts) >= 4 && parts[3] == "totp" {
		return true
	}
	return len(parts) >= 5 && parts[3] == "profile" && parts[4] == "security"
}

func mfaSecurityPath(r *http.Request, accountType string, accountID int64) string {
	if accountType == "user" {
		return "/users/security"
	}
	username := ""
	if admin, ok := reqctx.GetValue(r.Context(), "admin"); ok {
		if typed, ok := admin.(*model.Admin); ok && typed != nil {
			username = typed.Username
		}
	}
	if username == "" {
		if store := database.GetUsersStore(); store != nil {
			if admin, err := (&model.AdminModel{Store: store}).GetByID(accountID); err == nil && admin != nil {
				username = admin.Username
			}
		}
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || username == "" {
		return "/server/auth/login"
	}
	return "/server/" + url.PathEscape(cfg.GetAdminPath()) + "/" + url.PathEscape(username) + "/profile/security"
}
