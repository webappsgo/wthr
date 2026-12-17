package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/webappsgo/wthr/src/config"
)

func TestCacheManagerDefaultsToMemory(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cm := NewCacheManager()
	if !cm.IsEnabled() || cm.backend != "memory" {
		t.Fatalf("default manager = enabled %v, backend %q; want memory enabled", cm.IsEnabled(), cm.backend)
	}
	if cm.IsDistributed() {
		t.Fatal("memory cache must not be used as a distributed rate limit authority")
	}
	if cm.BackendType() != "memory" {
		t.Fatalf("BackendType() = %q, want memory", cm.BackendType())
	}
	if err := cm.SetCachedValue("weather", "sunny", 0); err != nil {
		t.Fatal(err)
	}
	got, err := cm.GetCachedValue("weather")
	if err != nil || got != "sunny" {
		t.Fatalf("GetCachedValue() = %q, %v; want sunny, nil", got, err)
	}
	got, err = cm.TakeCachedValue("weather")
	if err != nil || got != "sunny" {
		t.Fatalf("TakeCachedValue() = %q, %v; want sunny, nil", got, err)
	}
	if _, err := cm.TakeCachedValue("weather"); !errors.Is(err, redis.Nil) {
		t.Fatalf("TakeCachedValue() replay error = %v, want redis.Nil", err)
	}
}

func TestCacheHealthProbeChecksAndRemovesMemoryEntry(t *testing.T) {
	manager := NewCacheManager(config.CacheConfig{Type: "memory", Prefix: "test:"})
	if err := manager.HealthProbe(); err != nil {
		t.Fatalf("memory health probe failed: %v", err)
	}
	manager.mu.Lock()
	_, retained := manager.entries[manager.cacheKey("healthz:probe")]
	manager.mu.Unlock()
	if retained {
		t.Fatal("health probe left its temporary cache value behind")
	}
	if err := NewCacheManager(config.CacheConfig{Type: "none"}).HealthProbe(); err != nil {
		t.Fatalf("disabled backend health probe = %v, want nil", err)
	}
}

func TestCacheManagerIgnoresInitOnlyURLAfterSavedConfigExists(t *testing.T) {
	t.Setenv("CACHE_URL", "valkey://cache.example:6379/0")
	cfg := config.DefaultCacheConfig()
	cm := NewCacheManager(cfg)
	if cm.BackendType() != "memory" {
		t.Fatalf("backend = %q, want saved memory config despite CACHE_URL", cm.BackendType())
	}
}

func TestCacheManagerSetCachedValueIfAbsent(t *testing.T) {
	cm := NewCacheManager()
	first, err := cm.SetCachedValueIfAbsent("oidc:bcl:provider:jti", "1", time.Minute)
	if err != nil || !first {
		t.Fatalf("first SetCachedValueIfAbsent() = %t, %v; want true, nil", first, err)
	}
	second, err := cm.SetCachedValueIfAbsent("oidc:bcl:provider:jti", "1", time.Minute)
	if err != nil || second {
		t.Fatalf("replay SetCachedValueIfAbsent() = %t, %v; want false, nil", second, err)
	}
}

func TestSlidingWindowRequiresDistributedCache(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cm := NewCacheManager()
	if _, _, err := cm.SlidingWindow("rate", time.Minute); err == nil {
		t.Fatal("SlidingWindow() on memory cache should fail")
	}
}

