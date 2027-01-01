package database

import (
	"path/filepath"
	"testing"
)

func TestRunMigrationStepsAppliesFixtureAboveStoredVersion(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "server.db"), 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, statement := range []string{
		`CREATE TABLE server_state (id TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at INTEGER NOT NULL)`,
		`CREATE TABLE migration_fixture (value TEXT NOT NULL)`,
		`INSERT INTO server_state (id, value, updated_at) VALUES ('server.spec_version', '202612311100', 0)`,
	} {
		if _, err := store.DB().Exec(statement); err != nil {
			t.Fatalf("initialize migration fixture: %v", err)
		}
	}
	db := &DualDB{serverStore: store}
	applied := 0
	steps := []MigrationStep{{
		Version: "202612311200",
		Apply: func(db *DualDB) error {
			applied++
			_, err := db.GetServerStore().DB().Exec(`INSERT INTO migration_fixture (value) VALUES ('applied')`)
			return err
		},
	}}
	if err := runMigrationSteps(db, "202612311100", steps); err != nil {
		t.Fatalf("runMigrationSteps(): %v", err)
	}
	if applied != 1 {
		t.Fatalf("fixture migration applied %d times, want 1", applied)
	}
	var value, version string
	if err := store.DB().QueryRow(`SELECT value FROM migration_fixture`).Scan(&value); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRow(`SELECT value FROM server_state WHERE id='server.spec_version'`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if value != "applied" || version != "202612311200" {
		t.Fatalf("fixture result = (%q, %q), want (applied, 202612311200)", value, version)
	}
	if err := runMigrationSteps(db, version, steps); err != nil {
		t.Fatalf("rerun completed migration: %v", err)
	}
	if applied != 1 {
		t.Fatalf("completed fixture migration applied %d times, want 1", applied)
	}
}

func TestRunMigrationsWithEmptyListDoesNotRequireDatabase(t *testing.T) {
	if err := RunMigrations(nil); err != nil {
		t.Fatalf("RunMigrations(nil) with empty migration list: %v", err)
	}
}
