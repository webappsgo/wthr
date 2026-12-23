package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oklog/ulid/v2"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/util"
)

type adminTokenRow struct {
	ID           int64
	Name         string
	IsLoginToken bool
	Masked       string
	CreatedAt    string
	LastUsedAt   string
	ExpiresAt    string
}

// ShowAdminTokensPage renders the signed-in administrator's API tokens.
func ShowAdminTokensPage(w http.ResponseWriter, r *http.Request) {
	renderAdminTokensPage(w, r, http.StatusOK, "")
}

func renderAdminTokensPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	adminID := AdminID(r)
	tokens, err := (&model.TokenModelV2{Store: database.GetUsersStore()}).ListTokens(model.OwnerTypeAdmin, int64(adminID))
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title": Translate(r, "admin.tokens.title"), "message": Translate(r, "errors.admin.core.failed_to_fetch_tokens"),
		}))
		return
	}
	rows := make([]adminTokenRow, 0, len(tokens))
	for _, item := range tokens {
		row := adminTokenRow{ID: item.ID, Name: item.Name, IsLoginToken: item.IsLoginToken, Masked: item.TokenMasked, CreatedAt: util.FormatTimestamp(r, item.CreatedAt, "datetime-zone")}
		if item.LastUsedAt != nil {
			row.LastUsedAt = util.FormatTimestamp(r, *item.LastUsedAt, "datetime-zone")
		}
		if item.ExpiresAt != nil {
			row.ExpiresAt = util.FormatTimestamp(r, *item.ExpiresAt, "datetime-zone")
		}
		rows = append(rows, row)
	}
	middleware.RenderHTML(w, r, status, "admin/tokens.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.tokens.title"), "page": "tokens", "tokens": rows, "flash": TakeFlash(w, r),
		"form_error": func() string {
			if errorKey == "" {
				return ""
			}
			return Translate(r, errorKey)
		}(),
	}))
}

// RevokeOwnAdminTokenForm revokes one token belonging to the signed-in admin.
func RevokeOwnAdminTokenForm(w http.ResponseWriter, r *http.Request) {
	back := adminPagePath(r, "/security/tokens")
	if err := r.ParseForm(); err != nil {
		renderAdminTokensPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	if !middleware.ValidateCSRFRequest(r) {
		renderAdminTokensPage(w, r, http.StatusForbidden, "errors.forbidden")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "token_id"), 10, 64)
	if err != nil || id <= 0 || AdminID(r) <= 0 {
		renderAdminTokensPage(w, r, http.StatusNotFound, "errors.admin.admins.token_not_found")
		return
	} else {
		err = (&model.TokenModelV2{Store: database.GetUsersStore()}).DeleteToken(id, model.OwnerTypeAdmin, int64(AdminID(r)))
	}
	if err != nil {
		renderAdminTokensPage(w, r, http.StatusNotFound, "errors.admin.admins.token_not_found")
		return
	}
	clearSiteDataOnTokenRevocation(w)
	if auditErr := writeAdminTokenAudit(r, AdminID(r), id, "token.revoked"); auditErr != nil {
		util.LogError("audit: token %d was revoked but the audit entry could not be recorded: %v", id, auditErr)
	}
	SetFlash(w, r, "success", "flash.settings_saved")
	http.Redirect(w, r, back, http.StatusSeeOther)
}

func writeAdminTokenAudit(r *http.Request, adminID, tokenID int64, action string) error {
	details, err := json.Marshal(map[string]interface{}{"owner_type": model.OwnerTypeAdmin, "token_id": tokenID})
	if err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), database.GetServerStore(), database.TimeoutWrite, `
		INSERT INTO audit_log (ulid, timestamp, actor_type, actor_id, action, resource_type, resource_id, details, ip_address, user_agent, source, status)
		VALUES (?, ?, 'admin', ?, ?, 'token', ?, ?, ?, ?, 'web', 'success')
	`, ulid.Make().String(), dbtime.FormatSQLTimestamp(time.Now()), strconv.FormatInt(adminID, 10), action,
		strconv.FormatInt(tokenID, 10), string(details), util.TrustedGetClientIP(r), r.UserAgent())
	return err
}
