package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
)

func TestAdminEmailProfileUpdatesWithoutSMTPVerifyImmediately(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	admin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("email-flow-admin", "old@example.test", "A-Strong-Password-123!", false)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	h := &AdminEmailProfileHandler{DB: storeForDB(db)}
	newAddress := "new@example.test"
	alertAddress := "alerts@example.test"
	r := withAdminID(httptest.NewRequest(http.MethodPatch, "/profile", nil), int(admin.ID))
	updated, ok, state := h.update(r, adminEmailProfileRequest{Email: &newAddress, NotificationEmail: &alertAddress, CurrentPassword: "A-Strong-Password-123!"})
	if !ok || state != "updated" {
		t.Fatalf("account email update = (%v, %q), want true, updated", ok, state)
	}
	if updated.Email != newAddress || !updated.EmailVerified {
		t.Fatalf("account state = (%q, %v), want verified %q", updated.Email, updated.EmailVerified, newAddress)
	}
	var tokenCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM email_verifications WHERE user_type = 'admin' AND user_id = ?`, admin.ID).Scan(&tokenCount); err != nil {
		t.Fatal(err)
	}
	if tokenCount != 0 {
		t.Fatalf("pending verification tokens = %d, want 0 when SMTP is unavailable", tokenCount)
	}
	if updated.NotificationEmail != alertAddress || !updated.NotificationEmailVerified {
		t.Fatalf("notification state = (%q, %v), want verified %q", updated.NotificationEmail, updated.NotificationEmailVerified, alertAddress)
	}
	empty := ""
	r = withAdminID(httptest.NewRequest(http.MethodPatch, "/profile", nil), int(admin.ID))
	updated, ok, state = h.update(r, adminEmailProfileRequest{NotificationEmail: &empty, CurrentPassword: "A-Strong-Password-123!"})
	if !ok || state != "updated" || updated.NotificationEmail != "" || updated.NotificationEmailVerified {
		t.Fatalf("notification email reset = (%v, %q, %+v)", ok, state, updated)
	}
}

func TestAdminAccountEmailChangeRequiresTwoFactorWhenEnabled(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	admin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("email-2fa-admin", "old-2fa@example.test", "A-Strong-Password-123!", false)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('admin', ?, 'fixture-secret', 'active')`, admin.ID); err != nil {
		t.Fatal(err)
	}
	h := &AdminEmailProfileHandler{DB: storeForDB(db)}
	newAddress := "new-2fa@example.test"
	r := withAdminID(httptest.NewRequest(http.MethodPatch, "/profile", nil), int(admin.ID))
	if _, ok, state := h.update(r, adminEmailProfileRequest{Email: &newAddress, CurrentPassword: "A-Strong-Password-123!"}); ok || state != "invalid_totp" {
		t.Fatalf("account email without TOTP = (%v, %q), want false, invalid_totp", ok, state)
	}
	var existing string
	if err := db.QueryRow(`SELECT email FROM admins WHERE id = ?`, admin.ID).Scan(&existing); err != nil {
		t.Fatal(err)
	}
	if existing != "old-2fa@example.test" {
		t.Fatalf("email changed after missing TOTP: %q", existing)
	}
}

