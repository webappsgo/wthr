package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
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
// every startup. The schema definitions create every table in its current
// form; these statements add tables and indexes that are not in the base schema.
var serverSchemaUpdates = []string{
	`CREATE TABLE IF NOT EXISTS srv_secrets (key VARCHAR(512) PRIMARY KEY, value_enc TEXT NOT NULL, version BIGINT NOT NULL, updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP, updated_by VARCHAR(255) NOT NULL)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_oidc_sid ON admin_sessions(source, idp_sid)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_oidc_sub ON admin_sessions(source, idp_sub)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_sessions_token_hash ON admin_sessions(token_hash)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_source ON admin_sessions(source)`,
	`CREATE INDEX IF NOT EXISTS idx_admin_sessions_auth_method ON admin_sessions(auth_method)`,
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
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_nodes_id ON server_nodes(id)`,
	`CREATE TABLE IF NOT EXISTS learned_origins (host TEXT PRIMARY KEY, scheme TEXT NOT NULL DEFAULT 'https' CHECK (scheme IN ('http', 'https')), first_seen INTEGER NOT NULL DEFAULT (strftime('%s', 'now')), observed_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')), source TEXT NOT NULL DEFAULT 'trusted_proxy')`,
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
// every startup. The base UsersSchema and current CREATE statements define
// columns in their final form; no prior schema is converted.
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
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_preferences_admin ON admin_preferences(admin_id)`,
	// Session 2FA pending-state storage

	// Hashed session tokens replaced the original plaintext session_id column.
	// The old column is left in place and unused per AI.md requirements (add new,
	// never drop), and rows written before the change are never readable
	// because lookups now match on the SHA-256 hash only.
	`CREATE INDEX IF NOT EXISTS idx_sessions_oidc_sid ON user_sessions(source, idp_sid)`,
	`CREATE INDEX IF NOT EXISTS idx_sessions_oidc_sub ON user_sessions(source, idp_sub)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_sessions_hash ON user_sessions(token_hash)`,

	// Invite metadata for PART 34 invite-only registration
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

	return applySchemaUpdatePhases(db, phases, 0, len(phases))
}

func applySchemaUpdatesBeforeIndexes(db *sql.DB, updates []string) error {
	phases := schemaUpdatePhases(updates)
	return applySchemaUpdatePhases(db, phases, 0, 3)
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
