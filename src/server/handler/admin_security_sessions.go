package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

type adminSecuritySession struct {
	ID         string    `json:"id"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	IP         string    `json:"ip"`
	UserAgent  string    `json:"user_agent"`
	Current    bool      `json:"current"`
}

func ListAdminSecuritySessions(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.passkey.not_authenticated"))
		return
	}
	sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
	sessions, err := sessionModel.GetActiveSessions(adminID)
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", Translate(r, "errors.admin.admins.failed_to_fetch_sessions"))
		return
	}
	currentID := currentAdminSessionID(r, sessionModel, adminID)
	items := make([]adminSecuritySession, 0, len(sessions))
	for _, session := range sessions {
		items = append(items, adminSecuritySession{
			ID: session.ID, CreatedAt: session.CreatedAt, LastSeenAt: session.LastUsedAt,
			IP: session.IPAddress, UserAgent: session.UserAgent, Current: session.ID == currentID,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"ok": true, "sessions": items})
}

func RevokeAdminSecuritySession(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		RespondError(w, r, http.StatusUnauthorized, "UNAUTHORIZED", Translate(r, "errors.passkey.not_authenticated"))
		return
	}
	sessionID := chi.URLParam(r, "id")
	sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
	err := sessionModel.RevokeOwnedSession(adminID, sessionID, currentAdminSessionID(r, sessionModel, adminID))
	switch {
	case errors.Is(err, model.ErrCurrentAdminSession):
		RespondError(w, r, http.StatusConflict, "CONFLICT", "The current admin session cannot be revoked")
		return
	case errors.Is(err, sql.ErrNoRows):
		RespondError(w, r, http.StatusNotFound, "NOT_FOUND", Translate(r, "error.not_found"))
		return
	case err != nil:
		RespondError(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "Unable to revoke admin session")
		return
	}
	logAdminSessionRevoked(r, adminID, sessionID)
	w.WriteHeader(http.StatusNoContent)
}

func currentAdminSessionID(r *http.Request, sessions *model.AdminSessionModel, adminID int64) string {
	cookie, err := r.Cookie(middleware.AdminSessionCookieName())
	if err != nil || cookie.Value == "" {
		return ""
	}
	session, err := sessions.GetSession(cookie.Value)
	if err != nil || session.AdminID != adminID {
		return ""
	}
	if !session.ExpiresAt.After(time.Now().UTC()) {
		return ""
	}
	return session.ID
}

func RevokeAdminSecuritySessionForm(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		http.Redirect(w, r, "/server/auth/login", http.StatusSeeOther)
		return
	}
	sessionModel := &model.AdminSessionModel{Store: database.GetServerStore()}
	sessionID := chi.URLParam(r, "id")
	err := sessionModel.RevokeOwnedSession(adminID, sessionID, currentAdminSessionID(r, sessionModel, adminID))
	if err == nil {
		logAdminSessionRevoked(r, adminID, sessionID)
	}
	admin := AdminUsername(r)
	target := adminPagePath(r, "/"+admin+"/profile/security/sessions")
	redirectAdminForm(w, r, target, "success.admin.session.revoked", "errors.admin.admins.failed_to_logout_sessions", err)
}

func logAdminSessionRevoked(r *http.Request, adminID int64, sessionID string) {
	db := database.GetServerStore()
	if db == nil {
		return
	}
	details, _ := json.Marshal(map[string]string{"revoked_by": fmt.Sprintf("%d", adminID)})
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `
		INSERT INTO audit_log
			(ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, status)
		VALUES (?, ?, 'admin', ?, 'admin.session_revoked', 'admin_session', ?, ?, ?, ?, 'success')
	`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now()), fmt.Sprintf("%d", adminID), sessionID, string(details), util.TrustedGetClientIP(r), r.UserAgent())
	if err != nil {
		log.Printf("audit log write failed: action=admin.session_revoked admin_id=%d error=%v", adminID, err)
	}
}
