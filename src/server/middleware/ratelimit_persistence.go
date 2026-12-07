package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

func rateLimitIdentifierHash(identifier string) string {
	sum := sha256.Sum256([]byte(identifier))
	return hex.EncodeToString(sum[:])
}

func loadRateLimitCounters(store *database.Store) error {
	if store == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reader, err := store.Read(ctx)
	if err != nil {
		return fmt.Errorf("open rate-limit counter read session: %w", err)
	}
	defer func() { _ = reader.Close() }()
	columnNames := map[string]bool{"key": true}
	if store.IsSQLite() {
		columns, err := reader.QueryContext(ctx, `PRAGMA table_info(rate_limits)`)
		if err != nil {
			return fmt.Errorf("read rate-limit schema: %w", err)
		}
		columnNames = make(map[string]bool)
		for columns.Next() {
			var cid, notNull, primaryKey int
			var name, kind string
			var defaultValue interface{}
			if err := columns.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
				_ = columns.Close()
				return fmt.Errorf("scan rate-limit schema: %w", err)
			}
			columnNames[name] = true
		}
		if err := columns.Err(); err != nil {
			_ = columns.Close()
			return fmt.Errorf("iterate rate-limit schema: %w", err)
		}
		if err := columns.Close(); err != nil {
			return fmt.Errorf("close rate-limit schema: %w", err)
		}
	}
	legacy := columnNames["identifier"] && columnNames["endpoint"]
	rateLimitStateStore.Lock()
	rateLimitStateStore.legacySchema = legacy
	rateLimitStateStore.Unlock()

	rows, err := reader.QueryContext(ctx, `SELECT key, count, prev_count, window_start FROM rate_limits`)
	if err != nil {
		return fmt.Errorf("read rate-limit counters: %w", err)
	}
	defer func() { _ = rows.Close() }()

	now := time.Now()
	buckets := resolveRateLimitBuckets()
	loaded := make(map[string]slidingWindowCounter)
	overflow := false
	for rows.Next() {
		var key string
		var count, previous int64
		var storedWindow interface{}
		if err := rows.Scan(&key, &count, &previous, &storedWindow); err != nil {
			return fmt.Errorf("scan rate-limit counter: %w", err)
		}
		if strings.HasPrefix(key, "legacy:") || count < 1 {
			continue
		}
		endpoint, identifier, found := strings.Cut(key, ":")
		if !found {
			continue
		}
		nameValue, err := strconv.Atoi(endpoint)
		if err != nil || nameValue < int(rateLimitGlobal) || nameValue > int(rateLimitFileUpload) {
			continue
		}
		name := rateLimiterName(nameValue)
		_, window := buckets.bucket(name)
		if window <= 0 {
			continue
		}
		started, ok := parseRateLimitWindowStart(storedWindow)
		if !ok {
			continue
		}
		currentStart := now.Truncate(window)
		state := slidingWindowCounter{windowFrom: currentStart}
		switch {
		case started.Equal(currentStart):
			state.current = count
			state.previous = previous
		case started.Equal(currentStart.Add(-window)):
			state.previous = count
		default:
			continue
		}
		stateKey := endpoint + ":" + identifier
		if _, exists := loaded[stateKey]; !exists && len(loaded) >= 100000 {
			overflow = true
			continue
		}
		loaded[stateKey] = state
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate rate-limit counters: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close rate-limit counters: %w", err)
	}
	if err := reader.Close(); err != nil {
		return fmt.Errorf("close rate-limit counter read session: %w", err)
	}
	slidingCounters.Lock()
	slidingCounters.counters = make(map[string]slidingWindowCounter, len(loaded))
	for key, state := range loaded {
		slidingCounters.counters[key] = state
	}
	slidingCounters.Unlock()
	rateLimitStateStore.Lock()
	rateLimitStateStore.overflow = overflow
	rateLimitStateStore.Unlock()
	return nil
}

func parseRateLimitWindowStart(value interface{}) (time.Time, bool) {
	switch stored := value.(type) {
	case int64:
		return time.Unix(stored, 0).UTC(), true
	case int:
		return time.Unix(int64(stored), 0).UTC(), true
	case time.Time:
		return stored.UTC(), true
	case string:
		return parseRateLimitWindowText(stored)
	case []byte:
		return parseRateLimitWindowText(string(stored))
	default:
		return time.Time{}, false
	}
}

func parseRateLimitWindowText(raw string) (time.Time, bool) {
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00"} {
		if parsed, err := time.ParseInLocation(layout, raw, time.UTC); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

func queueRateLimitCounterSnapshot(name rateLimiterName, identifier string, state slidingWindowCounter, _ time.Duration) {
	rateLimitStateStore.RLock()
	store, legacy := rateLimitStateStore.store, rateLimitStateStore.legacySchema
	rateLimitStateStore.RUnlock()
	if store == nil {
		return
	}
	endpoint := strconv.Itoa(int(name))
	key := endpoint + ":" + identifier
	windowStart := state.windowFrom.Unix()
	var query string
	var args []interface{}
	if legacy {
		query = `INSERT INTO rate_limits(key, count, prev_count, window_start, updated_at, identifier, endpoint)
			VALUES(?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET count = excluded.count, prev_count = excluded.prev_count,
			window_start = excluded.window_start, updated_at = excluded.updated_at`
		args = []interface{}{key, state.current, state.previous, windowStart, time.Now().Unix(), identifier, endpoint}
	} else {
		query = `INSERT INTO rate_limits(key, count, prev_count, window_start, updated_at) VALUES(?, ?, ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET count = excluded.count, prev_count = excluded.prev_count,
			window_start = excluded.window_start, updated_at = excluded.updated_at`
		args = []interface{}{key, state.current, state.previous, windowStart, time.Now().Unix()}
	}
	if err := database.QueueHotCounterUpdate(store, key, query, args...); err != nil {
		log.Printf("WARNING: failed to queue rate-limit counter update: %v", err)
	}
}

func setRateLimitCounterStore(store *database.Store) {
	rateLimitStateStore.Lock()
	rateLimitStateStore.store = store
	rateLimitStateStore.legacySchema = false
	rateLimitStateStore.overflow = false
	rateLimitStateStore.Unlock()
	if err := loadRateLimitCounters(store); err != nil {
		log.Printf("WARNING: failed to restore rate-limit counters: %v", err)
	}
}
