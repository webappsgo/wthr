package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type AuthHandler struct {
	DB          *database.Store
	SAML        *SAMLAuthHandler
	OIDCService *service.OIDCService
	LDAPService *service.LDAPService
}

type CurrentUserProfileResponse = serverroute.CurrentUserProfileResponse
type UpdateCurrentUserProfileRequest = serverroute.UpdateCurrentUserProfileRequest

// LoginRequest represents login request payload
type LoginRequest struct {
	// Can be username, email, or phone
	Identifier  string `json:"identifier"`
	Password    string `json:"password"`
	ServerToken string `json:"server_token"`
	// Two-factor authentication code (TOTP or recovery key)
	TwoFactorCode string `json:"two_factor_code"`
	// Set to true if using a recovery key instead of TOTP
	UseRecoveryKey bool `json:"use_recovery_key"`
}

// RegisterRequest represents registration request payload
type RegisterRequest struct {
	Username        string `json:"username" binding:"required"`
	Email           string `json:"email" binding:"required,email"`
	Password        string `json:"password" binding:"required,min=8"`
	ConfirmPassword string `json:"confirm_password" binding:"required"`
}

// HandlePasswordForgot accepts a reset request and always returns the same
// response for validly submitted email addresses to prevent account enumeration.
func (h *AuthHandler) HandlePasswordForgot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	if err := r.ParseForm(); err != nil {
		http.Error(w, Translate(r, "errors.invalid_request"), http.StatusBadRequest)
		return
	}
	email := r.PostFormValue("email")
	username := r.PostFormValue("username")
	if (strings.TrimSpace(email) == "") != (strings.TrimSpace(username) == "") {
		_ = RequestAPIUserPasswordReset(h.DB, &APIPasswordForgotRequest{Email: email, Username: username}, &APIPasswordResetContext{
			ClientIP: util.TrustedGetClientIP(r),
			FullHost: util.GetHostInfo(r).FullHost,
			Language: Lang(r),
		})
	}
	http.Redirect(w, r, util.BuildURL(r, "/server/auth/login?password_reset_requested=1"), http.StatusSeeOther)
}

// ShowPasswordReset validates a one-time reset token without consuming it.
func (h *AuthHandler) ShowPasswordReset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	token := chi.URLParam(r, "token")
	reset, err := (&model.UserPasswordResetModel{Store: h.DB}).GetReset(token)
	if err != nil && !strings.Contains(err.Error(), "reset not found") {
		http.Error(w, Translate(r, "errors.auth.reset_link_validation_failed"), http.StatusInternalServerError)
		return
	}
	if err != nil || reset == nil || reset.UsedAt != nil || !reset.ExpiresAt.After(time.Now().UTC()) {
		http.NotFound(w, r)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "page/reset_password.tmpl", PublicTemplateData(r, map[string]interface{}{
		"title":          Translate(r, "reset.password_title"),
		"token":          token,
		"PasswordPolicy": passwordPolicyTemplateValues(),
	}))
}

// CompletePasswordReset atomically consumes a reset token and replaces the
// password after validating both submitted password fields.
func (h *AuthHandler) CompletePasswordReset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	if err := r.ParseForm(); err != nil {
		http.Error(w, Translate(r, "errors.invalid_request"), http.StatusBadRequest)
		return
	}
	token := chi.URLParam(r, "token")
	password := r.PostFormValue("password")
	if password != r.PostFormValue("confirm_password") {
		middleware.RenderHTML(w, r, http.StatusUnprocessableEntity, "page/reset_password.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title": Translate(r, "reset.password_title"), "token": token, "error": Translate(r, "register.js_passwords_no_match"), "PasswordPolicy": passwordPolicyTemplateValues(),
		}))
		return
	}
	err := ResetAPIUserPassword(h.DB, &APIPasswordResetRequest{Token: token, Password: password})
	if err != nil {
		if strings.Contains(err.Error(), "invalid or expired reset token") {
			http.NotFound(w, r)
			return
		}
		status := http.StatusInternalServerError
		message := "Unable to reset password"
		if model.IsPasswordPolicyError(err) {
			status = http.StatusUnprocessableEntity
			message = err.Error()
		}
		middleware.RenderHTML(w, r, status, "page/reset_password.tmpl", PublicTemplateData(r, map[string]interface{}{
			"title": Translate(r, "reset.password_title"), "token": token, "error": message, "PasswordPolicy": passwordPolicyTemplateValues(),
		}))
		return
	}
	http.Redirect(w, r, util.BuildURL(r, "/server/auth/login?password_reset=1"), http.StatusSeeOther)
}

