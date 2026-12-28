package handler

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

// ShowServerAdminsPage renders only the signed-in admin's details and the
// aggregate account count, matching the admin privacy rules in AI.md requirements.
func ShowServerAdminsPage(w http.ResponseWriter, r *http.Request) {
	renderServerAdminsPage(w, r, http.StatusOK, "", "")
}

// RenderServerAdminInviteResult renders the one-use invite URL in the POST response.
func RenderServerAdminInviteResult(w http.ResponseWriter, r *http.Request, inviteURL string) bool {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	return renderServerAdminsPage(w, r, http.StatusOK, "", inviteURL)
}

// RenderServerAdminsFormError renders the current admin page after a refused form action.
func RenderServerAdminsFormError(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	renderServerAdminsPage(w, r, status, errorKey, "")
}

func renderServerAdminsPage(w http.ResponseWriter, r *http.Request, status int, errorKey, inviteURL string) bool {
	admins := &model.AdminModel{Store: database.GetUsersStore()}
	admin, err := admins.GetByID(AdminID(r))
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title":   Translate(r, "admin.admins.title"),
			"message": Translate(r, "errors.admin.admins.failed_to_fetch_admins"),
		}))
		return false
	}

	count, err := admins.GetCount()
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title":   Translate(r, "admin.admins.title"),
			"message": Translate(r, "errors.admin.admins.failed_to_count_admins"),
		}))
		return false
	}

	invites, err := (&model.AdminInviteModel{Store: database.GetUsersStore()}).ListOwnedInvites(AdminID(r))
	if err != nil {
		middleware.RenderHTML(w, r, http.StatusInternalServerError, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
			"title":   Translate(r, "admin.admins.title"),
			"message": Translate(r, "errors.admin.admins.failed_to_fetch_invites"),
		}))
		return false
	}
	inviteRows := make([]map[string]interface{}, 0, len(invites))
	for _, invite := range invites {
		status := "pending"
		if invite.RevokedAt != nil {
			status = "revoked"
		} else if invite.UsedAt != nil || invite.MaxUses > 0 && invite.UseCount >= invite.MaxUses {
			status = "used"
		} else if !invite.ExpiresAt.After(time.Now().UTC()) {
			status = "expired"
		}
		inviteRows = append(inviteRows, map[string]interface{}{
			"id":         invite.ID,
			"status":     status,
			"use_count":  invite.UseCount,
			"max_uses":   invite.MaxUses,
			"expires_at": invite.ExpiresAt,
			"created_at": invite.CreatedAt,
		})
	}
	middleware.RenderHTML(w, r, status, "admin/admin_admins.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title":       Translate(r, "admin.admins.title"),
		"page":        "server-admins",
		"admin_count": count,
		"current_admin": struct {
			Username string
			Email    string
		}{Username: admin.Username, Email: admin.Email},
		"invites":    inviteRows,
		"invite_url": inviteURL,
		"flash":      TakeFlash(w, r),
		"form_error": func() string {
			if errorKey != "" {
				return Translate(r, errorKey)
			}
			return ""
		}(),
	}))
	return true
}

// ShowAdminDetailPage prevents the legacy numeric route from exposing or
// implying access to another administrator's details. The signed-in admin's
// account lives under their own username route.
func ShowAdminDetailPage(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id != AdminID(r) {
		http.NotFound(w, r)
		return
	}

	username := AdminUsername(r)
	if username == "" {
		http.NotFound(w, r)
		return
	}
	http.Redirect(w, r, adminPagePath(r, "/"+url.PathEscape(username)+"/profile"), http.StatusSeeOther)
}
