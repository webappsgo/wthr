package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/common/dbtime"
	"github.com/webappsgo/wthr/src/util"
)

// migrateLegacyPasskeyState adds the canonical pending-acknowledgement fields
// and carries forward admin state stored in the legacy side table.
func migrateLegacyPasskeyState(db *sql.DB, prefix string) error {
	if db == nil {
		return nil
	}
	skipped, err := migrateOlderCanonicalPasskeys(db, prefix)
	if err != nil {
		return err
	}
	if skipped {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + "passkeys"
	columns, err := migrationTableColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return err
	}
	if !columns["state"] {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN state TEXT NOT NULL DEFAULT 'active'"); err != nil {
			return fmt.Errorf("add passkeys.state: %w", err)
		}
	}
	if !columns["pending_expires_at"] {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN pending_expires_at INTEGER"); err != nil {
			return fmt.Errorf("add passkeys.pending_expires_at: %w", err)
		}
	}
	if !columns["transports"] {
		if _, err := db.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN transports TEXT"); err != nil {
			return fmt.Errorf("add passkeys.transports: %w", err)
		}
	}
	metadataTable := prefix + "admin_passkey_metadata"
	metadataColumns, err := migrationTableColumns(ctx, db, prefix, metadataTable)
	if err != nil || len(metadataColumns) == 0 {
		return err
	}
	if !metadataColumns["passkey_id"] || !metadataColumns["state"] {
		return nil
	}
	query := "SELECT passkey_id, state FROM " + metadataTable
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("read legacy admin passkey states: %w", err)
	}
	type legacyState struct{ id, state string }
	values := make([]legacyState, 0)
	for rows.Next() {
		var value legacyState
		if err := rows.Scan(&value.id, &value.state); err != nil {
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
		if value.state != "pending_ack" && value.state != "active" {
			return fmt.Errorf("legacy admin passkey %s has invalid state %q", value.id, value.state)
		}
		if _, err := db.ExecContext(ctx, "UPDATE "+table+" SET state = ? WHERE id = ? AND user_type = 'admin' AND state = 'active'", value.state, value.id); err != nil {
			return fmt.Errorf("migrate legacy admin passkey %s state: %w", value.id, err)
		}
	}
	return nil
}

type oldCanonicalPasskey struct {
	id, userType, serialized string
	userID                   int64
	name                     string
	lastUsed                 interface{}
}

func migrateOlderCanonicalPasskeys(db *sql.DB, prefix string) (bool, error) {
	return migrateOlderCanonicalPasskeysWithRPID(db, prefix, startupPasskeyRPID)
}

