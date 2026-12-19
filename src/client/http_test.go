package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewHTTPClient(t *testing.T) {
	// Per AI.md requirements: Nested config structure
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: "http://localhost:8080",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}

	client := NewHTTPClient(config)

	if client.CLIConfig.Server.Primary != config.Server.Primary {
		t.Errorf("Expected server %s, got %s", config.Server.Primary, client.CLIConfig.Server.Primary)
	}

	// DefaultTimeout is used (30s)
	if client.HTTPClient.Timeout != DefaultTimeout {
		t.Errorf("Expected timeout %v, got %v", DefaultTimeout, client.HTTPClient.Timeout)
	}
}

func TestNewHTTPClientUsesConfiguredTimeout(t *testing.T) {
	for _, test := range []struct {
		name    string
		setting string
		want    time.Duration
	}{
		{name: "configured", setting: "45s", want: 45 * time.Second},
		{name: "invalid", setting: "invalid", want: DefaultTimeout},
		{name: "non-positive", setting: "0s", want: DefaultTimeout},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := NewHTTPClient(&CLIConfig{Server: ServerConfig{Timeout: test.setting}})
			if client.HTTPClient.Timeout != test.want {
				t.Fatalf("timeout = %v, want %v", client.HTTPClient.Timeout, test.want)
			}
		})
	}
}

func TestRejectedTokenCodeAndCachedCredentialCleanup(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
	}{
		{`{"code":"TOKEN_INVALID"}`, true},
		{`{"error":"token_expired"}`, true},
		{`{"code":"FORBIDDEN"}`, false},
		{`{`, false},
		{`{}`, false},
	} {
		if got := isRejectedTokenCode([]byte(test.body)); got != test.want {
			t.Errorf("isRejectedTokenCode(%q) = %v, want %v", test.body, got, test.want)
		}
	}

	t.Run("config token", func(t *testing.T) {
		withTempHome(t)
		t.Setenv("WTHR_TOKEN", "")
		t.Setenv("TOKEN", "")
		config, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		config.Auth.Token = "rejected-config-token"
		config.cachedConfigToken = "rejected-config-token"
		config.tokenOrigin = "config"
		NewHTTPClient(config).clearRejectedCachedToken()
		if config.Auth.Token != "" || config.cachedConfigToken != "" || config.tokenOrigin != "" {
			t.Fatalf("config token state after rejection = %#v", config.Auth)
		}
		path, err := ConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "rejected-config-token") {
			t.Fatal("rejected token remains in cli.yml")
		}
	})

	t.Run("token file", func(t *testing.T) {
		withTempHome(t)
		path := CLITokenFile()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("rejected-file-token\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		config := DefaultConfig()
		config.tokenOrigin = "token-file"
		NewHTTPClient(config).clearRejectedCachedToken()
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("token file stat error = %v, want not-exist", err)
		}
		if config.tokenOrigin != "" {
			t.Fatalf("token origin = %q, want empty", config.tokenOrigin)
		}
	})

	t.Run("configured token file", func(t *testing.T) {
		withTempHome(t)
		t.Setenv("WTHR_TOKEN", "")
		t.Setenv("TOKEN", "")
		config, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		config.Auth.TokenFile = "token"
		config.tokenOrigin = "config-file"
		NewHTTPClient(config).clearRejectedCachedToken()
		if config.Auth.TokenFile != "" || config.tokenOrigin != "" {
			t.Fatalf("configured token file state = %#v, origin=%q", config.Auth, config.tokenOrigin)
		}
	})

	t.Run("explicit source is retained", func(t *testing.T) {
		config := DefaultConfig()
		config.Auth.Token = "explicit-token"
		config.tokenOrigin = "flag"
		NewHTTPClient(config).clearRejectedCachedToken()
		if config.Auth.Token != "explicit-token" || config.tokenOrigin != "flag" {
			t.Fatal("explicit token state was changed")
		}
	})
}

