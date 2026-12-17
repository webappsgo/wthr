package scheduler

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/database"
	"github.com/webappsgo/wthr/src/server/service"
)

// NotificationCleaner holds references to the notification service for cleanup tasks
type NotificationCleaner struct {
	notificationService *service.NotificationService
}

// NewNotificationCleaner creates a new notification cleaner
func NewNotificationCleaner(notificationService *service.NotificationService) *NotificationCleaner {
	return &NotificationCleaner{
		notificationService: notificationService,
	}
}

// maxNotificationsPerRecipient is AI.md requirements's per-user/per-admin cap on
// retained WebUI notifications.
const maxNotificationsPerRecipient = 100
const notificationCleanupBatchSize = 500

// notificationCleanupTaskName and notificationLimitTaskName are the scheduler
// task ids these two jobs register under.
const (
	notificationCleanupTaskName = "notification_cleanup"
	notificationLimitTaskName   = "notification_limit_enforcement"
)

// CleanupExpiredNotifications removes expired notifications (>30 days old)
// AI.md requirements: notifications are retained for 30 days
func (nc *NotificationCleaner) CleanupExpiredNotifications() error {
	schedulerLogf("DEBUG: Starting expired notification cleanup...")
	startTime := time.Now()

	// Cleanup expired user notifications
	userDeleted, err := nc.notificationService.UserNotif.CleanupExpired()
	if err != nil {
		schedulerLogf("WARNING: Failed to cleanup user notifications: %v", err)
		return err
	}

	// Cleanup expired admin notifications
	adminDeleted, err := nc.notificationService.AdminNotif.CleanupExpired()
	if err != nil {
		schedulerLogf("WARNING: Failed to cleanup admin notifications: %v", err)
		return err
	}

	elapsed := time.Since(startTime)
	totalDeleted := userDeleted + adminDeleted

	if totalDeleted > 0 {
		schedulerLogf("DEBUG: Deleted %d expired notifications (%d user, %d admin) in %.2f seconds",
			totalDeleted, userDeleted, adminDeleted, elapsed.Seconds())
	} else {
		schedulerLogf("DEBUG: No expired notifications to cleanup (%.2f seconds)", elapsed.Seconds())
	}

	return nil
}

// EnforceLimits trims every user's and admin's notification list down to the
// 100 most recent entries. AI.md requirements caps retained notifications per
// recipient; per-recipient enforcement on write can be missed by direct
// inserts, so this task re-applies the cap across the whole table.
func (nc *NotificationCleaner) EnforceLimits() error {
	schedulerLogf("DEBUG: Starting notification limit enforcement...")
	startTime := time.Now()

	userTrimmed, err := enforceRecipientLimits(nc.notificationService.UserNotif.Store, "user_notifications", "user_id")
	if err != nil {
		schedulerLogf("WARNING: Failed to enforce user notification limits: %v", err)
		return err
	}

	adminTrimmed, err := enforceRecipientLimits(nc.notificationService.AdminNotif.Store, "admin_notifications", "admin_id")
	if err != nil {
		schedulerLogf("WARNING: Failed to enforce admin notification limits: %v", err)
		return err
	}

	elapsed := time.Since(startTime)
	schedulerLogf("DEBUG: Notification limit enforcement removed %d notification(s) (%d user, %d admin) in %.2f seconds",
		userTrimmed+adminTrimmed, userTrimmed, adminTrimmed, elapsed.Seconds())

	return nil
}

