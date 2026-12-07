package database

import "testing"

func TestMigrateSQLiteEmailVerificationOwners(t *testing.T) {
	db := openMemDB(t, "email_verification_owner_migration")
	if _, err := db.Exec(`
		PRAGMA foreign_keys = ON;
		CREATE TABLE users (id INTEGER PRIMARY KEY);
		CREATE TABLE admins (id INTEGER PRIMARY KEY);
		INSERT INTO users (id) VALUES (81);
		CREATE TABLE email_verifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			token TEXT UNIQUE,
			user_id INTEGER NOT NULL,
			email TEXT NOT NULL,
			purpose TEXT NOT NULL DEFAULT 'account',
			created_at DATETIME,
			expires_at DATETIME NOT NULL,
			used_at DATETIME,
			FOREIGN KEY (user_id) REFERENCES users(id)
		);
		ALTER TABLE email_verifications ADD COLUMN token_hash TEXT;
		ALTER TABLE email_verifications ADD COLUMN user_type TEXT NOT NULL DEFAULT 'user';
		ALTER TABLE email_verifications ADD COLUMN verified_at DATETIME;
		INSERT INTO email_verifications (token, user_id, email, purpose, created_at, expires_at)
		VALUES ('digest', 81, 'admin@example.test', 'account', '2026-01-01T00:00:00Z', '2026-01-03T00:00:00Z');
		UPDATE email_verifications SET token_hash = token;
	`); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if err := migrateSQLiteEmailVerificationOwners(db); err != nil {
		t.Fatalf("migrate legacy schema: %v", err)
	}
	var ownerType, tokenHash, address string
	if err := db.QueryRow(`SELECT user_type, token_hash, email FROM email_verifications WHERE user_id = 81`).Scan(&ownerType, &tokenHash, &address); err != nil {
		t.Fatalf("read migrated verification: %v", err)
	}
	if ownerType != "user" || tokenHash != "digest" || address != "admin@example.test" {
		t.Fatalf("migrated values = (%q, %q, %q)", ownerType, tokenHash, address)
	}
	if _, err := db.Exec(`INSERT INTO admins (id) VALUES (81)`); err != nil {
		t.Fatalf("insert admin owner: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO email_verifications (token_hash, user_type, user_id, email, purpose, expires_at) VALUES ('admin-digest', 'admin', 81, 'new@example.test', 'account', '2026-01-03T00:00:00Z')`); err != nil {
		t.Fatalf("insert admin verification: %v", err)
	}
	if err := migrateSQLiteEmailVerificationOwners(db); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM email_verifications WHERE user_type = 'admin'`).Scan(&count); err != nil {
		t.Fatalf("count admin verification: %v", err)
	}
	if count != 1 {
		t.Fatalf("admin verification rows = %d, want 1", count)
	}
}

func TestMigrateLibSQLPrefixedEmailVerificationOwners(t *testing.T) {
	db := openMemDB(t, "libsql_email_verification_owner_migration")
	if _, err := db.Exec(`
		PRAGMA foreign_keys = ON;
		CREATE TABLE usr_users (id INTEGER PRIMARY KEY);
		CREATE TABLE usr_email_verifications (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			token_hash TEXT,
			user_type TEXT NOT NULL DEFAULT 'user',
			user_id INTEGER NOT NULL,
			email TEXT NOT NULL,
			purpose TEXT NOT NULL DEFAULT 'account',
			created_at DATETIME,
			expires_at DATETIME NOT NULL,
			verified_at DATETIME,
			token TEXT UNIQUE,
			used_at DATETIME,
			FOREIGN KEY (user_id) REFERENCES usr_users(id)
		);
		INSERT INTO usr_users (id) VALUES (81);
		INSERT INTO usr_email_verifications (token_hash, user_type, user_id, email, expires_at)
		VALUES ('digest', 'user', 81, 'user@example.test', '2026-01-03T00:00:00Z');
	`); err != nil {
		t.Fatalf("create prefixed schema: %v", err)
	}
	if err := migrateSQLiteEmailVerificationOwnersForTables(db, "usr_email_verifications", "usr_users", "usr_"); err != nil {
		t.Fatalf("migrate prefixed schema: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO usr_email_verifications (token_hash, user_type, user_id, email, expires_at) VALUES ('admin-digest', 'admin', 81, 'admin@example.test', '2026-01-03T00:00:00Z')`); err != nil {
		t.Fatalf("insert prefixed admin verification: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM usr_email_verifications`).Scan(&count); err != nil {
		t.Fatalf("count prefixed verification rows: %v", err)
	}
	if count != 2 {
		t.Fatalf("verification rows = %d, want 2", count)
	}
}