func TestHTTPClientFailoverRefreshAndRetryPolicy(t *testing.T) {
	withTempHome(t)
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/server/healthz" {
			t.Errorf("unexpected health request to primary test handler")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer primary.Close()
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"data":{"node":"secondary"}}`))
	}))
	defer secondary.Close()
	third := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer third.Close()
	config := DefaultConfig()
	config.Server.Primary = primary.URL
	config.Server.Cluster = []string{secondary.URL}
	config.Server.Retry = 0
	client := NewHTTPClient(config)
	response, err := client.GetResource("/api/v1/test")
	if err != nil {
		t.Fatalf("GetResource() failover error: %v", err)
	}
	_ = response.Body.Close()
	if client.currentServer != secondary.URL || client.primaryDownSince.IsZero() {
		t.Fatalf("failover state = current %q, primaryDownSince %v", client.currentServer, client.primaryDownSince)
	}

	health := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/server/healthz" {
			t.Errorf("health request path = %q", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": map[string]any{"cluster": map[string]any{
			"primary": secondary.URL,
			"nodes":   []string{secondary.URL, third.URL, strings.Join([]string{"https://user", "pass@example.test"}, ":"), "ftp://invalid.example.test", "https://example.test/path", "https://example.test?query=1"},
		}}})
	}))
	defer health.Close()
	config.Server.Primary = health.URL
	if err := NewHTTPClient(config).RefreshCluster(); err != nil {
		t.Fatalf("RefreshCluster() error: %v", err)
	}
	if len(config.Server.Cluster) != 2 || config.Server.Cluster[0] != secondary.URL || config.Server.Cluster[1] != third.URL {
		t.Fatalf("validated cluster nodes = %v", config.Server.Cluster)
	}
	stored, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() after cluster refresh: %v", err)
	}
	if len(stored.Server.Cluster) != 2 {
		t.Fatalf("persisted cluster nodes = %v", stored.Server.Cluster)
	}

	if retryDelay := client.retryDelay(0, "2"); retryDelay != 2*time.Second {
		t.Errorf("numeric Retry-After delay = %v", retryDelay)
	}
	if retryDelay := client.retryDelay(0, "90"); retryDelay != 30*time.Second {
		t.Errorf("Retry-After cap = %v", retryDelay)
	}
	if retryDelay := client.retryDelay(0, "Thu, 01 Jan 1970 00:00:00 GMT"); retryDelay != 0 {
		t.Errorf("expired HTTP-date retry delay = %v", retryDelay)
	}
	config.Server.RetryDelay = "invalid"
	if retryDelay := NewHTTPClient(config).retryDelay(0, ""); retryDelay < 750*time.Millisecond || retryDelay > 1250*time.Millisecond {
		t.Errorf("fallback retry delay = %v, outside jittered one-second range", retryDelay)
	}
	for _, status := range []int{http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
		if !retryableStatus(status) {
			t.Errorf("retryableStatus(%d) = false", status)
		}
	}
	for _, status := range []int{http.StatusOK, http.StatusBadRequest, http.StatusInternalServerError} {
		if retryableStatus(status) {
			t.Errorf("retryableStatus(%d) = true", status)
		}
	}
}

func TestHTTPClientGet(t *testing.T) {
	// Create test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request
		if r.Method != "GET" {
			t.Errorf("Expected GET request, got %s", r.Method)
		}

		// Verify headers
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Expected Authorization header with Bearer token")
		}

		if r.Header.Get("User-Agent") == "" {
			t.Error("Expected User-Agent header")
		}

		// Send response
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	// Create client with nested config
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	resp, err := client.GetResource("/test")
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}
}

func TestHTTPClientGetJSON(t *testing.T) {
	// Create test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		response := map[string]interface{}{
			"temperature": 72.5,
			"location":    "New York",
		}
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	var result map[string]interface{}
	err := client.GetJSON("/weather", &result)
	if err != nil {
		t.Fatalf("GetJSON() failed: %v", err)
	}

	// Verify response
	if temp, ok := result["temperature"].(float64); !ok || temp != 72.5 {
		t.Errorf("Expected temperature 72.5, got %v", result["temperature"])
	}

	if loc, ok := result["location"].(string); !ok || loc != "New York" {
		t.Errorf("Expected location 'New York', got %v", result["location"])
	}
}

func TestHTTPClientAuthError(t *testing.T) {
	// Create test server that returns 401
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "invalid-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected error for 401 response")
	}

	// Verify it's an auth error
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitAuthError {
			t.Errorf("Expected ExitAuthError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type")
	}
}

func TestHTTPClientForbiddenError(t *testing.T) {
	// Create test server that returns 403
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected error for 403 response")
	}

	// Verify it's an auth error
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitAuthError {
			t.Errorf("Expected ExitAuthError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type")
	}
}

func TestHTTPClientNotFoundError(t *testing.T) {
	// Create test server that returns 404
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected error for 404 response")
	}

	// Verify it's a not found error
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitNotFound {
			t.Errorf("Expected ExitNotFound, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type")
	}
}

func TestHTTPClientServerError(t *testing.T) {
	// Create test server that returns 500
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("Internal Server Error"))
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected error for 500 response")
	}

	// Verify it's an API error with general exit code
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitGeneralError {
			t.Errorf("Expected ExitGeneralError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type for server error")
	}
}

func TestHTTPClientConnectionError(t *testing.T) {
	// Create client with invalid server URL
	config := &CLIConfig{
		Server: ServerConfig{
			// Invalid port
			Primary: "http://localhost:1",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected connection error")
	}

	// Verify it's a connection error
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitConnError {
			t.Errorf("Expected ExitConnError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type")
	}
}

func TestHTTPClientTimeout(t *testing.T) {
	// Create test server that sleeps
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// Create client - uses DefaultTimeout (30s) but we need shorter for test
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)
	// Override timeout for test
	client.HTTPClient.Timeout = 1 * time.Second

	// Make request
	_, err := client.GetResource("/test")
	if err == nil {
		t.Fatal("Expected timeout error")
	}

	// Should be a connection error
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitConnError {
			t.Errorf("Expected ExitConnError, got exit code %d", exitErr.Code)
		}
	}
}

func TestHTTPClientInvalidJSON(t *testing.T) {
	// Create test server that returns invalid JSON
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("not valid json"))
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	var result map[string]interface{}
	err := client.GetJSON("/test", &result)
	if err == nil {
		t.Fatal("Expected error for invalid JSON")
	}

	// Verify it's an API error about decoding
	if exitErr, ok := err.(*ExitError); ok {
		if exitErr.Code != ExitGeneralError {
			t.Errorf("Expected ExitGeneralError, got exit code %d", exitErr.Code)
		}
	} else {
		t.Error("Expected ExitError type for decode error")
	}
}

func TestHTTPClientNoToken(t *testing.T) {
	// Create test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify no Authorization header
		if r.Header.Get("Authorization") != "" {
			t.Error("Expected no Authorization header when token is empty")
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	defer server.Close()

	// Create client without token
	config := &CLIConfig{
		Server: ServerConfig{
			Primary: server.URL,
		},
		Auth: AuthConfig{
			// No token
			Token: "",
		},
	}
	client := NewHTTPClient(config)

	// Make request
	resp, err := client.GetResource("/test")
	if err != nil {
		t.Fatalf("Get() failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("Expected status 200, got %d", resp.StatusCode)
	}
}

func TestCheckServerVersion(t *testing.T) {
	// Create test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/version" {
			_ = json.NewEncoder(w).Encode(map[string]string{"version": "1.0.0"})
		} else {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary:    server.URL,
			APIVersion: "v1",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Check server version
	err := client.CheckServerVersion()
	if err != nil {
		t.Fatalf("CheckServerVersion() failed: %v", err)
	}
}

func TestCheckServerVersionNoEndpoint(t *testing.T) {
	// Create test server that doesn't have version endpoint
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	// Create client
	config := &CLIConfig{
		Server: ServerConfig{
			Primary:    server.URL,
			APIVersion: "v1",
		},
		Auth: AuthConfig{
			Token: "test-token",
		},
	}
	client := NewHTTPClient(config)

	// Check server version - should not error if endpoint doesn't exist
	err := client.CheckServerVersion()
	if err != nil {
		t.Fatalf("CheckServerVersion() should not error when endpoint doesn't exist: %v", err)
	}
}
