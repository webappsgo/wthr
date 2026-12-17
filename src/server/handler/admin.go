package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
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
	"github.com/webappsgo/wthr/src/server/route"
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

	items := make(route.AdminUserListResponse, 0, len(users))
	for _, user := range users {
		items = append(items, route.AdminUserListItem{
			ID: user.ID, Username: user.Username, DisplayName: user.DisplayName, Email: util.MaskEmail(user.Email),
			AccountStatus: user.AccountStatus, IsActive: user.IsActive, IsBanned: user.IsBanned,
			Role: user.Role, TwoFactorEnabled: user.TwoFactorEnabled, AvatarURL: user.AvatarURL,
			Bio: user.Bio, CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt, LastLoginAt: user.LastLoginAt,
		})
	}
	writeJSON(w, http.StatusOK, items)
}

// CreateUser creates a passwordless pending regular-user account and returns
// an activation link once for email delivery or manual sharing.
// @Summary Create a passwordless user account
// @Description Creates a pending account and a single-use 24-hour activation link. Sends the link when SMTP is enabled; otherwise returns it for manual delivery. The admin never sets the password.
// @Tags Admin Users
// @Accept json
// @Produce json
// @Param body body map[string]interface{} true "Username, email, and optional regular-user role"
// @Success 201 {object} map[string]interface{} "Pending activation and delivery status"
// @Failure 400 {object} map[string]interface{} "Invalid account details"
// @Failure 409 {object} map[string]interface{} "Username or email already exists"
// @Router /api/v1/server/{admin_path}/users [post]
func (h *AdminHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	var req route.AdminCreateUserRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		BadRequest(w, r, Translate(r, "errors.common.invalid_request_body"))
		return
	}

	// Normalize username first (per AI.md requirements: validation accepts lowercase only)
	username := util.NormalizeUsername(req.Username)

	// Validate username
	if err := util.ValidateUsername(username); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_username"))
		return
	}
	email := util.NormalizeEmail(req.Email)
	if err := util.ValidateEmail(email); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_email"))
		return
	}
	if err := util.ValidateEmailWithBlocklist(email); err != nil {
		BadRequest(w, r, Translate(r, "errors.admin.admins.invalid_email"))
		return
	}
	role := strings.TrimSpace(req.Role)
	if role == "" {
		role = "user"
	}
	normalizedRole, roleErr := model.NormalizeRoleName(role)
	if roleErr != nil {
		BadRequest(w, r, Translate(r, "errors.admin.users.invalid_role"))
		return
	}
	role = normalizedRole
	switch role {
	case "admin", "moderator", "user":
	default:
		BadRequest(w, r, Translate(r, "errors.admin.users.invalid_role"))
		return
	}
	if _, roleErr = (&model.RoleModel{Store: h.DB}).IDByName(role); roleErr != nil {
		BadRequest(w, r, Translate(r, "errors.admin.users.role_not_found"))
		return
	}
	origin, err := directActivationOrigin(r)
	if err != nil {
		RespondError(w, r, http.StatusServiceUnavailable, "PUBLIC_ORIGIN_REQUIRED", Translate(r, "errors.admin.users.public_origin_required"))
		return
	}
	userModel := &model.UserModel{Store: h.DB}
	userID, token, err := userModel.CreatePendingActivationAccount(username, email, role)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			Conflict(w, r, Translate(r, "errors.admin.users.username_or_email_exists"))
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
	var activationURLValue *string
	if value, ok := activationLink.(string); ok {
		activationURLValue = &value
	}
	writeJSON(w, http.StatusCreated, route.AdminCreateUserResponse{
		ID: userID, Username: username, Email: util.MaskEmail(email),
		Status: "pending_activation", ActivationURL: activationURLValue, Delivery: delivery,
	})
}

// Settings Management APIs

func (h *AdminHandler) ListSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := (&model.SettingsModel{}).List()
	if err != nil {
		InternalError(w, r, Translate(r, "errors.admin.core.failed_to_fetch_settings"))
		return
	}
	response := make([]route.AdminSettingResponse, 0, len(settings))
	for _, setting := range settings {
		response = append(response, adminSettingResponse(setting))
	}
	writeJSON(w, http.StatusOK, response)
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

	writeJSON(w, http.StatusOK, adminSettingResponse(setting))
}

func (h *AdminHandler) UpdateSetting(w http.ResponseWriter, r *http.Request) {
	key := chi.URLParam(r, "key")

	var req route.AdminSettingUpdateRequest
	if err := decodeAdminSettingUpdate(w, r, &req); err != nil {
		BadRequest(w, r, Translate(r, "errors.invalid_request"))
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

	writeJSON(w, http.StatusOK, route.AdminSettingUpdateResponse{
		Message: Translate(r, "success.admin.core.setting_updated_successfully"),
	})
}

func adminSettingResponse(setting *model.Setting) route.AdminSettingResponse {
	value := setting.Value
	if config.CanonicalConfigOwner(setting.Key) == "secrets.yml" {
		value = ""
	}
	return route.AdminSettingResponse{
		ID:          setting.ID,
		Key:         setting.Key,
		Value:       value,
		Type:        setting.Type,
		Description: setting.Description,
		Category:    setting.Category,
		CreatedAt:   setting.CreatedAt,
		UpdatedAt:   setting.UpdatedAt,
	}
}

func decodeAdminSettingUpdate(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request body must contain one JSON object")
	}
	return nil
}

