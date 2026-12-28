package database

// UsersSchema contains all user-related tables per AI.md requirements
const UsersSchema = `
-- Regular-user roles are canonical in users.db; role slugs remain a read-only
-- compatibility column while existing integrations migrate to role_id.
CREATE TABLE IF NOT EXISTS server_roles (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL UNIQUE,
	permissions_json TEXT NOT NULL DEFAULT '[]',
	builtin INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	updated_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
);

-- User Accounts table (regular users only, NO admins)
-- Per AI.md requirements: Multi-user support with profile fields
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT UNIQUE NOT NULL,
	email TEXT UNIQUE NOT NULL,
	notification_email TEXT,
	phone TEXT,
	display_name TEXT,
	password_hash TEXT,
	account_status TEXT NOT NULL DEFAULT 'active',
	lockout_until DATETIME,
	locked_until DATETIME,
	failed_attempts INTEGER NOT NULL DEFAULT 0,
	purge_after DATETIME,
	password_changed_at DATETIME,
	must_change_password BOOLEAN NOT NULL DEFAULT 0,
	role TEXT DEFAULT 'user',
	role_id INTEGER NOT NULL DEFAULT 3 REFERENCES server_roles(id),
	-- Profile visibility per AI.md requirements: public or private
	visibility TEXT DEFAULT 'public',
	-- Avatar settings per AI.md requirements: gravatar or upload
	avatar_type TEXT DEFAULT 'gravatar',
	avatar_url TEXT,
	-- Profile fields per AI.md requirements
	bio TEXT,
	website TEXT,
	location TEXT,
	timezone TEXT,
	email_verified BOOLEAN DEFAULT 0,
	notification_email_verified BOOLEAN DEFAULT 0,
	phone_verified BOOLEAN DEFAULT 0,
	is_active BOOLEAN DEFAULT 1,
	is_banned BOOLEAN DEFAULT 0,
	ban_reason TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_login_at DATETIME,
	last_login_ip TEXT,
	-- OIDC/LDAP/SAML identity currently associated with this account
	source VARCHAR(255) NOT NULL DEFAULT 'local',
	external_id VARCHAR(255),
	groups TEXT,
	last_sync DATETIME
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_users_phone_unique ON users(phone);
CREATE INDEX IF NOT EXISTS idx_user_username ON users(username);
CREATE INDEX IF NOT EXISTS idx_user_email ON users(email);
CREATE INDEX IF NOT EXISTS idx_user_phone ON users(phone);
CREATE INDEX IF NOT EXISTS idx_user_active ON users(is_active);
CREATE INDEX IF NOT EXISTS idx_user_banned ON users(is_banned);

-- Unified API tokens table for every owner type (AI.md requirements): adm_ tokens belong to
-- admins, usr_ tokens to users. owner_id is a logical foreign key to admins.id or users.id.
-- Only the SHA-256 hash and an 8 character display prefix are stored.
CREATE TABLE IF NOT EXISTS tokens (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	owner_type TEXT NOT NULL DEFAULT 'user' CHECK(owner_type IN ('admin', 'user', 'org')),
	owner_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	token_hash TEXT UNIQUE NOT NULL,
	token_prefix TEXT NOT NULL,
	token_last4 TEXT NOT NULL,
	scope TEXT NOT NULL DEFAULT 'global',
	expires_at DATETIME,
	last_used_at DATETIME,
	last_used_ip TEXT,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(owner_type, owner_id, name)
);

CREATE INDEX IF NOT EXISTS idx_tokens_hash ON tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_tokens_owner ON tokens(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_tokens_expires ON tokens(expires_at);

CREATE TABLE IF NOT EXISTS partial_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT UNIQUE NOT NULL,
	owner_type TEXT NOT NULL CHECK(owner_type IN ('admin', 'user')),
	owner_id INTEGER NOT NULL,
	source VARCHAR(255) NOT NULL DEFAULT 'local',
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_partial_sessions_owner ON partial_sessions(owner_type, owner_id);
CREATE INDEX IF NOT EXISTS idx_partial_sessions_expires ON partial_sessions(expires_at);

-- User Sessions table (web sessions for regular users)
-- token_hash stores SHA-256(raw_token) per IDEA.md security requirements.
-- The raw token is set in the HttpOnly cookie; it is never stored plaintext.
CREATE TABLE IF NOT EXISTS user_sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	token_hash TEXT UNIQUE NOT NULL,
	ip_address TEXT,
	user_agent TEXT,
	data TEXT,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	expires_at DATETIME NOT NULL,
	last_used_at DATETIME,
	source TEXT NOT NULL DEFAULT 'local',
	idp_sid TEXT,
	idp_sub TEXT,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_sessions_user ON user_sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON user_sessions(expires_at);

CREATE TABLE IF NOT EXISTS user_security_locations (
	user_id INTEGER PRIMARY KEY,
	country TEXT NOT NULL,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

-- User Invites table (for invite-only registration)
CREATE TABLE IF NOT EXISTS user_invites (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	code TEXT UNIQUE NOT NULL,
	username TEXT,
	email TEXT,
	invited_by INTEGER,
	role TEXT NOT NULL DEFAULT 'user',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME,
	used_by INTEGER,
	used_at DATETIME,
	max_uses INTEGER DEFAULT 1,
	use_count INTEGER DEFAULT 0,
	revoked_at DATETIME,
	FOREIGN KEY (invited_by) REFERENCES users(id),
	FOREIGN KEY (used_by) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_invites_code ON user_invites(code);
CREATE INDEX IF NOT EXISTS idx_invites_email ON user_invites(email);
CREATE INDEX IF NOT EXISTS idx_invites_expires ON user_invites(expires_at);

-- Saved Locations table (user-specific weather locations)
CREATE TABLE IF NOT EXISTS user_saved_locations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	name TEXT NOT NULL,
	latitude REAL NOT NULL,
	longitude REAL NOT NULL,
	timezone TEXT,
	alerts_enabled BOOLEAN DEFAULT 1,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_locations_user ON user_saved_locations(user_id);

-- Weather Alerts table (alerts for saved locations)
CREATE TABLE IF NOT EXISTS user_weather_alerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	location_id INTEGER NOT NULL,
	alert_type TEXT NOT NULL,
	severity TEXT NOT NULL CHECK(severity IN ('info', 'warning', 'severe', 'critical')),
	title TEXT NOT NULL,
	message TEXT NOT NULL,
	source TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME,
	FOREIGN KEY (location_id) REFERENCES user_saved_locations(id)
);

CREATE INDEX IF NOT EXISTS idx_alerts_location ON user_weather_alerts(location_id);
CREATE INDEX IF NOT EXISTS idx_alerts_expires ON user_weather_alerts(expires_at);

-- Weather alert deduplication history (tracks which alerts have been sent to avoid re-notifying within 6 hours)
CREATE TABLE IF NOT EXISTS user_weather_alert_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	location_id INTEGER NOT NULL,
	alert_type TEXT NOT NULL,
	sent_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id),
	FOREIGN KEY (location_id) REFERENCES user_saved_locations(id)
);

CREATE INDEX IF NOT EXISTS idx_alert_hist_user ON user_weather_alert_history(user_id);
CREATE INDEX IF NOT EXISTS idx_alert_hist_location ON user_weather_alert_history(location_id);
CREATE INDEX IF NOT EXISTS idx_alert_hist_sent ON user_weather_alert_history(sent_at);

-- User Notifications table (AI.md requirements: WebUI notifications)
CREATE TABLE IF NOT EXISTS user_notifications (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('success', 'info', 'warning', 'error', 'security')),
	display TEXT NOT NULL CHECK(display IN ('toast', 'banner', 'center')) DEFAULT 'toast',
	title TEXT NOT NULL,
	message TEXT NOT NULL,
	link TEXT,
	action_json TEXT,
	read BOOLEAN DEFAULT 0,
	dismissed BOOLEAN DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	expires_at DATETIME,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_notif_user ON user_notifications(user_id);
CREATE INDEX IF NOT EXISTS idx_notif_read ON user_notifications(read);
CREATE INDEX IF NOT EXISTS idx_notif_created ON user_notifications(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_notif_expires ON user_notifications(expires_at);

-- User Notification Preferences table (AI.md requirements)
CREATE TABLE IF NOT EXISTS user_notification_preferences (
	user_id INTEGER PRIMARY KEY,
	enable_toast BOOLEAN DEFAULT 1,
	enable_banner BOOLEAN DEFAULT 1,
	enable_center BOOLEAN DEFAULT 1,
	enable_sound BOOLEAN DEFAULT 0,
	toast_duration_success INTEGER DEFAULT 5,
	toast_duration_info INTEGER DEFAULT 5,
	toast_duration_warning INTEGER DEFAULT 10,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

-- Per-channel delivery preferences for a user (one row per user + channel type)
-- Distinct from user_notification_preferences, which holds the WebUI display preferences
CREATE TABLE IF NOT EXISTS user_notification_channel_preferences (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	channel_type TEXT NOT NULL,
	enabled BOOLEAN DEFAULT 1,
	priority INTEGER DEFAULT 5,
	quiet_hours_start TIME,
	quiet_hours_end TIME,
	config TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id),
	UNIQUE(user_id, channel_type)
);

CREATE INDEX IF NOT EXISTS idx_notif_chan_prefs_user ON user_notification_channel_preferences(user_id);
CREATE INDEX IF NOT EXISTS idx_notif_chan_prefs_channel ON user_notification_channel_preferences(channel_type);
CREATE INDEX IF NOT EXISTS idx_notif_chan_prefs_enabled ON user_notification_channel_preferences(enabled);

-- Notification Subscriptions table (which event categories a user subscribes to)
CREATE TABLE IF NOT EXISTS notification_subscriptions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	subscription_type TEXT NOT NULL,
	subscription_category TEXT NOT NULL,
	enabled BOOLEAN DEFAULT 1,
	config TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id),
	UNIQUE(user_id, subscription_type, subscription_category)
);

CREATE INDEX IF NOT EXISTS idx_notif_subs_user ON notification_subscriptions(user_id);
CREATE INDEX IF NOT EXISTS idx_notif_subs_type ON notification_subscriptions(subscription_type);
CREATE INDEX IF NOT EXISTS idx_notif_subs_enabled ON notification_subscriptions(enabled);

-- Recovery keys (one set per account, shared by TOTP and passkeys)
CREATE TABLE IF NOT EXISTS recovery_keys (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_type TEXT NOT NULL CHECK (user_type IN ('admin', 'user')),
	user_id INTEGER NOT NULL,
	set_id TEXT NOT NULL,
	key_hash TEXT NOT NULL UNIQUE,
	state TEXT NOT NULL DEFAULT 'pending_ack' CHECK (state IN ('pending_ack', 'active')),
	used_at INTEGER,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_recovery_keys_user ON recovery_keys(user_type, user_id, set_id);

CREATE TABLE IF NOT EXISTS recovery_acknowledgements (
	id_hash TEXT PRIMARY KEY,
	user_type TEXT NOT NULL CHECK (user_type IN ('admin', 'user')),
	user_id INTEGER NOT NULL,
	credential_kind TEXT NOT NULL CHECK (credential_kind IN ('totp', 'passkey')),
	credential_id TEXT NOT NULL,
	set_id TEXT NOT NULL,
	expires_at INTEGER NOT NULL,
	used_at INTEGER
);

-- User Preferences table (settings per user)
CREATE TABLE IF NOT EXISTS user_preferences (
	user_id INTEGER PRIMARY KEY,
	theme TEXT NOT NULL DEFAULT 'dark',
	font_size TEXT NOT NULL DEFAULT 'medium',
	reduce_motion BOOLEAN NOT NULL DEFAULT 0,
	date_format TEXT NOT NULL DEFAULT 'auto',
	time_format TEXT NOT NULL DEFAULT 'auto',
	temperature_unit TEXT DEFAULT 'celsius',
	pressure_unit TEXT DEFAULT 'hPa',
	wind_speed_unit TEXT DEFAULT 'kmh',
	precipitation_unit TEXT DEFAULT 'mm',
	use_tor_network BOOLEAN DEFAULT NULL,
	show_email BOOLEAN NOT NULL DEFAULT 0,
	notifications TEXT NOT NULL DEFAULT '{}',
	notifications_enabled BOOLEAN DEFAULT 1,
	email_notifications BOOLEAN DEFAULT 1,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

-- Account consent choices are append-only; anonymous cookie consent is not stored here.
CREATE TABLE IF NOT EXISTS user_consents (
	id TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE NO ACTION,
	category TEXT NOT NULL CHECK (category IN ('essential', 'preferences', 'analytics')),
	granted BOOLEAN NOT NULL CHECK (granted IN (0, 1)),
	policy_version TEXT NOT NULL,
	source TEXT NOT NULL CHECK (source IN ('account_update', 'user_import', 'web_consent')),
	occurred_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_user_consents_user_time ON user_consents(user_id, occurred_at);

-- Admins table (Server Admins live in users.db per AI.md requirements; regular accounts are in users)
-- AI.md requirements: API tokens stored as SHA-256 hash, never plaintext
CREATE TABLE IF NOT EXISTS admins (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT UNIQUE NOT NULL,
	email TEXT UNIQUE NOT NULL,
	email_verified BOOLEAN NOT NULL DEFAULT 0,
	notification_email TEXT,
	notification_email_verified BOOLEAN NOT NULL DEFAULT 0,
	password_hash TEXT NOT NULL,
	password_changed_at DATETIME,
	must_change_password BOOLEAN NOT NULL DEFAULT 0,
	is_super_admin BOOLEAN DEFAULT 0,
	is_active BOOLEAN DEFAULT 1,
	lockout_until DATETIME,
	locked_until DATETIME,
	failed_attempts INTEGER NOT NULL DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_login_at DATETIME,
	source VARCHAR(255) NOT NULL DEFAULT 'local',
	external_id VARCHAR(255),
	groups_json TEXT NOT NULL DEFAULT '[]',
	last_sync_at DATETIME,
	personal_pgp_public_key TEXT
);

-- Setup progress is durable across restarts and is kept with the pending
-- administrator and API token so final activation can be committed atomically.
CREATE TABLE IF NOT EXISTS setup_progress (
	step TEXT PRIMARY KEY,
	status TEXT NOT NULL CHECK (status IN ('pending', 'done')),
	value TEXT NOT NULL DEFAULT '{}',
	updated_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS password_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_kind TEXT NOT NULL CHECK(account_kind IN ('admin', 'user')),
	account_id INTEGER NOT NULL,
	hash TEXT NOT NULL,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_password_history_owner ON password_history(account_kind, account_id, created_at DESC);

CREATE TABLE IF NOT EXISTS account_login_attempts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_kind TEXT NOT NULL CHECK(account_kind IN ('user','admin')),
	account_id INTEGER NOT NULL,
	failed_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_account_login_attempts_window ON account_login_attempts(account_kind, account_id, failed_at);

CREATE TABLE IF NOT EXISTS login_failures (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	account_kind TEXT NOT NULL CHECK(account_kind IN ('user','admin')),
	account_id INTEGER NOT NULL,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
);
CREATE INDEX IF NOT EXISTS idx_login_failures_window ON login_failures(account_kind, account_id, created_at);

CREATE TABLE IF NOT EXISTS account_locks (
	account_kind TEXT NOT NULL CHECK(account_kind IN ('user','admin')),
	account_id INTEGER NOT NULL,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	PRIMARY KEY(account_kind, account_id)
);

CREATE TABLE IF NOT EXISTS admin_saml_mappings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	admin_id INTEGER NOT NULL,
	provider_name TEXT NOT NULL,
	external_id TEXT NOT NULL,
	email TEXT,
	name TEXT,
	groups_json TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_sync_at DATETIME,
	UNIQUE(provider_name, external_id),
	FOREIGN KEY (admin_id) REFERENCES admins(id)
);
CREATE INDEX IF NOT EXISTS idx_admin_saml_admin ON admin_saml_mappings(admin_id);
CREATE INDEX IF NOT EXISTS idx_admin_saml_provider ON admin_saml_mappings(provider_name, external_id);

CREATE TABLE IF NOT EXISTS admin_external_mappings (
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
);
CREATE INDEX IF NOT EXISTS idx_admin_external_admin ON admin_external_mappings(admin_id);
CREATE INDEX IF NOT EXISTS idx_admin_external_provider ON admin_external_mappings(provider_type, provider_name, external_id);


CREATE INDEX IF NOT EXISTS idx_admin_username ON admins(username);
CREATE INDEX IF NOT EXISTS idx_admin_email ON admins(email);

CREATE TABLE IF NOT EXISTS totp_secrets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_type TEXT NOT NULL CHECK (user_type IN ('admin', 'user')),
	user_id INTEGER NOT NULL,
	secret TEXT NOT NULL,
	state TEXT NOT NULL DEFAULT 'pending_setup' CHECK (state IN ('pending_setup', 'pending_ack', 'active')),
	pending_expires_at INTEGER,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	last_used INTEGER
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_totp_user ON totp_secrets(user_type, user_id);

-- Anonymous Server Admin invite tokens; only the token hash is stored.
CREATE TABLE IF NOT EXISTS admin_invites (
	token TEXT PRIMARY KEY,
	invited_by INTEGER NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME NOT NULL,
	used_by INTEGER,
	used_at DATETIME,
	revoked_at DATETIME,
	use_count INTEGER NOT NULL DEFAULT 0,
	max_uses INTEGER NOT NULL DEFAULT 1,
	FOREIGN KEY (invited_by) REFERENCES admins(id),
	FOREIGN KEY (used_by) REFERENCES admins(id)
);

CREATE INDEX IF NOT EXISTS idx_admin_invites_expires ON admin_invites(expires_at);
CREATE INDEX IF NOT EXISTS idx_admin_invites_invited_by ON admin_invites(invited_by);

-- Canonical shared invite history for regular-user and Server Admin invites.
CREATE TABLE IF NOT EXISTS invites (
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
);
CREATE INDEX IF NOT EXISTS idx_invites_kind_created ON invites(kind, created_at);
CREATE INDEX IF NOT EXISTS idx_invites_expiry_status ON invites(expires_at, status);

-- Admin Notifications table (AI.md requirements: WebUI notifications for admins)
CREATE TABLE IF NOT EXISTS admin_notifications (
	id TEXT PRIMARY KEY,
	admin_id INTEGER NOT NULL,
	type TEXT NOT NULL CHECK(type IN ('success', 'info', 'warning', 'error', 'security')),
	display TEXT NOT NULL CHECK(display IN ('toast', 'banner', 'center')) DEFAULT 'toast',
	title TEXT NOT NULL,
	message TEXT NOT NULL,
	link TEXT,
	action_json TEXT,
	read BOOLEAN DEFAULT 0,
	dismissed BOOLEAN DEFAULT 0,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	expires_at DATETIME,
	FOREIGN KEY (admin_id) REFERENCES admins(id)
);

CREATE INDEX IF NOT EXISTS idx_admin_notif_admin ON admin_notifications(admin_id);
CREATE INDEX IF NOT EXISTS idx_admin_notif_read ON admin_notifications(read);
CREATE INDEX IF NOT EXISTS idx_admin_notif_created ON admin_notifications(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_admin_notif_expires ON admin_notifications(expires_at);

-- Admin Notification Preferences table (AI.md requirements)
CREATE TABLE IF NOT EXISTS admin_notification_preferences (
	admin_id INTEGER PRIMARY KEY,
	enable_toast BOOLEAN DEFAULT 1,
	enable_banner BOOLEAN DEFAULT 1,
	enable_center BOOLEAN DEFAULT 1,
	enable_sound BOOLEAN DEFAULT 0,
	toast_duration_success INTEGER DEFAULT 5,
	toast_duration_info INTEGER DEFAULT 5,
	toast_duration_warning INTEGER DEFAULT 10,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (admin_id) REFERENCES admins(id)
);

-- Admin Preferences table (settings per admin)
CREATE TABLE IF NOT EXISTS admin_preferences (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	admin_id INTEGER NOT NULL UNIQUE,
	theme TEXT NOT NULL DEFAULT 'dark',
	font_size TEXT NOT NULL DEFAULT 'medium',
	reduce_motion BOOLEAN NOT NULL DEFAULT 0,
	date_format TEXT NOT NULL DEFAULT 'auto',
	time_format TEXT NOT NULL DEFAULT 'auto',
	notifications TEXT NOT NULL DEFAULT '{}',
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	updated_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	-- Compatibility storage retained while callers migrate to individual columns.
	preferences TEXT NOT NULL DEFAULT '{}',
	FOREIGN KEY (admin_id) REFERENCES admins(id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_admin_preferences_admin ON admin_preferences(admin_id);

-- Passkeys/WebAuthn credentials for both account types.
-- user_type is 'admin' (admins.id) or 'user' (users.id); user_id is a logical foreign key.
CREATE TABLE IF NOT EXISTS passkeys (
    id              TEXT PRIMARY KEY,
    credential_id   TEXT NOT NULL UNIQUE,
    user_type       TEXT NOT NULL CHECK (user_type IN ('admin', 'user')),
    user_id         INTEGER NOT NULL,
    name            TEXT NOT NULL,
    public_key      TEXT NOT NULL,
    sign_count      INTEGER NOT NULL DEFAULT 0,
    transports      TEXT,
    aaguid          TEXT,
    rp_id           TEXT NOT NULL,
    credential_json TEXT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('pending_ack', 'active')),
    pending_expires_at INTEGER,
    created_at      INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
    last_used       INTEGER
);

CREATE INDEX IF NOT EXISTS idx_passkeys_user ON passkeys(user_type, user_id);

-- Stable, random WebAuthn user handles are scoped to one account and RP ID.
CREATE TABLE IF NOT EXISTS webauthn_users (
    user_type   TEXT NOT NULL CHECK (user_type IN ('admin', 'user')),
    user_id     INTEGER NOT NULL,
    rp_id       TEXT NOT NULL,
    user_handle TEXT NOT NULL UNIQUE,
    created_at  INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
    PRIMARY KEY (user_type, user_id, rp_id)
);

-- Opaque public UUIDs for passkeys created before the canonical TEXT key.
-- Existing primary-key types remain unchanged by schema upgrades.
CREATE TABLE IF NOT EXISTS passkey_public_ids (
	passkey_id TEXT PRIMARY KEY,
	public_id TEXT NOT NULL UNIQUE
);

-- OIDC Identity Mappings table (external identity providers)
CREATE TABLE IF NOT EXISTS user_oidc_mappings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	provider_name TEXT NOT NULL,
	provider_user_id TEXT NOT NULL,
	issuer TEXT NOT NULL,
	email TEXT,
	name TEXT,
	claims TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_login_at DATETIME,
	UNIQUE(provider_name, provider_user_id),
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_oidc_user ON user_oidc_mappings(user_id);
CREATE INDEX IF NOT EXISTS idx_oidc_provider ON user_oidc_mappings(provider_name, provider_user_id);

-- LDAP Identity Mappings table
CREATE TABLE IF NOT EXISTS user_ldap_mappings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	ldap_server TEXT NOT NULL,
	ldap_dn TEXT NOT NULL,
	ldap_uid TEXT NOT NULL,
	groups TEXT,
	attributes TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_sync_at DATETIME,
	UNIQUE(ldap_server, ldap_dn),
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_ldap_user ON user_ldap_mappings(user_id);
CREATE INDEX IF NOT EXISTS idx_ldap_server ON user_ldap_mappings(ldap_server, ldap_dn);

-- SAML identity mappings use stable NameID or an explicitly mapped stable ID.
CREATE TABLE IF NOT EXISTS user_saml_mappings (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	provider_name TEXT NOT NULL,
	external_id TEXT NOT NULL,
	email TEXT,
	name TEXT,
	groups_json TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_sync_at DATETIME,
	UNIQUE(provider_name, external_id),
	FOREIGN KEY (user_id) REFERENCES users(id)
);
CREATE INDEX IF NOT EXISTS idx_saml_user ON user_saml_mappings(user_id);
CREATE INDEX IF NOT EXISTS idx_saml_provider ON user_saml_mappings(provider_name, external_id);

CREATE TABLE IF NOT EXISTS user_saml_sessions (
	session_id INTEGER PRIMARY KEY,
	provider_name TEXT NOT NULL,
	external_id TEXT NOT NULL,
	name_id TEXT NOT NULL,
	session_index TEXT,
	FOREIGN KEY (session_id) REFERENCES user_sessions(id)
);
CREATE INDEX IF NOT EXISTS idx_user_saml_sessions_provider ON user_saml_sessions(provider_name, external_id);

-- Email Verification Tokens table
CREATE TABLE IF NOT EXISTS email_verifications (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT UNIQUE NOT NULL,
	user_type TEXT NOT NULL DEFAULT 'user',
	user_id INTEGER NOT NULL,
	email TEXT NOT NULL,
	purpose TEXT NOT NULL DEFAULT 'account',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME NOT NULL,
	verified_at DATETIME,
	-- Deprecated hashed-token aliases are retained for additive upgrades only.
	token TEXT UNIQUE,
	used_at DATETIME
);

CREATE INDEX IF NOT EXISTS idx_email_verify_token ON email_verifications(token);
CREATE INDEX IF NOT EXISTS idx_email_verify_user ON email_verifications(user_id);
CREATE INDEX IF NOT EXISTS idx_email_verify_expires ON email_verifications(expires_at);

CREATE TABLE IF NOT EXISTS user_activations (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	token_hash TEXT NOT NULL UNIQUE,
	user_id INTEGER NOT NULL,
	created_at DATETIME NOT NULL,
	expires_at DATETIME NOT NULL,
	used_at DATETIME,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_user_activations_user ON user_activations(user_id);
CREATE INDEX IF NOT EXISTS idx_user_activations_expires ON user_activations(expires_at);

-- Password Reset Tokens table
CREATE TABLE IF NOT EXISTS password_resets (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	token TEXT UNIQUE NOT NULL,
	ip_address TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME NOT NULL,
	used_at DATETIME,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_password_reset_token ON password_resets(token);
CREATE INDEX IF NOT EXISTS idx_password_reset_user ON password_resets(user_id);
CREATE INDEX IF NOT EXISTS idx_password_reset_expires ON password_resets(expires_at);

-- User Activity Log table (login history, security events)
CREATE TABLE IF NOT EXISTS user_activity_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	activity_type TEXT NOT NULL,
	description TEXT,
	ip_address TEXT,
	user_agent TEXT,
	location TEXT,
	status TEXT DEFAULT 'success',
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	FOREIGN KEY (user_id) REFERENCES users(id)
);

CREATE INDEX IF NOT EXISTS idx_activity_user ON user_activity_log(user_id);
CREATE INDEX IF NOT EXISTS idx_activity_type ON user_activity_log(activity_type);
CREATE INDEX IF NOT EXISTS idx_activity_created ON user_activity_log(created_at);

CREATE TABLE IF NOT EXISTS user_activity (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	event_type TEXT NOT NULL,
	created_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	-- Legacy timestamp retained for pre-canonical user_activity databases.
	occurred_at DATETIME,
	result TEXT NOT NULL CHECK(result IN ('success','failure'))
);
CREATE INDEX IF NOT EXISTS idx_user_activity_user_created ON user_activity(user_id,event_type,created_at DESC);

CREATE TABLE IF NOT EXISTS user_activity_daily (
	user_id INTEGER NOT NULL,
	activity_date DATE NOT NULL,
	api_request_count INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(user_id,activity_date)
);
CREATE INDEX IF NOT EXISTS idx_user_activity_daily_date ON user_activity_daily(activity_date);

CREATE TABLE IF NOT EXISTS user_api_daily_counts (
	user_id INTEGER NOT NULL,
	day TEXT NOT NULL,
	requests INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY(user_id, day)
);
CREATE INDEX IF NOT EXISTS idx_user_api_daily_counts_day ON user_api_daily_counts(day);

-- Mixed Mode writes are captured transactionally before the outbox relay sends them through Valkey.
CREATE TABLE IF NOT EXISTS replication_outbox (
	event_id VARCHAR(128) PRIMARY KEY,
	primary_commit_seq BIGINT NOT NULL DEFAULT 0,
	database_name VARCHAR(16) NOT NULL DEFAULT 'users',
	origin_node_id VARCHAR(128) NOT NULL,
	table_name VARCHAR(128) NOT NULL,
	operation VARCHAR(16) NOT NULL,
	primary_key TEXT NOT NULL,
	occurred_at VARCHAR(40) NOT NULL,
	payload TEXT NOT NULL,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	published_at DATETIME
);
CREATE TABLE IF NOT EXISTS replication_sequence (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_value BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_replication_outbox_pending ON replication_outbox(published_at, created_at);

CREATE TABLE IF NOT EXISTS replication_events (
	event_id VARCHAR(128) PRIMARY KEY,
	applied_at DATETIME NOT NULL,
	outcome VARCHAR(16) NOT NULL
);

CREATE TABLE IF NOT EXISTS replication_versions (
	entity_hash CHAR(64) PRIMARY KEY,
	table_name VARCHAR(128) NOT NULL,
	primary_key TEXT NOT NULL,
	occurred_at VARCHAR(40) NOT NULL,
	origin_node_id VARCHAR(128) NOT NULL,
	event_id VARCHAR(128) NOT NULL,
	deleted BOOLEAN NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS replication_tombstones (
	entity_hash CHAR(64) PRIMARY KEY,
	table_name VARCHAR(128) NOT NULL,
	primary_key TEXT NOT NULL,
	occurred_at VARCHAR(40) NOT NULL,
	origin_node_id VARCHAR(128) NOT NULL,
	event_id VARCHAR(128) NOT NULL
);

CREATE TABLE IF NOT EXISTS privacy_data_requests (
	id VARCHAR(36) PRIMARY KEY, user_id BIGINT NOT NULL, kind VARCHAR(16) NOT NULL,
	status VARCHAR(16) NOT NULL, subject_id VARCHAR(36) NOT NULL,
	queued_at DATETIME NOT NULL, available_at DATETIME NOT NULL, claimed_at DATETIME NULL,
	claimed_by VARCHAR(128) NOT NULL DEFAULT '', attempts INTEGER NOT NULL DEFAULT 0,
	file_path TEXT NOT NULL DEFAULT '', export_bytes BIGINT NOT NULL DEFAULT 0,
	ready_at DATETIME NULL, terminal_at DATETIME NULL,
	status_capability_hash VARCHAR(64) NOT NULL DEFAULT '',
	status_capability_expires_at DATETIME NULL, error_code VARCHAR(64) NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_privacy_requests_owner ON privacy_data_requests(user_id, queued_at);
CREATE INDEX IF NOT EXISTS idx_privacy_requests_worker ON privacy_data_requests(status, available_at, claimed_at);

-- Current data-request schema; the legacy table stays available until its rows
-- have been copied and verified by the startup schema updater.
CREATE TABLE IF NOT EXISTS privacy_requests (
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
);
CREATE INDEX IF NOT EXISTS idx_privacy_requests_user ON privacy_requests(user_id, created_at);
CREATE INDEX IF NOT EXISTS idx_privacy_requests_claim ON privacy_requests(status, run_after);

CREATE TABLE IF NOT EXISTS privacy_subjects (
	subject_ref TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL UNIQUE,
	created_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS privacy_request_outbox (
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
);
CREATE INDEX IF NOT EXISTS idx_privacy_outbox_request ON privacy_request_outbox(request_id, status);
CREATE INDEX IF NOT EXISTS idx_privacy_outbox_claim ON privacy_request_outbox(status, run_after);

CREATE TABLE IF NOT EXISTS privacy_reauth_proofs (
	id VARCHAR(36) PRIMARY KEY, user_id BIGINT NOT NULL, binding_hash VARCHAR(64) NOT NULL,
	verified_at DATETIME NOT NULL, expires_at DATETIME NOT NULL, used_at DATETIME NULL
);
CREATE INDEX IF NOT EXISTS idx_privacy_reauth_owner ON privacy_reauth_proofs(user_id, binding_hash, expires_at);

CREATE TABLE IF NOT EXISTS privacy_reauth_challenges (
	id VARCHAR(36) PRIMARY KEY, user_id BIGINT NOT NULL, binding_hash VARCHAR(64) NOT NULL,
	session_data TEXT NOT NULL, expires_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS webauthn_challenges (
	id TEXT PRIMARY KEY, purpose TEXT NOT NULL, user_type TEXT, user_id BIGINT, binding TEXT,
	challenge TEXT NOT NULL, rp_id TEXT NOT NULL, origin TEXT NOT NULL, session_data TEXT NOT NULL,
	expires_at BIGINT NOT NULL, used_at BIGINT
);
CREATE INDEX IF NOT EXISTS idx_webauthn_challenges_expires ON webauthn_challenges(expires_at);
`
