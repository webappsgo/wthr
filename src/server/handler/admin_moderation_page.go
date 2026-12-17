package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
	"github.com/webappsgo/wthr/src/server/service"
	"github.com/webappsgo/wthr/src/util"
)

type adminModerationUserListItem struct {
	ID          int64
	Username    string
	DisplayName string
	Email       string
	Status      string
	StatusKey   string
}

// ShowAdminModerationPage renders the user list and applies search/status
// filters on the server so the page remains useful without JavaScript.
func ShowAdminModerationPage(w http.ResponseWriter, r *http.Request) {
	users, err := (&model.UserModel{Store: database.GetUsersStore()}).GetAll()
	if err != nil {
		renderModerationError(w, r)
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	searchQuery := strings.ToLower(query)
	status := r.URL.Query().Get("status")
	cfg := config.GetGlobalConfig()
	filtered := make([]adminModerationUserListItem, 0, len(users))
	for _, user := range users {
		if searchQuery != "" && !strings.Contains(strings.ToLower(user.Username+" "+user.Email+" "+user.DisplayName), searchQuery) {
			continue
		}
		userStatus := moderationAccountStatus(user, cfg)
		if status != "" && status != "all" && userStatus != status {
			continue
		}
		filtered = append(filtered, adminModerationUserListItem{
			ID: user.ID, Username: user.Username, DisplayName: user.DisplayName,
			Email: util.MaskEmail(user.Email), Status: userStatus, StatusKey: moderationStatusTranslationKey(userStatus),
		})
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_moderation.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.moderation.title"), "page": "moderation-users", "users": filtered,
		"query": query, "status": status, "flash": TakeFlash(w, r),
	}))
}

// ShowAdminModerationUserPage renders the selected user's profile and coarse
// authentication activity without exposing session identifiers or IP data.
func ShowAdminModerationUserPage(w http.ResponseWriter, r *http.Request) {
	renderAdminModerationUserPage(w, r, http.StatusOK)
}

func renderAdminModerationUserPage(w http.ResponseWriter, r *http.Request, pageStatus int) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	users := &model.UserModel{Store: database.GetUsersStore()}
	user, err := users.GetByID(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	activities, dailyAPIRequests, err := moderationUserActivity(r, id)
	if err != nil {
		renderModerationError(w, r)
		return
	}
	roles, err := (&model.RoleModel{Store: database.GetUsersStore()}).List()
	if err != nil {
		renderModerationError(w, r)
		return
	}
	lastLoginAt, lastLoginDisplay := "", ""
	if user.LastLoginAt != nil {
		lastLoginAt = user.LastLoginAt.UTC().Format(time.RFC3339Nano)
		lastLoginDisplay = util.FormatTimestamp(r, *user.LastLoginAt, "datetime")
	}
	adminAuthMethod := reqctx.GetString(r.Context(), "admin_auth_method")
	userMFAEnabled := user.TwoFactorEnabled
	if !userMFAEnabled {
		if err := database.QueryRowContext(r.Context(), database.GetUsersStore(), database.TimeoutSimpleSelect,
			`SELECT EXISTS(SELECT 1 FROM recovery_keys WHERE user_type='user' AND user_id=? AND state='active' AND used_at IS NULL)`, id).Scan(&userMFAEnabled); err != nil {
			renderModerationError(w, r)
			return
		}
	}
	adminTOTPEnabled := false
	adminHasPasskeys := false
	if adminID := AdminID(r); adminID > 0 {
		if totp, totpErr := model.AdminTOTPStatusFor(database.GetUsersStore(), adminID); totpErr == nil {
			adminTOTPEnabled = totp.Enabled
		}
		if hasPasskeys, passkeyErr := (&model.AdminPasskeyModel{Store: database.GetUsersStore()}).HasPasskeys(adminID); passkeyErr == nil {
			adminHasPasskeys = hasPasskeys
		}
	}
	middleware.RenderHTML(w, r, pageStatus, "admin/admin_user_detail.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.user_detail.title"), "page": "moderation-users", "user": user,
		"masked_email": util.MaskEmail(user.Email), "roles": roles, "activities": activities,
		"daily_api_requests": dailyAPIRequests,
		"status":             moderationAccountStatus(user, config.GetGlobalConfig()),
		"status_key":         moderationStatusTranslationKey(moderationAccountStatus(user, config.GetGlobalConfig())),
		"last_login_at":      lastLoginAt, "last_login_display": lastLoginDisplay, "flash": TakeFlash(w, r),
		"admin_auth_method": adminAuthMethod, "admin_totp_enabled": adminTOTPEnabled,
		"admin_has_passkeys": adminHasPasskeys, "user_mfa_enabled": userMFAEnabled,
	}))
}

