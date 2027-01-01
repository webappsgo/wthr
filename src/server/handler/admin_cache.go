package handler

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/database"
)

type cacheConfigRequest struct {
	Type          string `json:"type"`
	URL           string `json:"url"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Password      string `json:"password"`
	DB            int    `json:"db"`
	TLSMode       string `json:"tls_mode"`
	TLSCA         string `json:"tls_ca"`
	TLSCert       string `json:"tls_cert"`
	TLSKey        string `json:"tls_key"`
	PoolSize      int    `json:"pool_size"`
	Timeout       string `json:"timeout"`
	KeyPrefix     string `json:"key_prefix"`
	ClusterNodes  string `json:"cluster_nodes"`
	ClearURL      bool   `json:"clear_url"`
	ClearUser     bool   `json:"clear_user"`
	ClearPassword bool   `json:"clear_password"`
}

func cacheConfigView(c config.CacheConfig) map[string]interface{} {
	return map[string]interface{}{
		"type":                c.Type,
		"url_configured":      strings.TrimSpace(c.URL) != "",
		"host":                c.Host,
		"port":                c.Port,
		"user_configured":     strings.TrimSpace(c.User) != "",
		"password_configured": c.Password != "",
		"db":                  c.DB,
		"tls_mode":            c.TLS.Mode,
		"tls_ca":              c.TLS.CA,
		"tls_cert":            c.TLS.Cert,
		"tls_key":             c.TLS.Key,
		"pool_size":           c.PoolSize,
		"timeout":             c.Timeout,
		"key_prefix":          c.KeyPrefix,
		"cluster_nodes":       strings.Join(c.ClusterNodes, ", "),
	}
}

// UpdateCacheConfig validates and persists the PART 12 cache settings in
// server.yml. Credential fields are write-only; empty values preserve secrets.
func UpdateCacheConfig(w http.ResponseWriter, r *http.Request) {
	var req cacheConfigRequest
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		decoder := json.NewDecoder(r.Body)
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&req); err != nil {
			BadRequest(w, r, "Invalid cache configuration")
			return
		}
	} else if err := decodeCacheConfigForm(r, &req); err != nil {
		BadRequest(w, r, "Invalid cache configuration")
		return
	}

	cfg := config.GetGlobalConfig()
	if cfg == nil {
		var err error
		cfg, err = config.CurrentConfig()
		if err != nil {
			InternalError(w, r, "Configuration is unavailable")
			return
		}
	}
	cache, err := applyCacheConfigRequest(cfg.Server.Cache, req)
	if err != nil {
		RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, err)
		return
	}
	serverStore := database.GetServerStore()
	clusterEnabled := serverStore.IsClusterPrimary()
	if strings.TrimSpace(cfg.Server.Database.Driver) != "" && !strings.EqualFold(cfg.Server.Database.Driver, "file") && !strings.EqualFold(cfg.Server.Database.Driver, "sqlite") {
		InternalError(w, r, "Cannot verify remote database cache requirements")
		return
	}
	if err := validateCacheBackendForMode(cfg, clusterEnabled, cache.Type); err != nil {
		RespondValidationError(w, r, http.StatusBadRequest, ErrValidationFailed, err)
		return
	}
	updatedConfig := *cfg
	updatedConfig.Server.Cache = cache
	if err := config.SaveConfig(&updatedConfig); err != nil {
		InternalError(w, r, "Failed to save cache configuration")
		return
	}
	config.SetGlobalConfig(&updatedConfig)
	if r.Method == http.MethodPost {
		settingsPath := adminPagePath(r, "/settings") + "?section=cache"
		http.Redirect(w, r, settingsPath, http.StatusSeeOther)
		return
	}
	RespondSuccess(w, r, "Cache settings saved. Restart the server to apply the backend change.", map[string]interface{}{
		"requires_restart": true,
		"cache":            cacheConfigView(cache),
	})
}

func validateCacheBackendForMode(cfg *config.AppConfig, clusterEnabled bool, backend string) error {
	if config.RequiresSharedCache(cfg, clusterEnabled) && backend != "redis" && backend != "valkey" {
		return errors.New("cluster and remote database modes require a Redis or Valkey cache backend")
	}
	return nil
}

func decodeCacheConfigForm(r *http.Request, req *cacheConfigRequest) error {
	if err := r.ParseForm(); err != nil {
		return err
	}
	form := r.Form
	intField := func(key string, target *int) error {
		value, err := strconv.Atoi(form.Get(key))
		if err != nil {
			return err
		}
		*target = value
		return nil
	}
	var err error
	for key, target := range map[string]*int{"port": &req.Port, "db": &req.DB, "pool_size": &req.PoolSize} {
		if err = intField(key, target); err != nil {
			return err
		}
	}
	req.Type, req.URL, req.Host = form.Get("type"), form.Get("url"), form.Get("host")
	req.User, req.Password = form.Get("user"), form.Get("password")
	req.TLSMode, req.TLSCA, req.TLSCert, req.TLSKey = form.Get("tls_mode"), form.Get("tls_ca"), form.Get("tls_cert"), form.Get("tls_key")
	req.Timeout, req.KeyPrefix = form.Get("timeout"), form.Get("key_prefix")
	req.ClusterNodes = form.Get("cluster_nodes")
	req.ClearURL, req.ClearUser, req.ClearPassword = form.Get("clear_url") == "on", form.Get("clear_user") == "on", form.Get("clear_password") == "on"
	return nil
}

func applyCacheConfigRequest(current config.CacheConfig, req cacheConfigRequest) (config.CacheConfig, error) {
	c := current
	c.Type = strings.ToLower(strings.TrimSpace(req.Type))
	switch c.Type {
	case "none", "memory", "valkey", "redis":
	default:
		return current, errors.New("cache type must be none, memory, valkey, or redis")
	}
	if req.Port < 1 || req.Port > 65535 || req.PoolSize < 1 || req.DB < 0 {
		return current, errors.New("cache port, pool, or database setting is invalid")
	}
	timeout, err := time.ParseDuration(strings.TrimSpace(req.Timeout))
	if err != nil {
		return current, errors.New("cache timeout must be a valid duration")
	}
	if timeout <= 0 {
		return current, errors.New("cache timeout must be positive")
	}
	tlsMode := strings.ToLower(strings.TrimSpace(req.TLSMode))
	if tlsMode != "" && tlsMode != "off" && tlsMode != "require" && tlsMode != "verify-ca" && tlsMode != "verify-full" {
		return current, errors.New("cache TLS mode must be off, require, verify-ca, or verify-full")
	}
	if (strings.TrimSpace(req.TLSCert) == "") != (strings.TrimSpace(req.TLSKey) == "") {
		return current, errors.New("cache TLS certificate and key must be set together")
	}
	c.Host = strings.TrimSpace(req.Host)
	if c.Host == "" {
		c.Host = "localhost"
	}
	c.Port = req.Port
	c.DB = req.DB
	c.TLS = config.CacheTLSConfig{Mode: tlsMode, CA: strings.TrimSpace(req.TLSCA), Cert: strings.TrimSpace(req.TLSCert), Key: strings.TrimSpace(req.TLSKey)}
	c.PoolSize = req.PoolSize
	c.Timeout = strings.TrimSpace(req.Timeout)
	c.KeyPrefix = strings.TrimSpace(req.KeyPrefix)
	c.ClusterNodes = make([]string, 0)
	for _, node := range strings.Split(req.ClusterNodes, ",") {
		node = strings.TrimSpace(node)
		if node == "" {
			continue
		}
		host, port, err := net.SplitHostPort(node)
		portNumber, portErr := strconv.Atoi(port)
		if err != nil || strings.TrimSpace(host) == "" || portErr != nil || portNumber < 1 || portNumber > 65535 {
			return current, errors.New("cache cluster nodes must be host:port addresses")
		}
		c.ClusterNodes = append(c.ClusterNodes, node)
	}
	if len(c.ClusterNodes) != 0 && c.Type != "valkey" && c.Type != "redis" {
		return current, errors.New("cache cluster nodes require Redis or Valkey")
	}
	if req.ClearURL {
		c.URL = ""
	} else if strings.TrimSpace(req.URL) != "" {
		u, err := url.Parse(strings.TrimSpace(req.URL))
		if err != nil || u.Hostname() == "" || (u.Scheme != "redis" && u.Scheme != "rediss" && u.Scheme != "valkey") {
			return current, errors.New("cache URL must use redis, rediss, or valkey and include a host")
		}
		c.URL = strings.TrimSpace(req.URL)
	}
	if req.ClearUser {
		c.User = ""
	} else if req.User != "" {
		c.User = req.User
	}
	if req.ClearPassword {
		c.Password = ""
	} else if req.Password != "" {
		c.Password = req.Password
	}
	return c, nil
}
