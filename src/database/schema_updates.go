package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// AI.md PART 10 Connection Pooling: small-deployment defaults.
const (
	poolMaxOpen     = 25
	poolMaxIdle     = 5
	poolMaxLifetime = 5 * time.Minute
	poolMaxIdleTime = time.Minute
)

// configurePool applies the AI.md PART 10 pool settings to db. Every database
// connection must be pooled, including the idle-time bound.
func configurePool(db *sql.DB) {
	db.SetMaxOpenConns(poolMaxOpen)
	db.SetMaxIdleConns(poolMaxIdle)
	db.SetConnMaxLifetime(poolMaxLifetime)
	db.SetConnMaxIdleTime(poolMaxIdleTime)
}

// serverSchemaUpdates holds idempotent schema updates applied to server.db on
// every startup. AI.md PART 10 forbids migration files and version tracking:
// the base ServerSchema creates every table, and each statement here brings an
// older database forward without dropping or renaming anything.
var serverSchemaUpdates = []string{
	`CREATE TABLE IF NOT EXISTS secrets (key VARCHAR(512) PRIMARY KEY, value_enc TEXT NOT NULL, version BIGINT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL)`,
	`ALTER TABLE security_reports ADD COLUMN cve_id TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE admin_sessions ADD COLUMN token_hash TEXT`,
	`ALTER TABLE admin_sessions ADD COLUMN last_used_at DATETIME`,
	`ALTER TABLE admin_sessions ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_sessions_token_hash ON admin_sessions(token_hash)`,
	`ALTER TABLE audit_log ADD COLUMN source TEXT DEFAULT 'api'`,
	`ALTER TABLE server_blocklists ADD COLUMN block_type TEXT NOT NULL DEFAULT 'permanent'`,
	`ALTER TABLE server_blocklists ADD COLUMN offense_count INTEGER NOT NULL DEFAULT 0`,
	`ALTER TABLE server_blocklists ADD COLUMN auto_blocked BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE server_blocklists ADD COLUMN blocked_by TEXT`,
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
	`ALTER TABLE admin_invites ADD COLUMN revoked_at DATETIME`,
	`ALTER TABLE admins ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`ALTER TABLE admins ADD COLUMN external_id TEXT`,
	`ALTER TABLE admins ADD COLUMN groups_json TEXT NOT NULL DEFAULT '[]'`,
	`ALTER TABLE admins ADD COLUMN last_sync_at DATETIME`,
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
	`ALTER TABLE users ADD COLUMN purge_after DATETIME`,
	`ALTER TABLE admins ADD COLUMN lockout_until DATETIME`,
	`ALTER TABLE users ADD COLUMN password_changed_at DATETIME`,
	`ALTER TABLE users ADD COLUMN notification_email_verified BOOLEAN NOT NULL DEFAULT 0`,
	`INSERT INTO user_activity(user_id,event_type,occurred_at,result)
	 SELECT old.user_id,'login',old.created_at,
	 CASE WHEN LOWER(COALESCE(old.status,'')) IN ('failed','failure','error') THEN 'failure' ELSE 'success' END
	 FROM user_activity_log AS old
	 WHERE LOWER(old.activity_type) LIKE '%login%'
	 AND NOT EXISTS (SELECT 1 FROM user_activity AS current WHERE current.user_id=old.user_id AND current.event_type='login' AND current.occurred_at=old.created_at)`,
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
	`ALTER TABLE user_preferences ADD COLUMN date_format TEXT NOT NULL DEFAULT 'YYYY-MM-DD'`,
	`ALTER TABLE user_preferences ADD COLUMN time_format TEXT NOT NULL DEFAULT '24h'`,
	`ALTER TABLE user_preferences ADD COLUMN notifications TEXT NOT NULL DEFAULT '{}'`,
	`ALTER TABLE user_preferences ADD COLUMN use_tor_network BOOLEAN DEFAULT NULL`,
	`ALTER TABLE user_preferences ADD COLUMN show_email BOOLEAN NOT NULL DEFAULT 0`,
	// Add the AI.md PART 17 per-event admin preferences to legacy admin rows.
	`ALTER TABLE admin_preferences ADD COLUMN id INTEGER`,
	`ALTER TABLE admin_preferences ADD COLUMN theme TEXT NOT NULL DEFAULT 'dark'`,
	`ALTER TABLE admin_preferences ADD COLUMN font_size TEXT NOT NULL DEFAULT 'medium'`,
	`ALTER TABLE admin_preferences ADD COLUMN reduce_motion BOOLEAN NOT NULL DEFAULT 0`,
	`ALTER TABLE admin_preferences ADD COLUMN date_format TEXT NOT NULL DEFAULT 'YYYY-MM-DD'`,
	`ALTER TABLE admin_preferences ADD COLUMN time_format TEXT NOT NULL DEFAULT '24h'`,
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
	// The old column is left in place and unused per AI.md PART 10 (add new,
	// never drop), and rows written before the change are never readable
	// because lookups now match on the SHA-256 hash only.
	`ALTER TABLE user_sessions ADD COLUMN token_hash TEXT`,
	`ALTER TABLE user_sessions ADD COLUMN source TEXT NOT NULL DEFAULT 'local'`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_hash ON user_sessions(token_hash)`,

	// Invite metadata for PART 34 invite-only registration
	`ALTER TABLE user_invites ADD COLUMN username TEXT`,
	`ALTER TABLE user_invites ADD COLUMN role TEXT NOT NULL DEFAULT 'user'`,
}

// applySchemaUpdates runs every statement in updates against db, ignoring
// errors that only mean the column or index is already present. AI.md PART 10:
// schema/DDL statements use the Migration timeout tier.
func applySchemaUpdates(db *sql.DB, updates []string) error {
	ctx := context.Background()

	for _, stmt := range updates {
		if _, err := ExecContext(ctx, db, TimeoutMigration, stmt); err != nil {
			if isColumnExistsError(err) {
				continue
			}
			return fmt.Errorf("schema update %q: %w", stmt, err)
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
