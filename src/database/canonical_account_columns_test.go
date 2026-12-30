package database

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestMigrateCanonicalAccountColumnsPreservesValues(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, statement := range []string{
		`CREATE TABLE admins (id INTEGER PRIMARY KEY, password_hash TEXT NOT NULL)`,
		`INSERT INTO admins (id, password_hash) VALUES (1, 'admin-phc')`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY, password_hash TEXT, email_verified BOOLEAN, is_active BOOLEAN, role_id INTEGER, role TEXT)`,
		`INSERT INTO users (id, password_hash, email_verified, is_active, role_id, role) VALUES (2, 'user-phc', 1, 1, 3, 'user')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("execute setup %q: %v", statement, err)
		}
	}
	if err := migrateCanonicalAccountColumns(db, "sqlite", ""); err != nil {
		t.Fatalf("migrate canonical account columns: %v", err)
	}
	var adminPassword, userPassword string
	var verified, enabled int
	if err := db.QueryRow(`SELECT password FROM admins WHERE id = 1`).Scan(&adminPassword); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT password, verified, enabled FROM users WHERE id = 2`).Scan(&userPassword, &verified, &enabled); err != nil {
		t.Fatal(err)
	}
	if adminPassword != "admin-phc" || userPassword != "user-phc" || verified != 1 || enabled != 1 {
		t.Fatalf("renamed values = (%q, %q, %d, %d)", adminPassword, userPassword, verified, enabled)
	}
	if err := migrateCanonicalAccountColumns(db, "sqlite", ""); err != nil {
		t.Fatalf("second migration pass: %v", err)
	}
}

func TestMigrateCanonicalAccountColumnsRejectsAmbiguousDuplicate(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`CREATE TABLE admins (id INTEGER PRIMARY KEY, password_hash TEXT, password TEXT)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, password TEXT, verified BOOLEAN, enabled BOOLEAN)`); err != nil {
		t.Fatal(err)
	}
	if err := migrateCanonicalAccountColumns(db, "sqlite", ""); err == nil {
		t.Fatal("duplicate legacy and canonical password columns were accepted")
	}
}
