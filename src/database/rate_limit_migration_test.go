package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"testing"
	"time"
)

func TestMigrateRateLimitSchemaPreservesSlidingWindowState(t *testing.T) {
	db, err := sql.Open("sqlite", "file:rate-limit-schema-migration?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE rate_limits (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		identifier TEXT NOT NULL,
		endpoint TEXT NOT NULL,
		count INTEGER DEFAULT 1,
		window_start DATETIME DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(identifier, endpoint, window_start)
	)`); err != nil {
		t.Fatal(err)
	}
	identifier := "203.0.113.55"
	current := time.Now().UTC().Truncate(time.Minute)
	if _, err := db.Exec(`INSERT INTO rate_limits(identifier, endpoint, count, window_start) VALUES(?, ?, ?, ?), (?, ?, ?, ?)`, identifier, "1", 4, current.Add(-time.Minute).Format("2006-01-02 15:04:05"), identifier, "1", 7, current.Format("2006-01-02 15:04:05")); err != nil {
		t.Fatal(err)
	}
	if err := migrateRateLimitSchema(db); err != nil {
		t.Fatalf("migrateRateLimitSchema(): %v", err)
	}

	sum := sha256.Sum256([]byte(identifier))
	key := fmt.Sprintf("1:%s", hex.EncodeToString(sum[:]))
	var count, previous, windowStart int64
	if err := db.QueryRow(`SELECT count, prev_count, window_start FROM rate_limits WHERE key = ?`, key).Scan(&count, &previous, &windowStart); err != nil {
		t.Fatal(err)
	}
	if count != 7 || previous != 4 || windowStart != current.Unix() {
		t.Fatalf("migrated state = (%d, %d, %d), want (7, 4, %d)", count, previous, windowStart, current.Unix())
	}
	var legacyRows int
	if err := db.QueryRow(`SELECT count(*) FROM rate_limits WHERE key LIKE 'legacy:%'`).Scan(&legacyRows); err != nil {
		t.Fatal(err)
	}
	if legacyRows != 2 {
		t.Fatalf("preserved legacy rows = %d, want 2", legacyRows)
	}
}
