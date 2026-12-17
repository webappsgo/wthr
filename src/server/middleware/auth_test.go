package middleware

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	_ "modernc.org/sqlite"
)

// okHandler is a stub next-handler that writes 200 "ok", used by tests that
// only care about whether the middleware let the request through.
var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
})

// openAuthTestUsersDB opens an in-memory users.db seeded with the real
// UsersSchema and installs it as the global dual DB. This is required
// because AuthMiddleware constructs models.UserModel{DB: db} /
// models.SessionModel{DB: db} / models.TokenModel{DB: db} from the *sql.DB
// argument it's given, but every method on those model types (Create,
// GetByID, GetByToken, ...) ignores the struct's DB field entirely and
// queries database.GetUsersDB() (the package-level global) instead - see
// src/server/model/user.go:176 and session.go:70. So the db argument
// AuthMiddleware/RequireAuth/OptionalAuth accept is effectively dead;
// database.SetGlobalDualDB must be set for any of this to work, in
// production as well as in tests.
func openAuthTestUsersDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:auth_users_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open users sqlite: %v", err)
	}
	if _, err := db.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply UsersSchema: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close users database: %v", err)
		}
	})

	database.SetGlobalDualDB(&database.DualDB{Users: db})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })

	return db
}

// TestAuthMiddleware_RequiredRejectsUnauthenticatedJSON verifies a required
// auth request with no session/token and a non-HTML Accept header gets a
// 401 JSON response rather than a redirect.
func TestAuthMiddleware_RequiredRejectsUnauthenticatedJSON(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)

	handler := RequireAuth(storeForDB(usersDB))(okHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	req.Header.Set("Accept", "application/json")
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for unauthenticated required-auth API request", w.Code)
	}
}

func TestAuthMiddlewareRequiresMFAEnrollmentAndAllowsSecurityRoutes(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)
	t.Setenv("CONFIG_DIR", t.TempDir())
	if err := config.WriteSetting("user.auth.require_2fa", true); err != nil {
		t.Fatalf("enable required user MFA: %v", err)
	}
	user, err := (&models.UserModel{Store: storeForDB(usersDB)}).CreateUserAccount("mfa-user", "mfa-user@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	session, err := (&models.SessionModel{Store: storeForDB(usersDB)}).CreateSession(user.ID, 3600)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	handler := RequireAuth(storeForDB(usersDB))(okHandler)
	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", "application/json")
		r.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: session.ID})
		return r
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, request("/users/settings"))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "MFA_ENROLLMENT_REQUIRED") || !strings.Contains(w.Body.String(), "/users/security") {
		t.Fatalf("unenrolled account response = %d %s; want 403 with security link", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, request("/users/security"))
	if w.Code != http.StatusOK {
		t.Fatalf("security page status = %d; want 200", w.Code)
	}
	if _, err := usersDB.Exec(`INSERT INTO totp_secrets (user_type, user_id, secret, state) VALUES ('user', ?, 'test-secret', 'active')`, user.ID); err != nil {
		t.Fatalf("activate user TOTP: %v", err)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, request("/users/settings"))
	if w.Code != http.StatusOK {
		t.Fatalf("enrolled account status = %d; want 200", w.Code)
	}
}

func TestMFAEnrollmentExemptPaths(t *testing.T) {
	config.SetGlobalConfig(config.DefaultAppConfig())
	t.Cleanup(func() { config.SetGlobalConfig(nil) })
	for _, path := range []string{
		"/server/auth/logout",
		"/api/v1/server/auth/logout",
		"/users/security",
		"/api/v1/users/security/totp",
		"/users/reauthenticate",
		"/api/v1/users/reauthenticate/passkey/challenge",
		"/server/administration/setup/totp",
		"/server/administration/alice/profile/security",
	} {
		if !isMFAEnrollmentExemptPath(httptest.NewRequest(http.MethodPost, path, nil)) {
			t.Errorf("%s should be exempt while enrolling", path)
		}
	}
	for _, path := range []string{"/users/settings", "/server/administration/alice/profile", "/server/administration/setup/password"} {
		if isMFAEnrollmentExemptPath(httptest.NewRequest(http.MethodGet, path, nil)) {
			t.Errorf("%s must remain gated", path)
		}
	}
}

