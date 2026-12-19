package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"math/rand"
	"strconv"
	"strings"
	"time"
)

// HTTPClient wraps the HTTP client with config
// Per AI.md requirements: Supports cluster failover
type HTTPClient struct {
	CLIConfig     *CLIConfig
	HTTPClient    *http.Client
	currentServer string
	failedServers map[string]bool
	primaryDownSince time.Time
	failoverSuccesses int
	lastError error
}

// DefaultTimeout is the default HTTP request timeout
const DefaultTimeout = 30 * time.Second

// NewHTTPClient creates a new HTTP client
func NewHTTPClient(config *CLIConfig) *HTTPClient {
	timeout := DefaultTimeout
	if config.Server.Timeout != "" {
		if configured, err := time.ParseDuration(config.Server.Timeout); err == nil && configured > 0 {
			timeout = configured
		}
	}
	return &HTTPClient{
		CLIConfig: config,
		HTTPClient: &http.Client{
			Timeout: timeout,
		},
		currentServer: config.GetPrimaryServer(),
		failedServers: make(map[string]bool),
	}
}

// UserAgent returns the User-Agent string
// Per AI.md requirements: User-Agent uses hardcoded project name
func UserAgent() string {
	return fmt.Sprintf("%s-cli/%s", projectName, Version)
}

// GetResource performs a GET request with cluster failover
// Per AI.md requirements: Try primary, then cluster nodes on failure
func (c *HTTPClient) GetResource(path string) (*http.Response, error) {
	return c.doWithFailover("GET", path, nil)
}

