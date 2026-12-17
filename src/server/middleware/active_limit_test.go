package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestActiveRequestLimitRejectsWithoutQueueingAndUsesRetryAfter(t *testing.T) {
	previous := config.GetGlobalConfig()
	t.Cleanup(func() { config.SetGlobalConfig(previous) })
	cfg := config.DefaultAppConfig()
	cfg.Server.Limits.MaxActiveRequests = 1
	config.SetGlobalConfig(cfg)

	entered := make(chan struct{})
	release := make(chan struct{})
	handler := ActiveRequestLimitMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(entered)
		<-release
		w.WriteHeader(http.StatusOK)
	}))

	first := httptest.NewRecorder()
	finished := make(chan struct{})
	go func() {
		handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/", nil))
		close(finished)
	}()
	<-entered

	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodGet, "/", nil))
	if second.Code != http.StatusServiceUnavailable {
		t.Fatalf("over-cap response status = %d, want 503", second.Code)
	}
	if got := second.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("Retry-After = %q, want 1", got)
	}

	close(release)
	<-finished
	if first.Code != http.StatusOK {
		t.Fatalf("first request status = %d, want 200", first.Code)
	}
}
