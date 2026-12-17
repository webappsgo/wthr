package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func seedModerationUsers(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO users (username, email, password_hash, display_name, is_active, is_banned, email_verified) VALUES
		('alice', 'alice@example.test', 'hash', 'Alice Alpha', 1, 0, 1),
		('bob', 'bob@example.test', 'hash', 'Bob Beta', 0, 0, 1),
		('carol', 'carol@example.test', 'hash', 'Carol Gamma', 1, 1, 1)`)
	if err != nil {
		t.Fatal(err)
	}
}

func moderationRouteRequest(method, target, id string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	if id != "" {
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", id)
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	}
	return r
}

func TestShowAdminModerationPageFiltersUsersServerSide(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	previous := middleware.RenderHTML
	var rows []adminModerationUserListItem
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, page string, data map[string]interface{}) {
		w.WriteHeader(status)
		if page != "admin/admin_moderation.tmpl" {
			t.Errorf("template = %q", page)
		}
		rows, _ = data["users"].([]adminModerationUserListItem)
		if len(rows) > 0 && strings.Contains(rows[0].Email, "alice@example.test") {
			t.Errorf("full email leaked to moderation template: %q", rows[0].Email)
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previous })

	ShowAdminModerationPage(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/moderation/users?q=ALPHA", nil))
	if len(rows) != 1 || rows[0].Username != "alice" {
		t.Fatalf("search results = %#v", rows)
	}
	ShowAdminModerationPage(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/moderation/users?status=active", nil))
	if len(rows) != 1 || rows[0].Username != "alice" {
		t.Fatalf("active results = %#v", rows)
	}
	ShowAdminModerationPage(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/server/administration/moderation/users?status=disabled", nil))
	if len(rows) != 2 || rows[0].Username == rows[1].Username || (rows[0].Username != "carol" && rows[1].Username != "carol") || (rows[0].Username != "bob" && rows[1].Username != "bob") {
		t.Fatalf("disabled results = %#v", rows)
	}
}

func TestEnableModerationUserRejectsDeletedAccounts(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	if _, err := usersDB.Exec(`UPDATE users SET account_status='deleted',is_active=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	EnableModerationUserAPI(w, moderationRouteRequest(http.MethodPost, "/users/1/enable", "1"))
	if w.Code != http.StatusConflict {
		t.Fatalf("enable deleted account status = %d body=%s", w.Code, w.Body.String())
	}
	var active bool
	var status string
	if err := usersDB.QueryRow(`SELECT is_active,account_status FROM users WHERE id=1`).Scan(&active, &status); err != nil {
		t.Fatal(err)
	}
	if active || status != "deleted" {
		t.Fatalf("deleted account state = active:%t status:%q", active, status)
	}
}

func TestModerationStateRoleSessionAndDeletionAPIs(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	if _, err := usersDB.Exec(`INSERT INTO user_sessions (user_id, token_hash, expires_at) VALUES (1, 'moderation-session', '2099-01-01')`); err != nil {
		t.Fatal(err)
	}
	call := func(path string, body any, handler http.HandlerFunc) *httptest.ResponseRecorder {
		r, w := newTestContextJSON(t, http.MethodPost, path, body)
		r = setURLParam(r, "id", "1")
		handler(w, r)
		return w
	}
	if w := call("/users/1/disable", nil, DisableModerationUserAPI); w.Code != http.StatusOK {
		t.Fatalf("disable user = %d %s", w.Code, w.Body.String())
	}
	var active bool
	if err := usersDB.QueryRow(`SELECT is_active FROM users WHERE id=1`).Scan(&active); err != nil || active {
		t.Fatalf("disabled user active=%t err=%v", active, err)
	}
	var sessions int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM user_sessions WHERE user_id=1`).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("sessions after disable=%d err=%v", sessions, err)
	}
	if w := call("/users/1/enable", nil, EnableModerationUserAPI); w.Code != http.StatusOK {
		t.Fatalf("enable user = %d %s", w.Code, w.Body.String())
	}
	if _, err := usersDB.Exec(`INSERT INTO user_sessions (user_id, token_hash, expires_at) VALUES (1, 'revocable-session', '2099-01-01')`); err != nil {
		t.Fatal(err)
	}
	w := call("/users/1/sessions/revoke", nil, RevokeModerationUserSessionsAPI)
	var revoked struct {
		Data struct {
			Revoked int `json:"revoked"`
		} `json:"data"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &revoked) != nil || revoked.Data.Revoked != 1 {
		t.Fatalf("revoke user sessions = %d %s", w.Code, w.Body.String())
	}
	if w := call("/users/1/role", map[string]string{"role": "admin"}, SetModerationUserRoleAPI); w.Code != http.StatusOK {
		t.Fatalf("set user role = %d %s", w.Code, w.Body.String())
	}
	var role string
	if err := usersDB.QueryRow(`SELECT role FROM users WHERE id=1`).Scan(&role); err != nil || role != "admin" {
		t.Fatalf("moderated role=%q err=%v", role, err)
	}
	if w := call("/users/1/delete", map[string]any{"confirm": true, "username": "alice", "reason": "documented moderation request"}, DeleteModerationUserAPI); w.Code != http.StatusAccepted {
		t.Fatalf("soft-delete user = %d %s", w.Code, w.Body.String())
	}
	var accountStatus string
	if err := usersDB.QueryRow(`SELECT account_status FROM users WHERE id=1`).Scan(&accountStatus); err != nil || accountStatus != "deleted" {
		t.Fatalf("moderated account status=%q err=%v", accountStatus, err)
	}
}

