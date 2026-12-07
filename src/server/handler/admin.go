package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/paths"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/util"
)

type AdminHandler struct {
	DB *database.Store
}

// User Management APIs

func (h *AdminHandler) ListUsers(w http.ResponseWriter, r *http.Request) {
	userModel := &model.UserModel{Store: h.DB}
	users, err := userModel.GetAll()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_users"))
		return
	}

	writeJSON(w, http.StatusOK, users)
}

func (h *AdminHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Role     string `json:"role"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		BadRequest(w, r, Translate(r, "errors.common.invalid_request_body"))
		return
	}

	// Normalize username first (per AI.md PART 22: validation accepts lowercase only)
	username := util.NormalizeUsername(req.Username)

	// Validate username
	if err := util.ValidateUsername(username); err != nil {
		BadRequest(w, r, err.Error())
		return
	}
	email := util.NormalizeEmail(req.Email)
	if err := util.ValidateEmail(email); err != nil {
		BadRequest(w, r, err.Error())
		return
	}
	if err := util.ValidateEmailWithBlocklist(email); err != nil {
		BadRequest(w, r, err.Error())
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "user"
	}
	if role != "admin" && role != "moderator" && role != "user" {
		BadRequest(w, r, "invalid user role")
		return
	}
	origin, err := directActivationOrigin(r)
	if err != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "PUBLIC_ORIGIN_REQUIRED", "A valid public origin is required to create an activation link")
		return
	}
	userModel := &model.UserModel{Store: h.DB}
	userID, token, err := userModel.CreatePendingActivationAccount(username, email, role)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			Conflict(w, r, "username or email already exists")
			return
		}
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_create_user"))
		return
	}
	basePath := ""
	if cfg := config.GetGlobalConfig(); cfg != nil {
		basePath = strings.Trim(cfg.Server.BaseURL, "/")
	}
	activationPath := "/server/auth/activate/" + url.PathEscape(token)
	if basePath != "" {
		activationPath = "/" + basePath + activationPath
	}
	activationURL := origin + activationPath
	delivery := "unavailable"
	var activationLink any = activationURL
	if err := sendUserActivationEmail(r, email, activationURL); err == nil {
		delivery = "sent"
		activationLink = nil
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": userID, "username": username, "email": util.MaskEmail(email),
		"status": "pending_activation", "activation_url": activationLink, "delivery": delivery,
	})
}

func (h *AdminHandler) UpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.core.invalid_user_id"))
		return
	}

	// Prevent modifying your own account
	currentUser, ok := middleware.GetCurrentUser(r)
	if !ok || currentUser == nil {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if currentUser.ID == id {
		Forbidden(w, r, Translate(r, "errors.admin.core.cannot_modify_your_own_account_credentials"))
		return
	}

	var req struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Role     string `json:"role"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	// Normalize username first (per AI.md PART 22: validation accepts lowercase only)
	username := util.NormalizeUsername(req.Username)

	// Validate username
	if err := util.ValidateUsername(username); err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	userModel := &model.UserModel{Store: h.DB}
	if err := userModel.UpdateUserProfile(id, username, req.Email, req.Role); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_update_user"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.admin.core.user_updated_successfully")})
}

func (h *AdminHandler) DeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.core.invalid_user_id"))
		return
	}

	// Prevent deleting yourself
	currentUser, ok := middleware.GetCurrentUser(r)
	if !ok || currentUser == nil {
		Unauthorized(w, r, Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	if currentUser.ID == id {
		BadRequest(w, r, Translate(r, "errors.admin.admins.cannot_delete_your_own_account"))
		return
	}

	userModel := &model.UserModel{Store: h.DB}
	if err := userModel.DeleteUserAccount(id); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_delete_user"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.admin.core.user_deleted_successfully")})
}

