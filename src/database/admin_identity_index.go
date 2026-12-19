package database

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"strings"
)

var identityTablePattern = regexp.MustCompile(`^(?:usr_)?(?:admins|users)$`)

func migrateAdminExternalIdentityIndex(db *sql.DB, driver, table string) error {
	return migrateExternalIdentityIndex(db, driver, table, "admin")
}

func migrateUserExternalIdentityIndex(db *sql.DB, driver, table string) error {
	return migrateExternalIdentityIndex(db, driver, table, "user")
}

func migrateExternalIdentityIndex(db *sql.DB, driver, table, accountKind string) error {
	if !identityTablePattern.MatchString(table) || (accountKind != "admin" && accountKind != "user") {
		return fmt.Errorf("invalid external identity index target")
	}
	driver = normalizeRemoteDriver(driver)
	tableName := strings.TrimPrefix(table, "usr_")
	index := "idx_" + tableName + "_source_external"
	if strings.HasPrefix(table, "usr_") && driver != "mysql" && driver != "mssql" {
		index = "usr_" + index
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()

	var duplicates int
	query := `SELECT COUNT(*) FROM (SELECT source, external_id FROM ` + table + ` WHERE external_id IS NOT NULL GROUP BY source, external_id HAVING COUNT(*) > 1)`
	if err := db.QueryRowContext(ctx, query).Scan(&duplicates); err != nil {
		return fmt.Errorf("count duplicate external admin identities: %w", err)
	}

	exists, unique, err := adminIdentityIndexState(ctx, db, driver, table, index)
	if err != nil {
		return fmt.Errorf("inspect external admin identity index: %w", err)
	}
	if unique {
		return nil
	}
	if duplicates > 0 {
		log.Printf("WARN: external %s identity index not enforced; %d duplicated pairs remain in %s", accountKind, duplicates, table)
		return nil
	}
	if exists {
		if err := dropAdminIdentityIndex(ctx, db, driver, table, index); err != nil {
			return fmt.Errorf("replace non-unique external admin identity index: %w", err)
		}
	}
	if err := createAdminIdentityIndex(ctx, db, driver, table, index); err != nil {
		return fmt.Errorf("create unique external admin identity index: %w", err)
	}
	return nil
}

func adminIdentityIndexState(ctx context.Context, db *sql.DB, driver, table, index string) (exists, unique bool, err error) {
	switch driver {
	case "sqlite", "libsql":
		rows, queryErr := db.QueryContext(ctx, `PRAGMA index_list(`+table+`)`)
		if queryErr != nil {
			return false, false, queryErr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var seq, isUnique, partial int
			var name, origin string
			if scanErr := rows.Scan(&seq, &name, &isUnique, &origin, &partial); scanErr != nil {
				return false, false, scanErr
			}
			if name == index {
				return true, isUnique == 1, nil
			}
		}
		return false, false, rows.Err()
	case "mysql":
		var nonUnique sql.NullInt64
		err := db.QueryRowContext(ctx, `SELECT MIN(non_unique) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`, table, index).Scan(&nonUnique)
		return nonUnique.Valid, nonUnique.Valid && nonUnique.Int64 == 0, err
	case "postgres":
		var definition sql.NullString
		err := db.QueryRowContext(ctx, `SELECT indexdef FROM pg_indexes WHERE schemaname = current_schema() AND indexname = $1`, index).Scan(&definition)
		if err == sql.ErrNoRows {
			return false, false, nil
		}
		return definition.Valid, definition.Valid && strings.Contains(strings.ToUpper(definition.String), "CREATE UNIQUE INDEX"), err
	case "mssql":
		var isUnique sql.NullBool
		err := db.QueryRowContext(ctx, `SELECT is_unique FROM sys.indexes WHERE object_id = OBJECT_ID(@p1) AND name = @p2`, table, index).Scan(&isUnique)
		if err == sql.ErrNoRows {
			return false, false, nil
		}
		return isUnique.Valid, isUnique.Valid && isUnique.Bool, err
	default:
		return false, false, fmt.Errorf("unsupported database driver")
	}
}

func dropAdminIdentityIndex(ctx context.Context, db *sql.DB, driver, table, index string) error {
	query := `DROP INDEX IF EXISTS ` + index
	switch driver {
	case "mysql":
		query = `DROP INDEX ` + index + ` ON ` + table
	case "mssql":
		query = `DROP INDEX ` + index + ` ON ` + table
	}
	_, err := db.ExecContext(ctx, query)
	return err
}

func createAdminIdentityIndex(ctx context.Context, db *sql.DB, driver, table, index string) error {
	query := `CREATE UNIQUE INDEX ` + index + ` ON ` + table + ` (source, external_id)`
	if driver != "mysql" {
		query += ` WHERE external_id IS NOT NULL`
	}
	_, err := db.ExecContext(ctx, query)
	return err
}
