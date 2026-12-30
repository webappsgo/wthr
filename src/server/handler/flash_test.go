package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTakeFlashHeadDoesNotConsumeOneUseCookie(t *testing.T) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodHead, "/server/administration", nil)
	r.AddCookie(&http.Cookie{Name: FlashCookieName, Value: "success:flash.settings_saved"})

	if flash := TakeFlash(w, r); flash != nil {
		t.Fatalf("HEAD flash = %#v, want nil", flash)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("HEAD consumed flash cookie: %v", cookies)
	}
}
