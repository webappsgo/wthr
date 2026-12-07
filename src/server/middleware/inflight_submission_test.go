package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestInFlightSubmissionGuardWaitsAndReplaysResponse(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		w.Header().Set("Location", "/complete")
		w.Header().Add("Set-Cookie", "result=one; Path=/")
		w.WriteHeader(http.StatusSeeOther)
		_, _ = io.WriteString(w, "saved")
	})
	handler := newInFlightSubmissionGuard(time.Second)(next)
	responses := make(chan *httptest.ResponseRecorder, 3)
	request := func() {
		req := httptest.NewRequest(http.MethodPost, "/form", strings.NewReader("value=one"))
		req.RemoteAddr = "203.0.113.7:1234"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		responses <- response
	}

	go request()
	<-started
	go request()
	select {
	case response := <-responses:
		t.Fatalf("duplicate completed before the first request: %d %q", response.Code, response.Body.String())
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	first, second := <-responses, <-responses
	if calls.Load() != 1 {
		t.Fatalf("handler calls = %d, want 1", calls.Load())
	}
	for _, response := range []*httptest.ResponseRecorder{first, second} {
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/complete" || response.Body.String() != "saved" {
			t.Errorf("replayed response = %d %q %q", response.Code, response.Header().Get("Location"), response.Body.String())
		}
		if got := response.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != "result=one; Path=/" {
			t.Errorf("replayed Set-Cookie = %q", got)
		}
	}
	go request()
	replayed := <-responses
	if calls.Load() != 1 || replayed.Code != http.StatusSeeOther || replayed.Body.String() != "saved" {
		t.Fatalf("completed duplicate calls=%d response=%d %q", calls.Load(), replayed.Code, replayed.Body.String())
	}
}

func TestSubmissionKeyIncludesIdentityAndRequest(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/form", nil)
	request.RemoteAddr = "203.0.113.7:1234"
	base := submissionKey(request, []byte("value=one"))
	otherBody := submissionKey(request, []byte("value=two"))
	otherPath := httptest.NewRequest(http.MethodPost, "/other", nil)
	otherPath.RemoteAddr = request.RemoteAddr
	if base == otherBody || base == submissionKey(otherPath, []byte("value=one")) {
		t.Fatal("different request bodies or paths shared an in-flight key")
	}
	otherAddress := httptest.NewRequest(http.MethodPost, "/form", nil)
	otherAddress.RemoteAddr = "203.0.113.8:1234"
	if base == submissionKey(otherAddress, []byte("value=one")) {
		t.Fatal("different anonymous client addresses shared an in-flight key")
	}
	ownerRequest := httptest.NewRequest(http.MethodPost, "/form", nil)
	ownerRequest.RemoteAddr = "203.0.113.7:1234"
	ownerRequest.AddCookie(&http.Cookie{Name: "owner_token", Value: "owner-a"})
	ownerKey := submissionKey(ownerRequest, []byte("value=one"))
	otherOwner := httptest.NewRequest(http.MethodPost, "/form", nil)
	otherOwner.RemoteAddr = ownerRequest.RemoteAddr
	otherOwner.AddCookie(&http.Cookie{Name: "owner_token", Value: "owner-b"})
	if ownerKey == submissionKey(otherOwner, []byte("value=one")) {
		t.Fatal("different owner cookies shared an in-flight key")
	}
	sameOwner := httptest.NewRequest(http.MethodPost, "/form", nil)
	sameOwner.RemoteAddr = "203.0.113.8:1234"
	sameOwner.AddCookie(&http.Cookie{Name: "owner_token", Value: "owner-a"})
	if ownerKey != submissionKey(sameOwner, []byte("value=one")) {
		t.Fatal("the same owner cookie did not bind the request identity")
	}
}

func TestSubmissionKeyUsesAccountSession(t *testing.T) {
	request := httptest.NewRequest(http.MethodPost, "/form", nil)
	request.AddCookie(&http.Cookie{Name: AdminSessionCookieName(), Value: "admin-session"})
	adminKey := submissionKey(request, []byte("value=one"))
	request = httptest.NewRequest(http.MethodPost, "/form", nil)
	request.AddCookie(&http.Cookie{Name: UserSessionCookieName(), Value: "user-session"})
	if adminKey == submissionKey(request, []byte("value=one")) {
		t.Fatal("different account sessions shared an in-flight key")
	}
	request = httptest.NewRequest(http.MethodPost, "/form", nil)
	request.AddCookie(&http.Cookie{Name: AdminSessionCookieName(), Value: "admin-session"})
	if adminKey != submissionKey(request, []byte("value=one")) {
		t.Fatal("the same account session did not bind the request identity")
	}
}

func TestInFlightSubmissionGuardReplaysRenderedStepAndExpires(t *testing.T) {
	var calls atomic.Int32
	handler := InFlightSubmissionGuard()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<main>Review your submission</main>")
	}))
	send := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/contact/review", strings.NewReader("message=hello"))
		request.RemoteAddr = "203.0.113.9:4321"
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	for range 2 {
		response := send()
		if response.Code != http.StatusOK || response.Body.String() != "<main>Review your submission</main>" {
			t.Fatalf("step response = %d %q", response.Code, response.Body.String())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("step handler calls = %d before expiry, want 1", calls.Load())
	}
	time.Sleep(inFlightSubmissionRetention + 25*time.Millisecond)
	response := send()
	if response.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("after expiry calls=%d response=%d, want 2 calls and 200", calls.Load(), response.Code)
	}
}

func TestInFlightSubmissionGuardPassesNonPostRequestsThrough(t *testing.T) {
	var calls atomic.Int32
	handler := InFlightSubmissionGuard()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	for range 2 {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/search?q=weather", nil))
		if response.Code != http.StatusNoContent {
			t.Fatalf("GET status = %d, want %d", response.Code, http.StatusNoContent)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("GET handler calls = %d, want 2", calls.Load())
	}
}
