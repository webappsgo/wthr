package database

// ServerSchema contains all server infrastructure tables per AI.md requirements
const ServerSchema = `
CREATE TABLE IF NOT EXISTS server_state (
	id TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS update_check_state (
	id TEXT PRIMARY KEY CHECK (id = 'server'),
	channel TEXT NOT NULL,
	current_version TEXT NOT NULL,
	latest_version TEXT NOT NULL,
	update_available BOOLEAN NOT NULL,
	checked_at INTEGER NOT NULL
);

-- Admin Sessions table (admin panel sessions only); admin_id is a logical foreign key to
-- admins.id in users.db (cross-database, not enforced) per AI.md requirements
CREATE TABLE IF NOT EXISTS admin_sessions (
	id TEXT PRIMARY KEY,
	token_hash TEXT NOT NULL,
	admin_id INTEGER NOT NULL,
	data TEXT,
	expires_at DATETIME NOT NULL,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	last_used_at DATETIME,
	source TEXT NOT NULL DEFAULT 'local',
	auth_method TEXT NOT NULL DEFAULT 'password' CHECK (auth_method IN ('password', 'server_token')),
	idp_sid TEXT,
	idp_sub TEXT,
	ip_address TEXT,
	user_agent TEXT
);

CREATE INDEX IF NOT EXISTS idx_admin_sessions_admin ON admin_sessions(admin_id);
CREATE INDEX IF NOT EXISTS idx_admin_sessions_expires ON admin_sessions(expires_at);

CREATE TABLE IF NOT EXISTS saml_replay_cache (
	assertion_id TEXT PRIMARY KEY,
	expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_saml_replay_expires ON saml_replay_cache(expires_at);

CREATE TABLE IF NOT EXISTS admin_saml_sessions (
	session_id TEXT PRIMARY KEY,
	provider_name TEXT NOT NULL,
	external_id TEXT NOT NULL,
	name_id TEXT NOT NULL,
	session_index TEXT,
	FOREIGN KEY (session_id) REFERENCES admin_sessions(id)
);
CREATE INDEX IF NOT EXISTS idx_admin_saml_sessions_provider ON admin_saml_sessions(provider_name, external_id);

CREATE TABLE IF NOT EXISTS saml_logout_requests (
	request_id TEXT PRIMARY KEY,
	provider_name TEXT NOT NULL,
	relay_state TEXT NOT NULL,
	expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_saml_logout_requests_provider ON saml_logout_requests(provider_name, expires_at);

CREATE TABLE IF NOT EXISTS saml_api_requests (
	request_id TEXT PRIMARY KEY,
	authn_request_id TEXT NOT NULL,
	provider_name TEXT NOT NULL,
	relay_state TEXT NOT NULL UNIQUE,
	client_binding TEXT NOT NULL,
	code_hash TEXT NOT NULL DEFAULT '',
	session_token TEXT NOT NULL DEFAULT '',
	completed BOOLEAN NOT NULL DEFAULT 0,
	username_required BOOLEAN NOT NULL DEFAULT 0,
	consumed BOOLEAN NOT NULL DEFAULT 0,
	expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_saml_api_requests_expiry ON saml_api_requests(expires_at);

CREATE TABLE IF NOT EXISTS srv_secrets (
	key VARCHAR(512) PRIMARY KEY,
	value_enc TEXT NOT NULL,
	version BIGINT NOT NULL,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_by VARCHAR(255) NOT NULL
);

-- Scheduler State table (scheduled tasks)
CREATE TABLE IF NOT EXISTS scheduler_tasks (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	task_type TEXT NOT NULL DEFAULT 'global',
	enabled INTEGER NOT NULL DEFAULT 1,
	schedule TEXT NOT NULL,
	last_run INTEGER,
	last_status TEXT,
	last_error TEXT,
	next_run INTEGER,
	run_count INTEGER DEFAULT 0,
	fail_count INTEGER DEFAULT 0,
	locked_by TEXT,
	locked_at INTEGER
);

CREATE INDEX IF NOT EXISTS idx_scheduler_enabled ON scheduler_tasks(enabled);
CREATE INDEX IF NOT EXISTS idx_scheduler_next_run ON scheduler_tasks(next_run);
CREATE INDEX IF NOT EXISTS idx_scheduler_locked ON scheduler_tasks(locked_by);

-- Scheduler History table (one row per task execution)
CREATE TABLE IF NOT EXISTS scheduler_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	task_id TEXT NOT NULL,
	started_at INTEGER NOT NULL,
	finished_at INTEGER,
	status TEXT NOT NULL,
	error TEXT,
	duration_ms INTEGER
);

CREATE INDEX IF NOT EXISTS idx_server_scheduler_history_name ON scheduler_history(task_id);
CREATE INDEX IF NOT EXISTS idx_server_scheduler_history_start ON scheduler_history(started_at DESC);

-- Cluster Nodes table (for future cluster mode)
CREATE TABLE IF NOT EXISTS server_nodes (
	id VARCHAR(128) UNIQUE,
	node_id TEXT PRIMARY KEY,
	hostname TEXT NOT NULL,
	display_name TEXT NOT NULL DEFAULT '',
	public_url TEXT NOT NULL DEFAULT '',
	ip_address TEXT,
	port INTEGER,
	status TEXT DEFAULT 'active',
	last_heartbeat DATETIME,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	joined_at DATETIME,
	metadata TEXT,
	version TEXT,
	commit_hash TEXT,
	system_info TEXT,
	installation_secret_version INTEGER NOT NULL DEFAULT 1,
	server_security_encryption_key_version INTEGER NOT NULL DEFAULT 1,
	cookie_signing_key_version INTEGER NOT NULL DEFAULT 1,
	csrf_token_secret_version INTEGER NOT NULL DEFAULT 1,
	learned_origins_version DATETIME,
	secret_drift_since DATETIME
);

CREATE INDEX IF NOT EXISTS idx_nodes_status ON server_nodes(status);
CREATE INDEX IF NOT EXISTS idx_nodes_heartbeat ON server_nodes(last_heartbeat);

-- Origins learned from trusted requests retain their observation version for
-- cluster heartbeat drift checks.
CREATE TABLE IF NOT EXISTS learned_origins (
	host TEXT PRIMARY KEY,
	scheme TEXT NOT NULL DEFAULT 'https' CHECK (scheme IN ('http', 'https')),
	first_seen INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	observed_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	source TEXT NOT NULL DEFAULT 'trusted_proxy'
);

CREATE INDEX IF NOT EXISTS idx_learned_origins_observed ON learned_origins(observed_at);

CREATE TABLE IF NOT EXISTS compliance_breaches (
	id TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	severity TEXT NOT NULL,
	type TEXT NOT NULL,
	summary TEXT NOT NULL,
	description TEXT NOT NULL,
	occurred_at TEXT NOT NULL,
	discovered_at TEXT NOT NULL,
	detected_by TEXT NOT NULL,
	detection_method TEXT NOT NULL,
	affected_data TEXT NOT NULL,
	affected_count INTEGER NOT NULL DEFAULT 0,
	contained_at TEXT,
	notified_at TEXT,
	resolved_at TEXT,
	root_cause TEXT NOT NULL DEFAULT '',
	remediation TEXT NOT NULL DEFAULT '',
	containment TEXT NOT NULL DEFAULT '',
	compliance TEXT NOT NULL,
	notify_deadline TEXT NOT NULL,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_compliance_breaches_status ON compliance_breaches(status, discovered_at DESC);

CREATE TABLE IF NOT EXISTS compliance_breach_events (
	id TEXT PRIMARY KEY,
	breach_id TEXT NOT NULL,
	status TEXT NOT NULL,
	action TEXT NOT NULL,
	actor TEXT NOT NULL,
	notes TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	FOREIGN KEY (breach_id) REFERENCES compliance_breaches(id)
);
CREATE INDEX IF NOT EXISTS idx_compliance_breach_events_breach ON compliance_breach_events(breach_id, created_at);

CREATE TABLE IF NOT EXISTS breach_notification_jobs (
	breach_id TEXT PRIMARY KEY,
	status TEXT NOT NULL DEFAULT 'queued',
	queued_at TEXT NOT NULL,
	completed_at TEXT,
	recipient_count INTEGER NOT NULL DEFAULT 0,
	last_user_id INTEGER NOT NULL DEFAULT 0,
	max_user_id INTEGER NOT NULL DEFAULT 0,
	FOREIGN KEY (breach_id) REFERENCES compliance_breaches(id)
);

CREATE TABLE IF NOT EXISTS breach_notifications (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	breach_id TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	status TEXT NOT NULL DEFAULT 'queued',
	queued_at TEXT NOT NULL,
	sent_at TEXT,
	claimed_at TEXT,
	error TEXT NOT NULL DEFAULT '',
	UNIQUE(breach_id, user_id),
	FOREIGN KEY (breach_id) REFERENCES compliance_breaches(id)
);

CREATE TABLE IF NOT EXISTS compliance_reports (
	id TEXT PRIMARY KEY,
	status TEXT NOT NULL,
	requested_by TEXT NOT NULL,
	created_at TEXT NOT NULL,
	completed_at TEXT,
	payload BLOB,
	error_code TEXT NOT NULL DEFAULT ''
);

-- Node Join Tokens table (for cluster expansion)
CREATE TABLE IF NOT EXISTS server_join_tokens (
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
);

CREATE INDEX IF NOT EXISTS idx_join_tokens_expires ON server_join_tokens(expires_at);

-- Audit Log table (system-wide audit trail)
CREATE TABLE IF NOT EXISTS audit_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ulid TEXT UNIQUE NOT NULL,
	timestamp DATETIME DEFAULT CURRENT_TIMESTAMP,
	actor_type TEXT,
	actor_id TEXT,
	action TEXT NOT NULL,
	resource_type TEXT,
	resource_id TEXT,
	details TEXT,
	ip_address TEXT,
	user_agent TEXT,
	source TEXT DEFAULT 'api',
	status TEXT,
	error TEXT
);

CREATE INDEX IF NOT EXISTS idx_audit_ulid ON audit_log(ulid);
CREATE INDEX IF NOT EXISTS idx_audit_timestamp ON audit_log(timestamp);
CREATE INDEX IF NOT EXISTS idx_audit_actor ON audit_log(actor_type, actor_id);
CREATE INDEX IF NOT EXISTS idx_audit_resource ON audit_log(resource_type, resource_id);

CREATE TABLE IF NOT EXISTS security_login_attempts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	ip_address TEXT NOT NULL,
	account_fingerprint TEXT NOT NULL,
	occurred_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_security_login_attempts_ip_time ON security_login_attempts(ip_address, occurred_at);

CREATE INDEX IF NOT EXISTS idx_security_login_attempts_account_time ON security_login_attempts(account_fingerprint, occurred_at);

-- Sliding-window rate limit counters; hot updates are flushed through the server DB writer.
CREATE TABLE IF NOT EXISTS rate_limits (
	key TEXT PRIMARY KEY,
	count INTEGER NOT NULL DEFAULT 1,
	prev_count INTEGER NOT NULL DEFAULT 0,
	window_start INTEGER NOT NULL DEFAULT (strftime('%s', 'now')),
	updated_at INTEGER NOT NULL DEFAULT (strftime('%s', 'now'))
);

CREATE INDEX IF NOT EXISTS idx_rate_limits_window ON rate_limits(window_start);

-- Notification Channels table (30+ channel configurations)
CREATE TABLE IF NOT EXISTS server_notification_channels (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_type TEXT UNIQUE NOT NULL,
	channel_name TEXT NOT NULL,
	enabled BOOLEAN DEFAULT 0,
	state TEXT DEFAULT 'disabled' CHECK(state IN ('disabled', 'enabled', 'failed', 'testing')),
	config TEXT,
	last_test_at DATETIME,
	last_test_result TEXT,
	last_error TEXT,
	last_success_at DATETIME,
	failure_count INTEGER DEFAULT 0,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_channels_type ON server_notification_channels(channel_type);
CREATE INDEX IF NOT EXISTS idx_channels_enabled ON server_notification_channels(enabled);
CREATE INDEX IF NOT EXISTS idx_channels_state ON server_notification_channels(state);

-- Notification Templates table
CREATE TABLE IF NOT EXISTS server_notification_templates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	channel_type TEXT NOT NULL,
	template_name TEXT NOT NULL,
	template_type TEXT NOT NULL,
	subject TEXT,
	body TEXT NOT NULL,
	variables TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	UNIQUE(channel_type, template_name, template_type)
);

CREATE INDEX IF NOT EXISTS idx_templates_channel ON server_notification_templates(channel_type);
CREATE INDEX IF NOT EXISTS idx_templates_name ON server_notification_templates(template_name);

-- Backup History table (backup metadata)
CREATE TABLE IF NOT EXISTS backups (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	filename TEXT NOT NULL,
	path TEXT NOT NULL,
	size INTEGER NOT NULL,
	compressed BOOLEAN DEFAULT 0,
	checksum TEXT,
	created_by TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	deleted_at DATETIME,
	status TEXT DEFAULT 'completed' CHECK(status IN ('in_progress', 'completed', 'failed'))
);

CREATE INDEX IF NOT EXISTS idx_backup_created ON backups(created_at);
CREATE INDEX IF NOT EXISTS idx_backup_status ON backups(status);

-- SSL Certificates table (certificate tracking and renewal)
CREATE TABLE IF NOT EXISTS server_ssl_certificates (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	domain TEXT UNIQUE NOT NULL,
	cert_path TEXT NOT NULL,
	key_path TEXT NOT NULL,
	issuer TEXT,
	subject TEXT,
	serial_number TEXT,
	not_before DATETIME,
	not_after DATETIME,
	auto_renew BOOLEAN DEFAULT 1,
	last_check DATETIME,
	last_renewal DATETIME,
	renewal_status TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_ssl_domain ON server_ssl_certificates(domain);
CREATE INDEX IF NOT EXISTS idx_ssl_expiry ON server_ssl_certificates(not_after);
CREATE INDEX IF NOT EXISTS idx_ssl_auto_renew ON server_ssl_certificates(auto_renew);

-- GeoIP Cache table (cache GeoIP lookups)
CREATE TABLE IF NOT EXISTS server_geoip_cache (
	ip_address TEXT PRIMARY KEY,
	country_code TEXT,
	country_name TEXT,
	city TEXT,
	region TEXT,
	asn INTEGER,
	asn_org TEXT,
	latitude REAL,
	longitude REAL,
	cached_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME
);

CREATE INDEX IF NOT EXISTS idx_geoip_expires ON server_geoip_cache(expires_at);

-- Blocklists table (IP and country blocklists)
CREATE TABLE IF NOT EXISTS server_blocklists (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	type TEXT NOT NULL CHECK(type IN ('ip', 'country', 'asn', 'cidr')),
	value TEXT NOT NULL,
	reason TEXT,
	source TEXT DEFAULT 'manual',
	added_by TEXT,
	added_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	expires_at DATETIME,
	block_type TEXT NOT NULL DEFAULT 'permanent',
	offense_count INTEGER NOT NULL DEFAULT 0,
	auto_blocked BOOLEAN NOT NULL DEFAULT 0,
	blocked_by TEXT,
	UNIQUE(type, value)
);

CREATE INDEX IF NOT EXISTS idx_blocklist_type ON server_blocklists(type);
CREATE INDEX IF NOT EXISTS idx_blocklist_value ON server_blocklists(value);
CREATE INDEX IF NOT EXISTS idx_blocklist_expires ON server_blocklists(expires_at);

-- Released and expired records remain separately from active blocks so an address can be blocked again.
CREATE TABLE IF NOT EXISTS server_blocklist_history (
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
);

CREATE INDEX IF NOT EXISTS idx_blocklist_history_value ON server_blocklist_history(type, value, added_at);
CREATE INDEX IF NOT EXISTS idx_blocklist_history_retention ON server_blocklist_history(released_at);

CREATE TABLE IF NOT EXISTS server_blocklist_hits (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	source_id TEXT NOT NULL,
	blocked_at TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_blocklist_hits_time ON server_blocklist_hits(blocked_at);

-- Setup State table (first-run setup status)
CREATE TABLE IF NOT EXISTS server_setup_state (
	key TEXT PRIMARY KEY,
	value TEXT,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

-- Metrics table (application metrics history)
CREATE TABLE IF NOT EXISTS server_metrics (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	metric_name TEXT NOT NULL,
	metric_value REAL NOT NULL,
	metric_type TEXT NOT NULL CHECK(metric_type IN ('counter', 'gauge', 'histogram')),
	labels TEXT,
	recorded_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	node_id TEXT
);

CREATE INDEX IF NOT EXISTS idx_metrics_name ON server_metrics(metric_name);
CREATE INDEX IF NOT EXISTS idx_metrics_recorded ON server_metrics(recorded_at);
CREATE INDEX IF NOT EXISTS idx_metrics_node ON server_metrics(node_id);

-- Notification Queue table (server-level delivery queue)
CREATE TABLE IF NOT EXISTS notification_queue (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER,
	channel_type TEXT NOT NULL,
	template_id INTEGER,
	priority INTEGER DEFAULT 5,
	state TEXT DEFAULT 'created' CHECK(state IN ('created', 'queued', 'sending', 'delivered', 'failed', 'dead_letter')),
	subject TEXT,
	body TEXT NOT NULL,
	variables TEXT,
	retry_count INTEGER DEFAULT 0,
	max_retries INTEGER DEFAULT 3,
	next_retry_at DATETIME,
	delivered_at DATETIME,
	failed_at DATETIME,
	error_message TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_nq_user ON notification_queue(user_id);
CREATE INDEX IF NOT EXISTS idx_nq_channel ON notification_queue(channel_type);
CREATE INDEX IF NOT EXISTS idx_nq_state ON notification_queue(state);
CREATE INDEX IF NOT EXISTS idx_nq_priority ON notification_queue(priority);
CREATE INDEX IF NOT EXISTS idx_nq_retry ON notification_queue(next_retry_at);
CREATE INDEX IF NOT EXISTS idx_nq_created ON notification_queue(created_at);

-- Outbound contact webhook retries retain only event payload metadata and
-- never persist webhook URLs or per-webhook signing secrets.
CREATE TABLE IF NOT EXISTS contact_webhook_retries (
	id TEXT PRIMARY KEY,
	role TEXT NOT NULL,
	transport TEXT NOT NULL,
	webhook_id TEXT NOT NULL,
	message_json TEXT NOT NULL,
	attempt_count INTEGER NOT NULL DEFAULT 0,
	next_retry_at INTEGER NOT NULL,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_contact_webhook_retries_due ON contact_webhook_retries(next_retry_at);

-- Notification Metrics table (custom metrics and analytics; PART 21)
CREATE TABLE IF NOT EXISTS notification_metrics (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	metric_type TEXT NOT NULL,
	channel_type TEXT,
	value REAL NOT NULL,
	recorded_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_nm_type ON notification_metrics(metric_type);
CREATE INDEX IF NOT EXISTS idx_nm_channel ON notification_metrics(channel_type);
CREATE INDEX IF NOT EXISTS idx_nm_recorded ON notification_metrics(recorded_at);

-- Notification History table (audit trail)
CREATE TABLE IF NOT EXISTS notification_history (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	queue_id INTEGER,
	user_id INTEGER,
	channel_type TEXT NOT NULL,
	status TEXT NOT NULL,
	subject TEXT,
	body TEXT,
	delivered_at DATETIME,
	error_message TEXT,
	metadata TEXT,
	created_at DATETIME DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_nh_queue ON notification_history(queue_id);
CREATE INDEX IF NOT EXISTS idx_nh_user ON notification_history(user_id);
CREATE INDEX IF NOT EXISTS idx_nh_status ON notification_history(status);

-- Contact Submissions table (public /server/contact form and its GraphQL mutation)
-- created_at is a DATETIME defaulting to CURRENT_TIMESTAMP rather than the
-- SQLite-only unix-epoch function call this table's DEFAULT used while it was
-- created at request time: every supported driver understands
-- CURRENT_TIMESTAMP, and no reader interprets the column as a unix integer.
CREATE TABLE IF NOT EXISTS contact_submissions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	email TEXT NOT NULL,
	subject TEXT NOT NULL,
	message TEXT NOT NULL,
	ip_address TEXT,
	user_agent TEXT,
	status TEXT NOT NULL DEFAULT 'pending',
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_contact_submissions_status ON contact_submissions(status);
CREATE INDEX IF NOT EXISTS idx_contact_submissions_created ON contact_submissions(created_at DESC);

-- CVE Alerts table (populated by the scheduler's cve_update task from the NVD API)
-- The scheduler used to create this table itself at task time. That statement
-- could never succeed: it named a column "references", which is a reserved word
-- no supported driver accepts as a bare identifier, so every run of the task
-- failed at the CREATE before a single CVE was stored. The column is named
-- reference_urls here.
-- published_at holds the NVD publication instant converted to the same canonical
-- UTC text as every other timestamp in this schema, never the API's own string.
CREATE TABLE IF NOT EXISTS server_cve_alerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	cve_id TEXT NOT NULL UNIQUE,
	description TEXT,
	severity TEXT,
	cvss_score REAL,
	published_at DATETIME,
	affected_packages TEXT,
	reference_urls TEXT,
	created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	acknowledged INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_cve_alerts_severity ON server_cve_alerts(severity);
CREATE INDEX IF NOT EXISTS idx_cve_alerts_published ON server_cve_alerts(published_at DESC);
CREATE INDEX IF NOT EXISTS idx_cve_alerts_acknowledged ON server_cve_alerts(acknowledged);

-- Project-level cryptographic secrets (AI.md requirements "Cryptographic Keys"); values are base64 and leave only in the encrypted cluster join bootstrap
CREATE TABLE IF NOT EXISTS app_secrets (
	name TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	version INTEGER NOT NULL DEFAULT 1,
	updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Each removal is retained separately so revoking one node never overwrites
-- the revocation history for another node or secret version.
CREATE TABLE IF NOT EXISTS app_secret_revocations (
	name TEXT NOT NULL,
	version INTEGER NOT NULL,
	node_id TEXT NOT NULL,
	revoked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (name, version, node_id)
);

-- SQLite uses a transactionally updated sentinel row for per-secret locks.
CREATE TABLE IF NOT EXISTS cluster_locks (
	lock_name VARCHAR(128) PRIMARY KEY,
	locked_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

-- Coordinated-disclosure reports (AI.md requirements "Security Report Storage & Operator Workflow")
CREATE TABLE IF NOT EXISTS security_reports (
	tracking_id VARCHAR(32) PRIMARY KEY,
	security_id VARCHAR(64) NOT NULL,
	severity VARCHAR(16) NOT NULL,
	component VARCHAR(255) NOT NULL,
	status VARCHAR(16) NOT NULL DEFAULT 'received',
	body_enc BLOB NOT NULL,
	body_alg VARCHAR(16) NOT NULL,
	contact_enc BLOB,
	researcher_comment TEXT NOT NULL DEFAULT '',
	disclosure_date DATE,
	cve_requested BOOLEAN NOT NULL DEFAULT FALSE,
	cve_id TEXT NOT NULL DEFAULT '',
	token_hash VARCHAR(64) NOT NULL,
	token_last_used DATE,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	closed_at TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_security_reports_status ON security_reports(status, created_at);

-- Project PGP keypair metadata; the keys themselves live on disk (PART 11 "GPG Keypair Management")
CREATE TABLE IF NOT EXISTS security_keypair (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	fingerprint TEXT NOT NULL,
	created_at DATETIME NOT NULL,
	expires_at DATETIME,
	last_rotated_at DATETIME,
	keyservers_published TEXT NOT NULL DEFAULT '[]',
	revoked INTEGER NOT NULL DEFAULT 0
);

-- Hall-of-fame entries shown at /server/security/thanks, one per disclosed report that opted in
CREATE TABLE IF NOT EXISTS security_thanks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	tracking_id VARCHAR(32) NOT NULL UNIQUE,
	credit TEXT NOT NULL,
	severity VARCHAR(16) NOT NULL,
	year INTEGER NOT NULL,
	visible INTEGER NOT NULL DEFAULT 1,
	sort_order INTEGER NOT NULL DEFAULT 0
);

-- Mixed Mode writes are captured transactionally before the outbox relay sends them through Valkey.
CREATE TABLE IF NOT EXISTS replication_outbox (
	event_id VARCHAR(128) PRIMARY KEY,
	primary_commit_seq BIGINT NOT NULL DEFAULT 0,
	database_name VARCHAR(16) NOT NULL DEFAULT 'server',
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

-- Applied event IDs are durable so redelivery after a commit-before-ack crash is harmless.
CREATE TABLE IF NOT EXISTS replication_events (
	event_id VARCHAR(128) PRIMARY KEY,
	applied_at DATETIME NOT NULL,
	outcome VARCHAR(16) NOT NULL
);

-- Version state records the latest event applied in primary stream order.
CREATE TABLE IF NOT EXISTS replication_versions (
	entity_hash CHAR(64) PRIMARY KEY,
	table_name VARCHAR(128) NOT NULL,
	primary_key TEXT NOT NULL,
	occurred_at VARCHAR(40) NOT NULL,
	origin_node_id VARCHAR(128) NOT NULL,
	event_id VARCHAR(128) NOT NULL,
	deleted BOOLEAN NOT NULL DEFAULT 0
);

-- Tombstones retain delete versions after the application row is gone.
CREATE TABLE IF NOT EXISTS replication_tombstones (
	entity_hash CHAR(64) PRIMARY KEY,
	table_name VARCHAR(128) NOT NULL,
	primary_key TEXT NOT NULL,
	occurred_at VARCHAR(40) NOT NULL,
	origin_node_id VARCHAR(128) NOT NULL,
	event_id VARCHAR(128) NOT NULL
);
`

