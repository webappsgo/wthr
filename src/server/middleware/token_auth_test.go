package middleware

import (
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	_ "modernc.org/sqlite"
)

// openTokenAuthTestDBs opens two in-memory SQLite databases seeded with the
// real production schemas (database.ServerSchema / database.UsersSchema) -
// the same schemas database.InitDualDB applies in production - so tests fail
// the same way production would if a model queries a table that doesn't
// actually exist.
func openTokenAuthTestDBs(t *testing.T) (serverDB, usersDB *sql.DB) {
	t.Helper()
	clearRateLimitTestCounter(t, rateLimitAuthFailures, "192.0.2.1")
	seed := time.Now().UnixNano()

	sDSN := fmt.Sprintf("file:token_auth_server_%d?mode=memory&cache=shared", seed)
	sDB, err := sql.Open("sqlite", sDSN)
	if err != nil {
		t.Fatalf("open server sqlite: %v", err)
	}
	if _, err := sDB.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply ServerSchema: %v", err)
	}
	t.Cleanup(func() { _ = sDB.Close() })

	uDSN := fmt.Sprintf("file:token_auth_users_%d?mode=memory&cache=shared", seed+1)
	uDB, err := sql.Open("sqlite", uDSN)
	if err != nil {
		t.Fatalf("open users sqlite: %v", err)
	}
	if _, err := uDB.Exec(database.UsersSchema); err != nil {
		t.Fatalf("apply UsersSchema: %v", err)
	}
	t.Cleanup(func() { _ = uDB.Close() })

	// AdminModel.GetByAPIToken / TokenModelV2 (src/server/model/admin.go:352,
	// token_v2.go) ignore the *sql.DB they're constructed with and query
	// database.GetServerDB() / database.GetUsersDB() directly - the same dead
	// DB parameter pattern found in auth.go/server_context.go/setup.go. If
	// the global dual DB isn't set, GetServerDB() returns nil and any
	// QueryRow call on it panics with a nil pointer dereference instead of
	// failing gracefully. Registering it here keeps these tests from
	// crashing and matches what production wiring actually depends on.
	database.SetGlobalDualDB(&database.DualDB{Server: sDB, Users: uDB})
	t.Cleanup(func() { database.SetGlobalDualDB(nil) })

	return sDB, uDB
}

// TestDetectTokenType covers the prefix-based token-type router, including
// the longer compound agent prefixes taking precedence over their shorter
// standalone counterparts (adm_agt_ must never be misdetected as adm_).
func TestDetectTokenType(t *testing.T) {
	tests := []struct {
		name  string
		token string
		want  TokenType
	}{
		{"admin token", "adm_abc123", TokenTypeAdmin},
		{"user token", "usr_abc123", TokenTypeUser},
		{"org token", "org_abc123", TokenTypeOrg},
		{"admin agent token", "adm_agt_abc123", TokenTypeAdminAgent},
		{"user agent token", "usr_agt_abc123", TokenTypeUserAgent},
		{"org agent token", "org_agt_abc123", TokenTypeOrgAgent},
		{"unknown prefix", "xyz_abc123", TokenTypeUnknown},
		{"empty token", "", TokenTypeUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := DetectTokenType(tt.token); got != tt.want {
				t.Errorf("DetectTokenType(%q) = %v, want %v", tt.token, got, tt.want)
			}
		})
	}
}

// TestValidateTokenPrefix covers the accept/reject boundary directly.
func TestValidateTokenPrefix(t *testing.T) {
	if err := ValidateTokenPrefix("adm_validlookingtoken"); err != nil {
		t.Errorf("ValidateTokenPrefix(adm_...) = %v, want nil", err)
	}
	if err := ValidateTokenPrefix("not-a-real-prefix"); err == nil {
		t.Error("ValidateTokenPrefix(garbage) = nil, want error")
	}
}

// TestTokenAuthMiddleware_RejectsMissingAuthHeader verifies a request with
// no Authorization header is rejected with 401.
func TestTokenAuthMiddleware_RejectsMissingAuthHeader(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)

	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for missing Authorization header", w.Code)
	}
}

