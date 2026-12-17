package handler

import (
	"net/http"
	"testing"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func TestAdminTokenPageListsOnlySignedInAdminTokens(t *testing.T) {
	_, _, db := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("token-page-admin", "token-page-admin@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	adminTokens := &model.TokenModelV2{Store: storeForDB(db)}
	owned, err := adminTokens.CreateToken(model.OwnerTypeAdmin, admin.ID, "profile", model.ScopeGlobal, 0)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}
	user, err := (&model.UserModel{Store: storeForDB(db)}).CreateUserAccount("token-page-user", "token-page-user@example.test", "fixture-password")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	if _, err := (&model.TokenModel{Store: storeForDB(db)}).CreateAPIToken(int(user.ID), "user token"); err != nil {
		t.Fatalf("create user token: %v", err)
	}
	otherAdmin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("other-token-admin", "other-token-admin@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create other admin: %v", err)
	}
	if _, err := adminTokens.CreateToken(model.OwnerTypeAdmin, otherAdmin.ID, "other profile", model.ScopeGlobal, 0); err != nil {
		t.Fatalf("create other admin token: %v", err)
	}

	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	var renderedData map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		renderedTemplate, renderedData = name, data
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	pageRequest, pageResponse := newTestContext(http.MethodGet, "/server/administration/security/tokens")
	pageRequest = withAdminID(pageRequest, int(admin.ID))
	ShowAdminTokensPage(pageResponse, pageRequest)
	listed, ok := renderedData["tokens"].([]adminTokenRow)
	if pageResponse.Code != http.StatusOK || renderedTemplate != "admin/tokens.tmpl" || !ok || len(listed) != 2 {
		t.Fatalf("token page status=%d template=%q tokens=%#v", pageResponse.Code, renderedTemplate, renderedData["tokens"])
	}
	foundOwned := false
	for _, token := range listed {
		if token.ID == owned.ID && token.Name == "profile" {
			foundOwned = true
		}
		if token.Name == "user token" || token.Name == "other profile" {
			t.Fatalf("token page exposed a token owned by another identity: %#v", token)
		}
	}
	if !foundOwned {
		t.Fatalf("token page omitted owned token %d: %#v", owned.ID, listed)
	}
}