func TestEnforceMFAEnrollmentAdminRendersSecurityLink(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)
	t.Setenv("CONFIG_DIR", t.TempDir())
	if err := config.WriteSetting("security.mfa.enabled", true); err != nil {
		t.Fatalf("enable required admin MFA: %v", err)
	}
	cfg := config.DefaultAppConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(nil) })
	previousRenderer := RenderHTML
	RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, data map[string]interface{}) {
		if name != "page/error.tmpl" || data["SecurityURL"] != "/server/administration/alice/profile/security" {
			t.Errorf("HTML enrollment response = %q %#v", name, data)
		}
		w.WriteHeader(status)
	}
	t.Cleanup(func() { RenderHTML = previousRenderer })
	admin := &models.Admin{Username: "alice"}
	ctx := reqctx.SetValue(httptest.NewRequest(http.MethodGet, "/server/administration/alice/profile", nil).Context(), "admin", admin)
	ctx = reqctx.SetValue(ctx, "admin_id", 42)
	r := httptest.NewRequest(http.MethodGet, "/server/administration/alice/profile", nil).WithContext(ctx)
	r.Header.Set("Accept", "text/html")
	w := httptest.NewRecorder()
	if enforceMFAEnrollment(w, r, "admin", 42, storeForDB(usersDB)) {
		t.Fatal("unenrolled administrator was allowed to continue")
	}
	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", w.Code)
	}
}

// TestAuthMiddleware_RequiredRedirectsBrowser verifies an HTML request with
// no auth is redirected to the login page instead of getting a JSON 401.
func TestAuthMiddleware_RequiredRedirectsBrowser(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)

	handler := RequireAuth(storeForDB(usersDB))(okHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	req.Header.Set("Accept", "text/html")
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("status = %d, want 302 redirect for unauthenticated browser request", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/server/auth/login" {
		t.Errorf("Location = %q, want /server/auth/login", loc)
	}
}

// TestAuthMiddleware_OptionalAllowsUnauthenticated verifies OptionalAuth
// lets an unauthenticated request through to the handler.
func TestAuthMiddleware_OptionalAllowsUnauthenticated(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsAuthenticated(r) {
			t.Error("IsAuthenticated() = true, want false for anonymous request")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := OptionalAuth(storeForDB(usersDB))(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for optional-auth anonymous request", w.Code)
	}
}

// TestAuthMiddleware_ValidSessionCookieAuthenticates seeds a real user and
// session (via the real model layer, against the global users DB) and
// verifies a request carrying that session cookie is authenticated and the
// user/session context keys are populated for downstream handlers.
func TestAuthMiddleware_ValidSessionCookieAuthenticates(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)

	userModel := &models.UserModel{Store: storeForDB(usersDB)}
	user, err := userModel.CreateUserAccount("alice", "alice@example.com", "correct horse battery staple")
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	sessionModel := &models.SessionModel{Store: storeForDB(usersDB)}
	session, err := sessionModel.CreateSession(user.ID, 3600)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, ok := GetCurrentUser(r)
		if !ok {
			t.Error("GetCurrentUser: not found in context, want the seeded user")
		} else if got.Username != "alice" {
			t.Errorf("GetCurrentUser().Username = %q, want alice", got.Username)
		}
		if _, ok := GetCurrentSession(r); !ok {
			t.Error("GetCurrentSession: not found in context, want the seeded session")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := RequireAuth(storeForDB(usersDB))(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	req.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: session.ID})
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200 for valid session cookie", w.Code)
	}
}