// doWithFailover performs a request with automatic cluster failover
// Per AI.md requirements: Silent failover to cluster nodes
func (c *HTTPClient) doWithFailover(method, path string, body []byte) (*http.Response, error) {
	servers := c.CLIConfig.GetAllServers()
	if len(servers) == 0 {
		return nil, NewConnectionError("no servers configured")
	}
	if c.currentServer != "" && c.currentServer != servers[0] {
		for i, server := range servers {
			if server == c.currentServer {
				servers = append([]string{server}, append(servers[:i], servers[i+1:]...)...)
				break
			}
		}
	}

	var lastErr error
	idempotent := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions || method == http.MethodPut || method == http.MethodDelete
	retries := 0
	if idempotent && c.CLIConfig.Server.Retry > 0 {
		retries = c.CLIConfig.Server.Retry
	}
	for _, server := range servers {
		// Skip servers that have already failed in this session
		if c.failedServers[server] {
			continue
		}

		serverFailed := false
		for attempt := 0; attempt <= retries; attempt++ {
			requestURL := strings.TrimRight(server, "/") + path
			var requestBody io.Reader
			if body != nil {
				requestBody = bytes.NewReader(body)
			}
			req, err := http.NewRequest(method, requestURL, requestBody)
			if err != nil {
				lastErr = NewConnectionError(fmt.Sprintf("failed to create request: %v", err))
				serverFailed = true
				break
			}
			c.setHeaders(req)
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := c.HTTPClient.Do(req)
			if err != nil {
				lastErr = NewConnectionError(fmt.Sprintf("failed to connect to %s: %v", server, err))
				c.lastError = lastErr
				if attempt < retries {
				time.Sleep(c.retryDelay(attempt, ""))
					continue
				}
				c.failedServers[server] = true
				if server == c.CLIConfig.GetPrimaryServer() && c.primaryDownSince.IsZero() {
					c.primaryDownSince = time.Now()
				}
				serverFailed = true
				break
			}
			if idempotent && retryableStatus(resp.StatusCode) && attempt < retries {
				delay := c.retryDelay(attempt, resp.Header.Get("Retry-After"))
				_ = resp.Body.Close()
				time.Sleep(delay)
				continue
			}
			if idempotent && retryableStatus(resp.StatusCode) {
				lastErr = NewConnectionError(fmt.Sprintf("server %s returned HTTP %d after retries", server, resp.StatusCode))
				c.lastError = lastErr
				_ = resp.Body.Close()
				c.failedServers[server] = true
				if server == c.CLIConfig.GetPrimaryServer() && c.primaryDownSince.IsZero() {
					c.primaryDownSince = time.Now()
				}
				serverFailed = true
				break
			}
			c.currentServer = server
			if server != c.CLIConfig.GetPrimaryServer() {
				c.failoverSuccesses++
				c.maybePromote(server)
			} else {
				c.primaryDownSince = time.Time{}
				c.failoverSuccesses = 0
			}
			return c.handleResponse(resp)
		}
		if serverFailed {
			continue
		}
	}

	// All servers failed
	if lastErr == nil {
		lastErr = c.lastError
	}
	if lastErr != nil {
		return nil, NewConnectionError(fmt.Sprintf("cannot reach %s server at any of %d configured URLs (last error: %v)", projectName, len(servers), lastErr))
	}
	return nil, NewConnectionError("all servers unreachable")
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// RefreshCluster reads the public health payload and persists its trusted cluster origins.
func (c *HTTPClient) RefreshCluster() error {
	var health struct {
		Cluster struct {
			Primary string   `json:"primary"`
			Nodes []string `json:"nodes"`
		} `json:"cluster"`
		Data struct {
			Cluster struct {
				Primary string   `json:"primary"`
				Nodes []string `json:"nodes"`
			} `json:"cluster"`
		} `json:"data"`
	}
	primary := c.CLIConfig.Server.Primary
	if primary == "" {
		primary = c.CLIConfig.GetPrimaryServer()
	}
	request, err := http.NewRequest(http.MethodGet, strings.TrimRight(primary, "/")+c.CLIConfig.GetAPIPath()+"/server/healthz", nil)
	if err != nil {
		return NewConnectionError("failed to create health request")
	}
	c.setHeaders(request)
	response, err := c.HTTPClient.Do(request)
	if err != nil {
		return NewConnectionError("failed to read cluster health from primary")
	}
	response, err = c.handleResponse(response)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if err := json.NewDecoder(response.Body).Decode(&health); err != nil {
		return NewAPIError("cluster health response was invalid")
	}
	nodes := health.Cluster.Nodes
	clusterPrimary := health.Cluster.Primary
	if len(nodes) == 0 {
		nodes = health.Data.Cluster.Nodes
		clusterPrimary = health.Data.Cluster.Primary
	}
	validated := make([]string, 0, len(nodes))
	if clusterPrimary != "" {
		nodes = append([]string{clusterPrimary}, nodes...)
	}
	for _, node := range nodes {
		parsed, err := url.Parse(strings.TrimSpace(node))
		if err != nil || parsed.Hostname() == "" || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			continue
		}
		candidate := strings.TrimRight(parsed.String(), "/")
		if containsString(validated, candidate) {
			continue
		}
		validated = append(validated, candidate)
	}
	previous := c.CLIConfig.Server.Cluster
	c.CLIConfig.Server.Cluster = validated
	if c.CLIConfig.configReadOnly {
		return nil
	}
	if err := SaveConfig(c.CLIConfig); err != nil {
		c.CLIConfig.Server.Cluster = previous
		return err
	}
	return nil
}

func (c *HTTPClient) retryDelay(attempt int, retryAfter string) time.Duration {
	if seconds, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && seconds >= 0 {
		delay := time.Duration(seconds) * time.Second
		if delay > 30*time.Second {
			return 30 * time.Second
		}
		return delay
	}
	if when, err := http.ParseTime(retryAfter); err == nil {
		delay := time.Until(when)
		if delay < 0 {
			return 0
		}
		if delay > 30*time.Second {
			return 30 * time.Second
		}
		return delay
	}
	base, err := time.ParseDuration(c.CLIConfig.Server.RetryDelay)
	if err != nil || base <= 0 {
		base = time.Second
	}
	for n := 0; n < attempt && base < 30*time.Second; n++ {
		base *= 2
	}
	if base > 30*time.Second {
		base = 30 * time.Second
	}
	spread := int64(base / 4)
	if spread > 0 {
		base += time.Duration(rand.Int63n(spread*2+1) - spread)
	}
	if base < 0 {
		return 0
	}
	return base
}

