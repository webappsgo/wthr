package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

type MigrationStep struct {
	Version string
	Apply   func(*DualDB) error
}

var migrationSteps = []MigrationStep{}

func RunMigrations(db *DualDB) error {
	if len(migrationSteps) == 0 {
		return nil
	}
	if db == nil || db.GetServerStore() == nil {
		return errors.New("server database is unavailable for migrations")
	}
	store := db.GetServerStore()
	var current string
	err := QueryRowContext(context.Background(), store, TimeoutSimpleSelect, `SELECT value FROM server_state WHERE id = ?`, "server.spec_version").Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("read installed specification version: %w", err)
	}
	return runMigrationSteps(db, current, migrationSteps)
}

func runMigrationSteps(db *DualDB, current string, steps []MigrationStep) error {
	for index, step := range steps {
		if len(step.Version) != 12 || step.Apply == nil || index > 0 && steps[index-1].Version >= step.Version {
			return fmt.Errorf("invalid or unordered migration step at index %d", index)
		}
		if step.Version <= current {
			continue
		}
		if err := step.Apply(db); err != nil {
			return fmt.Errorf("apply migration for specification %s: %w", step.Version, err)
		}
		if db == nil || db.GetServerStore() == nil {
			return errors.New("server database is unavailable after migration")
		}
		if _, err := ExecContext(context.Background(), db.GetServerStore(), TimeoutWrite, `INSERT INTO server_state (id, value, updated_at) VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, "server.spec_version", step.Version, time.Now().UTC().Unix()); err != nil {
			return fmt.Errorf("record migration version %s: %w", step.Version, err)
		}
		current = step.Version
	}
	return nil
}
