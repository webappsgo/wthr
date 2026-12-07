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

	"github.com/go-chi/chi/v5"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/reqctx"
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
		if _, err := store.DB().Exec(`INSERT INTO admin_invites (token,invited_email,invited_by,expires_at) VALUES (?,?,?,?)`, invite.code, invite.code+"@example.test", invite.from, "2099-01-01 00:00:00"); err != nil {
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
		Invites []adminInviteListItem `json:"invites"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Invites) != 1 || body.Invites[0].Status != "active" {
		t.Fatalf("List invites = %+v, want only caller's active invite", body.Invites)
	}

	var ownerInviteID, otherInviteID int64
	if err := store.DB().QueryRow(`SELECT rowid FROM admin_invites WHERE invited_by = 1`).Scan(&ownerInviteID); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT rowid FROM admin_invites WHERE invited_by = 2`).Scan(&otherInviteID); err != nil {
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
	if err := store.DB().QueryRow(`SELECT revoked_at FROM admin_invites WHERE rowid = ?`, ownerInviteID).Scan(&revokedAt); err != nil {
		t.Fatal(err)
	}
	if revokedAt == "" {
		t.Fatal("own invite was not marked revoked")
	}
	var otherRevokedAt *string
	if err := store.DB().QueryRow(`SELECT revoked_at FROM admin_invites WHERE rowid = ?`, otherInviteID).Scan(&otherRevokedAt); err != nil {
		t.Fatal(err)
	}
	if otherRevokedAt != nil {
		t.Fatal("other admin invite was changed")
	}
}