func (h *AdminHandler) UpdateUserPassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.core.invalid_user_id"))
		return
	}

	var req struct {
		Password string `json:"password"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	if len(req.Password) < 8 {
		BadRequest(w, r, Translate(r, "errors.admin.core.password_must_be_at_least_8_characters"))
		return
	}

	userModel := &model.UserModel{Store: h.DB}
	if err := userModel.UpdatePassword(id, req.Password); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_update_password"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.admin.core.password_updated_successfully")})
}

// Settings Management APIs

func (h *AdminHandler) ListSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := (&model.SettingsModel{}).List()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_settings"))
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (h *AdminHandler) GetSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")
	setting, err := (&model.SettingsModel{}).GetSetting(key)

	if err == sql.ErrNoRows {
		NotFound(w, r, Translate(r, "errors.admin.core.setting_not_found"))
		return
	}
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_setting"))
		return
	}

	writeJSON(w, http.StatusOK, setting)
}

func (h *AdminHandler) UpdateSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")

	var req struct {
		Value string `json:"value"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	if req.Value == "" {
		BadRequest(w, r, Translate(r, "errors.admin.core.value_is_required"))
		return
	}

	err := (&model.SettingsModel{}).SetString(key, req.Value)

	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_update_setting"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.admin.core.setting_updated_successfully")})
}

// API Token Management APIs

func (h *AdminHandler) ListTokens(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")

	var rows *sql.Rows
	var err error

	if userID != "" {
		uid, _ := strconv.Atoi(userID)
		tokenModel := &model.TokenModel{Store: h.DB}
		tokens, err := tokenModel.GetByUserID(uid)
		if err != nil {
			InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_tokens"))
			return
		}
		writeJSON(w, http.StatusOK, tokens)
		return
	}

	// Get all tokens for admin view - tokens lives in users.db (real UsersSchema)
	rows, err = database.QueryContext(context.Background(), database.GetUsersStore(), database.TimeoutComplexSelect, `
		SELECT t.id, t.owner_id, u.email, t.name, t.token_prefix, t.token_last4, t.created_at, t.last_used_at, t.expires_at
		FROM tokens t
		LEFT JOIN users u ON t.owner_id = u.id
		WHERE t.owner_type = 'user'
		ORDER BY t.created_at DESC
	`)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_tokens"))
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close admin token rows: %v", err)
		}
	}()

	// Timestamp columns are scanned as raw driver values and parsed with
	// dbtime rather than scanned straight into time.Time/sql.NullTime: rows
	// written as canonical UTC text and rows written by the driver's
	// local-zone time.Time.String() layout coexist on disk, and a direct
	// time.Time scan fails on whichever layout the driver does not recognise,
	// which previously dropped the whole token row from the listing.
	var tokens []map[string]interface{}
	for rows.Next() {
		var id, ownerID int
		var name, tokenPrefix, tokenLast4 string
		// email comes from a LEFT JOIN and is NULL when the owning account row
		// is missing, so it cannot be scanned into a plain string.
		var email sql.NullString
		var storedCreatedAt, storedLastUsedAt, storedExpiresAt interface{}

		if err := rows.Scan(&id, &ownerID, &email, &name, &tokenPrefix, &tokenLast4, &storedCreatedAt, &storedLastUsedAt, &storedExpiresAt); err != nil {
			InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_tokens"))
			return
		}

		token := map[string]interface{}{
			"id":           id,
			"user_id":      ownerID,
			"user_email":   email.String,
			"name":         name,
			"token_prefix": tokenPrefix,
			"token_masked": model.MaskToken(tokenPrefix, tokenLast4),
		}

		if createdAt, ok := dbtime.ParseStoredTimestamp(storedCreatedAt); ok {
			token["created_at"] = createdAt
		}
		if lastUsedAt, ok := dbtime.ParseStoredTimestamp(storedLastUsedAt); ok {
			token["last_used_at"] = lastUsedAt
		}
		if expiresAt, ok := dbtime.ParseStoredTimestamp(storedExpiresAt); ok {
			token["expires_at"] = expiresAt
		}

		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_tokens"))
		return
	}

	writeJSON(w, http.StatusOK, tokens)
}

func (h *AdminHandler) GenerateToken(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID int    `json:"user_id"`
		Name   string `json:"name"`
	}

	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		BadRequest(w, r, err.Error())
		return
	}

	if req.UserID == 0 || req.Name == "" {
		BadRequest(w, r, Translate(r, "errors.admin.core.user_id_and_name_are_required"))
		return
	}

	tokenModel := &model.TokenModel{Store: h.DB}
	token, err := tokenModel.CreateAPIToken(req.UserID, req.Name)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_generate_token"))
		return
	}

	writeJSON(w, http.StatusCreated, map[string]interface{}{
		"message": Translate(r, "success.admin.core.token_generated_successfully"),
		"token":   token,
	})
}

