// Package handler provides auth API handlers per AI.md requirements
package handler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/common/i18n"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	serverroute "github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

// AuthAPIHandler handles auth API endpoints per AI.md requirements
type AuthAPIHandler struct {
	DB *database.Store
}

// NewAuthAPIHandler creates a new auth API handler
func NewAuthAPIHandler(db *database.Store) *AuthAPIHandler {
	return &AuthAPIHandler{DB: db}
}

// APILoginRequest represents login API request per AI.md requirements
type APILoginRequest = serverroute.APILoginRequest

// APIRegisterRequest represents registration API request per AI.md requirements
type APIRegisterRequest = serverroute.APIRegisterRequest

type API2FARequest = serverroute.API2FARequest

type APIRecoveryUseRequest struct {
	PartialToken string `json:"partial_token" binding:"required"`
	RecoveryKey  string `json:"recovery_key" binding:"required"`
}

type APIVerifyEmailRequest struct {
	Token string `json:"token" binding:"required"`
}

type APIPasswordForgotRequest = serverroute.APIPasswordForgotRequest
type AuthEmailRequest = serverroute.AuthEmailRequest
type APIPasswordResetRequest = serverroute.APIPasswordResetRequest
type APIPasswordResetContext = serverroute.APIPasswordResetContext

type UserInviteValidationResponse = serverroute.UserInviteValidationResponse
type ServerInviteValidationResponse = serverroute.ServerInviteValidationResponse
type UserInviteCompletionResponse = serverroute.UserInviteCompletionResponse
type ServerInviteCompletionResponse = serverroute.ServerInviteCompletionResponse

type userInviteCompletion struct {
	Response *UserInviteCompletionResponse
	Verify   *models.UserEmailVerification
}

type AuthUserSummary = serverroute.AuthUserSummary
type AuthLoginResponse = serverroute.AuthLoginResponse
type AuthRegisterResponse = serverroute.AuthRegisterResponse

const (
	authSessionTTLSeconds        = 30 * 24 * 60 * 60
	authPendingSessionTTLSeconds = 5 * 60
	authPendingStageTwoFactor    = "pending_2fa"
)

var (
	accountLoginFailureRecorder = models.RecordAccountLoginFailure
	accountLoginFailureClearer  = models.ClearAccountLoginFailures
	partialSessionTTLWarning    sync.Once
)

func persistLoginFailure(db *database.Store, userID int64) error {
	return accountLoginFailureRecorder(db, models.OwnerTypeUser, userID, time.Now())
}

func persistLoginSuccess(db *database.Store, userID int64) error {
	return accountLoginFailureClearer(db, models.OwnerTypeUser, userID, time.Now())
}

