package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

type legacyRateLimitCounter struct {
	id         int64
	identifier string
	endpoint   string
	count      int64
	windowFrom time.Time
}

func migrateRateLimitSchema(db *sql.DB) error {
	columns, err := sqliteTableColumns(db, "rate_limits")
	if err != nil {
		return err
	}
	if columns["key"] {
		return nil
	}
	if !columns["id"] || !columns["identifier"] || !columns["endpoint"] || !columns["count"] || !columns["window_start"] {
		return fmt.Errorf("rate_limits has an unsupported schema")
	}

	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin rate-limit schema migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.Query(`SELECT id, identifier, endpoint, count, window_start FROM rate_limits ORDER BY id`)
	if err != nil {
		return fmt.Errorf("read legacy rate-limit counters: %w", err)
	}
	legacy := make([]legacyRateLimitCounter, 0)
	for rows.Next() {
		var counter legacyRateLimitCounter
		var timestamp interface{}
		if err := rows.Scan(&counter.id, &counter.identifier, &counter.endpoint, &counter.count, &timestamp); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan legacy rate-limit counter: %w", err)
		}
		counter.windowFrom = parseLegacyRateLimitTimestamp(timestamp)
		legacy = append(legacy, counter)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate legacy rate-limit counters: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close legacy rate-limit counters: %w", err)
	}
	for _, statement := range []string{
		`ALTER TABLE rate_limits ADD COLUMN key TEXT`,
		`ALTER TABLE rate_limits ADD COLUMN prev_count INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE rate_limits ADD COLUMN updated_at INTEGER NOT NULL DEFAULT 0`,
		`UPDATE rate_limits SET key = 'legacy:' || id, updated_at = COALESCE(CAST(strftime('%s', window_start) AS INTEGER), 0)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_rate_limits_key ON rate_limits(key)`,
	} {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("apply rate-limit schema migration: %w", err)
		}
	}

	groups := make(map[string][]legacyRateLimitCounter)
	for _, counter := range legacy {
		name, ok := legacyRateLimitName(counter.endpoint)
		if !ok || counter.count < 1 || counter.windowFrom.IsZero() {
			continue
		}
		sum := sha256.Sum256([]byte(counter.identifier))
		identifier := hex.EncodeToString(sum[:])
		key := strconv.Itoa(name) + ":" + identifier
		groups[key] = append(groups[key], counter)
	}
	for key, counters := range groups {
		sort.Slice(counters, func(i, j int) bool { return counters[i].windowFrom.Before(counters[j].windowFrom) })
		if len(counters) > 2 {
			counters = counters[len(counters)-2:]
		}
		latest := counters[len(counters)-1]
		current := latest.count
		previous := int64(0)
		if len(counters) == 2 {
			previous = counters[0].count
		}
		separator := strings.IndexByte(key, ':')
		identifier, endpoint := key[separator+1:], key[:separator]
		if _, err := tx.Exec(`INSERT INTO rate_limits(key, count, prev_count, window_start, updated_at, identifier, endpoint) VALUES(?, ?, ?, ?, ?, ?, ?)`, key, current, previous, latest.windowFrom.Unix(), time.Now().Unix(), identifier, endpoint); err != nil {
			return fmt.Errorf("migrate legacy rate-limit counter: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit rate-limit schema migration: %w", err)
	}
	return nil
}

func sqliteTableColumns(db *sql.DB, table string) (map[string]bool, error) {
	if table != "rate_limits" {
		return nil, fmt.Errorf("unsupported schema table %q", table)
	}
	rows, err := db.Query(`PRAGMA table_info(rate_limits)`)
	if err != nil {
		return nil, fmt.Errorf("read rate-limit schema: %w", err)
	}
	defer func() { _ = rows.Close() }()
	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, primaryKey int
		var defaultValue interface{}
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			return nil, fmt.Errorf("scan rate-limit schema: %w", err)
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate rate-limit schema: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close rate-limit schema: %w", err)
	}
	return columns, nil
}

func legacyRateLimitName(endpoint string) (int, bool) {
	if name, err := strconv.Atoi(endpoint); err == nil && name >= 0 && name <= 7 {
		return name, true
	}
	names := map[string]int{"global": 0, "read": 1, "health": 2, "write": 3, "login": 4, "password_reset": 5, "registration": 6, "file_upload": 7}
	name, ok := names[strings.ToLower(endpoint)]
	return name, ok
}

func parseLegacyRateLimitTimestamp(value interface{}) time.Time {
	switch timestamp := value.(type) {
	case int64:
		return time.Unix(timestamp, 0).UTC()
	case int:
		return time.Unix(int64(timestamp), 0).UTC()
	case time.Time:
		return timestamp.UTC()
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339Nano} {
			if parsed, err := time.ParseInLocation(layout, timestamp, time.UTC); err == nil {
				return parsed.UTC()
			}
		}
	case []byte:
		return parseLegacyRateLimitTimestamp(string(timestamp))
	}
	return time.Time{}
}