func (h *AdminHandler) RevokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.core.invalid_token_id"))
		return
	}

	tokenModel := &model.TokenModel{Store: h.DB}
	if err := tokenModel.DeleteAPIToken(id); err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_revoke_token"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"message": Translate(r, "success.admin.core.token_revoked_successfully")})
}

// ListOwnAdminTokens returns metadata only for tokens owned by the caller.
func (h *AdminHandler) ListOwnAdminTokens(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authenticated administrator is required")
		return
	}
	tokens, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).ListTokens(model.OwnerTypeAdmin, adminID)
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	for _, token := range tokens {
		token.Token = ""
		token.TokenHash = ""
	}
	RespondData(w, r, tokens)
}

// RotateOwnAdminToken replaces a token owned by the caller and reveals the new secret once.
func (h *AdminHandler) RotateOwnAdminToken(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authenticated administrator is required")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "token not found")
		return
	}
	token, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).RotateToken(id, model.OwnerTypeAdmin, adminID)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "token not found")
		return
	}
	RespondData(w, r, token)
}

// RevokeOwnAdminToken revokes only a token owned by the authenticated admin.
func (h *AdminHandler) RevokeOwnAdminToken(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "authenticated administrator is required")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "token not found")
		return
	}
	err = (&model.TokenModelV2{Store: database.GetUsersStore()}).DeleteToken(id, model.OwnerTypeAdmin, adminID)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "token not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Audit Log APIs

func (h *AdminHandler) ListAuditLogs(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if parsed, err := strconv.Atoi(l); err == nil && parsed > 0 && parsed <= 1000 {
			limit = parsed
		}
	}

	// audit_log's real columns are actor_id/resource_type/resource_id/timestamp
	// per src/database/server_schema.go, not user_id/resource/created_at.
	rows, err := database.QueryContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, `
		SELECT a.id, a.actor_type, a.actor_id, a.action, a.resource_type, a.resource_id,
		       a.details, a.ip_address, a.user_agent, a.timestamp
		FROM audit_log a
		ORDER BY a.timestamp DESC
		LIMIT ?
	`, limit)

	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_audit_logs"))
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close audit log rows: %v", err)
		}
	}()

	var logs []map[string]interface{}
	for rows.Next() {
		var id int
		var actorType, actorID, action, resourceType, resourceID, details, ipAddress, userAgent sql.NullString
		var timestamp time.Time

		if err := rows.Scan(&id, &actorType, &actorID, &action, &resourceType, &resourceID, &details, &ipAddress, &userAgent, &timestamp); err != nil {
			continue
		}

		logEntry := map[string]interface{}{
			"id":            id,
			"action":        action.String,
			"resource_type": resourceType.String,
			"resource_id":   resourceID.String,
			"details":       details.String,
			"ip_address":    ipAddress.String,
			"user_agent":    userAgent.String,
			"created_at":    timestamp,
		}

		if actorID.Valid {
			logEntry["actor_id"] = actorID.String
			logEntry["actor_type"] = actorType.String
		}

		logs = append(logs, logEntry)
	}

	writeJSON(w, http.StatusOK, logs)
}

func (h *AdminHandler) ClearAuditLogs(w http.ResponseWriter, r *http.Request) {
	// Default retention
	days := 30
	if d := r.URL.Query().Get("days"); d != "" {
		if parsed, err := strconv.Atoi(d); err == nil && parsed > 0 {
			days = parsed
		}
	}

	cutoff := time.Now().AddDate(0, 0, -days)
	result, err := database.ExecContext(context.Background(), database.GetServerStore(), database.TimeoutBulk, "DELETE FROM audit_log WHERE timestamp < ?", cutoff)
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_clear_logs"))
		return
	}

	affected, _ := result.RowsAffected()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"message": Translate(r, "success.admin.core.audit_logs_cleared_successfully"),
		"deleted": affected,
	})
}

