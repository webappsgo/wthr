package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
)

func TestWebPartialSessionUsesSharedRecord(t *testing.T) {
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, template string, data map[string]interface{}) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(template + " " + data["partial_token"].(string)))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })

	h, _, usersDB := newAuthTestHandler(t)
	userID := seedAuthUser(t, usersDB, "partialweb", "partialweb@example.test", "correcthorse123")
	partial, err := (&models.PartialSessionModel{Store: h.DB}).Create(models.OwnerTypeUser, userID, 5*time.Minute, "local")
	if err != nil {
		t.Fatalf("create shared partial session: %v", err)
	}

	request := httptest.NewRequest(http.MethodGet, "/server/auth/2fa", nil)
	request.AddCookie(&http.Cookie{Name: authPartialSessionCookieName, Value: partial.Token})
	response := httptest.NewRecorder()
	h.ShowWebTwoFactor(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), partial.Token) {
		t.Fatalf("web 2FA response = %d %q, want rendered partial token", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", response.Header().Get("Cache-Control"))
	}

	formRequest := httptest.NewRequest(http.MethodPost, "/server/auth/2fa", strings.NewReader("partial_token=other-token"))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formRequest.AddCookie(&http.Cookie{Name: authPartialSessionCookieName, Value: partial.Token})
	if _, ok := authPartialSessionFromRequest(formRequest, h.DB); ok {
		t.Fatal("web form accepted a partial token that differs from the shared-record cookie")
	}
	if _, err := (&models.PartialSessionModel{Store: h.DB}).Get(partial.Token); err != nil {
		t.Fatalf("rendering the web form consumed the shared partial session: %v", err)
	}
}
