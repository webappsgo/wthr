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
	var permanent bool
	if err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `SELECT EXISTS(SELECT 1 FROM account_locks WHERE account_kind=? AND account_id=?)`, kind, id).Scan(&permanent); err != nil {
		return false, err
	}
	if permanent {
		return true, nil
	}
	var value sql.NullString
	err := database.QueryRowContext(context.Background(), db, database.TimeoutSimpleSelect, `SELECT COALESCE(locked_until,lockout_until) FROM `+table+` WHERE id = ?`, id).Scan(&value)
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
	settings := &SettingsModel{Store: database.GetServerStore()}
	thresholds := []struct {
		attemptsKey, windowKey, durationKey string
		fallback                            int
		fallbackWindow                      time.Duration
		duration                            time.Duration
	}{
		{"security.account_lockout.soft_lock_attempts", "security.account_lockout.soft_lock_window", "security.account_lockout.soft_lock_duration", 5, 15 * time.Minute, 15 * time.Minute},
		{"security.account_lockout.hard_lock_attempts", "security.account_lockout.hard_lock_window", "security.account_lockout.hard_lock_duration", 10, time.Hour, time.Hour},
		{"security.account_lockout.permanent_lock_attempts", "security.account_lockout.permanent_lock_window", "", 15, 24 * time.Hour, 100 * 365 * 24 * time.Hour},
	}
	table := "users"
	if kind == "admin" {
		table = "admins"
	}
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		var lockUntil time.Time
		for _, rule := range thresholds {
			window := rule.fallbackWindow
			if raw := settings.GetString(rule.windowKey, ""); raw != "" {
				if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
					window = parsed
				}
			}
			var count int
			if err := tx.QueryRow(`SELECT COUNT(*)+1 FROM login_failures WHERE account_kind=? AND account_id=? AND created_at>=?`, kind, id, now.Add(-window).Unix()).Scan(&count); err != nil {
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
		if _, err := tx.Exec(`INSERT INTO login_failures(account_kind,account_id,created_at) VALUES(?,?,?)`, kind, id, now.Unix()); err != nil {
			return err
		}
		if kind == "user" {
			if _, err := tx.Exec(`INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result) VALUES(?,?,?,?,?)`, id, "login", now.Unix(), dbtime.FormatSQLTimestamp(now), "failure"); err != nil {
				return err
			}
		}
		var lockValue any
		if !lockUntil.IsZero() {
			lockValue = dbtime.FormatSQLTimestamp(lockUntil)
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET failed_attempts=failed_attempts+1,locked_until=?,lockout_until=? WHERE id=?`, lockValue, lockValue, id); err != nil {
			return err
		}
		if !lockUntil.IsZero() && lockUntil.Sub(now) > 10*365*24*time.Hour {
			_, err := tx.Exec(`INSERT INTO account_locks(account_kind,account_id,created_at) VALUES(?,?,?) ON CONFLICT(account_kind,account_id) DO NOTHING`, kind, id, now.Unix())
			return err
		}
		return nil
	})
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
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE `+table+` SET failed_attempts=0,locked_until=NULL,lockout_until=NULL WHERE id=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM login_failures WHERE account_kind=? AND account_id=?`, kind, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM account_locks WHERE account_kind=? AND account_id=?`, kind, id); err != nil {
			return err
		}
		if kind == "user" {
			_, err := tx.Exec(`INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result) VALUES(?,?,?,?,?)`, id, "login", now.Unix(), dbtime.FormatSQLTimestamp(now), "success")
			return err
		}
		return nil
	})
}

// PrepareAdminLogin commits the admin account reset before a server.db session
// insert, matching the required cross-database success ordering.
func PrepareAdminLogin(db *database.Store, adminID int64, now time.Time) error {
	if db == nil || adminID <= 0 {
		return sql.ErrNoRows
	}
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		result, err := tx.Exec(`UPDATE admins SET last_login_at=?,failed_attempts=0,locked_until=NULL,lockout_until=NULL WHERE id=?`, sqlTimestamp(now), adminID)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if rows != 1 {
			return sql.ErrNoRows
		}
		if _, err := tx.Exec(`DELETE FROM login_failures WHERE account_kind='admin' AND account_id=?`, adminID); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM account_locks WHERE account_kind='admin' AND account_id=?`, adminID)
		return err
	})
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
	if db == nil || userID <= 0 || eventType != "login" || (result != "success" && result != "failure") {
		return nil
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result) VALUES(?,?,?,?,?)`, userID, eventType, at.Unix(), dbtime.FormatSQLTimestamp(at), result)
	return err
}

// RecordUserAPIRequest stores a coarse event and increments its UTC daily aggregate.
func RecordUserAPIRequest(db *database.Store, userID int64, result string, at time.Time) error {
	day := at.UTC().Format("2006-01-02")
	return db.Write(context.Background(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(context.Background(), `INSERT INTO user_api_daily_counts(user_id,day,requests) VALUES(?,?,1) ON CONFLICT(user_id,day) DO UPDATE SET requests=requests+1`, userID, day)
		return err
	})
}

// CleanupUserActivity applies the 90-day login and 13-month aggregate retention periods.
func CleanupUserActivity(db *database.Store, now time.Time) error {
	if db == nil {
		return nil
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM user_activity WHERE event_type='login' AND created_at < ?`, now.Add(-90*24*time.Hour).Unix()); err != nil {
		return err
	}
	window := 24 * time.Hour
	settings := &SettingsModel{Store: database.GetServerStore()}
	if raw := settings.GetString("security.account_lockout.permanent_lock_window", ""); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			window = parsed
		}
	}
	if _, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM login_failures WHERE created_at < ?`, now.Add(-window).Unix()); err != nil {
		return err
	}
	_, err := database.ExecContext(context.Background(), db, database.TimeoutWrite, `DELETE FROM user_api_daily_counts WHERE day < ?`, now.UTC().AddDate(-1, -1, 0).Format("2006-01-02"))
	return err
}