func TestCacheManagerMemoryCRUDAndPrefix(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cfg := config.DefaultCacheConfig()
	cfg.Prefix = "wthr:"
	cm := NewCacheManager(cfg)
	if err := cm.SetCachedValue("weather", "rain", time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, ok := cm.entries["wthr:weather"]; !ok {
		t.Fatal("configured prefix was not applied")
	}
	if ok, err := cm.Exists("weather"); err != nil || !ok {
		t.Fatalf("Exists() = %v, %v; want true, nil", ok, err)
	}
	if err := cm.DeleteCachedValue("weather"); err != nil {
		t.Fatal(err)
	}
	if ok, err := cm.Exists("weather"); err != nil || ok {
		t.Fatalf("Exists() after delete = %v, %v; want false, nil", ok, err)
	}
}

func TestCacheManagerMemoryTTLAndExpiration(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cfg := config.DefaultCacheConfig()
	cfg.TTL = "40ms"
	cm := NewCacheManager(cfg)
	if err := cm.SetCachedValue("default", "value", 0); err != nil {
		t.Fatal(err)
	}
	ttl, err := cm.TTL("default")
	if err != nil || ttl <= 0 || ttl > 40*time.Millisecond {
		t.Fatalf("TTL() = %v, %v; want positive TTL no greater than 40ms", ttl, err)
	}
	time.Sleep(60 * time.Millisecond)
	if _, err := cm.GetCachedValue("default"); !errors.Is(err, redis.Nil) {
		t.Fatalf("GetCachedValue() after expiration error = %v, want redis.Nil", err)
	}
}

func TestCacheManagerMemoryIncrementExpirePatternAndFlush(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cm := NewCacheManager()
	if n, err := cm.Increment("counter"); err != nil || n != 1 {
		t.Fatalf("first Increment() = %d, %v; want 1, nil", n, err)
	}
	if n, err := cm.Increment("counter"); err != nil || n != 2 {
		t.Fatalf("second Increment() = %d, %v; want 2, nil", n, err)
	}
	if err := cm.SetCachedValue("group:a", "a", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := cm.SetCachedValue("group:b", "b", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := cm.DeletePattern("group:*"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := cm.Exists("group:a"); ok {
		t.Fatal("DeletePattern left a matching key")
	}
	if err := cm.Expire("counter", time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Millisecond)
	if ok, err := cm.Exists("counter"); err != nil || ok {
		t.Fatalf("Exists() after Expire = %v, %v; want false, nil", ok, err)
	}
	if err := cm.Flush(); err != nil {
		t.Fatal(err)
	}
	stats, err := cm.GetStats()
	if err != nil || stats["entries"] != "0" {
		t.Fatalf("GetStats() = %v, %v; want zero entries", stats, err)
	}
}

func TestCacheManagerDisabledType(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cfg := config.DefaultCacheConfig()
	cfg.Type = "none"
	cm := NewCacheManager(cfg)
	if cm.IsEnabled() || !cm.IsCacheHealthy() {
		t.Fatalf("disabled manager enabled=%v healthy=%v; want false, true", cm.IsEnabled(), cm.IsCacheHealthy())
	}
	if _, err := cm.GetCachedValue("key"); err == nil {
		t.Fatal("GetCachedValue() on disabled backend should report an error")
	}
}

func TestCacheManagerUnavailableExternalBackendFailsHealthCheck(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cfg := config.DefaultCacheConfig()
	cfg.Type = "redis"
	cfg.Host = "127.0.0.1"
	cfg.Port = 1
	cfg.Timeout = "100ms"
	cm := NewCacheManager(cfg)
	if cm.IsEnabled() {
		t.Fatal("unreachable external backend should be disabled")
	}
	if cm.IsCacheHealthy() {
		t.Fatal("unreachable configured backend should fail the health check")
	}
}

func TestCacheConfigPartialDefaultsIgnoreEveryStartEnvironment(t *testing.T) {
	t.Setenv("CACHE_URL", "valkey://env-user:env-pass@cache.example:6380/2")
	cfg := mergeCacheConfig(config.CacheConfig{Password: "configured-password"})
	if cfg.Type != "memory" || cfg.Prefix != "wthr:" || cfg.TTL != "1h" || cfg.Host != "localhost" || cfg.Port != 6379 || cfg.PoolSize != 10 || cfg.MinIdle != 2 {
		t.Fatalf("partial config defaults not preserved: %#v", cfg)
	}
	cfg.URL = "redis://config-user:config-pass@configured.example:6379/4"
	if cfg.URL != "redis://config-user:config-pass@configured.example:6379/4" {
		t.Fatalf("saved URL should remain authoritative: %q", cfg.URL)
	}
	opts, err := redisOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if opts.Addrs[0] != "configured.example:6379" || opts.Username != "config-user" || opts.Password != "config-pass" || opts.DB != 4 {
		t.Fatalf("saved URL options = %#v", opts)
	}
}

func TestRedisOptionsSupportsValkeysAndUnixSocketURLs(t *testing.T) {
	for _, test := range []struct {
		name, raw, wantAddr string
		wantUnix, wantTLS   bool
	}{
		{name: "valkeys", raw: "valkeys://cache.example:6380/2", wantAddr: "cache.example:6380", wantTLS: true},
		{name: "unix", raw: "unix:///run/valkey/valkey.sock?db=3", wantAddr: "/run/valkey/valkey.sock", wantUnix: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			opts, err := redisOptions(config.CacheConfig{URL: test.raw})
			if err != nil {
				t.Fatal(err)
			}
			if opts.Addrs[0] != test.wantAddr || (opts.Dialer != nil) != test.wantUnix {
				t.Fatalf("options address/custom dialer = %q/%v", opts.Addrs[0], opts.Dialer != nil)
			}
			if opts.TLSConfig != nil != test.wantTLS {
				t.Fatalf("TLS config = %#v, want TLS %v", opts.TLSConfig, test.wantTLS)
			}
			if test.wantUnix && opts.DB != 3 {
				t.Fatalf("unix DB = %d, want 3", opts.DB)
			}
		})
	}
}

func TestRedisOptionsSupportsUnixSocketHostWithSeparateCredentials(t *testing.T) {
	opts, err := redisOptions(config.CacheConfig{Host: "unix:///run/valkey/valkey.sock", Username: "acl", Password: "secret", DB: 2})
	if err != nil {
		t.Fatal(err)
	}
	if opts.Addrs[0] != "/run/valkey/valkey.sock" || opts.Dialer == nil || opts.Username != "acl" || opts.Password != "secret" || opts.DB != 2 {
		t.Fatalf("Unix socket options = %#v", opts)
	}
}

func TestCacheStatsRemovesExpiredMemoryEntries(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cm := NewCacheManager()
	cm.entries["expired"] = memoryCacheEntry{value: "stale", expiresAt: time.Now().Add(-time.Second)}
	stats, err := cm.GetStats()
	if err != nil || stats["entries"] != "0" {
		t.Fatalf("GetStats() = %#v, %v; want expired entry cleaned", stats, err)
	}
}

func TestRedisOptionsFromURLAndDiscreteConfig(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.CacheConfig
		want redis.UniversalOptions
	}{
		{
			name: "URL takes precedence and supports valkey scheme",
			cfg:  config.CacheConfig{Type: "valkey", URL: "valkey://alice:secret@cache.example:6380/3", Host: "ignored", Port: 1234, PoolSize: 20, MinIdle: 4, Timeout: "2s"},
			want: redis.UniversalOptions{Addrs: []string{"cache.example:6380"}, Username: "alice", Password: "secret", DB: 3, PoolSize: 20, MinIdleConns: 4},
		},
		{
			name: "discrete fields",
			cfg:  config.CacheConfig{Type: "redis", Host: "cache.internal", Port: 6379, Username: "app", Password: "secret", DB: 5, PoolSize: 8, MinIdle: 2, Timeout: "3s"},
			want: redis.UniversalOptions{Addrs: []string{"cache.internal:6379"}, Username: "app", Password: "secret", DB: 5, PoolSize: 8, MinIdleConns: 2},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := redisOptions(tt.cfg)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Addrs) != len(tt.want.Addrs) || got.Addrs[0] != tt.want.Addrs[0] || got.Username != tt.want.Username || got.Password != tt.want.Password || got.DB != tt.want.DB || got.PoolSize != tt.want.PoolSize || got.MinIdleConns != tt.want.MinIdleConns {
				t.Fatalf("redisOptions() = %#v, want fields %#v", got, tt.want)
			}
			if got.DialTimeout != 2*time.Second && tt.name == "URL takes precedence and supports valkey scheme" {
				t.Errorf("DialTimeout = %v, want 2s", got.DialTimeout)
			}
		})
	}
}

