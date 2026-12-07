package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

type legacyAdminPreferenceValues struct {
	Theme         *string         `json:"theme"`
	FontSize      *string         `json:"font_size"`
	ReduceMotion  *bool           `json:"reduce_motion"`
	DateFormat    *string         `json:"date_format"`
	TimeFormat    *string         `json:"time_format"`
	Notifications json.RawMessage `json:"notifications"`
}

type legacyAdminPreferenceRow struct {
	adminID int64
	raw     string
}

func migrateLegacyAdminPreferences(db *sql.DB) error {
	return WithTransaction(context.Background(), db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(context.Background(),
			"SELECT admin_id, preferences FROM admin_preferences")
		if err != nil {
			return fmt.Errorf("read legacy admin preferences: %w", err)
		}
		legacy := make([]legacyAdminPreferenceRow, 0)
		for rows.Next() {
			var row legacyAdminPreferenceRow
			if err := rows.Scan(&row.adminID, &row.raw); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan legacy admin preferences: %w", err)
			}
			legacy = append(legacy, row)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("iterate legacy admin preferences: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close legacy admin preferences: %w", err)
		}

		for _, row := range legacy {
			var old legacyAdminPreferenceValues
			if err := json.Unmarshal([]byte(row.raw), &old); err != nil {
				continue
			}
			var notifications any
			if len(old.Notifications) > 0 && string(old.Notifications) != "null" && json.Valid(old.Notifications) {
				notifications = string(old.Notifications)
			}
			_, err := tx.Exec(`
				UPDATE admin_preferences SET
					theme = COALESCE(?, theme),
					font_size = COALESCE(?, font_size),
					reduce_motion = COALESCE(?, reduce_motion),
					date_format = COALESCE(?, date_format),
					time_format = COALESCE(?, time_format),
					notifications = COALESCE(?, notifications)
				WHERE admin_id = ?
			`, old.Theme, old.FontSize, old.ReduceMotion, old.DateFormat, old.TimeFormat, notifications, row.adminID)
			if err != nil {
				return fmt.Errorf("migrate preferences for admin %d: %w", row.adminID, err)
			}
		}
		return nil
	})
}
