package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
)

func TestActivationResponseHeadersPreventCaching(t *testing.T) {
	w := httptest.NewRecorder()
	setActivationResponseHeaders(w)
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("activation headers = %v", w.Header())
	}
}

func TestUserActivationPagesAndAPI(t *testing.T) {
	api := newAuthAPITestHandler(t)
	seedPending := func(username string) string {
		t.Helper()
		userID := seedAuthUser(t, api.DB, username, username+"@example.test", "initial-password")
		if _, err := api.DB.Exec(`UPDATE users SET account_status='pending_activation', email_verified=0 WHERE id=?`, userID); err != nil {
			t.Fatalf("mark user pending activation: %v", err)
		}
		token, err := (&models.UserActivationModel{Store: api.DB}).CreateActivation(userID)
		if err != nil {
			t.Fatalf("create activation token: %v", err)
		}
		return token
	}

	pageToken := seedPending("activation-page")
	previousRenderer := middleware.RenderHTML
	var templateName string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		templateName = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	page := &AuthHandler{DB: api.DB}
	pageRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodGet, "/server/auth/activate/token", nil), "token", pageToken)
	pageResponse := httptest.NewRecorder()
	page.ShowUserActivation(pageResponse, pageRequest)
	if pageResponse.Code != http.StatusOK || templateName != "page/user/activate.tmpl" {
		t.Fatalf("activation page status=%d template=%q", pageResponse.Code, templateName)
	}
	if pageResponse.Header().Get("Cache-Control") != "no-store" || pageResponse.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("activation page headers=%v", pageResponse.Header())
	}

	apiToken := seedPending("activation-api")
	activationAPI := &AuthAPIHandler{DB: api.DB}
	validateRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodGet, "/api/v1/server/auth/activate/token", nil), "token", apiToken)
	validateResponse := httptest.NewRecorder()
	activationAPI.ValidateUserActivation(validateResponse, validateRequest)
	if validateResponse.Code != http.StatusOK {
		t.Fatalf("activation validation status=%d body=%s", validateResponse.Code, validateResponse.Body.String())
	}

	completeRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/server/auth/activate/token", strings.NewReader(`{"password":"new-password-123"}`)), "token", apiToken)
	completeRequest.Header.Set("Content-Type", "application/json")
	completeRequest.Header.Set("Accept", "application/json")
	completeResponse := httptest.NewRecorder()
	activationAPI.CompleteUserActivation(completeResponse, completeRequest)
	var body map[string]interface{}
	if completeResponse.Code != http.StatusOK || json.Unmarshal(completeResponse.Body.Bytes(), &body) != nil || body["ok"] != true {
		t.Fatalf("activation completion status=%d body=%s", completeResponse.Code, completeResponse.Body.String())
	}

	formToken := seedPending("activation-form")
	formRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/server/auth/activate/token", strings.NewReader(url.Values{"password": {"new-password-123"}}.Encode())), "token", formToken)
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResponse := httptest.NewRecorder()
	page.CompleteUserActivation(formResponse, formRequest)
	if formResponse.Code != http.StatusSeeOther || formResponse.Header().Get("Location") != "/server/auth/login" {
		t.Fatalf("form activation status=%d location=%q", formResponse.Code, formResponse.Header().Get("Location"))
	}
}
