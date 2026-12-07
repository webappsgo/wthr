package handler

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

type AdminInvitesAPIHandler struct {
	DB *database.Store
}

type adminInviteListItem struct {
	ID        int64      `json:"id"`
	Status    string     `json:"status"`
	UseCount  int        `json:"use_count"`
	MaxUses   int        `json:"max_uses"`
	ExpiresAt *time.Time `json:"expires_at"`
	CreatedAt *time.Time `json:"created_at"`
}

func NewAdminInvitesAPIHandler() *AdminInvitesAPIHandler {
	return &AdminInvitesAPIHandler{DB: database.GetUsersStore()}
}

func (h *AdminInvitesAPIHandler) List(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		InternalError(w, r, "invite storage is unavailable")
		return
	}
	rows, err := database.QueryContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
		SELECT rowid, used_at, expires_at, created_at, revoked_at
		FROM admin_invites WHERE invited_by = ? ORDER BY created_at DESC
	`, adminID)
	if err != nil {
		InternalError(w, r, "failed to list administrator invites")
		return
	}
	defer func() { _ = rows.Close() }()
	items := make([]adminInviteListItem, 0)
	now := time.Now().UTC()
	for rows.Next() {
		var item adminInviteListItem
		var usedAt, expiresAt, createdAt, revokedAt interface{}
		if err := rows.Scan(&item.ID, &usedAt, &expiresAt, &createdAt, &revokedAt); err != nil {
			InternalError(w, r, "failed to read administrator invites")
			return
		}
		item.MaxUses = 1
		item.Status = "active"
		if dbtime.IsAfter(expiresAt, now) {
			if parsed, ok := dbtime.ParseStoredTimestamp(expiresAt); ok {
				item.ExpiresAt = &parsed
			}
		} else {
			item.Status = "expired"
		}
		if parsed, ok := dbtime.ParseStoredTimestamp(createdAt); ok {
			item.CreatedAt = &parsed
		}
		if usedAt != nil {
			item.UseCount = 1
			item.Status = "used"
		}
		if revokedAt != nil {
			item.Status = "revoked"
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		InternalError(w, r, "failed to read administrator invites")
		return
	}
	RespondData(w, r, map[string]interface{}{"invites": items})
}

func (h *AdminInvitesAPIHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	adminID := AdminID(r)
	if adminID <= 0 {
		Unauthorized(w, r, "administrator authentication required")
		return
	}
	if h == nil || h.DB == nil {
		InternalError(w, r, "invite storage is unavailable")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		NotFound(w, r, "invite not found")
		return
	}
	now := dbtime.FormatSQLTimestamp(time.Now().UTC())
	result, err := database.ExecContext(context.Background(), h.DB, database.TimeoutWrite, `
		UPDATE admin_invites SET revoked_at = ?, used_at = COALESCE(used_at, ?)
		WHERE rowid = ? AND invited_by = ? AND used_at IS NULL AND revoked_at IS NULL
	`, now, now, id, adminID)
	if err != nil {
		InternalError(w, r, "failed to revoke administrator invite")
		return
	}
	changed, err := result.RowsAffected()
	if err != nil {
		InternalError(w, r, "failed to revoke administrator invite")
		return
	}
	if changed != 1 {
		var exists int
		lookupErr := database.QueryRowContext(context.Background(), h.DB, database.TimeoutSimpleSelect, `
			SELECT 1 FROM admin_invites WHERE rowid = ? AND invited_by = ?
		`, id, adminID).Scan(&exists)
		if lookupErr != nil {
			if lookupErr == sql.ErrNoRows {
				NotFound(w, r, "invite not found")
				return
			}
			InternalError(w, r, "failed to read administrator invite")
			return
		}
	}
	RespondSuccess(w, r, "administrator invite revoked", map[string]interface{}{"status": "revoked"})
}