// ClusterSchema contains the tables that exist only in shared remote cluster databases.
// Its logical SQLite-style names are rewritten to srv_* names for remote databases.
const ClusterSchema = `
CREATE TABLE IF NOT EXISTS nodes (
	id VARCHAR(63) NOT NULL PRIMARY KEY,
	hostname VARCHAR(253) NOT NULL,
	ip_address VARCHAR(45) NOT NULL,
	public_url TEXT NOT NULL,
	version VARCHAR(128) NOT NULL,
	commit_hash VARCHAR(128) NOT NULL,
	status VARCHAR(16) NOT NULL,
	last_heartbeat TIMESTAMP NOT NULL,
	joined_at TIMESTAMP NOT NULL,
	display_name VARCHAR(80) NOT NULL,
	uptime_seconds BIGINT NOT NULL DEFAULT 0,
	system_info TEXT NOT NULL,
	installation_secret_version BIGINT NOT NULL DEFAULT 0,
	server_security_encryption_key_version BIGINT NOT NULL DEFAULT 0,
	cookie_signing_key_version BIGINT NOT NULL DEFAULT 0,
	csrf_token_secret_version BIGINT NOT NULL DEFAULT 0,
	learned_origins_version TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_nodes_heartbeat ON nodes(last_heartbeat);

CREATE TABLE IF NOT EXISTS cluster_join_tokens (
	id VARCHAR(36) NOT NULL PRIMARY KEY,
	token_hash CHAR(64) NOT NULL,
	hostname VARCHAR(253) NOT NULL,
	label VARCHAR(80) NOT NULL DEFAULT '',
	created_by VARCHAR(255) NOT NULL,
	created_on VARCHAR(63) NOT NULL,
	created_at TIMESTAMP NOT NULL,
	expires_at TIMESTAMP NOT NULL,
	used_at TIMESTAMP,
	used_by VARCHAR(63),
	lockout_until TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_cluster_join_tokens_hash ON cluster_join_tokens(token_hash);
CREATE INDEX IF NOT EXISTS idx_cluster_join_tokens_expiry ON cluster_join_tokens(expires_at);

CREATE TABLE IF NOT EXISTS cluster_state (
	key VARCHAR(255) NOT NULL,
	node_id VARCHAR(255) NOT NULL DEFAULT '',
	value TEXT NOT NULL,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (key, node_id)
);
CREATE INDEX IF NOT EXISTS idx_cluster_state_node ON cluster_state(node_id);
`
