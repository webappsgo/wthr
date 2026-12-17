package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/server/buildstamp"
)

func TestBuildStampHeaderOnAPIAndEventStream(t *testing.T) {
	wantStamp := buildstamp.Stamp()
	for _, test := range []struct {
		name   string
		path   string
		accept string
		want   bool
	}{
		{name: "api", path: "/api/v1/server/healthz", want: true},
		{name: "event stream", path: "/users/notifications/events", accept: "text/event-stream", want: true},
		{name: "html page", path: "/server/about", accept: "text/html", want: false},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			request.Header.Set("Accept", test.accept)
			response := httptest.NewRecorder()
			BuildStampHeader()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})).ServeHTTP(response, request)
			got := response.Header().Get("X-Build")
			if test.want && got != wantStamp {
				t.Fatalf("X-Build = %q, want current build stamp", got)
			}
			if !test.want && got != "" {
				t.Fatalf("X-Build = %q, want no header", got)
			}
		})
	}
}
