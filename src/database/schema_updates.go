package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/webappsgo/wthr/src/common/dbtime"
	appconfig "github.com/webappsgo/wthr/src/config"
)

// AI.md requirements Connection Pooling: small-deployment defaults.
const (
	poolMaxOpen     = 25
	poolMaxIdle     = 5
	poolMaxLifetime = 5 * time.Minute
	poolMaxIdleTime = time.Minute
)

// configurePool applies the AI.md requirements pool settings to db. Every database
// connection must be pooled, including the idle-time bound.
func configurePool(db *sql.DB) {
	db.SetMaxOpenConns(poolMaxOpen)
	db.SetMaxIdleConns(poolMaxIdle)
	db.SetConnMaxLifetime(poolMaxLifetime)
	db.SetConnMaxIdleTime(poolMaxIdleTime)
}

// serverSchemaUpdates holds idempotent schema updates applied to server.db on
// every startup. AI.md requirements forbids migration files and version tracking:
// the base ServerSchema creates every table, and each statement here brings an
// older database forward without dropping or renaming anything.
var serverSchemaUpdates = []string{
	`CREATE TABLE IF NOT EXISTS srv_secrets (key VARCHAR(512) PRIMARY KEY, value_enc TEXT NOT NULL, version BIGINT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL)`,
	`ALTER TABLE security_reports ADD COLUMN cve_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE admin_sessions ADD COLUMN token_hash TEXT`,
	`ALTER TABLE admin_sessions ADD COLUMN last_used_at DATETIME`,
	`ALTER TABLE admin_sessions ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`ALTER TABLE admin_sessions ADD COLUMN auth_method TEXT NOT NULL DEFAULT 'password' CHECK (auth_method IN ('password', 'server_token'))`,
	`ALTER TABLE admin_sessions ADD COLUMN idp_sid TEXT`,
	`ALTER TABLE admin_sessions ADD COLUMN idp_sub TEXT`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_oidc_sid ON admin_sessions(source, idp_sid)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_oidc_sub ON admin_sessions(source, idp_sub)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_sessions_token_hash ON admin_sessions(token_hash)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_source ON admin_sessions(source)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_auth_method ON admin_sessions(auth_method)`,
	`ALTER TABLE audit_log ADD COLUMN source TEXT DEFAULT 'api'`,
	`ALTER TABLE server_blocklists ADD COLUMN block_type TEXT NOT NULL DEFAULT 'permanent'`,
	`ALTER TABLE server_blocklists ADD COLUMN offense_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE server_blocklists ADD COLUMN auto_blocked BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE server_blocklists ADD COLUMN blocked_by TEXT`,
	`CREATE TABLE IF NOT EXISTS server_blocklist_history (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		type TEXT NOT NULL CHECK(type IN ('ip', 'cidr')),
		value TEXT NOT NULL,
		reason TEXT,
		source TEXT NOT NULL,
		added_by TEXT,
		added_at DATETIME NOT NULL,
		expires_at DATETIME,
		block_type TEXT NOT NULL,
		offense_count INTEGER NOT NULL DEFAULT 0,
		auto_blocked BOOLEAN NOT NULL DEFAULT 0,
		blocked_by TEXT,
		released_at DATETIME NOT NULL,
		released_by TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE INDEX IF NOT EXISTS idx_blocklist_history_value ON server_blocklist_history(type, value, added_at)`,
	`CREATE INDEX IF NOT EXISTS idx_blocklist_history_retention ON server_blocklist_history(released_at)`,
	`ALTER TABLE server_join_tokens ADD COLUMN token_hash TEXT`,
	`ALTER TABLE server_join_tokens ADD COLUMN id VARCHAR(36) NOT NULL DEFAULT ''`,
	`ALTER TABLE server_join_tokens ADD COLUMN hostname TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_join_tokens ADD COLUMN label TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_join_tokens ADD COLUMN lockout_until DATETIME`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_join_tokens_hash ON server_join_tokens(token_hash)`,
	`CREATE TABLE IF NOT EXISTS cluster_join_tokens (
		id VARCHAR(36) PRIMARY KEY,
		token TEXT UNIQUE,
		token_hash VARCHAR(64),
		hostname TEXT NOT NULL DEFAULT '',
		label TEXT NOT NULL DEFAULT '',
		created_by TEXT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		expires_at DATETIME,
		used_by TEXT,
		used_at DATETIME,
		lockout_until DATETIME
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_cluster_join_tokens_hash ON cluster_join_tokens(token_hash)`,
	`CREATE INDEX IF NOT EXISTS idx_cluster_join_tokens_expires ON cluster_join_tokens(expires_at)`,
	`INSERT INTO cluster_join_tokens (id, token, token_hash, hostname, label, created_by, created_at, expires_at, used_by, used_at, lockout_until)
	 SELECT legacy.id, legacy.token, legacy.token_hash, legacy.hostname, legacy.label, legacy.created_by, legacy.created_at, legacy.expires_at, legacy.used_by, legacy.used_at, legacy.lockout_until
	 FROM server_join_tokens AS legacy
	 WHERE NOT EXISTS (SELECT 1 FROM cluster_join_tokens AS current WHERE current.id = legacy.id OR (legacy.token_hash IS NOT NULL AND current.token_hash = legacy.token_hash))`,
	`ALTER TABLE server_nodes ADD COLUMN joined_at DATETIME`,
	`ALTER TABLE server_nodes ADD COLUMN display_name TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_nodes ADD COLUMN public_url TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE server_nodes ADD COLUMN id VARCHAR(128)`,
	`UPDATE server_nodes SET id = node_id WHERE id IS NULL OR id = ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_nodes_id ON server_nodes(id)`,
	`ALTER TABLE server_nodes ADD COLUMN version TEXT`,
	`ALTER TABLE server_nodes ADD COLUMN commit_hash TEXT`,
	`ALTER TABLE server_nodes ADD COLUMN system_info TEXT`,
	`ALTER TABLE server_nodes ADD COLUMN installation_secret_version INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE server_nodes ADD COLUMN server_security_encryption_key_version INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE server_nodes ADD COLUMN cookie_signing_key_version INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE server_nodes ADD COLUMN csrf_token_secret_version INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE server_nodes ADD COLUMN learned_origins_version DATETIME`,
	`CREATE TABLE IF NOT EXISTS learned_origins (host TEXT PRIMARY KEY, scheme TEXT NOT NULL DEFAULT 'https' CHECK (scheme IN ('http', 'https')), first_seen INTEGER NOT NULL DEFAULT (strftime('%s', 'now')), observed_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')), source TEXT NOT NULL DEFAULT 'trusted_proxy')`,
	`ALTER TABLE learned_origins ADD COLUMN scheme TEXT NOT NULL DEFAULT 'https' CHECK (scheme IN ('http', 'https'))`,
	`ALTER TABLE server_nodes ADD COLUMN secret_drift_since DATETIME`,
	`ALTER TABLE app_secrets ADD COLUMN version INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE app_secrets ADD COLUMN updated_at DATETIME`,
	`UPDATE app_secrets SET updated_at = CURRENT_TIMESTAMP WHERE updated_at IS NULL`,
	`CREATE TABLE IF NOT EXISTS app_secret_revocations (
		name TEXT NOT NULL,
		version INTEGER NOT NULL,
		node_id TEXT NOT NULL,
		revoked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (name, version, node_id)
	)`,
	`CREATE TABLE IF NOT EXISTS cluster_locks (
		lock_name VARCHAR(128) PRIMARY KEY,
		locked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`,
}

// usersSchemaUpdates holds idempotent schema updates applied to users.db on
// every startup. Columns added here also exist in the base UsersSchema, so on a
// fresh database every statement is a no-op that reports "duplicate column".
var usersSchemaUpdates = []string{
	`CREATE TABLE IF NOT EXISTS privacy_requests (
		id TEXT PRIMARY KEY,
		kind TEXT NOT NULL CHECK (kind IN ('export', 'delete')),
		user_id INTEGER,
		subject_ref TEXT NOT NULL,
		status TEXT NOT NULL CHECK (status IN ('queued', 'processing', 'ready', 'completed', 'failed', 'cancelled', 'expired')),
		active_key TEXT NOT NULL UNIQUE,
		attempts INTEGER NOT NULL DEFAULT 0,
		claimed_at INTEGER,
		claimed_by TEXT,
		error_code TEXT,
		file_path TEXT,
		file_size INTEGER,
		run_after INTEGER NOT NULL,
		status_hash TEXT,
		status_expires_at INTEGER,
		status_used_at INTEGER,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		finished_at INTEGER
	)`,
	`CREATE INDEX IF NOT EXISTS idx_privacy_requests_user ON privacy_requests(user_id, created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_privacy_requests_claim ON privacy_requests(status, run_after)`,
	`CREATE TABLE IF NOT EXISTS privacy_subjects (
		subject_ref TEXT PRIMARY KEY,
		user_id INTEGER NOT NULL UNIQUE,
		created_at INTEGER NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS privacy_request_outbox (
		id TEXT PRIMARY KEY,
		request_id TEXT NOT NULL,
		subject_ref TEXT NOT NULL,
		action TEXT NOT NULL,
		payload TEXT NOT NULL,
		status TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'processing', 'completed', 'failed')),
		attempts INTEGER NOT NULL DEFAULT 0,
		run_after INTEGER NOT NULL,
		claimed_at INTEGER,
		claimed_by TEXT,
		error_code TEXT,
		created_at INTEGER NOT NULL,
		finished_at INTEGER
	)`,
	`CREATE INDEX IF NOT EXISTS idx_privacy_outbox_request ON privacy_request_outbox(request_id, status)`,
	`CREATE INDEX IF NOT EXISTS idx_privacy_outbox_claim ON privacy_request_outbox(status, run_after)`,
	`CREATE TABLE IF NOT EXISTS partial_sessions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash TEXT UNIQUE NOT NULL,
		owner_type TEXT NOT NULL CHECK(owner_type IN ('admin', 'user')),
		owner_id INTEGER NOT NULL,
		source TEXT NOT NULL DEFAULT 'local',
		created_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS idx_partial_sessions_owner ON partial_sessions(owner_type, owner_id)`,
	`CREATE INDEX IF NOT EXISTS idx_partial_sessions_expires ON partial_sessions(expires_at)`,
	`ALTER TABLE admin_invites ADD COLUMN revoked_at DATETIME`,
	`ALTER TABLE admin_invites ADD COLUMN use_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE admin_invites ADD COLUMN max_uses INTEGER NOT NULL DEFAULT 1`,
	`ALTER TABLE admins ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`ALTER TABLE admins ADD COLUMN external_id TEXT`,
	`ALTER TABLE admins ADD COLUMN groups_json TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE admins ADD COLUMN last_sync_at DATETIME`,
	`ALTER TABLE users ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`ALTER TABLE users ADD COLUMN external_id TEXT`,
	`ALTER TABLE users ADD COLUMN groups TEXT`,
	`ALTER TABLE users ADD COLUMN last_sync DATETIME`,
	`CREATE TABLE IF NOT EXISTS admin_external_mappings (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		admin_id INTEGER NOT NULL,
		provider_type TEXT NOT NULL CHECK(provider_type IN ('oidc','ldap')),
		provider_name TEXT NOT NULL,
		external_id TEXT NOT NULL,
		email TEXT,
		name TEXT,
		groups_json TEXT NOT NULL DEFAULT '[]',
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		last_sync_at DATETIME,
		UNIQUE(provider_type, provider_name, external_id),
		FOREIGN KEY (admin_id) REFERENCES admins(id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_external_admin ON admin_external_mappings(admin_id)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_external_provider ON admin_external_mappings(provider_type, provider_name, external_id)`,
	`CREATE TABLE IF NOT EXISTS user_security_locations (
		user_id INTEGER PRIMARY KEY,
		country TEXT NOT NULL,
		FOREIGN KEY (user_id) REFERENCES users(id)
	)`,
	`CREATE TABLE IF NOT EXISTS server_roles (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		permissions_json TEXT NOT NULL DEFAULT '[]',
		builtin INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
		updated_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
	)`,
	`ALTER TABLE users ADD COLUMN role_id INTEGER REFERENCES server_roles(id)`,
	`ALTER TABLE users ADD COLUMN account_status TEXT NOT NULL DEFAULT 'active'`,
	`ALTER TABLE users ADD COLUMN lockout_until DATETIME`,
	`ALTER TABLE users ADD COLUMN locked_until DATETIME`,
	`ALTER TABLE users ADD COLUMN failed_attempts INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN purge_after DATETIME`,
	`ALTER TABLE admins ADD COLUMN lockout_until DATETIME`,
	`ALTER TABLE admins ADD COLUMN locked_until DATETIME`,
	`ALTER TABLE admins ADD COLUMN failed_attempts INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE admins ADD COLUMN password_changed_at DATETIME`,
	`ALTER TABLE admins ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN password_changed_at DATETIME`,
	`ALTER TABLE users ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE users ADD COLUMN notification_email_verified BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE user_notifications ADD COLUMN link TEXT`,
	`ALTER TABLE admin_notifications ADD COLUMN link TEXT`,
	`ALTER TABLE user_activity ADD COLUMN created_at INTEGER`,
	`INSERT INTO login_failures(account_kind,account_id,created_at)
	 SELECT old.account_kind,old.account_id,CAST(strftime('%s',old.failed_at) AS INTEGER)
	 FROM account_login_attempts AS old
	 WHERE NOT EXISTS (
		SELECT 1 FROM login_failures AS current
		WHERE current.account_kind=old.account_kind AND current.account_id=old.account_id
		AND current.created_at=CAST(strftime('%s',old.failed_at) AS INTEGER)
	 )`,
	`INSERT INTO user_api_daily_counts(user_id,day,requests)
	 SELECT old.user_id,old.activity_date,old.api_request_count
	 FROM user_activity_daily AS old
	 WHERE NOT EXISTS (
		SELECT 1 FROM user_api_daily_counts AS current
		WHERE current.user_id=old.user_id AND current.day=old.activity_date
	 )`,
	`INSERT INTO user_activity(user_id,event_type,created_at,occurred_at,result)
	 SELECT old.user_id,'login',CAST(strftime('%s',old.created_at) AS INTEGER),old.created_at,
	 CASE WHEN LOWER(COALESCE(old.status,'')) IN ('failed','failure','error') THEN 'failure' ELSE 'success' END
	 FROM user_activity_log AS old
	 WHERE LOWER(old.activity_type) LIKE '%login%'
	 AND NOT EXISTS (SELECT 1 FROM user_activity AS current WHERE current.user_id=old.user_id AND current.event_type='login' AND current.created_at=CAST(strftime('%s',old.created_at) AS INTEGER))`,
	`ALTER TABLE email_verifications ADD COLUMN purpose TEXT NOT NULL DEFAULT 'account'`,
	`ALTER TABLE email_verifications ADD COLUMN token_hash TEXT`,
	`ALTER TABLE email_verifications ADD COLUMN user_type TEXT NOT NULL DEFAULT 'user'`,
	`ALTER TABLE email_verifications ADD COLUMN verified_at DATETIME`,
	`UPDATE email_verifications SET token_hash = token WHERE token_hash IS NULL`,
	`UPDATE email_verifications SET verified_at = used_at WHERE verified_at IS NULL AND used_at IS NOT NULL`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_email_verifications_token_hash ON email_verifications(token_hash)`,
	`CREATE INDEX IF NOT EXISTS idx_email_verifications_owner ON email_verifications(user_type, user_id, purpose)`,
	`CREATE TABLE IF NOT EXISTS user_activations (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash TEXT NOT NULL UNIQUE,
		user_id INTEGER NOT NULL,
		created_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL,
		used_at DATETIME,
		FOREIGN KEY (user_id) REFERENCES users(id)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_user_activations_user ON user_activations(user_id)`,
	`CREATE INDEX IF NOT EXISTS idx_user_activations_expires ON user_activations(expires_at)`,
	`ALTER TABLE tokens ADD COLUMN token_last4 TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE user_preferences ADD COLUMN font_size TEXT NOT NULL DEFAULT 'medium'`,
	`ALTER TABLE user_preferences ADD COLUMN reduce_motion BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE user_preferences ADD COLUMN date_format TEXT NOT NULL DEFAULT 'auto'`,
	`ALTER TABLE user_preferences ADD COLUMN time_format TEXT NOT NULL DEFAULT 'auto'`,
	`ALTER TABLE user_preferences ADD COLUMN notifications TEXT NOT NULL DEFAULT '{}'`,
	`ALTER TABLE user_preferences ADD COLUMN use_tor_network BOOLEAN DEFAULT NULL`,
	`ALTER TABLE user_preferences ADD COLUMN show_email BOOLEAN NOT NULL DEFAULT 0`,
	// Add the AI.md requirements per-event admin preferences to legacy admin rows.
	`ALTER TABLE admin_preferences ADD COLUMN id INTEGER`,
	`ALTER TABLE admin_preferences ADD COLUMN theme TEXT NOT NULL DEFAULT 'dark'`,
	`ALTER TABLE admin_preferences ADD COLUMN font_size TEXT NOT NULL DEFAULT 'medium'`,
	`ALTER TABLE admin_preferences ADD COLUMN reduce_motion BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE admin_preferences ADD COLUMN date_format TEXT NOT NULL DEFAULT 'auto'`,
	`ALTER TABLE admin_preferences ADD COLUMN time_format TEXT NOT NULL DEFAULT 'auto'`,
	`ALTER TABLE admin_preferences ADD COLUMN notifications TEXT NOT NULL DEFAULT '{}'`,
	`ALTER TABLE admin_preferences ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE admin_preferences ADD COLUMN preferences TEXT NOT NULL DEFAULT '{}'`,
	`UPDATE admin_preferences SET id = admin_id WHERE id IS NULL`,
	`UPDATE admin_preferences SET created_at = updated_at WHERE created_at = 0`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_preferences_admin ON admin_preferences(admin_id)`,
	`ALTER TABLE admins ADD COLUMN personal_pgp_public_key TEXT`,
	`ALTER TABLE admins ADD COLUMN email_verified BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE admins ADD COLUMN notification_email TEXT`,
	`ALTER TABLE admins ADD COLUMN notification_email_verified BOOLEAN NOT NULL DEFAULT 0`,
	// Session 2FA pending-state storage
	`ALTER TABLE user_sessions ADD COLUMN data TEXT`,

	// Hashed session tokens replaced the original plaintext session_id column.
	// The old column is left in place and unused per AI.md requirements (add new,
	// never drop), and rows written before the change are never readable
	// because lookups now match on the SHA-256 hash only.
	`ALTER TABLE user_sessions ADD COLUMN token_hash TEXT`,
	`ALTER TABLE user_sessions ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`ALTER TABLE user_sessions ADD COLUMN idp_sid TEXT`,
	`ALTER TABLE user_sessions ADD COLUMN idp_sub TEXT`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_oidc_sid ON user_sessions(source, idp_sid)`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_oidc_sub ON user_sessions(source, idp_sub)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_hash ON user_sessions(token_hash)`,

	// Invite metadata for PART 34 invite-only registration
	`ALTER TABLE user_invites ADD COLUMN username TEXT`,
	`ALTER TABLE user_invites ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`,
	`ALTER TABLE user_invites ADD COLUMN revoked_at DATETIME`,
	`CREATE TABLE IF NOT EXISTS invites (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL CHECK (kind IN ('user', 'server_admin')),
		code_hash TEXT UNIQUE NOT NULL,
		username TEXT,
		role TEXT NOT NULL,
		max_uses INTEGER NOT NULL,
		use_count INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'used', 'revoked', 'expired')),
		revoked_at DATETIME,
		expires_at DATETIME,
		created_by INTEGER,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		used_by INTEGER,
		used_at DATETIME
	)`,
	`CREATE INDEX IF NOT EXISTS idx_invites_kind_created ON invites(kind, created_at)`,
	`CREATE INDEX IF NOT EXISTS idx_invites_expiry_status ON invites(expires_at, status)`,
}

type legacyInvite struct {
	id        int64
	code      string
	username  sql.NullString
	role      string
	createdBy sql.NullInt64
	createdAt any
	expiresAt any
	usedBy    sql.NullInt64
	usedAt    any
	revokedAt any
	maxUses   int
	useCount  int
	kind      string
}

// migrateLegacyInvites copies both legacy invite tables into the shared
// history table and replaces any legacy plaintext code with its SHA-256 hash.
func migrateLegacyInvites(db *sql.DB) error {
	if db == nil {
		return fmt.Errorf("users database is unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), TimeoutMigration)
	defer cancel()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin invite migration: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	var records []legacyInvite
	userRows, err := tx.QueryContext(ctx, `SELECT id, code, COALESCE(username, ''), COALESCE(role, 'user'), created_at, expires_at, used_by, used_at, revoked_at, COALESCE(max_uses, 1), COALESCE(use_count, 0) FROM user_invites`)
	if err != nil {
		return fmt.Errorf("read legacy user invites: %w", err)
	}
	for userRows.Next() {
		var invite legacyInvite
		invite.kind = "user"
		if err := userRows.Scan(&invite.id, &invite.code, &invite.username, &invite.role, &invite.createdAt, &invite.expiresAt, &invite.usedBy, &invite.usedAt, &invite.revokedAt, &invite.maxUses, &invite.useCount); err != nil {
			_ = userRows.Close()
			return fmt.Errorf("scan legacy user invite: %w", err)
		}
		records = append(records, invite)
	}
	if err := userRows.Err(); err != nil {
		_ = userRows.Close()
		return fmt.Errorf("read legacy user invite history: %w", err)
	}
	if err := userRows.Close(); err != nil {
		return fmt.Errorf("close legacy user invite rows: %w", err)
	}

	adminRows, err := tx.QueryContext(ctx, `SELECT token, invited_by, created_at, expires_at, used_by, used_at, revoked_at, COALESCE(max_uses, 1), COALESCE(use_count, 0) FROM admin_invites`)
	if err != nil {
		return fmt.Errorf("read legacy admin invites: %w", err)
	}
	for adminRows.Next() {
		var invite legacyInvite
		invite.kind = "server_admin"
		invite.role = "admin"
		if err := adminRows.Scan(&invite.code, &invite.createdBy, &invite.createdAt, &invite.expiresAt, &invite.usedBy, &invite.usedAt, &invite.revokedAt, &invite.maxUses, &invite.useCount); err != nil {
			_ = adminRows.Close()
			return fmt.Errorf("scan legacy admin invite: %w", err)
		}
		records = append(records, invite)
	}
	if err := adminRows.Err(); err != nil {
		_ = adminRows.Close()
		return fmt.Errorf("read legacy admin invite history: %w", err)
	}
	if err := adminRows.Close(); err != nil {
		return fmt.Errorf("close legacy admin invite rows: %w", err)
	}

	now := time.Now().UTC()
	for _, invite := range records {
		hash := inviteCodeHash(invite.code)
		if invite.kind == "user" && invite.expiresAt == nil {
			if createdAt, ok := dbtime.ParseStoredTimestamp(invite.createdAt); ok {
				invite.expiresAt = dbtime.FormatSQLTimestamp(createdAt.Add(appconfig.GetUserInviteExpiration()))
			}
		}
		var existingKind string
		existingErr := tx.QueryRowContext(ctx, `SELECT kind FROM invites WHERE code_hash = ?`, hash).Scan(&existingKind)
		if existingErr != nil && !errors.Is(existingErr, sql.ErrNoRows) {
			return fmt.Errorf("check migrated invite: %w", existingErr)
		}
		if existingErr == nil && existingKind != invite.kind {
			return fmt.Errorf("invite hash appears in both legacy invite kinds")
		}
		if errors.Is(existingErr, sql.ErrNoRows) {
			status := legacyInviteStatus(invite, now)
			if _, err := tx.ExecContext(ctx, `INSERT INTO invites (kind, code_hash, username, role, max_uses, use_count, status, revoked_at, expires_at, created_by, created_at, used_by, used_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				invite.kind, hash, nullableString(invite.username), invite.role, invite.maxUses, invite.useCount, status,
				invite.revokedAt, invite.expiresAt, nullableInt64(invite.createdBy), invite.createdAt, nullableInt64(invite.usedBy), invite.usedAt); err != nil {
				return fmt.Errorf("migrate legacy %s invite: %w", invite.kind, err)
			}
		}
		if invite.kind == "user" {
			if _, err := tx.ExecContext(ctx, `UPDATE user_invites SET code = ?, email = NULL, invited_by = NULL WHERE id = ?`, hash, invite.id); err != nil {
				return fmt.Errorf("clear legacy user invite credential: %w", err)
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE admin_invites SET token = ? WHERE token = ?`, hash, invite.code); err != nil {
				return fmt.Errorf("clear legacy admin invite credential: %w", err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit invite migration: %w", err)
	}
	committed = true
	return nil
}

func inviteCodeHash(value string) string {
	if len(value) == 64 {
		if _, err := hex.DecodeString(value); err == nil {
			return strings.ToLower(value)
		}
	}
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

func legacyInviteStatus(invite legacyInvite, now time.Time) string {
	if invite.revokedAt != nil {
		return "revoked"
	}
	if invite.usedAt != nil || invite.maxUses > 0 && invite.useCount >= invite.maxUses {
		return "used"
	}
	if expiresAt, ok := dbtime.ParseStoredTimestamp(invite.expiresAt); ok && !expiresAt.After(now) {
		return "expired"
	}
	return "active"
}

func nullableInt64(value sql.NullInt64) any {
	if !value.Valid {
		return nil
	}
	return value.Int64
}

func nullableString(value sql.NullString) any {
	if !value.Valid || value.String == "" {
		return nil
	}
	return value.String
}

// applySchemaUpdates runs every statement in updates against db, ignoring
// errors that only mean the column or index is already present. AI.md requirements:
// schema/DDL statements use the Migration timeout tier.
func applySchemaUpdates(db *sql.DB, updates []string) error {
	phases := [4][]string{}
	for _, stmt := range updates {
		normalized := strings.ToUpper(strings.TrimSpace(stmt))
		switch {
		case strings.HasPrefix(normalized, "CREATE TABLE"):
			phases[0] = append(phases[0], stmt)
		case strings.HasPrefix(normalized, "ALTER TABLE") && strings.Contains(normalized, " ADD COLUMN "):
			phases[1] = append(phases[1], stmt)
		case strings.HasPrefix(normalized, "CREATE INDEX"), strings.HasPrefix(normalized, "CREATE UNIQUE INDEX"), strings.HasPrefix(normalized, "CREATE VIEW"), strings.HasPrefix(normalized, "CREATE TRIGGER"):
			phases[3] = append(phases[3], stmt)
		default:
			phases[2] = append(phases[2], stmt)
		}
	}

	if err := applySchemaUpdatePhases(db, phases, 0, len(phases)); err != nil {
		return err
	}
	return migrateLegacyUserActivityTimestamp(db)
}

func applySchemaUpdatesBeforeIndexes(db *sql.DB, updates []string) error {
	phases := schemaUpdatePhases(updates)
	if err := applySchemaUpdatePhases(db, phases, 0, 3); err != nil {
		return err
	}
	return migrateLegacyUserActivityTimestamp(db)
}

func migrateLegacyUserActivityTimestamp(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA table_info(user_activity)`)
	if err != nil {
		return err
	}
	columns := make(map[string]struct{})
	for rows.Next() {
		var cid int
		var name, dataType string
		var notNull, primaryKey int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &dataType, &notNull, &defaultValue, &primaryKey); err != nil {
			_ = rows.Close()
			return err
		}
		columns[name] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	_, hasCreatedAt := columns["created_at"]
	_, hasOccurredAt := columns["occurred_at"]
	if hasCreatedAt && hasOccurredAt {
		if _, err := ExecContext(context.Background(), db, TimeoutMigration, `UPDATE user_activity SET created_at=CAST(strftime('%s',occurred_at) AS INTEGER) WHERE created_at IS NULL`); err != nil {
			return fmt.Errorf("migrate legacy user activity timestamps: %w", err)
		}
	}
	return nil
}

func applySchemaIndexes(db *sql.DB, updates []string) error {
	phases := schemaUpdatePhases(updates)
	return applySchemaUpdatePhases(db, phases, 3, 4)
}

func schemaUpdatePhases(updates []string) [4][]string {
	phases := [4][]string{}
	for _, stmt := range updates {
		normalized := strings.ToUpper(strings.TrimSpace(stmt))
		switch {
		case strings.HasPrefix(normalized, "CREATE TABLE"):
			phases[0] = append(phases[0], stmt)
		case strings.HasPrefix(normalized, "ALTER TABLE") && strings.Contains(normalized, " ADD COLUMN "):
			phases[1] = append(phases[1], stmt)
		case strings.HasPrefix(normalized, "CREATE INDEX"), strings.HasPrefix(normalized, "CREATE UNIQUE INDEX"), strings.HasPrefix(normalized, "CREATE VIEW"), strings.HasPrefix(normalized, "CREATE TRIGGER"):
			phases[3] = append(phases[3], stmt)
		default:
			phases[2] = append(phases[2], stmt)
		}
	}
	return phases
}

func applySchemaUpdatePhases(db *sql.DB, phases [4][]string, first, last int) error {
	ctx := context.Background()
	for _, phase := range phases[first:last] {
		for _, stmt := range phase {
			if _, err := ExecContext(ctx, db, TimeoutMigration, stmt); err != nil {
				if isColumnExistsError(err) {
					continue
				}
				return fmt.Errorf("schema update %q: %w", stmt, err)
			}
		}
	}

	return nil
}

func executeSchemaBase(db *sql.DB, schema string, indexes bool) error {
	ctx := context.Background()
	for _, statement := range strings.Split(stripSQLLineComments(schema), ";") {
		statement = strings.TrimSpace(statement)
		if statement == "" {
			continue
		}
		normalized := strings.ToUpper(statement)
		isIndex := strings.HasPrefix(normalized, "CREATE INDEX") || strings.HasPrefix(normalized, "CREATE UNIQUE INDEX") || strings.HasPrefix(normalized, "CREATE VIEW") || strings.HasPrefix(normalized, "CREATE TRIGGER")
		if isIndex != indexes {
			continue
		}
		if _, err := ExecContext(ctx, db, TimeoutMigration, statement); err != nil {
			return fmt.Errorf("create base schema statement %q: %w", statement, err)
		}
	}
	return nil
}

// isColumnExistsError reports whether err is a driver complaint that the object
// a schema update adds is already present. SQLite, PostgreSQL and MySQL each
// word this differently, so every known phrasing is matched.
func isColumnExistsError(err error) bool {
	if err == nil {
		return false
	}

	msg := strings.ToLower(err.Error())

	return strings.Contains(msg, "duplicate column") ||
		strings.Contains(msg, "already exists") ||
		strings.Contains(msg, "duplicate key name")
}

// migrateLegacyAdminSessions replaces plaintext session IDs with UUID row IDs
// and stores a SHA-256 digest of each legacy cookie token. The migration is
// restart-safe: each row is updated only while its token_hash is NULL.
func migrateLegacyAdminSessions(db *sql.DB) error {
	rows, err := QueryContext(context.Background(), db, TimeoutMigration, `
		SELECT id FROM admin_sessions WHERE token_hash IS NULL
	`)
	if err != nil {
		return fmt.Errorf("query legacy admin sessions: %w", err)
	}
	var legacyTokens []string
	for rows.Next() {
		var token string
		if err := rows.Scan(&token); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scan legacy admin session: %w", err)
		}
		legacyTokens = append(legacyTokens, token)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate legacy admin sessions: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close legacy admin session rows: %w", err)
	}

	for _, rawToken := range legacyTokens {
		digest := sha256.Sum256([]byte(rawToken))
		_, err := ExecContext(context.Background(), db, TimeoutMigration, `
			UPDATE admin_sessions
			SET id = ?, token_hash = ?
			WHERE id = ? AND token_hash IS NULL
		`, uuid.NewString(), hex.EncodeToString(digest[:]), rawToken)
		if err != nil {
			return fmt.Errorf("migrate legacy admin session: %w", err)
		}
	}

	return nil
}
