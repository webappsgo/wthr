package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

var rolePermissionOptions = []string{"read", "write", "delete", "moderate"}

func ShowAdminRolesPage(w http.ResponseWriter, r *http.Request) {
	renderAdminRolesPage(w, r, http.StatusOK, "")
}

func renderAdminRolesPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	roles, err := adminRoleModelForPage().List()
	if err != nil {
		renderRolePageError(w, r, http.StatusInternalServerError)
		return
	}
	defaultRole, _, _ := config.ReadSetting("server.users.roles.default")
	defaultName, _ := defaultRole.(string)
	data := map[string]interface{}{
		"title": Translate(r, "admin.roles.title"), "page": "server-roles", "roles": roles,
		"default_role": defaultName, "permissions": rolePermissionOptions,
		"flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_roles.tmpl", AdminTemplateData(r, data))
}

func ShowAdminRoleDetailPage(w http.ResponseWriter, r *http.Request) {
	renderAdminRoleDetailPage(w, r, http.StatusOK, "")
}

func renderAdminRoleDetailPage(w http.ResponseWriter, r *http.Request, status int, errorKey string) {
	id, err := rolePageID(r)
	if err != nil {
		renderRolePageError(w, r, http.StatusNotFound)
		return
	}
	model := adminRoleModelForPage()
	role, err := model.Get(id)
	if err != nil {
		renderRolePageError(w, r, http.StatusNotFound)
		return
	}
	roles, err := model.List()
	if err != nil {
		renderRolePageError(w, r, http.StatusInternalServerError)
		return
	}
	permissionState := make(map[string]bool, len(role.Permissions))
	for _, permission := range role.Permissions {
		permissionState[permission] = true
	}
	data := map[string]interface{}{
		"title": role.Name, "page": "server-roles", "role": role,
		"roles": roles, "permissions": rolePermissionOptions, "role_permissions": permissionState,
		"flash": TakeFlash(w, r),
	}
	if errorKey != "" {
		data["form_error"] = Translate(r, errorKey)
	}
	middleware.RenderHTML(w, r, status, "admin/admin_role_detail.tmpl", AdminTemplateData(r, data))
}

func adminRoleModelForPage() *model.RoleModel {
	if ddb := database.GetGlobalDualDB(); ddb != nil {
		return &model.RoleModel{Store: ddb.GetUsersStore()}
	}
	return &model.RoleModel{}
}

func rolePageID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, model.ErrInvalidRole
	}
	return id, nil
}

func CreateAdminRoleForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		saveRoleFormResult(w, r, err, "/users/roles")
		return
	}
	if _, err := adminRoleModelForPage().Create(r.FormValue("name"), r.Form["permissions"]); err != nil {
		saveRoleFormResult(w, r, err, "/users/roles")
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/users/roles"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func UpdateAdminRoleForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminRoleDetailPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	id, err := rolePageID(r)
	if err == nil {
		_, err = adminRoleModelForPage().Update(id, r.FormValue("name"), r.Form["permissions"])
	}
	if err != nil {
		saveRoleFormResult(w, r, err, "/users/roles/"+chi.URLParam(r, "id"))
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/users/roles/"+chi.URLParam(r, "id")), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func DeleteAdminRoleForm(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		renderAdminRoleDetailPage(w, r, http.StatusBadRequest, "errors.invalid_request")
		return
	}
	id, err := rolePageID(r)
	if err == nil {
		var role *model.ServerRole
		role, err = adminRoleModelForPage().Get(id)
		if err == nil && r.FormValue("confirm") != role.Name {
			err = model.ErrInvalidRole
		}
		if err == nil {
			var replacementID int64
			replacementID, err = strconv.ParseInt(r.FormValue("replacement_role_id"), 10, 64)
			if err == nil {
				err = adminRoleModelForPage().Delete(id, replacementID)
			}
		}
	}
	if err != nil {
		saveRoleFormResult(w, r, err, "/users/roles/"+chi.URLParam(r, "id"))
		return
	}
	redirectAdminForm(w, r, adminPagePath(r, "/users/roles"), "flash.settings_saved", "flash.settings_save_failed", nil)
}

func saveRoleFormResult(w http.ResponseWriter, r *http.Request, err error, returnPath string) {
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, model.ErrRoleConflict) {
			status = http.StatusConflict
		}
		if errors.Is(err, model.ErrBuiltinRole) || errors.Is(err, model.ErrDefaultRole) {
			status = http.StatusForbidden
		}
		if errors.Is(err, model.ErrRoleNotFound) {
			status = http.StatusNotFound
		}
		if returnPath == "/users/roles" {
			renderAdminRolesPage(w, r, status, "flash.settings_save_failed")
			return
		}
		renderAdminRoleDetailPage(w, r, status, "flash.settings_save_failed")
	}
}

func renderRolePageError(w http.ResponseWriter, r *http.Request, status int) {
	message := Translate(r, "errors.admin.core.failed_to_fetch_settings")
	if status == http.StatusNotFound {
		message = Translate(r, "admin.roles.role_not_found")
	}
	middleware.RenderHTML(w, r, status, "page/error.tmpl", AdminTemplateData(r, map[string]interface{}{
		"title": Translate(r, "admin.roles.title"), "message": message,
	}))
}
