package service

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/webappsgo/wthr/src/config"
)

type memoryCacheEntry struct {
	value     string
	expiresAt time.Time
}

// CacheManager manages the configured memory or Redis/Valkey cache backend.
type CacheManager struct {
	client   redis.UniversalClient
	backend  string
	ctx      context.Context
	prefix   string
	ttl      time.Duration
	mu       sync.Mutex
	entries  map[string]memoryCacheEntry
	degraded atomic.Bool
}

// NewCacheManager builds a manager from db.cache configuration. Omitting
// the argument retains compatibility with callers and uses PART 12 defaults.
func NewCacheManager(configs ...config.CacheConfig) *CacheManager {
	cfg := config.DefaultCacheConfig()
	if len(configs) != 0 {
		cfg = mergeCacheConfig(configs[0])
	}
	warnIgnoredCacheEnvironment(cfg)
	backend := strings.ToLower(strings.TrimSpace(cfg.Type))
	if backend == "" {
		backend = "memory"
	}
	cm := &CacheManager{backend: backend, ctx: context.Background(), prefix: cfg.KeyPrefix, ttl: time.Hour}
	if backend == "memory" {
		cm.entries = make(map[string]memoryCacheEntry)
		return cm
	}
	if backend == "none" {
		return cm
	}
	if backend != "redis" && backend != "valkey" {
		cm.backend = "unavailable"
		return cm
	}

	opts, err := redisOptions(cfg)
	if err != nil {
		cm.backend = "unavailable"
		return cm
	}
	cm.client = redis.NewUniversalClient(opts)
	ctx, cancel := context.WithTimeout(cm.ctx, configuredTimeout(cfg))
	defer cancel()
	if err := cm.client.Ping(ctx).Err(); err != nil {
		_ = cm.client.Close()
		cm.client = nil
		cm.backend = "unavailable"
	}
	return cm
}

func warnIgnoredCacheEnvironment(cfg config.CacheConfig) {
	var differing []string
	environmentURL := strings.TrimSpace(os.Getenv("CACHE_URL"))
	if environmentURL != "" && environmentURL != strings.TrimSpace(cfg.URL) {
		differing = append(differing, "CACHE_URL")
	}
	if environmentURL != "" {
		if len(differing) != 0 {
			log.Printf("WARNING: saved cache connection takes precedence; ignored variables differ: %s", strings.Join(differing, ", "))
		}
		return
	}
	fields := []struct{ name, saved string }{
		{"CACHE_TYPE", strings.TrimSpace(cfg.Type)}, {"CACHE_HOST", strings.TrimSpace(cfg.Host)},
		{"CACHE_PORT", strconv.Itoa(cfg.Port)}, {"CACHE_DB", strconv.Itoa(cfg.DB)},
		{"CACHE_USER", cfg.User}, {"CACHE_PASSWORD", cfg.Password},
	}
	for _, field := range fields {
		value := os.Getenv(field.name)
		if strings.TrimSpace(value) == "" {
			continue
		}
		if field.name == "CACHE_TYPE" {
			if strings.EqualFold(strings.TrimSpace(value), field.saved) {
				continue
			}
		} else if strings.TrimSpace(value) == field.saved {
			continue
		}
		differing = append(differing, field.name)
	}
	if len(differing) != 0 {
		log.Printf("WARNING: saved cache connection takes precedence; ignored variables differ: %s", strings.Join(differing, ", "))
	}
}

func mergeCacheConfig(cfg config.CacheConfig) config.CacheConfig {
	defaults := config.DefaultCacheConfig()
	if strings.TrimSpace(cfg.Type) == "" {
		cfg.Type = defaults.Type
	}
	if strings.TrimSpace(cfg.Host) == "" {
		cfg.Host = defaults.Host
	}
	if cfg.Port <= 0 {
		cfg.Port = defaults.Port
	}
	if cfg.PoolSize <= 0 {
		cfg.PoolSize = defaults.PoolSize
	}
	if strings.TrimSpace(cfg.Timeout) == "" {
		cfg.Timeout = defaults.Timeout
	}
	if strings.TrimSpace(cfg.KeyPrefix) == "" {
		cfg.KeyPrefix = defaults.KeyPrefix
	}
	if cfg.ClusterNodes == nil {
		cfg.ClusterNodes = defaults.ClusterNodes
	}
	return cfg
}

func configuredTimeout(cfg config.CacheConfig) time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(cfg.Timeout))
	if err != nil || d <= 0 {
		return 5 * time.Second
	}
	return d
}

