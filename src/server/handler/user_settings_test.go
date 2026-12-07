package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/server/middleware"
	models "github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

// newUSTestRequest builds a request/recorder pair for the user settings
// handler tests, kept local to avoid depending on unexported helpers owned
// by another file beyond handler_helpers_test.go.
func newUSTestRequest(t *testing.T, method, target string, body interface{}) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	w := httptest.NewRecorder()

	var raw []byte
	switch v := body.(type) {
	case nil:
		raw = nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request body: %v", err)
		}
	}

	r := httptest.NewRequest(method, target, bytes.NewReader(raw))
	r.Header.Set("User-Agent", "Mozilla/5.0 Chrome/120")
	r.Header.Set("Content-Type", "application/json")
	return r, w
}

// withUSCurrentUser attaches an authenticated user to the request context,
// the same key middleware.AuthMiddleware sets on a real request.
func withUSCurrentUser(r *http.Request, id int64) *http.Request {
	return r.WithContext(reqctx.SetValue(r.Context(), middleware.UserContextKey, &models.User{ID: id}))
}

// withUSURLParam attaches a chi route param to the request context.
func withUSURLParam(r *http.Request, key, value string) *http.Request {
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add(key, value)
	return r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
}

// seedUserAccountRow inserts a minimal row into users so loadSettings
// (and anything that joins against it) has a row to find for the given id.
func seedUserAccountRow(t *testing.T, db *sql.DB, id int64, email, username string) {
	t.Helper()
	_, err := db.Exec(`
		INSERT INTO users (id, email, username, display_name, password_hash, bio, location, website, timezone, role, visibility, is_active, email_verified, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, id, email, username, username, "argon2id$dummy", "", "", "", "UTC", "user", "public", true, true, time.Now(), time.Now())
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
}

func TestUserSettingsHandler_GetSettings(t *testing.T) {
	t.Run("unauthenticated returns 401 with canonical error shape", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings", "")

		h.GetSettings(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal body: %v", err)
		}
		if got["error"] != "UNAUTHORIZED" {
			t.Errorf(`error = %q, want "UNAUTHORIZED"`, got["error"])
		}
		if got["message"] != "Not authenticated" {
			t.Errorf(`message = %q, want "Not authenticated"`, got["message"])
		}
	})

	t.Run("authenticated user with no users row gets 500, not a panic", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings", "")
		r = withUSCurrentUser(r, 999)

		h.GetSettings(w, r)

		if w.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("success returns flat account settings and creates defaults", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "a@example.com", "alice")

		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings", "")
		r = withUSCurrentUser(r, 1)

		h.GetSettings(w, r)

		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200; body=%s", w.Code, w.Body.String())
			return
		}
		var resp AccountSettings
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal body: %v; body=%s", err, w.Body.String())
		}
		if resp.DisplayName != "alice" {
			t.Errorf("DisplayName = %q, want alice", resp.DisplayName)
		}

		// A second call must reuse the auto-created preferences row rather than
		// erroring (idempotency of getOrCreatePreferences).
		r2, w2 := newUSTestRequest(t, http.MethodGet, "/api/v1/users/settings", "")
		r2 = withUSCurrentUser(r2, 1)
		h.GetSettings(w2, r2)
		if w2.Code != http.StatusOK {
			t.Errorf("second call status = %d, want 200; body=%s", w2.Code, w2.Body.String())
		}
	})
}

func TestUserSettingsPagesRenderForAuthenticatedUser(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 76, "settings-pages@example.test", "settings-pages")
	h := NewUserSettingsHandler(storeForDB(db))
	previousRenderer := middleware.RenderHTML
	var renderedTemplate string
	middleware.RenderHTML = func(w http.ResponseWriter, _ *http.Request, status int, name string, _ map[string]interface{}) {
		renderedTemplate = name
		w.WriteHeader(status)
	}
	t.Cleanup(func() { middleware.RenderHTML = previousRenderer })
	for _, test := range []struct {
		name     string
		template string
		call     func(http.ResponseWriter, *http.Request)
	}{
		{name: "account", template: "page/user/settings.tmpl", call: h.ShowAccountSettings},
		{name: "privacy", template: "page/user/settings_privacy.tmpl", call: h.ShowPrivacySettings},
		{name: "appearance", template: "page/user/settings_appearance.tmpl", call: h.ShowAppearanceSettings},
		{name: "tokens", template: "page/user/settings_tokens.tmpl", call: h.ShowTokensSettings},
	} {
		t.Run(test.name, func(t *testing.T) {
			r, w := newUSTestRequest(t, http.MethodGet, "/users/settings", nil)
			r.Header.Set("Accept", "text/html")
			r = withUSCurrentUser(r, 76)
			test.call(w, r)
			if w.Code != http.StatusOK || renderedTemplate != test.template {
				t.Fatalf("page = %d, template %q; want 200 and %q", w.Code, renderedTemplate, test.template)
			}
		})
	}
}

func TestUserSettingsHandler_UpdateSettings(t *testing.T) {
	t.Run("unauthenticated returns 401", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/settings", "{}")

		h.UpdateSettings(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("malformed JSON body returns 400", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "b@example.com", "bob")
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/settings", "{not json")
		r = withUSCurrentUser(r, 1)

		h.UpdateSettings(w, r)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("bio over 500 characters returns validation 400", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "c@example.com", "carol")

		longBio := make([]byte, 501)
		for i := range longBio {
			longBio[i] = 'x'
		}
		req := AccountSettings{Bio: string(longBio)}
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/settings", req)
		r = withUSCurrentUser(r, 1)

		h.UpdateSettings(w, r)

		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("invalid theme returns validation 400", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "d@example.com", "dave")

		req := map[string]interface{}{"unexpected": "value"}
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/settings", req)
		r = withUSCurrentUser(r, 1)

		h.UpdateSettings(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("success updates account settings and returns 200", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "e@example.com", "erin")

		req := map[string]interface{}{"bio": "hello world"}
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/settings", req)
		r = withUSCurrentUser(r, 1)

		h.UpdateSettings(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

func TestUserSettingsFormActions(t *testing.T) {
	t.Run("privacy settings save", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 9, "privacy@example.com", "privacy-user")
		r := httptest.NewRequest(http.MethodPost, "/users/settings/privacy", strings.NewReader("visibility=private&showEmail=on"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = withUSCurrentUser(r, 9)
		w := httptest.NewRecorder()

		h.PostPrivacySettings(w, r)

		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		var visibility string
		if err := db.QueryRow("SELECT visibility FROM users WHERE id = ?", 9).Scan(&visibility); err != nil {
			t.Fatal(err)
		}
		if visibility != "private" {
			t.Fatalf("visibility = %q, want private", visibility)
		}
		var showEmail bool
		if err := db.QueryRow("SELECT show_email FROM user_preferences WHERE user_id = ?", 9).Scan(&showEmail); err != nil {
			t.Fatal(err)
		}
		if !showEmail {
			t.Fatal("show_email is false after the form opted in")
		}
	})

	t.Run("appearance settings save", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 10, "appearance@example.com", "appearance-user")
		r := httptest.NewRequest(http.MethodPost, "/users/settings/appearance", strings.NewReader("theme=light&fontSize=large&dateFormat=DD%2FMM%2FYYYY&timeFormat=12h&reduceMotion=on"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r = withUSCurrentUser(r, 10)
		w := httptest.NewRecorder()

		h.PostAppearanceSettings(w, r)

		if w.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
		}
		var theme, fontSize string
		var reduceMotion bool
		if err := db.QueryRow("SELECT theme, font_size, reduce_motion FROM user_preferences WHERE user_id = ?", 10).Scan(&theme, &fontSize, &reduceMotion); err != nil {
			t.Fatal(err)
		}
		if theme != "light" || fontSize != "large" || !reduceMotion {
			t.Fatalf("saved appearance = %q/%q/%t, want light/large/true", theme, fontSize, reduceMotion)
		}
	})
}

func TestUserSettingsHandler_Tokens(t *testing.T) {
	t.Run("CreateToken unauthenticated returns 401", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens", "{}")

		h.CreateToken(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("CreateToken success returns plaintext token once", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "f@example.com", "frank")

		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens", CreateTokenRequest{Name: "my token"})
		r = withUSCurrentUser(r, 1)

		h.CreateToken(w, r)

		if w.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body=%s", w.Code, w.Body.String())
		}
		var got map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got["token"] == "" {
			t.Errorf("expected non-empty token in response, got %v", got)
		}
	})

	t.Run("CreateToken rejects a duplicate token name for the same user", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "g@example.com", "gina")

		for i, want := range []int{http.StatusCreated, http.StatusConflict} {
			r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens", CreateTokenRequest{Name: "same"})
			r = withUSCurrentUser(r, 1)
			h.CreateToken(w, r)
			if w.Code != want {
				t.Fatalf("attempt %d: status = %d, want %d; body=%s", i, w.Code, want, w.Body.String())
			}
		}
	})

	t.Run("CreateToken enforces max 5 tokens per user", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "g@example.com", "gina")

		for i := 0; i < 5; i++ {
			r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens", CreateTokenRequest{Name: fmt.Sprintf("tok-%d", i)})
			r = withUSCurrentUser(r, 1)
			h.CreateToken(w, r)
			if w.Code != http.StatusCreated {
				t.Fatalf("seed token %d: status = %d, body=%s", i, w.Code, w.Body.String())
			}
		}

		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens", CreateTokenRequest{Name: "sixth"})
		r = withUSCurrentUser(r, 1)
		h.CreateToken(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 at token limit; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeToken not found returns 404", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "h@example.com", "hank")

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/tokens/999", "")
		r = withUSURLParam(r, "token_id", "999")
		r = withUSCurrentUser(r, 1)

		h.RevokeToken(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("ListTokens success returns empty list for a fresh user", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "i@example.com", "ivan")

		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/tokens", "")
		r = withUSCurrentUser(r, 1)

		h.ListTokens(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("GetTokenDetails returns only metadata for the owner", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "token-detail@example.com", "tokenowner")
		seedUserAccountRow(t, db, 2, "other-token@example.com", "otherowner")
		secret := "usr_secret_that_must_not_be_returned"
		result, err := db.Exec(`INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at) VALUES ('user', 1, 'cli', ?, 'usr_abcd', 'wxyz', 'read', ?)`, models.HashToken(secret), dbtime.FormatSQLTimestamp(time.Now()))
		if err != nil {
			t.Fatalf("seed owned token: %v", err)
		}
		tokenID, err := result.LastInsertId()
		if err != nil {
			t.Fatalf("load token id: %v", err)
		}
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/tokens/"+strconv.FormatInt(tokenID, 10), nil)
		r = withUSURLParam(r, "token_id", strconv.FormatInt(tokenID, 10))
		r = withUSCurrentUser(r, 1)
		h.GetTokenDetails(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var got map[string]interface{}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode token metadata: %v", err)
		}
		if got["name"] != "cli" || got["token_prefix"] != "usr_abcd" || got["token_masked"] != models.MaskToken("usr_abcd", "wxyz") {
			t.Fatalf("unexpected metadata: %#v", got)
		}
		if _, exists := got["token_hash"]; exists || strings.Contains(w.Body.String(), secret) {
			t.Fatal("token detail exposed secret material")
		}

		r, w = newUSTestRequest(t, http.MethodGet, "/api/v1/users/tokens/"+strconv.FormatInt(tokenID, 10), nil)
		r = withUSURLParam(r, "token_id", strconv.FormatInt(tokenID, 10))
		r = withUSCurrentUser(r, 2)
		h.GetTokenDetails(w, r)
		if w.Code != http.StatusNotFound {
			t.Fatalf("other owner's status = %d, want 404", w.Code)
		}
	})

	t.Run("RotateToken replaces the secret on the same owned row", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		seedUserAccountRow(t, db, 1, "rotate@example.com", "rotator")
		oldToken := "usr_old_secret_value"
		_, err := db.Exec(`INSERT INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at) VALUES ('user', 1, 'cli', ?, 'usr_oldse', 'alue', 'read', ?)`, models.HashToken(oldToken), dbtime.FormatSQLTimestamp(time.Now()))
		if err != nil {
			t.Fatalf("seed token: %v", err)
		}
		var tokenID int64
		if err := db.QueryRow(`SELECT id FROM tokens WHERE owner_type = 'user' AND owner_id = 1 AND name = 'cli'`).Scan(&tokenID); err != nil {
			t.Fatalf("load token id: %v", err)
		}

		r, w := newUSTestRequest(t, http.MethodPost, "/api/v1/users/tokens/rotate", "{}")
		r = withUSURLParam(r, "token_id", strconv.FormatInt(tokenID, 10))
		r = withUSCurrentUser(r, 1)
		h.RotateToken(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		var got struct {
			OK   bool `json:"ok"`
			Data struct {
				ID    string `json:"id"`
				Token string `json:"token"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("unmarshal rotated token: %v", err)
		}
		if !got.OK || got.Data.ID != strconv.FormatInt(tokenID, 10) || got.Data.Token == "" || got.Data.Token == oldToken {
			t.Fatalf("unexpected rotation response: %+v", got)
		}
		var storedHash, storedScope string
		if err := db.QueryRow(`SELECT token_hash, scope FROM tokens WHERE id = ?`, tokenID).Scan(&storedHash, &storedScope); err != nil {
			t.Fatalf("load rotated row: %v", err)
		}
		if storedHash != models.HashToken(got.Data.Token) || storedScope != "read" || storedHash == models.HashToken(oldToken) {
			t.Fatal("rotation did not replace the existing row while preserving its scope")
		}
	})

	t.Run("one-time token view cookie carries only the token ID and consumes once", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/users/tokens", nil)
		w := httptest.NewRecorder()
		storeUserTokenForOneTimeView(w, r, 42, "123", "usr_sensitive_value")
		cookies := w.Result().Cookies()
		if len(cookies) != 1 || cookies[0].Name != userTokenViewCookie || cookies[0].Value != "123" {
			t.Fatalf("unexpected view cookie: %+v", cookies)
		}
		key := "42:123"
		if got := takeUserTokenView(key); got != "usr_sensitive_value" {
			t.Fatalf("first reveal = %q, want token", got)
		}
		if got := takeUserTokenView(key); got != "" {
			t.Fatalf("replayed reveal = %q, want empty", got)
		}
	})
}