// ShowLoginPage renders the login page
func (h *AuthHandler) ShowLoginPage(w http.ResponseWriter, r *http.Request) {
	// Check if already authenticated as admin (admin_session cookie)
	cfg := config.GetGlobalConfig()
	adminPath := "/server/" + cfg.GetAdminPath()
	adminSessionCookie, err := r.Cookie(middleware.AdminSessionCookieName())
	if err == nil && adminSessionCookie.Value != "" {
		adminSessionID := adminSessionCookie.Value
		// Validate admin session exists in database.
		// expires_at is scanned as a raw driver value and compared in Go rather
		// than tested with SQLite's datetime(): a row holding a non-UTC or
		// non-canonical layout makes datetime() return NULL, so the predicate
		// never matches and a live session is treated as expired. The Go
		// comparison also works on PostgreSQL and MySQL, which have no
		// datetime('now'). dbtime.IsAfter reports false for NULL and for
		// unparseable values, so an uninterpretable session stays invalid.
		_, storedExpiresAt, err := model.LookupActiveAdminSession(database.GetServerStore(), database.GetUsersStore(), model.HashAdminSessionToken(adminSessionID))
		if err == nil && dbtime.IsAfter(storedExpiresAt, time.Now()) {
			http.Redirect(w, r, adminPath, http.StatusFound)
			return
		}
	}

	// Check if already authenticated as user (user session cookie)
	if middleware.IsAuthenticated(r) {
		http.Redirect(w, r, "/users/dashboard", http.StatusFound)
		return
	}

	oidcProviders := make([]map[string]string, 0)
	if h.OIDCService != nil && h.OIDCService.Enabled() {
		for _, provider := range h.OIDCService.GetProviderConfigs() {
			if provider.Enabled {
				label := provider.DisplayName
				if label == "" {
					label = provider.Name
				}
				oidcProviders = append(oidcProviders, map[string]string{"Name": provider.Name, "DisplayName": label})
			}
		}
	}
	ldapEnabled := false
	if h.LDAPService != nil && h.LDAPService.Enabled() {
		for _, provider := range h.LDAPService.ProviderConfigs() {
			ldapEnabled = ldapEnabled || provider.Enabled
		}
	}
	samlEnabled := false
	if h.SAML != nil && h.SAML.Service != nil && h.SAML.Service.Enabled() {
		for _, provider := range h.SAML.Service.Providers() {
			samlEnabled = samlEnabled || provider.Enabled
		}
	}
	NegotiateResponse(w, r, "page/login.tmpl", map[string]interface{}{
		"title":                  "Login",
		"verified":               r.URL.Query().Get("verified") == "1",
		"pendingVerification":    r.URL.Query().Get("pending_verification") == "1",
		"passwordResetRequested": r.URL.Query().Get("password_reset_requested") == "1",
		"passwordReset":          r.URL.Query().Get("password_reset") == "1",
		"registrationPublic":     isPublicRegistrationEnabled(),
		"oidcProviders":          oidcProviders,
		"ldapEnabled":            ldapEnabled,
		"samlEnabled":            samlEnabled,
	})
}

// ShowRegisterPage renders the registration page
func (h *AuthHandler) ShowRegisterPage(w http.ResponseWriter, r *http.Request) {
	if !isPublicRegistrationEnabled() {
		NegotiateErrorResponse(w, r, http.StatusNotFound, "page/error.tmpl", ErrNotFound, "Registration is not available", map[string]interface{}{
			"title": Translate(r, "admin.pages.not_found"),
		})
		return
	}

	// Check if already authenticated
	if middleware.IsAuthenticated(r) {
		http.Redirect(w, r, "/users/dashboard", http.StatusFound)
		return
	}

	NegotiateResponse(w, r, "page/register.tmpl", map[string]interface{}{
		"title": "Register",
	})
}