func TestAuthMiddlewareHeadAndOptionsDoNotMutateSessionState(t *testing.T) {
	for _, method := range []string{http.MethodHead, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			usersDB := openAuthTestUsersDB(t)
			user, err := (&models.UserModel{Store: storeForDB(usersDB)}).CreateUserAccount("probe-user", "probe@example.com", "correct horse battery staple")
			if err != nil {
				t.Fatalf("create user: %v", err)
			}
			sessions := &models.SessionModel{Store: storeForDB(usersDB)}
			session, err := sessions.CreateSession(user.ID, 3600)
			if err != nil {
				t.Fatalf("create session: %v", err)
			}
			old := time.Now().Add(-time.Hour).UTC()
			if _, err := usersDB.Exec(`UPDATE user_sessions SET last_used_at = ? WHERE user_id = ?`, old.Format(time.RFC3339Nano), user.ID); err != nil {
				t.Fatalf("age session: %v", err)
			}

			handler := RequireAuth(storeForDB(usersDB))(okHandler)
			request := httptest.NewRequest(method, "/users/settings", nil)
			request.Header.Set("Accept", "application/json")
			request.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: session.ID})
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", response.Code)
			}
			var got string
			if err := usersDB.QueryRow(`SELECT last_used_at FROM user_sessions WHERE user_id = ?`, user.ID).Scan(&got); err != nil {
				t.Fatalf("read session activity: %v", err)
			}
			if got != old.Format(time.RFC3339Nano) {
				t.Errorf("last_used_at = %q, want unchanged %q", got, old.Format(time.RFC3339Nano))
			}
		})
	}
}

func TestAuthMiddlewareInvalidatesLegacyImpersonationSession(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)
	if _, err := usersDB.Exec(`INSERT INTO users (username, email, password_hash, display_name, is_active, is_banned) VALUES (?, ?, ?, ?, 1, 0)`, "legacy-user", "legacy@example.com", "hash", "Legacy User"); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	sessions := &models.SessionModel{Store: storeForDB(usersDB)}
	session, err := sessions.CreateSession(1, 3600)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	if err := sessions.UpdateData(session.ID, map[string]interface{}{"admin_impersonation": true}); err != nil {
		t.Fatalf("mark legacy session: %v", err)
	}
	handler := RequireAuth(storeForDB(usersDB))(okHandler)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: session.ID})
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if _, err := sessions.GetByID(session.ID); err == nil {
		t.Fatal("legacy impersonation session remains valid")
	}
}

// TestAuthMiddleware_InvalidSessionCookieRejected verifies a session cookie
// value that doesn't match any stored session hash is treated as
// unauthenticated (not a crash, not a false-positive auth).
func TestAuthMiddleware_InvalidSessionCookieRejected(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)

	handler := RequireAuth(storeForDB(usersDB))(okHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/users/settings", nil)
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: "totally-bogus-session-token"})
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for invalid session cookie", w.Code)
	}
}

