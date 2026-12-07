package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/common/dbtime"
)

// migrateLegacyRecoveryKeys adds the shared-key metadata to the existing
// user-only table without rebuilding it, then normalizes its timestamps.
func migrateLegacyRecoveryKeys(db *sql.DB, prefix string) error {
	if db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + "recovery_keys"
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, column := range []struct {
		name string
		ddl  string
	}{
		{"user_type", `TEXT NOT NULL DEFAULT 'user'`},
		{"set_id", `TEXT NOT NULL DEFAULT ''`},
		{"state", `TEXT NOT NULL DEFAULT 'active'`},
		{"used_at", `INTEGER`},
		{"created_at", `INTEGER NOT NULL DEFAULT 0`},
	} {
		if columns[column.name] {
			continue
		}
		if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column.name+" "+column.ddl); err != nil {
			return fmt.Errorf("add recovery_keys.%s: %w", column.name, err)
		}
	}
	type recoveryRow struct {
		id        int64
		userType  string
		userID    int64
		setID     string
		keyHash   string
		state     string
		usedAt    interface{}
		createdAt interface{}
	}
	rows, err := tx.QueryContext(ctx, "SELECT id, user_type, user_id, set_id, key_hash, state, used_at, created_at FROM "+table)
	if err != nil {
		return fmt.Errorf("read recovery keys for migration: %w", err)
	}
	values := make([]recoveryRow, 0)
	for rows.Next() {
		var value recoveryRow
		if err := rows.Scan(&value.id, &value.userType, &value.userID, &value.setID, &value.keyHash, &value.state, &value.usedAt, &value.createdAt); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan recovery key for migration: %w", err)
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
	setIDs := make(map[string]string)
	for _, value := range values {
		owner := fmt.Sprintf("%s:%d", value.userType, value.userID)
		if value.setID == "" {
			if setIDs[owner] == "" {
				setIDs[owner] = uuid.NewString()
			}
			value.setID = setIDs[owner]
		}
		createdAt, ok := dbtime.ParseStoredTimestamp(value.createdAt)
		if !ok {
			return fmt.Errorf("recovery key %d has an invalid created_at value", value.id)
		}
		var usedAt interface{}
		if value.usedAt != nil {
			parsed, valid := dbtime.ParseStoredTimestamp(value.usedAt)
			if !valid {
				return fmt.Errorf("recovery key %d has an invalid used_at value", value.id)
			}
			usedAt = parsed.Unix()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET set_id = ?, used_at = ?, created_at = ? WHERE id = ?", value.setID, usedAt, createdAt.Unix(), value.id); err != nil {
			return fmt.Errorf("normalize recovery key %d: %w", value.id, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_recovery_keys_hash ON "+table+"(key_hash)"); err != nil {
		return fmt.Errorf("index recovery key hashes: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_recovery_keys_owner ON "+table+"(user_type, user_id, set_id)"); err != nil {
		return fmt.Errorf("index recovery key owners: %w", err)
	}
	if _, err := tx.ExecContext(ctx, "CREATE INDEX IF NOT EXISTS idx_recovery_keys_state ON "+table+"(user_type, user_id, state, used_at)"); err != nil {
		return fmt.Errorf("index recovery key state: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit canonical recovery-key migration: %w", err)
	}
	return nil
}

// migrateLegacyAdminRecoveryKeys copies admin recovery codes into the shared
// table before clearing the legacy table's rows.
func migrateLegacyAdminRecoveryKeys(db *sql.DB, prefix string) error {
	if db == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	legacyTable := prefix + "admin_recovery_keys"
	columns, err := migrationTableColumns(ctx, db, prefix, legacyTable)
	if err != nil || len(columns) == 0 {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT id, admin_id, key_hash, used_at, created_at FROM "+legacyTable)
	if err != nil {
		return err
	}
	type legacyAdminKey struct {
		id, adminID int64
		keyHash     string
		usedAt      interface{}
		createdAt   interface{}
	}
	values := make([]legacyAdminKey, 0)
	for rows.Next() {
		var value legacyAdminKey
		if err := rows.Scan(&value.id, &value.adminID, &value.keyHash, &value.usedAt, &value.createdAt); err != nil {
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
	setIDs := make(map[int64]string)
	for _, value := range values {
		setID := setIDs[value.adminID]
		if setID == "" {
			setID = uuid.NewString()
			setIDs[value.adminID] = setID
		}
		createdAt, ok := dbtime.ParseStoredTimestamp(value.createdAt)
		if !ok {
			return fmt.Errorf("legacy admin recovery key %d has an invalid created_at value", value.id)
		}
		var usedAt interface{}
		if value.usedAt != nil {
			parsed, valid := dbtime.ParseStoredTimestamp(value.usedAt)
			if !valid {
				return fmt.Errorf("legacy admin recovery key %d has an invalid used_at value", value.id)
			}
			usedAt = parsed.Unix()
		}
		var exists int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+prefix+"recovery_keys WHERE key_hash = ?", value.keyHash).Scan(&exists); err != nil {
			return err
		}
		if exists == 0 {
			if _, err := tx.ExecContext(ctx, "INSERT INTO "+prefix+"recovery_keys (user_type, user_id, set_id, key_hash, state, used_at, created_at) VALUES ('admin', ?, ?, ?, 'active', ?, ?)", value.adminID, setID, value.keyHash, usedAt, createdAt.Unix()); err != nil {
				return fmt.Errorf("copy legacy admin recovery key %d: %w", value.id, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM "+legacyTable); err != nil {
		return fmt.Errorf("clear migrated admin recovery keys: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit admin recovery-key migration: %w", err)
	}
	return nil
}

// migrateLegacyRecoveryAcknowledgements moves the old per-feature pending
// acknowledgements into the shared credential-bound table and clears their
// stored acknowledgement hashes and recovery-key payloads.
func migrateLegacyRecoveryAcknowledgements(db *sql.DB, prefix string) error {
	if db == nil {
		return nil
	}
	if err := migrateLegacyUserAcknowledgement(db, prefix, "user_totp_pending_ack", "totp"); err != nil {
		return err
	}
	if err := migrateLegacyUserAcknowledgement(db, prefix, "user_passkey_pending_ack", "passkey"); err != nil {
		return err
	}
	if err := migrateLegacyAdminAcknowledgement(db, prefix, "admin_totp_pending_ack", "totp"); err != nil {
		return err
	}
	return migrateLegacyAdminAcknowledgement(db, prefix, "admin_passkey_pending_ack", "passkey")
}

func migrateLegacyUserAcknowledgement(db *sql.DB, prefix, legacyName, credentialKind string) error {
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + legacyName
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return err
	}
	required := []string{"user_id", "acknowledgement_hash", "recovery_key_hashes", "expires_at"}
	for _, column := range required {
		if !columns[column] {
			return nil
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	query := "SELECT user_id, acknowledgement_hash, recovery_key_hashes, expires_at FROM " + table
	if columns["state"] {
		query += " WHERE state = 'pending_ack'"
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	type legacyAck struct {
		userID              int64
		ackHash, hashesJSON string
		expiry              interface{}
	}
	values := make([]legacyAck, 0)
	for rows.Next() {
		var value legacyAck
		if err := rows.Scan(&value.userID, &value.ackHash, &value.hashesJSON, &value.expiry); err != nil {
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
		if value.ackHash == "" {
			continue
		}
		var hashes []string
		if err := json.Unmarshal([]byte(value.hashesJSON), &hashes); err != nil || len(hashes) != 10 {
			return fmt.Errorf("legacy %s acknowledgement for user %d has invalid recovery keys", legacyName, value.userID)
		}
		expiresAt, ok := dbtime.ParseStoredTimestamp(value.expiry)
		if !ok {
			return fmt.Errorf("legacy %s acknowledgement for user %d has invalid expiry", legacyName, value.userID)
		}
		credentialID := ""
		if credentialKind == "totp" {
			if err := tx.QueryRowContext(ctx, "SELECT CAST(id AS TEXT) FROM "+prefix+"totp_secrets WHERE user_type='user' AND user_id=? AND state='pending_ack'", value.userID).Scan(&credentialID); err != nil {
				return fmt.Errorf("find pending user TOTP credential: %w", err)
			}
		} else {
			if !columns["passkey_id"] {
				return fmt.Errorf("legacy user passkey acknowledgement has no passkey ID column")
			}
			if err := tx.QueryRowContext(ctx, "SELECT passkey_id FROM "+table+" WHERE user_id=?", value.userID).Scan(&credentialID); err != nil {
				return err
			}
		}
		setID := uuid.NewString()
		for _, hash := range hashes {
			if _, err := tx.ExecContext(ctx, "INSERT INTO "+prefix+"recovery_keys (user_type,user_id,set_id,key_hash,state,created_at) VALUES ('user',?,?,?,'pending_ack',?)", value.userID, setID, hash, expiresAt.Unix()); err != nil {
				return err
			}
		}
		if credentialKind == "passkey" {
			if _, err := tx.ExecContext(ctx, "UPDATE "+prefix+"passkeys SET state='pending_ack', pending_expires_at=? WHERE id=? AND user_type='user' AND user_id=?", expiresAt.Unix(), credentialID, value.userID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, "UPDATE "+prefix+"totp_secrets SET state='pending_ack', pending_expires_at=? WHERE id=? AND user_type='user' AND user_id=?", expiresAt.Unix(), credentialID, value.userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+prefix+"recovery_acknowledgements (id_hash,user_type,user_id,credential_kind,credential_id,set_id,expires_at) VALUES (?,'user',?,?,?,?,?)", value.ackHash, value.userID, credentialKind, credentialID, setID, expiresAt.Unix()); err != nil {
			return err
		}
	}
	if columns["acknowledgement_hash"] && columns["recovery_key_hashes"] && columns["recovery_digest"] {
		if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET acknowledgement_hash='', recovery_key_hashes='[]', recovery_digest='' "); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s acknowledgement migration: %w", legacyName, err)
	}
	return nil
}

func migrateLegacyAdminAcknowledgement(db *sql.DB, prefix, legacyName, credentialKind string) error {
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + legacyName
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return err
	}
	if !columns["admin_id"] || !columns["acknowledgement_hash"] || !columns["expires_at"] {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	selectFields := "admin_id, acknowledgement_hash, expires_at"
	if credentialKind == "passkey" {
		if !columns["passkey_id"] {
			return nil
		}
		selectFields += ", passkey_id"
	}
	rows, err := tx.QueryContext(ctx, "SELECT "+selectFields+" FROM "+table)
	if err != nil {
		return err
	}
	type legacyAck struct {
		adminID   int64
		ackHash   string
		expiry    interface{}
		passkeyID string
	}
	values := make([]legacyAck, 0)
	for rows.Next() {
		var value legacyAck
		var scanErr error
		if credentialKind == "passkey" {
			scanErr = rows.Scan(&value.adminID, &value.ackHash, &value.expiry, &value.passkeyID)
		} else {
			scanErr = rows.Scan(&value.adminID, &value.ackHash, &value.expiry)
		}
		if scanErr != nil {
			_ = rows.Close()
			return scanErr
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
		if value.ackHash == "" {
			continue
		}
		expiresAt, ok := dbtime.ParseStoredTimestamp(value.expiry)
		if !ok {
			return fmt.Errorf("legacy %s acknowledgement for admin %d has invalid expiry", legacyName, value.adminID)
		}
		var setID, credentialID string
		var keyCount int
		if err := tx.QueryRowContext(ctx, "SELECT set_id, COUNT(*) FROM "+prefix+"recovery_keys WHERE user_type='admin' AND user_id=? GROUP BY set_id ORDER BY MAX(created_at) DESC LIMIT 1", value.adminID).Scan(&setID, &keyCount); err != nil {
			return fmt.Errorf("find legacy admin recovery-key set: %w", err)
		}
		if keyCount != 10 {
			return fmt.Errorf("legacy %s acknowledgement for admin %d has %d recovery keys", legacyName, value.adminID, keyCount)
		}
		if credentialKind == "passkey" {
			credentialID = value.passkeyID
			if _, err := tx.ExecContext(ctx, "UPDATE "+prefix+"passkeys SET state='pending_ack', pending_expires_at=? WHERE id=? AND user_type='admin' AND user_id=?", expiresAt.Unix(), credentialID, value.adminID); err != nil {
				return err
			}
		} else {
			if err := tx.QueryRowContext(ctx, "SELECT CAST(id AS TEXT) FROM "+prefix+"totp_secrets WHERE user_type='admin' AND user_id=? AND state='pending_ack'", value.adminID).Scan(&credentialID); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+prefix+"recovery_keys SET state='pending_ack' WHERE user_type='admin' AND user_id=? AND set_id=?", value.adminID, setID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+prefix+"recovery_acknowledgements (id_hash,user_type,user_id,credential_kind,credential_id,set_id,expires_at) VALUES (?,'admin',?,?,?,?,?)", value.ackHash, value.adminID, credentialKind, credentialID, setID, expiresAt.Unix()); err != nil {
			return err
		}
	}
	sets := "acknowledgement_hash=''"
	if columns["recovery_digest"] {
		sets += ", recovery_digest=''"
	}
	if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET "+sets); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit %s acknowledgement migration: %w", legacyName, err)
	}
	return nil
}