func (c *HTTPClient) maybePromote(server string) {
	if c.primaryDownSince.IsZero() || time.Since(c.primaryDownSince) <= 5*time.Minute || c.failoverSuccesses < 2 || c.CLIConfig.serverPrimaryFromEnvironment || c.CLIConfig.configReadOnly {
		return
	}
	oldPrimary := c.CLIConfig.Server.Primary
	if oldPrimary == "" || server == oldPrimary {
		return
	}
	cluster := append([]string(nil), c.CLIConfig.Server.Cluster...)
	if !containsString(cluster, oldPrimary) {
		cluster = append(cluster, oldPrimary)
	}
	c.CLIConfig.Server.Primary = server
	c.CLIConfig.Server.Cluster = cluster
	if err := SaveConfig(c.CLIConfig); err != nil {
		c.CLIConfig.Server.Primary = oldPrimary
		return
	}
	c.CLIConfig.resolvedServer = server
	c.primaryDownSince = time.Time{}
	c.failoverSuccesses = 0
}

func containsString(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}

// Post performs a POST request with JSON body and cluster failover
// Per AI.md requirements: Try primary, then cluster nodes on failure
func (c *HTTPClient) Post(path string, body interface{}) (*http.Response, error) {
	jsonBody, err := json.Marshal(body)
	if err != nil {
		return nil, NewAPIError(fmt.Sprintf("failed to encode request: %v", err))
	}

	resp, err := c.doWithFailover("POST", path, jsonBody)
	if err != nil {
		return nil, err
	}
	if c.CLIConfig.Auth.Token != "" {
		return resp, nil
	}
	responseBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return nil, NewAPIError("failed to read response")
	}
	resp.Body = io.NopCloser(bytes.NewReader(responseBody))
	issuedToken := responseOwnerToken(responseBody)
	if issuedToken == "" {
		return resp, nil
	}
	storedToken, err := readStoredAuthToken(c.CLIConfig.configProfile)
	if err != nil {
		return nil, err
	}
	if storedToken != "" {
		return resp, nil
	}
	configPath, err := ConfigPath()
	if err != nil {
		return nil, NewConfigError("failed to locate CLI configuration")
	}
	if c.CLIConfig.configProfile != "" {
		configPath, err = configProfilePath(filepath.Dir(configPath), c.CLIConfig.configProfile)
		if err != nil {
			return nil, err
		}
	}
	c.CLIConfig.Auth.Token = issuedToken
	if err := SaveConfigToProfile(c.CLIConfig, c.CLIConfig.configProfile); err != nil {
		c.CLIConfig.Auth.Token = ""
		return nil, err
	}
	fmt.Fprintf(os.Stderr, "Saved your owner token to %s\n", configPath)
	return resp, nil
}

