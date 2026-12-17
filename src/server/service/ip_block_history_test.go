package service

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	_ "modernc.org/sqlite"
)

func newIPBlockHistoryStore(t *testing.T) *database.Store {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "server.db"))
	if err != nil {
		t.Fatalf("open server test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close server test database: %v", err)
		}
	})
	if _, err := db.Exec(database.ServerSchema); err != nil {
		t.Fatalf("apply server schema: %v", err)
	}
	return database.NewStore(db)
}

func TestArchiveIPBlockPreservesHistoryAndAllowsReblocking(t *testing.T) {
	store := newIPBlockHistoryStore(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if _, err := store.ExecContext(context.Background(), `INSERT INTO server_blocklists (type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by)
		VALUES ('ip', '203.0.113.25', 'test', 'manual', 'operator', ?, ?, 'temporary', 3, 0, 'operator')`, dbtime.FormatSQLTimestamp(now.Add(-time.Hour)), dbtime.FormatSQLTimestamp(now.Add(-time.Minute))); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := store.QueryRowContext(context.Background(), `SELECT id FROM server_blocklists WHERE value = ?`, "203.0.113.25").Scan(&id); err != nil {
		t.Fatal(err)
	}
	archived, err := ArchiveIPBlock(context.Background(), store, id, "operator", now)
	if err != nil || !archived {
		t.Fatalf("ArchiveIPBlock() = %v, %v; want true, nil", archived, err)
	}
	if _, err := store.ExecContext(context.Background(), `INSERT INTO server_blocklists (type, value, reason, source, block_type)
		VALUES ('ip', '203.0.113.25', 'new block', 'manual', 'permanent')`); err != nil {
		t.Fatalf("reblock address with retained history: %v", err)
	}
	var history, active int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM server_blocklist_history WHERE value = ?`, "203.0.113.25").Scan(&history); err != nil {
		t.Fatal(err)
	}
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM server_blocklists WHERE value = ?`, "203.0.113.25").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if history != 1 || active != 1 {
		t.Fatalf("retained history/active rows = %d/%d, want 1/1", history, active)
	}
}

func TestArchiveExpiredIPBlocksAndPruneRetention(t *testing.T) {
	store := newIPBlockHistoryStore(t)
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	for _, block := range []struct {
		value, blockType, expiry string
	}{
		{"203.0.113.26", "temporary", dbtime.FormatSQLTimestamp(now.Add(-time.Minute))},
		{"203.0.113.27", "permanent", dbtime.FormatSQLTimestamp(now.Add(-time.Minute))},
		{"203.0.113.28", "temporary", dbtime.FormatSQLTimestamp(now.Add(time.Hour))},
	} {
		if _, err := store.ExecContext(context.Background(), `INSERT INTO server_blocklists (type, value, reason, source, added_at, expires_at, block_type)
			VALUES ('ip', ?, 'test', 'manual', ?, ?, ?)`, block.value, dbtime.FormatSQLTimestamp(now.Add(-24*time.Hour)), block.expiry, block.blockType); err != nil {
			t.Fatal(err)
		}
	}
	archived, err := ArchiveExpiredIPBlocks(context.Background(), store, now)
	if err != nil || len(archived) != 1 || archived[0] != "203.0.113.26" {
		t.Fatalf("ArchiveExpiredIPBlocks() = %v, %v; want the one expired IP, nil", archived, err)
	}
	removed, err := PruneIPBlockHistory(context.Background(), store, 90, now)
	if err != nil || removed != 0 {
		t.Fatalf("PruneIPBlockHistory(recent) = %d, %v; want 0, nil", removed, err)
	}
	cutoff := now.AddDate(0, 0, -91)
	if _, err := store.ExecContext(context.Background(), `UPDATE server_blocklist_history SET released_at = ?`, dbtime.FormatSQLTimestamp(cutoff)); err != nil {
		t.Fatal(err)
	}
	removed, err = PruneIPBlockHistory(context.Background(), store, 90, now)
	if err != nil || removed != 1 {
		t.Fatalf("PruneIPBlockHistory(old) = %d, %v; want 1, nil", removed, err)
	}
	var remaining int
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM server_blocklists WHERE value IN (?, ?)`, "203.0.113.27", "203.0.113.28").Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 2 {
		t.Fatalf("permanent and future blocks remaining = %d, want 2", remaining)
	}
}
