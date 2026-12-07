package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/config"
	"github.com/webappsgo/wthr/src/util"
)

type legacyTOTPValue struct {
	accountID           int64
	secret              string
	enabled             bool
	pendingAt           interface{}
	pendingTimeIsExpiry bool
	state               string
}

type legacyTOTPColumns struct {
	secret, enabled, pending string
}

// migrateLegacyTOTPCredentials copies stored credentials before clearing the
// old fields. Each legacy source table is handled in its own transaction.
func migrateLegacyTOTPCredentials(db *sql.DB, tablePrefix string) error {
	if db == nil {
		return nil
	}
	if err := migrateLegacyTOTPTable(db, tablePrefix, "admins", "admin", []legacyTOTPColumns{{"totp_secret", "totp_enabled", "totp_pending_at"}}); err != nil {
		return fmt.Errorf("migrate TOTP credentials from admins: %w", err)
	}
	if err := migrateLegacyTOTPTable(db, tablePrefix, "users", "user", []legacyTOTPColumns{
		{"totp_secret", "totp_enabled", ""},
		{"two_factor_secret", "two_factor_enabled", ""},
	}); err != nil {
		return fmt.Errorf("migrate TOTP credentials from users: %w", err)
	}
	if err := migrateLegacyPendingUserTOTP(db, tablePrefix); err != nil {
		return fmt.Errorf("migrate pending user TOTP credentials: %w", err)
	}
	return nil
}

