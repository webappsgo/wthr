package app

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/webappsgo/wthr/src/database"
	serverroute "github.com/webappsgo/wthr/src/server/route"
)

func TestAdminAppearancePreferencesReadAndPatchUseOnlyAppearanceFields(t *testing.T) {
	dsn := fmt.Sprintf("file:admin_appearance_%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	_, err = db.Exec(`CREATE TABLE admin_preferences (
		admin_id INTEGER PRIMARY KEY, theme TEXT NOT NULL, font_size TEXT NOT NULL,
		reduce_motion BOOLEAN NOT NULL, date_format TEXT NOT NULL, time_format TEXT NOT NULL,
		preferences TEXT NOT NULL DEFAULT '{}', updated_at TEXT NOT NULL DEFAULT ''
	)`)
	if err != nil {
		t.Fatalf("create admin preference table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO admin_preferences (admin_id, theme, font_size, reduce_motion, date_format, time_format, preferences) VALUES (7, 'dark', 'medium', 0, 'YYYY-MM-DD', '24h', '{}')`); err != nil {
		t.Fatalf("insert preferences: %v", err)
	}
	store := database.NewStore(db)
	preferences, err := loadAdminAppearancePreferences(store, 7)
	if err != nil {
		t.Fatalf("load admin appearance preferences: %v", err)
	}
	if preferences != (serverroute.AdminAppearancePreferences{Theme: "dark", FontSize: "medium", DateFormat: "YYYY-MM-DD", TimeFormat: "24h"}) {
		t.Fatalf("loaded preferences = %#v", preferences)
	}
	fontSize := "large"
	reduceMotion := true
	updated, err := updateAdminAppearancePreferences(store, 7, serverroute.AdminAppearancePreferencesPatch{FontSize: &fontSize, ReduceMotion: &reduceMotion})
	if err != nil {
		t.Fatalf("update admin appearance preferences: %v", err)
	}
	if updated.FontSize != "large" || !updated.ReduceMotion || updated.Theme != "dark" {
		t.Fatalf("updated preferences = %#v", updated)
	}
	var savedFontSize string
	var savedReduceMotion bool
	if err := db.QueryRow(`SELECT font_size, reduce_motion FROM admin_preferences WHERE admin_id = 7`).Scan(&savedFontSize, &savedReduceMotion); err != nil {
		t.Fatalf("read saved preferences: %v", err)
	}
	if savedFontSize != "large" || !savedReduceMotion {
		t.Fatalf("stored font_size/reduce_motion = %q/%t", savedFontSize, savedReduceMotion)
	}
	invalid := "huge"
	if _, err := updateAdminAppearancePreferences(store, 7, serverroute.AdminAppearancePreferencesPatch{FontSize: &invalid}); err == nil {
		t.Fatal("invalid font size was accepted")
	}
}
