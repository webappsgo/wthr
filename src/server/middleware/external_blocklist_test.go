package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/server/service"
)

func externalBlocklistTestManager(t *testing.T) *service.BlocklistManager {
	t.Helper()
	dataDir := t.TempDir()
	blocklistDir := filepath.Join(dataDir, "security", "blocklists")
	if err := os.MkdirAll(blocklistDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "domains.txt"), []byte("blocked.example\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocklistDir, "domains.last_updated"), []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return service.NewBlocklistManager(dataDir, config.BlocklistConfig{Enabled: true, ExtraSources: []config.BlocklistSourceConfig{{ID: "domains", Type: "domain", URL: "https://example.test/list", Format: "auto", Enabled: true}}})
}

func TestExternalBlocklistMiddlewareBlocksSubmittedEmailDomain(t *testing.T) {
	manager := externalBlocklistTestManager(t)
	handler := ExternalBlocklistMiddleware(manager)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("blocked request reached downstream handler")
	}))
	request := httptest.NewRequest(http.MethodPost, "/contact", strings.NewReader(url.Values{"email": {"person@blocked.example"}}.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", response.Code, response.Body.String())
	}
}

func TestExternalBlocklistMiddlewareBlocksSubmittedURLDomain(t *testing.T) {
	manager := externalBlocklistTestManager(t)
	handler := ExternalBlocklistMiddleware(manager)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("blocked request reached downstream handler")
	}))
	request := httptest.NewRequest(http.MethodPost, "/contact", strings.NewReader(`{"reported_url":"https://blocked.example/report"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403; body=%s", response.Code, response.Body.String())
	}
}

func TestExternalBlocklistMiddlewareUsesOriginBeforeRefererAndPreservesBody(t *testing.T) {
	manager := externalBlocklistTestManager(t)
	const body = "email=person%40allowed.example&url=https%3A%2F%2Fallowed.example%2Fpath"
	var received string
	handler := ExternalBlocklistMiddleware(manager)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bytes, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read downstream body: %v", err)
		}
		received = string(bytes)
		w.WriteHeader(http.StatusNoContent)
	}))
	request := httptest.NewRequest(http.MethodPost, "/contact", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	request.Header.Set("Origin", "https://allowed.example")
	request.Header.Set("Referer", "https://blocked.example/form")
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204", response.Code)
	}
	if received != body {
		t.Fatalf("downstream body = %q, want %q", received, body)
	}
}
