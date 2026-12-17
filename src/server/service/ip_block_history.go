package service

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

const ipBlockHistoryColumns = `type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, released_at, released_by`

// ArchiveIPBlock moves one active block into retained history atomically.
func ArchiveIPBlock(ctx context.Context, store *database.Store, id int64, releasedBy string, now time.Time) (bool, error) {
	if store == nil {
		return false, fmt.Errorf("server database is unavailable")
	}
	archived := false
	err := store.Write(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `INSERT INTO server_blocklist_history (`+ipBlockHistoryColumns+`)
			SELECT type, value, reason, source, added_by, added_at, expires_at, block_type, offense_count, auto_blocked, blocked_by, ?, ?
			FROM server_blocklists WHERE id = ?`, dbtime.FormatSQLTimestamp(now), releasedBy, id)
		if err != nil {
			return fmt.Errorf("archive IP block %d: %w", id, err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("count archived IP block %d: %w", id, err)
		}
		if count == 0 {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM server_blocklists WHERE id = ?`, id); err != nil {
			return fmt.Errorf("remove archived IP block %d: %w", id, err)
		}
		archived = true
		return nil
	})
	return archived, err
}

// ArchiveExpiredIPBlocks releases expired temporary blocks and retains them.
func ArchiveExpiredIPBlocks(ctx context.Context, store *database.Store, now time.Time) ([]string, error) {
	if store == nil {
		return nil, fmt.Errorf("server database is unavailable")
	}
	rows, err := database.QueryContext(ctx, store, database.TimeoutSimpleSelect,
		`SELECT id, value, expires_at, block_type FROM server_blocklists WHERE type IN ('ip', 'cidr') AND expires_at IS NOT NULL`)
	if err != nil {
		return nil, fmt.Errorf("list expired IP blocks: %w", err)
	}
	type candidate struct {
		id        int64
		value     string
		expiresAt string
		blockType string
	}
	candidates := make([]candidate, 0)
	for rows.Next() {
		var item candidate
		if err := rows.Scan(&item.id, &item.value, &item.expiresAt, &item.blockType); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read expired IP block: %w", err)
		}
		if item.blockType == "permanent" {
			continue
		}
		expiry, ok := dbtime.ParseStoredTimestamp(item.expiresAt)
		if ok && !expiry.After(now) {
			candidates = append(candidates, item)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate expired IP blocks: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close expired IP block query: %w", err)
	}
	archived := make([]string, 0, len(candidates))
	for _, item := range candidates {
		moved, err := ArchiveIPBlock(ctx, store, item.id, "system", now)
		if err != nil {
			return archived, err
		}
		if moved {
			archived = append(archived, item.value)
		}
	}
	return archived, nil
}

// PruneIPBlockHistory removes retained release records older than the configured period.
func PruneIPBlockHistory(ctx context.Context, store *database.Store, retentionDays int, now time.Time) (int64, error) {
	if store == nil {
		return 0, fmt.Errorf("server database is unavailable")
	}
	if retentionDays < 1 || retentionDays > 3650 {
		return 0, fmt.Errorf("IP block history retention must be between 1 and 3650 days")
	}
	cutoff := dbtime.FormatSQLTimestamp(now.AddDate(0, 0, -retentionDays))
	result, err := database.ExecContext(ctx, store, database.TimeoutWrite,
		`DELETE FROM server_blocklist_history WHERE released_at < ?`, cutoff)
	if err != nil {
		return 0, fmt.Errorf("prune IP block history: %w", err)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count pruned IP block history: %w", err)
	}
	return removed, nil
}
