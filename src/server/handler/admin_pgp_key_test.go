package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminPGPKeyRequiresAuthenticatedAdmin(t *testing.T) {
	h := AdminPGPKeyHandler{}
	r := httptest.NewRequest(http.MethodPost, "/server/administration/profile/security/pgp", nil)
	w := httptest.NewRecorder()
	h.Save(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated save status = %d, want 401", w.Code)
	}
}
