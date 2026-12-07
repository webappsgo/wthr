package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLDAPProviderPagesHideWhenServiceUnavailable(t *testing.T) {
	h := &LDAPAuthHandler{}
	w := httptest.NewRecorder()
	h.ShowProviders(w, httptest.NewRequest(http.MethodGet, "/server/auth/ldap/providers", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("providers page without LDAP service = %d, want 404", w.Code)
	}
	w = httptest.NewRecorder()
	h.ListProvidersAPI(w, httptest.NewRequest(http.MethodGet, "/server/api/auth/ldap/providers", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("provider API without LDAP service = %d, want 200 empty list", w.Code)
	}
	if got := w.Body.String(); got == "" {
		t.Fatal("provider API returned no response body")
	}
}
