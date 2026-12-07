package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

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
	filtered := make([]*model.User, 0, len(users))
	for _, user := range users {
		if searchQuery != "" && !strings.Contains(strings.ToLower(user.Username+" "+user.Email+" "+user.DisplayName), searchQuery) {
			continue
		}
		if status == "active" && (!user.IsActive || user.IsBanned) || status == "disabled" && user.IsActive && !user.IsBanned {
			continue
		}
		filtered = append(filtered, user)
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_moderation.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.moderation.title"), "page": "moderation-users", "users": filtered,
		"query": query, "status": status, "flash": TakeFlash(w, r),
	}))
}

// AdminModerationImpersonateUser starts a separate, short-lived user session.
// The existing admin session remains in its own cookie and is never copied to
// user request context or the user session record.
func AdminModerationImpersonateUser(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !middleware.ValidateCSRFRequest(r) {
		http.Error(w, "Invalid request", http.StatusForbidden)
		return
	}
	adminID := AdminID(r)
	if adminID <= 0 {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	userID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || userID <= 0 {
		http.NotFound(w, r)
		return
	}
	user, err := (&model.UserModel{Store: database.GetUsersStore()}).GetByID(userID)
	if err != nil || !user.IsActive || user.IsBanned || user.Role == "admin" {
		http.NotFound(w, r)
		return
	}
	const lifetime = 15 * time.Minute
	sessions := &model.SessionModel{Store: database.GetUsersStore()}
	session, err := sessions.CreateSession(user.ID, int(lifetime.Seconds()))
	if err != nil {
		http.Error(w, "Unable to start impersonation", http.StatusInternalServerError)
		return
	}
	if err := sessions.UpdateData(session.ID, map[string]interface{}{
		"admin_impersonation": true,
		"admin_id":            adminID,
		"target_user_id":      user.ID,
		"started_at":          time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		if deleteErr := sessions.DeleteSession(session.ID); deleteErr != nil {
			util.LogError("impersonation start: unable to remove partial user session for target %d: %v", user.ID, deleteErr)
		}
		http.Error(w, "Unable to start impersonation", http.StatusInternalServerError)
		return
	}
	if err := writeImpersonationAudit(r, adminID, user.ID, "start", "success"); err != nil {
		if deleteErr := sessions.DeleteSession(session.ID); deleteErr != nil {
			util.LogError("impersonation start: unable to remove unaudited user session for target %d: %v", user.ID, deleteErr)
		}
		util.LogError("audit: unable to record impersonation start for admin %d and user %d: %v", adminID, user.ID, err)
		http.Error(w, "Unable to record impersonation", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, middleware.NewSessionCookie(r, middleware.SessionAccountUser, session.ID, lifetime))
	http.Redirect(w, r, "/users/dashboard", http.StatusSeeOther)
}

// StopUserImpersonation revokes only the marked user session and redirects to
// the still-authenticated admin panel. The separate admin cookie is untouched.
func StopUserImpersonation(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || !middleware.ValidateCSRFRequest(r) {
		http.Error(w, "Invalid request", http.StatusForbidden)
		return
	}
	cookie, err := r.Cookie(middleware.UserSessionCookieName())
	if err != nil || cookie.Value == "" {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	sessions := &model.SessionModel{Store: database.GetUsersStore()}
	session, err := sessions.GetByID(cookie.Value)
	if err != nil || !isAdminImpersonationSession(session) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	adminID, adminOK := numericSessionValue(session.Data["admin_id"])
	targetID, targetOK := numericSessionValue(session.Data["target_user_id"])
	if !adminOK || !targetOK || targetID != int64(session.UserID) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if err := sessions.DeleteSession(cookie.Value); err != nil {
		util.LogError("impersonation stop: unable to revoke user session for target %d: %v", targetID, err)
		http.Error(w, "Unable to stop impersonation", http.StatusInternalServerError)
		return
	}
	http.SetCookie(w, middleware.ClearSessionCookie(r, middleware.SessionAccountUser))
	if err := writeImpersonationAudit(r, adminID, targetID, "stop", "success"); err != nil {
		util.LogError("audit: unable to record impersonation stop for admin %d and user %d: %v", adminID, targetID, err)
	}
	adminPath := "/server/administration"
	if cfg, cfgErr := config.CurrentConfig(); cfgErr == nil && cfg != nil {
		adminPath = "/server/" + cfg.GetAdminPath()
	}
	http.Redirect(w, r, adminPath, http.StatusSeeOther)
}

func isAdminImpersonationSession(session *model.Session) bool {
	return session != nil && session.Data != nil && session.Data["admin_impersonation"] == true
}

func numericSessionValue(value interface{}) (int64, bool) {
	switch number := value.(type) {
	case int:
		return int64(number), number > 0
	case int64:
		return number, number > 0
	case float64:
		return int64(number), number > 0 && number == float64(int64(number))
	default:
		return 0, false
	}
}

func writeImpersonationAudit(r *http.Request, adminID, targetID int64, phase, status string) error {
	details, err := json.Marshal(map[string]interface{}{"phase": phase, "admin_id": adminID, "target_user_id": targetID})
	if err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), database.GetServerStore(), database.TimeoutWrite, `
		INSERT INTO audit_log (ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, source, status)
		VALUES (?, ?, 'admin', ?, ?, 'user', ?, ?, ?, ?, 'web', ?)
	`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now()), strconv.FormatInt(adminID, 10),
		"admin.user.impersonate", strconv.FormatInt(targetID, 10), string(details),
		util.TrustedGetClientIP(r), r.UserAgent(), status)
	return err
}

// ShowAdminModerationUserPage renders the selected user's profile and coarse
// authentication activity without exposing session identifiers or IP data.
func ShowAdminModerationUserPage(w http.ResponseWriter, r *http.Request) {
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
	activities, err := moderationUserActivity(id)
	if err != nil {
		renderModerationError(w, r)
		return
	}
	middleware.RenderHTML(w, r, http.StatusOK, "admin/admin_user_detail.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.user_detail.title"), "page": "moderation-users", "user": user,
		"activities": activities, "flash": TakeFlash(w, r),
	}))
}

