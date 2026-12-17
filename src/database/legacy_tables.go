package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
)

// legacyRename maps a table name used before AI.md requirements naming to its
// canonical name.
type legacyRename struct {
	oldName string
	newName string
}

// serverLegacyRenames are the server.db tables whose canonical names dropped the
// server_ prefix. None of them carries a foreign key, so a plain rename keeps the
// data and every index.
var serverLegacyRenames = []legacyRename{
	{"server_rate_limits", "rate_limits"},
	{"server_audit_log", "audit_log"},
	{"server_scheduler_state", "scheduler_tasks"},
	{"server_scheduler_history", "scheduler_history"},
	{"server_backup_history", "backups"},
}

// usersLegacyRenames are the users.db tables whose canonical names dropped the
// user_ prefix (user_tokens is not here: it becomes the unified tokens table by
// copy, see migrateLegacyTokens). SQLite rewrites the foreign keys of child tables when a parent is
// renamed, so the whole family keeps its references.
var usersLegacyRenames = []legacyRename{
	{"user_accounts", "users"},
	{"user_password_resets", "password_resets"},
	{"user_email_verifications", "email_verifications"},
}

// sqliteTableExists reports whether name is a table in db.
func sqliteTableExists(db *sql.DB, name string) (bool, error) {
	var count int
	err := QueryRowContext(context.Background(), db, TimeoutSimpleSelect,
		"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("check table %s: %w", name, err)
	}
	return count > 0, nil
}

// migrateLegacyClusterState copies rows from the pre-PART-12 table while
// retaining the source table for rollback and external readers.
func migrateLegacyClusterState(db *sql.DB) error {
	exists, err := sqliteTableExists(db, "server_cluster_state")
	if err != nil || !exists {
		return err
	}
	columns, err := sqliteColumns(db, "server_cluster_state")
	if err != nil {
		return err
	}
	hasColumn := func(name string) bool {
		for _, column := range columns {
			if strings.EqualFold(column, name) {
				return true
			}
		}
		return false
	}
	if !hasColumn("key") || !hasColumn("value") {
		return fmt.Errorf("legacy server_cluster_state is missing key or value columns")
	}
	nodeID, updatedAt := "''", "CURRENT_TIMESTAMP"
	if hasColumn("node_id") {
		nodeID = "COALESCE(node_id, '')"
	}
	if hasColumn("updated_at") {
		updatedAt = "COALESCE(updated_at, CURRENT_TIMESTAMP)"
	}
	_, err = ExecContext(context.Background(), db, TimeoutMigration,
		"INSERT OR IGNORE INTO cluster_state (key, node_id, value, updated_at) SELECT key, "+nodeID+", COALESCE(value, 'null'), "+updatedAt+" FROM server_cluster_state")
	if err != nil {
		return fmt.Errorf("copy legacy server_cluster_state rows: %w", err)
	}
	return nil
}

// renameLegacyTables renames every legacy table that still exists while its
// canonical name is free. It runs before the base schema so the schema's
// CREATE TABLE IF NOT EXISTS finds the renamed table and leaves it alone. It is
// idempotent: once a table is renamed the legacy name no longer exists.
func renameLegacyTables(db *sql.DB, renames []legacyRename) error {
	for _, rename := range renames {
		oldExists, err := sqliteTableExists(db, rename.oldName)
		if err != nil {
			return err
		}
		if !oldExists {
			continue
		}
		newExists, err := sqliteTableExists(db, rename.newName)
		if err != nil {
			return err
		}
		if newExists {
			continue
		}
		if _, err := ExecContext(context.Background(), db, TimeoutMigration,
			fmt.Sprintf("ALTER TABLE %s RENAME TO %s", rename.oldName, rename.newName)); err != nil {
			return fmt.Errorf("rename %s to %s: %w", rename.oldName, rename.newName, err)
		}
	}
	return nil
}

