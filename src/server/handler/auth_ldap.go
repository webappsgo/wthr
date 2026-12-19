// Package handler provides HTTP handlers for LDAP authentication per AI.md requirements.
package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// LDAPAuthHandler handles LDAP-based user authentication.
type LDAPAuthHandler struct {
	DB          *database.Store
	LDAPService *service.LDAPService
	OIDC        *OIDCAuthHandler
}

// LDAPLoginRequest is the POST body for /auth/ldap.
type LDAPLoginRequest = route.LDAPLoginRequest

// Login authenticates a user via LDAP and creates a session.
//
// @Summary LDAP login
// @Tags auth
// @Accept json
// @Produce json
// @Param body body LDAPLoginRequest true "LDAP credentials"
// @Success 200 {object} map[string]interface{}
// @Failure 400 {object} map[string]string
// @Failure 401 {object} map[string]string
// @Failure 503 {object} map[string]string
// @Router /auth/ldap [post]
func (h *LDAPAuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var req LDAPLoginRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	provider := chi.URLParam(r, "provider")
	usersDB := database.GetUsersStore()
	var candidateUserID int64
	var demotedUserID int64
	if err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE username=?`, req.Username).Scan(&candidateUserID); err == nil {
		locked, lockErr := models.AccountLocked(usersDB, models.OwnerTypeUser, candidateUserID, time.Now())
		if lockErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		if locked {
			Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			return
		}
	}
	if !h.LDAPService.Enabled() {
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, Translate(r, "errors.auth.ldap.ldap_authentication_is_not_enabled"))
		return
	}

	var email, displayName string
	var externalID string
	var providerConfig service.LDAPConfig
	var identity service.LDAPIdentity
	var err error
	if provider == "" {
		email, displayName, err = h.LDAPService.Authenticate(req.Username, req.Password)
	} else {
		var configErr error
		providerConfig, configErr = h.LDAPService.ProviderConfig(provider)
		if configErr != nil || !providerConfig.Enabled {
			Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			return
		}
		identity, err = h.LDAPService.AuthenticateProviderDetails(provider, req.Username, req.Password)
		email, displayName, externalID = identity.Email, identity.DisplayName, identity.ExternalID
	}
	if provider != "" {
		if err == nil && !models.ValidExternalIdentityID(externalID) {
			Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			return
		}
		if err == nil {
			duplicateIdentity, identityErr := (&models.AdminModel{Store: usersDB}).HasDuplicateExternalIdentity("ldap:"+provider, externalID)
			if identityErr != nil {
				InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
				return
			}
			if duplicateIdentity {
				Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
				return
			}
		}
		if samlGroupMatch(identity.Groups, providerConfig.AdminGroups) {
			if h.OIDC == nil || !h.OIDC.handleLDAPAdminIdentity(w, r, provider, providerConfig, identity) {
				Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			}
			return
		}
		transition, transitionErr := service.DemoteExternalAdmin(r.Context(), usersDB, database.GetServerStore(), "ldap:"+provider, externalID, provider, util.TrustedGetClientIP(r), r.UserAgent())
		if transitionErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		if transition.AdminFound {
			demotedUserID = transition.UserID
		}
		duplicateUserIdentity, userIdentityErr := (&models.UserModel{Store: usersDB}).HasDuplicateLDAPIdentity(provider, externalID)
		if userIdentityErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		if duplicateUserIdentity {
			Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			return
		}
	}
	if err != nil {
		if err.Error() == "invalid credentials" {
			if candidateUserID > 0 {
				if persistErr := accountLoginFailureRecorder(usersDB, models.OwnerTypeUser, candidateUserID, time.Now()); persistErr != nil {
					logLoginPersistenceFailure("record_failure", persistErr)
					InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
					return
				}
				if persistErr := accountLoginEventRecorder(usersDB, candidateUserID, "failed", time.Now()); persistErr != nil {
					logLoginPersistenceFailure("record_failure_event", persistErr)
					InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
					return
				}
			}
			Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
			return
		}
		RespondError(w, r, http.StatusServiceUnavailable, ErrServiceUnavail, Translate(r, "errors.auth.ldap.ldap_service_unavailable"))
		return
	}

	var userID int64
	if provider == "" {
		err = database.QueryRowContext(context.Background(), usersDB, database.TimeoutSimpleSelect,
			"SELECT id FROM users WHERE username = ? AND is_active = 1 AND is_banned = 0",
			req.Username,
		).Scan(&userID)
	} else {
		if demotedUserID > 0 {
			userID = demotedUserID
			err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE id=?`, userID).Scan(&userID)
		} else {
			err = database.QueryRowContext(context.Background(), usersDB, database.TimeoutSimpleSelect, `
			SELECT u.id FROM users u
			JOIN user_ldap_mappings m ON m.user_id = u.id
			WHERE m.ldap_server = ? AND m.ldap_uid = ? AND u.is_active = 1 AND u.is_banned = 0
		`, provider, externalID).Scan(&userID)
			if err == sql.ErrNoRows {
				err = database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT id FROM users WHERE source=? AND external_id=?`, "ldap:"+provider, externalID).Scan(&userID)
			}
		}
	}

	if err == sql.ErrNoRows {
		if provider != "" {
			cfg, cfgErr := h.LDAPService.ProviderConfig(provider)
			if cfgErr != nil || !cfg.AutoRegister || h.OIDC == nil {
				Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
				return
			}
			candidate := email
			if candidate == "" {
				candidate = req.Username
			}
			if demotedUserID == 0 {
				var adminUsername string
				if database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT username FROM admins WHERE source=? AND external_id=?`, "ldap:"+provider, externalID).Scan(&adminUsername) == nil {
					candidate = adminUsername
				}
			}
			pendingToken, tokenErr := models.GenerateSecureToken(32)
			if tokenErr != nil {
				InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
				return
			}
			apiRequestID := ""
			if strings.HasPrefix(r.URL.Path, "/api/") {
				apiRequestID, tokenErr = models.GenerateSecureToken(32)
				if tokenErr == nil {
					state, stateErr := models.GenerateSecureToken(32)
					if stateErr != nil {
						tokenErr = stateErr
					} else {
						tokenErr = h.OIDC.storeOIDCAPIRequest(apiRequestID, provider, state, "", "", time.Now().Add(5*time.Minute))
					}
				}
				if tokenErr != nil {
					InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
					return
				}
			}
			h.OIDC.pendingMu.Lock()
			if h.OIDC.pending == nil {
				h.OIDC.pending = make(map[string]pendingOIDCIdentity)
			}
			pendingExpiry := time.Now().Add(10 * time.Minute)
			if apiRequestID != "" {
				pendingExpiry = time.Now().Add(5 * time.Minute)
			}
			h.OIDC.pending[pendingToken] = pendingOIDCIdentity{provider: provider, identityKind: "ldap", externalID: externalID, ldapDN: identity.DN, issuer: provider, claims: service.OIDCClaims{Sub: externalID, Email: email, Name: displayName, PreferredUsername: candidate}, expires: pendingExpiry, groups: append([]string(nil), identity.Groups...), apiRequestID: apiRequestID, usernameMode: providerConfig.UsernameResolution.Mode, allowCustomUsername: oidcAllowsLDAPCustomUsername(providerConfig), role: service.MapExternalRole(identity.Groups, providerConfig.RoleMapping)}
			h.OIDC.pendingMu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: oidcPendingCookie, Value: pendingToken, Path: "/server/auth/external/username", MaxAge: 600, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteLaxMode})
			if apiRequestID != "" {
				redirect := util.BuildURL(r, "/server/auth/external/username") + "?request_id=" + apiRequestID
				writeJSON(w, http.StatusAccepted, map[string]interface{}{"status": "username_required", "request_id": apiRequestID, "redirect_url": redirect})
				return
			}
			http.Redirect(w, r, "/server/auth/external/username", http.StatusSeeOther)
			return
		}
		if email == "" {
			email = req.Username + "@ldap.local"
		}
		if displayName == "" {
			displayName = req.Username
		}
		randToken, tokenErr := models.GenerateSecureToken(32)
		if tokenErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
			return
		}
		pwHash, hashErr := models.HashPassword(randToken)
		if hashErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
			return
		}
		// created_at/updated_at are bound as canonical UTC text rather than
		// produced by SQL's CURRENT_TIMESTAMP, which yields a different type and
		// zone on PostgreSQL, MySQL and SQL Server than it does on SQLite.
		now := dbtime.FormatSQLTimestamp(time.Now())
		role, roleErr := models.ConfiguredDefaultRole()
		if roleErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
			return
		}
		roleID, roleErr := (&models.RoleModel{Store: usersDB}).IDByName(role)
		if roleErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
			return
		}
		result, insertErr := database.ExecContext(context.Background(), usersDB, database.TimeoutWrite, `
			INSERT INTO users (username, email, display_name, password_hash, role, role_id, is_active, email_verified, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, 1, 1, ?, ?)
		`, req.Username, email, displayName, pwHash, role, roleID, now, now)
		if insertErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_account"))
			return
		}
		userID, _ = result.LastInsertId()
	} else if err != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
		return
	}
	var active, banned bool
	if err := database.QueryRowContext(r.Context(), usersDB, database.TimeoutSimpleSelect, `SELECT is_active,is_banned FROM users WHERE id=?`, userID).Scan(&active, &banned); err != nil || !active || banned {
		Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
		return
	}
	if provider != "" {
		groupsJSON, _ := json.Marshal(identity.Groups)
		now := dbtime.FormatSQLTimestamp(time.Now())
		if _, syncErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite, `UPDATE user_ldap_mappings SET groups=?,updated_at=?,last_sync_at=? WHERE user_id=? AND ldap_server=? AND ldap_uid=?`, string(groupsJSON), now, now, userID, provider, externalID); syncErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		if _, syncErr := database.ExecContext(r.Context(), usersDB, database.TimeoutWrite,
			`UPDATE users SET source=?,external_id=?,groups=?,last_sync=?,updated_at=? WHERE id=?`,
			"ldap:"+provider, externalID, string(groupsJSON), now, now, userID); syncErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		if roleErr := updateExternalUserRole(r.Context(), usersDB, userID, service.MapExternalRole(identity.Groups, providerConfig.RoleMapping)); roleErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
	}
	locked, lockErr := models.AccountLocked(usersDB, models.OwnerTypeUser, userID, time.Now())
	if lockErr != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
		return
	}
	if locked {
		Unauthorized(w, r, Translate(r, "errors.auth.ldap.invalid_credentials"))
		return
	}
	if provider != "" && strings.HasPrefix(r.URL.Path, "/api/") {
		sessionToken, requires2FA, sessionErr := createLDAPAPIAuthSession(usersDB, userID, util.TrustedGetClientIP(r), r.UserAgent(), "ldap:"+provider)
		if sessionErr != nil {
			InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
			return
		}
		if requires2FA {
			writeJSON(w, http.StatusAccepted, route.LDAPLoginResponse{RequiresTwoFA: true, PartialToken: sessionToken, ExpiresIn: authPendingSessionTTLSeconds})
			return
		}
		if persistErr := persistLoginSuccess(usersDB, userID); persistErr != nil {
			logLoginPersistenceFailure("record_success", persistErr)
			InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
			return
		}
		writeJSON(w, http.StatusOK, route.LDAPLoginResponse{TokenType: "Bearer", SessionToken: sessionToken, ExpiresIn: authSessionTTLSeconds})
		return
	}

	sessionModel := &models.UserSessionModel{Store: usersDB}
	sessionSource := "local"
	if provider != "" {
		sessionSource = "ldap:" + provider
	}
	session, sessionErr := sessionModel.CreateSessionWithSource(userID, util.TrustedGetClientIP(r), r.UserAgent(), middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge, sessionSource)
	if sessionErr != nil {
		InternalError(w, r, Translate(r, "errors.auth.ldap.failed_to_create_session"))
		return
	}
	if persistErr := persistLoginSuccess(usersDB, userID); persistErr != nil {
		_ = (&models.UserSessionModel{Store: usersDB}).DeleteSession(session.SessionID)
		logLoginPersistenceFailure("record_success", persistErr)
		InternalError(w, r, Translate(r, "errors.auth.ldap.database_error"))
		return
	}

	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.SessionID, middleware.SessionSettingsFor(middleware.SessionAccountUser).MaxAge))
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}

func oidcAllowsLDAPCustomUsername(cfg service.LDAPConfig) bool {
	if cfg.UsernameResolution.AllowCustomOnFirstLogin == nil {
		return true
	}
	return *cfg.UsernameResolution.AllowCustomOnFirstLogin
}

func createLDAPAPIAuthSession(db *database.Store, userID int64, clientIP, userAgent, source string) (string, bool, error) {
	var twoFactorEnabled bool
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		"SELECT CASE WHEN EXISTS (SELECT 1 FROM totp_secrets WHERE user_type = 'user' AND user_id = ? AND state = 'active') THEN 1 ELSE 0 END", userID).Scan(&twoFactorEnabled); err != nil {
		return "", false, err
	}
	if twoFactorEnabled {
		pending, err := createPendingTwoFactorSession(db, userID, source)
		if err != nil {
			return "", true, err
		}
		return pending.ID, true, nil
	}
	model := &models.SessionModel{Store: db}
	session, err := model.CreateSessionWithSource(userID, authSessionTTLSeconds, source)
	if err != nil {
		return "", false, err
	}
	return session.ID, false, nil
}
