package model

import (
	"encoding/json"
	"testing"
)

func TestUserNotificationEventPreferencesDefaultsAndRequiredEvents(t *testing.T) {
	db := setupTestDB(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	if _, err := db.Exec("INSERT INTO user_preferences (user_id) VALUES (41)"); err != nil {
		t.Fatal(err)
	}
	m := &NotificationPreferencesModel{testUserDB: db}
	prefs, err := m.GetUserEventPreferences(41)
	if err != nil {
		t.Fatal(err)
	}
	if !prefs.WebUI["profile_updated"] || !prefs.WebUI["password_changed"] || !prefs.Email["password_changed"] || prefs.WebPush["profile_updated"] {
		t.Fatalf("defaults = %#v; expected WebUI defaults, required security, and Web Push off", prefs)
	}
	prefs.WebUI["profile_updated"] = false
	prefs.WebPush["profile_updated"] = true
	prefs.WebUI["password_changed"] = false
	prefs.Email["password_changed"] = false
	prefs.WebUI["unrecognized_event"] = true
	if err := m.UpdateUserEventPreferences(41, prefs); err != nil {
		t.Fatal(err)
	}
	stored, err := m.GetUserEventPreferences(41)
	if err != nil {
		t.Fatal(err)
	}
	if stored.WebUI["profile_updated"] || !stored.WebPush["profile_updated"] || !stored.WebUI["password_changed"] || !stored.Email["password_changed"] {
		t.Fatalf("normalized preferences = %#v", stored)
	}
	var raw string
	if err := db.QueryRow("SELECT notifications FROM user_preferences WHERE user_id = 41").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var persisted map[string]map[string]bool
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		t.Fatal(err)
	}
	if _, exists := persisted["webui"]["password_changed"]; exists {
		t.Fatal("required Security event was persisted")
	}
	if _, exists := persisted["webpush"]["password_changed"]; exists {
		t.Fatal("required Security Web Push event was persisted")
	}
	if _, exists := persisted["webui"]["unrecognized_event"]; exists {
		t.Fatal("unknown event was persisted")
	}
}

func TestAdminNotificationEventPreferencesPreserveOtherSettings(t *testing.T) {
	db := setupTestDB(t)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	if _, err := db.Exec(`INSERT INTO admins (id, username, email, password_hash) VALUES (52, 'admin52', 'admin52@example.test', 'hash')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO admin_preferences (admin_id, theme, notifications, preferences) VALUES (52, 'light', '{"webui":{"ssl_renewed":false}}', '{"language":"fr"}')`); err != nil {
		t.Fatal(err)
	}
	m := &NotificationPreferencesModel{testUserDB: db}
	prefs, err := m.GetAdminEventPreferences(52)
	if err != nil {
		t.Fatal(err)
	}
	if prefs.WebUI["ssl_renewed"] || !prefs.WebUI["ssl_renewal_failed"] || !prefs.Email["ssl_renewal_failed"] || !prefs.WebUI["login_alert"] || !prefs.Email["login_alert"] {
		t.Fatalf("admin preferences = %#v", prefs)
	}
	prefs.WebUI["backup_complete"] = false
	if err := m.UpdateAdminEventPreferences(52, prefs); err != nil {
		t.Fatal(err)
	}
	var theme, raw string
	if err := db.QueryRow("SELECT theme, preferences FROM admin_preferences WHERE admin_id = 52").Scan(&theme, &raw); err != nil {
		t.Fatal(err)
	}
	if theme != "light" || raw != `{"language":"fr"}` {
		t.Fatalf("preserved admin values = theme %q, preferences %s", theme, raw)
	}
	loaded, err := m.GetAdminEventPreferences(52)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.WebUI["backup_complete"] {
		t.Fatal("optional event preference was not persisted")
	}
}
