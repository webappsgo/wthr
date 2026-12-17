package handler

import (
	"net/http"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/util"
)

func forcedPasswordIdentity(r *http.Request, userStore *database.Store) (string, int64, string, bool) {
	if adminID := AdminID(r); adminID > 0 {
		return "admin", adminID, "", true
	}
	if user, ok := middleware.GetCurrentUser(r); ok && user != nil {
		sessionToken := ""
		if session, exists := middleware.GetCurrentSession(r); exists && session != nil {
			sessionToken = session.ID
		}
		return "user", user.ID, sessionToken, true
	}
	if cookie, err := r.Cookie(middleware.AdminSessionCookieName()); err == nil && cookie.Value != "" {
		adminID, expiresAt, lookupErr := model.LookupActiveAdminSession(database.GetServerStore(), userStore, model.HashAdminSessionToken(cookie.Value))
		if lookupErr == nil && dbtime.IsAfter(expiresAt, time.Now().UTC()) {
			return "admin", int64(adminID), "", true
		}
	}
	if cookie, err := r.Cookie(middleware.UserSessionCookieName()); err == nil && cookie.Value != "" {
		session, lookupErr := (&model.SessionModel{Store: userStore}).GetByID(cookie.Value)
		if lookupErr == nil && session != nil {
			return "user", int64(session.UserID), cookie.Value, true
		}
	}
	return "", 0, "", false
}

func passwordPolicyTemplateValues() map[string]interface{} {
	policy := config.CurrentPasswordPolicy()
	return map[string]interface{}{
		"security.password.min_length":        policy.MinLength,
		"security.password.require_uppercase": policy.RequireUppercase,
		"security.password.require_lowercase": policy.RequireLowercase,
		"security.password.require_number":    policy.RequireNumber,
		"security.password.require_special":   policy.RequireSpecial,
		"security.password.max_age_days":      policy.MaxAgeDays,
		"security.password.history_count":     policy.HistoryCount,
	}
}