// TestTokenAuthMiddleware_RejectsMalformedAuthHeader verifies a non-Bearer
// Authorization header is rejected.
func TestTokenAuthMiddleware_RejectsMalformedAuthHeader(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)

	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for non-Bearer Authorization header", w.Code)
	}
}

// TestTokenAuthMiddleware_RejectsUnknownTokenPrefix verifies a bearer token
// with no recognized prefix is rejected before any DB lookup.
func TestTokenAuthMiddleware_RejectsUnknownTokenPrefix(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)

	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token-prefix")
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for unrecognized token prefix", w.Code)
	}
}

// TestTokenAuthMiddleware_RejectsUnvalidatedAdminToken verifies an adm_
// token with no matching row in admins'
// api_token/api_token_hash is rejected with 401 rather than panicking or
// succeeding.
func TestTokenAuthMiddleware_RejectsUnvalidatedAdminToken(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)

	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	req.Header.Set("Authorization", "Bearer adm_doesnotexist000000000000")
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401 for unknown admin token", w.Code)
	}
}

func TestTokenAuthMiddleware_AdminTokenSetsAdminIDContext(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)
	adminModel := &model.AdminModel{Store: storeForDB(usersDB)}
	admin, err := adminModel.CreateAdminAccount("contextadmin", "contextadmin@example.com", "StrongPassword123!", true)
	if err != nil {
		t.Fatalf("CreateAdminAccount: %v", err)
	}
	token, err := adminModel.RegenerateAPIToken(admin.ID)
	if err != nil {
		t.Fatalf("RegenerateAPIToken: %v", err)
	}

	var gotAdminID interface{}
	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAdminID, _ = reqctx.GetValue(r.Context(), "admin_id")
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if gotAdminID != int(admin.ID) {
		t.Errorf("admin_id context = %v, want %d", gotAdminID, admin.ID)
	}
}

// TestTokenAuthMiddleware_RejectsAgentAndOrgTokens verifies the
// not-yet-implemented token types (agent/org - PART 35/36 explicitly not
// implemented per this project's optional-rules.md) are always rejected
// rather than accidentally authenticating.
func TestTokenAuthMiddleware_RejectsAgentAndOrgTokens(t *testing.T) {
	tokens := []string{
		"adm_agt_00000000000000000000000000000000",
		"usr_agt_00000000000000000000000000000000",
		"org_agt_00000000000000000000000000000000",
		"org_00000000000000000000000000000000",
	}

	for _, tok := range tokens {
		t.Run(tok, func(t *testing.T) {
			serverDB, usersDB := openTokenAuthTestDBs(t)
			handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			handler.ServeHTTP(w, req)

			if w.Code != http.StatusUnauthorized {
				t.Errorf("status = %d, want 401 for unimplemented token type %q", w.Code, tok)
			}
		})
	}
}

// TestTokenAuthMiddleware_UserTokenValidatesAgainstRealSchema proves that a
// usr_ token issued by TokenModelV2 authenticates end-to-end against the
// real production schema. TokenModelV2 used to read and write a table
// literally named "tokens", which existed only in a legacy single-database
// schema that has since been deleted and never in database.UsersSchema - the
// schema actually applied to users.db - so every usr_ token failed with
// "no such table: tokens", surfaced as a generic 401. Both sides now agree on the canonical
// tokens table, so this asserts the positive case: seed usersDB with
// the real UsersSchema, mint a token through the model, and require the
// middleware to accept it and populate the auth context.
func TestTokenAuthMiddleware_UserTokenValidatesAgainstRealSchema(t *testing.T) {
	serverDB, usersDB := openTokenAuthTestDBs(t)

	// The canonical token table must exist in the applied schema - a missing
	// table here is the exact regression this test guards against.
	var count int
	if err := usersDB.QueryRow("SELECT COUNT(*) FROM tokens").Scan(&count); err != nil {
		t.Fatalf("SELECT FROM tokens failed against the real UsersSchema: %v", err)
	}

	// The middleware resolves the token owner through UserModel.GetByID, so
	// the token needs a real owning account row.
	if _, err := usersDB.Exec(`
		INSERT INTO users (id, username, email, password_hash)
		VALUES (42, 'tokenuser', 'tokenuser@example.com', 'argon2id$placeholder')
	`); err != nil {
		t.Fatalf("insert user account: %v", err)
	}

	tokenModel := &model.TokenModelV2{Store: storeForDB(usersDB)}
	created, err := tokenModel.CreateToken(model.OwnerTypeUser, 42, "middleware test", model.ScopeRead, 0)
	if err != nil {
		t.Fatalf("CreateToken() error = %v", err)
	}

	var gotAuthType interface{}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuthType, _ = reqctx.GetValue(r.Context(), "auth_type")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(next)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/protected", nil)
	req.Header.Set("Authorization", "Bearer "+created.Token)
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 for a valid user token: %s", w.Code, w.Body.String())
	}
	if gotAuthType != "user_token" {
		t.Errorf("auth_type in context = %v, want \"user_token\"", gotAuthType)
	}
}

