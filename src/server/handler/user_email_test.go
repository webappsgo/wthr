package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestUserEmailSettingsRedirectIncludesSafeFallback(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/server/settings/email", nil)
	w := httptest.NewRecorder()
	(&UserPublicHandler{}).redirectEmailSettings(w, r, "error", "flash.settings_save_failed")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") == "" {
		t.Fatalf("email settings redirect = %d %q", w.Code, w.Header().Get("Location"))
	}
}