func moderationAccountStatus(user *model.User, cfg *config.AppConfig) string {
	if user.AccountStatus == "deleted" {
		return "deleted"
	}
	if !user.IsActive || user.IsBanned {
		return "disabled"
	}
	if user.AccountStatus == "pending_activation" || cfg != nil && cfg.Users.Registration.RequireEmailVerification && !user.EmailVerified {
		return "pending_verification"
	}
	return "active"
}

func moderationStatusTranslationKey(status string) string {
	return "admin.moderation.status_" + status
}

func moderationUserActivity(r *http.Request, userID int64) ([]map[string]interface{}, []map[string]interface{}, error) {
	rows, err := database.QueryContext(context.Background(), database.GetUsersStore(), database.TimeoutComplexSelect,
		"SELECT event_type, result, occurred_at FROM user_activity WHERE user_id = ? AND event_type = 'login' ORDER BY occurred_at DESC LIMIT 20", userID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	activities := make([]map[string]interface{}, 0, 20)
	for rows.Next() {
		var eventType, result string
		var raw interface{}
		if err := rows.Scan(&eventType, &result, &raw); err != nil {
			return nil, nil, err
		}
		occurredAt, ok := dbtime.ParseStoredTimestamp(raw)
		if !ok {
			continue
		}
		labelKey := "admin.user_detail.login_failure"
		if eventType == "login" && result == "success" {
			labelKey = "admin.user_detail.login_success"
		}
		activities = append(activities, map[string]interface{}{
			"event_type":  Translate(r, labelKey),
			"occurred_at": occurredAt.UTC().Format(time.RFC3339),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	cutoff := time.Now().UTC().AddDate(0, 0, -29)
	dailyRows, err := database.QueryContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect,
		"SELECT activity_date, api_request_count FROM user_activity_daily WHERE user_id = ? AND activity_date >= ?", userID, cutoff.Format("2006-01-02"))
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = dailyRows.Close() }()
	daily := make([]map[string]interface{}, 0, 30)
	counts := make(map[string]int, 30)
	for day := 0; day < 30; day++ {
		counts[cutoff.AddDate(0, 0, day).Format("2006-01-02")] = 0
	}
	for dailyRows.Next() {
		var rawDate interface{}
		var count int
		if err := dailyRows.Scan(&rawDate, &count); err != nil {
			return nil, nil, err
		}
		storedDate, ok := dbtime.ParseStoredTimestamp(rawDate)
		if !ok {
			return nil, nil, errors.New("parse daily API activity date")
		}
		date := storedDate.UTC().Format("2006-01-02")
		if _, exists := counts[date]; exists {
			counts[date] = count
		}
	}
	if err := dailyRows.Err(); err != nil {
		return nil, nil, err
	}
	for day := 0; day < 30; day++ {
		date := cutoff.AddDate(0, 0, day).Format("2006-01-02")
		daily = append(daily, map[string]interface{}{"date": date, "request_count": counts[date]})
	}
	return activities, daily, nil
}

// GetModerationUserAPI returns a moderated user's safe profile and recent activity.
func ListModerationUsersAPI(w http.ResponseWriter, r *http.Request) {
	users, err := (&model.UserModel{Store: database.GetUsersStore()}).GetAll()
	if err != nil {
		InternalErrorCause(w, r, "list users for moderation", err)
		return
	}
	profiles := make(route.AdminModerationUserListResponse, 0, len(users))
	cfg := config.GetGlobalConfig()
	for _, user := range users {
		profiles = append(profiles, route.AdminModerationUserListProfile{
			ID: user.ID, Username: user.Username, DisplayName: user.DisplayName,
			Email: util.MaskEmail(user.Email), Status: moderationAccountStatus(user, cfg), Role: user.Role,
			IsActive: user.IsActive, IsBanned: user.IsBanned,
			CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt, LastLoginAt: user.LastLoginAt,
		})
	}
	RespondSuccessData(w, r, profiles)
}

func UpdateModerationUserStateAPI(w http.ResponseWriter, r *http.Request, active bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	users := &model.UserModel{Store: database.GetUsersStore()}
	user, err := users.GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	if active && user.AccountStatus == "deleted" {
		RespondError(w, r, http.StatusConflict, "ACCOUNT_DELETED", "deleted users cannot be enabled")
		return
	}
	if err := users.SetActive(id, active); err != nil {
		InternalErrorCause(w, r, "update moderated user status", err)
		return
	}
	if !active {
		if err := (&model.UserSessionModel{Store: database.GetUsersStore()}).DeleteAllSessionsForUser(id); err != nil {
			InternalErrorCause(w, r, "revoke disabled user sessions", err)
			return
		}
	}
	user.IsActive = active
	status := moderationAccountStatus(user, config.GetGlobalConfig())
	action := "user.disabled"
	if active {
		action = "user.enabled"
	}
	logSecurityAudit(r, action, strconv.FormatInt(id, 10), "")
	RespondSuccessData(w, r, route.AdminModerationUserStateResponse{ID: strconv.FormatInt(id, 10), Status: status})
}

func DisableModerationUserAPI(w http.ResponseWriter, r *http.Request) {
	UpdateModerationUserStateAPI(w, r, false)
}

func EnableModerationUserAPI(w http.ResponseWriter, r *http.Request) {
	UpdateModerationUserStateAPI(w, r, true)
}

func RevokeModerationUserSessionsAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	db := database.GetUsersStore()
	var count int64
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM user_sessions WHERE user_id = ?`, id).Scan(&count); err != nil {
		InternalErrorCause(w, r, "count moderated user sessions", err)
		return
	}
	if err := (&model.UserSessionModel{Store: db}).DeleteAllSessionsForUser(id); err != nil {
		InternalErrorCause(w, r, "revoke moderated user sessions", err)
		return
	}
	RespondSuccessData(w, r, route.AdminModerationSessionsRevokedResponse{Revoked: count})
}

func SetModerationUserRoleAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	var input route.AdminModerationUserRoleRequest
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	role := strings.TrimSpace(input.Role)
	roleID, err := (&model.RoleModel{Store: database.GetUsersStore()}).IDByName(role)
	if err != nil {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "role does not exist")
		return
	}
	result, err := database.ExecContext(r.Context(), database.GetUsersStore(), database.TimeoutWrite,
		`UPDATE users SET role_id = ?, role = ?, updated_at = ? WHERE id = ?`, roleID, role, dbtime.FormatSQLTimestamp(time.Now()), id)
	if err != nil {
		InternalErrorCause(w, r, "assign moderated user role", err)
		return
	}
	changed, err := result.RowsAffected()
	if err != nil || changed == 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	logSecurityAudit(r, "user.role_changed", strconv.FormatInt(id, 10), "role="+role)
	RespondSuccessData(w, r, route.AdminModerationUserStateResponse{ID: strconv.FormatInt(id, 10), Status: role})
}

func SendModerationUserPasswordResetAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	var input route.AdminModerationPasswordResetRequest
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	input.Reason = strings.TrimSpace(input.Reason)
	if len([]rune(input.Reason)) < 10 || len([]rune(input.Reason)) > 500 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "reason must contain 10 to 500 characters")
		return
	}
	user, err := (&model.UserModel{Store: database.GetUsersStore()}).GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	if err := RequestAPIUserPasswordReset(database.GetUsersStore(), &APIPasswordForgotRequest{Username: user.Username}, &APIPasswordResetContext{
		ClientIP: util.TrustedGetClientIP(r), FullHost: util.GetHostInfo(r).FullHost, Language: Lang(r),
	}); err != nil {
		InternalErrorCause(w, r, "send moderated user password reset", err)
		return
	}
	logSecurityAudit(r, "user.password_reset_sent", strconv.FormatInt(id, 10), "reason="+input.Reason)
	RespondNegotiatedData(w, r, http.StatusAccepted, route.AdminModerationPasswordResetResponse{Sent: true})
}

func DisableModerationUserTOTPAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	var input route.AdminModerationTwoFactorDisableRequest
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	input.Reason = strings.TrimSpace(input.Reason)
	admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(AdminID(r))
	if err != nil || admin == nil || VerifyAdminCredentialProof(r, database.GetUsersStore(), admin,
		input.CurrentPassword, input.TOTPCode, input.ChallengeID, input.Credential) != nil {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.current_password_is_incorrect"))
		return
	}
	user, err := (&model.UserModel{Store: database.GetUsersStore()}).GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	if !input.Confirm || input.Username != user.Username || len([]rune(input.Reason)) < 10 || len([]rune(input.Reason)) > 500 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "confirmation, exact username, and a 10 to 500 character reason are required")
		return
	}
	passkeyCount, err := model.DisableModeratedUserMFA(r.Context(), database.GetUsersStore(), id)
	if errors.Is(err, model.ErrModeratedUserMFANotEnabled) {
		RespondError(w, r, http.StatusConflict, "MFA_NOT_ENABLED", "user has no active TOTP or recovery keys")
		return
	}
	if err != nil {
		InternalErrorCause(w, r, "disable moderated user MFA", err)
		return
	}
	logSecurityAudit(r, "user.mfa_disabled", strconv.FormatInt(id, 10), "reason="+input.Reason)
	sendModeratedUserMFADisabledEmail(r, user, passkeyCount)
	RespondSuccessData(w, r, route.AdminModerationTwoFactorDisableResponse{TOTPEnabled: false, PasskeyCount: passkeyCount, MFAEnabled: passkeyCount > 0})
}

func sendModeratedUserMFADisabledEmail(r *http.Request, user *model.User, passkeyCount int) {
	if user == nil || strings.TrimSpace(user.Email) == "" {
		return
	}
	smtp := service.SharedSMTPService(database.GetServerStore())
	if err := smtp.LoadConfig(); err != nil || !smtp.IsEnabled() {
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
	if parsed, err := url.Parse(appURL); err == nil {
		fqdn = parsed.Hostname()
	}
	data := map[string]any{
		"recipient_email": strings.TrimSpace(user.Email), "recipient_username": user.Username,
		"app_name": appName, "fqdn": fqdn, "timestamp": time.Now().UTC().Format(time.RFC1123),
		"method": "admin action", "passkey_count": passkeyCount,
		"ip": util.TrustedGetClientIP(r), "app_url": appURL, "admin_email": adminEmail,
	}
	subject, body, err := service.RenderEmailTemplate("2fa_disabled", Lang(r), data)
	if err != nil {
		log.Printf("WARNING: moderated account MFA notification template rendering failed")
		return
	}
	if err := smtp.SendEmail(user.Email, subject, body); err != nil {
		log.Printf("WARNING: moderated account MFA notification delivery failed")
	}
}

// GetModerationUserAPI returns a moderated user's safe profile and recent activity.
func GetModerationUserAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	user, err := (&model.UserModel{Store: database.GetUsersStore()}).GetByID(id)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	db := database.GetUsersStore()
	rows, err := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT event_type,result,occurred_at FROM user_activity WHERE user_id=? AND event_type='login' ORDER BY occurred_at DESC LIMIT 20`, id)
	if err != nil {
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	logins := make([]route.AdminModerationLoginEvent, 0)
	for rows.Next() {
		var event, status string
		var raw interface{}
		if err := rows.Scan(&event, &status, &raw); err != nil {
			_ = rows.Close()
			InternalErrorCause(w, r, "process admin moderation request", err)
			return
		}
		at, ok := dbtime.ParseStoredTimestamp(raw)
		if !ok {
			_ = rows.Close()
			InternalErrorCause(w, r, "process admin moderation request", errors.New("parse moderation login timestamp"))
			return
		}
		logins = append(logins, route.AdminModerationLoginEvent{Event: event, Result: status, Timestamp: at.UTC().Format(time.RFC3339)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	_ = rows.Close()
	cutoff := time.Now().UTC().AddDate(0, 0, -29)
	activityRows, err := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT activity_date,api_request_count FROM user_activity_daily WHERE user_id=? AND activity_date>=?`, id, cutoff.Format("2006-01-02"))
	if err != nil {
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	counts := map[string]int{}
	for day := 0; day < 30; day++ {
		counts[cutoff.AddDate(0, 0, day).Format("2006-01-02")] = 0
	}
	for activityRows.Next() {
		var rawDay interface{}
		var count int
		if err := activityRows.Scan(&rawDay, &count); err != nil {
			_ = activityRows.Close()
			InternalErrorCause(w, r, "process admin moderation request", err)
			return
		}
		storedDay, ok := dbtime.ParseStoredTimestamp(rawDay)
		if !ok {
			_ = activityRows.Close()
			InternalErrorCause(w, r, "process admin moderation request", errors.New("parse daily API activity date"))
			return
		}
		day := storedDay.UTC().Format("2006-01-02")
		if _, exists := counts[day]; exists {
			counts[day] = count
		}
	}
	if err := activityRows.Err(); err != nil {
		_ = activityRows.Close()
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	_ = activityRows.Close()
	profile := route.AdminModerationUserProfile{
		ID: user.ID, Username: user.Username, DisplayName: user.DisplayName, Email: util.MaskEmail(user.Email),
		AccountStatus: user.AccountStatus, Status: moderationAccountStatus(user, config.GetGlobalConfig()), Role: user.Role, IsActive: user.IsActive,
		IsBanned: user.IsBanned, EmailVerified: user.EmailVerified, CreatedAt: user.CreatedAt,
		UpdatedAt: user.UpdatedAt, LastLoginAt: user.LastLoginAt,
	}
	RespondData(w, r, route.AdminModerationUserDetailResponse{User: profile, RecentLoginEvents: logins, DailyAPIRequests: counts})
}

// DeleteModerationUserAPI soft-deletes an account after exact typed confirmation.
func DeleteModerationUserAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	var input route.AdminModerationUserDeleteRequest
	if !DecodeAndValidate(w, r, &input) {
		return
	}
	input.Reason = strings.TrimSpace(input.Reason)
	if !input.Confirm || len([]rune(input.Reason)) < 10 || len([]rune(input.Reason)) > 500 {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "confirmation and a 10 to 500 character reason are required")
		return
	}
	db := database.GetUsersStore()
	var username string
	if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT username FROM users WHERE id = ?`, id).Scan(&username); err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	if input.Username != username {
		RespondError(w, r, http.StatusUnprocessableEntity, "VALIDATION_FAILED", "username confirmation does not match")
		return
	}
	if err := (&PrivacyRequestHandler{Users: db}).rejectOrganizationOwner(r.Context(), id); err != nil {
		if errors.Is(err, errOrganizationOwnershipTransfer) {
			rows, queryErr := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT slug FROM orgs WHERE owner_id = ? ORDER BY slug`, id)
			if queryErr != nil {
				InternalError(w, r, queryErr.Error())
				return
			}
			orgs := make([]string, 0)
			for rows.Next() {
				var slug string
				if scanErr := rows.Scan(&slug); scanErr != nil {
					_ = rows.Close()
					InternalError(w, r, scanErr.Error())
					return
				}
				orgs = append(orgs, slug)
			}
			_ = rows.Close()
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "ORG_OWNERSHIP_TRANSFER_REQUIRED", "message": Translate(r, "errors.server.transfer_or_delete_owned_organizations_before_deleti"), "org_slugs": orgs})
			return
		}
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	purgeAt := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := softDeleteModeratedUser(r.Context(), db, id, purgeAt); err != nil {
		InternalErrorCause(w, r, "process admin moderation request", err)
		return
	}
	purgeAfter := purgeAt.Format(time.RFC3339)
	logSecurityAudit(r, "user.deleted", strconv.FormatInt(id, 10), "reason="+input.Reason)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(struct {
		OK   bool                                    `json:"ok"`
		Data route.AdminModerationUserDeleteResponse `json:"data"`
	}{OK: true, Data: route.AdminModerationUserDeleteResponse{ID: strconv.FormatInt(id, 10), Status: "deleted", PurgeAfter: purgeAfter}})
}

func softDeleteModeratedUser(ctx context.Context, db *database.Store, id int64, purgeAt time.Time) error {
	if db == nil || id <= 0 {
		return errors.New("users database and valid user id are required")
	}
	return database.WithTransaction(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE users SET account_status='deleted',is_active=0,purge_after=?,updated_at=? WHERE id=?`, purgeAt.UTC().Format(time.RFC3339Nano), dbtime.FormatSQLTimestamp(time.Now()), id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_saml_sessions WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id=?)`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id=?`, id)
		return err
	})
}

// AdminModerationUserAction handles session-authenticated HTML form actions.
func AdminModerationUserAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		SetFlash(w, r, "error", "flash.settings_save_failed")
		http.Redirect(w, r, adminPagePath(r, "/moderation/users"), http.StatusSeeOther)
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		http.Error(w, Translate(r, "errors.invalid_request"), http.StatusForbidden)
		return
	}
	users := &model.UserModel{Store: database.GetUsersStore()}
	target := adminPagePath(r, "/moderation/users/"+strconv.FormatInt(id, 10))
	action := strings.TrimPrefix(r.URL.Path, adminPagePath(r, "/moderation/users/"+strconv.FormatInt(id, 10)))
	action = strings.Trim(action, "/")
	if action == "" {
		action = r.FormValue("action")
	}
	if action == "sessions/revoke" {
		action = "revoke_sessions"
	}
	refusalStatus := 0
	switch action {
	case "disable", "enable":
		active := action == "enable"
		user, lookupErr := users.GetByID(id)
		if lookupErr != nil || active && user.AccountStatus == "deleted" {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else if err := users.SetActive(id, active); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else if !active {
			if err := (&model.UserSessionModel{Store: database.GetUsersStore()}).DeleteAllSessionsForUser(id); err != nil {
				SetFlash(w, r, "error", "flash.settings_save_failed")
			} else {
				logSecurityAudit(r, "user.disabled", strconv.FormatInt(id, 10), "")
				SetFlash(w, r, "success", "flash.settings_saved")
			}
		} else {
			logSecurityAudit(r, "user.enabled", strconv.FormatInt(id, 10), "")
			SetFlash(w, r, "success", "flash.settings_saved")
		}
	case "sessions/revoke", "revoke_sessions":
		if err := (&model.UserSessionModel{Store: database.GetUsersStore()}).DeleteAllSessionsForUser(id); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else {
			logSecurityAudit(r, "user.sessions_revoked", strconv.FormatInt(id, 10), "")
			SetFlash(w, r, "success", "flash.settings_saved")
		}
	case "role":
		role := strings.TrimSpace(r.PostForm.Get("role"))
		roleID, err := (&model.RoleModel{Store: database.GetUsersStore()}).IDByName(role)
		if err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		result, err := database.ExecContext(r.Context(), database.GetUsersStore(), database.TimeoutWrite,
			`UPDATE users SET role_id=?, role=?, updated_at=? WHERE id=?`, roleID, role, dbtime.FormatSQLTimestamp(time.Now()), id)
		if err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else if changed, changedErr := result.RowsAffected(); changedErr != nil || changed == 0 {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else {
			logSecurityAudit(r, "user.role_changed", strconv.FormatInt(id, 10), "role="+role)
			SetFlash(w, r, "success", "flash.settings_saved")
		}
	case "password-reset":
		reason := strings.TrimSpace(r.PostForm.Get("reason"))
		user, err := users.GetByID(id)
		if err != nil || !user.EmailVerified || len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		if err := RequestAPIUserPasswordReset(database.GetUsersStore(), &APIPasswordForgotRequest{Username: user.Username}, &APIPasswordResetContext{
			ClientIP: util.TrustedGetClientIP(r), FullHost: util.GetHostInfo(r).FullHost, Language: Lang(r),
		}); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		logSecurityAudit(r, "user.password_reset_sent", strconv.FormatInt(id, 10), "reason="+reason)
		SetFlash(w, r, "success", "flash.settings_saved")
	case "2fa/disable":
		user, err := users.GetByID(id)
		reason := strings.TrimSpace(r.PostForm.Get("reason"))
		if err != nil || r.PostForm.Get("confirm") != user.Username || len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			refusalStatus = http.StatusUnprocessableEntity
			break
		}
		if err := verifyModerationAdminActionProof(r); err != nil {
			SetFlash(w, r, "error", "errors.admin.admins.current_password_is_incorrect")
			refusalStatus = http.StatusUnauthorized
			break
		}
		passkeyCount, err := model.DisableModeratedUserMFA(r.Context(), database.GetUsersStore(), id)
		if errors.Is(err, model.ErrModeratedUserMFANotEnabled) {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			refusalStatus = http.StatusConflict
			break
		}
		if err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			refusalStatus = http.StatusInternalServerError
			break
		}
		logSecurityAudit(r, "user.mfa_disabled", strconv.FormatInt(id, 10), "reason="+reason)
		sendModeratedUserMFADisabledEmail(r, user, passkeyCount)
		SetFlash(w, r, "success", "flash.settings_saved")
	case "delete":
		db := database.GetUsersStore()
		var username string
		reason := r.PostForm.Get("reason")
		reason = strings.TrimSpace(reason)
		if err := database.QueryRowContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT username FROM users WHERE id=?`, id).Scan(&username); err != nil || r.PostForm.Get("confirm") != username || len([]rune(reason)) < 10 || len([]rune(reason)) > 500 {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		if err := (&PrivacyRequestHandler{Users: db}).rejectOrganizationOwner(r.Context(), id); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		purgeAt := time.Now().UTC().Add(30 * 24 * time.Hour)
		if err := softDeleteModeratedUser(r.Context(), db, id, purgeAt); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
			break
		}
		logSecurityAudit(r, "user.deleted", strconv.FormatInt(id, 10), "reason="+reason)
		SetFlash(w, r, "success", "flash.settings_saved")
		target = adminPagePath(r, "/moderation/users")
	default:
		SetFlash(w, r, "error", "flash.settings_save_failed")
	}
	if refusalStatus != 0 {
		renderAdminModerationUserPage(w, r, refusalStatus)
		return
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func verifyModerationAdminActionProof(r *http.Request) error {
	adminID := AdminID(r)
	if adminID <= 0 {
		return errAdminReauthenticationRequired
	}
	method := reqctx.GetString(r.Context(), "admin_auth_method")
	if method == "server_token" {
		return verifyOperatorTokenRotationProof(r, adminID, r.PostForm.Get("totp_code"), r.PostForm.Get("challenge_id"), []byte(r.PostForm.Get("credential")))
	}
	admin, err := (&model.AdminModel{Store: database.GetUsersStore()}).GetByID(adminID)
	if err != nil || admin == nil {
		return errAdminReauthenticationRequired
	}
	return VerifyAdminCredentialProof(r, database.GetUsersStore(), admin,
		r.PostForm.Get("current_password"), r.PostForm.Get("totp_code"),
		r.PostForm.Get("challenge_id"), []byte(r.PostForm.Get("credential")))
}

func renderModerationError(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.moderation.title"), "message": Translate(r, "errors.admin.core.failed_to_fetch_users"),
	}))
}
