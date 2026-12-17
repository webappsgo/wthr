package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestVerifyAdminCredentialProofRequiresCurrentPassword(t *testing.T) {
	_, _, usersDB := newAdminTestHandler(t)
	admin := newAdminPasskeyTestAdmin(t, usersDB, "reauth-admin", "correct horse battery")
	store := storeForDB(usersDB)

	if err := VerifyAdminCredentialProof(httptest.NewRequest(http.MethodPost, "/", nil), store, admin, "correct horse battery", "", "", nil); err != nil {
		t.Fatalf("password-only reauthentication: %v", err)
	}
	if err := VerifyAdminCredentialProof(httptest.NewRequest(http.MethodPost, "/", nil), store, admin, "incorrect password", "", "", nil); err == nil {
		t.Fatal("invalid current password was accepted")
	}
	if err := VerifyAdminCredentialProof(httptest.NewRequest(http.MethodPost, "/", nil), store, admin, "correct horse battery", "123456", "", nil); err == nil {
		t.Fatal("second factor was accepted for an account without an enrolled factor")
	}
}

func TestAdminReauthenticationChallengeRequiresAnEnrolledPasskey(t *testing.T) {
	t.Setenv("DOMAIN", "example.com")
	_, _, usersDB := newAdminTestHandler(t)
	admin := newAdminPasskeyTestAdmin(t, usersDB, "challenge-admin", "correct horse battery")
	handler := NewAdminPasskeyHandler(storeForDB(usersDB))
	request := httptest.NewRequest(http.MethodPost, "/api/v1/server/admin/challenge-admin/profile/security/reauthenticate/passkey/challenge", strings.NewReader("{}"))
	request.Host = "example.com"
	ctx := reqctx.SetValue(request.Context(), "admin_id", int(admin.ID))
	ctx = reqctx.SetValue(ctx, "admin_session_hash", "session-hash")
	request = request.WithContext(ctx)
	response := httptest.NewRecorder()

	handler.BeginReauthenticationChallenge(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("challenge without an enrolled passkey status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
	if response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("sensitive response headers = %v", response.Header())
	}
	if strings.Contains(response.Body.String(), "challenge_id") {
		t.Fatalf("challenge was issued without an enrolled passkey: %s", response.Body.String())
	}
}