func persistAdminLoginFailure(db *database.Store, identifier string) error {
	var adminID int64
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT id FROM admins WHERE username = ? OR email = ? LIMIT 1`, identifier, identifier,
	).Scan(&adminID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	return models.RecordAccountLoginFailure(db, models.OwnerTypeAdmin, adminID, time.Now())
}

func accountLockedForIP(db *database.Store, ownerType string, ownerID int64, clientIP string, now time.Time) (bool, error) {
	if config.IsIPAllowlisted(clientIP) {
		return false, nil
	}
	return models.AccountLocked(db, ownerType, ownerID, now)
}

func logLoginPersistenceFailure(action string, err error) {
	if err != nil {
		log.Printf("authentication persistence failed action=%s: %v", action, err)
	}
}

func buildAuthUserSummary(user *models.User) *AuthUserSummary {
	return &AuthUserSummary{
		ID:       user.ID,
		Username: user.Username,
		Email:    util.MaskEmail(user.Email),
		Role:     user.Role,
	}
}

func validateAuthUser(user *models.User) error {
	if !user.IsActive {
		return fmt.Errorf("account is disabled")
	}
	if user.IsBanned {
		return fmt.Errorf("account is suspended")
	}
	if requiresEmailVerification() && !user.EmailVerified {
		return fmt.Errorf("invalid credentials")
	}
	return nil
}

func createFullAuthSession(db *database.Store, user *models.User, clientIP string, source ...string) (*AuthLoginResponse, error) {
	passwordChangeRequired, err := models.PasswordChangeRequired(db, "user", user.ID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("check password lifecycle: %w", err)
	}
	sessionModel := &models.SessionModel{Store: db}
	loginSource := "local"
	if len(source) > 0 && source[0] != "" {
		loginSource = source[0]
	}
	session, err := sessionModel.CreateUserLoginSession(user.ID, authSessionTTLSeconds, loginSource, clientIP)
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	response := &AuthLoginResponse{
		Token:     session.ID,
		User:      buildAuthUserSummary(user),
		ExpiresAt: &session.ExpiresAt,
	}
	if passwordChangeRequired {
		response.PasswordChangeRequired = true
		response.Redirect = "/server/auth/password/change-required"
	}
	return response, nil
}

func createFullAPIAuthToken(db *database.Store, user *models.User, clientIP string) (*AuthLoginResponse, error) {
	passwordChangeRequired, err := models.PasswordChangeRequired(db, "user", user.ID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("check password lifecycle: %w", err)
	}
	token, err := (&models.TokenModelV2{Store: db}).CreateUserLoginToken(user.ID, clientIP, 24*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("failed to create login token: %w", err)
	}
	response := &AuthLoginResponse{Token: token.Token, LoginTokenID: token.ID, User: buildAuthUserSummary(user), ExpiresAt: token.ExpiresAt}
	if passwordChangeRequired {
		response.PasswordChangeRequired = true
		response.Redirect = "/server/auth/password/change-required"
	}
	return response, nil
}

func createFullAPIAdminToken(db *database.Store, admin *models.Admin, clientIP string) (*AuthLoginResponse, error) {
	passwordChangeRequired, err := models.PasswordChangeRequired(db, models.OwnerTypeAdmin, admin.ID, time.Now().UTC())
	if err != nil {
		return nil, fmt.Errorf("check password lifecycle: %w", err)
	}
	token, err := (&models.TokenModelV2{Store: db}).CreateAdminLoginToken(admin.ID, clientIP, 24*time.Hour)
	if err != nil {
		return nil, fmt.Errorf("failed to create login token: %w", err)
	}
	response := &AuthLoginResponse{
		Token: token.Token, LoginTokenID: token.ID, ExpiresAt: token.ExpiresAt,
		User: &AuthUserSummary{ID: admin.ID, Username: admin.Username, Email: admin.Email, Role: "server_admin"},
	}
	if passwordChangeRequired {
		response.PasswordChangeRequired = true
		response.Redirect = "/server/auth/password/change-required"
	}
	return response, nil
}

func createFullAdminSession(usersDB, sessionsDB *database.Store, adminID int64, clientIP, userAgent string, duration time.Duration, source, authMethod string) (*models.AdminSession, error) {
	if err := models.PrepareAdminLogin(usersDB, adminID, time.Now().UTC()); err != nil {
		return nil, fmt.Errorf("failed to commit admin login state: %w", err)
	}
	sessions := &models.AdminSessionModel{Store: sessionsDB}
	return sessions.CreateSessionWithAuthMethod(adminID, clientIP, userAgent, duration, source, authMethod)
}

func loginAPIAdmin(db *database.Store, admin *models.Admin, clientIP string) (*AuthLoginResponse, error) {
	recoveryPending, recoveryErr := middleware.PrimaryAdminRecoveryPending(db, admin.ID)
	if recoveryErr != nil {
		return nil, fmt.Errorf("authentication unavailable")
	}
	if recoveryPending {
		return nil, fmt.Errorf("invalid credentials")
	}
	if !config.IsIPAllowlisted(clientIP) {
		if locked, err := models.AccountLocked(db, models.OwnerTypeAdmin, admin.ID, time.Now()); err != nil {
			return nil, fmt.Errorf("failed to check account lockout: %w", err)
		} else if locked {
			return nil, fmt.Errorf("invalid credentials")
		}
	}
	hasPasskeys, err := AdminHasPasskeys(db, admin.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load passkey status: %w", err)
	}
	totpStatus, err := models.AdminTOTPStatusFor(db, admin.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load admin MFA status: %w", err)
	}
	if hasPasskeys || totpStatus.Enabled {
		partial, err := createAPIPartialSession(db, models.OwnerTypeAdmin, admin.ID, "local")
		if err != nil {
			return nil, fmt.Errorf("failed to create pending session: %w", err)
		}
		if hasPasskeys {
			registerAdminPendingSession(partial.Token, admin.ID, clientIP, "", "password", true)
		}
		return &AuthLoginResponse{RequiresTwoFactor: true, PartialToken: partial.Token}, nil
	}
	return createFullAPIAdminToken(db, admin, clientIP)
}

// requestUsesHTTPS reports whether the request reached the server over TLS.
// X-Forwarded-Proto is honored only from a trusted proxy (AI.md requirements),
// so an attacker reaching the binary directly cannot influence cookie flags.
func requestUsesHTTPS(r *http.Request) bool {
	return util.TrustedIsHTTPS(r)
}

func setUserSessionCookie(w http.ResponseWriter, r *http.Request, token string, expiresAt time.Time) {
	maxAge := int(time.Until(expiresAt).Seconds())
	if maxAge < 0 {
		maxAge = 0
	}

	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, token, time.Duration(maxAge)*time.Second))
}

func userHasPasskeys(db *database.Store, userID int64) (bool, error) {
	passkeyModel := &models.UserPasskeyModel{Store: db}
	return passkeyModel.HasPasskeys(userID)
}

func createPendingTwoFactorSession(db *database.Store, userID int64, source ...string) (*models.Session, error) {
	return createPendingTwoFactorSessionWithTTL(db, userID, authPendingSessionTTLSeconds, source...)
}

func createPendingTwoFactorSessionWithTTL(db *database.Store, userID int64, ttl int, source ...string) (*models.Session, error) {
	sessionModel := &models.SessionModel{Store: db}
	loginSource := "local"
	if len(source) > 0 && source[0] != "" {
		loginSource = source[0]
	}
	session, err := sessionModel.CreateSessionWithSource(userID, ttl, loginSource)
	if err != nil {
		return nil, fmt.Errorf("failed to create pending session: %w", err)
	}

	pendingData := map[string]interface{}{
		"auth_stage":        authPendingStageTwoFactor,
		"requires_2fa":      true,
		"temporary_session": true,
	}
	if len(source) > 0 && source[0] != "" {
		pendingData["session_source"] = source[0]
	}
	if err := sessionModel.UpdateData(session.ID, pendingData); err != nil {
		if cleanupErr := sessionModel.DeleteSession(session.ID); cleanupErr != nil {
			logLoginPersistenceFailure("delete_incomplete_pending_session", cleanupErr)
		}
		return nil, fmt.Errorf("failed to store pending session: %w", err)
	}

	session.Data = pendingData
	return session, nil
}

func createAPIPartialSession(db *database.Store, ownerType string, ownerID int64, source string) (*models.PartialSession, error) {
	return (&models.PartialSessionModel{Store: db}).Create(ownerType, ownerID, apiPartialSessionTTL(), source)
}

func apiPartialSessionTTL() time.Duration {
	const fallback = 5 * time.Minute
	value, exists, err := config.ReadSetting("user.auth.partial_session_ttl")
	if err != nil || !exists {
		return fallback
	}
	text, ok := value.(string)
	if !ok {
		partialSessionTTLWarning.Do(func() { log.Printf("WARN: invalid user.auth.partial_session_ttl; using 5m") })
		return fallback
	}
	ttl, err := time.ParseDuration(strings.TrimSpace(text))
	if err != nil || ttl < time.Minute || ttl > 15*time.Minute {
		partialSessionTTLWarning.Do(func() { log.Printf("WARN: invalid user.auth.partial_session_ttl; using 5m") })
		return fallback
	}
	return ttl
}

func loadPendingTwoFactorSession(db *database.Store, sessionToken string) (*models.Session, error) {
	sessionModel := &models.SessionModel{Store: db}
	session, err := sessionModel.GetByID(strings.TrimSpace(sessionToken))
	if err != nil {
		partial, partialErr := (&models.PartialSessionModel{Store: db}).Get(strings.TrimSpace(sessionToken))
		if partialErr != nil || partial.OwnerType != models.OwnerTypeUser {
			return nil, fmt.Errorf("invalid session token")
		}
		session = &models.Session{
			ID:        sessionToken,
			UserID:    int(partial.OwnerID),
			Source:    partial.Source,
			CreatedAt: partial.CreatedAt,
			ExpiresAt: partial.ExpiresAt,
			Data: map[string]interface{}{
				"auth_stage":        authPendingStageTwoFactor,
				"requires_2fa":      true,
				"temporary_session": true,
				"session_source":    partial.Source,
				"partial_session":   true,
			},
		}
	}
	if session.Data == nil {
		return nil, fmt.Errorf("invalid session token")
	}

	authStage, _ := session.Data["auth_stage"].(string)
	requiresTwoFactor, _ := session.Data["requires_2fa"].(bool)
	if authStage != authPendingStageTwoFactor || !requiresTwoFactor {
		return nil, fmt.Errorf("invalid session token")
	}

	return session, nil
}

func consumePendingTwoFactorSession(db *database.Store, session *models.Session) error {
	if session == nil {
		return fmt.Errorf("invalid session token")
	}
	if partial, _ := session.Data["partial_session"].(bool); partial {
		_, err := (&models.PartialSessionModel{Store: db}).Consume(session.ID)
		return err
	}
	return (&models.SessionModel{Store: db}).DeleteSession(session.ID)
}

func LoginAPIUser(db *database.Store, req *APILoginRequest, clientIP string) (*AuthLoginResponse, error) {
	req.Identifier = strings.TrimSpace(req.Identifier)

	if req.Password != strings.TrimSpace(req.Password) {
		return nil, fmt.Errorf("password cannot start or end with whitespace")
	}

	admin, adminErr := (&models.AdminModel{Store: db}).VerifyCredentials(req.Identifier, req.Password)
	if adminErr == nil && admin != nil {
		models.VerifyDummyPassword(req.Password)
		return loginAPIAdmin(db, admin, clientIP)
	}
	if adminErr != nil && adminErr.Error() != "invalid credentials" {
		return nil, adminErr
	}
	if adminErr != nil && !config.IsIPAllowlisted(clientIP) {
		if err := persistAdminLoginFailure(db, req.Identifier); err != nil {
			return nil, fmt.Errorf("failed to record authentication failure")
		}
	}

	userModel := &models.UserModel{Store: db}
	user, err := userModel.GetByIdentifier(req.Identifier)
	if err != nil {
		models.VerifyDummyPassword(req.Password)
		return nil, fmt.Errorf("invalid credentials")
	}
	if !config.IsIPAllowlisted(clientIP) {
		locked, lockErr := models.AccountLocked(db, models.OwnerTypeUser, user.ID, time.Now())
		if lockErr != nil {
			return nil, fmt.Errorf("failed to check account lockout")
		}
		if locked {
			models.VerifyDummyPassword(req.Password)
			return nil, fmt.Errorf("invalid credentials")
		}
	}

	if !userModel.CheckPassword(user, req.Password) {
		if !config.IsIPAllowlisted(clientIP) {
			if lockErr := persistLoginFailure(db, user.ID); lockErr != nil {
				logLoginPersistenceFailure("record_failure", lockErr)
				return nil, fmt.Errorf("failed to record authentication failure")
			}
		}
		return nil, fmt.Errorf("invalid credentials")
	}
	if err := validateAuthUser(user); err != nil {
		return nil, err
	}

	hasPasskeys, err := userHasPasskeys(db, user.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load passkey status: %w", err)
	}

	if user.TwoFactorEnabled || hasPasskeys {
		if req.RecoveryKey != "" {
			return loginWithRecoveryKey(db, user, req.RecoveryKey, clientIP)
		}
		if req.TwoFactorCode != "" {
			if !user.TwoFactorEnabled {
				return nil, fmt.Errorf("invalid two-factor code")
			}
			return loginWithTwoFactorCode(db, user, req.TwoFactorCode, clientIP)
		}

		pendingSession, err := createAPIPartialSession(db, models.OwnerTypeUser, user.ID, "local")
		if err != nil {
			return nil, fmt.Errorf("failed to create pending session: %w", err)
		}

		return &AuthLoginResponse{RequiresTwoFactor: true, PartialToken: pendingSession.Token}, nil
	}

	response, err := createFullAPIAuthToken(db, user, clientIP)
	if err != nil {
		return nil, err
	}
	return response, nil
}

func loginWithTwoFactorCode(db *database.Store, user *models.User, code string, clientIP string, source ...string) (*AuthLoginResponse, error) {
	secret, err := models.DecryptTwoFactorSecret(user.TwoFactorSecret)
	if err != nil {
		return nil, fmt.Errorf("invalid two-factor code")
	}

	verified, err := util.VerifyTOTP(secret, code)
	if err != nil || !verified {
		if !config.IsIPAllowlisted(clientIP) {
			if persistErr := persistLoginFailure(db, user.ID); persistErr != nil {
				logLoginPersistenceFailure("record_failure", persistErr)
				return nil, fmt.Errorf("failed to record authentication failure")
			}
		}
		return nil, fmt.Errorf("invalid two-factor code")
	}

	response, err := createFullAPIAuthToken(db, user, clientIP)
	if err != nil {
		return nil, err
	}

	return response, nil
}

func loginWithRecoveryKey(db *database.Store, user *models.User, recoveryKey string, clientIP string, source ...string) (*AuthLoginResponse, error) {
	recoveryKeyModel := &models.RecoveryKeyModel{Store: db}
	verified, err := recoveryKeyModel.VerifyAndUseRecoveryKey(int(user.ID), recoveryKey)
	if err != nil || !verified {
		if !config.IsIPAllowlisted(clientIP) {
			if persistErr := persistLoginFailure(db, user.ID); persistErr != nil {
				logLoginPersistenceFailure("record_failure", persistErr)
				return nil, fmt.Errorf("failed to record authentication failure")
			}
		}
		return nil, fmt.Errorf("invalid recovery key")
	}

	response, err := createFullAPIAuthToken(db, user, clientIP)
	if err != nil {
		return nil, err
	}

	remainingKeys, err := recoveryKeyModel.GetUnusedKeysCount(int(user.ID))
	if err != nil {
		if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); revokeErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to load remaining recovery keys: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
		}
		return nil, fmt.Errorf("failed to load remaining recovery keys: %w", err)
	}
	response.RemainingKeys = &remainingKeys

	return response, nil
}

func CompleteAPIUserTwoFactor(db *database.Store, req *API2FARequest, clientIP string) (*AuthLoginResponse, error) {
	if pendingAdmin, err := LoadAdminPendingSession(req.PartialToken); err == nil {
		_, allowed := adminMFASettings()
		if !allowed["totp"] {
			return nil, fmt.Errorf("two-factor method is not allowed")
		}
		verified, verifyErr := models.VerifyAdminTOTP(db, pendingAdmin.AdminID, req.TwoFactorCode, false)
		if verifyErr != nil || !verified {
			if !config.IsIPAllowlisted(clientIP) {
				if persistErr := models.RecordAccountLoginFailure(db, models.OwnerTypeAdmin, pendingAdmin.AdminID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_admin_two_factor_failure", persistErr)
					return nil, fmt.Errorf("failed to record authentication failure")
				}
			}
			return nil, fmt.Errorf("invalid two-factor code")
		}
		admin, err := (&models.AdminModel{Store: db}).GetByID(pendingAdmin.AdminID)
		if err != nil || admin == nil || !admin.IsActive {
			return nil, fmt.Errorf("invalid session token")
		}
		response, err := createFullAPIAdminToken(db, admin, clientIP)
		if err != nil {
			return nil, err
		}
		if err := ConsumeAdminPendingSession(req.PartialToken, db); err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to consume partial session: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to consume partial session: %w", err)
		}
		return response, nil
	}
	if partial, err := (&models.PartialSessionModel{Store: db}).Get(req.PartialToken); err == nil && partial.OwnerType == models.OwnerTypeAdmin {
		_, allowed := adminMFASettings()
		if !allowed["totp"] {
			return nil, fmt.Errorf("two-factor method is not allowed")
		}
		verified, verifyErr := models.VerifyAdminTOTP(db, partial.OwnerID, req.TwoFactorCode, false)
		if verifyErr != nil || !verified {
			if !config.IsIPAllowlisted(clientIP) {
				if persistErr := models.RecordAccountLoginFailure(db, models.OwnerTypeAdmin, partial.OwnerID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_admin_two_factor_failure", persistErr)
					return nil, fmt.Errorf("failed to record authentication failure")
				}
			}
			return nil, fmt.Errorf("invalid two-factor code")
		}
		admin, err := (&models.AdminModel{Store: db}).GetByID(partial.OwnerID)
		if err != nil || admin == nil || !admin.IsActive {
			return nil, fmt.Errorf("invalid session token")
		}
		response, err := createFullAPIAdminToken(db, admin, clientIP)
		if err != nil {
			return nil, err
		}
		if _, err := (&models.PartialSessionModel{Store: db}).Consume(req.PartialToken); err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to consume partial session: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to consume partial session: %w", err)
		}
		return response, nil
	}
	pendingSession, err := loadPendingTwoFactorSession(db, req.PartialToken)
	if err != nil {
		return nil, err
	}

	userModel := &models.UserModel{Store: db}
	user, err := userModel.GetByID(int64(pendingSession.UserID))
	if err != nil {
		return nil, fmt.Errorf("invalid session token")
	}

	if err := validateAuthUser(user); err != nil {
		return nil, err
	}

	source, _ := pendingSession.Data["session_source"].(string)
	response, err := loginWithTwoFactorCode(db, user, req.TwoFactorCode, clientIP, source)
	if err != nil {
		return nil, err
	}
	if err := attachSAMLMappingAfterTwoFactor(db, pendingSession, response.Token); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to complete SAML session mapping: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to complete SAML session mapping: %w", err)
	}

	if err := consumePendingTwoFactorSession(db, pendingSession); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume pending authentication session: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to consume pending authentication session: %w", err)
	}

	return response, nil
}

func UseAPIUserRecoveryKey(db *database.Store, req *APIRecoveryUseRequest, clientIP string) (*AuthLoginResponse, error) {
	if pendingAdmin, err := LoadAdminPendingSession(req.PartialToken); err == nil {
		verified, verifyErr := models.VerifyAdminTOTP(db, pendingAdmin.AdminID, req.RecoveryKey, true)
		if verifyErr != nil || !verified {
			if !config.IsIPAllowlisted(clientIP) {
				if persistErr := models.RecordAccountLoginFailure(db, models.OwnerTypeAdmin, pendingAdmin.AdminID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_admin_recovery_failure", persistErr)
					return nil, fmt.Errorf("failed to record authentication failure")
				}
			}
			return nil, fmt.Errorf("invalid recovery key")
		}
		admin, err := (&models.AdminModel{Store: db}).GetByID(pendingAdmin.AdminID)
		if err != nil || admin == nil || !admin.IsActive {
			return nil, fmt.Errorf("invalid session token")
		}
		response, err := createFullAPIAdminToken(db, admin, clientIP)
		if err != nil {
			return nil, err
		}
		if err := ConsumeAdminPendingSession(req.PartialToken, db); err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to consume partial session: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to consume partial session: %w", err)
		}
		remaining, err := (&models.RecoveryKeyModel{Store: db}).GetUnusedKeysCountForOwner(models.OwnerTypeAdmin, int(admin.ID))
		if err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to load remaining recovery keys: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to load remaining recovery keys: %w", err)
		}
		response.RemainingKeys = &remaining
		return response, nil
	}
	if partial, err := (&models.PartialSessionModel{Store: db}).Get(req.PartialToken); err == nil && partial.OwnerType == models.OwnerTypeAdmin {
		verified, verifyErr := models.VerifyAdminTOTP(db, partial.OwnerID, req.RecoveryKey, true)
		if verifyErr != nil || !verified {
			if !config.IsIPAllowlisted(clientIP) {
				if persistErr := models.RecordAccountLoginFailure(db, models.OwnerTypeAdmin, partial.OwnerID, time.Now().UTC()); persistErr != nil {
					logLoginPersistenceFailure("record_admin_recovery_failure", persistErr)
					return nil, fmt.Errorf("failed to record authentication failure")
				}
			}
			return nil, fmt.Errorf("invalid recovery key")
		}
		admin, err := (&models.AdminModel{Store: db}).GetByID(partial.OwnerID)
		if err != nil || admin == nil || !admin.IsActive {
			return nil, fmt.Errorf("invalid session token")
		}
		response, err := createFullAPIAdminToken(db, admin, clientIP)
		if err != nil {
			return nil, err
		}
		if _, err := (&models.PartialSessionModel{Store: db}).Consume(req.PartialToken); err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to consume partial session: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to consume partial session: %w", err)
		}
		remaining, err := (&models.RecoveryKeyModel{Store: db}).GetUnusedKeysCountForOwner(models.OwnerTypeAdmin, int(admin.ID))
		if err != nil {
			if revokeErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeAdmin, admin.ID); revokeErr != nil {
				return nil, errors.Join(fmt.Errorf("failed to load remaining recovery keys: %w", err), fmt.Errorf("failed to revoke login token: %w", revokeErr))
			}
			return nil, fmt.Errorf("failed to load remaining recovery keys: %w", err)
		}
		response.RemainingKeys = &remaining
		return response, nil
	}
	pendingSession, err := loadPendingTwoFactorSession(db, req.PartialToken)
	if err != nil {
		return nil, err
	}

	userModel := &models.UserModel{Store: db}
	user, err := userModel.GetByID(int64(pendingSession.UserID))
	if err != nil {
		return nil, fmt.Errorf("invalid session token")
	}

	if err := validateAuthUser(user); err != nil {
		return nil, err
	}

	source, _ := pendingSession.Data["session_source"].(string)
	response, err := loginWithRecoveryKey(db, user, req.RecoveryKey, clientIP, source)
	if err != nil {
		return nil, err
	}
	if err := attachSAMLMappingAfterTwoFactor(db, pendingSession, response.Token); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to complete SAML session mapping: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to complete SAML session mapping: %w", err)
	}

	if err := consumePendingTwoFactorSession(db, pendingSession); err != nil {
		if rollbackErr := (&models.TokenModelV2{Store: db}).DeleteToken(response.LoginTokenID, models.OwnerTypeUser, user.ID); rollbackErr != nil {
			return nil, errors.Join(fmt.Errorf("failed to consume pending authentication session: %w", err), fmt.Errorf("failed to revoke new session: %w", rollbackErr))
		}
		return nil, fmt.Errorf("failed to consume pending authentication session: %w", err)
	}

	return response, nil
}

func RegisterAPIUser(db *database.Store, req *APIRegisterRequest, request ...*http.Request) (*AuthRegisterResponse, error) {
	if !config.IsMultiUserEnabled() {
		return nil, fmt.Errorf("registration is not available")
	}
	if !config.IsRegistrationOpen() {
		return nil, fmt.Errorf("public registration is not available")
	}

	req.Username = strings.TrimSpace(req.Username)
	req.Email = strings.TrimSpace(req.Email)

	// Normalize username first (per AI.md requirements: validation accepts lowercase only)
	username := util.NormalizeUsername(req.Username)

	if err := util.ValidateUsername(username); err != nil {
		return nil, err
	}
	if err := util.ValidateEmail(req.Email); err != nil {
		return nil, err
	}
	if !config.IsRegistrationEmailDomainAllowed(req.Email) {
		return nil, fmt.Errorf("registration email domain is not allowed")
	}
	if len(req.Password) < 8 {
		return nil, fmt.Errorf("password must be at least 8 characters")
	}
	verificationRequired := requiresEmailVerification()
	if verificationRequired {
		if len(request) == 0 || request[0] == nil {
			return nil, fmt.Errorf("PUBLIC_ORIGIN_REQUIRED")
		}
		if _, ok := util.BuildAbsoluteURL(request[0], ""); !ok {
			return nil, fmt.Errorf("PUBLIC_ORIGIN_REQUIRED")
		}
	}

	userModel := &models.UserModel{Store: db}
	user, err := userModel.CreateUserAccount(username, req.Email, req.Password)
	if err != nil {
		if isDuplicateAccountError(err) {
			if verificationRequired {
				return &AuthRegisterResponse{Status: "pending_verification"}, nil
			}
			return nil, fmt.Errorf("username or email already exists")
		}
		return nil, fmt.Errorf("failed to create account")
	}

	if err := setUserRegistrationEmailState(db, user.ID, !verificationRequired); err != nil {
		return nil, fmt.Errorf("failed to update registration state")
	}
	if verificationRequired {
		verification, err := createUserEmailVerification(user.ID, user.Email)
		if err != nil {
			return nil, fmt.Errorf("failed to start email verification")
		}
		if len(request) > 0 && request[0] != nil {
			if err := sendUserEmailVerification(request[0], user.Email, verification); err != nil {
				return nil, fmt.Errorf("failed to send email verification")
			}
		}
		return &AuthRegisterResponse{Status: "pending_verification"}, nil
	}
	return &AuthRegisterResponse{Status: "active"}, nil
}

func isDuplicateAccountError(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "unique constraint failed") ||
		strings.Contains(message, "duplicate key") ||
		strings.Contains(message, "duplicate entry") ||
		strings.Contains(message, "unique violation")
}

func LogoutCurrentUserSession(db *database.Store, session *models.Session) error {
	if session == nil {
		return fmt.Errorf("session authentication required")
	}

	sessionModel := &models.SessionModel{Store: db}
	if err := sessionModel.DeleteSession(session.ID); err != nil {
		return fmt.Errorf("failed to delete session: %w", err)
	}

	return nil
}

func RefreshCurrentUserSession(db *database.Store, session *models.Session, user *models.User) (*AuthLoginResponse, error) {
	if session == nil || user == nil {
		return nil, fmt.Errorf("session authentication required")
	}

	sessionModel := &models.SessionModel{Store: db}
	if err := sessionModel.DeleteSession(session.ID); err != nil {
		return nil, fmt.Errorf("failed to refresh session")
	}

	session, err := sessionModel.CreateSessionWithSource(user.ID, authSessionTTLSeconds, "local")
	if err != nil {
		return nil, fmt.Errorf("failed to refresh session")
	}
	return &AuthLoginResponse{Token: session.ID, User: buildAuthUserSummary(user), ExpiresAt: &session.ExpiresAt}, nil
}

func VerifyAPIUserEmail(db *database.Store, req *APIVerifyEmailRequest) error {
	_, valid, err := VerifyAndConsumeUserEmailVerification(db, req.Token, time.Now())
	if err != nil {
		return fmt.Errorf("failed to verify email: %w", err)
	}
	if !valid {
		return fmt.Errorf("invalid or expired verification token")
	}
	return nil
}

// VerifyAndConsumeUserEmailVerification validates and consumes one email
// verification token, applying the pending address associated with its purpose
// in the same transaction.
func VerifyAndConsumeUserEmailVerification(db *database.Store, token string, now time.Time) (int64, bool, error) {
	verified := false
	var verification struct {
		ID        int64
		UserType  string
		UserID    int64
		Email     string
		Purpose   string
		ExpiresAt time.Time
	}

	// Expiry is compared in Go, not in SQL. expires_at is stored as canonical
	// UTC text while the old predicate bound a raw time.Time, which the SQLite
	// driver serializes as time.Time.String() in the host's LOCAL zone — the
	// two encodings compared lexicographically, so the filter was wrong across
	// zones. dbtime.IsAfter fails closed: a NULL or unparseable stored value
	// is treated as expired.
	//
	// The lookup is by SHA-256 hash, not by the raw token. Every row in this
	// table is written by UserEmailVerificationModel.CreateVerification, which
	// stores models.HashAPIToken(token) — PART 11 forbids keeping a usable
	// token at rest. Querying the raw value here matched nothing, so no
	// emailed verification link could ever be redeemed through this endpoint.
	err := db.Write(context.Background(), func(tx *sql.Tx) error {
		var storedExpiresAt interface{}
		if err := tx.QueryRowContext(context.Background(), `
			SELECT id, user_type, user_id, email, purpose, expires_at
			FROM email_verifications
			WHERE token_hash = ? OR (token_hash IS NULL AND token = ?)
		`, models.HashAPIToken(strings.TrimSpace(token)), models.HashAPIToken(strings.TrimSpace(token))).Scan(&verification.ID, &verification.UserType, &verification.UserID, &verification.Email, &verification.Purpose, &storedExpiresAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		if !dbtime.IsAfter(storedExpiresAt, now.UTC()) {
			return nil
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(storedExpiresAt); ok {
			verification.ExpiresAt = parsed
		}
		// updated_at is canonical UTC text, matching the stored timestamp contract.
		var update string
		ownerTable := ""
		switch verification.UserType {
		case "user":
			ownerTable = "users"
		case "admin":
			ownerTable = "admins"
		default:
			return fmt.Errorf("unknown email verification owner")
		}
		switch verification.Purpose {
		case "account":
			update = `UPDATE ` + ownerTable + ` SET email = ?, email_verified = 1, updated_at = ? WHERE id = ?`
			if verification.UserType == "user" {
				update = `UPDATE users SET email = ?, email_verified = 1, account_status = 'active', updated_at = ? WHERE id = ?`
			}
		case "notification":
			update = `UPDATE ` + ownerTable + ` SET notification_email = ?, notification_email_verified = 1, updated_at = ? WHERE id = ?`
		default:
			return fmt.Errorf("unknown email verification purpose")
		}
		if _, err := tx.ExecContext(context.Background(), update, verification.Email, dbtime.FormatSQLTimestamp(now.UTC()), verification.UserID); err != nil {
			return err
		}
		_, err := tx.ExecContext(context.Background(), `
			UPDATE email_verifications SET verified_at = ?, used_at = ?
			WHERE id = ? AND verified_at IS NULL AND used_at IS NULL
		`, dbtime.FormatSQLTimestamp(now.UTC()), dbtime.FormatSQLTimestamp(now.UTC()), verification.ID)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `DELETE FROM email_verifications WHERE id = ?`, verification.ID)
		if err == nil {
			verified = true
		}
		return err
	})
	if err != nil {
		return 0, false, err
	}
	if !verified {
		return 0, false, nil
	}
	return verification.UserID, true, nil
}

// passwordResetGoroutineDone is a test-only synchronization hook, invoked
// (if set) after the async password-reset goroutine below finishes, win or
// lose. Production code never sets it. Tests that exercise
// RequestAPIUserPasswordReset set it to await the goroutine's completion
// before tearing down their test DB, instead of racing a leaked goroutine
// against a closed connection (AI.md requirements).
var passwordResetGoroutineDone func()

// SetPasswordResetGoroutineDoneHookForTesting sets (or clears, with nil) the
// test-only synchronization hook invoked after RequestAPIUserPasswordReset's
// async goroutine finishes. Only test code in other packages should call
// this — production code never does.
func SetPasswordResetGoroutineDoneHookForTesting(hook func()) {
	passwordResetGoroutineDone = hook
}

func removeUndeliveredPasswordReset(db *database.Store, userID int64, token string) {
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite,
		`DELETE FROM password_resets WHERE user_id = ? AND token = ?`, userID, models.HashAPIToken(token)); err != nil {
		log.Printf("password reset cleanup failed action=remove_undelivered")
	}
}

func resolvePasswordResetEmail(db *database.Store, email, username string) (string, error) {
	email = strings.TrimSpace(email)
	username = strings.TrimSpace(username)
	if (email == "") == (username == "") {
		return "", fmt.Errorf("provide exactly one email or username")
	}
	if email != "" {
		if err := util.ValidateEmail(email); err != nil {
			return "", fmt.Errorf("invalid email format")
		}
		return strings.ToLower(email), nil
	}
	var resolved string
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect,
		`SELECT email FROM users WHERE username = ? AND is_active = 1 AND email_verified = 1`, util.NormalizeUsername(username)).Scan(&resolved)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("resolve password reset recipient")
	}
	return resolved, nil
}

func RequestAPIUserPasswordReset(db *database.Store, req *APIPasswordForgotRequest, resetContext *APIPasswordResetContext) error {
	email, err := resolvePasswordResetEmail(db, req.Email, req.Username)
	if err != nil {
		return err
	}
	if email == "" {
		return nil
	}

	clientIP := ""
	fullHost := ""
	userLang := "en"
	if resetContext != nil {
		clientIP = strings.TrimSpace(resetContext.ClientIP)
		fullHost = strings.TrimSpace(resetContext.FullHost)
		if language := strings.TrimSpace(resetContext.Language); language != "" {
			userLang = language
		}
	}
	if fullHost == "" {
		return nil
	}

	go func(emailAddress string, requestIP string, baseURL string, userLang string) {
		if passwordResetGoroutineDone != nil {
			defer passwordResetGoroutineDone()
		}

		var user struct {
			ID    int64
			Email string
		}

		err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `
			SELECT id, email FROM users WHERE email = ? AND is_active = 1 AND email_verified = 1
		`, emailAddress).Scan(&user.ID, &user.Email)
		if err != nil {
			return
		}

		token, err := models.GenerateSecureToken(32)
		if err != nil {
			return
		}

		// created_at/expires_at are bound as canonical UTC text. Binding a raw
		// time.Time makes the SQLite driver serialize it as time.Time.String()
		// in the host's LOCAL zone, which no reader can compare against a UTC
		// instant without guessing the writer's offset.
		//
		// Only the SHA-256 hash is stored. The raw token goes out in the email
		// link and is never persisted, so a leaked copy of the users database
		// cannot be replayed to seize accounts. This also matches
		// UserPasswordResetModel.CreateReset, the other writer of this table —
		// storing the raw value here left rows the model's reader could not
		// match and vice versa.
		issuedAt := time.Now()
		_, err = database.ExecContext(context.Background(), db, database.TimeoutWrite, `
			INSERT INTO password_resets (user_id, token, ip_address, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?)
		`, user.ID, models.HashAPIToken(token), requestIP, dbtime.FormatSQLTimestamp(issuedAt), dbtime.FormatSQLTimestamp(issuedAt.Add(config.PasswordResetTTL())))
		if err != nil {
			return
		}

		resetURL := fmt.Sprintf("%s/server/auth/password/reset/%s", baseURL, url.PathEscape(token))

		// The SMTP service reads file-backed configuration and server_notification_channels,
		// the latter declared in database.ServerSchema, so it must be given the SERVER
		// handle. The `db` in scope here is the users handle - every caller passes
		// one, and it is what the password_resets insert above writes to -
		// so passing it made the service look for its configuration in the wrong
		// database and silently find no SMTP settings at all.
		smtpService := service.SharedSMTPService(database.GetServerStore())
		if err := smtpService.LoadConfig(); err == nil && smtpService.IsEnabled() {
			appName := "Weather"
			if inst := i18n.GetGlobalI18n(); inst != nil {
				if translated := inst.T(userLang, "app.name"); translated != "app.name" {
					appName = translated
				}
			}
			// baseURL is a full scheme+host URL (e.g. "https://fqdn"); fqdn is
			// derived from it since this scope has no separate bare-hostname
			// variable to reuse.
			fqdn := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(baseURL, "https://"), "http://"), "/")

			subject, body, renderErr := service.RenderEmailTemplate("password_reset", userLang, map[string]any{
				"app_name":        appName,
				"reset_link":      resetURL,
				"expires":         "1 hour",
				"app_url":         baseURL,
				"fqdn":            fqdn,
				"recipient_email": user.Email,
				"timestamp":       issuedAt.UTC().Format(time.RFC1123),
				"ip":              requestIP,
			})
			if renderErr == nil {
				if sendErr := smtpService.SendEmail(user.Email, subject, body); sendErr != nil {
					log.Printf("password reset email delivery failed action=send")
					removeUndeliveredPasswordReset(db, user.ID, token)
				}
			} else {
				log.Printf("password reset email rendering failed action=render")
				removeUndeliveredPasswordReset(db, user.ID, token)
			}
		} else {
			removeUndeliveredPasswordReset(db, user.ID, token)
		}
	}(email, clientIP, fullHost, userLang)

	return nil
}

func ResetAPIUserPassword(db *database.Store, req *APIPasswordResetRequest) error {
	if err := models.ValidatePassword(req.Password); err != nil {
		return err
	}

	var reset struct {
		ID        int64
		UserID    int64
		ExpiresAt time.Time
	}

	// Expiry is compared in Go, not in SQL — see VerifyAPIUserEmail above for
	// why the SQL-side predicate compared two incompatible text encodings.
	// dbtime.IsAfter fails closed: a NULL or unparseable stored value is
	// treated as expired.
	//
	// Looked up by SHA-256 hash, matching what both writers of this table
	// store; see RequestAPIUserPasswordReset above.
	lookupStage := true
	err := db.Write(context.Background(), func(tx *sql.Tx) error {
		var storedExpiresAt interface{}
		if err := tx.QueryRowContext(context.Background(), `
			SELECT id, user_id, expires_at
			FROM password_resets
			WHERE token = ?
		`, models.HashAPIToken(strings.TrimSpace(req.Token))).Scan(&reset.ID, &reset.UserID, &storedExpiresAt); err != nil {
			return err
		}
		if !dbtime.IsAfter(storedExpiresAt, time.Now()) {
			return fmt.Errorf("reset token expired")
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(storedExpiresAt); ok {
			reset.ExpiresAt = parsed
		}
		lookupStage = false
		var currentHash sql.NullString
		if err := tx.QueryRowContext(context.Background(), `SELECT password_hash FROM users WHERE id = ?`, reset.UserID).Scan(&currentHash); err != nil {
			return err
		}
		oldHash := ""
		if currentHash.Valid {
			oldHash = currentHash.String
		}
		if err := models.ValidateNewPasswordTx(tx, "user", reset.UserID, req.Password, oldHash); err != nil {
			return err
		}
		hashedPassword, err := util.HashPassword(req.Password)
		if err != nil {
			return fmt.Errorf("failed to process password")
		}
		now := time.Now().UTC()
		if _, err := tx.ExecContext(context.Background(), `
			UPDATE users
			SET password_hash = ?, password_changed_at = ?, updated_at = ?, failed_attempts = 0, locked_until = NULL, lockout_until = NULL
			WHERE id = ?
		`, hashedPassword, dbtime.FormatSQLTimestamp(now), dbtime.FormatSQLTimestamp(now), reset.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM login_failures WHERE account_kind='user' AND account_id=?`, reset.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM account_locks WHERE account_kind='user' AND account_id=?`, reset.UserID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM account_login_attempts WHERE account_kind='user' AND account_id=?`, reset.UserID); err != nil {
			return err
		}
		if err := models.RecordPasswordHistory(tx, "user", reset.UserID, hashedPassword, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM password_resets WHERE id = ?`, reset.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(context.Background(), `DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id = ?)`, reset.UserID); err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `DELETE FROM user_sessions WHERE user_id = ?`, reset.UserID)
		return err
	})
	if err != nil {
		if lookupStage {
			if errors.Is(err, sql.ErrNoRows) || err.Error() == "reset token expired" {
				return fmt.Errorf("invalid or expired reset token")
			}
			return fmt.Errorf("failed to look up reset token")
		}
		return fmt.Errorf("failed to reset password")
	}
	return nil
}

func ValidateAPIUserInvite(db *database.Store, token string) (*UserInviteValidationResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("token required")
	}

	inviteModel := &models.UserInviteModel{Store: db}
	invite, err := inviteModel.VerifyInvite(token)
	if err != nil {
		return nil, err
	}

	return &UserInviteValidationResponse{
		Valid:     true,
		Username:  invite.Username,
		ExpiresAt: invite.ExpiresAt,
	}, nil
}

func CompleteAPIUserInvite(db *database.Store, token string, email string, password string, requireVerification bool) (*userInviteCompletion, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("token required")
	}
	user, verification, err := (&models.UserInviteModel{Store: db}).CompleteInvite(token, email, password, requireVerification)
	if err != nil {
		return nil, err
	}
	status := "active"
	if verification != nil {
		status = "pending_verification"
	}
	return &userInviteCompletion{Response: &UserInviteCompletionResponse{
		ID: user.ID, Username: user.Username, Email: util.MaskEmail(user.Email), Status: status,
	}, Verify: verification}, nil
}

func ValidateAPIServerInvite(token string) (*ServerInviteValidationResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("token required")
	}

	inviteService := service.NewAdminInviteService(database.GetUsersStore(), "", nil)
	invite, err := inviteService.VerifyInvite(token)
	if err != nil {
		return nil, err
	}

	return &ServerInviteValidationResponse{
		Valid:     true,
		ExpiresAt: invite.ExpiresAt,
	}, nil
}

func CompleteAPIServerInvite(token string, username string, email string, password string) (*ServerInviteCompletionResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("token required")
	}

	inviteService := service.NewAdminInviteService(database.GetUsersStore(), "", nil)
	admin, err := inviteService.AcceptAnonymousInvite(token, username, email, password)
	if err != nil {
		return nil, err
	}

	return &ServerInviteCompletionResponse{
		Status: "active",
		Admin: serverroute.InvitedAdminSummary{
			Username: admin.Username,
			Email:    util.MaskEmail(admin.Email),
		},
	}, nil
}

// HandleAPILogin handles POST /api/v1/server/auth/login per AI.md requirements
// @Summary Login
// @Description Authenticate an administrator or user. Returns a revocable 24-hour Bearer token, or a partial token when a second factor is required.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APILoginRequest true "Login credentials"
// @Success 200 {object} map[string]interface{} "Login successful — Bearer token or partial token returned"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Invalid credentials"
// @Failure 403 {object} map[string]interface{} "Account disabled or suspended"
// @Router /api/v1/server/auth/login [post]
func (h *AuthAPIHandler) HandleAPILogin(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := newAuthResponseRecorder(w)
	w = recorder
	defer recorder.finish(started)

	var req APILoginRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	response, err := LoginAPIUser(h.DB, &req, util.TrustedGetClientIP(r))
	if err != nil {
		status := http.StatusUnauthorized
		switch err.Error() {
		case "password cannot start or end with whitespace":
			status = http.StatusBadRequest
		case "account is disabled", "account is suspended":
			status = http.StatusForbidden
		case "failed to create session":
			status = http.StatusInternalServerError
		}

		if strings.Contains(err.Error(), "failed to create") || strings.Contains(err.Error(), "failed to store pending session") || strings.Contains(err.Error(), "failed to record authentication failure") || strings.Contains(err.Error(), "persist successful login state") {
			status = http.StatusInternalServerError
		}
		if status == http.StatusUnauthorized {
			recordLoginFailure(r, req.Identifier)
		}

		messageKey := "errors.admin.invalid_credentials"
		code := "UNAUTHORIZED"
		switch status {
		case http.StatusBadRequest:
			messageKey, code = "errors.common.invalid_request_body", "INVALID_INPUT"
		case http.StatusForbidden:
			messageKey, code = "errors.server.account_is_not_available_please_contact_your_adminis", "FORBIDDEN"
		case http.StatusInternalServerError:
			messageKey, code = "errors.server.authentication_is_unavailable", ErrInternal
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":   true,
		"data": response,
	})
}

// HandleAPIRegister handles POST /api/v1/server/auth/register per AI.md requirements
// @Summary Register
// @Description Register a new user account. Requires open registration mode.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APIRegisterRequest true "Registration details"
// @Success 201 {object} map[string]interface{} "Account created"
// @Failure 400 {object} map[string]interface{} "Validation error"
// @Failure 404 {object} map[string]interface{} "Registration disabled"
// @Failure 422 {object} map[string]interface{} "Registration could not be completed"
// @Router /api/v1/server/auth/register [post]
func (h *AuthAPIHandler) HandleAPIRegister(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := newAuthResponseRecorder(w)
	w = recorder
	defer recorder.finish(started)

	var req APIRegisterRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}

	response, err := RegisterAPIUser(h.DB, &req, r)
	if err != nil {
		status := http.StatusInternalServerError
		switch err.Error() {
		case "registration is not available", "public registration is not available":
			status = http.StatusNotFound
		case "username or email already exists":
			status = http.StatusUnprocessableEntity
		case "registration email domain is not allowed":
			status = http.StatusUnprocessableEntity
		case "PUBLIC_ORIGIN_REQUIRED":
			log.Printf("WARN: registration unavailable because no absolute origin resolves for email verification")
			RespondError(w, r, http.StatusServiceUnavailable, "PUBLIC_ORIGIN_REQUIRED", Translate(r, "errors.server.authentication_is_unavailable"))
			return
		case "password must be at least 8 characters":
			status = http.StatusBadRequest
		default:
			if strings.HasPrefix(err.Error(), "Username") || strings.HasPrefix(err.Error(), "Email") {
				status = http.StatusBadRequest
			}
		}

		messageKey := "errors.server.unable_to_complete_registration"
		code := "REGISTRATION_FAILED"
		if status == http.StatusBadRequest {
			messageKey, code = "errors.common.invalid_request_body", "INVALID_INPUT"
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"ok": true,
		"data": map[string]string{
			"status": response.Status,
		},
	})
}

// HandleAPILogout handles POST /api/v1/server/auth/logout per AI.md requirements
// @Summary Logout
// @Description Invalidate the current session token.
// @Tags Auth
// @Security BearerAuth
// @Produce json
// @Success 200 {object} map[string]interface{} "Logged out"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/server/auth/logout [post]
func (h *AuthAPIHandler) HandleAPILogout(w http.ResponseWriter, r *http.Request) {
	session, ok := middleware.GetCurrentSession(r)
	if !ok || session == nil {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
		return
	}

	if err := LogoutCurrentUserSession(h.DB, session); err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	clearSiteDataOnLogout(w)

	writeJSON(w, http.StatusOK, serverroute.AuthPasswordMessageResponse{
		OK: true, Message: Translate(r, "success.auth.logout"),
	})
}

// HandleAPI2FA handles POST /api/v1/server/auth/2fa per AI.md requirements
// @Summary Complete 2FA
// @Description Complete login with a TOTP code when 2FA is required.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body API2FARequest true "2FA request with partial token and TOTP code"
// @Success 200 {object} map[string]interface{} "Bearer token returned"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Invalid code or expired session"
// @Router /api/v1/server/auth/2fa [post]
func (h *AuthAPIHandler) HandleAPI2FA(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	var req API2FARequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	response, err := CompleteAPIUserTwoFactor(h.DB, &req, util.TrustedGetClientIP(r))
	if err != nil {
		status := http.StatusUnauthorized
		if err.Error() == "Invalid request format" {
			status = http.StatusBadRequest
		} else if strings.Contains(err.Error(), "failed to create") || strings.Contains(err.Error(), "failed to record authentication failure") {
			status = http.StatusInternalServerError
		}

		messageKey, code := "errors.server.authentication_failed_please_try_again", "UNAUTHORIZED"
		switch status {
		case http.StatusBadRequest:
			messageKey, code = "errors.common.invalid_request_body", "BAD_REQUEST"
		case http.StatusInternalServerError:
			messageKey, code = "errors.server.authentication_is_unavailable", ErrInternal
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":   true,
		"data": response,
	})
}

// HandleAPIRecoveryUse handles POST /api/v1/server/auth/recovery/use per AI.md requirements
// @Summary Login with recovery key
// @Description Complete login using a one-time recovery key when 2FA device is unavailable.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APIRecoveryUseRequest true "Partial token and recovery key"
// @Success 200 {object} map[string]interface{} "Bearer token returned"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Failure 401 {object} map[string]interface{} "Invalid key or expired session"
// @Router /api/v1/server/auth/recovery/use [post]
func (h *AuthAPIHandler) HandleAPIRecoveryUse(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	var req APIRecoveryUseRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	response, err := UseAPIUserRecoveryKey(h.DB, &req, util.TrustedGetClientIP(r))
	if err != nil {
		status := http.StatusUnauthorized
		if strings.Contains(err.Error(), "failed to create") || strings.Contains(err.Error(), "failed to load remaining recovery keys") || strings.Contains(err.Error(), "failed to record authentication failure") {
			status = http.StatusInternalServerError
		}

		messageKey, code := "errors.server.authentication_failed_please_try_again", "UNAUTHORIZED"
		if status == http.StatusInternalServerError {
			messageKey, code = "errors.server.authentication_is_unavailable", ErrInternal
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":   true,
		"data": response,
	})
}

// HandleAPIRefresh handles POST /api/v1/server/auth/refresh per AI.md requirements
// @Summary Refresh session
// @Description Rotate the current web session cookie and return its expiry.
// @Tags Auth
// @Produce json
// @Success 200 {object} map[string]interface{} "Refreshed session expiry"
// @Failure 401 {object} map[string]interface{} "Not authenticated"
// @Router /api/v1/server/auth/refresh [post]
func (h *AuthAPIHandler) HandleAPIRefresh(w http.ResponseWriter, r *http.Request) {
	adminCookieName := middleware.AdminSessionCookieName()
	userCookieName := middleware.UserSessionCookieName()
	var adminToken, userToken string
	adminCookies, userCookies := 0, 0
	for _, cookie := range r.Cookies() {
		switch cookie.Name {
		case adminCookieName:
			adminCookies++
			adminToken = cookie.Value
		case userCookieName:
			userCookies++
			userToken = cookie.Value
		}
	}
	if adminCookieName == userCookieName && adminCookies+userCookies > 0 || adminCookies > 0 && userCookies > 0 || adminCookies > 1 || userCookies > 1 {
		RespondError(w, r, http.StatusBadRequest, "AMBIGUOUS_SESSION", Translate(r, "errors.invalid_request"))
		return
	}
	if adminCookies+userCookies != 1 {
		if r.Header.Get("Authorization") != "" {
			RespondError(w, r, http.StatusBadRequest, "BEARER_NOT_REFRESHABLE", Translate(r, "errors.invalid_request"))
			return
		}
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
		return
	}
	if r.Header.Get("Authorization") != "" {
		RespondError(w, r, http.StatusBadRequest, "BEARER_NOT_REFRESHABLE", Translate(r, "errors.invalid_request"))
		return
	}

	now := time.Now().UTC()
	if userCookies == 1 {
		sessionModel := &models.SessionModel{Store: h.DB}
		session, err := sessionModel.GetByID(userToken)
		if err != nil {
			RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
			return
		}
		settings := middleware.SessionSettingsFor(middleware.SessionAccountUser)
		lastUsed := session.LastUsedAt
		if lastUsed.IsZero() {
			lastUsed = session.CreatedAt
		}
		if settings.IdleTimeout > 0 && (lastUsed.IsZero() || !now.Before(lastUsed.Add(settings.IdleTimeout))) {
			if cleanupErr := sessionModel.DeleteSession(userToken); cleanupErr != nil {
				logLoginPersistenceFailure("expire_user_session", cleanupErr)
			}
			RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
			return
		}
		user, err := (&models.UserModel{Store: h.DB}).GetByID(int64(session.UserID))
		if err != nil || validateAuthUser(user) != nil {
			RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
			return
		}
		newSession, err := sessionModel.CreateSessionWithSource(user.ID, int(settings.MaxAge.Seconds()), "local")
		if err != nil {
			RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
			return
		}
		if err := sessionModel.DeleteSession(userToken); err != nil {
			if cleanupErr := sessionModel.DeleteSession(newSession.ID); cleanupErr != nil {
				logLoginPersistenceFailure("rollback_user_session_refresh", cleanupErr)
			}
			RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
			return
		}
		http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, newSession.ID, newSession.ExpiresAt.Sub(now)))
		writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": serverroute.SessionRefreshResponse{ExpiresAt: newSession.ExpiresAt}})
		return
	}

	serverStore := database.GetServerStore()
	adminSessionModel := &models.AdminSessionModel{Store: serverStore}
	adminSession, err := adminSessionModel.GetSession(adminToken)
	if err != nil {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
		return
	}
	settings := middleware.SessionSettingsFor(middleware.SessionAccountAdmin)
	lastUsed := adminSession.LastUsedAt
	if lastUsed.IsZero() {
		lastUsed = adminSession.CreatedAt
	}
	if adminSession.SessionExpired() || settings.IdleTimeout > 0 && (lastUsed.IsZero() || !now.Before(lastUsed.Add(settings.IdleTimeout))) {
		if cleanupErr := adminSessionModel.DeleteSession(adminToken); cleanupErr != nil {
			logLoginPersistenceFailure("expire_admin_session", cleanupErr)
		}
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
		return
	}
	admin, err := (&models.AdminModel{Store: h.DB}).GetByID(adminSession.AdminID)
	if err != nil || !admin.IsActive {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.server.session_authentication_required"))
		return
	}
	newAdminSession, err := adminSessionModel.CreateSessionWithAuthMethod(admin.ID, util.TrustedGetClientIP(r), r.UserAgent(), settings.MaxAge, adminSession.Source, adminSession.AuthMethod)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	if err := adminSessionModel.DeleteSession(adminToken); err != nil {
		if cleanupErr := adminSessionModel.DeleteSession(newAdminSession.SessionID); cleanupErr != nil {
			logLoginPersistenceFailure("rollback_admin_session_refresh", cleanupErr)
		}
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
		return
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountAdmin, newAdminSession.SessionID, newAdminSession.ExpiresAt.Sub(now)))
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "data": serverroute.SessionRefreshResponse{ExpiresAt: newAdminSession.ExpiresAt}})
}

// HandleAPIVerifyEmail handles POST /api/v1/server/auth/verify per AI.md requirements
// @Summary Verify email
// @Description Verify a user's email address using the verification code sent by email.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APIVerifyEmailRequest true "Verification code"
// @Success 200 {object} map[string]interface{} "Email verified"
// @Failure 400 {object} map[string]interface{} "Bad request or invalid code"
// @Router /api/v1/server/auth/verify [post]
func (h *AuthAPIHandler) HandleAPIVerifyEmail(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	recorder := newAuthResponseRecorder(w)
	w = recorder
	defer recorder.finish(started)

	var req APIVerifyEmailRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if err := VerifyAPIUserEmail(h.DB, &req); err != nil {
		status := http.StatusBadRequest
		message := err.Error()
		if strings.HasPrefix(message, "failed to verify email:") {
			status = http.StatusInternalServerError
			message = "failed to verify email"
		}
		messageKey := "errors.common.invalid_request_body"
		code := "INVALID_INPUT"
		if status == http.StatusInternalServerError {
			messageKey, code = "errors.common.internal_error", ErrInternal
		} else if strings.HasPrefix(message, "invalid") || strings.Contains(message, "expired") {
			messageKey = "errors.server.authentication_failed_please_try_again"
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusOK, serverroute.AuthPasswordMessageResponse{
		OK: true, Message: Translate(r, "success.auth.email_verified"),
	})
}

// HandleAPIPasswordForgot handles POST /api/v1/server/auth/password/forgot per AI.md requirements
// @Summary Request password reset
// @Description Send a password reset email. Always returns 202 to prevent enumeration.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APIPasswordForgotRequest true "Exactly one email or username"
// @Success 202 {object} serverroute.AuthPasswordMessageResponse "Generic reset request response"
// @Failure 400 {object} map[string]interface{} "Bad request"
// @Router /api/v1/server/auth/password/forgot [post]
func (h *AuthAPIHandler) HandleAPIPasswordForgot(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	var req APIPasswordForgotRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if err := RequestAPIUserPasswordReset(h.DB, &req, &APIPasswordResetContext{
		ClientIP: util.TrustedGetClientIP(r),
		FullHost: util.GetHostInfo(r).FullHost,
		Language: Lang(r),
	}); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_INPUT", Translate(r, "errors.common.invalid_request_body"))
		return
	}

	// Always return success to prevent email enumeration
	// Per AI.md security requirements
	writeJSON(w, http.StatusAccepted, serverroute.AuthPasswordMessageResponse{
		OK: true, Message: "If an account exists, instructions have been sent.",
	})
}

// HandleAPIUsernameForgot sends an enumeration-safe username reminder.
func (h *AuthAPIHandler) HandleAPIUsernameForgot(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	var req AuthEmailRequest
	if !DecodeAndValidate(w, r, &req) {
		return
	}
	if h.DB != nil {
		var username, emailAddress string
		err := database.QueryRowContext(r.Context(), h.DB, database.TimeoutSimpleSelect, `
			SELECT username, email FROM users WHERE lower(email)=lower(?) AND is_active=1 AND is_banned=0 AND email_verified=1 AND account_status='active'
		`, strings.TrimSpace(req.Email)).Scan(&username, &emailAddress)
		if err == nil {
			go func() {
				smtpService := service.SharedSMTPService(database.GetServerStore())
				if smtpService.LoadConfig() == nil && smtpService.IsEnabled() {
					_ = smtpService.SendEmail(emailAddress, "Your username", "Your username is: "+username)
				}
			}()
		}
	}
	writeJSON(w, http.StatusAccepted, serverroute.AuthPasswordMessageResponse{OK: true, Message: "If an account exists, the username reminder has been sent."})
}

// HandleAPIPasswordReset handles POST /api/v1/server/auth/password/reset per AI.md requirements
// @Summary Reset password
// @Description Complete password reset using the token from the reset email.
// @Tags Auth
// @Accept json
// @Produce json
// @Param body body APIPasswordResetRequest true "Reset token and new password"
// @Success 200 {object} map[string]interface{} "Password reset successful"
// @Failure 400 {object} map[string]interface{} "Bad request or expired token"
// @Router /api/v1/server/auth/password/reset [post]
func (h *AuthAPIHandler) HandleAPIPasswordReset(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	var req APIPasswordResetRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	if err := ResetAPIUserPassword(h.DB, &req); err != nil {
		status := http.StatusBadRequest
		if err.Error() == "failed to process password" || err.Error() == "failed to reset password" || err.Error() == "failed to look up reset token" {
			status = http.StatusInternalServerError
		}
		messageKey := "errors.server.authentication_failed_please_try_again"
		if status == http.StatusInternalServerError {
			messageKey = "errors.common.internal_error"
		}
		RespondError(w, r, status, map[bool]string{true: ErrInternal, false: "INVALID_INPUT"}[status == http.StatusInternalServerError], Translate(r, messageKey))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":      true,
		"message": Translate(r, "success.auth.password_reset_complete_v2"),
	})
}

// HandleAPIUserInviteValidate handles GET /api/v1/server/auth/invite/user/{token} per AI.md requirements
// @Summary Validate user invite
// @Description Validate a user invite without consuming it; return only validity, the fixed username, and expiry.
// @Tags Auth
// @Produce json
// @Param token path string true "Invite token"
// @Success 200 {object} map[string]interface{} "Invite is valid"
// @Failure 404 {object} map[string]interface{} "Invalid, expired, or consumed invite"
// @Router /api/v1/server/auth/invite/user/{token} [get]
func (h *AuthAPIHandler) HandleAPIUserInviteValidate(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	response, err := ValidateAPIUserInvite(h.DB, chi.URLParam(r, "token"))
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_INVITE", Translate(r, "errors.admin.admins.invalid_invite"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":   true,
		"data": response,
	})
}

// HandleAPIUserInviteComplete handles POST /api/v1/server/auth/invite/user/{token} per AI.md requirements
// @Summary Complete user invite
// @Description Atomically consume a user invite and create the fixed-username account with the supplied email and password.
// @Tags Auth
// @Accept json
// @Produce json
// @Param token path string true "Invite token"
// @Param body body object true "Email and password"
// @Success 201 {object} map[string]interface{} "Account created with active or pending_verification status"
// @Failure 400 {object} map[string]interface{} "Validation error"
// @Failure 404 {object} map[string]interface{} "Invalid, expired, or consumed invite"
// @Router /api/v1/server/auth/invite/user/{token} [post]
func (h *AuthAPIHandler) HandleAPIUserInviteComplete(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	var req serverroute.UserInviteCompletionRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	requireVerification := requiresEmailVerification()
	response, err := CompleteAPIUserInvite(h.DB, chi.URLParam(r, "token"), req.Email, req.Password, requireVerification)
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(strings.ToLower(err.Error()), "invalid invite") || strings.Contains(strings.ToLower(err.Error()), "invite token") {
			status = http.StatusNotFound
		} else if strings.Contains(err.Error(), "create invited account") && strings.Contains(strings.ToLower(err.Error()), "unique") {
			status = http.StatusNotFound
		} else if strings.Contains(err.Error(), "create invited account") || strings.Contains(err.Error(), "create email verification") {
			status = http.StatusInternalServerError
		}
		code := "INVALID_INPUT"
		switch status {
		case http.StatusNotFound:
			code = "INVALID_INVITE"
		case http.StatusInternalServerError:
			code = ErrInternal
		}
		messageKey := "errors.common.invalid_request_body"
		switch status {
		case http.StatusNotFound:
			messageKey = "errors.admin.admins.invalid_invite"
		case http.StatusInternalServerError:
			messageKey = "errors.common.internal_error"
		}
		RespondError(w, r, status, code, Translate(r, messageKey))
		return
	}
	if response.Verify != nil {
		delivered, deliveryErr := DeliverUserInviteVerification(h.DB, r, response.Verify.Email, response.Verify)
		if deliveryErr != nil {
			log.Printf("user invite verification delivery fallback failed")
			RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.common.internal_error"))
			return
		}
		if !delivered {
			response.Response.Status = "active"
		}
	}
	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"ok":   true,
		"data": response.Response,
	})
}

// HandleAPIServerInviteValidate handles GET /api/v1/server/auth/invite/server/{token}.
// @Summary Validate admin invite
// @Description Validate a server-admin invite token before completion.
// @Tags Auth
// @Produce json
// @Param token path string true "Invite token"
// @Success 200 {object} map[string]interface{} "Invite is valid"
// @Failure 404 {object} ErrorResponse "Invalid, expired, consumed, or revoked invite"
// @Router /api/v1/server/auth/invite/server/{token} [get]
func (h *AuthAPIHandler) HandleAPIServerInviteValidate(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	response, err := ValidateAPIServerInvite(chi.URLParam(r, "token"))
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "INVALID_INVITE", Translate(r, "errors.admin.admins.invalid_invite"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"ok":   true,
		"data": response,
	})
}

// HandleAPIServerInviteComplete handles POST /api/v1/server/auth/invite/server/{token}.
// @Summary Complete admin invite
// @Description Accept a server-admin invite and create the admin account.
// @Tags Auth
// @Accept json
// @Produce json
// @Param token path string true "Invite token"
// @Param body body object true "Username, email, and password"
// @Success 201 {object} map[string]interface{} "Admin account created"
// @Failure 400 {object} ErrorResponse "Validation error"
// @Failure 404 {object} ErrorResponse "Invalid, expired, consumed, or revoked invite"
// @Router /api/v1/server/auth/invite/server/{token} [post]
func (h *AuthAPIHandler) HandleAPIServerInviteComplete(w http.ResponseWriter, r *http.Request) {
	w, finish := NewAuthResponseFloor(w)
	defer finish()
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")

	var req serverroute.ServerInviteCompletionRequest

	if !DecodeAndValidate(w, r, &req) {
		return
	}

	token := chi.URLParam(r, "token")
	response, err := CompleteAPIServerInvite(token, req.Username, req.Email, req.Password)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "invite token") || strings.Contains(strings.ToLower(err.Error()), "invite") {
			RespondError(w, r, http.StatusNotFound, "INVALID_INVITE", Translate(r, "errors.admin.admins.invalid_invite"))
		} else {
			RespondError(w, r, http.StatusBadRequest, "INVALID_INPUT", Translate(r, "errors.common.invalid_request_body"))
		}
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"ok": true,
		"data": map[string]interface{}{
			"admin": map[string]interface{}{
				"username": response.Admin.Username,
				"email":    response.Admin.Email,
			},
			"status": "active",
		},
	})
}
