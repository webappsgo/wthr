package database

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateUserRolesStopsWithoutBackfillOnUnknownLegacySlug(t *testing.T) {
	configDir := t.TempDir()
	configText := "server:\n  users:\n    roles:\n      available: [admin, moderator, user, reviewer]\n      permissions:\n        reviewer: [read, write]\n"
	if err := os.WriteFile(filepath.Join(configDir, "server.yml"), []byte(configText), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CONFIG_DIR", configDir)
	db, err := sql.Open("sqlite", memDSN("userrolemigration"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(UsersSchema); err != nil {
		t.Fatalf("create user schema: %v", err)
	}
	if err := migrateUserRoles(db, "", false); err != nil {
		t.Fatalf("seed configured roles: %v", err)
	}
	if _, err := db.Exec(`ALTER TABLE users ADD COLUMN role TEXT DEFAULT 'user'`); err != nil {
		t.Fatalf("add legacy role column: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO users (username,email,password,role,role_id) VALUES ('alice','alice@example.test','hash','reviewer',3),('bob','bob@example.test','hash','missing',3)`); err != nil {
		t.Fatalf("insert legacy role rows: %v", err)
	}
	err = migrateUserRoles(db, "", true)
	if err == nil || !strings.Contains(err.Error(), `legacy user role "missing" has no configured definition`) {
		t.Fatalf("unknown legacy role error = %v", err)
	}
	var reviewerRoleID int64
	if err := db.QueryRow(`SELECT id FROM server_roles WHERE name='reviewer'`).Scan(&reviewerRoleID); err != nil {
		t.Fatal(err)
	}
	var aliceRoleID int64
	if err := db.QueryRow(`SELECT role_id FROM users WHERE username='alice'`).Scan(&aliceRoleID); err != nil {
		t.Fatal(err)
	}
	if aliceRoleID == reviewerRoleID {
		t.Fatal("migration partially backfilled an account before detecting an unknown role")
	}
	if _, err := db.Exec(`DELETE FROM users WHERE username='bob'`); err != nil {
		t.Fatal(err)
	}
	if err := migrateUserRoles(db, "", true); err != nil {
		t.Fatalf("backfill recognized custom role: %v", err)
	}
	if err := db.QueryRow(`SELECT role_id FROM users WHERE username='alice'`).Scan(&aliceRoleID); err != nil {
		t.Fatal(err)
	}
	if aliceRoleID != reviewerRoleID {
		t.Fatalf("reviewer role id = %d, want %d", aliceRoleID, reviewerRoleID)
	}
}

func TestUnknownLegacyRoleDoesNotReceiveDefaultPermissions(t *testing.T) {
	setDatabaseTestConfig(t)
	db, err := sql.Open("sqlite", memDSN("userroleunknown"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE server_roles (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE NOT NULL, permissions_json TEXT NOT NULL DEFAULT '[]', builtin INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0);
		CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL, role TEXT DEFAULT 'user');
		INSERT INTO users (username, role) VALUES ('legacy', 'unrecognized');
	`); err != nil {
		t.Fatalf("create legacy role schema: %v", err)
	}
	backfill, err := migrateSQLiteUserRoleID(db)
	if err != nil || !backfill {
		t.Fatalf("add role_id column = %t, %v; want migration", backfill, err)
	}
	if err := migrateUserRoles(db, "", backfill); err == nil {
		t.Fatal("migration accepted an unrecognized legacy role")
	}
	var roleID sql.NullInt64
	if err := db.QueryRow(`SELECT role_id FROM users WHERE username='legacy'`).Scan(&roleID); err != nil {
		t.Fatal(err)
	}
	if roleID.Valid {
		t.Fatalf("unrecognized role received role_id %d before migration failure", roleID.Int64)
	}
}
