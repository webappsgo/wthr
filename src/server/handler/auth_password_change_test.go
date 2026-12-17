package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/server/model"
)

func TestForcedPasswordChangePageAndUserForm(t *testing.T) {
	passkeyHandler, user := newPasskeyHandlerTestSetup(t)
	if _, err := passkeyHandler.DB.ExecContext(t.Context(), `UPDATE users SET must_change_password = 1 WHERE id = ?`, user.ID); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodGet, "/server/auth/password/change-required", nil)
	request.Header.Set("Accept", "application/json")
	request = withPasskeyUser(request, user)
	response := httptest.NewRecorder()
	(&AuthHandler{DB: passkeyHandler.DB}).ShowPasswordChangeRequired(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"passwordChangeRequired": true`) {
		t.Fatalf("forced password page response = %d %s", response.Code, response.Body.String())
	}

	form := url.Values{"new_password": {"NewStrongPassword123!"}}
	request = httptest.NewRequest(http.MethodPost, "/server/auth/password/change-required", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = withPasskeyUser(request, user)
	response = httptest.NewRecorder()
	(&AuthHandler{DB: passkeyHandler.DB}).ChangeRequiredPassword(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/users/dashboard" {
		t.Fatalf("forced password change response = %d %q", response.Code, response.Header().Get("Location"))
	}
	required, err := model.PasswordChangeRequired(passkeyHandler.DB, "user", user.ID, time.Now().UTC())
	if err != nil || required {
		t.Fatalf("password change remains required = %v, err=%v", required, err)
	}
}

func TestForcedPasswordChangeRejectsWrongMethodAndAnonymousAPI(t *testing.T) {
	handler := &AuthHandler{}
	response := httptest.NewRecorder()
	handler.ChangeRequiredPassword(response, httptest.NewRequest(http.MethodGet, "/server/auth/password/change-required", nil))
	if response.Code != http.StatusMethodNotAllowed || response.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("wrong-method response = %d, Allow=%q", response.Code, response.Header().Get("Allow"))
	}
	apiResponse := httptest.NewRecorder()
	apiRequest := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/change-required", strings.NewReader(`{"new_password":"NewStrongPassword123!"}`))
	apiRequest.Header.Set("Content-Type", "application/json")
	(&AuthAPIHandler{}).ChangeRequiredPasswordAPI(apiResponse, apiRequest)
	if apiResponse.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous password API response = %d %s", apiResponse.Code, apiResponse.Body.String())
	}
}
