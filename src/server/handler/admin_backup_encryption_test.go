package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSaveBackupEncryptionPasswordRejectsMismatch(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/server/administration/backup/encryption", strings.NewReader("password=one&password_confirm=two"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	SaveBackupEncryptionPassword(w, r)
	if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "/backup") {
		t.Fatalf("mismatched password response = %d location %q", w.Code, w.Header().Get("Location"))
	}
}
