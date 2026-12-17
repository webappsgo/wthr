package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/server/reqctx"
)

func TestOfflinePageEligibility(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		cookie string
		want   bool
	}{
		{name: "location-dependent home", method: http.MethodGet, path: "/", want: false},
		{name: "about", method: http.MethodGet, path: "/server/about", want: true},
		{name: "csrf shared form", method: http.MethodGet, path: "/server/about", cookie: "csrf_token=token", want: true},
		{name: "theme and consent variants", method: http.MethodGet, path: "/server/terms", cookie: "theme=light; lang=fr; cookie_consent=accepted", want: true},
		{name: "admin session", method: http.MethodGet, path: "/server/about", cookie: "admin_session=secret", want: false},
		{name: "user session", method: http.MethodGet, path: "/server/about", cookie: "user_session=secret", want: false},
		{name: "owner token", method: http.MethodGet, path: "/server/about", cookie: "owner_token=secret", want: false},
		{name: "partial auth session", method: http.MethodGet, path: "/server/about", cookie: "partial_session=secret", want: false},
		{name: "visitor location", method: http.MethodGet, path: "/server/about", cookie: "user_lat=1", want: false},
		{name: "page with form", method: http.MethodGet, path: "/server/contact", want: false},
		{name: "admin page", method: http.MethodGet, path: "/server/administration", want: false},
		{name: "non-get", method: http.MethodPost, path: "/server/about", want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			if test.cookie != "" {
				request.Header.Set("Cookie", test.cookie)
			}
			if got := OfflinePageEligible(request); got != test.want {
				t.Fatalf("OfflinePageEligible() = %t, want %t", got, test.want)
			}
		})
	}
}

func TestOfflineCacheHeadersMatchRenderedVariant(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
	request.Header.Set("Cookie", "theme=light; lang=fr; cookie_consent=%7B%22analytics%22%3Atrue%2C%22preferences%22%3Afalse%7D")
	server := ServerContext{Theme: "light", Lang: "fr", OfflineEligible: true}
	request = request.WithContext(reqctx.SetValue(request.Context(), "server", server))
	response := httptest.NewRecorder()
	handler := OfflineCacheHeaders()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<meta name="offline-variant" content="` + offlineVariant(request, server.Theme, server.Lang) + `">`))
	}))
	handler.ServeHTTP(response, request)
	variant := response.Header().Get("X-Offline-Variant")
	if response.Header().Get("X-Offline-Cache") != "public" || variant != "light.fr.a1_p0" {
		t.Fatalf("offline headers = %q/%q", response.Header().Get("X-Offline-Cache"), variant)
	}
	if !strings.Contains(response.Body.String(), `content="`+variant+`"`) {
		t.Fatalf("response body variant does not match header: %s", response.Body.String())
	}
	vary := strings.Join(response.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Accept-Language") {
		t.Fatalf("Vary = %q", vary)
	}
}

func TestOfflineCacheHeadersExcludeNonHTMLAndErrors(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      int
		contentType string
	}{
		{name: "json", status: http.StatusOK, contentType: "application/json"},
		{name: "error", status: http.StatusInternalServerError, contentType: "text/html; charset=utf-8"},
		{name: "redirect", status: http.StatusFound, contentType: "text/html; charset=utf-8"},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/server/about", nil)
			request = request.WithContext(reqctx.SetValue(request.Context(), "server", ServerContext{Theme: "dark", Lang: "en"}))
			response := httptest.NewRecorder()
			OfflineCacheHeaders()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", test.contentType)
				w.WriteHeader(test.status)
			})).ServeHTTP(response, request)
			if response.Header().Get("X-Offline-Cache") != "" || response.Header().Get("X-Offline-Variant") != "" {
				t.Fatalf("ineligible response carried offline headers: %#v", response.Header())
			}
		})
	}
}
