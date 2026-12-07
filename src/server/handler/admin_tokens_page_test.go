package handler

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func TestAdminTokensGenerationRequiresCSRFRequest(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/server/administration/security/tokens", nil)
	w := httptest.NewRecorder()
	GenerateAdminTokenForm(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") == "" {
		t.Fatalf("token form without CSRF = %d location %q", w.Code, w.Header().Get("Location"))
	}
}

func TestAdminTokenPageListsAndRevokesUserTokens(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	users := &model.UserModel{Store: storeForDB(db)}
	user, err := users.CreateUserAccount("token-page-user", "token-page@example.test", "fixture-password")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	tokens := &model.TokenModel{Store: storeForDB(db)}
	token, err := tokens.CreateAPIToken(int(user.ID), "browser token")
	if err != nil {
		t.Fatalf("create token: %v", err)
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
	ShowAdminTokensPage(pageResponse, pageRequest)
	listed, ok := renderedData["tokens"].([]adminTokenRow)
	if pageResponse.Code != http.StatusOK || renderedTemplate != "admin/tokens.tmpl" || !ok || len(listed) != 1 || listed[0].ID != token.ID || listed[0].Email != user.Email || listed[0].Masked == token.Token {
		t.Fatalf("token page status=%d template=%q data=%#v", pageResponse.Code, renderedTemplate, renderedData)
	}

	revokeRequest, revokeResponse := newTestContext(http.MethodPost, "/server/administration/security/tokens/"+strconv.Itoa(token.ID)+"/revoke")
	revokeRequest = setURLParam(revokeRequest, "id", strconv.Itoa(token.ID))
	RevokeAdminTokenForm(revokeResponse, revokeRequest)
	if revokeResponse.Code != http.StatusSeeOther {
		t.Fatalf("revoke status=%d location=%q", revokeResponse.Code, revokeResponse.Header().Get("Location"))
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM tokens WHERE id = ?`, token.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("revoked token rows=%d err=%v", count, err)
	}
	var auditCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = 'token.revoked' AND resource_id = ?`, strconv.Itoa(token.ID)).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("token revoke audit rows=%d err=%v", auditCount, err)
	}

	invalidRequest, invalidResponse := newTestContext(http.MethodPost, "/server/administration/security/tokens/not-an-id/revoke")
	invalidRequest = setURLParam(invalidRequest, "id", "not-an-id")
	RevokeAdminTokenForm(invalidResponse, invalidRequest)
	if invalidResponse.Code != http.StatusSeeOther {
		t.Fatalf("invalid revoke status=%d", invalidResponse.Code)
	}
}
