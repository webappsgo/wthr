package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestAdminInvitesAPIListsAndRevokesOnlyCallerInvites(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	for _, admin := range []struct {
		id       int
		username string
		email    string
	}{{1, "owner", "owner@example.test"}, {2, "other", "other@example.test"}} {
		if _, err := store.DB().Exec(`INSERT INTO admins (id,username,email,password_hash) VALUES (?,?,?,?)`, admin.id, admin.username, admin.email, "hash"); err != nil {
			t.Fatal(err)
		}
	}
	for _, invite := range []struct {
		code string
		from int
	}{{"owner-token-hash", 1}, {"other-token-hash", 2}} {
		if _, err := store.DB().Exec(`INSERT INTO invites (kind,code_hash,role,max_uses,created_by,expires_at) VALUES ('server_admin',?,'admin',1,?,'2099-01-01 00:00:00')`, invite.code, invite.from); err != nil {
			t.Fatal(err)
		}
	}
	handler := &AdminInvitesAPIHandler{DB: store}
	request := httptest.NewRequest(http.MethodGet, "/api/v1/server/administration/admins/invites", nil)
	request.Header.Set("Accept", "application/json")
	request = request.WithContext(reqctx.SetValue(request.Context(), "admin_id", int64(1)))
	response := httptest.NewRecorder()
	handler.List(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("List status = %d: %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), "token-hash") || strings.Contains(response.Body.String(), "@example.test") {
		t.Fatalf("List exposed invite secret or recipient: %s", response.Body.String())
	}
	var body struct {
		Data struct {
			Invites []serverroute.AdminInviteMetadata `json:"invites"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Data.Invites) != 1 || body.Data.Invites[0].Status != "active" {
		t.Fatalf("List invites = %+v, want only caller's active invite", body.Data.Invites)
	}

	var ownerInviteID, otherInviteID int64
	if err := store.DB().QueryRow(`SELECT id FROM invites WHERE created_by = 1`).Scan(&ownerInviteID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT id FROM invites WHERE created_by = 2`).Scan(&otherInviteID); err != nil {
		t.Fatal(err)
	}
	revoke := func(id int64) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/administration/admins/invites/"+strconv.FormatInt(id, 10), nil)
		r.Header.Set("Accept", "application/json")
		ctx := chi.NewRouteContext()
		ctx.URLParams.Add("id", strconv.FormatInt(id, 10))
		r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, ctx))
		r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
		w := httptest.NewRecorder()
		handler.Revoke(w, r)
		return w
	}
	if response := revoke(otherInviteID); response.Code != http.StatusNotFound {
		t.Fatalf("revoke other admin invite status = %d, want 404: %s", response.Code, response.Body.String())
	}
	if response := revoke(ownerInviteID); response.Code != http.StatusOK {
		t.Fatalf("revoke own invite status = %d, want 200: %s", response.Code, response.Body.String())
	}
	var revokedAt string
	if err := store.DB().QueryRow(`SELECT revoked_at FROM invites WHERE id = ?`, ownerInviteID).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == "" {
		t.Fatal("own invite was not marked revoked")
	}
	var otherRevokedAt *string
	if err := store.DB().QueryRow(`SELECT revoked_at FROM invites WHERE id = ?`, otherInviteID).Scan(&otherRevokedAt); err != nil {
		t.Fatal(err)
	}
	if otherRevokedAt != nil {
		t.Fatal("other admin invite was changed")
	}
}

func TestAdminInvitesAPICreateReturnsOneTimeURLAndStoresOnlyHash(t *testing.T) {
	store, err := database.OpenSQLite(filepath.Join(t.TempDir(), "users.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err := store.DB().Exec(database.UsersSchema); err != nil {
		t.Fatal(err)
	}
	handler := &AdminInvitesAPIHandler{DB: store}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/server/administration/admins/invite", strings.NewReader(`{"max_uses":0}`))
	r.Header.Set("Accept", "application/json")
	r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(1)))
	w := httptest.NewRecorder()
	handler.Create(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("Create status = %d, want 201: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatal("Create response must prevent caching and referrer disclosure")
	}
	var body struct {
		OK   bool `json:"ok"`
		Data struct {
			ID        int64     `json:"id"`
			URL       string    `json:"url"`
			ExpiresAt time.Time `json:"expires_at"`
			MaxUses   int       `json:"max_uses"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.OK || body.Data.ID <= 0 || body.Data.URL == "" || body.Data.MaxUses != 0 || !body.Data.ExpiresAt.After(time.Now()) {
		t.Fatalf("Create payload = %+v, want one-time unlimited-use invite URL", body)
	}
	parsedURL, err := url.Parse(body.Data.URL)
	if err != nil {
		t.Fatal(err)
	}
	path := strings.Split(strings.Trim(parsedURL.Path, "/"), "/")
	token := path[len(path)-1]
	var storedHash string
	if err := store.DB().QueryRow(`SELECT code_hash FROM invites WHERE id = ? AND kind = 'server_admin'`, body.Data.ID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if token == "" || storedHash != model.HashAPIToken(token) || storedHash == token {
		t.Fatal("invite URL token was not stored as its SHA-256 hash")
	}
}
