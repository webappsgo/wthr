package handler

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	"github.com/webappsgo/wthr/src/server/route"
)

// newTestContext builds a bare net/http request/recorder pair with no body,
// for handlers invoked without a JSON payload.
func newTestContext(method, target string) (*http.Request, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, target, nil)
	r.Header.Set("Accept", "application/json")
	return r, w
}

// setURLParam injects a chi URL parameter into r's context, replacing the
// prior router's Params-slice-based param injection this file used before
// the chi migration.
func setURLParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// withReqCtxValue stores an arbitrary value under key on r's context, for
// tests that need to provide request context values.
func withReqCtxValue(r *http.Request, key string, value interface{}) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), key, value))
}

// newAdminTestHandler wires an AdminHandler against fresh in-memory
// server/users databases (real ServerSchema/UsersSchema) and wires the
// global dual DB, since most model methods used by AdminHandler read from
// database.GetServerDB()/GetUsersDB() rather than the injected field.
func newAdminTestHandler(t *testing.T) (*AdminHandler, *sql.DB, *sql.DB) {
	t.Helper()
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	serverDB := newTestServerDB(t)
	usersDB := newTestUsersDB(t)
	setGlobalTestDualDB(t, serverDB, usersDB)
	// AdminHandler.DB backs UserModel/TokenModel/SettingsModel struct fields;
	// in production main.go wires this to dualDB.Users (see src/main.go:923).
	return &AdminHandler{DB: storeForDB(usersDB)}, serverDB, usersDB
}