func redisOptions(cfg config.CacheConfig) (*redis.UniversalOptions, error) {
	var opts *redis.Options
	if strings.TrimSpace(cfg.URL) != "" {
		u, err := url.Parse(strings.TrimSpace(cfg.URL))
		if err != nil {
			return nil, fmt.Errorf("parse cache URL: %w", err)
		}
		if u.Scheme != "redis" && u.Scheme != "rediss" && u.Scheme != "valkey" && u.Scheme != "valkeys" && u.Scheme != "unix" {
			return nil, fmt.Errorf("unsupported cache URL scheme %q", u.Scheme)
		}
		normalizedURL := strings.TrimSpace(cfg.URL)
		if u.Scheme == "unix" {
			socketPath := u.Path
			if socketPath == "" {
				socketPath = u.Host
			}
			if socketPath == "" || !path.IsAbs(socketPath) {
				return nil, errors.New("unix cache URL requires an absolute socket path")
			}
			db := 0
			if rawDB := u.Query().Get("db"); rawDB != "" {
				parsedDB, parseErr := strconv.Atoi(rawDB)
				if parseErr != nil || parsedDB < 0 {
					return nil, errors.New("unix cache URL has an invalid db option")
				}
				db = parsedDB
			}
			username, password := "", ""
			if u.User != nil {
				username = u.User.Username()
				password, _ = u.User.Password()
			}
			opts = &redis.Options{Network: "unix", Addr: socketPath, Username: username, Password: password, DB: db}
			dialer := &net.Dialer{Timeout: configuredTimeout(cfg)}
			opts.Dialer = func(ctx context.Context, _, address string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", address)
			}
		} else {
			switch u.Scheme {
			case "valkey":
				normalizedURL = "redis:" + strings.TrimPrefix(normalizedURL, "valkey:")
			case "valkeys":
				normalizedURL = "rediss:" + strings.TrimPrefix(normalizedURL, "valkeys:")
			}
			parsed, err := redis.ParseURL(normalizedURL)
			if err != nil {
				return nil, fmt.Errorf("parse cache URL: %w", err)
			}
			opts = parsed
		}
	} else {
		host := strings.TrimSpace(cfg.Host)
		if strings.HasPrefix(host, "unix://") {
			socketURL, err := url.Parse(host)
			if err != nil || !path.IsAbs(socketURL.Path) {
				return nil, errors.New("cache Unix socket host must be an absolute path")
			}
			opts = &redis.Options{Network: "unix", Addr: socketURL.Path, Username: cfg.User, Password: cfg.Password, DB: max(cfg.DB, 0)}
			dialer := &net.Dialer{Timeout: configuredTimeout(cfg)}
			opts.Dialer = func(ctx context.Context, _, address string) (net.Conn, error) {
				return dialer.DialContext(ctx, "unix", address)
			}
		} else {
			if host == "" {
				host = "localhost"
			}
			port := cfg.Port
			if port <= 0 || port > 65535 {
				port = 6379
			}
			opts = &redis.Options{Addr: net.JoinHostPort(host, strconv.Itoa(port)), Username: cfg.User, Password: cfg.Password, DB: max(cfg.DB, 0)}
		}
	}
	if cfg.PoolSize > 0 {
		opts.PoolSize = cfg.PoolSize
	}
	connectionTimeout := configuredTimeout(cfg)
	opts.DialTimeout = connectionTimeout
	opts.ReadTimeout = connectionTimeout
	opts.WriteTimeout = connectionTimeout
	tlsConfig, err := cacheTLSConfig(cfg, opts)
	if err != nil {
		return nil, err
	}
	if len(cfg.ClusterNodes) > 0 {
		if cfg.Type != "redis" && cfg.Type != "valkey" {
			return nil, errors.New("cache cluster nodes require Redis or Valkey")
		}
		return &redis.UniversalOptions{Addrs: cfg.ClusterNodes, Username: opts.Username, Password: opts.Password, DB: opts.DB, PoolSize: opts.PoolSize, DialTimeout: opts.DialTimeout, ReadTimeout: opts.ReadTimeout, WriteTimeout: opts.WriteTimeout, TLSConfig: tlsConfig, Dialer: opts.Dialer}, nil
	}
	return &redis.UniversalOptions{Addrs: []string{opts.Addr}, Username: opts.Username, Password: opts.Password, DB: opts.DB, PoolSize: opts.PoolSize, DialTimeout: opts.DialTimeout, ReadTimeout: opts.ReadTimeout, WriteTimeout: opts.WriteTimeout, TLSConfig: tlsConfig, Dialer: opts.Dialer}, nil
}

func cacheTLSConfig(cfg config.CacheConfig, options *redis.Options) (*tls.Config, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.TLS.Mode))
	if mode == "" {
		switch {
		case cfg.TLS.CA != "":
			mode = "verify-full"
		case cfg.TLS.Cert != "" || cfg.TLS.Key != "":
			mode = "require"
		case options.TLSConfig != nil:
			mode = "require"
		default:
			mode = "off"
		}
	}
	if mode == "off" && (cfg.TLS.CA != "" || cfg.TLS.Cert != "" || cfg.TLS.Key != "") {
		return nil, errors.New("cache TLS files cannot be used with db.cache.tls.mode off")
	}
	if (cfg.TLS.Cert == "") != (cfg.TLS.Key == "") {
		return nil, errors.New("db.cache.tls.cert and db.cache.tls.key must be set together")
	}
	if mode == "off" {
		return nil, nil
	}
	if mode != "require" && mode != "verify-ca" && mode != "verify-full" {
		return nil, fmt.Errorf("unsupported db.cache.tls.mode %q", mode)
	}
	result := &tls.Config{MinVersion: tls.VersionTLS12}
	if mode == "require" || mode == "verify-ca" {
		result.InsecureSkipVerify = true //nolint:gosec // verify-ca installs its own chain-only verifier below.
	}
	if cfg.TLS.CA != "" {
		pem, err := os.ReadFile(cfg.TLS.CA)
		if err != nil {
			return nil, fmt.Errorf("read db.cache.tls.ca: %w", err)
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("db.cache.tls.ca contains no valid certificates")
		}
		result.RootCAs = roots
	}
	if cfg.TLS.Cert != "" {
		certificate, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
		if err != nil {
			return nil, fmt.Errorf("load db.cache.tls client certificate: %w", err)
		}
		result.Certificates = []tls.Certificate{certificate}
	}
	if mode == "verify-ca" {
		result.VerifyConnection = func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) == 0 {
				return errors.New("cache server did not provide a certificate")
			}
			intermediates := x509.NewCertPool()
			for _, certificate := range state.PeerCertificates[1:] {
				intermediates.AddCert(certificate)
			}
			_, err := state.PeerCertificates[0].Verify(x509.VerifyOptions{Roots: result.RootCAs, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})
			return err
		}
	}
	return result, nil
}

