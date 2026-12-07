package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/model"
)

// TestNewAdminPasskeyHandler verifies the constructor wires the DB field
// as passed.
func TestNewAdminPasskeyHandler(t *testing.T) {
	db := newTestServerDB(t)
	h := NewAdminPasskeyHandler(storeForDB(db))
	if h == nil {
		t.Fatal("expected non-nil handler")
	}
	if h.DB.DB() != db {
		t.Error("expected DB field to be the passed *sql.DB")
	}
}

func TestAdminPasskeyHandlerListAndRejectInvalidCeremonies(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	admin, err := (&model.AdminModel{Store: storeForDB(usersDB)}).CreateAdminAccount("passkey-api-admin", "passkey-api@example.test", "fixture-password", true)
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	h := NewAdminPasskeyHandler(storeForDB(usersDB))

	listRequest, listResponse := newTestContext(http.MethodGet, "/api/v1/server/administration/profile/security/passkeys")
	listRequest = withAdminID(listRequest, int(admin.ID))
	h.ListPasskeys(listResponse, listRequest)
	if listResponse.Code != http.StatusOK || !strings.Contains(listResponse.Body.String(), `"passkeys": []`) {
		t.Fatalf("passkey list status=%d body=%s", listResponse.Code, listResponse.Body.String())
	}

	registerRequest, registerResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/server/administration/profile/security/passkeys", map[string]string{"name": "security key", "password": "wrong-password"})
	registerRequest = withAdminID(registerRequest, int(admin.ID))
	h.RegisterPasskey(registerResponse, registerRequest)
	if registerResponse.Code != http.StatusUnauthorized {
		t.Errorf("registration with wrong password status=%d body=%s", registerResponse.Code, registerResponse.Body.String())
	}

	challengeRequest, challengeResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/auth/admin/passkey/challenge", map[string]string{"session_token": "unknown-session"})
	h.BeginPasskeyChallenge(challengeResponse, challengeRequest)
	if challengeResponse.Code != http.StatusUnauthorized {
		t.Errorf("unknown login session status=%d body=%s", challengeResponse.Code, challengeResponse.Body.String())
	}

	verifyRequest, verifyResponse := newTestContextJSON(t, http.MethodPost, "/api/v1/auth/admin/passkey/verify", map[string]string{"ceremony_token": "unknown-ceremony"})
	h.VerifyPasskey(verifyResponse, verifyRequest)
	if verifyResponse.Code != http.StatusUnauthorized {
		t.Errorf("unknown login ceremony status=%d body=%s", verifyResponse.Code, verifyResponse.Body.String())
	}

	deleteRequest, deleteResponse := newTestContextJSON(t, http.MethodDelete, "/api/v1/server/administration/profile/security/passkeys/missing", map[string]string{"current_password": "wrong-password"})
	deleteRequest = withAdminID(deleteRequest, int(admin.ID))
	deleteRequest = setURLParam(deleteRequest, "id", "missing")
	h.DeletePasskey(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusUnprocessableEntity {
		t.Errorf("delete with wrong password status=%d body=%s", deleteResponse.Code, deleteResponse.Body.String())
	}
}

// TestLogAdminPasskeyAudit_InsertsRow verifies a successful audit write
// inserts a row into audit_log with the expected action, actor, and
// resource fields.
func TestLogAdminPasskeyAudit_InsertsRow(t *testing.T) {
	db := newTestServerDB(t)

	logAdminPasskeyAudit(storeForDB(db), "admin.passkey_added", 7, "00000000-0000-4000-8000-000000000042", "yubikey-1", "203.0.113.5", "test-agent")

	var action, actorID, resourceID, ipAddress string
	err := db.QueryRow(`
		SELECT action, actor_id, resource_id, ip_address
		FROM audit_log
		WHERE resource_type = 'admin_passkey'
	`).Scan(&action, &actorID, &resourceID, &ipAddress)
	if err != nil {
		t.Fatalf("expected an inserted audit row, query failed: %v", err)
	}

	if action != "admin.passkey_added" {
		t.Errorf("action = %q, want %q", action, "admin.passkey_added")
	}
	if actorID != "7" {
		t.Errorf("actor_id = %q, want %q", actorID, "7")
	}
	if resourceID != "00000000-0000-4000-8000-000000000042" {
		t.Errorf("resource_id = %q, want UUID", resourceID)
	}
	if ipAddress != "203.0.113.5" {
		t.Errorf("ip_address = %q, want %q", ipAddress, "203.0.113.5")
	}
}
