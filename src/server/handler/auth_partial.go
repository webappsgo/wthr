package handler

import (
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

const authPartialSessionCookieName = "partial_session"

func setAuthPartialSessionCookie(w http.ResponseWriter, r *http.Request, partial *model.PartialSession) {
	maxAge := int(time.Until(partial.ExpiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authPartialSessionCookieName,
		Value:    partial.Token,
		Path:     "/server/auth",
		MaxAge:   maxAge,
		Secure:   util.TrustedIsHTTPS(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func clearAuthPartialSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authPartialSessionCookieName,
		Value:    "",
		Path:     "/server/auth",
		MaxAge:   -1,
		Secure:   util.TrustedIsHTTPS(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}

func authPartialSessionFromRequest(r *http.Request, store *database.Store) (*model.PartialSession, bool) {
	cookie, err := r.Cookie(authPartialSessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, false
	}
	token := strings.TrimSpace(r.PostFormValue("partial_token"))
	if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(cookie.Value)) != 1 {
		return nil, false
	}
	partial, err := (&model.PartialSessionModel{Store: store}).Get(token)
	return partial, err == nil
}

func authPartialCSRFValid(r *http.Request) bool {
	return middleware.ValidateCSRFRequest(r)
}

// ShowWebTwoFactor renders the one-time second-factor step for a browser login.
func (h *AuthHandler) ShowWebTwoFactor(w http.ResponseWriter, r *http.Request) {
	h.showWebPartialPage(w, r, "page/two_factor.tmpl", "Two-Factor Authentication")
}

func (h *AuthHandler) showWebPartialPage(w http.ResponseWriter, r *http.Request, templateName, title string) {
	w.Header().Set("Cache-Control", "no-store")
	partial, ok := partialSessionFromCookie(r, h.DB)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, templateName, PublicTemplateData(r, map[string]interface{}{
		"title":         title,
		"partial_token": partial.Token,
	}))
}

func partialSessionFromCookie(r *http.Request, store *database.Store) (*model.PartialSession, bool) {
	cookie, err := r.Cookie(authPartialSessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, false
	}
	partial, err := (&model.PartialSessionModel{Store: store}).Get(cookie.Value)
	if err != nil {
		return nil, false
	}
	partial.Token = cookie.Value
	return partial, true
}

// HandleWebTwoFactor consumes a browser partial session after TOTP verification.
func (h *AuthHandler) HandleWebTwoFactor(w http.ResponseWriter, r *http.Request) {
	h.handleWebPartialCredential(w, r, false)
}

// HandleWebRecoveryUse consumes a browser partial session after recovery-key verification.
func (h *AuthHandler) HandleWebRecoveryUse(w http.ResponseWriter, r *http.Request) {
	h.handleWebPartialCredential(w, r, true)
}

func (h *AuthHandler) handleWebPartialCredential(w http.ResponseWriter, r *http.Request, useRecovery bool) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if err := r.ParseForm(); err != nil {
		http.Error(w, Translate(r, "errors.invalid_request"), http.StatusBadRequest)
		return
	}
	if !authPartialCSRFValid(r) {
		http.Error(w, Translate(r, "errors.forbidden"), http.StatusForbidden)
		return
	}
	partial, ok := authPartialSessionFromRequest(r, h.DB)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	credential := strings.TrimSpace(r.PostFormValue("code"))
	if useRecovery {
		credential = strings.TrimSpace(r.PostFormValue("recovery_key"))
	}
	if credential == "" {
		h.renderWebPartialFailure(w, r, partial.Token, http.StatusBadRequest, Translate(r, "errors.invalid_request"))
		return
	}

	var redirect string
	switch partial.OwnerType {
	case model.OwnerTypeAdmin:
		if !useRecovery {
			_, allowed := adminMFASettings()
			if !allowed["totp"] {
				h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.user.public.invalid_two_factor_code"))
				return
			}
		}
		admin, err := (&model.AdminModel{Store: h.DB}).GetByID(partial.OwnerID)
		if err != nil || admin == nil || !admin.IsActive {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		verified, err := model.VerifyAdminTOTP(h.DB, admin.ID, credential, useRecovery)
		if err != nil || !verified {
			if !config.IsIPAllowlisted(util.TrustedGetClientIP(r)) {
				if persistErr := model.RecordAccountLoginFailure(h.DB, model.OwnerTypeAdmin, admin.ID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_admin_two_factor_failure", persistErr)
					h.renderWebPartialFailure(w, r, partial.Token, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
					return
				}
			}
			recordLoginFailure(r, admin.Username)
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.user.public.invalid_two_factor_code"))
			return
		}
		cfg := config.GetGlobalConfig()
		if cfg == nil {
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
		authMethod := "password"
		if partial.Source == "server_token" {
			authMethod = "server_token"
		}
		session, err := createFullAdminSession(database.GetUsersStore(), database.GetServerStore(), admin.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, "local", authMethod)
		if err != nil {
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		if _, err := (&model.PartialSessionModel{Store: h.DB}).Consume(partial.Token); err != nil {
			_ = (&model.AdminSessionModel{Store: database.GetServerStore()}).DeleteSession(session.SessionID)
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.server.authentication_failed_please_try_again"))
			return
		}
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, session.SessionID, duration))
		redirect = "/server/" + cfg.GetAdminPath()
	case model.OwnerTypeUser:
		user, err := (&model.UserModel{Store: h.DB}).GetByID(partial.OwnerID)
		if err != nil || validateAuthUser(user) != nil {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		var verified bool
		if useRecovery {
			verified, err = (&model.RecoveryKeyModel{Store: h.DB}).VerifyAndUseRecoveryKey(int(user.ID), credential)
		} else if user.TwoFactorEnabled {
			var secret string
			secret, err = model.DecryptTwoFactorSecret(user.TwoFactorSecret)
			if err == nil {
				verified, err = util.VerifyTOTP(secret, credential)
			}
		}
		if err != nil || !verified {
			if !config.IsIPAllowlisted(util.TrustedGetClientIP(r)) {
				if persistErr := model.RecordAccountLoginFailure(h.DB, model.OwnerTypeUser, user.ID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_user_two_factor_failure", persistErr)
					h.renderWebPartialFailure(w, r, partial.Token, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
					return
				}
			}
			recordLoginFailure(r, user.Username)
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.user.public.invalid_two_factor_code"))
			return
		}
		response, err := createFullAuthSession(h.DB, user, util.TrustedGetClientIP(r), partial.Source)
		if err != nil {
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		if response.ExpiresAt == nil {
			_ = (&model.SessionModel{Store: h.DB}).DeleteSession(response.Token)
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		if _, err := (&model.PartialSessionModel{Store: h.DB}).Consume(partial.Token); err != nil {
			_ = (&model.SessionModel{Store: h.DB}).DeleteSession(response.Token)
			h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.server.authentication_failed_please_try_again"))
			return
		}
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, response.Token, time.Until(*response.ExpiresAt)))
		redirect = response.Redirect
		if redirect == "" {
			redirect = "/users/dashboard"
		}
	default:
		h.renderWebPartialFailure(w, r, partial.Token, http.StatusUnauthorized, Translate(r, "errors.server.authentication_failed_please_try_again"))
		return
	}
	clearAuthPartialSessionCookie(w, r)
	http.Redirect(w, r, redirect, http.StatusSeeOther)
}

func (h *AuthHandler) renderWebPartialFailure(w http.ResponseWriter, r *http.Request, partialToken string, status int, message string) {
	templateName := "page/two_factor.tmpl"
	title := "Two-Factor Authentication"
	middleware.RenderHTML(w, r, status, templateName, PublicTemplateData(r, map[string]interface{}{
		"title":         title,
		"partial_token": partialToken,
		"error":         message,
	}))
}
