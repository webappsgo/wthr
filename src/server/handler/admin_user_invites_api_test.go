package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAdminUserInvitesAPIUsesOneTimeCodeAndRetainsRevokedInvite(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().Exec(`INSERT INTO admins (id, username, email, password_hash) VALUES (1, 'operator', 'operator@example.test', 'hash')`); err != nil {
		t.Fatal(err)
	}
	handler := &AdminUserInvitesAPIHandler{DB: store}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/users/invites", strings.NewReader(`{"username":"invitee","role":"user"}`))
	request.Header.Set("Accept", "application/json")
	request = request.WithContext(reqctx.SetValue(request.Context(), "admin_id", int64(1)))
	response := httptest.NewRecorder()
	handler.Create(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("Create status = %d, want 201: %s", response.Code, response.Body.String())
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("Create response must prevent caching and referrer disclosure")
	}
	var created struct {
		OK   bool `json:"ok"`
		Data struct {
			ID        int64     `json:"id"`
			Code      string    `json:"code"`
			Username  string    `json:"username"`
			Role      string    `json:"role"`
			ExpiresAt time.Time `json:"expires_at"`
			MaxUses   int       `json:"max_uses"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if !created.OK || created.Data.ID <= 0 || created.Data.Code == "" || created.Data.Username != "invitee" || created.Data.Role != "user" || created.Data.MaxUses != 1 || !created.Data.ExpiresAt.After(time.Now()) {
		t.Fatalf("Create payload = %+v, want one-time single-use invite", created)
	}
	var storedHash, kind string
	var createdBy int64
	if err := store.DB().QueryRow(`SELECT code_hash, kind, created_by FROM invites WHERE id = ?`, created.Data.ID).Scan(&storedHash, &kind, &createdBy); err != nil {
		t.Fatal(err)
	}
	if storedHash == created.Data.Code || storedHash == "" || kind != "user" || createdBy != 1 {
		t.Fatalf("canonical invite storage = (%q, %q, %d), want hash-only user invite created by admin 1", storedHash, kind, createdBy)
	}

	withID := func(method string) *http.Request {
		r := httptest.NewRequest(method, "/api/v1/server/administration/users/invites/"+strconv.FormatInt(created.Data.ID, 10), nil)
		r.Header.Set("Accept", "application/json")
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("id", strconv.FormatInt(created.Data.ID, 10))
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
		return r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
	}
	for _, action := range []struct {
		name string
		run  func(http.ResponseWriter, *http.Request)
	}{{"List", handler.List}, {"Get", handler.Get}} {
		var r *http.Request
		if action.name == "List" {
			r = httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/users/invites", nil)
			r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
		} else {
			r = withID(http.MethodGet)
		}
		w := httptest.NewRecorder()
		action.run(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200: %s", action.name, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), created.Data.Code) || strings.Contains(w.Body.String(), storedHash) || strings.Contains(w.Body.String(), "invite_url") {
			t.Fatalf("%s exposed invite material: %s", action.name, w.Body.String())
		}
	}

	revoke := httptest.NewRecorder()
	handler.Revoke(revoke, withID(http.MethodDelete))
	var revoked struct {
		OK   bool `json:"ok"`
		Data struct {
			Status string `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(revoke.Body.Bytes(), &revoked); err != nil {
		t.Fatal(err)
	}
	if revoke.Code != http.StatusOK || !revoked.OK || revoked.Data.Status != "revoked" {
		t.Fatalf("Revoke status/body = %d/%s, want revoked", revoke.Code, revoke.Body.String())
	}
	var retained int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM invites WHERE id = ? AND kind = 'user' AND status = 'revoked' AND revoked_at IS NOT NULL`, created.Data.ID).Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained != 1 {
		t.Fatal("revocation must retain the invite row for the audit trail")
	}
}

func TestAdminUserInvitesAPICreateRejectsUnknownFieldsAndInvalidRoles(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	handler := &AdminUserInvitesAPIHandler{DB: store}
	for _, test := range []struct {
		name string
		body string
		want int
	}{{"unknown field", `{"username":"invitee","token":"leak"}`, http.StatusBadRequest}, {"invalid role", `{"username":"invitee","role":"server_admin"}`, http.StatusUnprocessableEntity}} {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/users/invites", strings.NewReader(test.body))
			r.Header.Set("Accept", "application/json")
			r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
			w := httptest.NewRecorder()
			handler.Create(w, r)
			if w.Code != test.want {
				t.Fatalf("Create status = %d, want %d: %s", w.Code, test.want, w.Body.String())
			}
		})
	}
}

func TestAdminUserInviteExpirationBound(t *testing.T) {
	now := time.Date(2026, time.December, 27, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		name      string
		expiresAt time.Time
		want      bool
	}{
		{name: "future", expiresAt: now.Add(time.Hour), want: true},
		{name: "seven days", expiresAt: now.Add(7 * 24 * time.Hour), want: true},
		{name: "past", expiresAt: now, want: false},
		{name: "over seven days", expiresAt: now.Add(7*24*time.Hour + time.Nanosecond), want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := IsValidUserInviteExpiration(test.expiresAt, now); got != test.want {
				t.Fatalf("IsValidUserInviteExpiration(%s) = %v, want %v", test.expiresAt, got, test.want)
			}
		})
	}
}

func TestUserInviteExpirationDurationSupportsOnlySpecifiedValues(t *testing.T) {
	for _, test := range []struct {
		value string
		want  time.Duration
		valid bool
	}{
		{value: "1h", want: time.Hour, valid: true},
		{value: "6h", want: 6 * time.Hour, valid: true},
		{value: "24h", want: 24 * time.Hour, valid: true},
		{value: "48h", want: 48 * time.Hour, valid: true},
		{value: "7d", want: 7 * 24 * time.Hour, valid: true},
		{value: "30d", valid: false},
	} {
		got, valid := UserInviteExpirationDuration(test.value)
		if got != test.want || valid != test.valid {
			t.Errorf("UserInviteExpirationDuration(%q) = (%s, %v), want (%s, %v)", test.value, got, valid, test.want, test.valid)
		}
	}
}

func TestAdminUserInvitesAPICreateRejectsExpirationOverSevenDays(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	handler := &AdminUserInvitesAPIHandler{DB: store}
	expiresAt := time.Now().UTC().Add(8 * 24 * time.Hour).Format(time.RFC3339)
	body := `{"username":"invitee","role":"user","expires_at":"` + expiresAt + `"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/users/invites", strings.NewReader(body))
	r.Header.Set("Accept", "application/json")
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
	w := httptest.NewRecorder()
	handler.Create(w, r)
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("Create with expiration over seven days status = %d, want 422: %s", w.Code, w.Body.String())
	}
	var inviteCount int
	if err := store.DB().QueryRow(`SELECT COUNT(*) FROM invites WHERE kind = 'user'`).Scan(&inviteCount); err != nil {
		t.Fatal(err)
	}
	if inviteCount != 0 {
		t.Fatalf("Create with invalid expiration inserted %d invites, want none", inviteCount)
	}
}