func migrateOlderCanonicalPasskeysWithRPID(db *sql.DB, prefix string, resolveRPID func() (string, bool)) (bool, error) {
	if db == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	table := prefix + "passkeys"
	columns, err := passkeyMigrationColumns(ctx, db, prefix, table)
	if err != nil || len(columns) == 0 {
		return false, err
	}
	if !columns["public_key"] || columns["rp_id"] && columns["credential_json"] {
		return false, nil
	}
	for _, required := range []string{"id", "user_type", "user_id", "name"} {
		if !columns[required] {
			return false, nil
		}
	}
	rpID, ok := resolveRPID()
	if !ok {
		log.Printf("WARN: legacy passkey migration skipped: startup URL is unresolved or its host is an IP address; passkey login remains unavailable until a hostname is configured")
		return true, nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("begin legacy passkey migration: %w", err)
	}
	rollback := func(cause error) error { return errors.Join(cause, tx.Rollback()) }
	for _, column := range []struct{ name, definition string }{
		{"credential_id", "TEXT"},
		{"rp_id", "TEXT"},
		{"credential_json", "TEXT"},
		{"state", "TEXT"},
		{"pending_expires_at", "INTEGER"},
		{"transports", "TEXT"},
		{"last_used", "INTEGER"},
		{"sign_count", "INTEGER NOT NULL DEFAULT 0"},
		{"aaguid", "TEXT"},
	} {
		if !columns[column.name] {
			if _, err := tx.ExecContext(ctx, "ALTER TABLE "+table+" ADD COLUMN "+column.name+" "+column.definition); err != nil {
				return false, rollback(fmt.Errorf("add legacy passkeys.%s: %w", column.name, err))
			}
			columns[column.name] = true
		}
	}
	lastUsedColumn := "NULL"
	if columns["last_used_at"] {
		lastUsedColumn = "last_used_at"
	} else if columns["last_used"] {
		lastUsedColumn = "last_used"
	}
	query := "SELECT CAST(id AS TEXT), user_type, CAST(user_id AS INTEGER), COALESCE(name, ''), public_key, " + lastUsedColumn
	query += " FROM " + table
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return false, rollback(fmt.Errorf("read older canonical passkeys: %w", err))
	}
	legacy := make([]oldCanonicalPasskey, 0)
	for rows.Next() {
		var row oldCanonicalPasskey
		if err := rows.Scan(&row.id, &row.userType, &row.userID, &row.name, &row.serialized, &row.lastUsed); err != nil {
			_ = rows.Close()
			return false, rollback(fmt.Errorf("scan older canonical passkey: %w", err))
		}
		legacy = append(legacy, row)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return false, rollback(fmt.Errorf("iterate older canonical passkeys: %w", err))
	}
	if err := rows.Close(); err != nil {
		return false, rollback(fmt.Errorf("close older canonical passkeys: %w", err))
	}
	handleTable := prefix + "webauthn_users"
	if prefix == "" {
		if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+handleTable+" (user_type TEXT NOT NULL, user_id INTEGER NOT NULL, rp_id TEXT NOT NULL, user_handle VARCHAR(256) NOT NULL UNIQUE, created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')), PRIMARY KEY (user_type, user_id, rp_id))"); err != nil {
			return false, rollback(fmt.Errorf("create RP-scoped WebAuthn users: %w", err))
		}
	} else {
		for _, column := range []string{"user_type", "user_id", "rp_id", "user_handle"} {
			exists, err := remoteColumnExists(db, RemoteDatabaseDialect(db), handleTable, column)
			if err != nil {
				return false, rollback(fmt.Errorf("inspect canonical %s.%s: %w", handleTable, column, err))
			}
			if !exists {
				return false, rollback(fmt.Errorf("canonical %s.%s is missing", handleTable, column))
			}
		}
	}
	invalid := make([]oldCanonicalPasskey, 0)
	for _, row := range legacy {
		var credential webauthn.Credential
		if json.Unmarshal([]byte(row.serialized), &credential) != nil || len(credential.ID) == 0 || len(credential.PublicKey) == 0 {
			if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE id = ?", row.id); err != nil {
				return false, rollback(fmt.Errorf("delete invalid legacy passkey %s: %w", row.id, err))
			}
			invalid = append(invalid, row)
			continue
		}
		transportJSON, err := json.Marshal(credential.Transport)
		if err != nil {
			return false, rollback(fmt.Errorf("encode legacy passkey transports %s: %w", row.id, err))
		}
		credentialID := base64.RawURLEncoding.EncodeToString(credential.ID)
		publicKey := base64.RawURLEncoding.EncodeToString(credential.PublicKey)
		aaguid := base64.RawURLEncoding.EncodeToString(credential.Authenticator.AAGUID)
		var lastUsed interface{}
		if parsed, ok := dbtime.ParseStoredTimestamp(row.lastUsed); ok {
			lastUsed = parsed.Unix()
		}
		if _, err := tx.ExecContext(ctx, "UPDATE "+table+" SET credential_id = COALESCE(NULLIF(credential_id, ''), ?), credential_json = COALESCE(NULLIF(credential_json, ''), ?), public_key = ?, sign_count = ?, aaguid = ?, transports = ?, rp_id = COALESCE(NULLIF(rp_id, ''), ?), state = COALESCE(NULLIF(state, ''), 'active'), pending_expires_at = NULL, last_used = COALESCE(last_used, ?) WHERE id = ?", credentialID, row.serialized, publicKey, credential.Authenticator.SignCount, aaguid, string(transportJSON), rpID, lastUsed, row.id); err != nil {
			return false, rollback(fmt.Errorf("backfill legacy passkey %s: %w", row.id, err))
		}
		if row.userType != "admin" && row.userType != "user" {
			return false, rollback(fmt.Errorf("legacy passkey %s has invalid owner type", row.id))
		}
		if err := ensurePasskeyUserHandle(ctx, tx, handleTable, row.userType, row.userID, rpID); err != nil {
			return false, rollback(fmt.Errorf("create legacy passkey user handle for %s/%d: %w", row.userType, row.userID, err))
		}
	}
	if err := enforceLegacyPasskeyRequiredColumns(ctx, db, tx, table, prefix); err != nil {
		return false, rollback(err)
	}
	if err := ensurePasskeyCredentialIndex(ctx, tx, db, table); err != nil {
		return false, rollback(fmt.Errorf("index migrated passkey credential IDs: %w", err))
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("commit legacy passkey migration: %w", err)
	}
	log.Printf("INFO: migrated older canonical passkeys to relying-party ID %s", rpID)
	for _, row := range invalid {
		log.Printf("WARN: deleted unparseable legacy passkey row id=%s user_type=%s user=%d; the user must register it again", row.id, row.userType, row.userID)
	}
	return false, nil
}