func (cm *CacheManager) IsEnabled() bool {
	return cm != nil && (cm.backend == "memory" || ((cm.backend == "redis" || cm.backend == "valkey") && cm.client != nil))
}

// IsConfiguredNone reports that cache use was deliberately disabled.
func (cm *CacheManager) IsConfiguredNone() bool {
	return cm != nil && cm.backend == "none"
}

// IsDistributed reports whether Redis or Valkey is active as a shared cache.
func (cm *CacheManager) IsDistributed() bool {
	return cm != nil && (cm.backend == "redis" || cm.backend == "valkey") && cm.client != nil
}

// IsRateLimitFallbackActive reports that the configured shared cache failed
// and rate limits are being enforced by local counters.
func (cm *CacheManager) IsRateLimitFallbackActive() bool {
	return cm != nil && (cm.backend == "redis" || cm.backend == "valkey") && cm.degraded.Load()
}

// MarkCacheDegraded records a failed operation against the shared backend.
func (cm *CacheManager) MarkCacheDegraded() {
	if cm != nil {
		cm.degraded.Store(true)
	}
}

// MarkCacheHealthy clears a prior operation failure after a successful request.
func (cm *CacheManager) MarkCacheHealthy() {
	if cm != nil {
		cm.degraded.Store(false)
	}
}