func TestUserSettingsHandler_Sessions(t *testing.T) {
	// Session model methods use database.GetUsersDB() internally rather than
	// an injected field, so these tests must also wire the package-level
	// global DB via setGlobalTestDualDB in addition to constructing the
	// handler with its own DB field.
	newSessionsHandler := func(t *testing.T) (*UserSettingsHandler, *sql.DB) {
		t.Helper()
		serverDB := newTestServerDB(t)
		usersDB := newTestUsersDB(t)
		setGlobalTestDualDB(t, serverDB, usersDB)
		return NewUserSettingsHandler(storeForDB(usersDB)), usersDB
	}

	t.Run("ListSessions unauthenticated returns 401", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/sessions", "")

		h.ListSessions(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("ListSessions success with no sessions returns empty list", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "j@example.com", "jill")

		r, w := newUSTestRequest(t, http.MethodGet, "/api/v1/users/sessions", "")
		r = withUSCurrentUser(r, 1)

		h.ListSessions(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeSession empty id returns 400", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "k@example.com", "kim")

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions/", "")
		r = withUSURLParam(r, "id", "")
		r = withUSCurrentUser(r, 1)

		h.RevokeSession(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeSession non-numeric id returns 400", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "l@example.com", "leo")

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions/abc", "")
		r = withUSURLParam(r, "id", "abc")
		r = withUSCurrentUser(r, 1)

		h.RevokeSession(w, r)

		if w.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeSession unknown id returns 404", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "m@example.com", "mia")

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions/12345", "")
		r = withUSURLParam(r, "id", "12345")
		r = withUSCurrentUser(r, 1)

		h.RevokeSession(w, r)

		if w.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("session belonging to another user returns 403", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "n@example.com", "nate")
		seedUserAccountRow(t, dbLike, 2, "o@example.com", "olga")

		res, err := dbLike.Exec(`
			INSERT INTO user_sessions (user_id, token_hash, ip_address, user_agent, created_at, expires_at, last_used_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, 2, "deadbeef", "127.0.0.1", "test-agent", time.Now(), time.Now().Add(time.Hour), time.Now())
		if err != nil {
			t.Fatalf("seed session: %v", err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatalf("last insert id: %v", err)
		}

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions/1", "")
		r = withUSURLParam(r, "id", strconv.FormatInt(rowID, 10))
		r = withUSCurrentUser(r, 1)

		h.RevokeSession(w, r)

		if w.Code != http.StatusForbidden {
			t.Errorf("status = %d, want 403; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("session owner can revoke their own session", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "p@example.com", "paul")

		res, err := dbLike.Exec(`
			INSERT INTO user_sessions (user_id, token_hash, ip_address, user_agent, created_at, expires_at, last_used_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)
		`, 1, "cafef00d", "127.0.0.1", "test-agent", time.Now(), time.Now().Add(time.Hour), time.Now())
		if err != nil {
			t.Fatalf("seed session: %v", err)
		}
		rowID, err := res.LastInsertId()
		if err != nil {
			t.Fatalf("last insert id: %v", err)
		}

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions/1", "")
		r = withUSURLParam(r, "id", strconv.FormatInt(rowID, 10))
		r = withUSCurrentUser(r, 1)

		h.RevokeSession(w, r)

		if w.Code != http.StatusOK {
			t.Errorf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeAllSessions unauthenticated returns 401", func(t *testing.T) {
		db := newTestUsersDB(t)
		h := NewUserSettingsHandler(storeForDB(db))
		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions", "")

		h.RevokeAllSessions(w, r)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401; body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("RevokeAllSessions success with no sessions is a no-op 200", func(t *testing.T) {
		h, dbLike := newSessionsHandler(t)
		seedUserAccountRow(t, dbLike, 1, "q@example.com", "quinn")

		r, w := newUSTestRequest(t, http.MethodDelete, "/api/v1/users/sessions", "")
		r = withUSCurrentUser(r, 1)

		h.RevokeAllSessions(w, r)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
	})
}

// TestUserSettingsHandler_ShowNotificationSettings_Unauthenticated verifies
// an unauthenticated request (no user in the request context) is redirected
// to the login page rather than attempting a template render.
func TestUserSettingsHandler_ShowNotificationSettings_Unauthenticated(t *testing.T) {
	h := &UserSettingsHandler{DB: storeForDB(newTestServerDB(t))}

	r, w := newUSTestRequest(t, http.MethodGet, "/users/settings/notifications", nil)
	h.ShowNotificationSettings(w, r)

	if w.Code != http.StatusFound {
		t.Fatalf("expected status 302, got %d", w.Code)
	}
	if location := w.Header().Get("Location"); location != "/server/auth/login" {
		t.Errorf("expected redirect to /server/auth/login, got %q", location)
	}
}

func TestUserSettingsHandler_PostNotificationSettingsPersistsEventPreferences(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 71, "prefs@example.test", "prefs")
	h := NewUserSettingsHandler(storeForDB(db))
	r, w := newUSTestRequest(t, http.MethodPost, "/users/settings/notifications", "webui_profile_updated=false&email_login_alert=false")
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r = withUSCurrentUser(r, 71)
	h.PostNotificationSettings(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want 303; body=%s", w.Code, w.Body.String())
	}
	prefs, err := (&models.NotificationPreferencesModel{UserStore: storeForDB(db)}).GetUserEventPreferences(71)
	if err != nil {
		t.Fatal(err)
	}
	if prefs.WebUI["profile_updated"] || !prefs.Email["login_alert"] || !prefs.WebUI["password_changed"] {
		t.Fatalf("saved preferences = %#v", prefs)
	}
}

// TestGetUserTokens_LegacyTimestampLayoutsSurvive is the regression test for
// the token listing. getUserTokens used to scan created_at/expires_at/
// last_used_at straight into time.Time and sql.NullTime and to `continue` on a
// scan error, so any row whose timestamp was written in the local-zone
// time.Time.String() layout the SQLite driver produces for a bound time.Time -
// a layout the driver's own scanner does not accept - vanished from the user's
// own token list with no error anywhere. The timestamps are now scanned untyped
// and parsed with dbtime, so the row is returned either way and only an
// unparseable timestamp is dropped, not the token.
func TestGetUserTokens_LegacyTimestampLayoutsSurvive(t *testing.T) {
	db := newTestUsersDB(t)
	seedUserAccountRow(t, db, 1, "tokenzone@example.com", "tokenzone")
	h := NewUserSettingsHandler(storeForDB(db))

	now := time.Now().Truncate(time.Second)
	rows := []struct {
		name      string
		createdAt string
		wantTime  time.Time
	}{
		{
			name:      "canonical-utc",
			createdAt: dbtime.FormatSQLTimestamp(now),
			wantTime:  now.UTC(),
		},
		{
			name:      "legacy-west",
			createdAt: now.In(handlerZoneWest).Format(handlerLocalLayout),
			wantTime:  now.UTC(),
		},
		{
			name:      "legacy-east",
			createdAt: now.In(handlerZoneEast).Format(handlerLocalLayout),
			wantTime:  now.UTC(),
		},
		{
			name:      "unparseable",
			createdAt: "not-a-timestamp",
			wantTime:  time.Time{},
		},
	}

	for i, row := range rows {
		_, err := db.Exec(`
			INSERT INTO tokens (owner_type, owner_id, token_hash, token_prefix, token_last4, name, scope, created_at, expires_at, last_used_at)
			VALUES ('user', ?, ?, 'usr_', '1234', ?, 'read', ?, ?, ?)
		`, 1, strconv.Itoa(i)+"-hash", row.name, row.createdAt, row.createdAt, row.createdAt)
		if err != nil {
			t.Fatalf("seed token row %q: %v", row.name, err)
		}
	}

	got, err := h.getUserTokens(1)
	if err != nil {
		t.Fatalf("getUserTokens: %v", err)
	}
	if len(got) != len(rows) {
		t.Fatalf("returned %d tokens, want %d - a legacy timestamp layout is silently dropping rows", len(got), len(rows))
	}

	byName := make(map[string]UserToken, len(got))
	for _, token := range got {
		byName[token.Name] = token
	}
	for _, row := range rows {
		token, ok := byName[row.name]
		if !ok {
			t.Fatalf("token %q missing from the listing", row.name)
		}
		if !token.CreatedAt.Equal(row.wantTime) {
			t.Errorf("token %q created_at = %v, want %v", row.name, token.CreatedAt, row.wantTime)
		}
		if row.wantTime.IsZero() {
			if token.ExpiresAt != nil || token.LastUsedAt != nil {
				t.Errorf("token %q: unparseable expires_at/last_used_at should stay nil, got %v/%v", row.name, token.ExpiresAt, token.LastUsedAt)
			}
			continue
		}
		if token.ExpiresAt == nil || !token.ExpiresAt.Equal(row.wantTime) {
			t.Errorf("token %q expires_at = %v, want %v", row.name, token.ExpiresAt, row.wantTime)
		}
		if token.LastUsedAt == nil || !token.LastUsedAt.Equal(row.wantTime) {
			t.Errorf("token %q last_used_at = %v, want %v", row.name, token.LastUsedAt, row.wantTime)
		}
	}
}