func startupPasskeyRPID() (string, bool) {
	return startupPasskeyRPIDFromURL(util.BuildStartupURL(""))
}

func startupPasskeyRPIDFromURL(resolved string, ok bool) (string, bool) {
	if !ok {
		return "", false
	}
	parsed, err := url.Parse(resolved)
	if err != nil || parsed.Hostname() == "" || net.ParseIP(parsed.Hostname()) != nil {
		return "", false
	}
	return strings.TrimSuffix(strings.TrimPrefix(parsed.Hostname(), "["), "]"), true
}

type legacyPasskeyRow struct {
	legacyID, name, serialized, rpID, transport string
	userID                                      int64
	signCount                                   int64
	attestationType                             string
	backupEligible, backupState                 sql.NullInt64
	createdAt, lastUsed                         interface{}
	credential                                  webauthn.Credential
}

type legacyPasskeyHandle struct {
	userID int64
	rpID   string
	handle string
}

func migrateLegacyPerKindPasskeys(src, dst *sql.DB, table, userType, ownerColumn string, handleTables []string, where string) (int, error) {
	exists, err := sqliteTableExists(src, table)
	if err != nil || !exists {
		return 0, err
	}
	columns, err := sqliteColumns(src, table)
	if err != nil {
		return 0, err
	}
	sourceColumns := make(map[string]bool, len(columns))
	for _, column := range columns {
		sourceColumns[strings.ToLower(column)] = true
	}
	if sourceColumns["user_type"] {
		return 0, nil
	}
	if !sourceColumns["id"] || !sourceColumns[ownerColumn] || !sourceColumns["name"] || (!sourceColumns["credential_json"] && !sourceColumns["public_key"]) {
		log.Printf("ERROR: legacy passkey migration from %s skipped: missing id, owner, name, or serialized credential column", table)
		return 0, nil
	}
	if userType != "admin" && userType != "user" {
		return 0, fmt.Errorf("legacy passkey migration from %s has invalid owner type", table)
	}
	skipped, err := migrateOlderCanonicalPasskeys(dst, "")
	if err != nil {
		return 0, fmt.Errorf("prepare canonical passkeys before migrating %s: %w", table, err)
	}
	if skipped {
		return 0, nil
	}
	destinationColumns, err := tableColumns(context.Background(), dst, "passkeys")
	if err != nil {
		return 0, err
	}
	for _, column := range []string{"id", "credential_id", "user_type", "user_id", "name", "public_key", "rp_id", "credential_json", "state"} {
		if !destinationColumns[column] {
			log.Printf("ERROR: legacy passkey migration from %s skipped: canonical passkeys.%s is missing", table, column)
			return 0, nil
		}
	}

	legacyHandles, err := readLegacyPasskeyHandles(src, handleTables, ownerColumn)
	if err != nil {
		return 0, fmt.Errorf("read legacy WebAuthn handles for %s: %w", table, err)
	}
	rows, err := readLegacyPasskeyRows(src, table, sourceColumns, ownerColumn, where)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	var startupRPID string
	startupResolved := false
	resolveStartup := func() string {
		if !startupResolved {
			startupRPID, startupResolved = startupPasskeyRPID()
		}
		return startupRPID
	}
	invalidRows := 0
	for i := range rows {
		row := &rows[i]
		if err := json.Unmarshal([]byte(row.serialized), &row.credential); err != nil || len(row.credential.ID) == 0 || len(row.credential.PublicKey) == 0 {
			invalidRows++
			continue
		}
		if row.signCount >= 0 {
			row.credential.Authenticator.SignCount = uint32(row.signCount)
		}
		if row.attestationType != "" {
			row.credential.AttestationType = row.attestationType
		}
		if row.backupEligible.Valid {
			row.credential.Flags.BackupEligible = row.backupEligible.Int64 != 0
		}
		if row.backupState.Valid {
			row.credential.Flags.BackupState = row.backupState.Int64 != 0
		}
		if row.transport != "" && row.transport != "null" {
			var transports []string
			if json.Unmarshal([]byte(row.transport), &transports) == nil {
				row.credential.Transport = row.credential.Transport[:0]
				for _, transport := range transports {
					if transport != "" {
						row.credential.Transport = append(row.credential.Transport, protocol.AuthenticatorTransport(transport))
					}
				}
			}
		}
		row.rpID = strings.TrimSpace(row.rpID)
		if row.rpID == "" {
			for _, handle := range legacyHandles {
				if handle.userID == row.userID && handle.rpID != "" {
					row.rpID = handle.rpID
					break
				}
			}
		}
		if row.rpID == "" {
			row.rpID = resolveStartup()
		}
		if row.rpID == "" || net.ParseIP(row.rpID) != nil {
			log.Printf("WARN: legacy passkey migration from %s skipped: startup URL is unresolved or its host is an IP address; passkey login remains unavailable until a hostname is configured", table)
			return 0, nil
		}
		encoded, err := json.Marshal(row.credential)
		if err != nil {
			return 0, fmt.Errorf("serialize legacy passkey %s from %s: %w", row.legacyID, table, err)
		}
		row.serialized = string(encoded)
	}
	if invalidRows != 0 {
		log.Printf("WARN: skipped %d unparseable credential row(s) from legacy passkey table %s; the affected user(s) must register again", invalidRows, table)
	}
	validRows := rows[:0]
	for _, row := range rows {
		if len(row.credential.ID) != 0 {
			validRows = append(validRows, row)
		}
	}
	if len(validRows) == 0 {
		return 0, nil
	}
	rows = validRows

	preferredRPID := make(map[int64]string)
	preferredRank := make(map[int64]int64)
	for _, row := range rows {
		rank := legacyPasskeyTimestampRank(row.lastUsed)
		if rank == 0 {
			rank = legacyPasskeyTimestampRank(row.createdAt)
		}
		if _, ok := preferredRPID[row.userID]; !ok || rank > preferredRank[row.userID] {
			preferredRPID[row.userID] = row.rpID
			preferredRank[row.userID] = rank
		}
	}
	for _, handle := range legacyHandles {
		if handle.rpID != "" && preferredRPID[handle.userID] != "" {
			preferredRPID[handle.userID] = handle.rpID
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin legacy passkey migration from %s: %w", table, err)
	}
	rollback := func(cause error) (int, error) { return 0, errors.Join(cause, tx.Rollback()) }
	copied := 0
	multiRPUsers := make(map[int64]bool)
	passkeyRPs := make(map[int64]map[string]bool)
	for _, row := range rows {
		if row.rpID != preferredRPID[row.userID] {
			multiRPUsers[row.userID] = true
			continue
		}
		transportJSON, err := json.Marshal(row.credential.Transport)
		if err != nil {
			return rollback(fmt.Errorf("encode transports for legacy passkey %s from %s: %w", row.legacyID, table, err))
		}
		createdAt := time.Now().UTC().Unix()
		if parsed, ok := dbtime.ParseStoredTimestamp(row.createdAt); ok {
			createdAt = parsed.Unix()
		}
		var lastUsed interface{}
		if parsed, ok := dbtime.ParseStoredTimestamp(row.lastUsed); ok {
			lastUsed = parsed.Unix()
		}
		result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO passkeys
			(id,credential_id,user_type,user_id,name,public_key,sign_count,transports,aaguid,rp_id,credential_json,state,pending_expires_at,created_at,last_used)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,'active',NULL,?,?)`,
			uuid.NewString(), base64.RawURLEncoding.EncodeToString(row.credential.ID), userType, row.userID, row.name,
			base64.RawURLEncoding.EncodeToString(row.credential.PublicKey), row.credential.Authenticator.SignCount,
			string(transportJSON), base64.RawURLEncoding.EncodeToString(row.credential.Authenticator.AAGUID), row.rpID,
			row.serialized, createdAt, lastUsed)
		if err != nil {
			return rollback(fmt.Errorf("copy legacy passkey %s from %s: %w", row.legacyID, table, err))
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return rollback(fmt.Errorf("inspect copied legacy passkey %s from %s: %w", row.legacyID, table, err))
		}
		copied += int(affected)
		if passkeyRPs[row.userID] == nil {
			passkeyRPs[row.userID] = make(map[string]bool)
		}
		passkeyRPs[row.userID][row.rpID] = true
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit legacy passkey migration from %s: %w", table, err)
	}
	for userID := range multiRPUsers {
		log.Printf("WARN: legacy passkeys for %s owner %d span multiple RP IDs; only the most recently used RP was migrated and the account must register its other keys again", userType, userID)
	}
	if len(legacyHandles) != 0 {
		if err := migrateLegacyPerKindPasskeyHandles(src, dst, handleTables, ownerColumn, userType, preferredRPID, passkeyRPs, legacyHandles); err != nil {
			return copied, err
		}
	}
	return copied, nil
}

func readLegacyPasskeyRows(db *sql.DB, table string, columns map[string]bool, ownerColumn, where string) ([]legacyPasskeyRow, error) {
	expr := func(names []string, fallback string) string {
		for _, name := range names {
			if columns[name] {
				return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
			}
		}
		return fallback
	}
	credential := expr([]string{"credential_json", "public_key"}, "''")
	if columns["credential_json"] && columns["public_key"] {
		credential = `COALESCE(NULLIF("credential_json", ''), NULLIF("public_key", ''), '')`
	}
	transport := expr([]string{"transports", "transport"}, "''")
	if columns["transports"] && columns["transport"] {
		transport = `COALESCE(NULLIF("transports", ''), NULLIF("transport", ''), '')`
	}
	query := `SELECT CAST("` + ownerColumn + `" AS INTEGER), COALESCE(CAST(id AS TEXT), ''), COALESCE(name, ''), COALESCE(` + credential + `, ''), COALESCE(` + expr([]string{"rp_id"}, "''") + `, ''), COALESCE(` + transport + `, ''), COALESCE(` + expr([]string{"sign_count"}, "0") + `, 0), COALESCE(` + expr([]string{"attestation_type"}, "''") + `, ''), ` + expr([]string{"backup_eligible"}, "NULL") + `, ` + expr([]string{"backup_state"}, "NULL") + `, ` + expr([]string{"created_at"}, "NULL") + `, ` + expr([]string{"last_used_at", "last_used"}, "NULL") + ` FROM ` + `"` + strings.ReplaceAll(table, `"`, `""`) + `"`
	if where != "" {
		query += " WHERE " + where
	}
	rows, err := db.QueryContext(context.Background(), query)
	if err != nil {
		return nil, fmt.Errorf("read legacy passkey table %s: %w", table, err)
	}
	defer func() { _ = rows.Close() }()
	values := make([]legacyPasskeyRow, 0)
	for rows.Next() {
		var row legacyPasskeyRow
		if err := rows.Scan(&row.userID, &row.legacyID, &row.name, &row.serialized, &row.rpID, &row.transport, &row.signCount, &row.attestationType, &row.backupEligible, &row.backupState, &row.createdAt, &row.lastUsed); err != nil {
			return nil, fmt.Errorf("scan legacy passkey table %s: %w", table, err)
		}
		values = append(values, row)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate legacy passkey table %s: %w", table, err)
	}
	return values, nil
}

func readLegacyPasskeyHandles(db *sql.DB, tables []string, ownerColumn string) ([]legacyPasskeyHandle, error) {
	handles := make([]legacyPasskeyHandle, 0)
	for _, table := range tables {
		exists, err := sqliteTableExists(db, table)
		if err != nil || !exists {
			if err != nil {
				return nil, err
			}
			continue
		}
		columns, err := sqliteColumns(db, table)
		if err != nil {
			return nil, err
		}
		present := make(map[string]bool, len(columns))
		for _, column := range columns {
			present[strings.ToLower(column)] = true
		}
		if present["user_type"] {
			continue
		}
		handleColumn := ""
		for _, candidate := range []string{"user_handle", "handle"} {
			if present[candidate] {
				handleColumn = candidate
				break
			}
		}
		owner := ownerColumn
		if !present[owner] {
			for _, candidate := range []string{"admin_id", "user_id", "account_id", "id"} {
				if present[candidate] {
					owner = candidate
					break
				}
			}
		}
		if handleColumn == "" || owner == "" {
			log.Printf("ERROR: legacy WebAuthn handle migration from %s skipped: missing owner or user handle column", table)
			continue
		}
		rpExpr := `''`
		if present["rp_id"] {
			rpExpr = `COALESCE(rp_id, '')`
		}
		rows, err := db.QueryContext(context.Background(), `SELECT CAST("`+owner+`" AS INTEGER), COALESCE(CAST("`+handleColumn+`" AS TEXT), ''), `+rpExpr+` FROM "`+strings.ReplaceAll(table, `"`, `""`)+`"`)
		if err != nil {
			return nil, fmt.Errorf("read legacy WebAuthn handles from %s: %w", table, err)
		}
		for rows.Next() {
			var item legacyPasskeyHandle
			if err := rows.Scan(&item.userID, &item.handle, &item.rpID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			item.rpID = strings.TrimSpace(item.rpID)
			if item.handle != "" {
				handles = append(handles, item)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}
	return handles, nil
}

func migrateLegacyPerKindPasskeyHandles(src, dst *sql.DB, tables []string, ownerColumn, userType string, preferredRPID map[int64]string, passkeyRPs map[int64]map[string]bool, handles []legacyPasskeyHandle) error {
	seen := make(map[string]bool)
	for _, table := range tables {
		exists, err := sqliteTableExists(src, table)
		if err != nil || !exists {
			if err != nil {
				return err
			}
			continue
		}
		columns, err := sqliteColumns(src, table)
		if err != nil {
			return err
		}
		canonical := false
		for _, column := range columns {
			canonical = canonical || strings.EqualFold(column, "user_type")
		}
		if canonical {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
		tx, err := dst.BeginTx(ctx, nil)
		if err != nil {
			cancel()
			return fmt.Errorf("begin legacy WebAuthn handle migration from %s: %w", table, err)
		}
		for _, handle := range handles {
			rpID := handle.rpID
			if rpID == "" {
				rpID = preferredRPID[handle.userID]
			}
			if rpID == "" || !passkeyRPs[handle.userID][rpID] {
				continue
			}
			key := fmt.Sprintf("%s:%d:%s", userType, handle.userID, rpID)
			if seen[key] {
				continue
			}
			if len(handle.handle) > 256 {
				return rollbackLegacyHandle(ctx, cancel, tx, fmt.Errorf("legacy WebAuthn handle for %s owner %d exceeds the canonical size limit", userType, handle.userID))
			}
			var exists int
			if err := tx.QueryRowContext(ctx, `SELECT 1 FROM webauthn_users WHERE user_type=? AND user_id=? AND rp_id=?`, userType, handle.userID, rpID).Scan(&exists); err == nil {
				seen[key] = true
				continue
			} else if !errors.Is(err, sql.ErrNoRows) {
				return rollbackLegacyHandle(ctx, cancel, tx, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO webauthn_users (user_type,user_id,rp_id,user_handle) VALUES (?,?,?,?)`, userType, handle.userID, rpID, handle.handle); err != nil {
				return rollbackLegacyHandle(ctx, cancel, tx, fmt.Errorf("copy legacy WebAuthn handle from %s: %w", table, err))
			}
			seen[key] = true
		}
		if err := tx.Commit(); err != nil {
			cancel()
			return fmt.Errorf("commit legacy WebAuthn handle migration from %s: %w", table, err)
		}
		cancel()
	}
	_ = ownerColumn
	return nil
}

func rollbackLegacyHandle(ctx context.Context, cancel context.CancelFunc, tx *sql.Tx, cause error) error {
	cancel()
	return errors.Join(cause, tx.Rollback())
}

func legacyPasskeyTimestampRank(value interface{}) int64 {
	parsed, ok := dbtime.ParseStoredTimestamp(value)
	if !ok {
		return 0
	}
	return parsed.Unix()
}

func passkeyMigrationColumns(ctx context.Context, db *sql.DB, prefix, table string) (map[string]bool, error) {
	if prefix == "" {
		return tableColumns(ctx, db, table)
	}
	columns := make(map[string]bool)
	for _, name := range []string{"id", "user_type", "user_id", "name", "public_key", "credential_id", "rp_id", "credential_json", "state", "pending_expires_at", "transports", "transport", "aaguid", "sign_count", "created_at"} {
		exists, err := remoteColumnExists(db, RemoteDatabaseDialect(db), table, name)
		if err != nil {
			return nil, err
		}
		columns[name] = exists
	}
	return columns, nil
}

func ensurePasskeyUserHandle(ctx context.Context, tx *sql.Tx, table, userType string, userID int64, rpID string) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM `+table+` WHERE user_type = ? AND user_id = ? AND rp_id = ?`, userType, userID, rpID).Scan(&exists); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	handle := make([]byte, 32)
	if _, err := rand.Read(handle); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO `+table+` (user_type, user_id, rp_id, user_handle) VALUES (?, ?, ?, ?)`, userType, userID, rpID, base64.RawURLEncoding.EncodeToString(handle))
	return err
}

func ensurePasskeyCredentialIndex(ctx context.Context, tx *sql.Tx, db *sql.DB, table string) error {
	dialect := normalizeRemoteDriver(RemoteDatabaseDialect(db))
	var exists int
	switch dialect {
	case "mysql", "mariadb":
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = DATABASE() AND table_name = ? AND index_name = 'idx_passkeys_credential_id'`, table).Scan(&exists); err != nil {
			return err
		}
	case "mssql":
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sys.indexes i JOIN sys.tables t ON t.object_id = i.object_id WHERE t.name = ? AND i.name = 'idx_passkeys_credential_id'`, table).Scan(&exists); err != nil {
			return err
		}
	default:
		_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_passkeys_credential_id ON `+table+`(credential_id)`)
		return err
	}
	if exists > 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX idx_passkeys_credential_id ON `+table+`(credential_id)`)
	return err
}

var passkeyTableNamePattern = regexp.MustCompile(`(?i)^CREATE TABLE(?: IF NOT EXISTS)?\s+[^ (]+`)

func enforceLegacyPasskeyRequiredColumns(ctx context.Context, db *sql.DB, tx *sql.Tx, table, prefix string) error {
	dialect := RemoteDatabaseDialect(db)
	if prefix != "" && dialect != "libsql" {
		for _, column := range []string{"credential_id", "rp_id", "credential_json", "state"} {
			var statement string
			switch normalizeRemoteDriver(dialect) {
			case "postgres":
				statement = "ALTER TABLE " + table + " ALTER COLUMN " + column + " SET NOT NULL"
			case "mysql", "mariadb":
				typeName := "LONGTEXT"
				switch column {
				case "credential_id", "rp_id":
					typeName = "VARCHAR(512)"
				case "state":
					typeName = "VARCHAR(32)"
				}
				statement = "ALTER TABLE " + table + " MODIFY COLUMN " + column + " " + typeName + " NOT NULL"
			case "mssql":
				typeName := "NVARCHAR(MAX)"
				switch column {
				case "credential_id", "rp_id":
					typeName = "NVARCHAR(450)"
				case "state":
					typeName = "NVARCHAR(32)"
				}
				statement = "ALTER TABLE " + table + " ALTER COLUMN " + column + " " + typeName + " NOT NULL"
			default:
				continue
			}
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return fmt.Errorf("enforce legacy passkeys.%s: %w", column, err)
			}
		}
		return nil
	}
	return rebuildSQLiteLegacyPasskeys(ctx, tx, table)
}

func rebuildSQLiteLegacyPasskeys(ctx context.Context, tx *sql.Tx, table string) error {
	var createSQL string
	if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&createSQL); err != nil {
		return fmt.Errorf("read legacy passkeys definition: %w", err)
	}
	objects, err := tx.QueryContext(ctx, `SELECT sql FROM sqlite_master WHERE tbl_name=? AND type IN ('index','trigger') AND sql IS NOT NULL ORDER BY type, name`, table)
	if err != nil {
		return fmt.Errorf("read legacy passkeys indexes: %w", err)
	}
	var indexes []string
	for objects.Next() {
		var statement string
		if err := objects.Scan(&statement); err != nil {
			_ = objects.Close()
			return err
		}
		indexes = append(indexes, statement)
	}
	if err := objects.Err(); err != nil {
		_ = objects.Close()
		return err
	}
	if err := objects.Close(); err != nil {
		return err
	}
	match := passkeyTableNamePattern.FindStringIndex(createSQL)
	if match == nil {
		return errors.New("legacy passkeys definition has unsupported syntax")
	}
	const rebuilt = "passkeys__rp_migration"
	createSQL = createSQL[:match[0]] + "CREATE TABLE " + rebuilt + createSQL[match[1]:]
	for _, column := range []string{"credential_id", "rp_id", "credential_json", "state"} {
		pattern := regexp.MustCompile(`(?i)(\b` + regexp.QuoteMeta(column) + `\s+TEXT)([^,]*)(,|\s*\))`)
		createSQL = pattern.ReplaceAllStringFunc(createSQL, func(declaration string) string {
			if strings.Contains(strings.ToUpper(declaration), "NOT NULL") {
				return declaration
			}
			parts := pattern.FindStringSubmatch(declaration)
			if len(parts) != 4 {
				return declaration
			}
			return parts[1] + " NOT NULL" + parts[2] + parts[3]
		})
	}
	if _, err := tx.ExecContext(ctx, createSQL); err != nil {
		return fmt.Errorf("create required-column passkeys table: %w", err)
	}
	// The migration-added columns are present in SQLite's updated table metadata.
	columnRows, err := tx.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return fmt.Errorf("read legacy passkeys columns: %w", err)
	}
	var names []string
	for columnRows.Next() {
		var cid, notNull, pk int
		var name, dataType string
		var defaultValue sql.NullString
		if err := columnRows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &pk); err != nil {
			_ = columnRows.Close()
			return err
		}
		names = append(names, `"`+strings.ReplaceAll(name, `"`, `""`)+`"`)
	}
	if err := columnRows.Err(); err != nil {
		_ = columnRows.Close()
		return err
	}
	if err := columnRows.Close(); err != nil {
		return err
	}
	list := strings.Join(names, ", ")
	if _, err := tx.ExecContext(ctx, `INSERT INTO `+rebuilt+` (`+list+`) SELECT `+list+` FROM `+table); err != nil {
		return fmt.Errorf("copy passkeys to required-column table: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE `+table); err != nil {
		return fmt.Errorf("replace legacy passkeys table: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `ALTER TABLE `+rebuilt+` RENAME TO `+table); err != nil {
		return fmt.Errorf("rename required-column passkeys table: %w", err)
	}
	for _, statement := range indexes {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("restore passkeys index: %w", err)
		}
	}
	return nil
}
