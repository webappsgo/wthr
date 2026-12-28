package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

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
	var verified bool
	if err := api.DB.QueryRow(`SELECT email_verified FROM users WHERE username = ?`, "activation-api").Scan(&verified); err != nil || verified {
		t.Fatalf("API activation changed email verification state: verified=%v err=%v", verified, err)
	}
	replayRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/server/auth/activate/token", strings.NewReader(`{"password":"new-password-123"}`)), "token", apiToken)
	replayRequest.Header.Set("Content-Type", "application/json")
	replayRequest.Header.Set("Accept", "application/json")
	replayResponse := httptest.NewRecorder()
	activationAPI.CompleteUserActivation(replayResponse, replayRequest)
	if replayResponse.Code != http.StatusNotFound {
		t.Fatalf("activation replay status=%d, want 404; body=%s", replayResponse.Code, replayResponse.Body.String())
	}

	formToken := seedPending("activation-form")
	if _, err := api.DB.Exec(`UPDATE users SET email_verified=1 WHERE username=?`, "activation-form"); err != nil {
		t.Fatalf("set pre-existing email verification state: %v", err)
	}
	formRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/server/auth/activate/token", strings.NewReader(url.Values{"password": {"new-password-123"}, "confirm_password": {"new-password-123"}}.Encode())), "token", formToken)
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResponse := httptest.NewRecorder()
	page.CompleteUserActivation(formResponse, formRequest)
	if formResponse.Code != http.StatusSeeOther || formResponse.Header().Get("Location") != "/server/auth/login" {
		t.Fatalf("form activation status=%d location=%q", formResponse.Code, formResponse.Header().Get("Location"))
	}
	if err := api.DB.QueryRow(`SELECT email_verified FROM users WHERE username = ?`, "activation-form").Scan(&verified); err != nil || !verified {
		t.Fatalf("web activation changed pre-existing email verification state: verified=%v err=%v", verified, err)
	}

	for _, tt := range []struct {
		name string
		web  bool
	}{
		{name: "API"},
		{name: "web form", web: true},
	} {
		t.Run(tt.name+" rejects edge whitespace", func(t *testing.T) {
			token := seedPending("activation-whitespace-" + strings.ReplaceAll(tt.name, " ", "-"))
			var response *httptest.ResponseRecorder
			if tt.web {
				request := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/server/auth/activate/token", strings.NewReader(url.Values{"password": {" new-password-123"}}.Encode())), "token", token)
				request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				response = httptest.NewRecorder()
				page.CompleteUserActivation(response, request)
			} else {
				request := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/server/auth/activate/token", strings.NewReader(`{"password":" new-password-123"}`)), "token", token)
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Accept", "application/json")
				response = httptest.NewRecorder()
				activationAPI.CompleteUserActivation(response, request)
			}
			if response.Code != http.StatusBadRequest {
				t.Fatalf("whitespace password status=%d body=%s, want 400", response.Code, response.Body.String())
			}
			if !(&models.UserActivationModel{Store: api.DB}).IsValid(token, time.Now()) {
				t.Fatal("invalid password consumed the activation token")
			}
		})
	}
}
