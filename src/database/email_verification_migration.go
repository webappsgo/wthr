package database

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
)

// migrateSQLiteEmailVerificationOwners removes the legacy users-only foreign
// key so verification rows can safely reference either users or admins.
func migrateSQLiteEmailVerificationOwners(db *sql.DB) error {
	return migrateSQLiteEmailVerificationOwnersForTables(db, "email_verifications", "users", "")
}

func migrateSQLiteEmailVerificationOwnersForTables(db *sql.DB, tableName, usersTable, indexPrefix string) error {
	if !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(tableName) || !regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`).MatchString(usersTable) || !regexp.MustCompile(`^[a-zA-Z_]*$`).MatchString(indexPrefix) {
		return fmt.Errorf("invalid table identifier for email verification owner migration")
	}
	rows, err := db.QueryContext(context.Background(), `PRAGMA foreign_key_list(`+tableName+`)`)
	if err != nil {
		return fmt.Errorf("inspect email verification foreign keys: %w", err)
	}
	hasOwnerForeignKey := false
	for rows.Next() {
		var id, sequence int
		var table, from, to, onUpdate, onDelete, match string
		if err := rows.Scan(&id, &sequence, &table, &from, &to, &onUpdate, &onDelete, &match); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read email verification foreign key: %w", err)
		}
		if table == usersTable && from == "user_id" {
			hasOwnerForeignKey = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if !hasOwnerForeignKey {
		return nil
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("begin email verification owner migration: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	migrationTable := tableName + "_owner_migration"
	createTable := `CREATE TABLE ` + migrationTable + ` (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash TEXT,
		user_type TEXT NOT NULL DEFAULT 'user',
		user_id INTEGER NOT NULL,
		email TEXT NOT NULL,
		purpose TEXT NOT NULL DEFAULT 'account',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		expires_at DATETIME NOT NULL,
		verified_at DATETIME,
		token TEXT UNIQUE,
		used_at DATETIME
	)`
	if _, err := tx.ExecContext(context.Background(), createTable); err != nil {
		return fmt.Errorf("create owner-aware email verification table: %w", err)
	}
	if _, err := tx.ExecContext(context.Background(), `
		INSERT INTO `+migrationTable+`
			(id, token_hash, user_type, user_id, email, purpose, created_at, expires_at, verified_at, token, used_at)
		SELECT id, COALESCE(token_hash, token), COALESCE(user_type, 'user'), user_id,
			email, COALESCE(purpose, 'account'), created_at, expires_at,
			COALESCE(verified_at, used_at), token, used_at
		FROM `+tableName+`
	`); err != nil {
		return fmt.Errorf("copy email verification rows: %w", err)
	}
	if _, err := tx.ExecContext(context.Background(), `DROP TABLE `+tableName); err != nil {
		return fmt.Errorf("replace legacy email verification table: %w", err)
	}
	if _, err := tx.ExecContext(context.Background(), `ALTER TABLE `+migrationTable+` RENAME TO `+tableName); err != nil {
		return fmt.Errorf("rename owner-aware email verification table: %w", err)
	}
	for _, statement := range []string{
		`CREATE INDEX IF NOT EXISTS ` + indexPrefix + `idx_email_verify_token ON ` + tableName + `(token)`,
		`CREATE INDEX IF NOT EXISTS ` + indexPrefix + `idx_email_verify_user ON ` + tableName + `(user_id)`,
		`CREATE INDEX IF NOT EXISTS ` + indexPrefix + `idx_email_verify_expires ON ` + tableName + `(expires_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS ` + indexPrefix + `idx_email_verifications_token_hash ON ` + tableName + `(token_hash)`,
		`CREATE INDEX IF NOT EXISTS ` + indexPrefix + `idx_email_verifications_owner ON ` + tableName + `(user_type, user_id, purpose)`,
	} {
		if _, err := tx.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("recreate email verification index: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit email verification owner migration: %w", err)
	}
	return nil
}

func migrateRemoteEmailVerificationOwners(db *sql.DB, driver, tableName string) error {
	if strings.EqualFold(driver, "libsql") {
		return migrateSQLiteEmailVerificationOwnersForTables(db, tableName, "usr_users", "usr_")
	}
	var query string
	switch strings.ToLower(driver) {
	case "postgres", "postgresql":
		query = `SELECT tc.constraint_name FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage kcu ON tc.constraint_name = kcu.constraint_name AND tc.table_schema = kcu.table_schema
			JOIN information_schema.constraint_column_usage ccu ON ccu.constraint_name = tc.constraint_name AND ccu.table_schema = tc.table_schema
			WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_name = $1 AND kcu.column_name = 'user_id' AND ccu.table_name = 'usr_users'`
	case "mysql", "mariadb":
		query = `SELECT CONSTRAINT_NAME FROM information_schema.KEY_COLUMN_USAGE
			WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_NAME = 'user_id' AND REFERENCED_TABLE_NAME = 'usr_users'`
	case "mssql", "sqlserver":
		query = `SELECT fk.name FROM sys.foreign_keys fk
			JOIN sys.foreign_key_columns fkc ON fk.object_id = fkc.constraint_object_id
			JOIN sys.columns src ON src.object_id = fkc.parent_object_id AND src.column_id = fkc.parent_column_id
			JOIN sys.tables src_table ON src_table.object_id = fk.parent_object_id
			JOIN sys.tables dst_table ON dst_table.object_id = fk.referenced_object_id
			WHERE src_table.name = @p1 AND src.name = 'user_id' AND dst_table.name = 'usr_users'`
	default:
		return fmt.Errorf("unsupported remote database driver %q for email verification owner migration", driver)
	}
	rows, err := db.QueryContext(context.Background(), query, tableName)
	if err != nil {
		return fmt.Errorf("inspect remote email verification owner constraints: %w", err)
	}
	var constraints []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		constraints = append(constraints, name)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, name := range constraints {
		if strings.ContainsAny(name, "`\"[]") || strings.TrimSpace(name) != name {
			return fmt.Errorf("unexpected remote constraint identifier")
		}
		var statement string
		switch strings.ToLower(driver) {
		case "mysql", "mariadb":
			statement = "ALTER TABLE `" + tableName + "` DROP FOREIGN KEY `" + name + "`"
		case "mssql", "sqlserver":
			statement = "ALTER TABLE [" + tableName + "] DROP CONSTRAINT [" + name + "]"
		default:
			statement = `ALTER TABLE "` + tableName + `" DROP CONSTRAINT "` + name + `"`
		}
		if _, err := db.ExecContext(context.Background(), statement); err != nil {
			return fmt.Errorf("drop remote users-only email verification constraint: %w", err)
		}
	}
	return nil
}