// sqliteColumns returns the column names of table in declaration order.
func sqliteColumns(db *sql.DB, table string) ([]string, error) {
	rows, err := QueryContext(context.Background(), db, TimeoutSimpleSelect, fmt.Sprintf("PRAGMA table_info(%s)", table))
	if err != nil {
		return nil, fmt.Errorf("inspect %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()

	var columns []string
	for rows.Next() {
		var cid int
		var name, columnType string
		var notNull, pk int
		var defaultValue sql.NullString
		if err := rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return nil, fmt.Errorf("scan %s columns: %w", table, err)
		}
		columns = append(columns, name)
	}
	return columns, rows.Err()
}

// tableRowCount returns the number of rows in table.
func tableRowCount(db *sql.DB, table string) (int, error) {
	var count int
	err := QueryRowContext(context.Background(), db, TimeoutSimpleSelect, "SELECT COUNT(*) FROM "+table).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("count %s: %w", table, err)
	}
	return count, nil
}

// copyLegacyRows copies the rows of srcTable in src into dstTable in dst. Source
// columns are mapped to destination columns through columnMap (a source column
// absent from the map keeps its name); a source column without a destination
// column is skipped, and fixed supplies constant values for destination columns
// the source lacks. skipColumns names source columns that must not be copied.
// With onlyIfEmpty the copy is skipped when the destination already holds rows,
// so it only ever seeds an empty table and is safe to run on every startup;
// without it rows are appended and INSERT OR IGNORE absorbs duplicates. where,
// when not empty, restricts the source rows.
func copyLegacyRows(src, dst *sql.DB, srcTable, dstTable string, columnMap map[string]string, fixed map[string]interface{}, skipColumns map[string]bool, where string, onlyIfEmpty bool) (int, error) {
	if dstTable == "passkeys" && srcTable == "user_passkeys" {
		return migrateLegacyPerKindPasskeys(src, dst, srcTable, "user", "user_id", []string{"user_webauthn_users", "usr_webauthn_users"}, "")
	}
	srcExists, err := sqliteTableExists(src, srcTable)
	if err != nil || !srcExists {
		return 0, err
	}

	if onlyIfEmpty {
		existing, err := tableRowCount(dst, dstTable)
		if err != nil || existing > 0 {
			return 0, err
		}
	}

	srcColumns, err := sqliteColumns(src, srcTable)
	if err != nil {
		return 0, err
	}
	dstColumns, err := sqliteColumns(dst, dstTable)
	if err != nil {
		return 0, err
	}
	dstSet := make(map[string]bool, len(dstColumns))
	for _, column := range dstColumns {
		dstSet[column] = true
	}

	var selectColumns, insertColumns []string
	for _, column := range srcColumns {
		if skipColumns[column] {
			continue
		}
		target := column
		if mapped, ok := columnMap[column]; ok {
			target = mapped
		}
		if !dstSet[target] {
			continue
		}
		selectColumns = append(selectColumns, column)
		insertColumns = append(insertColumns, target)
	}
	if len(selectColumns) == 0 {
		return 0, nil
	}

	fixedNames := make([]string, 0, len(fixed))
	fixedValues := make([]interface{}, 0, len(fixed))
	for name, value := range fixed {
		if dstSet[name] {
			fixedNames = append(fixedNames, name)
			fixedValues = append(fixedValues, value)
		}
	}

	query := "SELECT " + strings.Join(selectColumns, ", ") + " FROM " + srcTable
	if where != "" {
		query += " WHERE " + where
	}
	rows, err := QueryContext(context.Background(), src, TimeoutBulk, query)
	if err != nil {
		return 0, fmt.Errorf("read %s: %w", srcTable, err)
	}
	defer func() { _ = rows.Close() }()

	allColumns := append(append([]string{}, insertColumns...), fixedNames...)
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(allColumns)), ", ")
	insert := "INSERT OR IGNORE INTO " + dstTable + " (" + strings.Join(allColumns, ", ") + ") VALUES (" + placeholders + ")"

	copied := 0
	for rows.Next() {
		values := make([]interface{}, len(selectColumns))
		pointers := make([]interface{}, len(selectColumns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return copied, fmt.Errorf("scan %s: %w", srcTable, err)
		}
		args := append(append([]interface{}{}, values...), fixedValues...)
		if _, err := ExecContext(context.Background(), dst, TimeoutWrite, insert, args...); err != nil {
			return copied, fmt.Errorf("copy %s row into %s: %w", srcTable, dstTable, err)
		}
		copied++
	}
	if err := rows.Err(); err != nil {
		return copied, fmt.Errorf("iterate %s: %w", srcTable, err)
	}
	return copied, nil
}

