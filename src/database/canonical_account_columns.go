package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

type canonicalColumnRename struct {
	oldName string
	newName string
}

// migrateCanonicalAccountColumns applies specification-owned column renames.
func migrateCanonicalAccountColumns(db *sql.DB, driver, prefix string) error {
	if db == nil {
		return fmt.Errorf("account database is unavailable")
	}
	for _, table := range []struct {
		name    string
		renames []canonicalColumnRename
	}{
		{name: prefix + "admins", renames: []canonicalColumnRename{{"password_hash", "password"}}},
		{name: prefix + "users", renames: []canonicalColumnRename{{"password_hash", "password"}, {"email_verified", "verified"}, {"is_active", "enabled"}}},
	} {
		for _, rename := range table.renames {
			oldExists, err := remoteColumnExists(db, driver, table.name, rename.oldName)
			if err != nil {
				return fmt.Errorf("inspect legacy account column %s.%s: %w", table.name, rename.oldName, err)
			}
			newExists, err := remoteColumnExists(db, driver, table.name, rename.newName)
			if err != nil {
				return fmt.Errorf("inspect canonical account column %s.%s: %w", table.name, rename.newName, err)
			}
			if !oldExists {
				if !newExists {
					return fmt.Errorf("account table %s has neither %s nor %s", table.name, rename.oldName, rename.newName)
				}
				continue
			}
			if newExists {
				return fmt.Errorf("account table %s has both legacy %s and canonical %s columns", table.name, rename.oldName, rename.newName)
			}
			query := "ALTER TABLE " + quoteCanonicalAccountTable(driver, table.name) + " RENAME COLUMN " + rename.oldName + " TO " + rename.newName
			if normalizeRemoteDriver(driver) == "mssql" {
				query = "EXEC sp_rename N'dbo." + table.name + "." + rename.oldName + "', N'" + rename.newName + "', 'COLUMN'"
			}
			if _, err := db.ExecContext(context.Background(), query); err != nil {
				return fmt.Errorf("rename account column %s.%s to %s: %w", table.name, rename.oldName, rename.newName, err)
			}
		}
	}
	return nil
}

func quoteCanonicalAccountTable(driver, table string) string {
	if normalizeRemoteDriver(driver) == "mssql" {
		return "dbo." + table
	}
	return table
}

func canonicalAccountDriver(db *sql.DB) string {
	driver := RemoteDatabaseDialect(db)
	if strings.TrimSpace(driver) == "" {
		return "sqlite"
	}
	return driver
}
