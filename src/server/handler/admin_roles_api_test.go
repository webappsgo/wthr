package handler

import (
	"net/http"
	"testing"
)

func TestAdminRoleAPICRUD(t *testing.T) {
	newAdminTestHandler(t)

	request, response := newTestRequestJSON(t, http.MethodGet, "/api/v1/server/administration/roles", nil)
	AdminListRolesAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("list roles status=%d body=%s", response.Code, response.Body.String())
	}

	request, response = newTestRequestJSON(t, http.MethodPost, "/api/v1/server/administration/roles", map[string]interface{}{
		"name": "auditor", "permissions": []string{"read"},
	})
	AdminCreateRoleAPI(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("create role status=%d body=%s", response.Code, response.Body.String())
	}
	roles, err := adminRoleModelForPage().List()
	if err != nil {
		t.Fatalf("list created roles: %v", err)
	}
	var roleID, userRoleID int64
	for _, role := range roles {
		switch role.Name {
		case "auditor":
			roleID = role.ID
		case "user":
			userRoleID = role.ID
		}
	}
	if roleID == 0 || userRoleID == 0 {
		t.Fatalf("created or replacement role missing: %#v", roles)
	}

	request, response = newTestRequestPlain(http.MethodGet, "/api/v1/server/administration/roles/"+roleIDString(roleID))
	AdminGetRoleAPI(response, withURLParam(request, "id", roleIDString(roleID)))
	if response.Code != http.StatusOK {
		t.Fatalf("get role status=%d body=%s", response.Code, response.Body.String())
	}

	request, response = newTestRequestJSON(t, http.MethodPatch, "/api/v1/server/administration/roles/"+roleIDString(roleID), map[string]interface{}{
		"name": "auditor_two", "permissions": []string{"read", "write"},
	})
	AdminUpdateRoleAPI(response, withURLParam(request, "id", roleIDString(roleID)))
	if response.Code != http.StatusOK {
		t.Fatalf("update role status=%d body=%s", response.Code, response.Body.String())
	}

	request, response = newTestRequestJSON(t, http.MethodDelete, "/api/v1/server/administration/roles/"+roleIDString(roleID), map[string]interface{}{
		"replacement_role_id": roleIDString(userRoleID),
	})
	AdminDeleteRoleAPI(response, withURLParam(request, "id", roleIDString(roleID)))
	if response.Code != http.StatusOK {
		t.Fatalf("delete role status=%d body=%s", response.Code, response.Body.String())
	}

	request, response = newTestRequestJSON(t, http.MethodPost, "/api/v1/server/administration/roles", map[string]interface{}{
		"name": "invalid", "permissions": []string{"unknown"},
	})
	AdminCreateRoleAPI(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid role status=%d body=%s", response.Code, response.Body.String())
	}
}
