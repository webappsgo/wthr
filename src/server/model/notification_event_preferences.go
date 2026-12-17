package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/webappsgo/wthr/src/database"
)

type NotificationEventDefinition struct {
	Key          string
	Category     string
	Required     bool
	HasEmail     bool
	DefaultWebUI bool
	DefaultEmail bool
	User         bool
	Admin        bool
}

type NotificationEventPreferences struct {
	WebUI   map[string]bool `json:"webui"`
	Email   map[string]bool `json:"email"`
	WebPush map[string]bool `json:"webpush,omitempty"`
}

var notificationPreferenceEvents = []NotificationEventDefinition{
	{Key: "login_alert", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, User: true, Admin: true},
	{Key: "password_changed", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, User: true, Admin: true},
	{Key: "two_factor_changed", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, User: true, Admin: true},
	{Key: "recovery_key_used", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, User: true, Admin: true},
	{Key: "recovery_keys_low", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, User: true, Admin: true},
	{Key: "token_regenerated", Category: "security", Required: true, HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "api_token_created", Category: "account", DefaultWebUI: true, User: true},
	{Key: "api_token_revoked", Category: "account", DefaultWebUI: true, User: true},
	{Key: "profile_updated", Category: "account", DefaultWebUI: true, User: true},
	{Key: "ssl_expiring", Category: "server", HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "ssl_renewed", Category: "server", HasEmail: true, DefaultWebUI: true, Admin: true},
	{Key: "ssl_renewal_failed", Category: "server", HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "update_available", Category: "server", HasEmail: true, DefaultWebUI: true, Admin: true},
	{Key: "disk_space_low", Category: "server", HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "backup_complete", Category: "backup", HasEmail: true, DefaultWebUI: true, Admin: true},
	{Key: "backup_failed", Category: "backup", HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "scheduler_error", Category: "scheduler", HasEmail: true, DefaultWebUI: true, DefaultEmail: true, Admin: true},
	{Key: "scheduler_manual_run", Category: "scheduler", HasEmail: true, DefaultWebUI: true, Admin: true},
	{Key: "admin_login", Category: "other_admins", HasEmail: true, DefaultWebUI: true, Admin: true},
	{Key: "admin_logout", Category: "other_admins", HasEmail: true, Admin: true},
}

func NotificationPreferenceEvents(admin bool) []NotificationEventDefinition {
	events := make([]NotificationEventDefinition, 0, len(notificationPreferenceEvents))
	for _, event := range notificationPreferenceEvents {
		if (admin && event.Admin) || (!admin && event.User) {
			events = append(events, event)
		}
	}
	return events
}

func DefaultNotificationEventPreferences(admin bool) *NotificationEventPreferences {
	prefs := &NotificationEventPreferences{
		WebUI: make(map[string]bool), Email: make(map[string]bool), WebPush: make(map[string]bool),
	}
	for _, event := range NotificationPreferenceEvents(admin) {
		if event.Required {
			continue
		}
		prefs.WebUI[event.Key] = event.DefaultWebUI
		if event.HasEmail {
			prefs.Email[event.Key] = event.DefaultEmail
		}
		if !admin {
			prefs.WebPush[event.Key] = false
		}
	}
	return prefs
}

func NormalizeNotificationEventPreferences(admin bool, stored *NotificationEventPreferences) *NotificationEventPreferences {
	defaults := DefaultNotificationEventPreferences(admin)
	if stored == nil {
		stored = &NotificationEventPreferences{}
	}
	for _, event := range NotificationPreferenceEvents(admin) {
		if event.Required {
			defaults.WebUI[event.Key] = true
			defaults.Email[event.Key] = true
			if !admin {
				defaults.WebPush[event.Key] = true
			}
			continue
		}
		if value, ok := stored.WebUI[event.Key]; ok {
			defaults.WebUI[event.Key] = value
		}
		if event.HasEmail {
			if value, ok := stored.Email[event.Key]; ok {
				defaults.Email[event.Key] = value
			}
		}
		if !admin {
			if value, ok := stored.WebPush[event.Key]; ok {
				defaults.WebPush[event.Key] = value
			}
		}
	}
	return defaults
}

func (m *NotificationPreferencesModel) GetUserEventPreferences(userID int) (*NotificationEventPreferences, error) {
	if userID <= 0 {
		return nil, errors.New("invalid user ID")
	}
	var raw string
	err := database.QueryRowContext(context.Background(), m.getUserDB(), database.TimeoutSimpleSelect,
		"SELECT notifications FROM user_preferences WHERE user_id = ?", userID).Scan(&raw)
	if err == sql.ErrNoRows {
		return NormalizeNotificationEventPreferences(false, nil), nil
	}
	if err != nil {
		return nil, err
	}
	var stored NotificationEventPreferences
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("decode user notification preferences: %w", err)
	}
	return NormalizeNotificationEventPreferences(false, &stored), nil
}

func (m *NotificationPreferencesModel) UpdateUserEventPreferences(userID int, prefs *NotificationEventPreferences) error {
	if userID <= 0 || prefs == nil {
		return errors.New("invalid notification preferences")
	}
	clean := NormalizeNotificationEventPreferences(false, prefs)
	for _, event := range NotificationPreferenceEvents(false) {
		if event.Required {
			delete(clean.WebUI, event.Key)
			delete(clean.Email, event.Key)
			delete(clean.WebPush, event.Key)
		}
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), m.getUserDB(), database.TimeoutWrite, `
		INSERT INTO user_preferences (user_id, notifications, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET notifications = excluded.notifications, updated_at = excluded.updated_at
	`, userID, string(encoded), sqlTimestamp(time.Now()))
	return err
}

func (m *NotificationPreferencesModel) GetAdminEventPreferences(adminID int) (*NotificationEventPreferences, error) {
	if adminID <= 0 {
		return nil, errors.New("invalid admin ID")
	}
	var raw string
	err := database.QueryRowContext(context.Background(), m.getUserDB(), database.TimeoutSimpleSelect,
		"SELECT notifications FROM admin_preferences WHERE admin_id = ?", adminID).Scan(&raw)
	if err == sql.ErrNoRows {
		return NormalizeNotificationEventPreferences(true, nil), nil
	}
	if err != nil {
		return nil, err
	}
	var stored NotificationEventPreferences
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return nil, fmt.Errorf("decode admin notification preferences: %w", err)
	}
	return NormalizeNotificationEventPreferences(true, &stored), nil
}

func (m *NotificationPreferencesModel) UpdateAdminEventPreferences(adminID int, prefs *NotificationEventPreferences) error {
	if adminID <= 0 || prefs == nil {
		return errors.New("invalid notification preferences")
	}
	clean := NormalizeNotificationEventPreferences(true, prefs)
	for _, event := range NotificationPreferenceEvents(true) {
		if event.Required {
			delete(clean.WebUI, event.Key)
			delete(clean.Email, event.Key)
		}
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return err
	}
	_, err = database.ExecContext(context.Background(), m.getUserDB(), database.TimeoutWrite, `
		INSERT INTO admin_preferences (admin_id, preferences, notifications, updated_at) VALUES (?, '{}', ?, ?)
		ON CONFLICT(admin_id) DO UPDATE SET notifications = excluded.notifications, updated_at = excluded.updated_at
	`, adminID, string(encoded), sqlTimestamp(time.Now()))
	return err
}
