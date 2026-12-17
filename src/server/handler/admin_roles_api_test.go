package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestAdminRoleAPICRUD(t *testing.T) {
	newAdminTestHandler(t)

	request, response := newTestRequestJSON(t, http.MethodGet, "/api/v1/server/administration/roles", nil)
	AdminListRolesAPI(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("list roles status=%d body=%s", response.Code, response.Body.String())
	}
	var listed serverroute.AdminRolesResponse
	decodeAdminAPIData(t, response.Body.Bytes(), &listed)
	if listed.Roles == nil {
		t.Fatalf("list roles response is not the documented DTO: %#v", listed)
	}

	request, response = newTestRequestJSON(t, http.MethodPost, "/api/v1/server/administration/roles", map[string]interface{}{
		"name": "auditor", "permissions": []string{"read"},
	})
	AdminCreateRoleAPI(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("create role status=%d body=%s", response.Code, response.Body.String())
	}
	var createdEnvelope struct {
		OK   bool                                 `json:"ok"`
		Data serverroute.AdminRoleCreatedResponse `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &createdEnvelope); err != nil || !createdEnvelope.OK || createdEnvelope.Data.Role.Name != "auditor" {
		t.Fatalf("create role response is not the documented DTO: %#v, err=%v", createdEnvelope, err)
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
	var detail serverroute.AdminRoleResponse
	decodeAdminAPIData(t, response.Body.Bytes(), &detail)
	if detail.Name != "auditor" {
		t.Fatalf("get role response is not the documented DTO: %#v", detail)
	}

	request, response = newTestRequestJSON(t, http.MethodPatch, "/api/v1/server/administration/roles/"+roleIDString(roleID), map[string]interface{}{
		"name": "auditor_two", "permissions": []string{"read", "write"},
	})
	AdminUpdateRoleAPI(response, withURLParam(request, "id", roleIDString(roleID)))
	if response.Code != http.StatusOK {
		t.Fatalf("update role status=%d body=%s", response.Code, response.Body.String())
	}
	var updated serverroute.AdminRoleResponse
	decodeAdminAPIData(t, response.Body.Bytes(), &updated)
	if updated.Name != "auditor_two" {
		t.Fatalf("update role response is not the documented DTO: %#v", updated)
	}

	request, response = newTestRequestJSON(t, http.MethodDelete, "/api/v1/server/administration/roles/"+roleIDString(roleID), map[string]interface{}{
		"replacement_role_id": roleIDString(userRoleID),
	})
	AdminDeleteRoleAPI(response, withURLParam(request, "id", roleIDString(roleID)))
	if response.Code != http.StatusOK {
		t.Fatalf("delete role status=%d body=%s", response.Code, response.Body.String())
	}
	var deletedEnvelope struct {
		OK   bool                                 `json:"ok"`
		Data serverroute.AdminRoleDeletedResponse `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &deletedEnvelope); err != nil || !deletedEnvelope.OK || deletedEnvelope.Data.Message != "Role deleted" {
		t.Fatalf("delete role response is not the documented DTO: %#v, err=%v", deletedEnvelope, err)
	}

	request, response = newTestRequestJSON(t, http.MethodPost, "/api/v1/server/administration/roles", map[string]interface{}{
		"name": "invalid", "permissions": []string{"unknown"},
	})
	AdminCreateRoleAPI(response, request)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid role status=%d body=%s", response.Code, response.Body.String())
	}
}
