package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestUserEmailSettingsRedirectIncludesSafeFallback(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/server/settings/email", nil)
	w := httptest.NewRecorder()
	(&UserPublicHandler{}).redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") == "" {
		t.Fatalf("email settings redirect = %d %q", w.Code, w.Header().Get("Location"))
	}
}

func TestUserEmailSettingsPageAndAccountEmailChange(t *testing.T) {
	passkeyHandler, user := newPasskeyHandlerTestSetup(t)
	request := httptest.NewRequest(http.MethodGet, "/users/settings/email", nil)
	request.Header.Set("Accept", "application/json")
	request = withPasskeyUser(request, user)
	response := httptest.NewRecorder()
	(&UserSettingsHandler{DB: passkeyHandler.DB}).ShowEmailSettings(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), user.Email) {
		t.Fatalf("email settings response = %d %s", response.Code, response.Body.String())
	}

	form := url.Values{"email": {"updated@example.net"}, "current_password": {"password123"}}
	request = httptest.NewRequest(http.MethodPost, "/users/settings/email/account", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = withPasskeyUser(request, user)
	response = httptest.NewRecorder()
	(&UserPublicHandler{DB: passkeyHandler.DB}).ChangeAccountEmailForm(response, request)
	if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/users/settings/email" {
		t.Fatalf("account email change = %d %q", response.Code, response.Header().Get("Location"))
	}
	var email string
	if err := passkeyHandler.DB.QueryRow(`SELECT email FROM users WHERE id = ?`, user.ID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if email != "updated@example.net" {
		t.Fatalf("stored account email = %q", email)
	}
}

func TestUserNotificationEmailCanBeChangedAndRemoved(t *testing.T) {
	passkeyHandler, user := newPasskeyHandlerTestSetup(t)
	handler := &UserPublicHandler{DB: passkeyHandler.DB}
	form := url.Values{"email": {"alerts@example.net"}, "current_password": {"password123"}}
	request := httptest.NewRequest(http.MethodPost, "/users/settings/email/notification", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request = withPasskeyUser(request, user)
	response := httptest.NewRecorder()
	handler.ChangeNotificationEmail(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("notification email change = %d %s", response.Code, response.Body.String())
	}
	var email string
	if err := passkeyHandler.DB.QueryRow(`SELECT notification_email FROM users WHERE id = ?`, user.ID).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if email != "alerts@example.net" {
		t.Fatalf("stored notification email = %q", email)
	}

	request = httptest.NewRequest(http.MethodPost, "/users/settings/email/notification/remove", nil)
	request = withPasskeyUser(request, user)
	response = httptest.NewRecorder()
	handler.RemoveNotificationEmail(response, request)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("notification email removal = %d %s", response.Code, response.Body.String())
	}
	var notificationEmail *string
	if err := passkeyHandler.DB.QueryRow(`SELECT notification_email FROM users WHERE id = ?`, user.ID).Scan(&notificationEmail); err != nil {
		t.Fatal(err)
	}
	if notificationEmail != nil {
		t.Fatalf("notification email after removal = %q", *notificationEmail)
	}
}
