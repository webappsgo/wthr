package model

import (
	"context"
	"database/sql"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/database"
)

// AccountLocked reports whether a user or admin lockout remains in force.
func AccountLocked(db *database.Store, kind string, id int64, now time.Time) (bool, error) {
	if kind != "user" && kind != "admin" {
		return false, sql.ErrNoRows
	}
	table := "users"
	if kind == "admin" {
		table = "admins"
	}
	var value sql.NullString
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `SELECT lockout_until FROM `+table+` WHERE id = ?`, id).Scan(&value)
	if err != nil {
		return false, err
	}
	if !value.Valid {
		return false, nil
	}
	until, ok := dbtime.ParseStoredTimestamp(value.String)
	return ok && until.After(now), nil
}

// RecordAccountLoginFailure advances escalating account lockout windows.
func RecordAccountLoginFailure(db *database.Store, kind string, id int64, now time.Time) error {
	if db == nil || id <= 0 || (kind != "user" && kind != "admin") {
		return nil
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `INSERT INTO account_login_attempts(account_kind,account_id,failed_at) VALUES(?,?,?)`, kind, id, dbtime.FormatSQLTimestamp(now)); err != nil {
		return err
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM account_login_attempts WHERE failed_at < ?`, dbtime.FormatSQLTimestamp(now.Add(-30*24*time.Hour))); err != nil {
		return err
	}
	settings := &SettingsModel{Store: database.GetServerStore()}
	thresholds := []struct {
		attemptsKey, windowKey, durationKey string
		fallback                            int
		fallbackWindow                      time.Duration
		duration                            time.Duration
	}{
		{"server.security.soft_lock_attempts", "server.security.soft_lock_window", "server.security.soft_lock_duration", 5, 15 * time.Minute, 15 * time.Minute},
		{"server.security.hard_lock_attempts", "server.security.hard_lock_window", "server.security.hard_lock_duration", 10, time.Hour, time.Hour},
		{"server.security.permanent_lock_attempts", "server.security.permanent_lock_window", "", 15, 24 * time.Hour, 100 * 365 * 24 * time.Hour},
	}
	var lockUntil time.Time
	for _, rule := range thresholds {
		window := rule.fallbackWindow
		if raw := settings.GetString(rule.windowKey, ""); raw != "" {
			if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
				window = parsed
			}
		}
		var count int
		if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `SELECT COUNT(*) FROM account_login_attempts WHERE account_kind=? AND account_id=? AND failed_at>=?`, kind, id, dbtime.FormatSQLTimestamp(now.Add(-window))).Scan(&count); err != nil {
			return err
		}
		if count >= settings.GetInt(rule.attemptsKey, rule.fallback) {
			duration := rule.duration
			if rule.durationKey != "" {
				if raw := settings.GetString(rule.durationKey, ""); raw != "" {
					if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
						duration = parsed
					}
				}
			}
			lockUntil = now.Add(duration)
		}
	}
	if !lockUntil.IsZero() {
		table := "users"
		if kind == "admin" {
			table = "admins"
		}
		_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `UPDATE `+table+` SET lockout_until=? WHERE id=?`, dbtime.FormatSQLTimestamp(lockUntil), id)
		return err
	}
	return nil
}

// ClearAccountLoginFailures removes the lock and its failed-attempt history.
func ClearAccountLoginFailures(db *database.Store, kind string, id int64, now time.Time) error {
	if db == nil || id <= 0 || (kind != "user" && kind != "admin") {
		return nil
	}
	table := "users"
	if kind == "admin" {
		table = "admins"
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `UPDATE `+table+` SET lockout_until=NULL WHERE id=?`, id); err != nil {
		return err
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM account_login_attempts WHERE account_kind=? AND account_id=?`, kind, id)
	return err
}

// RecordAccountLoginEvent stores only the account, outcome, and timestamp.
func RecordAccountLoginEvent(db *database.Store, userID int64, result string, at time.Time) error {
	if db == nil || userID <= 0 || (result != "success" && result != "failed") {
		return nil
	}
	activityResult := result
	if result == "failed" {
		activityResult = "failure"
	}
	return RecordUserActivity(db, userID, "login", activityResult, at)
}

// RecordUserActivity stores only an account ID, event type, timestamp, and coarse result.
func RecordUserActivity(db *database.Store, userID int64, eventType, result string, at time.Time) error {
	if db == nil || userID <= 0 || eventType == "" || (result != "success" && result != "failure") {
		return nil
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `INSERT INTO user_activity(user_id,event_type,occurred_at,result) VALUES(?,?,?,?)`, userID, eventType, dbtime.FormatSQLTimestamp(at), result)
	return err
}

// RecordUserAPIRequest stores a coarse event and increments its UTC daily aggregate.
func RecordUserAPIRequest(db *database.Store, userID int64, result string, at time.Time) error {
	if err := RecordUserActivity(db, userID, "api_request", result, at); err != nil {
		return err
	}
	day := at.UTC().Format("2006-01-02")
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		var count int64
		err := tx.QueryRowContext(context.Background(), `SELECT api_request_count FROM user_activity_daily WHERE user_id=? AND activity_date=?`, userID, day).Scan(&count)
		if err == sql.ErrNoRows {
			_, err = tx.ExecContext(context.Background(), `INSERT INTO user_activity_daily(user_id,activity_date,api_request_count) VALUES(?,?,1)`, userID, day)
			return err
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(context.Background(), `UPDATE user_activity_daily SET api_request_count=? WHERE user_id=? AND activity_date=?`, count+1, userID, day)
		return err
	})
}

// CleanupUserActivity applies the 90-day login and 13-month aggregate retention periods.
func CleanupUserActivity(db *database.Store, now time.Time) error {
	if db == nil {
		return nil
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM user_activity WHERE occurred_at < ?`, dbtime.FormatSQLTimestamp(now.Add(-90*24*time.Hour))); err != nil {
		return err
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM user_activity_daily WHERE activity_date < ?`, now.UTC().AddDate(-1, -1, 0).Format("2006-01-02"))
	return err
}