// GetLogsStats returns audit log statistics
func (h *AdminHandler) GetLogsStats(w http.ResponseWriter, r *http.Request) {
	var totalLogs, errorLogs, successLogs, recentLogs int64

	// audit_log's real columns are status/timestamp (server_schema.go),
	// not success/created_at. Scan errors must be propagated, not swallowed.
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log").Scan(&totalLogs); err != nil {
		InternalError(w, r, fmt.Errorf("count total audit logs: %w", err).Error())
		return
	}

	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log WHERE status != 'success'").Scan(&errorLogs); err != nil {
		InternalError(w, r, fmt.Errorf("count error audit logs: %w", err).Error())
		return
	}
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log WHERE status = 'success'").Scan(&successLogs); err != nil {
		InternalError(w, r, fmt.Errorf("count success audit logs: %w", err).Error())
		return
	}

	// Get recent activity (last 24 hours).
	// The 24-hour cutoff is applied in Go: SQLite's datetime('now', '-1 day')
	// returns NULL for the local-zone layout the driver writes for a bound
	// time.Time, so those rows never counted as recent, and the function does
	// not exist on PostgreSQL or MySQL.
	recentRows, err := database.QueryContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, `
		SELECT timestamp
		FROM audit_log
		WHERE timestamp IS NOT NULL
	`)
	if err != nil {
		InternalError(w, r, fmt.Errorf("count recent audit logs: %w", err).Error())
		return
	}
	defer func() {
		if err := recentRows.Close(); err != nil {
			log.Printf("WARNING: failed to close recent audit rows: %v", err)
		}
	}()

	recentCutoff := time.Now().UTC().Add(-24 * time.Hour)

	for recentRows.Next() {
		var storedTimestamp interface{}
		if err := recentRows.Scan(&storedTimestamp); err != nil {
			InternalError(w, r, fmt.Errorf("count recent audit logs: %w", err).Error())
			return
		}

		entryTime, ok := dbtime.ParseStoredTimestamp(storedTimestamp)
		if !ok || entryTime.Before(recentCutoff) {
			continue
		}

		recentLogs++
	}
	if err := recentRows.Err(); err != nil {
		InternalError(w, r, fmt.Errorf("count recent audit logs: %w", err).Error())
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total":      totalLogs,
		"errors":     errorLogs,
		"success":    successLogs,
		"recent_24h": recentLogs,
	})
}

// GetTasksStats returns scheduled task statistics
func (h *AdminHandler) GetTasksStats(w http.ResponseWriter, r *http.Request) {
	var totalTasks, enabledTasks, disabledTasks, failedTasks int64

	// Get total count
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks").Scan(&totalTasks); err != nil {
		log.Printf("ERROR: GetTasksStats: failed to count total tasks: %v", err)
	}

	// Get counts by status
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks WHERE enabled = 1").Scan(&enabledTasks); err != nil {
		log.Printf("ERROR: GetTasksStats: failed to count enabled tasks: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks WHERE enabled = 0").Scan(&disabledTasks); err != nil {
		log.Printf("ERROR: GetTasksStats: failed to count disabled tasks: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM scheduler_tasks WHERE last_status = 'failed'").Scan(&failedTasks); err != nil {
		log.Printf("ERROR: GetTasksStats: failed to count failed tasks: %v", err)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"total":    totalTasks,
		"enabled":  enabledTasks,
		"disabled": disabledTasks,
		"failed":   failedTasks,
	})
}

// System Stats APIs

func (h *AdminHandler) GetSystemStats(w http.ResponseWriter, r *http.Request) {
	userModel := &model.UserModel{Store: h.DB}

	totalUsers, _ := userModel.Count()
	adminCount, _ := userModel.CountByRole("admin")

	var totalLocations, totalTokens, totalSessions, totalNotifications int
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM user_saved_locations").Scan(&totalLocations); err != nil {
		log.Printf("ERROR: GetSystemStats: failed to count saved locations: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM tokens").Scan(&totalTokens); err != nil {
		log.Printf("ERROR: GetSystemStats: failed to count tokens: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM user_sessions").Scan(&totalSessions); err != nil {
		log.Printf("ERROR: GetSystemStats: failed to count sessions: %v", err)
	}
	if err := database.QueryRowContext(context.Background(), database.GetUsersStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM user_notifications").Scan(&totalNotifications); err != nil {
		log.Printf("ERROR: GetSystemStats: failed to count notifications: %v", err)
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"users": map[string]interface{}{
			"total": totalUsers,
			"admin": adminCount,
			"user":  totalUsers - adminCount,
		},
		"locations":     totalLocations,
		"tokens":        totalTokens,
		"sessions":      totalSessions,
		"notifications": totalNotifications,
	})
}