func TestAdminEmailProfileUpdateAPIAndForm(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	admin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("profile-admin", "profile@example.test", "A-Strong-Password-123!", false)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	h := &AdminEmailProfileHandler{DB: storeForDB(db)}

	apiRequest := func(body string, adminID int) *httptest.ResponseRecorder {
		r := withAdminID(httptest.NewRequest(http.MethodPatch, "/profile", strings.NewReader(body)), adminID)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.UpdateAPI(w, r)
		return w
	}
	if got := apiRequest("{", int(admin.ID)).Code; got != http.StatusBadRequest {
		t.Fatalf("malformed API body status = %d, want %d", got, http.StatusBadRequest)
	}
	if got := apiRequest(`{"username":"renamed-admin"}`, 0).Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthenticated API status = %d, want %d", got, http.StatusUnauthorized)
	}
	if got := apiRequest(`{"username":"bad name"}`, int(admin.ID)).Code; got != http.StatusBadRequest {
		t.Fatalf("invalid username API status = %d, want %d", got, http.StatusBadRequest)
	}
	w := apiRequest(`{"username":"Renamed-Admin"}`, int(admin.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("successful API status = %d, body %s", w.Code, w.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Status  string `json:"status"`
			Profile struct {
				Username       string `json:"username"`
				PasswordHash   string `json:"password_hash"`
				APITokenPrefix string `json:"api_token_prefix"`
			} `json:"profile"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode API response: %v", err)
	}
	if !response.OK || response.Data.Status != "updated" || response.Data.Profile.Username != "renamed-admin" {
		t.Fatalf("unexpected API response: %+v", response)
	}
	if response.Data.Profile.PasswordHash != "" || response.Data.Profile.APITokenPrefix != "" {
		t.Fatalf("API exposed secret admin fields: %+v", response.Data.Profile)
	}

	form := url.Values{"username": {"form-admin"}}
	r := withAdminID(httptest.NewRequest(http.MethodPost, "/profile", strings.NewReader(form.Encode())), int(admin.ID))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = withURLParam(r, "admin_username", "renamed-admin")
	w = httptest.NewRecorder()
	h.UpdateForm(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/administration/renamed-admin/profile" {
		t.Fatalf("form response = %d %q", w.Code, w.Header().Get("Location"))
	}
	updated, err := (&model.AdminModel{Store: storeForDB(db)}).GetByID(int64(admin.ID))
	if err != nil {
		t.Fatalf("read updated admin: %v", err)
	}
	if updated.Username != "form-admin" {
		t.Fatalf("form username = %q, want form-admin", updated.Username)
	}
}

func TestAdminEmailProfileFormRefusalRendersSamePageWithoutSecrets(t *testing.T) {
	oldConfig := config.GetGlobalConfig()
	config.SetGlobalConfig(nil)
	t.Cleanup(func() { config.SetGlobalConfig(oldConfig) })
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	admin, err := (&model.AdminModel{Store: storeForDB(db)}).CreateAdminAccount("profile-refusal", "profile-refusal@example.test", "A-Strong-Password-123!", false)
	if err != nil {
		t.Fatal(err)
	}
	h := &AdminEmailProfileHandler{DB: storeForDB(db)}
	previousRenderer := middleware.RenderHTML
	var page string
	var data map[string]interface{}
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, values map[string]interface{}) {
		page, data = name, values
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	form := url.Values{"username": {"safe-name"}, "email": {"invalid address"}, "notification_email": {"alerts@example.test"}, "current_password": {"A-Strong-Password-123!"}, "totp_code": {"123456"}}
	r := withAdminID(httptest.NewRequest(http.MethodPost, "/profile", strings.NewReader(form.Encode())), int(admin.ID))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	h.UpdateForm(w, r)
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || page != "admin/admin_profile.tmpl" {
		t.Fatalf("refusal response=%d location=%q page=%q", w.Code, w.Header().Get("Location"), page)
	}
	if data["profile_form_error"] != "errors.admin.admins.invalid_email" || data["profile_form_username"] != "safe-name" || data["profile_form_email"] != "invalid address" || data["profile_form_notification_email"] != "alerts@example.test" {
		t.Fatalf("safe refusal values/error not preserved: %#v", data)
	}
	if _, exists := data["current_password"]; exists {
		t.Fatal("password included in rerender data")
	}
	updated, err := (&model.AdminModel{Store: storeForDB(db)}).GetByID(int64(admin.ID))
	if err != nil || updated.Email != admin.Email || updated.Username != admin.Username {
		t.Fatalf("refusal mutated admin: admin=%+v err=%v", updated, err)
	}
}