// ShowPasswordChangeRequired renders the forced password change form.
func (h *AuthHandler) ShowPasswordChangeRequired(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	kind, id, _, authenticated := forcedPasswordIdentity(r, database.GetUsersStore())
	if !authenticated || id <= 0 {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	store := h.DB
	if kind == "admin" {
		store = database.GetUsersStore()
	}
	required, err := model.PasswordChangeRequired(store, kind, id, time.Now().UTC())
	if err != nil {
		InternalErrorCause(w, r, "check forced password change policy", err)
		return
	}
	if !required {
		if kind == "admin" {
			cfg := config.GetGlobalConfig()
			http.Redirect(w, r, "/server/"+cfg.GetAdminPath(), http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
		}
		return
	}
	csrfToken, _ := reqctx.GetValue(r.Context(), "csrf_token")
	NegotiateResponse(w, r, "page/password_change_required.tmpl", map[string]interface{}{
		"title":                  Translate(r, "auth.password_change_required_title"),
		"csrfToken":              csrfToken,
		"passwordChangeRequired": true,
		"PasswordPolicy":         passwordPolicyTemplateValues(),
	})
}

// ChangeRequiredPassword handles the no-JavaScript forced-change form.
func (h *AuthHandler) ChangeRequiredPassword(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, Translate(r, "errors.common.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	if err := r.ParseForm(); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_REQUEST", Translate(r, "errors.common.invalid_request_body"))
		return
	}
	password := r.PostFormValue("new_password")
	kind, id, userSessionToken, authenticated := forcedPasswordIdentity(r, database.GetUsersStore())
	if !authenticated || id <= 0 {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	var err error
	if kind == "admin" {
		err = (&model.AdminModel{Store: database.GetUsersStore()}).UpdatePassword(id, password)
	} else {
		err = (&model.UserModel{Store: h.DB}).UpdatePassword(id, password)
	}
	if err != nil {
		if !model.IsPasswordPolicyError(err) {
			InternalErrorCause(w, r, "change required password", err)
			return
		}
		SetFlash(w, r, "error", "errors.common.password_policy_invalid")
		http.Redirect(w, r, "/server/auth/password/change-required", http.StatusSeeOther)
		return
	}
	if kind == "admin" {
		sessions := &model.AdminSessionModel{Store: database.GetServerStore()}
		if cookie, cookieErr := r.Cookie(middleware.AdminSessionCookieName()); cookieErr == nil && cookie.Value != "" {
			rotated, createErr := sessions.CreateSession(id, util.TrustedGetClientIP(r), r.UserAgent(), middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge)
			if createErr != nil {
				InternalErrorCause(w, r, "rotate administrator session", createErr)
				return
			}
			if deleteErr := sessions.DeleteSession(cookie.Value); deleteErr != nil {
				_ = sessions.DeleteSession(rotated.SessionID)
				InternalErrorCause(w, r, "rotate administrator session", deleteErr)
				return
			}
			clearSiteDataOnLogout(w)
			http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, rotated.SessionID, middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge))
		}
		cfg := config.GetGlobalConfig()
		http.Redirect(w, r, "/server/"+cfg.GetAdminPath(), http.StatusSeeOther)
		return
	}
	if userSessionToken != "" {
		session, getErr := (&model.SessionModel{Store: h.DB}).GetByID(userSessionToken)
		if getErr != nil {
			InternalErrorCause(w, r, "load user session for rotation", getErr)
			return
		}
		rotated, createErr := (&model.UserSessionModel{Store: h.DB}).CreateSessionWithSource(id, util.TrustedGetClientIP(r), r.UserAgent(), time.Until(session.ExpiresAt), "local")
		if createErr != nil {
			InternalErrorCause(w, r, "create rotated user session", createErr)
			return
		}
		if deleteErr := (&model.UserSessionModel{Store: h.DB}).DeleteSession(userSessionToken); deleteErr != nil {
			_ = (&model.UserSessionModel{Store: h.DB}).DeleteSession(rotated.SessionID)
			InternalErrorCause(w, r, "delete replaced user session", deleteErr)
			return
		}
		clearSiteDataOnLogout(w)
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, rotated.SessionID, time.Until(rotated.ExpiresAt)))
	}
	http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
}

// ChangeRequiredPasswordAPI completes a forced change using the authenticated
// account's existing restricted token; the token remains valid after success.
func (h *AuthAPIHandler) ChangeRequiredPasswordAPI(w http.ResponseWriter, r *http.Request) {
	var req route.RequiredPasswordChangeRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	adminID := AdminID(r)
	user, hasUser := middleware.GetCurrentUser(r)
	if adminID > 0 {
		if err := (&model.AdminModel{Store: database.GetUsersStore()}).UpdatePassword(adminID, req.NewPassword); err != nil {
			if !model.IsPasswordPolicyError(err) {
				InternalErrorCause(w, r, "change required administrator password", err)
				return
			}
			RespondError(w, r, http.StatusUnprocessableEntity, "PASSWORD_POLICY_INVALID", Translate(r, "errors.common.password_policy_invalid"))
			return
		}
	} else if hasUser && user != nil {
		if err := (&model.UserModel{Store: h.DB}).UpdatePassword(user.ID, req.NewPassword); err != nil {
			if !model.IsPasswordPolicyError(err) {
				InternalErrorCause(w, r, "change required user password", err)
				return
			}
			RespondError(w, r, http.StatusUnprocessableEntity, "PASSWORD_POLICY_INVALID", Translate(r, "errors.common.password_policy_invalid"))
			return
		}
	} else {
		Unauthorized(w, r, Translate(r, "errors.auth.account_unavailable"))
		return
	}
	writeJSON(w, http.StatusOK, route.RequiredPasswordChangeResponse{Changed: true})
}