func moderationUserActivity(userID int64) ([]map[string]interface{}, error) {
	rows, err := database.QueryContext(context.Background(), database.GetUsersStore(), database.TimeoutComplexSelect,
		"SELECT event_type, result, occurred_at FROM user_activity WHERE user_id = ? ORDER BY occurred_at DESC LIMIT 20", userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	activities := make([]map[string]interface{}, 0)
	for rows.Next() {
		var eventType, result string
		var raw interface{}
		if err := rows.Scan(&eventType, &result, &raw); err != nil {
			return nil, err
		}
		occurredAt, _ := dbtime.ParseStoredTimestamp(raw)
		activities = append(activities, map[string]interface{}{
			"event_type":  eventType + " (" + result + ")",
			"occurred_at": occurredAt.UTC().Format(time.RFC3339),
		})
	}
	return activities, rows.Err()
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
		InternalError(w, r, err.Error())
		return
	}
	logins := make([]map[string]interface{}, 0)
	for rows.Next() {
		var event, status string
		var raw interface{}
		if err := rows.Scan(&event, &status, &raw); err != nil {
			_ = rows.Close()
			InternalError(w, r, err.Error())
			return
		}
		at, _ := dbtime.ParseStoredTimestamp(raw)
		logins = append(logins, map[string]interface{}{"event": event, "result": status, "timestamp": at.UTC().Format(time.RFC3339)})
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		InternalError(w, r, err.Error())
		return
	}
	_ = rows.Close()
	cutoff := time.Now().UTC().AddDate(0, 0, -29)
	activityRows, err := database.QueryContext(r.Context(), db, database.TimeoutSimpleSelect, `SELECT activity_date,api_request_count FROM user_activity_daily WHERE user_id=? AND activity_date>=?`, id, cutoff.Format("2006-01-02"))
	if err != nil {
		InternalError(w, r, err.Error())
		return
	}
	counts := map[string]int{}
	for day := 0; day < 30; day++ {
		counts[cutoff.AddDate(0, 0, day).Format("2006-01-02")] = 0
	}
	for activityRows.Next() {
		var day string
		var count int
		if err := activityRows.Scan(&day, &count); err != nil {
			_ = activityRows.Close()
			InternalError(w, r, err.Error())
			return
		}
		counts[day] = count
	}
	if err := activityRows.Err(); err != nil {
		_ = activityRows.Close()
		InternalError(w, r, err.Error())
		return
	}
	_ = activityRows.Close()
	profile := map[string]interface{}{"id": user.ID, "username": user.Username, "display_name": user.DisplayName, "email": user.Email, "account_status": user.AccountStatus, "role": user.Role, "is_active": user.IsActive, "is_banned": user.IsBanned, "email_verified": user.EmailVerified, "created_at": user.CreatedAt, "updated_at": user.UpdatedAt, "last_login_at": user.LastLoginAt}
	RespondData(w, r, map[string]interface{}{"user": profile, "recent_login_events": logins, "daily_api_requests": counts})
}

// DeleteModerationUserAPI soft-deletes an account after exact typed confirmation.
func DeleteModerationUserAPI(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", "user not found")
		return
	}
	var input struct {
		Confirm  bool   `json:"confirm"`
		Username string `json:"username"`
		Reason   string `json:"reason"`
	}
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
			writeJSON(w, http.StatusConflict, map[string]interface{}{"ok": false, "error": "ORG_OWNERSHIP_TRANSFER_REQUIRED", "message": "transfer or delete owned organizations before deleting this account", "org_slugs": orgs})
			return
		}
		InternalError(w, r, err.Error())
		return
	}
	purgeAt := time.Now().UTC().Add(30 * 24 * time.Hour)
	if err := softDeleteModeratedUser(r.Context(), db, id, purgeAt); err != nil {
		InternalError(w, r, err.Error())
		return
	}
	purgeAfter := purgeAt.Format(time.RFC3339)
	logSecurityAudit(r, "user.deleted", strconv.FormatInt(id, 10), "reason="+input.Reason)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "data": map[string]interface{}{"id": strconv.FormatInt(id, 10), "status": "deleted", "purge_after": purgeAfter}})
}

func softDeleteModeratedUser(ctx context.Context, db *database.Store, id int64, purgeAt time.Time) error {
	if db == nil || id <= 0 {
		return fmt.Errorf("users database and valid user id are required")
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
		http.Error(w, "Invalid request", http.StatusForbidden)
		return
	}
	users := &model.UserModel{Store: database.GetUsersStore()}
	target := adminPagePath(r, "/moderation/users/"+strconv.FormatInt(id, 10))
	action := r.FormValue("action")
	switch action {
	case "disable", "enable":
		if err := users.SetActive(id, action == "enable"); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else {
			SetFlash(w, r, "success", "flash.settings_saved")
		}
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
	case "revoke_sessions":
		if err := (&model.UserSessionModel{Store: database.GetUsersStore()}).DeleteAllSessionsForUser(id); err != nil {
			SetFlash(w, r, "error", "flash.settings_save_failed")
		} else {
			SetFlash(w, r, "success", "flash.settings_saved")
		}
	default:
		SetFlash(w, r, "error", "flash.settings_save_failed")
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

func renderModerationError(w http.ResponseWriter, r *http.Request) {
	middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.moderation.title"), "message": Translate(r, "errors.admin.core.failed_to_fetch_users"),
	}))
}
