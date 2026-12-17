package app

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
)

func TestHTTPServerTimeoutReloadKeepsListenerAndServesNewGeneration(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	set := newReloadableHTTPServerSet(config.LimitsConfig{ReadTimeout: "1s", WriteTimeout: "2s", IdleTimeout: "3s"})
	serveErrors := make(chan error, 2)
	factory := func(limits config.LimitsConfig) *http.Server {
		readTimeout, _ := time.ParseDuration(limits.ReadTimeout)
		writeTimeout, _ := time.ParseDuration(limits.WriteTimeout)
		idleTimeout, _ := time.ParseDuration(limits.IdleTimeout)
		return &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("X-Read-Timeout", limits.ReadTimeout)
				w.WriteHeader(http.StatusNoContent)
			}),
			ReadTimeout:  readTimeout,
			WriteTimeout: writeTimeout,
			IdleTimeout:  idleTimeout,
		}
	}
	if err := set.Add(listener, factory, false, func(err error) { serveErrors <- err }); err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := set.Shutdown(ctx); err != nil {
			t.Errorf("shutdown server set: %v", err)
		}
	})

	address := "http://" + listener.Addr().String()
	request := func(want string) {
		t.Helper()
		transport := &http.Transport{DisableKeepAlives: true}
		client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
		response, err := client.Get(address)
		if err != nil {
			t.Fatalf("GET %s: %v", address, err)
		}
		if err := response.Body.Close(); err != nil {
			t.Errorf("close response body: %v", err)
		}
		transport.CloseIdleConnections()
		if response.StatusCode != http.StatusNoContent || response.Header.Get("X-Read-Timeout") != want {
			t.Fatalf("response status/header = %d/%q, want %d/%q", response.StatusCode, response.Header.Get("X-Read-Timeout"), http.StatusNoContent, want)
		}
	}
	request("1s")

	if err := set.ReloadTimeouts(config.LimitsConfig{ReadTimeout: "4s", WriteTimeout: "5s", IdleTimeout: "6s"}); err != nil {
		t.Fatalf("reload timeouts: %v", err)
	}
	request("4s")
	select {
	case err := <-serveErrors:
		t.Fatalf("server generation failed: %v", err)
	default:
	}
}

func TestReloadableHTTPServerSetRejectsAddsAfterShutdown(t *testing.T) {
	set := newReloadableHTTPServerSet(config.LimitsConfig{})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := set.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown empty set: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() {
		if err := listener.Close(); err != nil {
			t.Errorf("close listener: %v", err)
		}
	})
	if err := set.Add(listener, func(config.LimitsConfig) *http.Server { return &http.Server{} }, false, nil); err == nil {
		t.Fatal("Add after shutdown succeeded")
	}
}