// GetScheduledTasks returns status of all scheduled tasks
func (h *AdminHandler) GetScheduledTasks(w http.ResponseWriter, r *http.Request) {
	// The scheduler registers every task in scheduler_tasks (src/database/server_schema.go) on start
	rows, err := database.QueryContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, `
		SELECT name, schedule, enabled, last_run, next_run, last_status
		FROM scheduler_tasks
		ORDER BY name
	`)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.admin.core.failed_to_fetch_scheduled_tasks"), map[string]interface{}{"details": err.Error()})
		return
	}
	defer func() {
		if err := rows.Close(); err != nil {
			log.Printf("WARNING: failed to close scheduled task rows: %v", err)
		}
	}()

	var tasks []map[string]interface{}
	for rows.Next() {
		var taskName, schedule, lastStatus sql.NullString
		var enabled bool
		var lastRun, nextRun sql.NullInt64

		if err := rows.Scan(&taskName, &schedule, &enabled, &lastRun, &nextRun, &lastStatus); err != nil {
			continue
		}

		status := "disabled"
		if enabled {
			status = "success"
			if lastStatus.Valid && lastStatus.String != "" {
				status = lastStatus.String
			}
		}

		task := map[string]interface{}{
			"task_name": taskName.String,
			"name":      taskName.String,
			"status":    status,
			// Running state from scheduler (defaults to false)
			"running": false,
			"enabled": enabled,
		}

		if lastRun.Valid {
			task["last_run"] = time.Unix(lastRun.Int64, 0).UTC()
		}
		if nextRun.Valid {
			task["next_run"] = time.Unix(nextRun.Int64, 0).UTC()
		}

		// Use schedule as interval if available
		if schedule.Valid && schedule.String != "" {
			task["schedule"] = schedule.String
		}

		tasks = append(tasks, task)
	}

	// An empty table is an empty list, never null
	if len(tasks) == 0 {
		tasks = []map[string]interface{}{}
	}

	writeJSON(w, http.StatusOK, tasks)
}