// enforceRecipientLimits applies enforce to every recipient id returned by
// query and totals the rows removed. Recipient ids are collected before any
// deletion so the result set is not invalidated mid-iteration.
func enforceRecipientLimits(db *database.Store, table, recipientColumn string) (int64, error) {
	if db == nil {
		return 0, nil
	}
	rows, err := database.QueryContext(context.Background(), db, database.TimeoutSimpleSelect, "SELECT DISTINCT "+recipientColumn+" FROM "+table)
	if err != nil {
		return 0, err
	}
	ids := make([]int64, 0)
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, errors.Join(err, rows.Close())
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("close notification recipient rows: %w", err)
	}

	var total int64
	for _, id := range ids {
		for {
			batchSize := 0
			var batchDeleted int64
			err := db.Write(context.Background(), func(tx *sql.Tx) error {
				rows, err := tx.QueryContext(context.Background(), "SELECT id FROM "+table+" WHERE "+recipientColumn+" = ? AND id NOT IN (SELECT id FROM "+table+" WHERE "+recipientColumn+" = ? ORDER BY created_at DESC, id DESC LIMIT ?) ORDER BY created_at ASC, id ASC LIMIT ?", id, id, maxNotificationsPerRecipient, notificationCleanupBatchSize)
				if err != nil {
					return err
				}
				rowIDs := make([]string, 0, notificationCleanupBatchSize)
				for rows.Next() {
					var rowID string
					if err := rows.Scan(&rowID); err != nil {
						return errors.Join(err, rows.Close())
					}
					rowIDs = append(rowIDs, rowID)
				}
				if err := rows.Err(); err != nil {
					return errors.Join(err, rows.Close())
				}
				if err := rows.Close(); err != nil {
					return fmt.Errorf("close notification rows: %w", err)
				}
				batchSize = len(rowIDs)
				if batchSize == 0 {
					return nil
				}
				placeholders := strings.TrimSuffix(strings.Repeat("?,", batchSize), ",")
				args := make([]any, len(rowIDs))
				for i, rowID := range rowIDs {
					args[i] = rowID
				}
				result, err := tx.ExecContext(context.Background(), "DELETE FROM "+table+" WHERE id IN ("+placeholders+")", args...)
				if err != nil {
					return err
				}
				deleted, err := result.RowsAffected()
				if err != nil {
					return err
				}
				batchDeleted = deleted
				return nil
			})
			if err != nil {
				return total, err
			}
			total += batchDeleted
			if batchSize < notificationCleanupBatchSize {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return total, nil
}

// ScheduleNotificationCleanup registers the daily expired-notification cleanup
// with the built-in scheduler. AI.md requirements forbids any other scheduling
// mechanism, so this task gets the same persistence, cluster locking, catch-up,
// retry, and admin visibility as every other task.
func (s *Scheduler) ScheduleNotificationCleanup(cleaner *NotificationCleaner, targetTime string) {
	s.addDailyTask(notificationCleanupTaskName, targetTime, cleaner.CleanupExpiredNotifications)
}

// ScheduleNotificationLimitEnforcement registers the daily per-recipient
// notification cap enforcement with the built-in scheduler.
func (s *Scheduler) ScheduleNotificationLimitEnforcement(cleaner *NotificationCleaner, targetTime string) {
	s.addDailyTask(notificationLimitTaskName, targetTime, cleaner.EnforceLimits)
}

// addDailyTask registers fn to run once a day at targetTime ("HH:MM").
func (s *Scheduler) addDailyTask(name, targetTime string, fn func() error) {
	schedule, err := dailyCronFromClockTime(targetTime)
	if err != nil {
		schedulerLogf("WARNING: Task '%s' not scheduled: %v", name, err)
		return
	}

	if err := s.AddTask(name, schedule, fn); err != nil {
		schedulerLogf("WARNING: Failed to schedule task '%s': %v", name, err)
		return
	}

	schedulerLogf("DEBUG: Task '%s' scheduled daily at %s", name, targetTime)
}

// dailyCronFromClockTime converts an "HH:MM" clock time into the daily cron
// expression the built-in scheduler parses.
func dailyCronFromClockTime(targetTime string) (string, error) {
	hour, minute, ok := strings.Cut(targetTime, ":")
	if !ok {
		return "", fmt.Errorf("invalid time %q: want HH:MM", targetTime)
	}

	h, err := strconv.Atoi(hour)
	if err != nil || h < 0 || h > 23 {
		return "", fmt.Errorf("invalid hour in %q", targetTime)
	}

	m, err := strconv.Atoi(minute)
	if err != nil || m < 0 || m > 59 {
		return "", fmt.Errorf("invalid minute in %q", targetTime)
	}

	return fmt.Sprintf("%d %d * * *", m, h), nil
}