func TestRedisOptionsClusterAndTLS(t *testing.T) {
	cfg := config.DefaultCacheConfig()
	cfg.Type = "valkey"
	cfg.Cluster = true
	cfg.ClusterNodes = []string{"node1:6379", "node2:6379"}
	cfg.Password = "secret"
	cfg.TLS = true
	opts, err := redisOptions(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.Addrs) != 2 || opts.Password != "secret" || opts.TLSConfig == nil || opts.TLSConfig.MinVersion != 0x0303 {
		t.Fatalf("cluster/TLS options = %#v, want nodes, password, and TLS 1.2+", opts)
	}
	cfg.ClusterNodes = nil
	if _, err := redisOptions(cfg); err == nil {
		t.Fatal("cluster without nodes should be rejected")
	}
}

func TestRedisOptionsRejectInvalidURLAndScheme(t *testing.T) {
	for _, cacheURL := range []string{"not a URL", "http://cache.example"} {
		cfg := config.DefaultCacheConfig()
		cfg.Type = "redis"
		cfg.URL = cacheURL
		if _, err := redisOptions(cfg); err == nil {
			t.Errorf("redisOptions(%q) returned nil error", cacheURL)
		}
	}
}

func TestDatabaseChangeStreamValidationAndDecode(t *testing.T) {
	for _, name := range []string{"server:events", "users.events-1", "db_stream"} {
		if err := validateDatabaseStreamName(name); err != nil {
			t.Errorf("validateDatabaseStreamName(%q) = %v, want nil", name, err)
		}
	}
	for _, name := range []string{"", "with spaces", "a/../b", strings.Repeat("x", 129)} {
		if err := validateDatabaseStreamName(name); err == nil {
			t.Errorf("validateDatabaseStreamName(%q) = nil, want error", name)
		}
	}
	event := DatabaseChangeEvent{
		EventID:        "01J00000000000000000000000",
		CommitSequence: 1,
		OriginNode:     "node-1",
		Database:       "users",
		Table:          "users",
		Operation:      "insert",
		PrimaryKey:     `{"id":"user-1"}`,
		OccurredAt:     time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
		Payload:        json.RawMessage(`{"id":"user-1"}`),
	}
	if err := validateDatabaseChangeEvent(event); err != nil {
		t.Fatalf("validateDatabaseChangeEvent() = %v, want nil", err)
	}
	for _, primaryKey := range []string{"", "user-1", "[]", `{"id":`} {
		invalid := event
		invalid.PrimaryKey = primaryKey
		if err := validateDatabaseChangeEvent(invalid); err == nil {
			t.Errorf("validateDatabaseChangeEvent() accepted primary key %q", primaryKey)
		}
	}
	message := redis.XMessage{ID: "1735787045000-0", Values: map[string]interface{}{
		"event_id": event.EventID, "primary_commit_seq": "1", "origin_node_id": event.OriginNode, "database": event.Database, "table": event.Table,
		"operation": event.Operation, "primary_key": event.PrimaryKey,
		"occurred_at": event.OccurredAt.Format(time.RFC3339Nano), "payload": string(event.Payload),
	}}
	decoded, err := decodeDatabaseChangeEvent(message)
	if err != nil {
		t.Fatalf("decodeDatabaseChangeEvent() error = %v", err)
	}
	if decoded.EventID != event.EventID || decoded.OriginNode != event.OriginNode || decoded.Table != event.Table || decoded.Operation != event.Operation || decoded.PrimaryKey != event.PrimaryKey || !decoded.OccurredAt.Equal(event.OccurredAt) || string(decoded.Payload) != string(event.Payload) {
		t.Errorf("decoded event = %#v, want %#v", decoded, event)
	}
	if decoded.MessageID != "" {
		t.Errorf("decoded MessageID = %q, want unset until stream reader assigns it", decoded.MessageID)
	}
}