// HandleLogin processes login requests
// Per spec: checks admins FIRST, then users
func (h *AuthHandler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := newAuthResponseRecorder(w)
	w = recorder
	defer recorder.finish(started)

	var req LoginRequest

	// Support both JSON and form data
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		if !DecodeAndValidate(w, r, &req) {
			return
		}
	} else {
		// Accept both "identifier" and legacy "email" field names
		req.Identifier = r.PostFormValue("identifier")
		if req.Identifier == "" {
			// Backward compatibility
			req.Identifier = r.PostFormValue("email")
		}
		req.Password = r.PostFormValue("password")
		req.ServerToken = r.PostFormValue("server_token")
		req.TwoFactorCode = r.PostFormValue("two_factor_code")
		req.UseRecoveryKey = r.PostFormValue("use_recovery_key") == "true"
	}

	// Trim whitespace from non-password fields
	req.Identifier = strings.TrimSpace(req.Identifier)
	req.TwoFactorCode = strings.TrimSpace(req.TwoFactorCode)
	if req.ServerToken != "" {
		if req.Identifier != "" || req.Password != "" || req.TwoFactorCode != "" || req.UseRecoveryKey {
			recordLoginFailure(r, "server_token")
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		if middleware.LoginIdentifierRateLimit(w, r, "server_token") {
			return
		}
		if !middleware.IsOperatorToken(req.ServerToken) {
			recordLoginFailure(r, "server_token")
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		admins, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetAll()
		if err != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		var primaryAdmin *model.Admin
		for i := range admins {
			if admins[i].IsSuperAdmin && admins[i].IsActive {
				primaryAdmin = &admins[i]
				break
			}
		}
		if primaryAdmin == nil {
			recordLoginFailure(r, "server_token")
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		recoveryPending, recoveryErr := middleware.PrimaryAdminRecoveryPending(database.GetUsersStore(), primaryAdmin.ID)
		if recoveryErr != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		if recoveryPending {
			recordLoginFailure(r, "server_token")
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		cfg := config.GetGlobalConfig()
		if cfg == nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		hasPasskeys, passkeyErr := AdminHasPasskeys(database.GetUsersStore(), primaryAdmin.ID)
		if passkeyErr != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		mfaRequired, allowedMFAMethods := adminMFASettings()
		if hasPasskeys && allowedMFAMethods["passkeys"] {
			pendingToken, pendingErr := CreateAdminPendingSession(primaryAdmin.ID, util.TrustedGetClientIP(r), r.UserAgent(), "server_token")
			if pendingErr != nil {
				respondWithError(w, r, http.StatusInternalServerError, "Failed to create pending session")
				return
			}
			partial, partialErr := (&model.PartialSessionModel{Store: database.GetUsersStore()}).Get(pendingToken)
			if partialErr != nil {
				respondWithError(w, r, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
				return
			}
			setAuthPartialSessionCookie(w, r, partial)
			if strings.Contains(contentType, "application/json") {
				writeAuthJSON(w, http.StatusOK, map[string]interface{}{"requires_2fa": true, "partial_token": pendingToken, "type": "admin"})
			} else {
				http.Redirect(w, r, "/server/auth/passkey", http.StatusFound)
			}
			return
		}
		mfa, err := model.AdminTOTPStatusFor(database.GetUsersStore(), primaryAdmin.ID)
		if err != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		if mfa.Enabled && allowedMFAMethods["totp"] {
			partial, partialErr := createAPIPartialSession(database.GetUsersStore(), model.OwnerTypeAdmin, primaryAdmin.ID, "server_token")
			if partialErr != nil {
				respondWithError(w, r, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
				return
			}
			setAuthPartialSessionCookie(w, r, partial)
			if strings.Contains(contentType, "application/json") {
				writeAuthJSON(w, http.StatusOK, map[string]interface{}{"requires_2fa": true, "partial_token": partial.Token, "type": "admin"})
			} else {
				http.Redirect(w, r, "/server/auth/2fa", http.StatusSeeOther)
			}
			return
		}
		if mfaRequired {
			recordLoginFailure(r, "server_token")
			respondWithError(w, r, http.StatusUnauthorized, "Two-factor authentication required")
			return
		}
		duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
		session, err := createFullAdminSession(database.GetUsersStore(), database.GetServerStore(), primaryAdmin.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, "local", "server_token")
		if err != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to create session")
			return
		}
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, session.SessionID, duration))
		redirect := "/server/" + cfg.GetAdminPath()
		if strings.Contains(contentType, "application/json") {
			writeAuthJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.auth.login"), "type": "admin", "redirect": redirect, "admin": map[string]interface{}{"id": primaryAdmin.ID, "username": primaryAdmin.Username, "email": primaryAdmin.Email}})
		} else {
			http.Redirect(w, r, redirect, http.StatusFound)
		}
		return
	}

	// Passwords cannot start or end with whitespace
	if req.Password != strings.TrimSpace(req.Password) {
		respondWithError(w, r, http.StatusBadRequest, "Password cannot start or end with whitespace")
		return
	}

	// Identifier and password are required before any credential lookup
	if req.Identifier == "" || req.Password == "" {
		respondWithError(w, r, http.StatusBadRequest, "Identifier and password are required")
		return
	}
	if middleware.LoginIdentifierRateLimit(w, r, req.Identifier) {
		return
	}

	// Step 1: Check admins FIRST
	adminModel := &model.AdminModel{Store: database.GetUsersStore()}
	admin, adminErr := adminModel.VerifyCredentials(req.Identifier, req.Password)
	allowlisted := config.IsIPAllowlisted(util.TrustedGetClientIP(r))
	if adminErr != nil && adminErr.Error() == "invalid credentials" && !allowlisted {
		if err := persistAdminLoginFailure(database.GetUsersStore(), req.Identifier); err != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
	}

	if adminErr == nil && admin != nil {
		model.VerifyDummyPassword(req.Password)
		recoveryPending, recoveryErr := middleware.PrimaryAdminRecoveryPending(database.GetUsersStore(), admin.ID)
		if recoveryErr != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, "Invalid credentials")
			return
		}
		if recoveryPending {
			recordLoginFailure(r, req.Identifier)
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		if locked, err := model.AccountLocked(database.GetUsersStore(), model.OwnerTypeAdmin, admin.ID, time.Now()); err != nil && !allowlisted {
			respondWithError(w, r, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		} else if err == nil && locked && !allowlisted {
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
		// Admin password verified. If the admin has registered passkeys,
		// hold them in a pending state and require a passkey challenge
		// before issuing the admin_session cookie. Per AI.md requirements line
		// 28679 a passkey can be used as a primary login or as 2FA — for
		// admins we use it strictly as a 2nd factor here.
		_, allowedMFAMethods := adminMFASettings()
		hasPasskeys, hpkErr := AdminHasPasskeys(database.GetUsersStore(), admin.ID)
		if hpkErr != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to load passkey status")
			return
		}

		if hasPasskeys && allowedMFAMethods["passkeys"] {
			pendingToken, perr := CreateAdminPendingSession(admin.ID, util.TrustedGetClientIP(r), r.UserAgent())
			if perr != nil {
				respondWithError(w, r, http.StatusInternalServerError, "Failed to create pending session")
				return
			}
			partial, perr := (&model.PartialSessionModel{Store: database.GetUsersStore()}).Get(pendingToken)
			if perr != nil {
				respondWithError(w, r, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
				return
			}
			setAuthPartialSessionCookie(w, r, partial)

			if strings.Contains(contentType, "application/json") {
				writeAuthJSON(w, http.StatusOK, map[string]interface{}{"requires_2fa": true, "partial_token": pendingToken, "type": "admin"})
			} else {
				http.Redirect(w, r, "/server/auth/passkey", http.StatusFound)
			}
			return
		}

		// TOTP admins must prove possession before an admin session is issued.
		// If passkeys are also registered, the passkey challenge above remains
		// the selected second factor for this login attempt.
		mfaStatus, mfaErr := model.AdminTOTPStatusFor(database.GetUsersStore(), admin.ID)
		if mfaErr != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to load admin MFA status")
			return
		}
		if mfaStatus.Enabled && allowedMFAMethods["totp"] {
			partial, err := createAPIPartialSession(database.GetUsersStore(), model.OwnerTypeAdmin, admin.ID, "local")
			if err != nil {
				respondWithError(w, r, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
				return
			}
			setAuthPartialSessionCookie(w, r, partial)
			if strings.Contains(contentType, "application/json") {
				writeAuthJSON(w, http.StatusOK, map[string]interface{}{"requires_2fa": true, "partial_token": partial.Token, "type": "admin"})
			} else {
				http.Redirect(w, r, "/server/auth/2fa", http.StatusSeeOther)
			}
			return
		}
		// No passkeys registered — issue a full admin session. 30 days default.
		if _, err := model.PasswordChangeRequired(database.GetUsersStore(), "admin", admin.ID, time.Now().UTC()); err != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to create session")
			return
		}
		cfg := config.GetGlobalConfig()
		adminPath := "/server/" + cfg.GetAdminPath()

		duration := middleware.SessionSettingsFor(middleware.SessionAccountAdmin).MaxAge
		adminSession, err := createFullAdminSession(database.GetUsersStore(), database.GetServerStore(), admin.ID, util.TrustedGetClientIP(r), r.UserAgent(), duration, "local", "password")
		if err != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to create session")
			return
		}

		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, adminSession.SessionID, time.Duration(int(duration.Seconds()))*time.Second))

		if strings.Contains(contentType, "application/json") {
			writeAuthJSON(w, http.StatusOK, map[string]interface{}{
				"message":  Translate(r, "success.auth.login"),
				"type":     "admin",
				"redirect": adminPath,
				"admin": map[string]interface{}{
					"id":       admin.ID,
					"username": admin.Username,
					"email":    admin.Email,
				},
			})
		} else {
			http.Redirect(w, r, adminPath, http.StatusFound)
		}
		return
	}

	// Step 2: Check users
	userModel := &model.UserModel{Store: h.DB}
	user, err := userModel.GetByIdentifier(req.Identifier)
	if err != nil {
		model.VerifyDummyPassword(req.Password)
		recordLoginFailure(r, req.Identifier)
		respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	if !allowlisted {
		locked, lockErr := model.AccountLocked(h.DB, model.OwnerTypeUser, user.ID, time.Now())
		if lockErr != nil {
			respondWithError(w, r, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		if locked {
			model.VerifyDummyPassword(req.Password)
			respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
			return
		}
	}

	if !userModel.CheckPassword(user, req.Password) {
		if !allowlisted {
			if err := persistLoginFailure(h.DB, user.ID); err != nil {
				respondWithError(w, r, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
				return
			}
		}
		recordLoginFailure(r, req.Identifier)
		respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
		return
	}

	if requiresEmailVerification() && !user.EmailVerified {
		respondWithError(w, r, http.StatusUnauthorized, "Invalid credentials")
		return
	}

	userPasskeys, passkeyErr := userHasPasskeys(h.DB, user.ID)
	if passkeyErr != nil {
		respondWithError(w, r, http.StatusServiceUnavailable, Translate(r, "errors.server.authentication_is_unavailable"))
		return
	}
	if user.TwoFactorEnabled || userPasskeys {
		partial, partialErr := createAPIPartialSession(h.DB, model.OwnerTypeUser, user.ID, "local")
		if partialErr != nil {
			respondWithError(w, r, http.StatusInternalServerError, Translate(r, "errors.server.authentication_is_unavailable"))
			return
		}
		setAuthPartialSessionCookie(w, r, partial)
		if strings.Contains(contentType, "application/json") {
			writeAuthJSON(w, http.StatusOK, map[string]interface{}{"requires_2fa": true, "partial_token": partial.Token, "type": "user"})
		} else if userPasskeys {
			http.Redirect(w, r, "/server/auth/passkey", http.StatusSeeOther)
		} else {
			http.Redirect(w, r, "/server/auth/2fa", http.StatusSeeOther)
		}
		return
	}

	// Get session timeout from settings
	sessionTimeout, err := h.getSessionTimeout()
	if err != nil {
		// Default 30 days
		sessionTimeout = 2592000
	}

	// Create user session
	sessionModel := &model.SessionModel{Store: h.DB}
	session, err := sessionModel.CreateUserLoginSession(user.ID, sessionTimeout, "local", util.TrustedGetClientIP(r))
	if err != nil {
		respondWithError(w, r, http.StatusInternalServerError, "Failed to create session")
		return
	}

	// Set the user session cookie (user sessions only)
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, time.Duration(sessionTimeout)*time.Second))

	// Respond based on request type
	if strings.Contains(contentType, "application/json") {
		writeAuthJSON(w, http.StatusOK, map[string]interface{}{
			"message": Translate(r, "success.auth.login"),
			"type":    "user",
			"user": map[string]interface{}{
				"id":       user.ID,
				"username": user.Username,
				"email":    user.Email,
				"role":     user.Role,
			},
		})
	} else {
		// Check for redirect parameter
		redirect := r.URL.Query().Get("redirect")
		if redirect != "" && strings.HasPrefix(redirect, "/") {
			http.Redirect(w, r, redirect, http.StatusFound)
		} else {
			http.Redirect(w, r, "/users/dashboard", http.StatusFound)
		}
	}
}

// HandleRegister processes registration requests
func (h *AuthHandler) HandleRegister(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := newAuthResponseRecorder(w)
	w = recorder
	defer recorder.finish(started)

	if !isPublicRegistrationEnabled() {
		respondWithError(w, r, http.StatusNotFound, "Registration is not available")
		return
	}

	var req RegisterRequest

	// Support both JSON and form data
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		if !DecodeAndValidate(w, r, &req) {
			return
		}
	} else {
		req.Username = r.PostFormValue("username")
		req.Email = r.PostFormValue("email")
		req.Password = r.PostFormValue("password")
		req.ConfirmPassword = r.PostFormValue("confirm_password")
	}

	// Trim whitespace from non-password fields
	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.TrimSpace(req.Email)

	// Passwords cannot start or end with whitespace
	if req.Password != strings.TrimSpace(req.Password) {
		respondWithError(w, r, http.StatusBadRequest, "Password cannot start or end with whitespace")
		return
	}

	// Validate passwords match
	if req.Password != req.ConfirmPassword {
		respondWithError(w, r, http.StatusBadRequest, "Passwords do not match")
		return
	}

	if err := util.ValidateEmail(req.Email); err != nil {
		respondWithError(w, r, http.StatusBadRequest, "Please enter a valid email address")
		return
	}
	if !config.IsRegistrationEmailDomainAllowed(req.Email) {
		respondWithError(w, r, http.StatusUnprocessableEntity, Translate(r, "errors.server.unable_to_complete_registration"))
		return
	}

	userModel := &model.UserModel{Store: h.DB}

	// Normalize username first (per AI.md requirements: validation accepts lowercase only)
	username := util.NormalizeUsername(req.Username)

	// Validate username
	if err := util.ValidateUsername(username); err != nil {
		respondWithError(w, r, http.StatusBadRequest, err.Error())
		return
	}
	verificationRequired := requiresEmailVerification()
	if verificationRequired {
		if _, ok := util.BuildAbsoluteURL(r, ""); !ok {
			log.Printf("WARN: registration unavailable because no absolute origin resolves for email verification")
			respondWithError(w, r, http.StatusServiceUnavailable, "A public origin is required to send email verification")
			return
		}
	}

	// Create user
	user, err := userModel.CreateUserAccount(username, req.Email, req.Password)
	if err != nil {
		if isDuplicateAccountError(err) {
			if verificationRequired {
				if strings.Contains(contentType, "application/json") {
					writeAuthJSON(w, http.StatusCreated, map[string]interface{}{
						"message":               Translate(r, "success.auth.registration_verify_email"),
						"status":                "pending_verification",
						"verification_required": true,
					})
				} else {
					http.Redirect(w, r, "/server/auth/login?pending_verification=1", http.StatusSeeOther)
				}
				return
			}
			if strings.Contains(contentType, "application/json") {
				RespondError(w, r, http.StatusUnprocessableEntity, ErrValidationFailed, Translate(r, "errors.server.unable_to_complete_registration"))
			} else {
				respondWithError(w, r, http.StatusOK, "Unable to complete registration.")
			}
			return
		}
		respondWithError(w, r, http.StatusInternalServerError, "Failed to create account. Please try again later.")
		return
	}

	if err := setUserRegistrationEmailState(h.DB, user.ID, !verificationRequired); err != nil {
		respondWithError(w, r, http.StatusInternalServerError, "Failed to complete registration")
		return
	}
	if verificationRequired {
		verification, err := createUserEmailVerification(user.ID, user.Email)
		if err != nil {
			respondWithError(w, r, http.StatusInternalServerError, "Failed to start email verification")
			return
		}
		if err := sendUserEmailVerification(r, user.Email, verification); err != nil {
			log.Printf("email verification delivery failed: %v", err)
			respondWithError(w, r, http.StatusInternalServerError, "Failed to send email verification")
			return
		}

		if strings.Contains(contentType, "application/json") {
			writeAuthJSON(w, http.StatusCreated, map[string]interface{}{
				"message":               Translate(r, "success.auth.registration_verify_email"),
				"status":                "pending_verification",
				"verification_required": true,
			})
			return
		}

		http.Redirect(w, r, "/server/auth/login?pending_verification=1", http.StatusSeeOther)
		return
	}
	user.EmailVerified = true
	user.AccountStatus = "active"

	// Get session timeout from settings
	sessionTimeout, err := h.getSessionTimeout()
	if err != nil {
		// Default 30 days
		sessionTimeout = 2592000
	}

	// Auto-login after registration
	sessionModel := &model.SessionModel{Store: h.DB}
	session, err := sessionModel.CreateSession(user.ID, sessionTimeout)
	if err != nil {
		respondWithError(w, r, http.StatusInternalServerError, "User created but failed to login")
		return
	}

	// Set session cookie with proper security settings per AI.md requirements
	// Secure: auto (based on TLS), HttpOnly: true, SameSite: Lax
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, time.Duration(sessionTimeout)*time.Second))

	// Respond based on request type
	if strings.Contains(contentType, "application/json") {
		writeAuthJSON(w, http.StatusCreated, map[string]interface{}{
			"message": Translate(r, "success.auth.registration"),
			"user": map[string]interface{}{
				"id":       user.ID,
				"username": user.Username,
				"email":    user.Email,
				"role":     user.Role,
			},
			"redirect": "/users/dashboard",
		})
	} else {
		// Honor ?redirect= param, but never redirect to admin routes
		redirect := r.URL.Query().Get("redirect")
		if redirect == "" || strings.HasPrefix(redirect, "/server/administration") {
			redirect = "/users/dashboard"
		}
		http.Redirect(w, r, redirect, http.StatusFound)
	}
}