func TestModerationAccountStatusUsesLifecyclePrecedence(t *testing.T) {
	verificationRequired := config.DefaultAppConfig()
	verificationRequired.Users.Registration.RequireEmailVerification = true
	for _, test := range []struct {
		name string
		user model.User
		cfg  *config.AppConfig
		want string
	}{
		{name: "deleted takes precedence", user: model.User{AccountStatus: "deleted", IsActive: true}, want: "deleted"},
		{name: "disabled precedes verification", user: model.User{AccountStatus: "pending_activation", IsActive: false}, cfg: verificationRequired, want: "disabled"},
		{name: "pending activation", user: model.User{AccountStatus: "pending_activation", IsActive: true}, want: "pending_verification"},
		{name: "required email verification", user: model.User{AccountStatus: "active", IsActive: true, EmailVerified: false}, cfg: verificationRequired, want: "pending_verification"},
		{name: "verification not required", user: model.User{AccountStatus: "active", IsActive: true, EmailVerified: false}, want: "active"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := moderationAccountStatus(&test.user, test.cfg); got != test.want {
				t.Fatalf("moderationAccountStatus() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestModerationAPIUsesMaskedEmailAndSafeActivity(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	_, err := usersDB.Exec(`INSERT INTO user_activity (user_id,event_type,occurred_at,result) VALUES (1,'login',CURRENT_TIMESTAMP,'failure')`)
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().UTC().Format("2006-01-02")
	_, err = usersDB.Exec(`INSERT INTO user_activity_daily (user_id,activity_date,api_request_count) VALUES (1,?,17)`, today)
	if err != nil {
		t.Fatal(err)
	}

	list := httptest.NewRecorder()
	listRequest, _ := newTestContext(http.MethodGet, "/api/v1/server/administration/moderation/users")
	ListModerationUsersAPI(list, listRequest)
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "alice@example.test") {
		t.Fatalf("moderation list leaked email or failed: status=%d body=%s", list.Code, list.Body.String())
	}
	var listPayload struct {
		Data []map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listPayload); err != nil {
		t.Fatal(err)
	}
	if len(listPayload.Data) != 3 || listPayload.Data[0]["status"] != "active" {
		t.Fatalf("moderation list status fields = %#v", listPayload.Data)
	}
	if _, exists := listPayload.Data[0]["email_verified"]; exists {
		t.Fatalf("moderation list exposed email-verification state: %#v", listPayload.Data[0])
	}

	detail := httptest.NewRecorder()
	GetModerationUserAPI(detail, moderationRouteRequest(http.MethodGet, "/users/1", "1"))
	if detail.Code != http.StatusOK || strings.Contains(detail.Body.String(), "alice@example.test") || !strings.Contains(detail.Body.String(), "17") {
		t.Fatalf("moderation detail leaked email or omitted activity: status=%d body=%s", detail.Code, detail.Body.String())
	}
	var payload struct {
		Data struct {
			RecentLoginEvents []map[string]interface{} `json:"recent_login_events"`
			DailyAPIRequests  map[string]int           `json:"daily_api_requests"`
		} `json:"data"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Data.RecentLoginEvents) != 1 || payload.Data.RecentLoginEvents[0]["result"] != "failure" {
		t.Fatalf("login history = %#v", payload.Data.RecentLoginEvents)
	}
	if payload.Data.DailyAPIRequests[today] != 17 || len(payload.Data.DailyAPIRequests) != 30 {
		t.Fatalf("daily API summary has %d days and today's count %d", len(payload.Data.DailyAPIRequests), payload.Data.DailyAPIRequests[today])
	}
}

func TestModerationAPIRejectsMalformedLoginTimestamp(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	if _, err := usersDB.Exec(`INSERT INTO user_activity (user_id,event_type,occurred_at,result) VALUES (1,'login','not-a-timestamp','success')`); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	GetModerationUserAPI(w, moderationRouteRequest(http.MethodGet, "/users/1", "1"))
	if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "0001-01-01") {
		t.Fatalf("malformed login timestamp response = %d %s", w.Code, w.Body.String())
	}
}

func TestAdminModerationUserActionUpdatesAndRejectsUnknownActions(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	previousConfig := config.GetGlobalConfig()
	cfg := config.DefaultAppConfig()
	cfg.Web.CSRF.Enabled = false
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	for _, test := range []struct {
		action string
		active bool
		status int
	}{
		{action: "disable", active: false, status: http.StatusSeeOther},
		{action: "enable", active: true, status: http.StatusSeeOther},
		{action: "revoke_sessions", active: true, status: http.StatusSeeOther},
		{action: "unknown", active: true, status: http.StatusSeeOther},
	} {
		values := url.Values{"action": {test.action}}
		r := adminFormRequest("/server/administration/moderation/users/1", values)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", "1")
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		AdminModerationUserAction(w, r)
		if w.Code != test.status {
			t.Fatalf("action %q status = %d", test.action, w.Code)
		}
		user, err := (&model.UserModel{Store: storeForDB(usersDB)}).GetByID(1)
		if err != nil {
			t.Fatal(err)
		}
		if user.IsActive != test.active {
			t.Fatalf("action %q active state = %t, want %t", test.action, user.IsActive, test.active)
		}
	}
}

func TestDisableModeratedUserMFARequiresActingAdminReauthentication(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("moderation-admin", "moderation@example.test", "A-Strong-Password-123!", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO totp_secrets (user_type,user_id,secret,state) VALUES ('user',1,'sealed-secret','active')`); err != nil {
		t.Fatal(err)
	}
	body := `{"confirm":true,"username":"alice","reason":"documented moderation reason"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/moderation/users/1/2fa/disable", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "1")
	ctx := context.WithValue(r.Context(), chi.RouteCtxKey, rctx)
	ctx = reqctx.SetValue(ctx, "admin_id", int64(admin.ID))
	ctx = reqctx.SetValue(ctx, "admin_auth_method", "password")
	r = r.WithContext(ctx)
	w := httptest.NewRecorder()
	DisableModerationUserTOTPAPI(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing reauthentication status = %d, want 401: %s", w.Code, w.Body.String())
	}
	var remaining int
	if err := usersDB.QueryRow(`SELECT COUNT(*) FROM totp_secrets WHERE user_type='user' AND user_id=1 AND state='active'`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("target MFA state changed without acting-admin proof: active credentials = %d", remaining)
	}
}

func TestDisableModeratedUserMFAReauthenticatesAndRevokesUserSessions(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("moderation-admin-success", "moderation-success@example.test", "A-Strong-Password-123!", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO totp_secrets (user_type,user_id,secret,state) VALUES ('user',1,'sealed-secret','active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO recovery_keys (user_type,user_id,set_id,key_hash,state) VALUES ('user',1,'set','hash','active')`); err != nil {
		t.Fatal(err)
	}
	if _, err := usersDB.Exec(`INSERT INTO user_sessions (user_id,token_hash,expires_at) VALUES (1,'target-session','2099-01-01')`); err != nil {
		t.Fatal(err)
	}
	body := `{"confirm":true,"username":"alice","reason":"documented moderation reason","current_password":"A-Strong-Password-123!"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/moderation/users/1/2fa/disable", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", "1")
	ctx := context.WithValue(r.Context(), chi.RouteCtxKey, rctx)
	ctx = reqctx.SetValue(ctx, "admin_id", int64(admin.ID))
	ctx = reqctx.SetValue(ctx, "admin_auth_method", "password")
	r = r.WithContext(ctx)
	w := httptest.NewRecorder()
	DisableModerationUserTOTPAPI(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("valid reauthentication status = %d, want 200: %s", w.Code, w.Body.String())
	}
	for table, want := range map[string]int{"totp_secrets": 0, "recovery_keys": 0, "user_sessions": 0} {
		var got int
		if err := usersDB.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Errorf("%s count = %d, want %d", table, got, want)
		}
	}
}

func TestShowAdminModerationUserPageHandlesInvalidAndValidUsers(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	seedModerationUsers(t, usersDB)
	previous := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, page string, data map[string]interface{}) {
		w.WriteHeader(status)
		if page != "admin/admin_user_detail.tmpl" {
			t.Errorf("template = %q", page)
		}
		if user, ok := data["user"].(*model.User); !ok || user.ID != 1 {
			t.Errorf("rendered user = %#v", data["user"])
		}
		if counts, ok := data["daily_api_requests"].([]map[string]interface{}); !ok || len(counts) != 30 {
			t.Errorf("daily API request rows = %#v, want 30 days", data["daily_api_requests"])
		}
	}
	t.Cleanup(func() { middleware.RenderHTML = previous })
	for _, id := range []string{"bad", "99"} {
		w := httptest.NewRecorder()
		ShowAdminModerationUserPage(w, moderationRouteRequest(http.MethodGet, "/users/"+id, id))
		if w.Code != http.StatusNotFound {
			t.Errorf("invalid user %q status = %d", id, w.Code)
		}
	}
	w := httptest.NewRecorder()
	ShowAdminModerationUserPage(w, moderationRouteRequest(http.MethodGet, "/users/1", "1"))
	if w.Code != http.StatusOK {
		t.Fatalf("valid user status = %d", w.Code)
	}
}
