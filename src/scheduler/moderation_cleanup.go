package scheduler

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/model"
)

// CleanupPurgedModerationUsers removes moderator-deleted users after their 30-day retention.
func CleanupPurgedModerationUsers() error {
	store := database.GetUsersStore()
	if store == nil {
		return nil
	}
	if err := model.CleanupUserActivity(store, time.Now().UTC()); err != nil {
		return fmt.Errorf("cleanup user activity retention: %w", err)
	}
	rows, err := database.QueryContext(context.Background(), store, database.TimeoutComplexSelect, `SELECT id,purge_after FROM users WHERE account_status='deleted' AND purge_after IS NOT NULL`)
	if err != nil {
		return err
	}
	type candidate struct {
		id         int64
		purgeAfter time.Time
	}
	candidates := make([]candidate, 0)
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			_ = rows.Close()
			return err
		}
		at, ok := dbtime.ParseStoredTimestamp(raw)
		if !ok {
			_ = rows.Close()
			return fmt.Errorf("parse purge_after for user %d", id)
		}
		if !at.After(time.Now().UTC()) {
			candidates = append(candidates, candidate{id: id, purgeAfter: at})
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var firstErr error
	for _, entry := range candidates {
		if err := database.DeleteUserAccount(context.Background(), store, entry.id); err != nil {
			log.Printf("WARNING: moderation purge failed for user id %d (scheduled %s): %v", entry.id, entry.purgeAfter.UTC().Format(time.RFC3339), err)
			if firstErr == nil {
				firstErr = fmt.Errorf("purge moderated user %d: %w", entry.id, err)
			}
		}
	}
	return firstErr
}