// HandleLogout processes logout requests
func (h *AuthHandler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, Translate(r, "errors.common.method_not_allowed"), http.StatusMethodNotAllowed)
		return
	}
	clearSiteDataOnLogout(w)
	if h.SAML != nil && h.SAML.TryStartSAMLLogout(w, r) {
		return
	}
	var oidcRedirect string
	oidcLogoutProvider := ""
	if target, provider, ok := h.oidcRPLogoutTarget(r); ok {
		oidcRedirect, oidcLogoutProvider = target, provider
	}
	// Get session from context
	session, exists := middleware.GetCurrentSession(r)
	if exists {
		sessionModel := &model.SessionModel{Store: h.DB}
		if err := sessionModel.DeleteSession(session.ID); err != nil {
			log.Printf("WARNING: logout: failed to delete user session: %v", err)
		}
	}

	// AI.md requirements: one logout endpoint ends a Server Admin session as well
	adminSessionEnded := false
	if cookie, err := r.Cookie(middleware.AdminSessionCookieName()); err == nil && cookie.Value != "" {
		adminSessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
		if err := adminSessionModel.DeleteSession(cookie.Value); err != nil {
			log.Printf("WARNING: logout: failed to delete admin session: %v", err)
		}
		http.SetCookie(w, middleware.ClearSessionCookie(r, middleware.SessionAccountAdmin))
		adminSessionEnded = true
	}

	// Clear session cookie
	http.SetCookie(w, middleware.ClearSessionCookie(r, middleware.SessionAccountUser))

	// Respond based on request type
	acceptHeader := r.Header.Get("Accept")
	if oidcLogoutProvider != "" {
		detail := "rp_initiated=false_or_endpoint_unavailable"
		if oidcRedirect != "" && !strings.Contains(acceptHeader, "application/json") {
			detail = "rp_initiated=true"
		} else if oidcRedirect != "" {
			detail = "rp_initiated_not_redirected_for_json_client"
		}
		logSecurityAudit(r, "oidc.logout", oidcLogoutProvider, detail)
	}
	if strings.Contains(acceptHeader, "application/json") {
		writeAuthJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.auth.logout")})
	} else {
		if oidcRedirect != "" {
			http.Redirect(w, r, oidcRedirect, http.StatusSeeOther)
			return
		}
		if adminSessionEnded {
			http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func (h *AuthHandler) oidcRPLogoutTarget(r *http.Request) (string, string, bool) {
	var rawToken string
	var stateValue interface{}
	var provider string
	if session, exists := middleware.GetCurrentSession(r); exists && strings.HasPrefix(session.Source, "oidc:") {
		rawToken, provider = session.ID, strings.TrimPrefix(session.Source, "oidc:")
		stateValue = session.Data["oidc_session_state"]
	}
	if cookie, err := r.Cookie(middleware.AdminSessionCookieName()); err == nil && cookie.Value != "" {
		adminSession, sessionErr := (&model.AdminSessionModel{Store: database.GetServerStore()}).GetSession(cookie.Value)
		if sessionErr == nil && strings.HasPrefix(adminSession.Source, "oidc:") {
			rawToken, provider = cookie.Value, strings.TrimPrefix(adminSession.Source, "oidc:")
			stateValue = adminSession.Data["oidc_session_state"]
		}
	}
	if rawToken == "" || provider == "" {
		return "", "", false
	}
	sealed, ok := stateValue.(string)
	if !ok {
		return "", provider, true
	}
	state, err := service.OpenOIDCSessionState(rawToken, sealed)
	if err != nil || state.Provider != provider || state.IDToken == "" {
		return "", provider, true
	}
	oidcService := h.OIDCService
	if oidcService == nil {
		oidcService = service.NewOIDCService()
	}
	providerConfig, err := oidcService.GetProviderConfig(provider)
	if err != nil || !providerConfig.RPInitiatedLogoutEnabled() {
		return "", provider, true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	redirectURL, available, err := oidcService.RPLogoutURL(ctx, provider, state.IDToken, util.BuildURL(r, "/"))
	if err != nil || !available {
		return "", provider, true
	}
	return redirectURL, provider, true
}

// GetCurrentUser returns current user info
func (h *AuthHandler) GetCurrentUser(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		RespondError(w, r, http.StatusUnauthorized, ErrUnauthorized, Translate(r, "errors.twofa.not_authenticated"))
		return
	}

	response, err := LoadCurrentUserProfile(h.DB, user.ID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.server.failed_to_load_current_user"))
		return
	}

	writeAuthJSON(w, http.StatusOK, response)
}

// UpdateProfile updates user profile (display name and phone only)
func (h *AuthHandler) UpdateProfile(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		RespondError(w, r, http.StatusUnauthorized, ErrUnauthorized, Translate(r, "errors.twofa.not_authenticated"))
		return
	}

	var req UpdateCurrentUserProfileRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		RespondError(w, r, http.StatusBadRequest, ErrBadRequest, Translate(r, "errors.invalid_request_body"))
		return
	}

	if err := UpdateCurrentUserProfile(h.DB, user.ID, &req); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.admin.admins.failed_to_update_profile"))
		return
	}

	writeAuthJSON(w, http.StatusOK, serverroute.MessageResponse{Message: Translate(r, "success.auth.profile_updated")})
}

