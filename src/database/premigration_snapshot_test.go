package database

import (
	"testing"
	"time"
)

func TestLibSQLPreMigrationSnapshotCopiesRowsAndDoesNotReplace(t *testing.T) {
	db := openMemDB(t, "libsql_premigration_snapshot")
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, name TEXT); INSERT INTO users VALUES (1, 'Ada')`); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 3, 15, 0, 0, time.UTC)
	if err := createLibSQLPreMigrationSnapshot(db, "users", now); err != nil {
		t.Fatal(err)
	}
	name := `users_premigration_20261220T031500Z`
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM "` + name + `"`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("snapshot row count = %d, err = %v", count, err)
	}
	if _, err := db.Exec(`UPDATE users SET name = 'Grace' WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := createLibSQLPreMigrationSnapshot(db, "users", now); err == nil {
		t.Fatal("repeated timestamp unexpectedly replaced an existing snapshot")
	}
	var nameValue string
	if err := db.QueryRow(`SELECT name FROM "` + name + `" WHERE id = 1`).Scan(&nameValue); err != nil || nameValue != "Ada" {
		t.Fatalf("existing snapshot changed: name=%q err=%v", nameValue, err)
	}
}

func TestPruneLibSQLPreMigrationSnapshots(t *testing.T) {
	db := openMemDB(t, "libsql_premigration_prune")
	for _, name := range []string{
		"users_premigration_20261201T031500Z",
		"users_premigration_20261215T031500Z",
		"unrelated_table",
		"users_premigration_badstamp",
	} {
		if _, err := db.Exec(`CREATE TABLE "` + name + `" (id INTEGER)`); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 12, 13, 3, 15, 0, 0, time.UTC)
	if err := pruneLibSQLPreMigrationSnapshots(db, cutoff); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{
		"users_premigration_20261201T031500Z": false,
		"users_premigration_20261215T031500Z": true,
		"unrelated_table":                     true,
		"users_premigration_badstamp":         true,
	} {
		var count int
		err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&count)
		if err != nil || (count == 1) != want {
			t.Errorf("table %q exists=%v, err=%v; want %v", name, count == 1, err, want)
		}
	}
}