func TestTokenAuthMiddlewareHeadAndOptionsDoNotMutateTokenState(t *testing.T) {
	for _, method := range []string{http.MethodHead, http.MethodOptions} {
		t.Run(method, func(t *testing.T) {
			serverDB, usersDB := openTokenAuthTestDBs(t)
			if _, err := usersDB.Exec(`INSERT INTO users (id, username, email, password_hash) VALUES (71, 'probe-token-user', 'probe-token@example.com', 'argon2id$placeholder')`); err != nil {
				t.Fatalf("insert user: %v", err)
			}
			created, err := (&model.TokenModelV2{Store: storeForDB(usersDB)}).CreateToken(model.OwnerTypeUser, 71, "probe", model.ScopeRead, 0)
			if err != nil {
				t.Fatalf("create token: %v", err)
			}
			handler := TokenAuthMiddleware(storeForDB(serverDB), storeForDB(usersDB))(stubOKHandler)
			request := httptest.NewRequest(method, "/api/v1/protected", nil)
			request.Header.Set("Authorization", "Bearer "+created.Token)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", response.Code, response.Body.String())
			}
			var lastUsed sql.NullString
			if err := usersDB.QueryRow(`SELECT last_used_at FROM tokens WHERE id = ?`, created.ID).Scan(&lastUsed); err != nil {
				t.Fatalf("read token activity: %v", err)
			}
			if lastUsed.Valid {
				t.Errorf("last_used_at = %q, want unchanged NULL", lastUsed.String)
			}
		})
	}
}

// TestRequireAdminToken covers the admin-only gate that must sit behind
// TokenAuthMiddleware on every admin route group. TokenAuthMiddleware accepts
// both adm_ and usr_ tokens, so without this gate a regular user token would
// reach the whole admin API (config writes, scheduler control, server
// restart). The three cases are the full decision surface: admin passes,
// authenticated-but-not-admin is refused, unauthenticated is refused.
func TestRequireAdminToken(t *testing.T) {
	tests := []struct {
		name     string
		authType interface{}
		setAuth  bool
		want     int
	}{
		{"admin token passes", AuthTypeAdminToken, true, http.StatusOK},
		{"user token refused", "user_token", true, http.StatusForbidden},
		{"unauthenticated refused", nil, false, http.StatusForbidden},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setAuthType := func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if tt.setAuth {
						r = r.WithContext(reqctx.SetValue(r.Context(), "auth_type", tt.authType))
					}
					next.ServeHTTP(w, r)
				})
			}

			handler := setAuthType(RequireAdminToken()(stubOKHandler))

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/admin", nil)
			handler.ServeHTTP(w, req)

			if w.Code != tt.want {
				t.Errorf("status = %d, want %d", w.Code, tt.want)
			}
			if tt.want == http.StatusForbidden && !strings.Contains(w.Body.String(), `"error": "FORBIDDEN"`) {
				t.Errorf("body = %q, want canonical FORBIDDEN error shape", w.Body.String())
			}
		})
	}
}
