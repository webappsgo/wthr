package handler

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/webappsgo/wthr/src/config"
)

func TestDecodeCacheConfigForm(t *testing.T) {
	r := httptest.NewRequest("POST", "/server/administration/settings/cache", strings.NewReader("type=valkey&port=6379&db=0&pool_size=10&min_idle=2&timeout=5s&prefix=wthr%3A&ttl=1h&cluster=on&cluster_nodes=node1%3A6379&clear_password=on"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var got cacheConfigRequest
	if err := decodeCacheConfigForm(r, &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != "valkey" || got.Port != 6379 || got.PoolSize != 10 || !got.Cluster || got.ClusterNodes != "node1:6379" || !got.ClearPassword {
		t.Fatalf("decoded form = %+v", got)
	}
}

func TestValidateCacheBackendForMode(t *testing.T) {
	tests := []struct {
		name    string
		driver  string
		cluster bool
		backend string
		wantErr bool
	}{
		{name: "single instance memory", driver: "file", backend: "memory"},
		{name: "cluster rejects memory", driver: "postgres", cluster: true, backend: "memory", wantErr: true},
		{name: "cluster accepts valkey", driver: "postgres", cluster: true, backend: "valkey"},
		{name: "remote database rejects none", driver: "postgres", backend: "none", wantErr: true},
		{name: "remote database accepts redis", driver: "mysql", backend: "redis"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			cfg := &config.AppConfig{}
			cfg.Server.Database.Driver = test.driver
			err := validateCacheBackendForMode(cfg, test.cluster, test.backend)
			if (err != nil) != test.wantErr {
				t.Fatalf("validateCacheBackendForMode() error = %v, wantErr %t", err, test.wantErr)
			}
		})
	}
}

func TestApplyCacheConfigRequestPreservesSecretsAndValidates(t *testing.T) {
	current := config.DefaultCacheConfig()
	current.URL = "valkey://old-user:old-password@cache.example:6379/0"
	current.Username = "old-user"
	current.Password = "old-password"
	req := cacheConfigRequest{
		Type:          "VALKEY",
		Host:          "cache.internal",
		Port:          6379,
		DB:            2,
		PoolSize:      10,
		MinIdle:       2,
		Timeout:       "5s",
		TTL:           "1h",
		Prefix:        "wthr:",
		ClusterNodes:  "node1:6379, node2:6380",
		Cluster:       true,
		TLS:           true,
		TLSSkipVerify: false,
	}
	got, err := applyCacheConfigRequest(current, req)
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != "valkey" || got.URL != current.URL || got.Username != current.Username || got.Password != current.Password {
		t.Fatalf("backend or credentials were not preserved: %#v", got)
	}
	if len(got.ClusterNodes) != 2 || got.ClusterNodes[1] != "node2:6380" || !got.Cluster || !got.TLS {
		t.Fatalf("cache connection settings not applied: %#v", got)
	}

	req.ClearURL = true
	req.ClearUsername = true
	req.ClearPassword = true
	got, err = applyCacheConfigRequest(current, req)
	if err != nil {
		t.Fatal(err)
	}
	if got.URL != "" || got.Username != "" || got.Password != "" {
		t.Fatalf("explicit secret clearing failed: %#v", got)
	}

	invalid := []cacheConfigRequest{
		{Type: "memory", Port: 6379, PoolSize: 10, MinIdle: 2, Timeout: "5s", TTL: "1h", URL: "http://cache.example"},
		{Type: "memory", Port: 6379, PoolSize: 10, MinIdle: 2, Timeout: "0s", TTL: "1h"},
		{Type: "memory", Port: 6379, PoolSize: 10, MinIdle: 2, Timeout: "5s", TTL: "1h", Cluster: true},
	}
	for i, test := range invalid {
		if _, err := applyCacheConfigRequest(current, test); err == nil {
			t.Errorf("invalid config case %d returned no error", i)
		}
	}
}

func TestCacheConfigViewNeverReturnsCredentials(t *testing.T) {
	cfg := config.DefaultCacheConfig()
	cfg.URL = "valkey://alice:sensitive-password@cache.example:6379/1"
	cfg.Username = "alice"
	cfg.Password = "sensitive-password"
	view := cacheConfigView(cfg)
	for key := range view {
		if strings.Contains(strings.ToLower(key), "password") || strings.Contains(strings.ToLower(key), "username") || strings.Contains(strings.ToLower(key), "url") {
			if key == "url_configured" || key == "username_configured" || key == "password_configured" {
				continue
			}
			t.Fatalf("cache settings view exposes sensitive field %q", key)
		}
	}
	if view["url_configured"] != true || view["username_configured"] != true || view["password_configured"] != true {
		t.Fatalf("cache settings view does not report configured secrets: %#v", view)
	}
}

func TestUpdateCacheConfigAPIPersistsSafeSettings(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte("server: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	previous := config.GetGlobalConfig()
	cfg := &config.AppConfig{}
	cfg.Server.Database.Driver = "file"
	cfg.Server.Cache = config.DefaultCacheConfig()
	config.SetGlobalConfig(cfg)
	t.Cleanup(func() { config.SetGlobalConfig(previous) })

	request, response := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/settings/cache", map[string]interface{}{
		"type": "memory", "port": 6379, "pool_size": 8, "min_idle": 2, "timeout": "5s", "ttl": "30m", "prefix": "weather:", "password": "never-expose-cache-secret",
	})
	request.Header.Set("Accept", "application/json")
	UpdateCacheConfig(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"requires_restart": true`) || strings.Contains(response.Body.String(), "never-expose-cache-secret") {
		t.Fatalf("cache update status=%d body=%s", response.Code, response.Body.String())
	}
	updated, err := config.CurrentConfig()
	if err != nil || updated.Server.Cache.Type != "memory" || updated.Server.Cache.Prefix != "weather:" || updated.Server.Cache.PoolSize != 8 {
		t.Fatalf("updated cache config=%#v err=%v", updated.Server.Cache, err)
	}

	invalidRequest, invalidResponse := newTestContextJSON(t, http.MethodPatch, "/api/v1/server/administration/settings/cache", "{")
	UpdateCacheConfig(invalidResponse, invalidRequest)
	if invalidResponse.Code != http.StatusBadRequest {
		t.Fatalf("invalid JSON status=%d body=%s", invalidResponse.Code, invalidResponse.Body.String())
	}

	form := url.Values{"type": {"memory"}, "port": {"6379"}, "db": {"0"}, "pool_size": {"8"}, "min_idle": {"1"}, "timeout": {"5s"}, "ttl": {"1h"}}
	formRequest := httptest.NewRequest(http.MethodPost, "/server/administration/settings/cache", strings.NewReader(form.Encode()))
	formRequest.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	formResponse := httptest.NewRecorder()
	UpdateCacheConfig(formResponse, formRequest)
	if formResponse.Code != http.StatusSeeOther || formResponse.Header().Get("Location") != "/server/administration/settings?section=cache" {
		t.Fatalf("cache form update status=%d location=%q body=%s", formResponse.Code, formResponse.Header().Get("Location"), formResponse.Body.String())
	}
}