// migrateLegacyAdminTables carries Server Admin data forward from server.db to
// users.db, where AI.md requirements places it, and merges the former per-account-type
// passkey tables into the single passkeys table. Nothing is dropped: the legacy
// tables stay in place, and once the admin credentials have been copied their
// password and API token hashes are blanked so no stale secret remains. The copy
// only seeds empty destination tables, so it is idempotent.
func migrateLegacyAdminTables(serverDB, usersDB *sql.DB) error {
	if err := migrateLegacyJoinTokens(serverDB); err != nil {
		return fmt.Errorf("migrate legacy cluster join tokens: %w", err)
	}

	const legacyCredentials = "server_admin_credentials"

	credentialsExist, err := sqliteTableExists(serverDB, legacyCredentials)
	if err != nil {
		return err
	}

	if credentialsExist {
		copied, err := copyLegacyRows(serverDB, usersDB, legacyCredentials, "admins", nil, nil, nil, "password_hash != ''", true)
		if err != nil {
			return err
		}
		if _, err := migrateLegacyPerKindPasskeys(serverDB, usersDB, "server_admin_passkeys", "admin", "admin_id", []string{"admin_webauthn_users", "server_admin_webauthn_users"},
			"admin_id IN (SELECT id FROM server_admin_credentials WHERE password_hash != '')"); err != nil {
			return err
		}
		if copied > 0 {
			if err := copyLegacyAdminTokens(serverDB, usersDB, legacyCredentials); err != nil {
				return err
			}
			if _, err := ExecContext(context.Background(), serverDB, TimeoutWrite,
				"UPDATE "+legacyCredentials+" SET password_hash = '', api_token_hash = NULL, api_token_prefix = NULL"); err != nil {
				return fmt.Errorf("blank legacy admin credentials: %w", err)
			}
		}

		sameShape := []string{"server_admin_preferences:admin_preferences", "server_admin_invites:admin_invites",
			"server_admin_notifications:admin_notifications", "server_admin_notification_preferences:admin_notification_preferences"}
		for _, pair := range sameShape {
			names := strings.SplitN(pair, ":", 2)
			if _, err := copyLegacyRows(serverDB, usersDB, names[0], names[1], nil, nil, nil, "", true); err != nil {
				return err
			}
		}
	}

	if err := migrateLegacyUserTokens(usersDB); err != nil {
		return err
	}

	skipID := map[string]bool{"id": true}
	if _, err := copyLegacyRows(usersDB, usersDB, "user_passkeys", "passkeys",
		nil, map[string]interface{}{"user_type": "user"}, skipID, "", false); err != nil {
		return err
	}

	return nil
}

// migrateLegacyJoinTokens replaces any retained plaintext join-token values in
// both the legacy and canonical tables with their SHA-256 identity. The token
// hash remains usable for joins, while neither database table retains the
// enrollment secret.
func migrateLegacyJoinTokens(db *sql.DB) error {
	if db == nil {
		return nil
	}
	if isSQLiteDB(db) {
		exists, err := sqliteTableExists(db, "server_join_tokens")
		if err != nil || !exists {
			return err
		}
	}

	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return fmt.Errorf("begin token-hash transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	type joinToken struct {
		value string
		hash  sql.NullString
	}
	rows, err := QueryContext(context.Background(), tx, TimeoutBulk,
		`SELECT token, token_hash FROM server_join_tokens WHERE token IS NOT NULL AND token <> ''`)
	if err != nil {
		return fmt.Errorf("read legacy join tokens: %w", err)
	}
	tokens := make([]joinToken, 0)
	for rows.Next() {
		var token joinToken
		if err := rows.Scan(&token.value, &token.hash); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan legacy join token: %w", err)
		}
		tokens = append(tokens, token)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate legacy join tokens: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close legacy join token rows: %w", err)
	}

	for _, token := range tokens {
		hash := token.hash.String
		if !token.hash.Valid || hash == "" {
			digest := sha256.Sum256([]byte(token.value))
			hash = hex.EncodeToString(digest[:])
		}
		if _, err := ExecContext(context.Background(), tx, TimeoutWrite,
			`UPDATE server_join_tokens SET token_hash = ?, token = ? WHERE token = ?`, hash, hash, token.value); err != nil {
			return fmt.Errorf("hash legacy join token: %w", err)
		}
		if _, err := ExecContext(context.Background(), tx, TimeoutWrite,
			`UPDATE cluster_join_tokens SET token_hash = ?, token = ? WHERE token = ?`, hash, hash, token.value); err != nil {
			return fmt.Errorf("hash canonical join token: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit token-hash transaction: %w", err)
	}
	return nil
}

