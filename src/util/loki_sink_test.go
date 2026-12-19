package util

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestValidateLokiPushURL(t *testing.T) {
	credentialURL := (&url.URL{
		Scheme: "https",
		User:   url.UserPassword("user", "pass"),
		Host:   "logs.example.test",
		Path:   "/loki/api/v1/push",
	}).String()
	for _, test := range []struct {
		url   string
		valid bool
	}{
		{"https://8.8.8.8/loki/api/v1/push", true},
		{"http://127.0.0.1:3100/loki/api/v1/push", true},
		{"http://8.8.8.8/loki/api/v1/push", false},
		{"https://logs.example.test/loki/api/v1/query", false},
		{credentialURL, false},
	} {
		_, err := validateLokiURL(test.url)
		if (err == nil) != test.valid {
			t.Errorf("validateLokiURL(%q) err=%v, valid=%v", test.url, err, test.valid)
		}
	}
}

func TestResolveLokiAddressesAllowsHTTPSPrivateAndPublicButRestrictsHTTP(t *testing.T) {
	for _, test := range []struct {
		url   string
		valid bool
	}{
		{"https://127.0.0.1/loki/api/v1/push", true},
		{"https://8.8.8.8/loki/api/v1/push", true},
		{"http://127.0.0.1/loki/api/v1/push", true},
		{"http://8.8.8.8/loki/api/v1/push", false},
	} {
		u, err := parseLokiURL(test.url)
		if err == nil {
			_, err = resolveLokiAddresses(u)
		}
		if (err == nil) != test.valid {
			t.Errorf("resolveLokiAddresses(%q) err=%v, valid=%v", test.url, err, test.valid)
		}
	}
}

func TestValidateLokiCredentialsRequiresOneCompleteAuthMode(t *testing.T) {
	for _, test := range []struct {
		token, user, password string
		valid                 bool
	}{
		{"token", "", "", true}, {"", "user", "pass", true}, {"", "user", "", false}, {"token", "user", "pass", false}, {"", "", "", true},
	} {
		err := ValidateLokiCredentials(test.token, test.user, test.password)
		if (err == nil) != test.valid {
			t.Errorf("ValidateLokiCredentials(%q,%q,%q) err=%v", test.token, test.user, test.password, err)
		}
	}
}

func TestLokiPushUsesTenantAuthAndSafeLabels(t *testing.T) {
	var received lokiPushRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s", r.Method, r.Header.Get("Content-Type"))
		}
		if got := r.Header.Get("X-Scope-OrgID"); got != "tenant-a" {
			t.Errorf("tenant header=%q", got)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer push-token" {
			t.Errorf("authorization=%q", got)
		}
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Errorf("decode payload: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	sink := &lokiSink{settings: lokiSettings{url: server.URL + "/loki/api/v1/push", tenant: "tenant-a", token: "push-token", environment: "prod"}, client: server.Client()}
	err := sink.push([]syslogEvent{{kind: "access", level: "info", message: "GET /private/user/42 from 192.168.1.2", time: time.Unix(1, 2)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(received.Streams) != 1 {
		t.Fatalf("streams=%d", len(received.Streams))
	}
	stream := received.Streams[0]
	if stream.Stream["service"] != ProjectName || stream.Stream["level"] != "info" || stream.Stream["environment"] != "prod" {
		t.Errorf("labels=%v", stream.Stream)
	}
	for key := range stream.Stream {
		if strings.Contains(key, "user") || strings.Contains(key, "path") || strings.Contains(key, "ip") || strings.Contains(key, "request") {
			t.Errorf("unsafe label %q", key)
		}
	}
	if len(stream.Values) != 1 || stream.Values[0][0] != "1000000002" {
		t.Errorf("values=%v", stream.Values)
	}
}

func TestLokiBasicAuthentication(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "collector" || p != "secret" {
			t.Errorf("Basic auth=%q %q %v", u, p, ok)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	sink := &lokiSink{settings: lokiSettings{url: server.URL + "/loki/api/v1/push", username: "collector", password: "secret"}, client: server.Client()}
	if err := sink.push([]syslogEvent{{kind: "server", level: "info", message: "ready", time: time.Now()}}); err != nil {
		t.Fatal(err)
	}
}

func TestLokiEnqueueGatesDebugAndDropsNewestWhenFull(t *testing.T) {
	sink := &lokiSink{settings: lokiSettings{}, queue: make(chan syslogEvent, 1)}
	sink.enqueue(syslogEvent{kind: "debug", level: "debug", message: "hidden"})
	if len(sink.queue) != 0 {
		t.Fatal("debug event entered queue while forwarding is disabled")
	}
	sink.enqueue(syslogEvent{kind: "access", level: "info", message: "first"})
	sink.enqueue(syslogEvent{kind: "error", level: "error", message: "second"})
	if len(sink.queue) != 1 {
		t.Fatalf("queue depth=%d, want 1", len(sink.queue))
	}
	if got := <-sink.queue; got.message != "first" {
		t.Errorf("queue retained %q, want oldest event", got.message)
	}
}
