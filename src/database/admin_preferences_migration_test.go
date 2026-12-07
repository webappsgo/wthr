package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestInitUsersDBMigratesLegacyAdminPreferenceValues(t *testing.T) {
	setDatabaseTestConfig(t)
	path := filepath.Join(t.TempDir(), "users.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(UsersSchema); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO admins (id, username, email, password_hash) VALUES (17, 'legacy-admin', 'legacy@example.test', 'hash')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE admin_preferences`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE admin_preferences (
		admin_id INTEGER PRIMARY KEY,
		preferences TEXT NOT NULL,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		FOREIGN KEY (admin_id) REFERENCES admins(id)
	)`); err != nil {
		t.Fatal(err)
	}
	legacy := `{"theme":"light","font_size":"large","reduce_motion":true,"date_format":"MM/DD/YYYY","time_format":"12h","notifications":{"webui":{"ssl_renewed":false},"email":{"ssl_renewed":true}},"language":"fr"}`
	if _, err := db.Exec("INSERT INTO admin_preferences (admin_id, preferences) VALUES (?, ?)", 17, legacy); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	store, err := initUsersDB(path)
	if err != nil {
		t.Fatalf("initialize upgraded users database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	var theme, fontSize, dateFormat, timeFormat, notifications string
	var reduceMotion bool
	if err := store.DB().QueryRow(`SELECT theme, font_size, reduce_motion, date_format, time_format, notifications
		FROM admin_preferences WHERE admin_id = 17`).Scan(&theme, &fontSize, &reduceMotion, &dateFormat, &timeFormat, &notifications); err != nil {
		t.Fatal(err)
	}
	if theme != "light" || fontSize != "large" || !reduceMotion || dateFormat != "MM/DD/YYYY" || timeFormat != "12h" {
		t.Fatalf("migrated appearance values = %q %q %v %q %q", theme, fontSize, reduceMotion, dateFormat, timeFormat)
	}
	if notifications != `{"webui":{"ssl_renewed":false},"email":{"ssl_renewed":true}}` {
		t.Fatalf("notifications = %s", notifications)
	}
	var retained string
	if err := store.DB().QueryRow("SELECT preferences FROM admin_preferences WHERE admin_id = 17").Scan(&retained); err != nil {
		t.Fatal(err)
	}
	if retained != legacy {
		t.Fatalf("legacy preference data changed: %s", retained)
	}
}
