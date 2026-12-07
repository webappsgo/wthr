package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

type adminRoleAPI struct {
	Name        string    `json:"name"`
	Permissions *[]string `json:"permissions"`
}

func decodeAdminRoleAPI(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "errors.invalid_request_body"))
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		RespondError(w, r, http.StatusBadRequest, "INVALID_BODY", Translate(r, "errors.invalid_request_body"))
		return false
	}
	return true
}

func adminRoleID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, model.ErrInvalidRole
	}
	return id, nil
}

func roleModelForAdmin() *model.RoleModel {
	if ddb := database.GetGlobalDualDB(); ddb != nil {
		return &model.RoleModel{Store: ddb.GetUsersStore()}
	}
	return &model.RoleModel{}
}

func AdminListRolesAPI(w http.ResponseWriter, r *http.Request) {
	roles, err := roleModelForAdmin().List()
	if err != nil {
		RespondError(w, r, http.StatusInternalServerError, "ROLE_LIST_FAILED", Translate(r, "errors.admin.core.failed_to_fetch_users"))
		return
	}
	RespondData(w, r, map[string]any{"roles": roles})
}

func AdminCreateRoleAPI(w http.ResponseWriter, r *http.Request) {
	var request adminRoleAPI
	if !decodeAdminRoleAPI(w, r, &request) {
		return
	}
	if request.Name == "" || request.Permissions == nil {
		respondAdminRoleError(w, r, model.ErrInvalidRole)
		return
	}
	role, err := roleModelForAdmin().Create(request.Name, *request.Permissions)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	RespondCreated(w, r, "Role created", strconv.FormatInt(role.ID, 10), map[string]any{"role": role})
}

func AdminGetRoleAPI(w http.ResponseWriter, r *http.Request) {
	id, err := adminRoleID(r)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	role, err := roleModelForAdmin().Get(id)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	RespondData(w, r, role)
}

func AdminUpdateRoleAPI(w http.ResponseWriter, r *http.Request) {
	id, err := adminRoleID(r)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	var request adminRoleAPI
	if !decodeAdminRoleAPI(w, r, &request) {
		return
	}
	if request.Name == "" || request.Permissions == nil {
		respondAdminRoleError(w, r, model.ErrInvalidRole)
		return
	}
	role, err := roleModelForAdmin().Update(id, request.Name, *request.Permissions)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	RespondData(w, r, role)
}

func AdminDeleteRoleAPI(w http.ResponseWriter, r *http.Request) {
	id, err := adminRoleID(r)
	if err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	var request struct {
		ReplacementRoleID string `json:"replacement_role_id"`
	}
	if !decodeAdminRoleAPI(w, r, &request) {
		return
	}
	replacementID, parseErr := strconv.ParseInt(request.ReplacementRoleID, 10, 64)
	if parseErr != nil || replacementID <= 0 {
		respondAdminRoleError(w, r, model.ErrInvalidRole)
		return
	}
	if err := roleModelForAdmin().Delete(id, replacementID); err != nil {
		respondAdminRoleError(w, r, err)
		return
	}
	RespondSuccess(w, r, "Role deleted")
}

func respondAdminRoleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, model.ErrInvalidRole):
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_ROLE", Translate(r, "errors.invalid_request"))
	case errors.Is(err, model.ErrRoleConflict):
		RespondError(w, r, http.StatusConflict, "ROLE_NAME_EXISTS", Translate(r, "errors.invalid_request"))
	case errors.Is(err, model.ErrBuiltinRole):
		RespondError(w, r, http.StatusForbidden, "BUILTIN_ROLE_IMMUTABLE", Translate(r, "admin.roles.builtin_locked"))
	case errors.Is(err, model.ErrDefaultRole):
		RespondError(w, r, http.StatusConflict, "DEFAULT_ROLE_PROTECTED", Translate(r, "admin.roles.default_role_protected"))
	case errors.Is(err, model.ErrRoleNotFound):
		RespondError(w, r, http.StatusUnprocessableEntity, "INVALID_ROLE", Translate(r, "errors.invalid_request"))
	default:
		RespondError(w, r, http.StatusInternalServerError, "ROLE_OPERATION_FAILED", Translate(r, "errors.admin.core.failed_to_update_user"))
	}
}