func TestDatabaseChangeStreamsRequireDistributedCache(t *testing.T) {
	t.Setenv("CACHE_URL", "")
	cm := NewCacheManager()
	event := DatabaseChangeEvent{EventID: "event-1", CommitSequence: 1, OriginNode: "node-1", Database: "server", Table: "users", Operation: "insert", PrimaryKey: `{"id":"user-1"}`, OccurredAt: time.Now(), Payload: json.RawMessage(`{"id":"user-1"}`)}
	if err := cm.EnsureDatabaseChangeConsumerGroup(t.Context(), "db:events", "node-1"); err == nil {
		t.Fatal("EnsureDatabaseChangeConsumerGroup() on memory cache must fail")
	}
	if _, err := cm.PublishDatabaseChange(t.Context(), "db:events", event); err == nil {
		t.Fatal("PublishDatabaseChange() on memory cache must fail")
	}
	if _, err := cm.ReadDatabaseChanges(t.Context(), "db:events", "nodes", "node-1", 10, time.Second); err == nil {
		t.Fatal("ReadDatabaseChanges() on memory cache must fail")
	}
	if _, err := cm.ReadPendingDatabaseChanges(t.Context(), "db:events", "nodes", "node-1", 10); err == nil {
		t.Fatal("ReadPendingDatabaseChanges() on memory cache must fail")
	}
	if err := cm.AcknowledgeDatabaseChanges(t.Context(), "db:events", "nodes", "1-0"); err == nil {
		t.Fatal("AcknowledgeDatabaseChanges() on memory cache must fail")
	}
}