// UpdateProfileForm saves the profile's server-rendered form and follows PRG.
func (h *AuthHandler) UpdateProfileForm(w http.ResponseWriter, r *http.Request) {
	user, ok := middleware.GetCurrentUser(r)
	if !ok {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}
	req := &UpdateCurrentUserProfileRequest{
		DisplayName: r.PostForm.Get("display_name"),
		Phone:       r.PostForm.Get("phone"),
	}
	if err := UpdateCurrentUserProfile(h.DB, user.ID, req); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
	} else {
		SetFlash(w, r, "success", "flash.settings_saved")
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

// LoadCurrentUserProfile returns the same current-user payload used by GET /api/v1/users.
func LoadCurrentUserProfile(db *database.Store, userID int64) (*CurrentUserProfileResponse, error) {
	userModel := &model.UserModel{Store: db}
	user, err := userModel.GetByID(userID)
	if err != nil {
		return nil, err
	}

	return &CurrentUserProfileResponse{
		ID:       user.ID,
		Username: user.Username,
		Email:    user.Email,
		Phone:    user.Phone,
		Role:     user.Role,
	}, nil
}

// UpdateCurrentUserProfile applies the same profile update used by PATCH /api/v1/users.
func UpdateCurrentUserProfile(db *database.Store, userID int64, req *UpdateCurrentUserProfileRequest) error {
	if req == nil {
		return fmt.Errorf("invalid request")
	}

	userModel := &model.UserModel{Store: db}
	return userModel.UpdateProfile(userID, strings.TrimSpace(req.DisplayName), strings.TrimSpace(req.Phone))
}

// Helper functions

func (h *AuthHandler) getSessionTimeout() (int, error) {
	value, exists, err := config.ReadSetting("auth.session_timeout")
	if err != nil {
		return 0, err
	}
	if !exists {
		return 0, sql.ErrNoRows
	}
	timeoutStr := fmt.Sprint(value)

	timeout, err := strconv.Atoi(timeoutStr)
	if err != nil {
		return 0, err
	}

	return timeout, nil
}

// writeAuthJSON preserves the existing error representation and uses the
// canonical success envelope for API responses.
func writeAuthJSON(w http.ResponseWriter, status int, v interface{}) {
	if status >= http.StatusOK && status < http.StatusMultipleChoices {
		writeJSON(w, status, v)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func respondWithError(w http.ResponseWriter, r *http.Request, statusCode int, message string) {
	contentType := r.Header.Get("Content-Type")
	if strings.Contains(contentType, "application/json") {
		code, messageKey := authAPIError(statusCode)
		RespondError(w, r, statusCode, code, Translate(r, messageKey))
	} else {
		// For form submissions, render inline error on same page
		// Get the current path to determine which template to render
		path := r.URL.Path

		if strings.Contains(path, "login") {
			middleware.RenderHTML(w, r, statusCode, "page/login.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title":                  "Login",
				"error":                  message,
				"registrationPublic":     isPublicRegistrationEnabled(),
				"showForgotPasswordLink": message == "Invalid credentials" && config.IsMultiUserEnabled(),
			}))
		} else if strings.Contains(path, "register") {
			middleware.RenderHTML(w, r, statusCode, "page/register.tmpl", PublicTemplateData(r, map[string]interface{}{
				"title": "Register",
				"error": message,
			}))
		} else {
			// Fallback to error page for other cases
			middleware.RenderHTML(w, r, statusCode, "page/error.tmpl", PublicTemplateData(r, map[string]interface{}{
				"error": message,
			}))
		}
	}
}

func authAPIError(status int) (string, string) {
	switch status {
	case http.StatusUnauthorized:
		return ErrUnauthorized, "errors.auth.account_unavailable"
	case http.StatusNotFound:
		return ErrNotFound, "error.not_found"
	case http.StatusServiceUnavailable:
		return ErrServiceUnavail, "errors.service_unavailable"
	case http.StatusInternalServerError:
		return ErrInternal, "errors.common.internal_error"
	default:
		return ErrBadRequest, "errors.invalid_request"
	}
}

func isPublicRegistrationEnabled() bool {
	return config.IsMultiUserEnabled() && config.IsRegistrationOpen()
}

func requiresEmailVerification() bool {
	cfg := config.GetGlobalConfig()
	if cfg == nil {
		return false
	}
	if !cfg.Users.Registration.RequireEmailVerification {
		return false
	}

	// AI.md requirements (SMTP Requirement): with no working SMTP server, email
	// functionality is completely disabled and email verification is skipped
	// entirely (addresses are auto-verified), so registration must not strand
	// a new account on a verification step that can never complete.
	smtpService := service.SharedSMTPService(database.GetServerStore())
	if err := smtpService.LoadConfig(); err != nil {
		return false
	}
	return smtpService.IsEnabled()
}

func createUserEmailVerification(userID int64, email string) (*model.UserEmailVerification, error) {
	verificationModel := &model.UserEmailVerificationModel{Store: database.GetUsersStore()}
	return verificationModel.CreateVerification(userID, email)
}
