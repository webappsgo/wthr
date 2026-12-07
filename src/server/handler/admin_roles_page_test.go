package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func rolePageRequest(target string, values url.Values, id string) *http.Request {
	r := adminFormRequest(target, values)
	if id != "" {
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("id", id)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
	}
	return r
}

func TestAdminRoleFormsCreateUpdateAndReassignDelete(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	w := httptest.NewRecorder()
	CreateAdminRoleForm(w, rolePageRequest("/server/administration/users/roles", url.Values{
		"name": {"Editor"}, "permissions": {"read", "write", "delete"},
	}, ""))
	assertAdminFormRedirect(t, w, "/server/administration/users/roles")
	roles, err := adminRoleModelForPage().List()
	if err != nil {
		t.Fatal(err)
	}
	var editor *model.ServerRole
	var userRole *model.ServerRole
	for i := range roles {
		if roles[i].Name == "editor" {
			editor = &roles[i]
		}
		if roles[i].Name == "user" {
			userRole = &roles[i]
		}
	}
	if editor == nil || userRole == nil {
		t.Fatalf("roles missing after creation: %#v", roles)
	}
	w = httptest.NewRecorder()
	UpdateAdminRoleForm(w, rolePageRequest("/server/administration/users/roles/"+roleIDString(editor.ID), url.Values{
		"name": {"reviewer"}, "permissions": {"read", "moderate"},
	}, roleIDString(editor.ID)))
	assertAdminFormRedirect(t, w, "/server/administration/users/roles/"+roleIDString(editor.ID))
	if _, err := usersDB.Exec(`INSERT INTO users (username,email,password_hash,role,role_id) VALUES ('alice','alice@example.test','hash','reviewer',?)`, editor.ID); err != nil {
		t.Fatalf("insert user for reassignment: %v", err)
	}
	w = httptest.NewRecorder()
	DeleteAdminRoleForm(w, rolePageRequest("/server/administration/users/roles/"+roleIDString(editor.ID)+"/delete", url.Values{
		"confirm": {"reviewer"}, "replacement_role_id": {roleIDString(userRole.ID)},
	}, roleIDString(editor.ID)))
	assertAdminFormRedirect(t, w, "/server/administration/users/roles")
	var roleID int64
	var roleName string
	if err := usersDB.QueryRow(`SELECT role_id, role FROM users WHERE username = 'alice'`).Scan(&roleID, &roleName); err != nil {
		t.Fatal(err)
	}
	if roleID != userRole.ID || roleName != "user" {
		t.Fatalf("user role after delete = %d/%q, want %d/user", roleID, roleName, userRole.ID)
	}
}

func roleIDString(id int64) string {
	return strconv.FormatInt(id, 10)
}

func TestShowAdminRoleDetailPageUsesRoleModelAndHandlesMissingRole(t *testing.T) {
	newAdminTestHandler(t)
	role, err := adminRoleModelForPage().Create("reviewer", []string{"read"})
	if err != nil {
		t.Fatal(err)
	}
	previous := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, page string, data map[string]interface{}) {
		w.WriteHeader(status)
		if status == http.StatusOK {
			if page != "admin/admin_role_detail.tmpl" {
				t.Errorf("template = %q", page)
			}
			got, _ := data["role"].(*model.ServerRole)
			if got == nil || got.ID != role.ID || !data["role_permissions"].(map[string]bool)["read"] {
				t.Errorf("role detail data = %#v", data)
			}
		} else if page != "page/error.tmpl" {
			t.Errorf("error template = %q", page)
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previous })
	w := httptest.NewRecorder()
	ShowAdminRoleDetailPage(w, rolePageRequest("/server/administration/users/roles/"+roleIDString(role.ID), nil, roleIDString(role.ID)))
	if w.Code != http.StatusOK {
		t.Fatalf("role page status = %d, want 200", w.Code)
	}
	w = httptest.NewRecorder()
	ShowAdminRoleDetailPage(w, rolePageRequest("/server/administration/users/roles/99999", nil, "99999"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing role status = %d, want 404", w.Code)
	}
}

func TestAdminRoleAPIRejectsBuiltInEditsAndInvalidPermissions(t *testing.T) {
	newAdminTestHandler(t)
	roles, err := adminRoleModelForPage().List()
	if err != nil {
		t.Fatal(err)
	}
	var builtinID int64
	for _, role := range roles {
		if role.Name == "admin" {
			builtinID = role.ID
		}
	}
	if builtinID == 0 {
		t.Fatal("admin built-in role missing")
	}
	r := httptest.NewRequest(http.MethodPatch, "/api/v1/server/administration/roles/"+roleIDString(builtinID), strings.NewReader(`{"name":"root","permissions":["read"]}`))
	ctx := chi.NewRouteContext()
	ctx.URLParams.Add("id", roleIDString(builtinID))
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
	w := httptest.NewRecorder()
	AdminUpdateRoleAPI(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("built-in update status = %d, want 403; body=%s", w.Code, w.Body.String())
	}
	r = httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/roles", strings.NewReader(`{"name":"reviewer","permissions":["root"]}`))
	w = httptest.NewRecorder()
	AdminCreateRoleAPI(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid permissions status = %d, want 422; body=%s", w.Code, w.Body.String())
	}
}