// TestRequireAdmin covers both the missing-user and non-admin-role reject
// paths plus the admin-role accept path.
func TestRequireAdmin(t *testing.T) {
	tests := []struct {
		name       string
		setContext func(r *http.Request) *http.Request
		wantStatus int
	}{
		{
			name:       "no user in context",
			setContext: func(r *http.Request) *http.Request { return r },
			wantStatus: http.StatusUnauthorized,
		},
		{
			name: "regular user role",
			setContext: func(r *http.Request) *http.Request {
				ctx := reqctx.SetValue(r.Context(), UserContextKey, &models.User{ID: 1, Username: "bob", Role: "user"})
				return r.WithContext(ctx)
			},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "admin role",
			setContext: func(r *http.Request) *http.Request {
				ctx := reqctx.SetValue(r.Context(), UserContextKey, &models.User{ID: 2, Username: "root", Role: "admin"})
				return r.WithContext(ctx)
			},
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := RequireAdmin()(okHandler)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			req = tt.setContext(req)
			handler.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// TestIsAdmin covers the true/false boundary for the IsAdmin helper.
func TestIsAdmin(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	if IsAdmin(req) {
		t.Error("IsAdmin() = true, want false with no user in context")
	}

	ctx := reqctx.SetValue(req.Context(), UserContextKey, &models.User{ID: 1, Role: "user"})
	req = req.WithContext(ctx)
	if IsAdmin(req) {
		t.Error("IsAdmin() = true, want false for a regular-role user")
	}

	ctx = reqctx.SetValue(req.Context(), UserContextKey, &models.User{ID: 2, Role: "admin"})
	req = req.WithContext(ctx)
	if !IsAdmin(req) {
		t.Error("IsAdmin() = false, want true for an admin-role user")
	}
}

// TestRestrictAdminToAdminRoutes_ClearsAdminContextOnNonAdminRoute verifies
// an admin user hitting a non-admin, non-exempt path has their user/session
// context wiped so they're treated as anonymous.
//
// Under gin.Context, this used to document a real production bug: auth.go
// "cleared" the admin by calling c.Set(UserContextKey, nil) /
// c.Set(SessionContextKey, nil) rather than removing the key, and
// gin.Context has no Delete - so the key still "existed" in the context map
// with a nil value, and IsAuthenticated (which only checks existence, not
// type) incorrectly kept reporting true for a "cleared" admin.
//
// reqctx.Get closes this gap by design: reqctx.SetValue(ctx, key, nil) followed
// by reqctx.GetValue(ctx, key) reports ok=false, because reqctx treats a nil
// stored value as absent (see reqctx.Get). So the same c.Set(key, nil)-style
// clear that used to leave gin's Context reporting "exists" now correctly
// reports "absent" under reqctx, and this test passes without any change to
// auth.go's clearing logic.
func TestRestrictAdminToAdminRoutes_ClearsAdminContextOnNonAdminRoute(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsAuthenticated(r) {
			t.Error("admin user context should have been cleared on a non-admin route")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := RestrictAdminToAdminRoutes()(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/weather/today", nil)
	ctx := reqctx.SetValue(req.Context(), UserContextKey, &models.User{ID: 1, Role: "admin"})
	req = req.WithContext(ctx)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

// TestRestrictAdminToAdminRoutes_ExemptsAPIRoutes verifies /api paths are
// skipped entirely (admin context left untouched).
func TestRestrictAdminToAdminRoutes_ExemptsAPIRoutes(t *testing.T) {
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !IsAuthenticated(r) {
			t.Error("admin user context should be preserved on an exempted /api route")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := RestrictAdminToAdminRoutes()(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/weather", nil)
	ctx := reqctx.SetValue(req.Context(), UserContextKey, &models.User{ID: 1, Role: "admin"})
	req = req.WithContext(ctx)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", w.Code)
	}
}

func TestUserAPIAuthMiddlewareKeepsStaticResourcesProtected(t *testing.T) {
	usersDB := openAuthTestUsersDB(t)
	handler := UserAPIAuthMiddleware(storeForDB(usersDB), "/api/v1")(okHandler)
	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
	}{
		{name: "public profile read", method: http.MethodGet, path: "/api/v1/users/alice", wantStatus: http.StatusOK},
		{name: "static settings resource", method: http.MethodGet, path: "/api/v1/users/settings", wantStatus: http.StatusUnauthorized},
		{name: "static token resource", method: http.MethodGet, path: "/api/v1/users/tokens", wantStatus: http.StatusUnauthorized},
		{name: "static avatar resource", method: http.MethodGet, path: "/api/v1/users/avatar", wantStatus: http.StatusUnauthorized},
		{name: "profile writes remain protected", method: http.MethodPost, path: "/api/v1/users/alice", wantStatus: http.StatusUnauthorized},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, tt.path, nil)
			req.Header.Set("Accept", "application/json")
			handler.ServeHTTP(w, req)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// TestBlockAdminFromUserRoutes covers: non-/users route passes through
// untouched, admin hitting /users gets blocked (JSON for API, redirect for
// HTML), and a regular user hitting /users passes through.
func TestBlockAdminFromUserRoutes(t *testing.T) {
	tests := []struct {
		name       string
		path       string
		role       string
		accept     string
		wantStatus int
	}{
		{"non-users route always passes", "/weather/today", "admin", "application/json", http.StatusOK},
		{"admin blocked from users route (API)", "/users/settings", "admin", "application/json", http.StatusForbidden},
		{"admin blocked from users route (HTML)", "/users/settings", "admin", "text/html", http.StatusFound},
		{"regular user allowed on users route", "/users/settings", "user", "application/json", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler := BlockAdminFromUserRoutes()(okHandler)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, tt.path, nil)
			req.Header.Set("Accept", tt.accept)
			ctx := reqctx.SetValue(req.Context(), UserContextKey, &models.User{ID: 1, Role: tt.role})
			req = req.WithContext(ctx)
			handler.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}