// SlidingWindow records one event in a shared sorted-set window and returns
// the number of events and time until the oldest event leaves the window.
func (cm *CacheManager) SlidingWindow(key string, window time.Duration) (int64, time.Duration, error) {
	if !cm.IsDistributed() {
		return 0, 0, errors.New("distributed cache not enabled")
	}
	if window <= 0 {
		return 0, 0, errors.New("sliding window must be positive")
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, 0, fmt.Errorf("generate cache event id: %w", err)
	}
	now := time.Now()
	nowMillis := now.UnixMilli()
	script := redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
redis.call('ZADD', KEYS[1], ARGV[2], ARGV[3])
redis.call('PEXPIRE', KEYS[1], ARGV[4])
local count = redis.call('ZCARD', KEYS[1])
local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
return {count, oldest[2]}
`)
	ctx, cancel := context.WithTimeout(cm.ctx, configuredTimeout(config.CacheConfig{Timeout: "1s"}))
	defer cancel()
	result, err := script.Run(ctx, cm.client, []string{cm.cacheKey(key)}, nowMillis-window.Milliseconds(), nowMillis, strconv.FormatInt(nowMillis, 10)+":"+hex.EncodeToString(nonce[:]), window.Milliseconds()).Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(result) != 2 {
		return 0, 0, errors.New("invalid sliding window cache response")
	}
	count, err := redisInt64(result[0])
	if err != nil {
		return 0, 0, err
	}
	oldestMillis, err := redisInt64(result[1])
	if err != nil {
		return 0, 0, err
	}
	retryAfter := time.Duration(oldestMillis+window.Milliseconds()-nowMillis) * time.Millisecond
	return count, max(retryAfter, 0), nil
}

// SlidingWindowCount returns the current count without recording a request.
func (cm *CacheManager) SlidingWindowCount(key string, window time.Duration) (int64, time.Duration, error) {
	if !cm.IsDistributed() {
		return 0, 0, errors.New("distributed cache not enabled")
	}
	if window <= 0 {
		return 0, 0, errors.New("sliding window must be positive")
	}
	now := time.Now()
	nowMillis := now.UnixMilli()
	script := redis.NewScript(`
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', ARGV[1])
local count = redis.call('ZCARD', KEYS[1])
local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
if count == 0 then return {0, 0} end
return {count, oldest[2]}
`)
	ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
	defer cancel()
	result, err := script.Run(ctx, cm.client, []string{cm.cacheKey(key)}, nowMillis-window.Milliseconds()).Slice()
	if err != nil {
		return 0, 0, err
	}
	if len(result) != 2 {
		return 0, 0, errors.New("invalid sliding window cache response")
	}
	count, err := redisInt64(result[0])
	if err != nil {
		return 0, 0, err
	}
	oldestMillis, err := redisInt64(result[1])
	if err != nil {
		return 0, 0, err
	}
	retryAfter := time.Duration(oldestMillis+window.Milliseconds()-nowMillis) * time.Millisecond
	return count, max(retryAfter, 0), nil
}

func redisInt64(value interface{}) (int64, error) {
	switch number := value.(type) {
	case int64:
		return number, nil
	case string:
		return strconv.ParseInt(number, 10, 64)
	case []byte:
		return strconv.ParseInt(string(number), 10, 64)
	default:
		return 0, fmt.Errorf("unexpected sliding window cache value %T", value)
	}
}

// BackendType reports the active backend, including "none" or "unavailable".
func (cm *CacheManager) BackendType() string {
	if cm == nil {
		return "unavailable"
	}
	return cm.backend
}

func (cm *CacheManager) cacheKey(key string) string { return cm.prefix + key }

const (
	databaseChangeStreamTimeout = 5 * time.Second
	databaseChangeMaxBlock      = 4 * time.Second
	databaseChangeMaxPayload    = 8 << 20
	databaseChangeMaxCount      = 1000
)

// DatabaseChangeEvent is the durable replication envelope carried in a Valkey
// or Redis Stream. EventID must be stable across publication retries so each
// consumer can deduplicate events before applying them.
type DatabaseChangeEvent struct {
	EventID        string          `json:"event_id"`
	CommitSequence int64           `json:"primary_commit_seq"`
	OriginNode     string          `json:"origin_node_id"`
	Database       string          `json:"database"`
	Table          string          `json:"table"`
	Operation      string          `json:"operation"`
	PrimaryKey     string          `json:"primary_key"`
	OccurredAt     time.Time       `json:"occurred_at"`
	Payload        json.RawMessage `json:"payload"`
	MessageID      string          `json:"-"`
}

// EnsureDatabaseChangeConsumerGroup creates a durable consumer group at the
// beginning of the stream. A node should use one stable group and consumer
// name so its pending deliveries can be recovered after a restart.
func (cm *CacheManager) EnsureDatabaseChangeConsumerGroup(ctx context.Context, stream, group string) error {
	return cm.ensureDatabaseChangeConsumerGroup(ctx, stream, group, "0")
}

// EnsureDatabaseChangeConsumerGroupFromLatest creates a new durable group at
// the current stream tail. Existing groups keep their stored cursor.
func (cm *CacheManager) EnsureDatabaseChangeConsumerGroupFromLatest(ctx context.Context, stream, group string) error {
	return cm.ensureDatabaseChangeConsumerGroup(ctx, stream, group, "$")
}

func (cm *CacheManager) ensureDatabaseChangeConsumerGroup(ctx context.Context, stream, group, start string) error {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return err
	}
	if err := validateDatabaseStreamName(stream); err != nil {
		return fmt.Errorf("invalid database change stream: %w", err)
	}
	if err := validateDatabaseStreamName(group); err != nil {
		return fmt.Errorf("invalid database change group: %w", err)
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	err := cm.client.XGroupCreateMkStream(ctx, cm.cacheKey(stream), group, strings.TrimSpace(start)).Err()
	if err != nil && !strings.Contains(strings.ToUpper(err.Error()), "BUSYGROUP") {
		cm.MarkCacheDegraded()
		return fmt.Errorf("create database change consumer group: %w", err)
	}
	cm.MarkCacheHealthy()
	return nil
}

// PublishDatabaseChange appends one event and returns its Redis Stream message
// ID. Duplicate publication is safe only when consumers deduplicate by EventID.
func (cm *CacheManager) PublishDatabaseChange(ctx context.Context, stream string, event DatabaseChangeEvent) (string, error) {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return "", err
	}
	if err := validateDatabaseStreamName(stream); err != nil {
		return "", fmt.Errorf("invalid database change stream: %w", err)
	}
	if err := validateDatabaseChangeEvent(event); err != nil {
		return "", err
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	messageID, err := cm.client.XAdd(ctx, &redis.XAddArgs{
		Stream: cm.cacheKey(stream),
		Values: map[string]interface{}{
			"event_id":           event.EventID,
			"primary_commit_seq": event.CommitSequence,
			"origin_node_id":     event.OriginNode,
			"database":           event.Database,
			"table":              event.Table,
			"operation":          strings.ToLower(event.Operation),
			"primary_key":        event.PrimaryKey,
			"occurred_at":        event.OccurredAt.UTC().Format(time.RFC3339Nano),
			"payload":            string(event.Payload),
		},
	}).Result()
	if err != nil {
		cm.MarkCacheDegraded()
		return "", fmt.Errorf("publish database change: %w", err)
	}
	cm.MarkCacheHealthy()
	return messageID, nil
}

// ReadDatabaseChanges reads new entries for one consumer. The caller must
// commit each database change before acknowledging its MessageID.
func (cm *CacheManager) ReadDatabaseChanges(ctx context.Context, stream, group, consumer string, count int64, block time.Duration) ([]DatabaseChangeEvent, error) {
	return cm.readDatabaseChanges(ctx, stream, group, consumer, count, block, ">")
}

// ReadPendingDatabaseChanges claims unacknowledged entries from prior consumers.
func (cm *CacheManager) ReadPendingDatabaseChanges(ctx context.Context, stream, group, consumer string, count int64) ([]DatabaseChangeEvent, error) {
	return cm.readDatabaseChanges(ctx, stream, group, consumer, count, 0, "0")
}

func (cm *CacheManager) readDatabaseChanges(ctx context.Context, stream, group, consumer string, count int64, block time.Duration, cursor string) ([]DatabaseChangeEvent, error) {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return nil, err
	}
	for label, value := range map[string]string{"stream": stream, "group": group, "consumer": consumer} {
		if err := validateDatabaseStreamName(value); err != nil {
			return nil, fmt.Errorf("invalid database change %s: %w", label, err)
		}
	}
	if count <= 0 {
		count = 100
	}
	if count > databaseChangeMaxCount {
		count = databaseChangeMaxCount
	}
	if block > databaseChangeMaxBlock {
		block = databaseChangeMaxBlock
	}
	if block <= 0 {
		block = -1
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	var messages []redis.XMessage
	var err error
	if cursor == "0" {
		messages, err = cm.claimPendingDatabaseChanges(ctx, cm.cacheKey(stream), group, consumer, count)
		if err != nil {
			cm.MarkCacheDegraded()
			return nil, fmt.Errorf("claim pending database changes: %w", err)
		}
		if len(messages) == 0 {
			return []DatabaseChangeEvent{}, nil
		}
	} else {
		streams, readErr := cm.client.XReadGroup(ctx, &redis.XReadGroupArgs{
			Group: group, Consumer: consumer, Streams: []string{cm.cacheKey(stream), cursor},
			Count: count, Block: block,
		}).Result()
		if readErr != nil {
			if errors.Is(readErr, redis.Nil) {
				return []DatabaseChangeEvent{}, nil
			}
			cm.MarkCacheDegraded()
			return nil, fmt.Errorf("read database change stream: %w", readErr)
		}
		for _, item := range streams {
			messages = append(messages, item.Messages...)
		}
	}
	var events []DatabaseChangeEvent
	for _, message := range messages {
		event, err := decodeDatabaseChangeEvent(message)
		if err != nil {
			cm.MarkCacheDegraded()
			return nil, err
		}
		event.MessageID = message.ID
		events = append(events, event)
	}
	cm.MarkCacheHealthy()
	return events, nil
}

func (cm *CacheManager) claimPendingDatabaseChanges(ctx context.Context, stream, group, consumer string, count int64) ([]redis.XMessage, error) {
	messages, _, err := cm.client.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: stream, Group: group, Consumer: consumer, MinIdle: 0,
		Start: "0-0", Count: count,
	}).Result()
	if err == nil {
		return messages, nil
	}
	if !strings.Contains(strings.ToLower(err.Error()), "unknown command") && !strings.Contains(strings.ToLower(err.Error()), "unsupported") {
		return nil, err
	}
	pending, pendingErr := cm.client.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: stream, Group: group, Start: "-", End: "+", Count: count,
	}).Result()
	if pendingErr != nil {
		return nil, pendingErr
	}
	if len(pending) == 0 {
		return []redis.XMessage{}, nil
	}
	ids := make([]string, 0, len(pending))
	for _, item := range pending {
		ids = append(ids, item.ID)
	}
	return cm.client.XClaim(ctx, &redis.XClaimArgs{
		Stream: stream, Group: group, Consumer: consumer, MinIdle: 0, Messages: ids,
	}).Result()
}

// AcknowledgeDatabaseChanges removes committed messages from this consumer's
// pending-entry list. Call only after the local database transaction commits.
func (cm *CacheManager) AcknowledgeDatabaseChanges(ctx context.Context, stream, group string, messageIDs ...string) error {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return err
	}
	if err := validateDatabaseStreamName(stream); err != nil {
		return fmt.Errorf("invalid database change stream: %w", err)
	}
	if err := validateDatabaseStreamName(group); err != nil {
		return fmt.Errorf("invalid database change group: %w", err)
	}
	if len(messageIDs) == 0 || len(messageIDs) > databaseChangeMaxCount {
		return errors.New("database change acknowledgement requires 1 to 1000 message IDs")
	}
	for _, messageID := range messageIDs {
		if !validRedisStreamID(messageID) {
			return fmt.Errorf("invalid database change message ID %q", messageID)
		}
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	if err := cm.client.XAck(ctx, cm.cacheKey(stream), group, messageIDs...).Err(); err != nil {
		cm.MarkCacheDegraded()
		return fmt.Errorf("acknowledge database changes: %w", err)
	}
	cm.MarkCacheHealthy()
	return nil
}

// AcquireDatabasePublisherLease acquires the one publisher lease for a shared primary.
func (cm *CacheManager) AcquireDatabasePublisherLease(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return false, err
	}
	if err := validateDatabaseStreamName(key); err != nil {
		return false, fmt.Errorf("invalid database publisher lease key: %w", err)
	}
	if err := validateDatabaseStreamName(owner); err != nil {
		return false, fmt.Errorf("invalid database publisher lease owner: %w", err)
	}
	if ttl <= 0 {
		return false, errors.New("database publisher lease duration must be positive")
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	acquired, err := cm.client.SetNX(ctx, cm.cacheKey(key), owner, ttl).Result()
	if err != nil {
		cm.MarkCacheDegraded()
		return false, fmt.Errorf("acquire database publisher lease: %w", err)
	}
	cm.MarkCacheHealthy()
	return acquired, nil
}

// RenewDatabasePublisherLease extends a lease only while this process owns it.
func (cm *CacheManager) RenewDatabasePublisherLease(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	return cm.databasePublisherLeaseAction(ctx, key, owner, ttl, `if redis.call('get', KEYS[1]) == ARGV[1] then return redis.call('pexpire', KEYS[1], ARGV[2]) else return 0 end`, false)
}

// ReleaseDatabasePublisherLease releases a lease only while this process owns it.
func (cm *CacheManager) ReleaseDatabasePublisherLease(ctx context.Context, key, owner string) error {
	_, err := cm.databasePublisherLeaseAction(ctx, key, owner, 0, `if redis.call('get', KEYS[1]) == ARGV[1] then return redis.call('del', KEYS[1]) else return 0 end`, true)
	return err
}

func (cm *CacheManager) databasePublisherLeaseAction(ctx context.Context, key, owner string, ttl time.Duration, script string, release bool) (bool, error) {
	if err := cm.requireDatabaseChangeStream(); err != nil {
		return false, err
	}
	if err := validateDatabaseStreamName(key); err != nil {
		return false, fmt.Errorf("invalid database publisher lease key: %w", err)
	}
	if err := validateDatabaseStreamName(owner); err != nil {
		return false, fmt.Errorf("invalid database publisher lease owner: %w", err)
	}
	if !release && ttl <= 0 {
		return false, errors.New("database publisher lease duration must be positive")
	}
	ctx, cancel := cm.databaseChangeContext(ctx)
	defer cancel()
	args := []interface{}{owner}
	if !release {
		args = append(args, ttl.Milliseconds())
	}
	result, err := cm.client.Eval(ctx, script, []string{cm.cacheKey(key)}, args...).Int()
	if err != nil {
		cm.MarkCacheDegraded()
		return false, fmt.Errorf("update database publisher lease: %w", err)
	}
	cm.MarkCacheHealthy()
	return result == 1, nil
}

func (cm *CacheManager) requireDatabaseChangeStream() error {
	if !cm.IsDistributed() {
		return errors.New("database change streams require a distributed Valkey or Redis cache")
	}
	return nil
}

func (cm *CacheManager) databaseChangeContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = cm.ctx
	}
	return context.WithTimeout(ctx, databaseChangeStreamTimeout)
}

func validateDatabaseStreamName(value string) error {
	if len(value) == 0 || len(value) > 128 {
		return errors.New("name must contain 1 to 128 characters")
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && !strings.ContainsRune("._:-", char) {
			return errors.New("name contains an unsupported character")
		}
	}
	return nil
}

func validateDatabaseChangeEvent(event DatabaseChangeEvent) error {
	for label, value := range map[string]string{
		"event ID": event.EventID, "origin node ID": event.OriginNode,
		"database": event.Database, "table": event.Table,
	} {
		if err := validateDatabaseStreamName(value); err != nil {
			return fmt.Errorf("invalid database change %s: %w", label, err)
		}
	}
	var primaryKey map[string]json.RawMessage
	if err := json.Unmarshal([]byte(event.PrimaryKey), &primaryKey); err != nil || len(primaryKey) == 0 {
		return errors.New("invalid database change primary key: expected a non-empty JSON object")
	}
	operation := strings.ToLower(event.Operation)
	if operation != "insert" && operation != "update" && operation != "delete" {
		return fmt.Errorf("invalid database change operation %q", event.Operation)
	}
	if event.OccurredAt.IsZero() {
		return errors.New("database change timestamp is required")
	}
	if event.CommitSequence <= 0 {
		return errors.New("database change commit sequence must be positive")
	}
	if event.Database != "server" && event.Database != "users" {
		return fmt.Errorf("invalid database change database %q", event.Database)
	}
	if len(event.Payload) == 0 || len(event.Payload) > databaseChangeMaxPayload || !json.Valid(event.Payload) {
		return errors.New("database change payload must be valid JSON no larger than 8 MiB")
	}
	return nil
}

func decodeDatabaseChangeEvent(message redis.XMessage) (DatabaseChangeEvent, error) {
	field := func(name string) (string, error) {
		value, ok := message.Values[name]
		if !ok {
			return "", fmt.Errorf("database change message %s is missing %s", message.ID, name)
		}
		switch typed := value.(type) {
		case string:
			return typed, nil
		case []byte:
			return string(typed), nil
		default:
			return "", fmt.Errorf("database change message %s has an invalid %s field", message.ID, name)
		}
	}
	var event DatabaseChangeEvent
	var err error
	commitSequence, err := field("primary_commit_seq")
	if err != nil {
		return event, err
	}
	if event.CommitSequence, err = strconv.ParseInt(commitSequence, 10, 64); err != nil {
		return event, fmt.Errorf("database change message %s has an invalid commit sequence", message.ID)
	}
	if event.EventID, err = field("event_id"); err != nil {
		return event, err
	}
	if event.OriginNode, err = field("origin_node_id"); err != nil {
		return event, err
	}
	if event.Database, err = field("database"); err != nil {
		return event, err
	}
	if event.Table, err = field("table"); err != nil {
		return event, err
	}
	if event.Operation, err = field("operation"); err != nil {
		return event, err
	}
	if event.PrimaryKey, err = field("primary_key"); err != nil {
		return event, err
	}
	occurredAt, err := field("occurred_at")
	if err != nil {
		return event, err
	}
	if event.OccurredAt, err = time.Parse(time.RFC3339Nano, occurredAt); err != nil {
		return event, fmt.Errorf("database change message %s has an invalid timestamp", message.ID)
	}
	payload, err := field("payload")
	if err != nil {
		return event, err
	}
	event.Payload = json.RawMessage(payload)
	if err := validateDatabaseChangeEvent(event); err != nil {
		return event, fmt.Errorf("invalid database change message %s: %w", message.ID, err)
	}
	return event, nil
}

func validRedisStreamID(value string) bool {
	parts := strings.Split(value, "-")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	for _, part := range parts {
		for _, char := range part {
			if char < '0' || char > '9' {
				return false
			}
		}
	}
	return true
}

func (cm *CacheManager) GetCachedValue(key string) (string, error) {
	if !cm.IsEnabled() {
		return "", errors.New("cache not enabled")
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.Get(ctx, cm.cacheKey(key)).Result()
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	entry, ok := cm.entries[cm.cacheKey(key)]
	if !ok {
		return "", redis.Nil
	}
	if !entry.expiresAt.IsZero() && !time.Now().Before(entry.expiresAt) {
		delete(cm.entries, cm.cacheKey(key))
		return "", redis.Nil
	}
	return entry.value, nil
}

// TakeCachedValue atomically retrieves and removes one cached value.
func (cm *CacheManager) TakeCachedValue(key string) (string, error) {
	if !cm.IsEnabled() {
		return "", errors.New("cache not enabled")
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return redis.NewScript(`
			local value = redis.call('GET', KEYS[1])
			if value then redis.call('DEL', KEYS[1]) end
			return value
		`).Run(ctx, cm.client, []string{cm.cacheKey(key)}).Text()
	}
	cacheKey := cm.cacheKey(key)
	cm.mu.Lock()
	defer cm.mu.Unlock()
	entry, ok := cm.entries[cacheKey]
	if !ok {
		return "", redis.Nil
	}
	delete(cm.entries, cacheKey)
	if !entry.expiresAt.IsZero() && !time.Now().Before(entry.expiresAt) {
		return "", redis.Nil
	}
	return entry.value, nil
}

func (cm *CacheManager) SetCachedValue(key, value string, ttl time.Duration) error {
	if !cm.IsEnabled() {
		return nil
	}
	if ttl <= 0 {
		ttl = cm.ttl
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.Set(ctx, cm.cacheKey(key), value, ttl).Err()
	}
	expiresAt := time.Time{}
	if ttl > 0 {
		expiresAt = time.Now().Add(ttl)
	}
	cm.mu.Lock()
	cm.entries[cm.cacheKey(key)] = memoryCacheEntry{value: value, expiresAt: expiresAt}
	cm.mu.Unlock()
	return nil
}

// SetCachedValueIfAbsent atomically stores a value only when its key is absent.
func (cm *CacheManager) SetCachedValueIfAbsent(key, value string, ttl time.Duration) (bool, error) {
	if !cm.IsEnabled() {
		return false, errors.New("cache not enabled")
	}
	if ttl <= 0 {
		return false, errors.New("cache ttl must be positive")
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.SetNX(ctx, cm.cacheKey(key), value, ttl).Result()
	}
	cacheKey := cm.cacheKey(key)
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if entry, exists := cm.entries[cacheKey]; exists {
		if entry.expiresAt.IsZero() || time.Now().Before(entry.expiresAt) {
			return false, nil
		}
		delete(cm.entries, cacheKey)
	}
	cm.entries[cacheKey] = memoryCacheEntry{value: value, expiresAt: time.Now().Add(ttl)}
	return true, nil
}

func (cm *CacheManager) DeleteCachedValue(key string) error {
	if !cm.IsEnabled() {
		return nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.Del(ctx, cm.cacheKey(key)).Err()
	}
	cm.mu.Lock()
	delete(cm.entries, cm.cacheKey(key))
	cm.mu.Unlock()
	return nil
}

func (cm *CacheManager) DeletePattern(pattern string) error {
	if !cm.IsEnabled() {
		return nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, 5*time.Second)
		defer cancel()
		iter := cm.client.Scan(ctx, 0, cm.cacheKey(pattern), 0).Iterator()
		for iter.Next(ctx) {
			if err := cm.client.Del(ctx, iter.Val()).Err(); err != nil {
				return err
			}
		}
		return iter.Err()
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	for key := range cm.entries {
		match, err := path.Match(cm.cacheKey(pattern), key)
		if err != nil {
			return err
		}
		if match {
			delete(cm.entries, key)
		}
	}
	return nil
}

func (cm *CacheManager) Exists(key string) (bool, error) {
	if !cm.IsEnabled() {
		return false, nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		n, err := cm.client.Exists(ctx, cm.cacheKey(key)).Result()
		return n > 0, err
	}
	_, err := cm.GetCachedValue(key)
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	return err == nil, err
}

func (cm *CacheManager) TTL(key string) (time.Duration, error) {
	if !cm.IsEnabled() {
		return 0, errors.New("cache not enabled")
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.TTL(ctx, cm.cacheKey(key)).Result()
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	entry, ok := cm.entries[cm.cacheKey(key)]
	if !ok {
		return -2 * time.Second, nil
	}
	if entry.expiresAt.IsZero() {
		return -time.Second, nil
	}
	remaining := time.Until(entry.expiresAt)
	if remaining <= 0 {
		delete(cm.entries, cm.cacheKey(key))
		return -2 * time.Second, nil
	}
	return remaining, nil
}

func (cm *CacheManager) Increment(key string) (int64, error) {
	if !cm.IsEnabled() {
		return 0, errors.New("cache not enabled")
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		value, err := cm.client.Incr(ctx, cm.cacheKey(key)).Result()
		if err == nil && value == 1 {
			err = cm.client.Expire(ctx, cm.cacheKey(key), cm.ttl).Err()
		}
		return value, err
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cacheKey := cm.cacheKey(key)
	entry := cm.entries[cacheKey]
	if !entry.expiresAt.IsZero() && time.Now().After(entry.expiresAt) {
		entry = memoryCacheEntry{}
	}
	var value int64
	if entry.value != "" {
		parsed, err := strconv.ParseInt(entry.value, 10, 64)
		if err != nil {
			return 0, errors.New("cache value is not an integer")
		}
		value = parsed
	}
	value++
	if entry.expiresAt.IsZero() {
		entry.expiresAt = time.Now().Add(cm.ttl)
	}
	entry.value = strconv.FormatInt(value, 10)
	cm.entries[cacheKey] = entry
	return value, nil
}

func (cm *CacheManager) Expire(key string, ttl time.Duration) error {
	if !cm.IsEnabled() {
		return nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
		defer cancel()
		return cm.client.Expire(ctx, cm.cacheKey(key), ttl).Err()
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cacheKey := cm.cacheKey(key)
	entry, ok := cm.entries[cacheKey]
	if !ok {
		return nil
	}
	if ttl <= 0 {
		delete(cm.entries, cacheKey)
		return nil
	}
	entry.expiresAt = time.Now().Add(ttl)
	cm.entries[cacheKey] = entry
	return nil
}

func (cm *CacheManager) Flush() error {
	if !cm.IsEnabled() {
		return nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, 5*time.Second)
		defer cancel()
		if cm.prefix != "" {
			return cm.DeletePattern("*")
		}
		return cm.client.FlushDB(ctx).Err()
	}
	cm.mu.Lock()
	clear(cm.entries)
	cm.mu.Unlock()
	return nil
}

func (cm *CacheManager) GetStats() (map[string]string, error) {
	if !cm.IsEnabled() {
		return map[string]string{"status": "disabled"}, nil
	}
	if cm.client != nil {
		ctx, cancel := context.WithTimeout(cm.ctx, 2*time.Second)
		defer cancel()
		info, err := cm.client.Info(ctx, "stats").Result()
		if err != nil {
			return nil, err
		}
		return map[string]string{"status": "enabled", "type": cm.backend, "info": info}, nil
	}
	cm.mu.Lock()
	cm.deleteExpiredLocked(time.Now())
	size := len(cm.entries)
	cm.mu.Unlock()
	return map[string]string{"status": "enabled", "type": "memory", "entries": strconv.Itoa(size)}, nil
}

func (cm *CacheManager) deleteExpiredLocked(now time.Time) {
	for key, entry := range cm.entries {
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			delete(cm.entries, key)
		}
	}
}

func (cm *CacheManager) Close() error {
	if cm == nil {
		return nil
	}
	if cm.client != nil {
		return cm.client.Close()
	}
	return nil
}

func (cm *CacheManager) IsCacheHealthy() bool {
	if cm == nil {
		return false
	}
	if cm.backend == "memory" || cm.backend == "none" {
		return true
	}
	if cm.degraded.Load() || cm.Ping() != nil {
		return false
	}
	return true
}

// HealthProbe verifies that the configured backend can write, read and delete
// a short-lived probe value within the health-check deadline.
func (cm *CacheManager) HealthProbe() error {
	if cm == nil {
		return errors.New("cache manager is unavailable")
	}
	if cm.backend == "none" {
		return nil
	}
	ctx, cancel := context.WithTimeout(cm.ctx, time.Second)
	defer cancel()
	key := cm.cacheKey("healthz:probe")
	const expected = "wthr-health-probe"
	if cm.client != nil {
		if err := cm.client.Set(ctx, key, expected, time.Second).Err(); err != nil {
			return err
		}
		value, err := cm.client.Get(ctx, key).Result()
		cleanupErr := cm.client.Del(ctx, key).Err()
		if err != nil {
			return err
		}
		if cleanupErr != nil {
			return cleanupErr
		}
		if value != expected {
			return errors.New("cache health probe value mismatch")
		}
		return nil
	}
	if cm.backend != "memory" {
		return errors.New("cache client is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cm.mu.Lock()
	cm.entries[key] = memoryCacheEntry{value: expected, expiresAt: time.Now().Add(time.Second)}
	entry, found := cm.entries[key]
	delete(cm.entries, key)
	cm.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if !found || entry.value != expected {
		return errors.New("cache health probe value mismatch")
	}
	return nil
}

func (cm *CacheManager) Ping() error {
	if !cm.IsEnabled() {
		return errors.New("cache not enabled")
	}
	if cm.client == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(cm.ctx, 2*time.Second)
	defer cancel()
	return cm.client.Ping(ctx).Err()
}