func TestDatabaseChangeConsumerGroupFromLatestSkipsRetainedHistory(t *testing.T) {
	redisURL := strings.TrimSpace(os.Getenv("WTHR_TEST_REDIS_URL"))
	if redisURL == "" {
		t.Skip("WTHR_TEST_REDIS_URL is not configured")
	}
	prefix := fmt.Sprintf("wthr:test:%d:", time.Now().UnixNano())
	cm := NewCacheManager(config.CacheConfig{Type: "redis", URL: redisURL, Prefix: prefix, Timeout: "2s"})
	if !cm.IsEnabled() || !cm.IsDistributed() {
		_ = cm.Close()
		t.Fatalf("test Redis cache did not initialize (backend %q)", cm.backend)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = cm.client.Del(ctx, cm.cacheKey("db:events")).Err()
		if err := cm.Close(); err != nil {
			t.Errorf("close Redis test cache: %v", err)
		}
	})
	stream, group, consumer := "db:events", "replica-1", "node-1"
	if _, err := cm.PublishDatabaseChange(t.Context(), stream, DatabaseChangeEvent{EventID: "before", CommitSequence: 1, OriginNode: "primary", Database: "server", Table: "items", Operation: "insert", PrimaryKey: `{"id":1}`, OccurredAt: time.Now(), Payload: json.RawMessage(`{"id":1}`)}); err != nil {
		t.Fatalf("publish retained event: %v", err)
	}
	if err := cm.EnsureDatabaseChangeConsumerGroupFromLatest(t.Context(), stream, group); err != nil {
		t.Fatalf("create consumer group at stream tail: %v", err)
	}
	if _, err := cm.PublishDatabaseChange(t.Context(), stream, DatabaseChangeEvent{EventID: "after", CommitSequence: 2, OriginNode: "primary", Database: "server", Table: "items", Operation: "insert", PrimaryKey: `{"id":2}`, OccurredAt: time.Now(), Payload: json.RawMessage(`{"id":2}`)}); err != nil {
		t.Fatalf("publish post-snapshot event: %v", err)
	}
	events, err := cm.ReadDatabaseChanges(t.Context(), stream, group, consumer, 10, time.Second)
	if err != nil {
		t.Fatalf("read post-snapshot event: %v", err)
	}
	if len(events) != 1 || events[0].EventID != "after" {
		t.Fatalf("consumer received events %#v; want only the event after group creation", events)
	}
}

func TestDatabasePublisherLeaseHasSingleRenewableOwner(t *testing.T) {
	redisURL := strings.TrimSpace(os.Getenv("WTHR_TEST_REDIS_URL"))
	if redisURL == "" {
		t.Skip("WTHR_TEST_REDIS_URL is not configured")
	}
	prefix := fmt.Sprintf("wthr:test:%d:", time.Now().UnixNano())
	cm := NewCacheManager(config.CacheConfig{Type: "redis", URL: redisURL, Prefix: prefix, Timeout: "2s"})
	if !cm.IsEnabled() || !cm.IsDistributed() {
		_ = cm.Close()
		t.Fatalf("test Redis cache did not initialize (backend %q)", cm.backend)
	}
	t.Cleanup(func() {
		if err := cm.Close(); err != nil {
			t.Errorf("close Redis test cache: %v", err)
		}
	})
	key := "db:publisher:primary"
	ttl := 10 * time.Second
	acquired, err := cm.AcquireDatabasePublisherLease(t.Context(), key, "node-a:process-1", ttl)
	if err != nil || !acquired {
		t.Fatalf("first owner acquire = %v, %v", acquired, err)
	}
	if acquired, err := cm.AcquireDatabasePublisherLease(t.Context(), key, "node-b:process-2", ttl); err != nil || acquired {
		t.Fatalf("second owner acquire = %v, %v; want lease held", acquired, err)
	}
	if renewed, err := cm.RenewDatabasePublisherLease(t.Context(), key, "node-b:process-2", ttl); err != nil || renewed {
		t.Fatalf("non-owner renew = %v, %v; want false", renewed, err)
	}
	if renewed, err := cm.RenewDatabasePublisherLease(t.Context(), key, "node-a:process-1", ttl); err != nil || !renewed {
		t.Fatalf("owner renew = %v, %v; want true", renewed, err)
	}
	if err := cm.ReleaseDatabasePublisherLease(t.Context(), key, "node-b:process-2"); err != nil {
		t.Fatalf("non-owner release: %v", err)
	}
	if err := cm.ReleaseDatabasePublisherLease(t.Context(), key, "node-a:process-1"); err != nil {
		t.Fatalf("owner release: %v", err)
	}
	if acquired, err := cm.AcquireDatabasePublisherLease(t.Context(), key, "node-b:process-2", ttl); err != nil || !acquired {
		t.Fatalf("acquire after release = %v, %v; want true", acquired, err)
	}
	if err := cm.ReleaseDatabasePublisherLease(t.Context(), key, "node-b:process-2"); err != nil {
		t.Fatalf("release second owner: %v", err)
	}
}

