package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdminPasskeySecurityStatusRejectsAnonymousRequest(t *testing.T) {
	h := &AdminPasskeyHandler{}
	w := httptest.NewRecorder()
	h.SecurityStatus(w, httptest.NewRequest(http.MethodGet, "/server/administration/profile/security/passkeys/status", nil))
	var body struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode anonymous response: %v", err)
	}
	if w.Code != http.StatusUnauthorized || body.OK {
		t.Fatalf("security status = %d %q, want anonymous denial", w.Code, w.Body.String())
	}
}