// TestAdminHandler_ListUsers covers the success path (users present) and
// the DB-error path (backing table dropped out from under the handler).
func TestAdminHandler_ListUsers(t *testing.T) {
	t.Run("success returns seeded users", func(t *testing.T) {
		h, _, usersDB := newAdminTestHandler(t)
		if _, err := (&models.UserModel{Store: storeForDB(usersDB)}).CreateUserAccount("alice", "alice@example.com", "password123", "user"); err != nil {
			t.Fatalf("seed user: %v", err)
		}

		r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/users")
		h.ListUsers(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var users []map[string]interface{}
		decodeAdminAPIData(t, w.Body.Bytes(), &users)
		if len(users) != 1 || users[0]["username"] != "alice" {
			t.Fatalf("unexpected users payload: %+v", users)
		}
		if users[0]["email"] == "alice@example.com" || strings.Contains(w.Body.String(), "alice@example.com") {
			t.Fatalf("full user email leaked in admin list: %s", w.Body.String())
		}
		if users[0]["notification_email"] != nil || users[0]["phone"] != nil || users[0]["last_login_ip"] != nil {
			t.Fatalf("private user fields leaked in admin list: %+v", users[0])
		}
	})

	t.Run("db error returns 500", func(t *testing.T) {
		h, _, usersDB := newAdminTestHandler(t)
		if _, err := usersDB.Exec("DROP TABLE users"); err != nil {
			t.Fatalf("drop table: %v", err)
		}

		r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/users")
		h.ListUsers(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestAdminHandler_CreateUser covers success, missing-field validation, and
// invalid-username validation (per src/util/username.go rules).
func TestAdminHandler_CreateUser(t *testing.T) {
	t.Run("success creates user", func(t *testing.T) {
		h, _, _ := newAdminTestHandler(t)
		previousConfig := config.GetGlobalConfig()
		cfg := &config.AppConfig{}
		cfg.Server.PublicOrigin = "https://configured.example.org"
		config.SetGlobalConfig(cfg)
		t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
		t.Setenv("PUBLIC_ORIGIN", "https://environment-alias.example.org")
		t.Setenv("DOMAIN", "https://domain-alias.example.org/path")
		body := map[string]interface{}{
			"username": "bobsmith",
			"email":    "bob@example.com",
			"role":     "user",
		}
		r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users", body)
		h.CreateUser(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
			t.Fatalf("activation response headers = %v", w.Header())
		}
		var response struct {
			ID            int64  `json:"id"`
			Email         string `json:"email"`
			Status        string `json:"status"`
			ActivationURL string `json:"activation_url"`
			Delivery      string `json:"delivery"`
		}
		decodeAdminAPIData(t, w.Body.Bytes(), &response)
		if response.ID == 0 || response.Email != "b*b@e******.com" || response.Status != "pending_activation" || !strings.HasPrefix(response.ActivationURL, "https://configured.example.org/") || response.Delivery != "unavailable" {
			t.Fatalf("unexpected activation response: %+v", response)
		}
		activationToken := strings.TrimPrefix(response.ActivationURL, "https://configured.example.org/server/auth/activate/")
		if activationToken == response.ActivationURL || activationToken == "" {
			t.Fatalf("activation URL does not contain the expected one-time token: %q", response.ActivationURL)
		}
		activationRequest := withAuthAPIURLParam(httptest.NewRequest(http.MethodPost, "/api/v1/server/auth/activate/token", strings.NewReader(`{"password":"new-password-123"}`)), "token", activationToken)
		activationRequest.Header.Set("Content-Type", "application/json")
		activationRequest.Header.Set("Accept", "application/json")
		activationResponse := httptest.NewRecorder()
		(&AuthAPIHandler{DB: h.DB}).CompleteUserActivation(activationResponse, activationRequest)
		if activationResponse.Code != http.StatusOK {
			t.Fatalf("activation status=%d body=%s", activationResponse.Code, activationResponse.Body.String())
		}
		var emailVerified bool
		if err := h.DB.QueryRow(`SELECT email_verified FROM users WHERE id = ?`, response.ID).Scan(&emailVerified); err != nil || !emailVerified {
			t.Fatalf("activated account email_verified=%v err=%v", emailVerified, err)
		}
	})

	t.Run("missing required fields returns 400", func(t *testing.T) {
		h, _, _ := newAdminTestHandler(t)
		r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users", map[string]interface{}{})
		h.CreateUser(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid username returns 400", func(t *testing.T) {
		h, _, _ := newAdminTestHandler(t)
		body := map[string]interface{}{
			"username": "a_b", // underscore is not allowed - fails ValidateUsername
			"email":    "ab@example.com",
			"role":     "user",
		}
		r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users", body)
		h.CreateUser(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("custom role is rejected", func(t *testing.T) {
		h, _, usersDB := newAdminTestHandler(t)
		if _, err := (&models.RoleModel{Store: storeForDB(usersDB)}).Create("reviewer", []string{"read"}); err != nil {
			t.Fatalf("create custom role: %v", err)
		}
		body := map[string]interface{}{
			"username": "customroleuser",
			"email":    "customrole@example.com",
			"role":     "reviewer",
		}
		r, w := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/users", body)
		h.CreateUser(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
		var count int
		if err := usersDB.QueryRow(`SELECT COUNT(*) FROM users WHERE username = ?`, "customroleuser").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != 0 {
			t.Fatalf("created %d users with a custom role, want none", count)
		}
	})
}

func TestAdminHandler_CreateUserFormUsesTheActivationFlow(t *testing.T) {
	h, _, usersDB := newAdminTestHandler(t)
	previousConfig := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.PublicOrigin = "https://configured.example.org"
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previousConfig) })
	form := url.Values{
		"username": {"formuser"},
		"email":    {"formuser@example.org"},
		"role":     {"user"},
	}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/users", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = withReqCtxValue(r, "admin_id", int64(77))
	w := httptest.NewRecorder()
	h.CreateUserForm(w, r)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/server/administration/users" {
		t.Fatalf("status/location = %d/%q, want 303 and users page; body=%s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("activation response headers = %v", w.Header())
	}
	var viewCookie *http.Cookie
	for _, cookie := range w.Result().Cookies() {
		if cookie.Name == adminUserActivationViewCookie {
			viewCookie = cookie
		}
	}
	if viewCookie == nil || !viewCookie.HttpOnly || viewCookie.Value == "" || strings.Contains(viewCookie.Value, "activate") {
		t.Fatalf("expected a one-time view identifier cookie, got %+v", viewCookie)
	}
	viewRequest := httptest.NewRequest(http.MethodGet, "/server/administration/users", nil)
	viewRequest.AddCookie(viewCookie)
	activationURL := TakeAdminSecretView(httptest.NewRecorder(), viewRequest, 77, adminUserActivationViewCookie)
	if !strings.HasPrefix(activationURL, "https://configured.example.org/server/auth/activate/") {
		t.Fatalf("one-time activation URL = %q", activationURL)
	}
	if replay := TakeAdminSecretView(httptest.NewRecorder(), viewRequest, 77, adminUserActivationViewCookie); replay != "" {
		t.Fatalf("activation URL replay returned %q", replay)
	}
	activationToken := strings.TrimPrefix(activationURL, "https://configured.example.org/server/auth/activate/")
	var status string
	var passwordHash sql.NullString
	if err := usersDB.QueryRow("SELECT account_status, password_hash FROM users WHERE username = ?", "formuser").Scan(&status, &passwordHash); err != nil {
		t.Fatalf("load newly created user: %v", err)
	}
	if status != "pending_activation" || passwordHash.Valid {
		t.Fatalf("new user status/password = %q/%v, want pending_activation/no password", status, passwordHash.Valid)
	}
	if !(&models.UserActivationModel{Store: storeForDB(usersDB)}).IsValid(activationToken, time.Now()) {
		t.Fatal("revealed activation URL does not contain a valid one-time token")
	}
}

func TestAdminHandler_CreateUserFormRefusalRendersUsersPage(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	previousRenderer := middleware.RenderHTML
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		if name != "admin/admin_users.tmpl" {
			t.Errorf("refusal template = %q", name)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte("Users"))
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	r := httptest.NewRequest(http.MethodPost, "/server/administration/users", strings.NewReader(`{"username":"bad"}`))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.CreateUserForm(w, r)
	if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" || !strings.Contains(w.Body.String(), "Users") {
		t.Fatalf("refusal status/location/body = %d/%q/%q", w.Code, w.Header().Get("Location"), w.Body.String())
	}
}

// setAdminCurrentUser adds a regular user to the request context for handler tests.
func setAdminCurrentUser(r *http.Request, id int64) *http.Request {
	return withReqCtxValue(r, middleware.UserContextKey, &models.User{ID: id})
}

func TestAdminSettingResponseRedactsSecrets(t *testing.T) {
	response := adminSettingResponse(&models.Setting{Key: "db.password", Value: "must-not-be-returned"})
	if response.Value != "" {
		t.Fatalf("secret setting value = %q, want empty", response.Value)
	}
}

// TestAdminHandler_ListSettings_GetSetting_UpdateSetting exercises settings
// endpoints backed by the canonical YAML configuration files.
func TestAdminHandler_ListSettings_GetSetting_UpdateSetting(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	if err := config.WriteSetting("branding.title", "Weather"); err != nil {
		t.Fatalf("seed setting: %v", err)
	}

	t.Run("ListSettings success", func(t *testing.T) {
		r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/settings")
		h.ListSettings(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var settings []map[string]interface{}
		decodeAdminAPIData(t, w.Body.Bytes(), &settings)
		found := false
		for _, setting := range settings {
			if setting["key"] == "branding.title" {
				found = true
			}
		}
		if !found {
			t.Fatalf("settings payload omitted branding.title: %+v", settings)
		}
	})

	t.Run("GetSetting found", func(t *testing.T) {
		r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/settings/branding.title")
		r = setURLParam(r, "key", "branding.title")
		h.GetSetting(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var setting route.AdminSettingResponse
		decodeAdminAPIData(t, w.Body.Bytes(), &setting)
		if setting.Key != "branding.title" || setting.Value != "Weather" {
			t.Fatalf("setting response = %+v, want branding.title=Weather", setting)
		}
	})

	t.Run("GetSetting not found returns 404", func(t *testing.T) {
		r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/settings/does.not.exist")
		r = setURLParam(r, "key", "does.not.exist")
		h.GetSetting(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("UpdateSetting success", func(t *testing.T) {
		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/server/administration/settings/branding.title", map[string]interface{}{"value": "New Title"})
		r = setURLParam(r, "key", "branding.title")
		h.UpdateSetting(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("UpdateSetting rejects unknown fields", func(t *testing.T) {
		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/server/administration/settings/branding.title", map[string]interface{}{
			"value": "New Title",
			"extra": true,
		})
		r = setURLParam(r, "key", "branding.title")
		h.UpdateSetting(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("UpdateSetting missing value returns 400", func(t *testing.T) {
		r, w := newTestContextJSON(t, http.MethodPut, "/api/v1/server/administration/settings/server.branding.title", map[string]interface{}{})
		r = setURLParam(r, "key", "server.branding.title")
		h.UpdateSetting(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestAdminHandler_ListAuditLogs_QueriesNonexistentColumns is a regression
// test documenting a genuine production bug in
// src/server/handler/admin.go ListAuditLogs: the query selects
// a.user_id, a.resource, a.created_at from audit_log, but the real
// ServerSchema's audit_log table (src/database/server_schema.go) has
// no such columns - the actual columns are actor_id, resource_type,
// resource_id, and timestamp. This endpoint always returns 500 against the
// real schema instead of listing audit log entries.
func TestAdminHandler_ListAuditLogs_QueriesNonexistentColumns(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/logs/audit-logs")
	h.ListAuditLogs(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("BUG admin.go ListAuditLogs: status = %d, want 200 (query references nonexistent audit_log columns user_id/resource/created_at); body=%s", w.Code, w.Body.String())
	}
}

// TestAdminHandler_ClearAuditLogs_QueriesNonexistentColumn documents the
// same root-cause bug as ListAuditLogs applied to ClearAuditLogs: it
// DELETEs "WHERE created_at < ?" but audit_log's real time column is
// "timestamp", so this always 500s instead of clearing old entries.
func TestAdminHandler_ClearAuditLogs_QueriesNonexistentColumn(t *testing.T) {
	h, _, _ := newAdminTestHandler(t)
	r, w := newTestContext(http.MethodDelete, "/api/v1/server/administration/logs/audit-logs")
	h.ClearAuditLogs(w, r)

	if w.Code != http.StatusOK {
		t.Errorf("BUG admin.go ClearAuditLogs: status = %d, want 200 (DELETE references nonexistent audit_log.created_at column, real column is 'timestamp'); body=%s", w.Code, w.Body.String())
	}
}

// TestAdminHandler_GetLogsStats_CountsRecentRowsByInstant covers GetLogsStats
// against the real audit_log columns (status/timestamp). The
// recent_24h figure used to be produced by
// "WHERE timestamp >= datetime('now', '-1 day')", which returns NULL for a row
// stored in the driver's local-zone time.Time.String() layout: the zone-skewed
// row seeded below was therefore never counted, and the row whose skewed text
// reads as recent but whose true instant is four days old would be counted by
// any text comparison. Both expectations fail against that implementation, on
// any host timezone.
func TestAdminHandler_GetLogsStats_CountsRecentRowsByInstant(t *testing.T) {
	h, serverDB, _ := newAdminTestHandler(t)
	now := time.Now()

	seeds := []struct {
		ulid      string
		status    string
		timestamp string
	}{
		// Canonical UTC text, minutes old: recent.
		{"ulid-utc-recent", "success", dbtime.FormatSQLTimestamp(now.Add(-time.Minute))},
		// Canonical UTC text, well outside the window: not recent.
		{"ulid-utc-old", "error", dbtime.FormatSQLTimestamp(now.Add(-48 * time.Hour))},
		// Truly minutes old, but its wall-clock text reads eleven hours in the
		// past: still recent.
		{"ulid-west-recent", "success", now.Add(-time.Minute).In(handlerZoneWest).Format(handlerLocalLayout)},
		// Truly four days old, but its wall-clock text reads thirteen hours
		// later than the instant: still not recent.
		{"ulid-east-old", "error", now.Add(-96 * time.Hour).In(handlerZoneEast).Format(handlerLocalLayout)},
		// Uninterpretable: never counted as recent.
		{"ulid-unparseable", "success", "not-a-timestamp"},
	}
	for _, seed := range seeds {
		if _, err := serverDB.Exec(`INSERT INTO audit_log (ulid, timestamp, actor_type, actor_id, action, status)
			VALUES (?, ?, 'admin', 1, 'test.action', ?)`, seed.ulid, seed.timestamp, seed.status); err != nil {
			t.Fatalf("seed audit log %s: %v", seed.ulid, err)
		}
	}

	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/logs/audit-logs/stats")
	h.GetLogsStats(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	decodeAdminAPIData(t, w.Body.Bytes(), &resp)
	if total, _ := resp["total"].(float64); total != 5 {
		t.Fatalf("total = %v, want 5", resp["total"])
	}
	if errors, _ := resp["errors"].(float64); errors != 2 {
		t.Errorf("errors = %v, want 2", resp["errors"])
	}
	if success, _ := resp["success"].(float64); success != 3 {
		t.Errorf("success = %v, want 3", resp["success"])
	}
	if recent, _ := resp["recent_24h"].(float64); recent != 2 {
		t.Errorf("recent_24h = %v, want 2 (the canonical and the zone-skewed row from minutes ago)", resp["recent_24h"])
	}
}

// TestAdminHandler_GetTasksStats_Success covers the scheduler stats
// endpoint, whose queries correctly reference real scheduler_tasks
// columns (enabled, last_status).
func TestAdminHandler_GetTasksStats_Success(t *testing.T) {
	h, serverDB, _ := newAdminTestHandler(t)
	if _, err := serverDB.Exec(`INSERT INTO scheduler_tasks (id, name, schedule, enabled, last_status) VALUES ('t1', 'rotate-logs', 'daily', 1, 'ok')`); err != nil {
		t.Fatalf("seed scheduler state: %v", err)
	}

	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/scheduler/stats")
	h.GetTasksStats(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var resp map[string]interface{}
	decodeAdminAPIData(t, w.Body.Bytes(), &resp)
	if total, _ := resp["total"].(float64); total != 1 {
		t.Fatalf("total = %v, want 1", resp["total"])
	}
}

// TestAdminHandler_GetSystemStats_Success exercises the dual-DB (server +
// users) system stats aggregation.
func TestAdminHandler_GetSystemStats_Success(t *testing.T) {
	h, _, usersDB := newAdminTestHandler(t)
	if _, err := (&models.UserModel{Store: storeForDB(usersDB)}).CreateUserAccount("erin", "erin@example.com", "password123", "user"); err != nil {
		t.Fatalf("seed user: %v", err)
	}

	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/stats")
	h.GetSystemStats(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
}

// TestAdminHandler_GetScheduledTasksReturnsCanonicalRows covers reading the
// canonical scheduler_tasks table and decoding its Unix-second timestamps.
func TestAdminHandler_GetScheduledTasksReturnsCanonicalRows(t *testing.T) {
	h, serverDB, _ := newAdminTestHandler(t)
	if _, err := serverDB.Exec(`INSERT INTO scheduler_tasks (id, name, schedule, enabled) VALUES ('t1', 'rotate-logs', 'daily', 1)`); err != nil {
		t.Fatalf("seed scheduler state: %v", err)
	}

	r, w := newTestContext(http.MethodGet, "/api/v1/server/administration/scheduler")
	h.GetScheduledTasks(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var tasks []map[string]interface{}
	decodeAdminAPIData(t, w.Body.Bytes(), &tasks)
	if len(tasks) != 1 || tasks[0]["name"] != "rotate-logs" {
		t.Errorf("tasks = %#v, want the seeded canonical task", tasks)
	}
}

func TestAdminHandlerOwnTokenListRotateAndRevoke(t *testing.T) {
	h, _, usersDB := newAdminTestHandler(t)
	admin, err := (&models.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("own-token-admin", "own-token@example.com", "fixture-password-for-token-test", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	tokens := &models.TokenModelV2{Store: storeForDB(usersDB)}
	original, err := tokens.CreateToken(models.OwnerTypeAdmin, admin.ID, "integration token", models.ScopeRead, 0)
	if err != nil {
		t.Fatalf("create admin token: %v", err)
	}

	listRequest, listResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/me/tokens")
	listRequest.Header.Set("Accept", "application/json")
	listRequest = withAdminID(listRequest, int(admin.ID))
	h.ListOwnAdminTokens(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || strings.Contains(listResponse.Body.String(), original.Token) || strings.Contains(listResponse.Body.String(), original.TokenHash) {
		t.Fatalf("token list response = %d %s; secret material must not be returned", listResponse.Code, listResponse.Body.String())
	}
	var listed []models.Token
	decodeAdminAPIData(t, listResponse.Body.Bytes(), &listed)
	foundOriginal := false
	for _, listedToken := range listed {
		if listedToken.ID == original.ID {
			foundOriginal = true
		}
		if listedToken.Token != "" || listedToken.TokenHash != "" {
			t.Fatalf("listed token metadata contains secret material: %#v", listedToken)
		}
	}
	if !foundOriginal {
		t.Fatalf("listed tokens = %#v, want original token metadata", listed)
	}

	rotateRequest, rotateResponse := newTestContext(http.MethodPost, "/api/v1/server/administration/me/tokens/"+strconv.FormatInt(original.ID, 10)+"/rotate")
	rotateRequest.Header.Set("Accept", "application/json")
	rotateRequest = setURLParam(rotateRequest, "token_id", strconv.FormatInt(original.ID, 10))
	rotateRequest = withAdminID(rotateRequest, int(admin.ID))
	h.RotateOwnAdminToken(rotateResponse, rotateRequest)
	if rotateResponse.Code != http.StatusOK {
		t.Fatalf("rotate status = %d, body=%s", rotateResponse.Code, rotateResponse.Body.String())
	}
	var rotated models.Token
	decodeAdminAPIData(t, rotateResponse.Body.Bytes(), &rotated)
	if rotated.Token == "" || rotated.Token == original.Token || rotated.ID != original.ID {
		t.Fatalf("rotated token = %#v, want the same token ID and a newly revealed secret", rotated)
	}
	if _, err := tokens.ValidateToken(original.Token); err == nil {
		t.Fatal("the old token remained valid after rotation")
	}
	if _, err := tokens.ValidateToken(rotated.Token); err != nil {
		t.Fatalf("rotated token did not validate: %v", err)
	}

	revokeRequest, revokeResponse := newTestContext(http.MethodDelete, "/api/v1/server/administration/me/tokens/"+strconv.FormatInt(rotated.ID, 10))
	revokeRequest.Header.Set("Accept", "application/json")
	revokeRequest = setURLParam(revokeRequest, "token_id", strconv.FormatInt(rotated.ID, 10))
	revokeRequest = withAdminID(revokeRequest, int(admin.ID))
	h.RevokeOwnAdminToken(revokeResponse, revokeRequest)
	if revokeResponse.Code != http.StatusNoContent || revokeResponse.Body.Len() != 0 {
		t.Fatalf("revoke response = %d %q, want empty 204", revokeResponse.Code, revokeResponse.Body.String())
	}
	if _, err := tokens.ValidateToken(rotated.Token); err == nil {
		t.Fatal("the token remained valid after revocation")
	}
}
