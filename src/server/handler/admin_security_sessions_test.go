package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/server/middleware"
	"github.com/webappsgo/wthr/src/server/model"
	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestAdminSecuritySessionsListAndRevoke(t *testing.T) {
	db := newTestServerDB(t)
	setGlobalTestDualDB(t, db, db)
	store := storeForDB(db)
	sessions := &model.AdminSessionModel{Store: store}
	current, err := sessions.CreateSession(31, "192.0.2.10", "browser", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	other, err := sessions.CreateSession(31, "192.0.2.11", "second browser", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := sessions.CreateSession(32, "192.0.2.12", "other admin", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	lastSeen := time.Now().UTC().Add(-30 * time.Minute)
	if _, err := db.Exec(`UPDATE admin_sessions SET last_used_at=? WHERE id=?`, lastSeen, other.ID); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/server/admin/alice/profile/security/sessions", nil)
	req.Header.Set("Accept", "application/json")
	req.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieName(), Value: current.SessionID})
	req = req.WithContext(reqctx.SetValue(req.Context(), "admin_id", int64(31)))
	rec := httptest.NewRecorder()
	ListAdminSecuritySessions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var response struct {
		OK   bool `json:"ok"`
		Data struct {
			Sessions []adminSecuritySession `json:"sessions"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.OK || len(response.Data.Sessions) != 2 {
		t.Fatalf("listed %d sessions, want 2", len(response.Data.Sessions))
	}
	currentCount := 0
	for _, item := range response.Data.Sessions {
		if item.Current {
			currentCount++
			if item.ID != current.ID {
				t.Errorf("current session id=%q, want %q", item.ID, current.ID)
			}
		}
		if item.ID == other.ID {
			if item.IP != "192.0.2.11" {
				t.Errorf("session IP=%q", item.IP)
			}
			if !item.LastSeenAt.Before(time.Now().UTC().Add(-20 * time.Minute)) {
				t.Errorf("last_seen_at=%s, expected stored last_used_at", item.LastSeenAt)
			}
		}
	}
	if currentCount != 1 {
		t.Errorf("current flags=%d, want 1", currentCount)
	}

	deleteRequest := func(id string) *http.Request {
		r := httptest.NewRequest(http.MethodDelete, "/api/v1/server/admin/alice/profile/security/sessions/"+id, nil)
		r.Header.Set("Accept", "application/json")
		r.AddCookie(&http.Cookie{Name: middleware.AdminSessionCookieName(), Value: current.SessionID})
		r = r.WithContext(reqctx.SetValue(r.Context(), "admin_id", int64(31)))
		return withURLParam(r, "id", id)
	}
	rec = httptest.NewRecorder()
	RevokeAdminSecuritySession(rec, deleteRequest(current.ID))
	if rec.Code != http.StatusConflict {
		t.Errorf("current revoke status=%d, want 409", rec.Code)
	}
	rec = httptest.NewRecorder()
	RevokeAdminSecuritySession(rec, deleteRequest(foreign.ID))
	if rec.Code != http.StatusNotFound {
		t.Errorf("foreign revoke status=%d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	RevokeAdminSecuritySession(rec, deleteRequest(other.ID))
	if rec.Code != http.StatusNoContent {
		t.Errorf("owned revoke status=%d, want 204 body=%s", rec.Code, rec.Body.String())
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM admin_sessions WHERE id=?`, other.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("revoked session count=%d err=%v", count, err)
	}
	var action, actor string
	if err := db.QueryRow(`SELECT action,actor_id FROM audit_log WHERE action='admin.session_revoked' AND resource_id=?`, other.ID).Scan(&action, &actor); err != nil {
		t.Fatalf("missing session revoke audit row: %v", err)
	}
	if action != "admin.session_revoked" || actor != "31" {
		t.Errorf("audit action=%q actor=%q", action, actor)
	}
}