// ShowSettingsPage renders the admin settings page
func (h *AdminHandler) ShowSettingsPage(w http.ResponseWriter, r *http.Request) {
	adminIDValue, exists := reqctx.GetValue(r.Context(), "admin_id")
	if !exists {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	adminID, ok := adminIDValue.(int)
	if !ok {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	adminModel := &model.AdminModel{Store: database.GetUsersStore()}
	admin, err := adminModel.GetByID(int64(adminID))
	if err != nil {
		http.Redirect(w, r, "/server/administration", http.StatusFound)
		return
	}

	// Load all settings
	settingsModel := &model.SettingsModel{Store: database.GetServerStore()}
	settings := make(map[string]interface{})

	// Server settings
	settings["server_title"] = settingsModel.GetString("server.title", "Weather")
	settings["server_tagline"] = settingsModel.GetString("server.tagline", "Your personal weather dashboard")
	settings["server_description"] = settingsModel.GetString("server.description", "A comprehensive platform for weather forecasts, moon phases, earthquakes, and hurricane tracking.")
	settings["server_port"] = settingsModel.GetInt("server.port", 64580)
	settings["server_mode"] = settingsModel.GetString("server.mode", "production")
	settings["server_fqdn"] = settingsModel.GetString("server.fqdn", "")
	settings["server_address"] = settingsModel.GetString("server.address", "[::]")
	settings["server_daemonize"] = settingsModel.GetBool("server.daemonize", false)
	settings["server_pidfile"] = settingsModel.GetBool("server.pidfile", true)
	// AI.md PART 5: the listen ports live in server.yml, not in the settings table
	listenHTTPPort, listenHTTPSPort := 0, 0
	if liveConfig := config.GetGlobalConfig(); liveConfig != nil && liveConfig.Server.Port != nil {
		if parsedHTTP, parsedHTTPS, parseErr := util.ParsePortSpec(fmt.Sprint(liveConfig.Server.Port)); parseErr == nil {
			listenHTTPPort, listenHTTPSPort = parsedHTTP, parsedHTTPS
		}
	}
	settings["server_http_port"] = listenHTTPPort
	settings["server_https_port"] = listenHTTPSPort
	settings["server_timezone"] = settingsModel.GetString("server.timezone", "America/New_York")
	settings["server_date_format"] = settingsModel.GetString("server.date_format", "US")
	settings["server_time_format"] = settingsModel.GetString("server.time_format", "12-hour")

	// Security settings
	settings["security_session_timeout"] = settingsModel.GetInt("security.session_timeout", 2592000)
	settings["security_max_login_attempts"] = settingsModel.GetInt("security.max_login_attempts", 5)
	settings["security_lockout_duration"] = settingsModel.GetInt("security.lockout_duration", 30)
	settings["security_password_min_length"] = settingsModel.GetInt("security.password_min_length", 8)

	// Features
	settings["features_registration_enabled"] = settingsModel.GetBool("features.registration_enabled", true)
	settings["features_api_enabled"] = settingsModel.GetBool("features.api_enabled", true)
	settings["features_weather_alerts"] = settingsModel.GetBool("features.weather_alerts", true)

	// Backup settings
	settings["backup_enabled"] = settingsModel.GetBool("backup.enabled", true)
	settings["backup_interval"] = settingsModel.GetInt("backup.interval", 6)
	settings["backup_retention"] = settingsModel.GetInt("backup.retention", 30)
	settings["backup_location"] = settingsModel.GetString("backup.location", paths.GetBackupDir())

	// Logging settings
	settings["logging_level"] = settingsModel.GetString("logging.level", "info")
	settings["logging_format"] = settingsModel.GetString("logging.format", "apache")
	settings["logging_access_log"] = settingsModel.GetBool("logging.access_log", true)
	settings["logging_error_log"] = settingsModel.GetBool("logging.error_log", true)
	settings["logging_audit_log"] = settingsModel.GetBool("logging.audit_log", true)
	settings["logging_rotation_days"] = settingsModel.GetInt("logging.rotation_days", 30)

	// SMTP settings
	settings["smtp_enabled"] = settingsModel.GetBool("smtp.enabled", false)
	settings["smtp_host"] = settingsModel.GetString("smtp.host", "")
	settings["smtp_port"] = settingsModel.GetInt("smtp.port", 587)
	settings["smtp_username"] = settingsModel.GetString("smtp.username", "")
	// The stored password is never sent back to the browser; only whether one is set
	settings["smtp_password_set"] = settingsModel.GetString("smtp.password", "") != ""
	settings["smtp_from_address"] = settingsModel.GetString("smtp.from_address", "")
	settings["smtp_from_name"] = settingsModel.GetString("smtp.from_name", "Weather")
	settings["smtp_use_tls"] = settingsModel.GetBool("smtp.use_tls", true)

	// SSL/TLS settings
	settings["ssl_enabled"] = settingsModel.GetBool("ssl.enabled", false)
	settings["ssl_cert_file"] = settingsModel.GetString("ssl.cert_file", "")
	settings["ssl_key_file"] = settingsModel.GetString("ssl.key_file", "")
	settings["ssl_acme_enabled"] = settingsModel.GetBool("ssl.acme_enabled", false)
	settings["ssl_acme_email"] = settingsModel.GetString("ssl.acme_email", "")
	settings["ssl_acme_provider"] = settingsModel.GetString("ssl.acme_provider", "letsencrypt")

	// Weather settings
	settings["weather_refresh_interval"] = settingsModel.GetInt("weather.refresh_interval", 1800)
	settings["weather_default_units"] = settingsModel.GetString("weather.default_units", "auto")
	settings["weather_cache_enabled"] = settingsModel.GetBool("weather.cache_enabled", true)
	var cacheConfigSettings map[string]interface{}
	cacheConfig := config.GetGlobalConfig()
	if cacheConfig == nil {
		defaults := config.DefaultCacheConfig()
		cacheConfigSettings = cacheConfigView(defaults)
	} else {
		cacheConfigSettings = cacheConfigView(cacheConfig.Server.Cache)
	}
	settings["alerts_enabled"] = settingsModel.GetBool("alerts.enabled", true)
	settings["alerts_check_interval"] = settingsModel.GetInt("alerts.check_interval", 900)

	// Notifications settings
	settings["notifications_enabled"] = settingsModel.GetBool("notifications.enabled", true)
	settings["notifications_queue_workers"] = settingsModel.GetInt("notifications.queue_workers", 4)
	settings["notifications_retry_max"] = settingsModel.GetInt("notifications.retry_max", 3)
	settings["notifications_retry_backoff"] = settingsModel.GetString("notifications.retry_backoff", "exponential")

	// CORS settings
	settings["cors_enabled"] = settingsModel.GetBool("cors.enabled", true)
	settings["cors_allowed_origins"] = settingsModel.GetString("cors.allowed_origins", "*")
	settings["cors_allow_credentials"] = settingsModel.GetBool("cors.allow_credentials", true)
	settings["cors_max_age"] = settingsModel.GetInt("cors.max_age", 43200)

	// Scheduler settings
	settings["scheduler_enabled"] = settingsModel.GetBool("scheduler.enabled", true)
	settings["scheduler_cleanup_sessions_interval"] = settingsModel.GetInt("scheduler.cleanup_sessions_interval", 3600)
	settings["scheduler_cleanup_audit_logs_days"] = settingsModel.GetInt("scheduler.cleanup_audit_logs_days", 90)
	settings["scheduler_cleanup_notifications_days"] = settingsModel.GetInt("scheduler.cleanup_notifications_days", 30)

	// Tor hidden service settings (TEMPLATE.md PART 32)
	settings["tor_enabled"] = settingsModel.GetBool("tor.enabled", true)
	settings["tor_onion_address"] = settingsModel.GetString("tor.onion_address", "")
	settings["tor_socks_port"] = settingsModel.GetInt("tor.socks_port", 9050)
	settings["tor_control_port"] = settingsModel.GetInt("tor.control_port", 9051)
	settings["tor_data_dir"] = settingsModel.GetString("tor.data_dir", "")

	// Historical weather settings (using Settings struct format for template compatibility)
	type HistorySettings struct {
		HistoryEnabled      bool
		HistoryDefaultYears int
		HistoryMinYears     int
		HistoryMaxYears     int
	}

	historySettings := HistorySettings{
		HistoryEnabled:      settingsModel.GetBool("history.enabled", true),
		HistoryDefaultYears: settingsModel.GetInt("history.default_years", 10),
		HistoryMinYears:     settingsModel.GetInt("history.min_years", 5),
		HistoryMaxYears:     settingsModel.GetInt("history.max_years", 50),
	}

	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_settings.tmpl", util.TemplateData(r, map[string]interface{}{
		"title":        Translate(r, "admin.server_settings"),
		"user":         admin,
		"settings":     settings,
		"cache_config": cacheConfigSettings,
		"Settings":     historySettings,
		"dropin_owned": dropinOwnedSettings(),
	}))
}

// dropinOwnedSetting is one server.yml key that a yaml.d drop-in owns.
type dropinOwnedSetting struct {
	Key  string
	File string
}

// dropinOwnedSettings lists every setting a yaml.d drop-in sets, sorted by key,
// so the settings page can show them as read-only with the file that owns them
// (AI.md PART 5: "set by yaml.d/20-mail.yml").
func dropinOwnedSettings() []dropinOwnedSetting {
	sources := config.GetLayerReport().Sources
	owned := make([]dropinOwnedSetting, 0, len(sources))
	for key, file := range sources {
		owned = append(owned, dropinOwnedSetting{Key: key, File: file})
	}
	sort.Slice(owned, func(i, j int) bool { return owned[i].Key < owned[j].Key })
	return owned
}