// copyLegacyAdminSessions carries the rows of the former server_admin_sessions
// table into admin_sessions. The legacy table keeps a foreign key to the legacy
// admin credentials, which would reject sessions of admins created after the
// move, so its rows are copied instead of the table being renamed.
func copyLegacyAdminSessions(serverDB *sql.DB) error {
	_, err := copyLegacyRows(serverDB, serverDB, "server_admin_sessions", "admin_sessions", nil, nil, nil, "", true)
	return err
}

// copyLegacyAdminTokens moves the single API token each legacy admin row carried
// into the unified tokens table as the admin's "default" token, keeping the stored
// hash and display prefix so existing tokens keep working.
func copyLegacyAdminTokens(serverDB, usersDB *sql.DB, legacyCredentials string) error {
	rows, err := QueryContext(context.Background(), serverDB, TimeoutBulk, `
		SELECT id, api_token_hash, COALESCE(NULLIF(api_token_prefix, ''), 'adm_'), created_at
		FROM `+legacyCredentials+`
		WHERE api_token_hash IS NOT NULL AND api_token_hash != '' AND password_hash != ''
	`)
	if err != nil {
		return fmt.Errorf("read legacy admin tokens: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var adminID int64
		var tokenHash, tokenPrefix string
		var createdAt interface{}
		if err := rows.Scan(&adminID, &tokenHash, &tokenPrefix, &createdAt); err != nil {
			return fmt.Errorf("scan legacy admin token: %w", err)
		}
		if _, err := ExecContext(context.Background(), usersDB, TimeoutWrite, `
			INSERT OR IGNORE INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, created_at)
			VALUES ('admin', ?, 'default', ?, ?, '', 'global', COALESCE(?, CURRENT_TIMESTAMP))
		`, adminID, tokenHash, tokenPrefix, createdAt); err != nil {
			return fmt.Errorf("copy legacy admin token: %w", err)
		}
	}
	return rows.Err()
}

// migrateLegacyUserTokens copies the former user_tokens table into the unified
// tokens table as user-owned tokens, then marks each legacy hash as migrated so
// the legacy table no longer holds a usable secret and a later start never copies
// it again. Rows without a name get a stable generated one.
func migrateLegacyUserTokens(usersDB *sql.DB) error {
	exists, err := sqliteTableExists(usersDB, "user_tokens")
	if err != nil || !exists {
		return err
	}

	if _, err := ExecContext(context.Background(), usersDB, TimeoutBulk, `
		INSERT OR IGNORE INTO tokens (owner_type, owner_id, name, token_hash, token_prefix, token_last4, scope, expires_at, last_used_at, last_used_ip, created_at)
		SELECT 'user', user_id, COALESCE(NULLIF(name, ''), 'token-' || id), token_hash, token_prefix, '',
			COALESCE(NULLIF(scopes, ''), 'global'), expires_at, last_used_at, last_used_ip, created_at
		FROM user_tokens
		WHERE token_hash NOT LIKE 'migrated:%'
	`); err != nil {
		return fmt.Errorf("copy legacy user tokens: %w", err)
	}

	if _, err := ExecContext(context.Background(), usersDB, TimeoutBulk,
		"UPDATE user_tokens SET token_hash = 'migrated:' || id WHERE token_hash NOT LIKE 'migrated:%'"); err != nil {
		return fmt.Errorf("blank legacy user tokens: %w", err)
	}
	return nil
}