func (c *HTTPClient) RequestJSON(method, path string, body, result any) error {
	var encoded []byte
	var err error
	if body != nil {
		encoded, err = json.Marshal(body)
		if err != nil {
			return NewUsageError("admin request body must be valid JSON")
		}
	}
	response, err := c.doWithFailover(method, path, encoded)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNoContent || method == http.MethodHead {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(result); err != nil {
		return NewAPIError(fmt.Sprintf("failed to decode response: %v", err))
	}
	return nil
}

func responseOwnerToken(body []byte) string {
	var payload struct {
		OwnerToken string `json:"owner_token"`
		Data       struct {
			OwnerToken string `json:"owner_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	if payload.Data.OwnerToken != "" {
		return payload.Data.OwnerToken
	}
	return payload.OwnerToken
}

// setHeaders sets common headers on requests
// Per AI.md requirements: Include User-Agent and auth token
func (c *HTTPClient) setHeaders(req *http.Request) {
	req.Header.Set("User-Agent", UserAgent())
	req.Header.Set("Accept", "application/json")

	if c.CLIConfig.Auth.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.CLIConfig.Auth.Token)
	}

}

// handleResponse handles common response processing
func (c *HTTPClient) handleResponse(resp *http.Response) (*http.Response, error) {
	// Check for errors
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if readErr == nil && isRejectedTokenCode(body) {
			c.clearRejectedCachedToken()
			binaryName := filepath.Base(os.Args[0])
			return nil, NewAuthError(fmt.Sprintf("your API token was rejected (revoked, expired or no longer valid). Run '%s login' to re-authenticate.", binaryName))
		}
		return nil, NewAuthError("authentication failed - check your token")
	}

	if resp.StatusCode == 404 {
		_ = resp.Body.Close()
		return nil, NewNotFoundError("resource not found")
	}

	if resp.StatusCode >= 400 {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)

		// Try to parse error response
		var errorResp struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &errorResp); err == nil {
			if errorResp.Error != "" {
				return nil, NewAPIError(errorResp.Error)
			}
			if errorResp.Message != "" {
				return nil, NewAPIError(errorResp.Message)
			}
		}

		return nil, NewAPIError(fmt.Sprintf("server error (%d): %s", resp.StatusCode, string(body)))
	}

	return resp, nil
}

func isRejectedTokenCode(body []byte) bool {
	var response struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if json.Unmarshal(body, &response) != nil {
		return false
	}
	code := strings.ToUpper(response.Code)
	if code == "" {
		code = strings.ToUpper(response.Error)
	}
	return code == "TOKEN_INVALID" || code == "TOKEN_EXPIRED"
}

func (c *HTTPClient) clearRejectedCachedToken() {
	switch c.CLIConfig.tokenOrigin {
	case "config":
		c.CLIConfig.Auth.Token = ""
		c.CLIConfig.cachedConfigToken = ""
		if err := SaveConfig(c.CLIConfig); err != nil {
			slog.Warn("could not remove rejected CLI token from config", "error", err)
		}
	case "token-file":
		if err := os.Remove(CLITokenFile()); err != nil && !os.IsNotExist(err) {
			slog.Warn("could not remove rejected CLI token file", "error", err)
		}
	case "config-file":
		c.CLIConfig.Auth.TokenFile = ""
		if err := SaveConfig(c.CLIConfig); err != nil {
			slog.Warn("could not clear rejected CLI token file setting", "error", err)
		}
	}
	if c.CLIConfig.tokenOrigin == "config" || c.CLIConfig.tokenOrigin == "token-file" || c.CLIConfig.tokenOrigin == "config-file" {
		c.CLIConfig.tokenOrigin = ""
	}
}

// GetJSON performs a GET request and decodes JSON response
func (c *HTTPClient) GetJSON(path string, result interface{}) error {
	resp, err := c.GetResource(path)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return NewAPIError(fmt.Sprintf("failed to decode response: %v", err))
	}

	return nil
}

// PostJSON performs a POST request with JSON body and decodes JSON response
func (c *HTTPClient) PostJSON(path string, body interface{}, result interface{}) error {
	resp, err := c.Post(path, body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if err := json.NewDecoder(resp.Body).Decode(result); err != nil {
		return NewAPIError(fmt.Sprintf("failed to decode response: %v", err))
	}

	return nil
}

// CheckServerVersion checks if the server version is compatible
func (c *HTTPClient) CheckServerVersion() error {
	var versionResp struct {
		Version string `json:"version"`
	}

	if err := c.GetJSON(c.CLIConfig.GetAPIPath()+"/version", &versionResp); err != nil {
		// If version endpoint doesn't exist, skip check
		if _, ok := err.(*ExitError); ok && err.(*ExitError).Code == ExitNotFound {
			return nil
		}
		return err
	}

	// Basic version compatibility check
	// Version comparison can be added in future if needed

	return nil
}