func migrateLegacyTOTPTable(db *sql.DB, prefix, table, userType string, sources []legacyTOTPColumns) error {
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	name := prefix + table
	columns, err := migrationTableColumns(ctx, db, prefix, name)
	if err != nil {
		return err
	}
	availableSources := make([]legacyTOTPColumns, 0, len(sources))
	for _, source := range sources {
		if columns[source.secret] {
			availableSources = append(availableSources, source)
		}
	}
	if len(availableSources) == 0 {
		return nil
	}
	emptyValues := make(map[string]string, len(availableSources)*2)
	for _, source := range availableSources {
		emptyValues[source.secret] = "NULL"
		if migrationColumnNotNull(ctx, db, prefix, name, source.secret) {
			emptyValues[source.secret] = "''"
		}
		if source.pending != "" && columns[source.pending] {
			emptyValues[source.pending] = "NULL"
			if migrationColumnNotNull(ctx, db, prefix, name, source.pending) {
				emptyValues[source.pending] = "0"
			}
		}
	}
	hasAdminAckTable := false
	if userType == "admin" {
		ackColumns, err := migrationTableColumns(ctx, db, prefix, prefix+"admin_totp_pending_ack")
		if err != nil {
			return err
		}
		hasAdminAckTable = len(ackColumns) > 0
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	valuesByAccount := make(map[int64]legacyTOTPValue)
	sets := make([]string, 0, len(availableSources)*3)
	conditions := make([]string, 0, len(availableSources)*3)
	for _, source := range availableSources {
		selectEnabled := "0"
		if columns[source.enabled] {
			selectEnabled = source.enabled
		}
		selectPending := "NULL"
		if source.pending != "" && columns[source.pending] {
			selectPending = source.pending
		}
		query := fmt.Sprintf("SELECT id, %s, %s, %s FROM %s WHERE %s IS NOT NULL AND %s <> ''", source.secret, selectEnabled, selectPending, name, source.secret, source.secret)
		rows, err := tx.QueryContext(ctx, query)
		if err != nil {
			return err
		}
		for rows.Next() {
			var value legacyTOTPValue
			var enabled sql.NullBool
			if err := rows.Scan(&value.accountID, &value.secret, &enabled, &value.pendingAt); err != nil {
				_ = rows.Close()
				return err
			}
			value.enabled = enabled.Valid && enabled.Bool
			value.state = "pending_setup"
			if value.enabled {
				value.state = "active"
			}
			if prior, exists := valuesByAccount[value.accountID]; !exists || value.enabled && !prior.enabled {
				valuesByAccount[value.accountID] = value
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		sets = append(sets, source.secret+" = "+emptyValues[source.secret])
		conditions = append(conditions, source.secret+" IS NOT NULL")
		if columns[source.enabled] {
			sets = append(sets, source.enabled+" = 0")
			conditions = append(conditions, source.enabled+" <> 0")
		}
		if source.pending != "" && columns[source.pending] {
			sets = append(sets, source.pending+" = "+emptyValues[source.pending])
			conditions = append(conditions, source.pending+" IS NOT NULL")
		}
	}
	for _, value := range valuesByAccount {
		if !value.enabled && userType == "admin" {
			var acknowledgementExpiry interface{}
			ackTable := prefix + "admin_totp_pending_ack"
			if hasAdminAckTable {
				err = tx.QueryRowContext(ctx, "SELECT expires_at FROM "+ackTable+" WHERE admin_id = ?", value.accountID).Scan(&acknowledgementExpiry)
			} else {
				err = sql.ErrNoRows
			}
			if err == nil {
				value.state = "pending_ack"
				value.pendingAt = acknowledgementExpiry
				value.pendingTimeIsExpiry = true
			} else if err != sql.ErrNoRows {
				return err
			}
		}
		if err := insertLegacyTOTPValue(ctx, tx, prefix, userType, value); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+name+" SET "+strings.Join(sets, ", ")+" WHERE "+strings.Join(conditions, " OR ")); err != nil {
		return err
	}
	return tx.Commit()
}

func migrateLegacyPendingUserTOTP(db *sql.DB, prefix string) error {
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + "user_totp_pending_ack"
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil {
		return err
	}
	if !columns["encrypted_secret"] {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT user_id, encrypted_secret, state, expires_at FROM "+table+" WHERE encrypted_secret IS NOT NULL AND encrypted_secret <> ''")
	if err != nil {
		return err
	}
	values := make([]legacyTOTPValue, 0)
	for rows.Next() {
		var value legacyTOTPValue
		if err := rows.Scan(&value.accountID, &value.secret, &value.state, &value.pendingAt); err != nil {
			_ = rows.Close()
			return err
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, value := range values {
		if value.state != "pending_ack" {
			value.state = "pending_setup"
		} else {
			value.pendingTimeIsExpiry = true
		}
		if err := insertLegacyTOTPValue(ctx, tx, prefix, "user", value); err != nil {
			return err
		}
	}
	emptySecret := "NULL"
	if migrationColumnNotNull(ctx, db, prefix, table, "encrypted_secret") {
		emptySecret = "''"
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET encrypted_secret = "+emptySecret+" WHERE encrypted_secret IS NOT NULL AND encrypted_secret <> ''"); err != nil {
		return err
	}
	return tx.Commit()
}

func insertLegacyTOTPValue(ctx context.Context, tx *sql.Tx, prefix, userType string, value legacyTOTPValue) error {
	canonicalTable := prefix + "totp_secrets"
	var existing int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+canonicalTable+" WHERE user_type = ? AND user_id = ?", userType, value.accountID).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	secret, err := encryptMigratedTOTPSecret(value.secret)
	if err != nil {
		return err
	}
	if value.state == "" {
		value.state = "pending_setup"
	}
	var pendingExpires interface{}
	if value.state != "active" {
		expiresAt, ok := dbtime.ParseStoredTimestamp(value.pendingAt)
		if !ok {
			expiresAt = time.Now().UTC()
			value.pendingTimeIsExpiry = false
		}
		if !value.pendingTimeIsExpiry {
			expiresAt = expiresAt.Add(15 * time.Minute)
		}
		pendingExpires = expiresAt.Unix()
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO "+canonicalTable+" (user_type, user_id, secret, state, pending_expires_at) VALUES (?, ?, ?, ?, ?)", userType, value.accountID, secret, value.state, pendingExpires)
	return err
}

func encryptMigratedTOTPSecret(secret string) (string, error) {
	if strings.HasPrefix(secret, "enc:v1:") {
		return secret, nil
	}
	cfg := config.GetGlobalConfig()
	if cfg == nil || strings.TrimSpace(cfg.Server.Security.EncryptionKey) == "" {
		return "", fmt.Errorf("encryption key is not configured for a legacy plaintext TOTP secret")
	}
	return util.EncryptAtRest(cfg.Server.Security.EncryptionKey, secret)
}

func migrationTableColumns(ctx context.Context, db *sql.DB, prefix, table string) (map[string]bool, error) {
	columns := make(map[string]bool)
	if prefix == "" {
		return tableColumns(ctx, db, table)
	}
	driver := RemoteDatabaseDialect(db)
	for _, name := range []string{"id", "user_id", "admin_id", "user_type", "set_id", "key_hash", "used_at", "created_at", "secret", "totp_secret", "two_factor_secret", "totp_enabled", "two_factor_enabled", "totp_pending_at", "encrypted_secret", "state", "expires_at", "pending_expires_at", "passkey_id", "credential_id", "public_id", "acknowledgement_hash", "recovery_digest", "recovery_key_hashes"} {
		exists, err := remoteColumnExists(db, driver, table, name)
		if err != nil {
			return nil, err
		}
		columns[name] = exists
	}
	return columns, nil
}

func migrationColumnNotNull(ctx context.Context, db *sql.DB, prefix, table, column string) bool {
	if prefix != "" {
		switch normalizeRemoteDriver(RemoteDatabaseDialect(db)) {
		case "postgres", "mysql", "mariadb":
			query := `SELECT is_nullable FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ? AND column_name = ?`
			if normalizeRemoteDriver(RemoteDatabaseDialect(db)) == "mysql" || normalizeRemoteDriver(RemoteDatabaseDialect(db)) == "mariadb" {
				query = `SELECT is_nullable FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = ? AND column_name = ?`
			}
			var nullable string
			if db.QueryRowContext(ctx, query, table, column).Scan(&nullable) == nil {
				return strings.EqualFold(nullable, "NO")
			}
			return false
		case "mssql":
			var nullable bool
			if db.QueryRowContext(ctx, `SELECT c.is_nullable FROM sys.columns c JOIN sys.tables t ON c.object_id = t.object_id WHERE t.name = ? AND c.name = ?`, table, column).Scan(&nullable) == nil {
				return !nullable
			}
			return false
		}
	}
	rows, err := db.QueryContext(ctx, "PRAGMA table_info("+remoteSchedulerQuote(RemoteDatabaseDialect(db), table)+")")
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, dataType string
		var defaultValue interface{}
		if rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey) != nil {
			return false
		}
		if name == column {
			return notNull != 0
		}
	}
	return false
}