// ListOwnAdminTokens returns metadata only for tokens owned by the caller.
func (h *AdminHandler) ListOwnAdminTokens(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	tokens, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).ListTokens(model.OwnerTypeAdmin, adminID)
	if err != nil {
		InternalErrorCause(w, r, "load admin tokens", err)
		return
	}
	items := make([]route.AdminTokenMetadata, 0, len(tokens))
	for _, token := range tokens {
		items = append(items, adminTokenMetadata(token))
	}
	RespondData(w, r, items)
}

// RotateOwnAdminToken replaces a token owned by the caller and reveals the new secret once.
func (h *AdminHandler) RotateOwnAdminToken(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "token_id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.admins.token_not_found"))
		return
	}
	token, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).RotateToken(id, model.OwnerTypeAdmin, adminID)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.admins.token_not_found"))
		return
	}
	if err := writeAdminTokenAudit(r, adminID, id, "token.rotated"); err != nil {
		util.LogError("audit: admin token %d was rotated but the audit entry could not be recorded: %v", id, err)
	}
	metadata := adminTokenMetadata(token)
	RespondData(w, r, route.AdminTokenRotationResponse{
		ID: metadata.ID, Name: metadata.Name, IsLoginToken: metadata.IsLoginToken, Prefix: metadata.Prefix,
		Scopes: metadata.Scopes, CreatedAt: metadata.CreatedAt,
		LastUsedAt: metadata.LastUsedAt, ExpiresAt: metadata.ExpiresAt,
		RevokedAt: metadata.RevokedAt, Token: token.Token,
	})
}

// RotateOwnAdminTokenForm rotates an owned token and displays its secret once.
func (h *AdminHandler) RotateOwnAdminTokenForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminTokensPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminTokensPage(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	if AdminID(r) <= 0 {
		renderAdminTokensPage(w, r, http.StatusUnauthorized, "errors.admin.admins.not_authenticated")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "token_id"), 10, 64)
	if err != nil || id <= 0 {
		renderAdminTokensPage(w, r, http.StatusNotFound, "errors.admin.admins.token_not_found")
		return
	}
	token, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).RotateToken(id, model.OwnerTypeAdmin, AdminID(r))
	if err != nil {
		renderAdminTokensPage(w, r, http.StatusNotFound, "errors.admin.admins.token_not_found")
		return
	}
	if err := writeAdminTokenAudit(r, AdminID(r), id, "token.rotated"); err != nil {
		util.LogError("audit: admin token %d was rotated but the audit entry could not be recorded: %v", id, err)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	middleware.RenderHTML(w, r, http.StatusOK, "admin/token_created.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.tokens.new_token_heading"), "page": "tokens", "new_token": token.Token,
	}))
}

func adminTokenMetadata(token *model.Token) route.AdminTokenMetadata {
	if token == nil {
		return route.AdminTokenMetadata{}
	}
	var scopes []string
	if token.Scope != "" {
		scopes = []string{token.Scope}
	}
	return route.AdminTokenMetadata{
		ID: token.ID, Name: token.Name, IsLoginToken: token.IsLoginToken, Prefix: token.TokenPrefix,
		Scopes: scopes, CreatedAt: token.CreatedAt, LastUsedAt: token.LastUsedAt,
		ExpiresAt: token.ExpiresAt,
	}
}

// RevokeOwnAdminToken revokes only a token owned by the authenticated admin.
func (h *AdminHandler) RevokeOwnAdminToken(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.admin.admins.not_authenticated"))
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "token_id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.admins.token_not_found"))
		return
	}
	err = (&model.TokenModelV2{Store: database.GetUsersStore()}).DeleteToken(id, model.OwnerTypeAdmin, adminID)
	if err != nil {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "errors.admin.admins.token_not_found"))
		return
	}
	if err := writeAdminTokenAudit(r, adminID, id, "token.revoked"); err != nil {
		util.LogError("audit: admin token %d was revoked but the audit entry could not be recorded: %v", id, err)
	}
	clearSiteDataOnTokenRevocation(w)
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
		InternalErrorCause(w, r, "count total audit logs", err)
		return
	}

	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log WHERE status != 'success'").Scan(&errorLogs); err != nil {
		InternalErrorCause(w, r, "count error audit logs", err)
		return
	}
	if err := database.QueryRowContext(context.Background(), database.GetServerStore(), database.TimeoutSimpleSelect, "SELECT COUNT(*) FROM audit_log WHERE status = 'success'").Scan(&successLogs); err != nil {
		InternalErrorCause(w, r, "count successful audit logs", err)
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
		InternalErrorCause(w, r, "count recent audit logs", err)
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
			InternalErrorCause(w, r, "scan recent audit logs", err)
			return
		}

		entryTime, ok := dbtime.ParseStoredTimestamp(storedTimestamp)
		if !ok || entryTime.Before(recentCutoff) {
			continue
		}

		recentLogs++
	}
	if err := recentRows.Err(); err != nil {
		InternalErrorCause(w, r, "read recent audit logs", err)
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
		LogErrorCause(r, "fetch scheduled tasks", err)
		RespondError(w, r, http.StatusInternalServerError, ErrInternal, Translate(r, "errors.admin.core.failed_to_fetch_scheduled_tasks"))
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