func TestCacheManagerRedisTakeIsSharedAndAtomic(t *testing.T) {
	redisURL := strings.TrimSpace(os.Getenv("WTHR_TEST_REDIS_URL"))
	if redisURL == "" {
		t.Skip("WTHR_TEST_REDIS_URL is not configured")
	}
	prefix := fmt.Sprintf("wthr:test:take:%d:", time.Now().UnixNano())
	cfg := config.CacheConfig{Type: "redis", URL: redisURL, Prefix: prefix, Timeout: "2s"}
	first := NewCacheManager(cfg)
	second := NewCacheManager(cfg)
	if !first.IsDistributed() || !second.IsDistributed() {
		_ = first.Close()
		_ = second.Close()
		t.Fatal("test Redis cache did not initialize for both managers")
	}
	t.Cleanup(func() {
		if err := first.Close(); err != nil {
			t.Errorf("close first Redis test cache: %v", err)
		}
		if err := second.Close(); err != nil {
			t.Errorf("close second Redis test cache: %v", err)
		}
	})
	if err := first.SetCachedValue("secret", "one-time", time.Minute); err != nil {
		t.Fatalf("set shared value: %v", err)
	}

	start := make(chan struct{})
	results := make(chan struct {
		value string
		err   error
	}, 2)
	var workers sync.WaitGroup
	for _, manager := range []*CacheManager{first, second} {
		workers.Add(1)
		go func(manager *CacheManager) {
			defer workers.Done()
			<-start
			value, err := manager.TakeCachedValue("secret")
			results <- struct {
				value string
				err   error
			}{value: value, err: err}
		}(manager)
	}
	close(start)
	workers.Wait()
	close(results)
	consumed := 0
	for result := range results {
		if result.err == nil && result.value == "one-time" {
			consumed++
			continue
		}
		if !errors.Is(result.err, redis.Nil) {
			t.Fatalf("TakeCachedValue() = %q, %v; expected one value and one miss", result.value, result.err)
		}
	}
	if consumed != 1 {
		t.Fatalf("shared value was consumed %d times, want exactly once", consumed)
	}
}

func TestDatabaseChangePendingCanBeRecoveredBySuccessor(t *testing.T) {
	redisURL := strings.TrimSpace(os.Getenv("WTHR_TEST_REDIS_URL"))
	if redisURL == "" {
		t.Skip("WTHR_TEST_REDIS_URL is not configured")
	}
	prefix := fmt.Sprintf("wthr:test:%d:", time.Now().UnixNano())
	cm := NewCacheManager(config.CacheConfig{Type: "redis", URL: redisURL, Prefix: prefix, Timeout: "2s"})
	if !cm.IsDistributed() {
		_ = cm.Close()
		t.Fatalf("test Redis cache did not initialize (backend %q)", cm.backend)
	}
	t.Cleanup(func() {
		if err := cm.Close(); err != nil {
			t.Errorf("close Redis test cache: %v", err)
		}
	})
	stream, group := "db:changes:primary", "replica-successor"
	if err := cm.EnsureDatabaseChangeConsumerGroup(t.Context(), stream, group); err != nil {
		t.Fatal(err)
	}
	event := DatabaseChangeEvent{
		EventID: "successor-event", CommitSequence: 1, OriginNode: "primary", Database: "server",
		Table: "items", Operation: "insert", PrimaryKey: `{"id":1}`,
		OccurredAt: time.Now().UTC(), Payload: json.RawMessage(`{"id":1}`),
	}
	if _, err := cm.PublishDatabaseChange(t.Context(), stream, event); err != nil {
		t.Fatal(err)
	}
	delivered, err := cm.ReadDatabaseChanges(t.Context(), stream, group, "old-consumer", 1, time.Second)
	if err != nil || len(delivered) != 1 {
		t.Fatalf("initial delivery = %#v, %v", delivered, err)
	}
	recovered, err := cm.ReadPendingDatabaseChanges(t.Context(), stream, group, "new-consumer", 1)
	if err != nil || len(recovered) != 1 || recovered[0].MessageID != delivered[0].MessageID {
		t.Fatalf("successor recovery = %#v, %v; want original pending delivery", recovered, err)
	}
}
