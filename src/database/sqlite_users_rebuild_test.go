package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSQLiteUsersRebuildSnapshotsAndPreservesSchema(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "users.db")
	db, err := sql.Open("sqlite", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE server_roles (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
		INSERT INTO server_roles (id,name) VALUES (3,'user');
		CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			email TEXT UNIQUE NOT NULL,
			role_id INTEGER DEFAULT 3 REFERENCES server_roles(id)
		);
		CREATE INDEX idx_users_username_test ON users(username);
		CREATE TRIGGER users_test_insert AFTER INSERT ON users BEGIN UPDATE users SET email=lower(email) WHERE id=NEW.id; END;
		CREATE TABLE user_sessions (id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users(id));
		INSERT INTO users (username,email,role_id) VALUES ('alice','ALICE@example.test',3);
		INSERT INTO user_sessions (id,user_id) VALUES (1,1);
	`); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	backupDir := t.TempDir()
	if err := rebuildSQLiteUsersRoleID(db, backupDir); err != nil {
		t.Fatalf("rebuild users table: %v", err)
	}
	var notNull int
	rows, err := db.Query(`PRAGMA table_info(users)`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var cid, notNullValue, primaryKey int
		var name, dataType string
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &dataType, &notNullValue, &defaultValue, &primaryKey); err != nil {
			t.Fatal(err)
		}
		if name == "role_id" {
			notNull = notNullValue
		}
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if notNull != 1 {
		t.Fatalf("role_id notnull = %d, want 1", notNull)
	}
	for _, object := range []string{"idx_users_username_test", "users_test_insert"} {
		var count int
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name=?`, object).Scan(&count); err != nil || count != 1 {
			t.Fatalf("schema object %s count=%d, err=%v", object, count, err)
		}
	}
	var email string
	if err := db.QueryRow(`SELECT email FROM users WHERE id=1`).Scan(&email); err != nil || email != "alice@example.test" {
		t.Fatalf("copied user email=%q, err=%v", email, err)
	}
	if err := checkSQLiteForeignKeys(db); err != nil {
		t.Fatalf("foreign keys after rebuild: %v", err)
	}

	snapshotDir := filepath.Join(backupDir, "premigration")
	entries, err := os.ReadDir(snapshotDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("snapshot entries=%v, err=%v", entries, err)
	}
	info, err := entries[0].Info()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("snapshot mode=%v; want 0600", info.Mode().Perm())
	}
}

func TestSQLiteUsersRebuildHandlesRoleIDAppendedByAlterTable(t *testing.T) {
	databasePath := filepath.Join(t.TempDir(), "users.db")
	db, err := sql.Open("sqlite", databasePath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE server_roles (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
		INSERT INTO server_roles (id, name) VALUES (3, 'user');
		CREATE TABLE users (id INTEGER PRIMARY KEY, username TEXT NOT NULL, role TEXT DEFAULT 'user');
		INSERT INTO users (id, username, role) VALUES (1, 'alice', 'user');
		ALTER TABLE users ADD COLUMN role_id INTEGER REFERENCES server_roles(id);
		UPDATE users SET role_id = 3 WHERE role = 'user';
	`); err != nil {
		t.Fatalf("create upgraded legacy schema: %v", err)
	}
	if err := rebuildSQLiteUsersRoleID(db, t.TempDir()); err != nil {
		t.Fatalf("rebuild users table with ALTER TABLE role_id: %v", err)
	}
	var roleID int64
	if err := db.QueryRow(`SELECT role_id FROM users WHERE id = 1`).Scan(&roleID); err != nil || roleID != 3 {
		t.Fatalf("users.role_id = %d, err=%v; want 3", roleID, err)
	}
}

func TestPrunePreMigrationSnapshotsKeepsSevenDays(t *testing.T) {
	backupDir := t.TempDir()
	snapshotDir := filepath.Join(backupDir, "premigration")
	if err := os.Mkdir(snapshotDir, 0o700); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(snapshotDir, "old.db")
	newPath := filepath.Join(snapshotDir, "new.db")
	for _, path := range []string{oldPath, newPath} {
		if err := os.WriteFile(path, []byte("snapshot"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().UTC().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(oldPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := PrunePreMigrationSnapshots(backupDir, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expired snapshot still exists: %v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("recent snapshot was removed: %v", err)
	}
}
