# Configuration

wthr loads configuration from a base file, optional operator drop-ins, and a
separate credentials file. Runtime files live outside the repository.

## Files

| File | Location | Purpose |
|------|----------|---------|
| `server.yml` | `{config_dir}/server.yml` | Base configuration, created on first run |
| `server.d/*.yml`, `server.d/*.yaml` | `{config_dir}/server.d/` | Optional operator drop-ins, merged in byte-wise filename order |
| `secrets.yml` | `{config_dir}/secrets.yml` | Credentials only, mode `0600` |
| `cli.yml` | `~/.config/webappsgo/wthr/cli.yml` | CLI client configuration |

System configuration defaults to `/etc/webappsgo/wthr/`; user configuration
defaults to `~/.config/webappsgo/wthr/`. A container uses the configured
`CONFIG_DIR`, or `/config` when supplied by its image. `--config` or
`CONFIG_DIR` selects another directory.

Use the admin panel for routine changes:

- Server settings: `/server/{admin_path}` (`/server/administration` by default)
- User settings: `/users/settings`

## Precedence (lowest to highest)

Built-in defaults → `server.yml` → `server.d/` drop-ins in byte-wise filename
order → generated `server.d/cluster.yml` in Cluster Mode → `secrets.yml` for
credentials → every-start environment variables → command-line flags.

For example, `server.port: 8080` in `server.yml`, `server.port: 8090` in
`server.d/20-network.yml`, and `PORT=9000` resolve to `9000`; without `PORT`,
the drop-in value `8090` wins.

## Missing, empty and invalid values

Missing, `null`, empty, or invalid values fall through to the next lower layer.
Invalid values produce one warning naming the file, line, and key. Empty is a
real value only where a key explicitly defines its meaning: `web.cors: ""`
disables CORS, an empty keyserver list publishes nowhere, `ssl.key: ""` means
the key is in the certificate file, and empty `i2p.binary` requests detection.

Empty has a defined meaning for these settings:

| Key | Empty means |
|---|---|
| `server.port` | Listen port; empty picks a free port in the 64xxx range at first run, then keeps it |
| `server.public_origin` | Fixed origin for links that must not follow the request host; empty uses the first `DOMAIN` host |
| `server.baseurl` | Path prefix when served below a sub-path; empty or `/` serves from the root |
| `server.token` | Operator token (secret): generated at first run when empty, kept in `secrets.yml` |
| `db.driver` | `sqlite`, `libsql`, `postgres`, `mysql` (`mariadb`) or `mssql`; empty keeps the SQLite default (MongoDB is only a project-specific block, never `db.driver`) |
| `db.url` | Full connection URL; empty uses SQLite at `{db_dir}/server.db`; when set it wins over host, port, name, username and password; `${DATABASE_URL}` ties it to the environment |
| `db.port` | Database port; empty uses the driver default (PostgreSQL `5432`, MySQL and MariaDB `3306`, SQL Server `1433`) |
| `db.sslmode` | `disable`, `prefer`, `require`, `verify-ca` or `verify-full`; empty: TLS only when the connection string asks for it ("TLS") |
| `log.level` | `debug`, `info`, `warn` or `error`; empty follows the mode |
| `log.syslog.address` | Syslog target `host:port` or Unix socket path; empty = no syslog |
| `log.audit.group` | System mode: an existing group that may read the audit log; empty = none |
| `output.color` | Color of the server's own terminal output: `auto`, or any truthy or falsey value (`--color`, `{PROJECT_NAME}_OUTPUT_COLOR`); a non-empty `NO_COLOR` overrides it (PART 8) |
| `output.emoji` | Truthy or falsey forces emojis on or off; unset is automatic (`{PROJECT_NAME}_OUTPUT_EMOJI`); a non-empty `NO_COLOR` overrides it (PART 8) |
| `metrics.loki.url` | Loki push URL; empty = no Loki forwarding |
| `ssl.key` | Manual private-key path (PEM); empty means the key is in the `ssl.cert` file; a key without `ssl.cert` is ignored with ONE warning; a pair that cannot be loaded is ONE warning and auto-detection applies ("Startup Never Fails") |
| `ssl.letsencrypt.email` | ACME account e-mail; empty uses `contact.admin.email` |
| `web.cors` | `*` (default: origin resolution continues), `fqdn`, `remote`, an origin list or a mix; empty = no CORS |
| `web.ui.accent` | Brand color `#RRGGBB`; empty = built-in |
| `security.encryption_key` | Base64 key (32 bytes) for data at rest; empty = generated at first run (secret) |
| `security.blocklists.reject_message` | Custom 403 text; empty uses the translated `errors.forbidden` |
| `user.preferences.use_tor_network` | Per-user Tor outbound: empty inherits `tor.use_network` |
| `user.registration.allowed_domains` | Email domain restrictions (applies to open mode) Empty = all domains allowed |
| `notify.email.smtp_host` | SMTP host; empty autodetects a local server |
| `notify.email.from_name` | Sender name; empty = the application title |
| `notify.email.from_email` | Sender address; empty = `no-reply@{fqdn}` |
| `contact.admin.email` | Server-internal recipient (RFC 2142 role mailbox, never public); empty is the same as unset. The first Server Admin's e-mail replaces it on first install. |
| `contact.general.email` | General contact e-mail; empty = none |
| `update.cli_min_version` | Lowest CLI version the server accepts; empty = no minimum |
| `update.agent_min_version` | Lowest agent version the server accepts; empty = no minimum |
| `tor.contact_email` | E-mail shown on Tor responses; empty = none |
| `tor.binary` | Path to Tor binary (auto-detected if empty) Leave empty for auto-detection (recommended) |
| `i2p.binary` | Path of `i2pd`; empty = detect |
| `branding.content.{name}.body` | One string for every language, or a map from language code to string with an optional `default` key (`{ default: ..., fr: ... }`); empty or absent means no entry: the built-in content alone |


## Where changes are saved

The admin panel, CLI, and setup write a changed key to the file that currently
supplies it. A key supplied only by a built-in default is written to
`server.yml`; credentials are written to `secrets.yml`; in Cluster Mode, shared
keys are written to the database. A save changes only the key and preserves
the rest of its source file, including comments. Writes to read-only sources
are refused. The server does not move settings between files, except that a
credential found outside `secrets.yml` is moved into `secrets.yml` with a
redacted `.bak` copy of the source.

## Environment Variables

Environment variables have a closed, documented contract. Every-start values
override saved settings and are never stored. Init-only values seed saved
configuration on the first run, then have no effect. The `CLUSTER_API_KEY` and
`CLUSTER_API_SERVER` values are read until a node joins a cluster. A value
referenced explicitly as `${NAME}` in a configuration value is resolved at
each configuration load.

### Every-start values

| Variable | Purpose |
|----------|---------|
| `DOMAIN` | FQDN override; a comma-separated list names every domain, with the first as primary |
| `HOSTNAME` | Operating-system/container hostname fallback after `os.Hostname()`; never stored |
| `PORT` | Listener port or dual `{http},{https}` ports; `--port` takes precedence |
| `LISTEN` | Listener address; `--address` takes precedence |
| `MODE` | `production`, `development`, or explicit `debug` mode |
| `DEBUG` | Enables debug mode unless `--debug` decides it; never bypasses authentication |
| `PID_FILE` | PID file path; `--pid` takes precedence |
| `TZ` | Server timezone; default `America/New_York` |
| `NO_COLOR` | Disables ANSI color when non-empty |
| `TERM` | `TERM=dumb` disables configured ANSI color and all emoji; `--color=on` may restore ANSI color only when `NO_COLOR` is unset and stdout is a TTY |

For URL host resolution, trusted reverse-proxy headers and a valid request host
come first, followed by `DOMAIN`, `os.Hostname()`, `HOSTNAME`, and a global IP.
An unresolved host remains empty; it never falls back to `localhost`.

### Directory values

These paths apply on every startup. Precedence is the command-line flag, then
the environment variable, then the platform default.

| Variable | Flag | Purpose |
|----------|------|---------|
| `CONFIG_DIR` | `--config` | Configuration directory containing `server.yml` |
| `DATA_DIR` | `--data` | Application data directory |
| `LOG_DIR` | `--log` | Log directory |
| `DATABASE_DIR` | — | SQLite database directory; defaults to `{data_dir}/db` |
| `BACKUP_DIR` | `--backup` | Backup directory |
| `CACHE_DIR` | — | Cache directory |

### First-run values

These values seed configuration only on the first run. Credentials go to
`secrets.yml`; other settings go to `server.yml`. Later environment changes are
ignored and the saved configuration remains authoritative. For databases,
`DATABASE_URL` takes precedence over every `DB_*` value. For caches,
`CACHE_URL` takes precedence over every separate `CACHE_*` value. When a URL
and separate values are both set at first run, the warning names only the
ignored variable names. A saved URL takes precedence over saved separate
connection fields as well.

| Variable | Setting |
|----------|---------|
| `APPLICATION_NAME` | `branding.title` |
| `APPLICATION_TAGLINE` | `branding.tagline` |
| `DATABASE_URL` | Database connection URL; credentials are stored in `secrets.yml` |
| `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_TOKEN` | Separate database settings when `DATABASE_URL` is unset; `DB_TYPE` replaces deprecated `DATABASE_DRIVER`; `DB_PASSWORD` and `DB_TOKEN` are stored in `secrets.yml` |
| `CACHE_URL` | Cache connection URL; credential-bearing URLs are stored in `secrets.yml` |
| `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | Separate cache settings when `CACHE_URL` is unset; `CACHE_PASSWORD` is stored in `secrets.yml` |
| `I2P_ENABLED` | Seeds `i2p.enabled`; ignored after first run. The `--i2p` flag applies at each start |
| `SMTP_HOST`, `SMTP_PORT`, `SMTP_USERNAME`, `SMTP_TLS` | Email SMTP settings; an unset host leaves autodetection enabled |
| `SMTP_PASSWORD` | SMTP password in `secrets.yml` |
| `SMTP_FROM_NAME`, `SMTP_FROM_EMAIL` | Sender name and address |

`CLUSTER_API_KEY` and `CLUSTER_API_SERVER` are read on a node's first run and
again on each start until it joins the cluster. `CLUSTER_API_KEY` is an
unrecommended, non-expiring global key; remove it when automation no longer
needs it. The primary stores only its hash in the shared database.

### Command-scoped values

| Variable | Used by |
|----------|---------|
| `WTHR_BACKUP_PASSWORD` | `--maintenance restore` and `--maintenance backup test` |
| `WTHR_BACKUP_PASSWORD_NEW` | `--maintenance restore` when an encrypted archive needs a new backup password |
| `WTHR_OUTPUT_COLOR` | Server and CLI terminal color preference |
| `WTHR_OUTPUT_EMOJI` | Server and CLI emoji preference |
| `WTHR_UPDATE_ATTEMPT` | Internal one-shot self-update marker; never set by an operator |

No other variable is read as a configuration override. In particular,
`APP_MODE`, `ENVIRONMENT`, `SERVER_ADDRESS`, `REVERSE_PROXY`, `DAEMON`,
`TEMP_DIR`, and `CLUSTER_JOIN_URL`/`CLUSTER_JOIN_TOKEN` are not supported
configuration variables.

## Cluster Mode

A shared remote SQL primary selects Cluster Mode; SQLite is single-instance.
Shared settings come from the database and are rendered into the generated
`server.d/cluster.yml`. A local edit of a shared key in `server.yml` or another
drop-in has no effect while the database is available. Node-local settings are
the listener and process identity (`server.port`, `server.address`,
`server.fqdn`, `server.mode`, `server.api_version`, `server.baseurl`,
`server.pid`, `server.daemonize`), `debug.*`, database/cache/TLS/proxy settings,
and the node's `cluster.node_id`, `cluster.display_name` and
`cluster.public_url`. `cluster.prune_after` and other non-secret settings are
shared. Credentials remain in `secrets.yml` and use the separate encrypted
cluster secrets synchronization. There is no configurable `cluster.enabled`
switch; cluster status follows the selected database topology.

## Upgrading

### `yaml.d/` migration

Earlier versions used `{config_dir}/yaml.d/`. When `server.d/` does not exist,
the server renames `yaml.d/` to `server.d/` once; it does not rewrite the files
or move individual settings. If both directories exist, `server.d/` is used and
`yaml.d/` is left untouched with one warning. On a read-only config directory,
the server reads `yaml.d/` in place with one warning. Legacy configuration keys
are renamed in the file where they occur, with a `.bak` copy.

Legacy DNS provider aliases migrate to `ssl.letsencrypt.dns_provider`. If
both aliases disagree and there is no canonical value, both remain in the
source file and configuration health reports degraded status. Legacy
`credentials_encrypted` values are decrypted with the existing
`security.encryption_key`, validated as a JSON map of lego environment names
to strings, and stored individually as encrypted values under
`ssl.letsencrypt.dns_credentials` in `secrets.yml`. The provider stays in
`dns_provider`. Invalid ciphertext, an unsupported provider, malformed JSON,
or a credential-name collision leaves the legacy value in its source file
and `.bak`, logs an error without including credential data, and marks
configuration health degraded.

## Reference

This reference lists all keys in AI.md PART 5, followed by project-specific weather settings in IDEA.md. Types are inferred from defaults. Restart is Yes only for settings named by Smart Config Reload.

### `server.*`: Server identity

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `server.port` | Map | `{random}` | Yes | Listen port; empty picks a free port in the 64xxx range at first run, then keeps it |
| `server.address` | String | `"[::]"` | Yes | Listen address; quote it, a bare `[::]` is a YAML list (default dual-stack) |
| `server.mode` | String | `production` | No | `production`, `development` or `debug` (explicit opt-in) |
| `server.fqdn` | Map | `{hostname}` | No | Host name detected at first run, informational: `DOMAIN` fixes the public host |
| `server.public_origin` | String | `""` | No | Fixed origin for links that must not follow the request host; empty uses the first `DOMAIN` host |
| `server.admin_path` | Path | `administration` | No | URL path of the admin panel |
| `server.api_version` | String | `v1` | No | API version prefix of `/api/{api_version}/` routes |
| `server.pid` | Boolean | `true` | Yes | Create and check the PID file at start (false: none outside containers) |
| `server.daemonize` | Boolean | `false` | Yes | Detach from the terminal at start (a service manager is the normal way) |
| `server.baseurl` | String | `/` | No | Path prefix when served below a sub-path; empty or `/` serves from the root |
| `server.token` | String (secret) | `(generated)` | No | Operator token (secret): generated at first run when empty, kept in `secrets.yml` |

### `config.*`: Directories

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `config.dir` | Map | `{config_dir}` | Yes | Configuration directory (`--config`, then `CONFIG_DIR`, then the platform default; the file locates itself through these, so the app never writes this key to the file, and a value an operator writes here is accepted but informational and never used to find the file) |

### `data.*`: Directories

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `data.dir` | Map | `{data_dir}` | Yes | Data directory (`--data`, then `DATA_DIR`, then this key) |
| `data.cve.source` | String | `"https://services.nvd.nist.gov/rest...` | No | NVD (NIST National Vulnerability Database) |
| `data.cve.api_key` | String (secret) | `""` | No | Optional NVD API key (secret) |
| `data.trivy.enabled` | Boolean | `false` | No | Aqua Trivy vulnerability database (optional, for container scanning) |
| `data.trivy.source` | String | `"ghcr.io/aquasecurity/trivy-db:2"` | No | Trivy database source (OCI layer, schema version 2) |

### `cache.*`: Cache

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `cache.dir` | Map | `{cache_dir}` | Yes | Cache directory (`--cache`, then `CACHE_DIR`, then this key) |
| `cache.type` | String | `memory` | No | `none`, `memory`, `valkey` or `redis` (use valkey or redis for cluster mode) |
| `cache.url` | String | `""` | No | Connection URL; when set it wins over host, port, password and db |
| `cache.host` | String | `localhost` | No | Individual connection settings (alternative to url) |
| `cache.port` | Integer | `6379` | No | Cache port |
| `cache.username` | String | `""` | No | ACL username (Redis 6+) |
| `cache.password` | String (secret) | `""` | No | Cache password (secret) |
| `cache.db` | Integer | `0` | No | Cache database number |
| `cache.tls` | Boolean | `false` | No | TLS settings (for secure connections) |
| `cache.tls_skip_verify` | Boolean | `true` | No | true = accept any certificate (self-signed); a set `cache.tls_ca` with no mode stated verifies the certificate instead ("TLS", `verify-full`) |
| `cache.tls_ca` | String | `""` | No | Private CA and client certificate |
| `cache.tls_cert` | String | `""` | No | Client certificate for TLS |
| `cache.tls_key` | String | `""` | No | Client key for TLS |
| `cache.pool_size` | Integer | `10` | No | Connection pool |
| `cache.min_idle` | Integer | `2` | No | Minimum idle connections |
| `cache.timeout` | Duration | `5s` | No | Operation timeout |
| `cache.prefix` | String | `"{project_name}:"` | No | Key prefix to avoid collisions (use unique prefix per app) |
| `cache.ttl` | Duration | `1h` | No | Default TTL |
| `cache.cluster` | Boolean | `false` | No | Cluster settings (when using Valkey/Redis Cluster) |
| `cache.cluster_nodes` | List | `[]` | No | e.g., ["node1:6379", "node2:6379", "node3:6379"] |

### `db.*`: Database

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `db.driver` | String | `sqlite` | Yes | `sqlite`, `libsql`, `postgres`, `mysql` (`mariadb`) or `mssql`; empty keeps the SQLite default (MongoDB is only a project-specific block, never `db.driver`) |
| `db.url` | String | `""` | Yes | Full connection URL; empty uses SQLite at `{db_dir}/server.db`; when set it wins over host, port, name, username and password; `${DATABASE_URL}` ties it to the environment |
| `db.token` | String (secret) | `""` | Yes | libSQL auth token (secret, kept in `secrets.yml`; "Secrets File") |
| `db.host` | String | `localhost` | Yes | Database host (remote drivers) |
| `db.port` | String | `""` | Yes | Database port; empty uses the driver default (PostgreSQL `5432`, MySQL and MariaDB `3306`, SQL Server `1433`) |
| `db.name` | Map | `{project_name}` | Yes | Database name |
| `db.username` | Map | `{project_name}` | Yes | Database user |
| `db.password` | String (secret) | `""` | Yes | Database password (secret); `${DB_PASSWORD}` ties it to the environment |
| `db.sslmode` | String | `""` | Yes | `disable`, `prefer`, `require`, `verify-ca` or `verify-full`; empty: TLS only when the connection string asks for it ("TLS") |
| `db.cache.path` | Map | `{data_dir}/db/cache.db` | Yes | Local SQLite mirror file kept beside a remote primary database |
| `db.cache.sync_interval` | Duration | `30s` | Yes | How often the mirror pulls changes from the remote |
| `db.cache.max_age` | Duration | `1h` | Yes | Mirror age after which a read goes to the remote while it is reachable |
| `db.replicas` | List | `- name: mariadb-1 driver: mysql url...` | Yes | Downstream replicas (optional) |
| `db.sync.enabled` | Boolean | `true` | Yes | Auto-sync between all databases |
| `db.sync.interval` | Duration | `5s` | Yes | Sync check interval |
| `db.pool.max_open` | Integer | `25` | Yes | Max open connections |
| `db.pool.max_idle` | Integer | `5` | Yes | Max idle connections |
| `db.pool.max_lifetime` | Duration | `5m` | Yes | Max connection lifetime |
| `db.pool.max_idle_time` | Duration | `1m` | Yes | Max idle time before close |
| `db.ssl_ca` | String | `""` | Yes | Private CA and client certificate |
| `db.ssl_cert` | String | `""` | Yes | Client certificate path (mutual TLS) |
| `db.ssl_key` | String | `""` | Yes | Client key path (mutual TLS) |

### `log.*`: Logging

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `log.dir` | Map | `{log_dir}` | Yes | Log directory (`--log`, then `LOG_DIR`, then this key) |
| `log.level` | String | `""` | No | `debug`, `info`, `warn` or `error`; empty follows the mode |
| `log.access.type` | String | `apache` | No | Access log layout: `apache`, `nginx`, `json` or `custom` |
| `log.access.file` | Path | `access.log` | No | Access log file name inside `log.dir` |
| `log.error.file` | Path | `error.log` | No | Error log file name inside `log.dir` |
| `log.custom` | String | `""` | No | Format string used when a kind's `type` is `custom` |
| `log.rotate` | String | `weekly,50MB` | No | Rotation policy for every log: `{daily\\|weekly\\|monthly}[,{size}]` |
| `log.keep` | String | `none` | No | Rotated files kept; `none` keeps what the rotation policy leaves |
| `log.access.rotate` | String | `monthly` | No | Rotation policy of the access log, overriding `log.rotate` |
| `log.server.type` | String | `text` | No | Server log format |
| `log.error.type` | String | `text` | No | Error log format |
| `log.audit.enabled` | Boolean | `true` | No | Write the audit log |
| `log.audit.type` | String | `json` | No | Audit log format |
| `log.audit.rotate` | String | `daily` | No | Rotation policy of the audit log |
| `log.audit.compress` | Boolean | `false` | No | Compress rotated logs (only useful if keep > 0) |
| `log.security.type` | String | `fail2ban` | No | Security log format |
| `log.debug.enabled` | Boolean | `false` | No | Debug log has an enabled flag since it's for troubleshooting only |
| `log.debug.type` | String | `text` | No | Debug log format |
| `log.syslog.enabled` | Boolean | `false` | No | requires a valid address when enabled |
| `log.syslog.forward_debug` | Boolean | `false` | No | true also forwards the debug stream to this sink only |
| `log.syslog.address` | String | `""` | No | Syslog target `host:port` or Unix socket path; empty = no syslog |
| `log.syslog.transport` | String | `udp` | No | `udp`, `tcp` or `tls` |
| `log.syslog.app_name` | String | `"{project_name}"` | No | Syslog APP-NAME |
| `log.syslog.facility` | String | `user` | No | Syslog facility |
| `log.syslog.tls_verify_peer` | Boolean | `true` | No | Verify the syslog server certificate (TLS only) |
| `log.syslog.tls_ca_file` | String | `""` | No | CA bundle for the syslog server |
| `log.syslog.tls_client_cert_file` | String | `""` | No | Client certificate for mutual TLS to syslog |
| `log.syslog.tls_client_key_file` | String | `""` | No | Client key for mutual TLS to syslog |
| `log.audit.file` | Path | `audit.log` | Yes | Audit log file name inside `log.dir` |
| `log.audit.keep` | String | `none` | No | none, N, Nd, Nw, Nm |
| `log.audit.group` | String | `""` | Yes | System mode: an existing group that may read the audit log; empty = none |
| `log.audit.mask_usernames` | Boolean | `false` | No | Mask user names in logs (e-mail addresses are always masked) |
| `log.audit.include_user_agent` | Boolean | `true` | No | Add the User-Agent to audit entries |

When `log.syslog.enabled` is true, wthr forwards access, server, error, audit,
and security entries asynchronously. The bounded queue drops the newest event
when full and increments `wthr_syslog_dropped_events_total`; a rate-limited
warning is written locally. Debug entries are sent only while debug output is
active and `log.syslog.forward_debug` is true. The sink retries failed sends
with bounded exponential backoff and redacts credential fields and values from
`secrets.yml` before delivery.

`udp` uses RFC 5426 datagrams on port 514 by default. `tcp` uses RFC 6587
octet-counted framing on port 514. `tls` uses RFC 5425 on port 6514 with TLS
1.2 or newer, certificate and hostname verification by default, and optional
mutual TLS. Set `log.syslog.tls_verify_peer` to `false` only when the collector
requires an unverified TLS connection.
An explicit port overrides the default. For TLS, `tls_ca_file`,
`tls_client_cert_file`, and `tls_client_key_file` are file names relative to
`{config_dir}/ssl/`; the client key is kept at mode `0600`. These referenced
files are included in backups and restored at the same paths. In Cluster Mode,
install them separately on every node; cluster join does not transfer these
files or the private key. Plain UDP and TCP do not authenticate the peer or
protect message confidentiality.

When `metrics.loki.enabled` is true, wthr batches up to 1,000 log lines and
pushes them every second to the full URL ending in `/loki/api/v1/push`. Its
bounded queue holds 10,000 events, drops newest on overflow, and exposes
`wthr_loki_dropped_events_total`; a rate-limited warning is written locally.
Delivery retries transient failures with bounded exponential backoff. Labels
are limited to `service`, `level`, and the configured `environment`. Tenant
identity uses `X-Scope-OrgID`. Configure either `metrics.loki.token.push` for
Bearer auth or `metrics.loki.username` and `metrics.loki.password` for Basic
auth; credentials are stored in `secrets.yml` and are never placed in the URL.
Debug events are sent only while debug output is active and
`metrics.loki.debug` is true. HTTPS is recommended. HTTP is accepted only for
loopback or private-network destinations, and DNS results are checked again
when connecting.

### `output.*`: Terminal output

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `output.color` | String | `auto` | No | Color of the server's own terminal output: `auto`, or any truthy or falsey value (`--color`, `{PROJECT_NAME}_OUTPUT_COLOR`); a non-empty `NO_COLOR` overrides it (PART 8) |
| `output.emoji` | String | `unset` | No | Truthy or falsey forces emojis on or off; unset is automatic (`{PROJECT_NAME}_OUTPUT_EMOJI`); a non-empty `NO_COLOR` overrides it (PART 8) |

### `metrics.*`: Metrics and Loki

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `metrics.loki.url` | String | `""` | No | Loki push URL; empty = no Loki forwarding |
| `metrics.loki.token.push` | String (secret) | `""` | No | Bearer token sent to Loki on every push (secret, set by the operator, never generated) |
| `metrics.loki.token.pull` | String (secret) | `""` | No | Token that protects `/server/metrics/loki` (secret, generated into `secrets.yml` when unset) |
| `metrics.loki.enabled` | Boolean | `false` | No | Forward logs to Loki; requires a valid `metrics.loki.url` |
| `metrics.loki.debug` | Boolean | `false` | No | true also forwards the debug stream to this sink only |
| `metrics.loki.tenant` | String | `""` | No | Loki tenant ID (`X-Scope-OrgID`) |
| `metrics.loki.username` | String | `""` | No | secret for Basic authentication |
| `metrics.loki.password` | String (secret) | `""` | No | secret for Basic authentication |
| `metrics.loki.environment` | String | `""` | No | Value of the `environment` label |
| `metrics.enabled` | Boolean | `true` | No | Serve the metrics endpoint |
| `metrics.root.enabled` | Boolean | `true` | No | Also serve metrics at the root path |
| `metrics.allow_unauthenticated` | Boolean | `false` | No | Skip metrics token checks, for firewalled internal networks only |
| `metrics.prometheus.token` | String (secret) | `""` | No | Per-service bearer tokens - generated into secrets.yml when unset |
| `metrics.grafana.token` | String (secret) | `""` | No | Bearer token for Grafana scrapes (secret) |
| `metrics.include_system` | Boolean | `true` | No | Include system metrics (CPU, memory, disk) |
| `metrics.include_runtime` | Boolean | `true` | No | Include runtime metrics |
| `metrics.duration_buckets` | String | `[0.001, 0.005, 0.01, 0.025, 0.05, 0...` | No | Histogram buckets for request duration (seconds) |
| `metrics.size_buckets` | String | `[100, 1000, 10000, 100000, 1000000,...` | No | Histogram buckets for request size (bytes) |

### `ssl.*`: TLS

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `ssl.enabled` | Boolean | `false` | Yes | Serve HTTPS directly (false: plain HTTP behind a reverse proxy) |
| `ssl.letsencrypt.enabled` | Boolean | `false` | No | Obtain and renew certificates from Let's Encrypt |
| `ssl.cert` | String | `""` | Yes | Manual certificate path (PEM, full chain; user managed, no auto-renewal); when set and loadable the pair is used INSTEAD of auto-detection; with an empty `ssl.key`, the key is read from this file |
| `ssl.key` | String | `""` | Yes | Manual private-key path (PEM); empty means the key is in the `ssl.cert` file; a key without `ssl.cert` is ignored with ONE warning; a pair that cannot be loaded is ONE warning and auto-detection applies ("Startup Never Fails"). If HTTPS is active and no valid certificate remains, the HTTPS listener fails to start |
| `ssl.min_version` | String | `"TLS1.2"` | Yes | TLS1.2, TLS1.3 |
| `ssl.letsencrypt.email` | String | `""` | No | ACME account e-mail; empty uses `contact.admin.email` |
| `ssl.letsencrypt.challenge` | String | `http-01` | No | http-01, tls-alpn-01, dns-01 |
| `ssl.letsencrypt.staging` | Boolean | `false` | No | Use staging server for testing |
| `ssl.letsencrypt.domains` | List | `[]` | No | Certificate domains |
| `ssl.letsencrypt.dns_provider` | String | `""` | No | DNS provider ID; used by the `dns-01` challenge only |
| `ssl.letsencrypt.dns_credentials_{NAME}` | String (secret) | `(provider)` | No | One provider credential per `NAME` (for example `DNSUPDATE_TSIG_KEY`), kept in `secrets.yml` |
| `ssl.letsencrypt.dns_credentials` | String (secret) | `{}` | No | Provider credentials as `KEY: value` pairs (secrets) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_NAMESERVER` | String (secret) | `"ns1.example.com:53"` | No | DNS provider credential `DNSUPDATE_NAMESERVER` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_KEY` | String (secret) | `"acme"` | No | DNS provider credential `DNSUPDATE_TSIG_KEY` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_ALGORITHM` | String (secret) | `"hmac-sha256."` | No | DNS provider credential `DNSUPDATE_TSIG_ALGORITHM` (secret) |
| `ssl.letsencrypt.dns_credentials_DNSUPDATE_TSIG_SECRET` | String (secret) | `"{base64_secret}"` | No | DNS provider credential `DNSUPDATE_TSIG_SECRET` (secret) |

### `limit.*`: Limits

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `limit.read.requests` | Integer | `120` | No | per minute per IP (per token when authenticated) |
| `limit.read.window` | Integer | `60` | No | Window in seconds of the `read` class |
| `limit.write.requests` | Integer | `10` | No | per minute per IP (per token when authenticated) |
| `limit.write.window` | Integer | `60` | No | Window in seconds of the `write` class |
| `limit.health.requests` | Integer | `120` | No | per minute per IP (per token when authenticated) (health/status endpoints) |
| `limit.health.window` | Integer | `60` | No | Window in seconds of the `health` class |
| `limit.strict.requests` | Integer | `10` | No | Token issue, reveal, rotate and revoke: requests per window |
| `limit.strict.window` | Integer | `900` | No | Window in seconds of the `strict` class |
| `limit.auth_failures.requests` | Integer | `5` | No | Failed authentications per IP before lockout |
| `limit.auth_failures.window` | Integer | `900` | No | Window in seconds of the `auth_failures` class |
| `limit.auth_failures.prefix_requests` | Integer | `20` | No | Failed comparisons against one token prefix, all IPs together |
| `limit.auth_failures.global_requests` | Integer | `1000` | No | failed attempts server-wide |
| `limit.file_upload.requests` | Integer | `10` | No | per hour per IP (per authenticated principal and client IP) |
| `limit.file_upload.window` | Integer | `3600` | No | Window in seconds of the `file_upload` class |
| `limit.global_burst` | Integer | `240` | No | per minute per IP (per token when authenticated) (absolute ceiling across all endpoint types) |
| `limit.max_body_size` | Size | `10MB` | No | Largest accepted request body |
| `limit.max_active_requests` | String | `CPU-scaled` | No | Optional override; omitted, it is `max(32, min(4096, logical CPUs × 64))` |
| `limit.read_timeout` | Duration | `30s` | No | HTTP read timeout |
| `limit.write_timeout` | Duration | `30s` | No | HTTP write timeout |
| `limit.idle_timeout` | Duration | `120s` | No | HTTP keep-alive idle timeout |

### `compression.*`: Compression

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `compression.enabled` | Boolean | `true` | No | Compress responses (gzip, brotli) when the client accepts it |
| `compression.level` | Integer | `5` | No | Compression level 1-9 |
| `compression.types` | List | `- text/html - text/css - text/javas...` | No | MIME types to compress |

### `web.*`: Web

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `web.cors` | String | `"*"` | No | `*` (default: origin resolution continues), `fqdn`, `remote`, an origin list or a mix; empty = no CORS |
| `web.hsts.enabled` | Boolean | `true` | No | Send the `Strict-Transport-Security` header |
| `web.hsts.max_age_seconds` | Integer | `63072000` | No | HSTS lifetime in seconds (2 years, preload-list eligible) |
| `web.hsts.include_subdomains` | Boolean | `true` | No | Add `includeSubDomains` to the HSTS header |
| `web.hsts.preload` | Boolean | `true` | No | Add `preload` to the HSTS header |
| `web.reports.rate_limit_per_minute` | Integer | `60` | No | Public reports endpoints: refill rate per IP |
| `web.reports.rate_limit_per_ip_burst` | Integer | `10` | No | Token-bucket capacity per IP |
| `web.headers.coop` | String | `"unsafe-none"` | No | Modern / privacy / cross-origin headers — see subsections below |
| `web.headers.coep` | String | `"unsafe-none"` | No | Cross-Origin-Embedder-Policy |
| `web.headers.corp` | String | `"cross-origin"` | No | Cross-Origin-Resource-Policy |
| `web.headers.origin_agent_cluster` | Boolean | `true` | No | Send the `Origin-Agent-Cluster` header |
| `web.headers.cross_domain_policies` | String | `"none"` | No | X-Permitted-Cross-Domain-Policies |
| `web.headers.dns_prefetch_control` | String | `""` | No | "" = omit (browser default) |
| `web.headers.honor_sec_gpc` | Boolean | `true` | No | Treat a `Sec-GPC: 1` request as an opt-out of sale and sharing |
| `web.headers.honor_dnt` | Boolean | `false` | No | DNT is dead in modern browsers — off by default |
| `web.headers.sec_fetch_validation` | Boolean | `true` | No | Reject cross-site state-changing requests on frontend routes only (a CSRF defense layer) |
| `web.headers.server_timing_in_debug_only` | Boolean | `true` | No | never emit Server-Timing in production |
| `web.headers.clear_site_data_on_logout` | Boolean | `true` | No | Send `Clear-Site-Data: "cache", "storage"` on logout, password change, and session revocation |
| `web.headers.clear_site_data_on_account_delete` | Boolean | `true` | No | Send `Clear-Site-Data: "cache", "storage"` when an account deletion is requested |
| `web.headers.clear_site_data_on_consent_withdrawal` | Boolean | `true` | No | Send `Clear-Site-Data: "cache", "storage"` when consent is declined or a category is withdrawn |
| `web.headers.clear_site_data_execution_contexts` | Boolean | `false` | No | `true`: token-revocation responses also send `executionContexts`, which reloads open SPA tabs (Forget, which revokes nothing, never does) |
| `web.headers.nel_enabled` | Boolean | `true` | No | Send Network Error Logging headers |
| `web.headers.nel_max_age_seconds` | Integer | `2592000` | No | NEL `max_age` in seconds (30 days) |
| `web.headers.nel_include_subdomains` | Boolean | `true` | No | NEL covers subdomains |
| `web.headers.nel_sample_rate` | Number | `1.0` | No | 0.0..1.0 — sample failures to control volume |
| `web.csp.enabled` | Boolean | `true` | No | Send the `Content-Security-Policy` header |
| `web.csp.mode` | String | `enforce` | No | enforce \\| report-only |
| `web.csp.reports_enabled` | Boolean | `true` | No | Accept and store CSP violation reports |
| `web.csp.reports_sample_rate` | Number | `1.0` | No | Share of CSP violation reports that are stored, `0.0` to `1.0` |
| `web.robots.allow` | List | `- / - /api` | No | `robots.txt` Allow lines |
| `web.robots.deny` | List | `- /server/{admin_path}` | No | `robots.txt` Disallow lines |
| `web.security.report_url` | String | `"https://github.com/{project_org}/{...` | No | Primary contact — GitHub private vulnerability reporting |
| `web.security.keyservers` | List | `- keys.openpgp.org` | No | PGP keyservers the security key is published to |
| `web.security.expires` | String | `"{1year}"` | No | Auto-calculated 1 year from generation |
| `web.llms.include_endpoints` | Boolean | `true` | No | Auto-generate endpoint list from routes |
| `web.llms.include_schemas` | Boolean | `false` | No | Include request/response schemas (verbose) |
| `web.llms.custom_sections` | List | `[]` | No | Sections appended after the generated ones, in this order |
| `web.ui.theme` | String | `dark` | No | Default theme for visitors without a theme cookie |
| `web.ui.accent` | String | `""` | No | Brand color `#RRGGBB`; empty = built-in |
| `web.announcements.enabled` | Boolean | `true` | No | Show announcement banners |
| `web.announcements.messages` | List | `[]` | No | List of announcement messages |
| `web.csrf.enabled` | Boolean | `true` | No | CSRF protection; disable only for an API-only deployment with no browser forms |
| `web.csrf.secure` | String | `auto` | No | `Secure` flag of the CSRF cookie: `auto` follows the scheme |
| `web.csrf.exempt_paths` | List | `[]` | No | Frontend paths exempt from CSRF (globs); `/api/**` never needs one |

### `session.*`: Sessions

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `session.admin.cookie_name` | String | `admin_session` | No | Admin session cookie name |
| `session.admin.max_age` | Duration | `30d` | No | Absolute admin session lifetime |
| `session.admin.idle_timeout` | Duration | `24h` | No | Admin session idle expiry |
| `session.user.cookie_name` | String | `user_session` | No | User session cookie name |
| `session.user.max_age` | Duration | `7d` | No | Absolute user session lifetime |
| `session.user.idle_timeout` | Duration | `24h` | No | User session idle expiry |
| `session.extend_on_activity` | Boolean | `true` | No | Reset the idle timeout on each request |
| `session.secure` | String | `auto` | No | `Secure` flag: `auto` follows the request scheme |
| `session.http_only` | Boolean | `true` | No | `HttpOnly` flag of the session cookies |
| `session.same_site` | String | `strict` | No | `strict`, `lax` or `none` |

### `security.*`: Security

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `security.blocklists.enabled` | Boolean | `true` | No | Master enable/disable for all blocklist enforcement |
| `security.blocklists.extra_sources` | List | `[]` | No | Blocklist sources the operator adds (the built-in firehol_level1 is always on) |
| `security.encryption_key` | String (secret) | `""` | No | Base64 key (32 bytes) for data at rest; empty = generated at first run (secret) |
| `security.encryption_key_version` | String (secret) | `1` | No | Version of the at-rest key, raised by each rotation; kept in `secrets.yml` next to the key (not a secret itself) |
| `security.account_lockout.soft_lock_attempts` | Integer | `5` | No | Failed attempts that start a soft lock |
| `security.account_lockout.soft_lock_window` | Duration | `15m` | No | Window in which failures count toward a soft lock |
| `security.account_lockout.soft_lock_duration` | Duration | `15m` | No | Soft lock length |
| `security.account_lockout.hard_lock_attempts` | Integer | `10` | No | Failed attempts that start a hard lock |
| `security.account_lockout.hard_lock_window` | Duration | `1h` | No | Window in which failures count toward a hard lock |
| `security.account_lockout.hard_lock_duration` | Duration | `1h` | No | Hard lock length |
| `security.account_lockout.permanent_lock_attempts` | Integer | `15` | No | Failed attempts that lead to a permanent lock |
| `security.account_lockout.permanent_lock_window` | Duration | `24h` | No | Window in which failures lead to a permanent lock |
| `security.password.min_length` | Integer | `8` | No | Minimum 8 chars (auto-upgrades to 12 if HIPAA/SOC2 enabled) |
| `security.password.require_uppercase` | Boolean | `false` | No | Complexity requirements (auto-enabled if compliance standards active) |
| `security.password.require_lowercase` | Boolean | `false` | No | Require a lowercase letter |
| `security.password.require_number` | Boolean | `false` | No | Require a digit |
| `security.password.require_special` | Boolean | `false` | No | Require a symbol |
| `security.password.max_age_days` | Integer | `0` | No | Password expiry (0 = never, auto-sets to 90 if compliance) |
| `security.password.history_count` | Integer | `0` | No | Password history (0 = none, auto-sets to 12 if compliance) |
| `security.tokens.default_expiry` | Integer | `0` | No | Expiry given to a new token; `0` = never expires (allowed, and the default) |
| `security.tokens.max_expiry` | Duration | `365d` | No | Longest expiry a token may be given when it has one; a token with no expiry (`0`) is not capped |
| `security.tokens.rotation_reminder` | Duration | `90d` | No | Remind admin to rotate after 90 days |
| `security.allowlist` | String | `# IPv4 - cidr: 10.0.0.0/8 descripti...` | No | IPs and CIDR ranges that bypass blocklists and country blocking |
| `security.blocklists.auto_update` | Boolean | `true` | No | Auto-update all enabled blocklists on schedule |
| `security.blocklists.action` | String | `reject` | No | Action when a blocked IP connects reject = return 403 Forbidden drop = close connection silently (no response) |
| `security.blocklists.log_blocked` | Boolean | `true` | No | Log blocked requests |
| `security.blocklists.reject_message` | String | `""` | No | Custom 403 text; empty uses the translated `errors.forbidden` |
| `security.ip_block.enabled` | Boolean | `true` | No | Block abusive IPs |
| `security.ip_block.escalation` | Boolean | `true` | No | Lengthen the block of a repeat offender |
| `security.ip_block.first_duration` | Duration | `1h` | No | First block length |
| `security.ip_block.max_duration` | Duration | `7d` | No | Longest block |
| `security.ip_block.history_retention_days` | Integer | `90` | No | Days released and expired blocks stay in the history (1-3650) |
| `security.reports.retention_days` | Integer | `365` | No | Days closed security reports are kept |
| `security.mfa.enabled` | Boolean | `false` | No | Require two-factor authentication for administrators |
| `security.mfa.methods` | List | `[totp]` | No | Allowed administrator two-factor methods: `totp`, `passkeys`, or both |

The administrator Authentication page edits separate admin and user idle timeouts, the shared session-extension switch, and the administrator MFA requirement and allowed-method list. These settings use the canonical `session.*` and `security.mfa.*` keys; legacy `server.auth.session.*` and `server.auth.mfa.*` values are read only as migration fallbacks.

### `import.*`: Archive import

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `import.max_archive_size` | String | `1G` | No | Largest archive accepted by a user-facing import (only when IDEA.md declares one) |
| `import.max_expanded_size` | String | `4G` | No | Largest total expanded size of an import |
| `import.max_files` | Integer | `10000` | No | Most files in an import archive |
| `import.max_file_size` | String | `512M` | No | Largest single extracted file |
| `import.max_ratio` | Integer | `100` | No | Largest expanded-to-compressed ratio (100 = 100:1) |

### `restore.*`: Restore

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `restore.max_archive_size` | Size | `20GB` | No | Largest disaster-recovery archive file |
| `restore.max_expanded_size` | Size | `50GB` | No | Largest total size of the expanded base plus incremental |
| `restore.max_files` | Integer | `1000000` | No | Most entries in the expansion |
| `restore.max_path_length` | Integer | `4096` | No | Longest entry path in bytes |

### `proxy.*`: Proxy

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `proxy.trusted` | List | `[]` | No | Additional IPs/CIDRs to trust (the always-trusted ranges are never listed here) |
| `proxy.ip_header` | String | `auto` | No | Header that carries the client IP |

### `url_detection.*`: URL detection

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `url_detection.learning` | Boolean | `true` | No | Enable smart domain learning |
| `url_detection.min_samples` | Integer | `3` | No | Trusted-proxy requests before a learned host counts |
| `url_detection.sample_window` | Duration | `5m` | No | Time window for pattern analysis (duration) |
| `url_detection.log_changes` | Boolean | `true` | No | Log domain changes to application log |
| `url_detection.live_reload` | Boolean | `true` | No | Allow live reload without restart |

### `user.*`: Users

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `user.preferences.use_tor_network` | String | `null` | No | Per-user Tor outbound: empty inherits `tor.use_network` |
| `user.registration.mode` | String | `open` | No | `open` (self-registration) or `private` (admin adds users) |
| `user.registration.require_email_verification` | Boolean | `true` | No | Require a verified e-mail; automatic when SMTP is unavailable |
| `user.registration.email_verify_ttl` | Duration | `48h` | No | Verification link lifetime, 1h to 7d |
| `user.registration.allowed_domains` | List | `[]` | No | Email domain restrictions (applies to open mode) Empty = all domains allowed |
| `user.registration.blocked_domains` | List | `[]` | No | Block specific domains |
| `user.registration.invite_expiration` | Duration | `7d` | No | Invitation link lifetime: 1h, 6h, 24h, 48h or 7d |
| `user.password_reset_ttl` | Duration | `1h` | No | Lifetime of a password reset link |
| `user.roles.available` | List | `- admin - moderator - user` | No | Roles offered to administrators |
| `user.roles.default` | String | `user` | No | Role of a new user |
| `user.tokens.enabled` | Boolean | `true` | No | Allow users to generate API tokens |
| `user.tokens.max_per_user` | Integer | `5` | No | Maximum tokens per user |
| `user.tokens.expiration_days` | Integer | `0` | No | Token expiration (0 = never) |
| `user.profile.allow_avatar` | Boolean | `true` | No | Allow users to upload avatars |
| `user.profile.allow_display_name` | Boolean | `true` | No | Allow users to set display name |
| `user.profile.allow_bio` | Boolean | `true` | No | Allow users to set bio |
| `user.auth.require_2fa` | Boolean | `false` | No | Require 2FA for all users |
| `user.auth.allow_2fa` | Boolean | `true` | No | Allow 2FA (user choice) |
| `user.roles.permissions_readonly` | List | `- read` | No | Permissions of a read-only role |
| `user.username_blocklist_extra` | List | `[]` | No | Extra reserved user names (list) |
| `user.auth.partial_session_ttl` | Duration | `5m` | No | Lifetime of the mid-login cookie before two-factor completes (1m-15m) |

### `org.*`: Organizations

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `org.creation.mode` | String | `open` | No | `open`, `invite`, `admin_only` or `disabled` |
| `org.profile.default_visibility` | String | `public` | No | Visibility of a new organization profile |
| `org.members.default_role` | String | `member` | No | Role of a new member |
| `org.members.require_2fa` | Boolean | `false` | No | Members must use two-factor authentication |
| `org.members.allow_invites` | Boolean | `true` | No | Owners may invite members |
| `org.tokens.max_expiry_days` | Integer | `365` | No | Longest organization token lifetime in days (1-3650) |
| `org.tokens.expiration_days` | Integer | `90` | No | Lifetime of an organization token created without `expires_in` (1 to `org.tokens.max_expiry_days`, never above it) |
| `org.invites.expiration_days` | Integer | `7` | No | Organization invitation lifetime in days: 1, 7, 14 or 30 |

### `auth.*`: External authentication

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `auth.oidc.enabled` | Boolean | `false` | No | OIDC family switch; each provider also has `enabled` |
| `auth.oidc.providers` | List | `- name: authentik display_name: "Lo...` | No | OIDC providers (list) |
| `auth.ldap.enabled` | Boolean | `false` | No | LDAP family switch; each provider also has `enabled` |
| `auth.ldap.providers` | List | `- name: corp display_name: "Corpora...` | No | LDAP providers (list) |
| `auth.saml.enabled` | Boolean | `false` | No | SAML family switch; each provider also has `enabled` |
| `auth.saml.providers` | List | `- name: okta display_name: "Login w...` | No | SAML providers (list) |

### `notify.*`: Notifications

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `notify.email.smtp_host` | String | `""` | No | SMTP host; empty autodetects a local server |
| `notify.email.smtp_port` | Integer | `587` | No | SMTP port |
| `notify.email.smtp_username` | String | `""` | No | SMTP user |
| `notify.email.smtp_password` | String | `""` | No | SMTP password (secret) |
| `notify.email.smtp_tls` | String | `auto` | No | `auto`, `starttls`, `tls` or `none` |
| `notify.email.from_name` | String | `""` | No | Sender name; empty = the application title |
| `notify.email.from_email` | String | `""` | No | Sender address; empty = `no-reply@{fqdn}` |
| `notify.database_error.enabled` | Boolean | `true` | No | Notify on repeated database errors |
| `notify.database_error.failures` | Integer | `3` | No | Failures before notifying |
| `notify.database_error.repeat` | Duration | `24h` | No | Minimum time between repeats |
| `notify.disk_low.enabled` | Boolean | `true` | No | Notify when free disk space is low |
| `notify.disk_low.threshold_percent` | Integer | `85` | No | Used-space percent that triggers it |
| `notify.disk_low.repeat` | Duration | `24h` | No | Minimum time between repeats |
| `notify.webui.position` | String | `top-right` | No | Toast position |
| `notify.webui.duration` | Integer | `3` | No | Success and info toast seconds (0 = manual) |
| `notify.webui.warning_duration` | Integer | `5` | No | Warning toast seconds (0 = manual) |
| `notify.email.events_startup` | Boolean | `false` | No | E-mail on startup |
| `notify.email.events_shutdown` | Boolean | `false` | No | E-mail on shutdown |
| `notify.email.events_backup_complete` | Boolean | `false` | No | E-mail on backup complete |
| `notify.email.events_backup_failed` | Boolean | `true` | No | E-mail on backup failed |
| `notify.email.events_ssl_expiring` | Boolean | `true` | No | E-mail on ssl expiring |
| `notify.email.events_ssl_renewed` | Boolean | `false` | No | E-mail on ssl renewed |
| `notify.email.events_ssl_renewal_failed` | Boolean | `true` | No | E-mail on ssl renewal failed |
| `notify.email.events_login_alert` | Boolean | `true` | No | E-mail on login alert |
| `notify.email.events_security_alert` | Boolean | `true` | No | E-mail on security alert |
| `notify.email.events_scheduler_error` | Boolean | `true` | No | E-mail on scheduler error |
| `notify.email.events_password_changed` | Boolean | `true` | No | E-mail on password changed |
| `notify.email.events_token_regenerated` | Boolean | `true` | No | E-mail on token regenerated |
| `notify.email.events_update_available` | Boolean | `false` | No | E-mail on update available |
| `notify.email.events_update_installed` | Boolean | `true` | No | E-mail on update installed |
| `notify.email.events_update_failed` | Boolean | `true` | No | E-mail on update failed |
| `notify.email.events_update_staged` | Boolean | `true` | No | E-mail on update staged |
| `notify.email.events_welcome` | Boolean | `true` | No | E-mail on welcome |
| `notify.retention_days` | Integer | `30` | No | Days a notification stays in the center (1-3650) |
| `notify.email.ssl_expiring_days` | Integer | `7` | No | Largest urgent rung that is e-mailed: 7, 3 or 1 |

### `contact.*`: Contacts

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `contact.admin.email` | String | `"webmaster@{fqdn}"` | No | Server-internal recipient (RFC 2142 role mailbox, never public); empty is the same as unset. The first Server Admin's e-mail replaces it on first install. |
| `contact.admin.webhooks_telegram` | String | `""` | No | Telegram webhook URL for admin contact messages |
| `contact.admin.webhooks_discord` | String | `""` | No | Discord webhook URL for admin contact messages |
| `contact.admin.webhooks_slack` | String | `""` | No | Slack webhook URL for admin contact messages |
| `contact.admin.webhooks_generic` | String | `""` | No | Generic webhook URL for admin contact messages |
| `contact.security.email` | String | `"security@{fqdn}"` | No | RFC 2142 standard role mailbox |
| `contact.security.webhooks_telegram` | String | `""` | No | Telegram webhook URL for security contact messages |
| `contact.security.webhooks_discord` | String | `""` | No | Discord webhook URL for security contact messages |
| `contact.security.webhooks_slack` | String | `""` | No | Slack webhook URL for security contact messages |
| `contact.security.webhooks_generic` | String | `""` | No | Generic webhook URL for security contact messages |
| `contact.abuse.email` | String | `""` | No | RFC 2142 standard role mailbox is abuse@{fqdn} — opt in explicitly |
| `contact.abuse.webhooks_telegram` | String | `""` | No | Telegram webhook URL for abuse contact messages |
| `contact.abuse.webhooks_discord` | String | `""` | No | Discord webhook URL for abuse contact messages |
| `contact.abuse.webhooks_slack` | String | `""` | No | Slack webhook URL for abuse contact messages |
| `contact.abuse.webhooks_generic` | String | `""` | No | Generic webhook URL for abuse contact messages |
| `contact.dpo.name` | String | `""` | No | Data protection officer name |
| `contact.dpo.email` | String | `""` | No | Data protection officer e-mail |
| `contact.general.email` | String | `""` | No | General contact e-mail; empty = none |
| `contact.general.webhooks_telegram` | String | `""` | No | Telegram webhook URL for general contact messages |
| `contact.general.webhooks_discord` | String | `""` | No | Discord webhook URL for general contact messages |
| `contact.general.webhooks_slack` | String | `""` | No | Slack webhook URL for general contact messages |
| `contact.general.webhooks_generic` | String | `""` | No | Generic webhook URL for general contact messages |

### `scheduler.*`: Scheduler

Every task also supports `timeout` (Duration, default `1h`). Its distributed lock lease is twice the configured timeout with a ten-minute minimum. Unknown per-task keys are ignored with one warning.

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `scheduler.geoip_update.enabled` | Boolean | `true` | No | Run the geoip update task |
| `scheduler.geoip_update.schedule` | String | `"0 3 * * 0"` | No | Cron expression or `@every {duration}` |
| `scheduler.geoip_update.retry_on_fail` | Boolean | `true` | No | Retry the geoip update task after a failure |
| `scheduler.geoip_update.retry_delay` | Duration | `1h` | No | Wait before the retry |
| `scheduler.blocklist_update.enabled` | Boolean | `true` | No | Run the blocklist update task |
| `scheduler.blocklist_update.schedule` | String | `"0 4 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.blocklist_update.retry_on_fail` | Boolean | `true` | No | Retry the blocklist update task after a failure |
| `scheduler.blocklist_update.retry_delay` | Duration | `1h` | No | Wait before the retry |
| `scheduler.cve_update.enabled` | Boolean | `true` | No | Run the cve update task |
| `scheduler.cve_update.schedule` | String | `"0 5 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.cve_update.retry_on_fail` | Boolean | `true` | No | Retry the cve update task after a failure |
| `scheduler.cve_update.retry_delay` | Duration | `5m` | No | Wait before the retry |
| `scheduler.log_rotation.enabled` | Boolean | `true` | No | Run the log rotation task |
| `scheduler.log_rotation.schedule` | String | `"0 0 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.session_cleanup.enabled` | Boolean | `true` | No | Run the session cleanup task |
| `scheduler.session_cleanup.schedule` | String | `"@every 15m"` | No | Cron expression or `@every {duration}` |
| `scheduler.token_cleanup.enabled` | Boolean | `true` | No | Run the token cleanup task |
| `scheduler.token_cleanup.schedule` | String | `"@every 15m"` | No | Cron expression or `@every {duration}` |
| `scheduler.cookie_key_rotation.schedule` | String | `"20 3 * * *"` | No | Rotate the cookie signing key when it is at least 90 days old |
| `scheduler.backup_daily.enabled` | Boolean | `true` | No | Run the backup daily task |
| `scheduler.backup_daily.schedule` | String | `"0 2 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.ssl_renewal.enabled` | Boolean | `true` | No | Run the ssl renewal task |
| `scheduler.ssl_renewal.schedule` | String | `"0 3 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.healthcheck_self.enabled` | Boolean | `true` | No | Run the healthcheck self task |
| `scheduler.healthcheck_self.schedule` | String | `"@every 5m"` | No | Cron expression or `@every {duration}` |
| `scheduler.tor_health.enabled` | Boolean | `true` | No | Run the tor health task |
| `scheduler.tor_health.schedule` | String | `"@every 10m"` | No | Cron expression or `@every {duration}` |
| `scheduler.timezone` | String | `America/New_York` | No | Timezone of scheduled tasks |
| `scheduler.catch_up_window` | Duration | `1h` | No | Catch-up window |
| `scheduler.update_check.schedule` | String | `"0 6 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.update_check.enabled` | Boolean | `true` | No | Run the update check task |
| `scheduler.public_ip_refresh.schedule` | String | `"@every 12h"` | No | Cron expression or `@every {duration}` |
| `scheduler.public_ip_refresh.enabled` | Boolean | `true` | No | Run the public ip refresh task |
| `scheduler.keyserver_retry.schedule` | String | `"@every 15m"` | No | Cron expression or `@every {duration}` |
| `scheduler.keyserver_retry.enabled` | Boolean | `true` | No | Run the keyserver retry task |
| `scheduler.backup_hourly.schedule` | String | `"@hourly"` | No | Cron expression or `@every {duration}` |
| `scheduler.backup_hourly.enabled` | Boolean | `false` | No | Run the backup hourly task |
| `scheduler.custom_domain_verification.enabled` | Boolean | `true` | No | Run the custom domain verification task |
| `scheduler.custom_domain_verification.schedule` | String | `"*/15 * * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.custom_domain_verification.description` | String | `"Retry pending domain verifications"` | No | Task description shown on the admin Scheduler page |
| `scheduler.custom_domain_ssl_renewal.enabled` | Boolean | `true` | No | Run the custom domain ssl renewal task |
| `scheduler.custom_domain_ssl_renewal.schedule` | String | `"0 4 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.custom_domain_cleanup.enabled` | Boolean | `true` | No | Run the custom domain cleanup task |
| `scheduler.custom_domain_cleanup.schedule` | String | `"0 5 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.custom_domain_cleanup.description` | String | `"Remove unverified domains after TTL"` | No | Task description shown on the admin Scheduler page |
| `scheduler.database_check.enabled` | Boolean | `true` | No | Run the database check task |
| `scheduler.database_check.schedule` | String | `"@every 1m"` | No | Cron expression or `@every {duration}` |
| `scheduler.disk_check.enabled` | Boolean | `true` | No | Run the disk check task |
| `scheduler.disk_check.schedule` | String | `"@every 5m"` | No | Cron expression or `@every {duration}` |
| `scheduler.security_cleanup.enabled` | Boolean | `true` | No | Run the security cleanup task |
| `scheduler.security_cleanup.schedule` | String | `"30 3 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.ip_block_cleanup.enabled` | Boolean | `true` | No | Run the ip block cleanup task |
| `scheduler.ip_block_cleanup.schedule` | String | `"@every 1m"` | No | Cron expression or `@every {duration}` |
| `scheduler.health_probe.enabled` | Boolean | `true` | No | Run the health probe task |
| `scheduler.health_probe.schedule` | String | `"@every 30s"` | No | Cron expression or `@every {duration}` |
| `scheduler.i2p_health.enabled` | Boolean | `true` | No | Run the i2p health task |
| `scheduler.i2p_health.schedule` | String | `"@every 10m"` | No | Cron expression or `@every {duration}` |
| `scheduler.privacy_request_worker.enabled` | Boolean | `true` | No | Run the privacy request worker task |
| `scheduler.privacy_request_worker.schedule` | String | `"@every 1m"` | No | Cron expression or `@every {duration}` |
| `scheduler.privacy_request_cleanup.enabled` | Boolean | `true` | No | Run the privacy request cleanup task |
| `scheduler.privacy_request_cleanup.schedule` | String | `"45 3 * * *"` | No | Cron expression or `@every {duration}` |
| `scheduler.cluster_heartbeat.enabled` | Boolean | `true` | No | Run the cluster heartbeat task (cluster mode only) |
| `scheduler.cluster_heartbeat.schedule` | String | `"@every 30s"` | No | Cron expression or `@every {duration}` |
| `scheduler.cluster_prune.enabled` | Boolean | `true` | No | Required cluster maintenance task; always enabled in cluster mode |
| `scheduler.cluster_prune.schedule` | String | `"@every 1m"` | No | Required cluster maintenance cadence; cannot be changed |
| `scheduler.saml_cert_rotation.enabled` | Boolean | `true` | No | Run the saml cert rotation task (only with a SAML provider) |
| `scheduler.saml_cert_rotation.schedule` | String | `"30 3 * * *"` | No | Cron expression or `@every {duration}` |

### `maintenance.*`: Maintenance

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `maintenance.self_healing.retry_interval` | Duration | `30s` | No | Time between recovery attempts |
| `maintenance.self_healing.max_attempts` | Integer | `0` | No | Attempts before giving up; 0 = unlimited |
| `maintenance.cleanup.disk_threshold` | Integer | `90` | No | Start cleanup above this used-disk percent |
| `maintenance.cleanup.log_retention_days` | Integer | `7` | No | Days of logs kept by cleanup |
| `maintenance.notify.on_enter` | Boolean | `true` | No | Notify when maintenance mode starts |
| `maintenance.notify.on_exit` | Boolean | `true` | No | Notify when maintenance mode ends |

### `backup.*`: Backup

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `backup.dir` | Map | `{backup_dir}` | Yes | Backup directory (`--backup`, then `BACKUP_DIR`, then this key) |
| `backup.encryption.enabled` | Boolean | `true` | No | `true` exactly when a backup password is set (derived, read-only) |
| `backup.retention.max_backups` | Integer | `1` | No | Most backups kept (1-365) |
| `backup.retention.keep_weekly` | Integer | `0` | No | Weekly backups kept (0-52) |
| `backup.retention.keep_monthly` | Integer | `0` | No | Monthly backups kept (0-12) |
| `backup.retention.keep_yearly` | Integer | `0` | No | Yearly backups kept (0-10) |
| `backup.retention.max_total_size` | String | `"10%"` | No | Hard cap on the total size of all backups |
| `backup.encryption.password` | String (secret) | `""` | No | Backup encryption password (secret); setting it turns encryption on |

### `cli.*`: CLI distribution

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `cli.binary_download.dir` | Map | `{data_dir}/cli` | No | Directory holding the release files the server distributes (a directory: a change needs a restart) |
| `cli.binary_download.require_auth` | Boolean | `false` | No | `true`: the CLI binary download needs an `Authorization: Bearer` token; `false`: it is public |

### `update.*`: Updates

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `update.branch` | String | `stable` | No | Release channel |
| `update.auto_install` | Boolean | `false` | No | Install updates the update check finds (false: notify only) |
| `update.defer_days` | Integer | `0` | No | Adopt a release only after it is this many days old (0-365) |
| `update.cli_min_version` | String | `""` | No | Lowest CLI version the server accepts; empty = no minimum |
| `update.agent_min_version` | String | `""` | No | Lowest agent version the server accepts; empty = no minimum |

### `tor.*`: Tor

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `tor.enabled` | Boolean | `true` | No | Truthy or falsy: start the hidden service when the `tor` binary exists; false never starts Tor |
| `tor.contact_email` | String | `""` | No | E-mail shown on Tor responses; empty = none |
| `tor.binary` | String | `""` | No | Path to Tor binary (auto-detected if empty) Leave empty for auto-detection (recommended) |
| `tor.expose` | Boolean | `false` | No | Publish the `.onion` address in `/api/autodiscover` |
| `tor.use_network` | Boolean | `false` | No | Send outbound requests through Tor |
| `tor.allow_user_preference` | Boolean | `true` | No | Allow users to set their own Tor network preference |

### `i2p.*`: I2P

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `i2p.enabled` | Boolean | `false` | No | Truthy or falsy; the default is true in an application container and false elsewhere |
| `i2p.expose` | Boolean | `false` | No | Publish the `.b32.i2p` address in `/api/autodiscover` |
| `i2p.binary` | String | `""` | No | Path of `i2pd`; empty = detect |
| `i2p.sam_address` | String | `""` | No | External SAM bridge `host:port`, used only when no `i2pd` binary exists |

### `geoip.*`: GeoIP

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `geoip.deny_countries` | List | `[]` | No | Block these ISO country codes |
| `geoip.allow_countries` | List | `[]` | No | Allow only these ISO country codes (wins over deny) |
| `geoip.unknown_behavior` | String | `allow` | No | Keep these unrestricted even when an allowlist is set unless overridden |
| `geoip.tor_behavior` | String | `allow` | No | `allow` or `block` Tor exit nodes |
| `geoip.content_restrictions` | Map | `{}` | No | Map of ISO country code to restricted content IDs |
| `geoip.presets` | Map | `{}` | No | Named country lists reused in allow and deny |

### `privacy.*`: Privacy

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `privacy.data.sold` | Boolean | `false` | No | Declare that user data is sold (true selects the sale notice) |
| `privacy.data.stored_on_server` | Boolean | `true` | No | Where is user data stored? All data on this server (not third-party cloud) |
| `privacy.data.sharing` | List | `- condition: "analytics" when: "Tra...` | No | When data MAY be shared with third parties |
| `privacy.retention.period` | String | `"Account data is retained while you...` | No | How long user data is kept (shown on privacy page) |
| `privacy.retention.export_available` | Boolean | `true` | No | Can users export their data? |
| `privacy.retention.deletion_available` | Boolean | `true` | No | Can users delete their account? |
| `privacy.consent.show_until_acknowledged` | Boolean | `true` | No | Show the banner until the visitor acts |
| `privacy.consent.message` | String | `"In accordance with the EU GDPR law...` | No | Non-essential cookies and tracking are OPT-IN |
| `privacy.consent.message_if_sold` | String | `"In accordance with the EU GDPR law...` | No | Banner message when `privacy.data.sold` is `true` (dynamic) |
| `privacy.consent.policy_text` | String | `"Privacy Policy"` | No | Privacy policy link |
| `privacy.consent.policy_url` | String | `"/server/privacy"` | No | Privacy policy URL |
| `privacy.consent.policy_version` | String | `"1"` | No | Policy version recorded with every consent event |
| `privacy.consent.buttons_decline` | String | `"Decline"` | No | Decline button text |
| `privacy.consent.buttons_accept` | String | `"I Agree"` | No | Accept button text |
| `privacy.consent.show_preferences` | Boolean | `true` | No | Show "Manage Preferences" link for granular control |
| `privacy.consent.preferences_text` | String | `"Manage Preferences"` | No | Preferences link text |
| `privacy.cookies.preferences_enabled` | Boolean | `true` | No | Offer the preferences cookie category |
| `privacy.cookies.analytics_enabled` | Boolean | `true` | No | Offer the analytics cookie category |
| `privacy.third_party.services` | List | `[]` | No | Third-party services declared to visitors (list) |

### `compliance.*`: Compliance

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `compliance.gdpr` | Boolean | `false` | No | All disabled by default - enable individually |
| `compliance.ccpa` | Boolean | `false` | No | Declare CCPA compliance |
| `compliance.hipaa` | Boolean | `false` | No | Declare HIPAA compliance |
| `compliance.soc2` | Boolean | `false` | No | Declare SOC2 compliance |
| `compliance.pci_dss` | Boolean | `false` | No | Declare PCI_DSS compliance |
| `compliance.iso27001` | Boolean | `false` | No | Declare ISO27001 compliance |
| `compliance.fedramp` | Boolean | `false` | No | Declare FEDRAMP compliance |
| `compliance.lgpd` | Boolean | `false` | No | Declare LGPD compliance |
| `compliance.pipeda` | Boolean | `false` | No | Declare PIPEDA compliance |
| `compliance.appi` | Boolean | `false` | No | Declare APPI compliance |
| `compliance.pdpa` | Boolean | `false` | No | Declare PDPA compliance |

### `tracking.*`: Tracking

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `tracking.type` | String | `""` | No | `google`, `matomo`, `piwik`, `owa`, `fathom`, `plausible`, `umami`, `simple`, `cloudflare` or `none` |
| `tracking.id` | String | `""` | No | Tracking/Site ID (format depends on type) |
| `tracking.url` | String | `""` | No | Self-hosted analytics URL (required for matomo, piwik, owa, umami) |

### `third_party.*`: Third-party services

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `third_party.maps.enabled` | Boolean | `false` | No | The project's source sets the default |
| `third_party.maps.provider` | String | `openstreetmap` | No | openstreetmap or custom |
| `third_party.maps.tile_url` | String | `"https://tile.openstreetmap.org/{z}...` | No | Map tile URL template |
| `third_party.maps.attribution` | String | `"© OpenStreetMap contributors"` | No | Map attribution text |
| `third_party.maps.proxy` | Boolean | `false` | No | `true`: the server fetches the tiles and no browser contacts the provider (required for Tor and I2P visitors) |
| `third_party.maps.geocoder_url` | String | `"https://nominatim.openstreetmap.org"` | No | Geocoder URL |

### `branding.*`: Branding

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `branding.title` | String | `"{project_name}"` | No | Display name (e.g., "Jokes API") |
| `branding.tagline` | String | `""` | No | Short slogan: one string, or a map of language tag to string |
| `branding.description` | String | `""` | No | Longer description for SEO/about |
| `branding.favicon` | String | `""` | No | https URL, data |
| `branding.logo` | String | `""` | No | https URL, data |
| `branding.content.{name}.format` | String | `md` | No | `md` (default), `html` or `txt`; `header` and `footer` are `html` only. `{name}` is `header`, `about`, `privacy`, `terms` or `footer` ("Page Content") |
| `branding.content.{name}.body` | String | `(empty)` | No | One string for every language, or a map from language code to string with an optional `default` key (`{ default: ..., fr: ... }`); empty or absent means no entry: the built-in content alone |

### `seo.*`: SEO

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `seo.keywords` | List | `[]` | No | Meta keywords (list) |
| `seo.author` | String | `""` | No | Author/organization name |
| `seo.og_image` | String | `""` | No | OpenGraph image URL for social sharing |
| `seo.twitter_handle` | String | `""` | No | Twitter @handle for cards |
| `seo.title_separator` | String | `" - "` | No | Separator between the title and the tagline in <title> |
| `seo.meta_tags` | Map | `{}` | No | Extra <meta name="..." content="..."> tags |
| `seo.canonical` | String | `""` | No | Absolute https URL that replaces the request origin in canonical and og:url links |
| `seo.noindex` | Boolean | `false` | No | true = every page is marked noindex,nofollow (a private instance) |
| `seo.opengraph.enabled` | Boolean | `true` | No | false = no og:* tags |
| `seo.opengraph.type` | String | `website` | No | og:type |
| `seo.opengraph.site_name` | String | `""` | No | og:site_name |
| `seo.twitter.enabled` | Boolean | `true` | No | false = no twitter:* tags |
| `seo.twitter.card` | String | `summary_large_image` | No | summary or summary_large_image |
| `seo.twitter.creator` | String | `""` | No | @handle of the content creator |
| `seo.verification.google` | String | `""` | No | Google Search Console verification code |
| `seo.verification.bing` | String | `""` | No | Bing Webmaster Tools |
| `seo.verification.yandex` | String | `""` | No | Yandex Webmaster |
| `seo.verification.baidu` | String | `""` | No | Baidu Webmaster |
| `seo.verification.pinterest` | String | `""` | No | Pinterest verification |
| `seo.verification.facebook` | String | `""` | No | Facebook domain verification |
| `seo.verification.custom` | List | `[]` | No | Custom meta tags (see below) |
| `seo.sitemap.max_urls` | Integer | `50000` | No | Sitemap protocol limit |
| `seo.sitemap.include_images` | Boolean | `false` | No | Add <image:image> entries for each page's images (see "Sitemap images") |
| `seo.feed.max_items` | Integer | `50` | No | Entries per feed |
| `seo.feed.title` | String | `""` | No | Channel/feed title |

### `page.*`: Pages

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `page.contact.enabled` | Boolean | `true` | No | Enable the report form (security, abuse, DMCA, privacy) |
| `page.contact.captcha` | String | `simple` | No | Captcha type: `simple`, `recaptcha` or `hcaptcha` |
| `page.contact.captcha_site_key` | String | `""` | No | Provider keys, required only for recaptcha and hcaptcha (ignored for simple) |
| `page.contact.captcha_secret_key` | String (secret) | `""` | No | Captcha secret (secret) |
| `page.contact.success_message` | String | `"Thank you for your message. We'll ...` | No | Success message after form submission |
| `page.help.content` | String | `""` | No | Help page content (markdown supported) Project-specific - must be defined per application |
| `page.help.mcp` | String | `""` | No | MCP help section (#project), appended after the base MCP help sections |

### `i18n.*`: Languages

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `i18n.default_language` | String | `en` | No | Language used when the visitor has no preference |
| `i18n.available_languages` | String | `[en, es, fr, de, it, ar]` | No | Languages offered in the language picker (enabled languages); the shown default is the required minimum, and every extra locale the project embeds and registers is added to it |

### `features.*`: Feature settings

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `features.custom_domains.max_domains_per_user` | Integer | `5` | No | Domains per user (0 = unlimited) |
| `features.custom_domains.max_domains_per_org` | Integer | `20` | No | Domains per organization (0 = unlimited) |
| `features.custom_domains.require_ssl` | Boolean | `true` | No | Require TLS on every custom domain |
| `features.custom_domains.allow_apex` | Boolean | `true` | No | Allow apex domains |
| `features.custom_domains.allow_subdomain` | Boolean | `true` | No | Allow subdomains |
| `features.custom_domains.allow_wildcard` | Boolean | `false` | No | Allow wildcard domains |
| `features.custom_domains.verification_ttl` | Duration | `24h` | No | Verification token lifetime |
| `features.custom_domains.reserved` | List | `- "localhost" - "*.local" - "*.test...` | No | Domains that cannot be used (list) |
| `features.custom_domains.blocked_patterns` | List | `- ".*\\.(gov\\|mil\\|edu)$"` | No | Domain regexes that cannot be used (list) |

### `debug.*`: Debug

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `debug.pprof` | Boolean | `true` | No | Serve pprof under `/debug/pprof/` in debug mode |
| `debug.log_queries` | Boolean | `true` | No | Log SQL queries in debug mode |
| `debug.log_cache` | Boolean | `true` | No | Log cache operations in debug mode |
| `debug.log_bodies` | Boolean | `false` | No | Log request and response bodies in debug mode |
| `debug.max_body_log_size` | Size | `10KB` | No | Largest body logged |
| `debug.block_profile_rate` | Integer | `1` | No | Block profile rate (0 = off) |
| `debug.mutex_profile_fraction` | Integer | `1` | No | Mutex profile fraction (0 = off) |
| `debug.runtime_endpoints` | Boolean | `true` | No | Serve runtime endpoints in debug mode |

`debug` is a top-level section of `server.yml`, not nested under `server`; each debug key uses the `debug.{key}` path.

### `healthz.*`: Health

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `healthz.root.enabled` | Boolean | `false` | No | Also mount `/healthz` on the same handler as `/server/healthz` |

### `cluster.*`: Cluster

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `cluster.prune_after` | Duration | `1h` | No | Shared by all cluster nodes; the primary removes members with no heartbeat after this duration (minutes, hours or days; bare numbers mean hours; minimum `1m`; `0` disables automatic removal) |

### `weather.*`: Weather service settings

The Weather settings page persists these project-specific keys in `server.yml`; changes apply without restart. Integer duration values use the units shown.

| Dotted key | Type | Default | Restart | Meaning |
|---|---|---|:---:|---|
| `weather.sources.openmeteo.enabled` | Boolean | `true` | No | Enable the Open-Meteo source. |
| `weather.sources.openmeteo.base_url` | String | `https://api.open-meteo.com` | No | Open-Meteo API base URL. |
| `weather.sources.openmeteo.timeout` | Integer | `30` | No | Open-Meteo timeout in seconds; non-negative. |
| `weather.sources.openmeteo.retry_attempts` | Integer | `3` | No | Open-Meteo retry attempts; non-negative. |
| `weather.sources.usgs_earthquake.enabled` | Boolean | `false` | No | Enable USGS earthquake data. |
| `weather.sources.nhc_hurricane.enabled` | Boolean | `false` | No | Enable NOAA NHC hurricane data. |
| `weather.cache.enabled` | Boolean | `true` | No | Enable the weather response cache. |
| `weather.cache.ttl` | Integer | `900` | No | Weather cache lifetime in seconds; non-negative. |
| `weather.cache.max_size` | Integer | `100` | No | Maximum cache size in MB; non-negative. |
| `weather.features.forecast` | Boolean | `true` | No | Enable forecast responses. |
| `weather.features.current_weather` | Boolean | `true` | No | Enable current-weather responses. |
| `weather.features.historical_data` | Boolean | `false` | No | Enable historical weather responses. |
| `weather.alerts.enabled` | Boolean | `true` | No | Enable severe-weather alerts. |
| `weather.alerts.check_interval` | Integer | `15` | No | Alert refresh interval in minutes; non-negative. |
| `weather.alerts.severity_threshold` | String | `moderate` | No | Minimum severity: `minor`, `moderate`, `severe`, or `extreme`. |
| `weather.api.rate_limit` | Integer | `60` | No | Weather API requests per minute; non-negative. |
| `weather.api.max_forecast_days` | Integer | `16` | No | Maximum forecast horizon in days; non-negative. |
| `weather.api.max_historical_days` | Integer | `365` | No | Maximum history horizon in days; non-negative. |

### `oidc` provider entry fields

These fields belong to entries in `auth.oidc.providers[]`. Family switches and provider lists are in the base `auth.*` table. Entries merge by `name`; secrets are stored in `secrets.yml`. “Provider-specific” means there is no global default.

| Provider field | Type | Default/example | Restart | Meaning |
|---|---|---|:---:|---|
| `auth.oidc.providers[].name` | String | `Provider-specific` | No | Stable provider identifier used for merging. |
| `auth.oidc.providers[].display_name` | String | `Provider-specific` | No | Name shown on the sign-in option. |
| `auth.oidc.providers[].enabled` | Boolean | `true` | No | Enable when the family switch is enabled. |
| `auth.oidc.providers[].issuer` | String | `Provider-specific` | No | OIDC issuer URL. |
| `auth.oidc.providers[].client_id` | String | `Provider-specific` | No | OIDC client identifier. |
| `auth.oidc.providers[].client_secret` | String (secret) | `Provider-specific` | No | OIDC client secret; stored in secrets.yml. |
| `auth.oidc.providers[].scopes` | List | `Provider-specific` | No | Provider scopes setting. |
| `auth.oidc.providers[].auto_register` | Boolean | `false` | No | Allow verified external identities to create accounts automatically. |
| `auth.oidc.providers[].claims_mapping.username` | String | `Provider-specific` | No | Maps the external username attribute to the local account. |
| `auth.oidc.providers[].claims_mapping.email` | String | `Provider-specific` | No | Maps the external email attribute to the local account. |
| `auth.oidc.providers[].claims_mapping.name` | String | `Provider-specific` | No | Maps the external name attribute to the local account. |
| `auth.oidc.providers[].claims_mapping.groups` | String | `Provider-specific` | No | Maps the external groups attribute to the local account. |
| `auth.oidc.providers[].username_resolution.mode` | String/Boolean | `prompt_on_first_login` | No | First-login name policy: prompt_on_first_login or reject_if_conflict. |
| `auth.oidc.providers[].username_resolution.allow_custom_on_first_login` | Boolean | `true` | No | Allow users to choose a username at first login. |
| `auth.oidc.providers[].admin_groups` | List | `Provider-specific` | No | External groups granted Server Admin access. |
| `auth.oidc.providers[].role_mapping.admin` | List | `Provider-specific` | No | External groups assigned the admin role. |
| `auth.oidc.providers[].role_mapping.moderator` | List | `Provider-specific` | No | External groups assigned the moderator role. |
| `auth.oidc.providers[].role_mapping.user` | List | `Provider-specific` | No | External groups assigned the user role. |
| `auth.oidc.providers[].pkce` | Boolean | `true` | No | Provider pkce setting. |
| `auth.oidc.providers[].use_state` | Boolean | `true` | No | Provider use state setting. |
| `auth.oidc.providers[].use_nonce` | Boolean | `true` | No | Provider use nonce setting. |
| `auth.oidc.providers[].discovery_cache_ttl` | String | `1h` | No | Provider discovery cache ttl setting. |
| `auth.oidc.providers[].clock_skew` | String | `2m` | No | Provider clock skew setting. |
| `auth.oidc.providers[].token_refresh_interval` | String | `15m` | No | Provider token refresh interval setting. |
| `auth.oidc.providers[].rp_initiated_logout` | Boolean | `true` | No | Provider rp initiated logout setting. |
| `auth.oidc.providers[].backchannel_logout` | Boolean | `false` | No | Provider backchannel logout setting. |
| `auth.oidc.providers[].revoke_sessions_on_delete` | Boolean | `true` | No | Provider revoke sessions on delete setting. |

### `ldap` provider entry fields

These fields belong to entries in `auth.ldap.providers[]`. Family switches and provider lists are in the base `auth.*` table. Entries merge by `name`; secrets are stored in `secrets.yml`. “Provider-specific” means there is no global default.

| Provider field | Type | Default/example | Restart | Meaning |
|---|---|---|:---:|---|
| `auth.ldap.providers[].name` | String | `Provider-specific` | No | Stable provider identifier used for merging. |
| `auth.ldap.providers[].display_name` | String | `Provider-specific` | No | Name shown on the sign-in option. |
| `auth.ldap.providers[].enabled` | Boolean | `true` | No | Enable when the family switch is enabled. |
| `auth.ldap.providers[].server` | String | `Provider-specific` | No | LDAP server URL. |
| `auth.ldap.providers[].bind_dn` | String | `Provider-specific` | No | LDAP service-account DN. |
| `auth.ldap.providers[].bind_password` | String (secret) | `Provider-specific` | No | LDAP service-account password; stored in secrets.yml. |
| `auth.ldap.providers[].base_dn` | String | `Provider-specific` | No | LDAP search base. |
| `auth.ldap.providers[].user_filter` | String | `Provider-specific` | No | LDAP search filter; `{username}` is substituted. |
| `auth.ldap.providers[].auto_register` | Boolean | `false` | No | Allow verified external identities to create accounts automatically. |
| `auth.ldap.providers[].attributes.username` | String | `Provider-specific` | No | Maps the external username attribute to the local account. |
| `auth.ldap.providers[].attributes.email` | String | `Provider-specific` | No | Maps the external email attribute to the local account. |
| `auth.ldap.providers[].attributes.name` | String | `Provider-specific` | No | Maps the external name attribute to the local account. |
| `auth.ldap.providers[].attributes.groups` | String | `Provider-specific` | No | Maps the external groups attribute to the local account. |
| `auth.ldap.providers[].attributes.unique_id` | String | `Provider-specific` | No | Maps the external unique_id attribute to the local account. |
| `auth.ldap.providers[].username_resolution.mode` | String/Boolean | `prompt_on_first_login` | No | First-login name policy: prompt_on_first_login or reject_if_conflict. |
| `auth.ldap.providers[].username_resolution.allow_custom_on_first_login` | Boolean | `true` | No | Allow users to choose a username at first login. |
| `auth.ldap.providers[].admin_groups` | List | `Provider-specific` | No | External groups granted Server Admin access. |
| `auth.ldap.providers[].role_mapping.admin` | List | `Provider-specific` | No | External groups assigned the admin role. |
| `auth.ldap.providers[].role_mapping.moderator` | List | `Provider-specific` | No | External groups assigned the moderator role. |
| `auth.ldap.providers[].role_mapping.user` | List | `Provider-specific` | No | External groups assigned the user role. |
| `auth.ldap.providers[].tls_mode` | String | `starttls` | No | LDAP transport security mode. |
| `auth.ldap.providers[].tls_verify` | Boolean | `true` | No | Provider tls verify setting. |
| `auth.ldap.providers[].connect_timeout` | String | `5s` | No | Provider connect timeout setting. |
| `auth.ldap.providers[].request_timeout` | String | `10s` | No | Provider request timeout setting. |
| `auth.ldap.providers[].pool.max_conns` | Integer | `10` | No | Provider max conns setting. |
| `auth.ldap.providers[].pool.max_idle` | Integer | `5` | No | Provider max idle setting. |
| `auth.ldap.providers[].pool.reconnect` | Boolean | `true` | No | Provider reconnect setting. |
| `auth.ldap.providers[].failover_servers` | List | `Provider-specific` | No | Provider failover servers setting. |
| `auth.ldap.providers[].follow_referrals` | Boolean | `false` | No | Provider follow referrals setting. |
| `auth.ldap.providers[].page_size` | Integer | `500` | No | Provider page size setting. |
| `auth.ldap.providers[].nested_groups` | Boolean | `false` | No | Provider nested groups setting. |
| `auth.ldap.providers[].bind_failure_backoff` | String | `30s` | No | Provider bind failure backoff setting. |

### `saml` provider entry fields

These fields belong to entries in `auth.saml.providers[]`. Family switches and provider lists are in the base `auth.*` table. Entries merge by `name`; secrets are stored in `secrets.yml`. “Provider-specific” means there is no global default.

| Provider field | Type | Default/example | Restart | Meaning |
|---|---|---|:---:|---|
| `auth.saml.providers[].name` | String | `Provider-specific` | No | Stable provider identifier used for merging. |
| `auth.saml.providers[].display_name` | String | `Provider-specific` | No | Name shown on the sign-in option. |
| `auth.saml.providers[].enabled` | Boolean | `true` | No | Enable when the family switch is enabled. |
| `auth.saml.providers[].idp_metadata_url` | String | `Provider-specific` | No | SAML IdP metadata URL. |
| `auth.saml.providers[].idp_metadata_xml` | String | `Provider-specific` | No | Inline SAML IdP metadata. |
| `auth.saml.providers[].sp_entity_id` | String | `Provider-specific` | No | SAML SP entity identifier. |
| `auth.saml.providers[].acs_url` | String | `Provider-specific` | No | SAML assertion consumer service URL. |
| `auth.saml.providers[].sign_requests` | Boolean | `true` | No | Provider sign requests setting. |
| `auth.saml.providers[].clock_skew` | String | `2m` | No | Provider clock skew setting. |
| `auth.saml.providers[].auto_register` | Boolean | `false` | No | Allow verified external identities to create accounts automatically. |
| `auth.saml.providers[].attribute_mapping.username` | String | `Provider-specific` | No | Maps the external username attribute to the local account. |
| `auth.saml.providers[].attribute_mapping.email` | String | `Provider-specific` | No | Maps the external email attribute to the local account. |
| `auth.saml.providers[].attribute_mapping.name` | String | `Provider-specific` | No | Maps the external name attribute to the local account. |
| `auth.saml.providers[].attribute_mapping.groups` | String | `Provider-specific` | No | Maps the external groups attribute to the local account. |
| `auth.saml.providers[].attribute_mapping.external_id` | String | `Provider-specific` | No | Maps the external external_id attribute to the local account. |
| `auth.saml.providers[].username_resolution.mode` | String/Boolean | `prompt_on_first_login` | No | First-login name policy: prompt_on_first_login or reject_if_conflict. |
| `auth.saml.providers[].username_resolution.allow_custom_on_first_login` | Boolean | `true` | No | Allow users to choose a username at first login. |
| `auth.saml.providers[].admin_groups` | List | `Provider-specific` | No | External groups granted Server Admin access. |
| `auth.saml.providers[].role_mapping.admin` | List | `Provider-specific` | No | External groups assigned the admin role. |
| `auth.saml.providers[].role_mapping.moderator` | List | `Provider-specific` | No | External groups assigned the moderator role. |
| `auth.saml.providers[].role_mapping.user` | List | `Provider-specific` | No | External groups assigned the user role. |
| `auth.saml.providers[].nameid_format` | String | `Provider-specific` | No | Provider nameid format setting. |
| `auth.saml.providers[].auto_generate_cert` | Boolean | `true` | No | Generate and manage a self-signed SAML SP key pair. |
| `auth.saml.providers[].sp_cert_path` | String | `Provider-specific` | No | Provider sp cert path setting. |
| `auth.saml.providers[].sp_key_path` | String | `Provider-specific` | No | Provider sp key path setting. |
| `auth.saml.providers[].cert_expiry_days` | Integer | `3650` | No | Provider cert expiry days setting. |
| `auth.saml.providers[].slo_enabled` | Boolean | `true` | No | Provider slo enabled setting. |
| `auth.saml.providers[].idp_slo_url` | String | `Provider-specific` | No | Provider idp slo url setting. |
| `auth.saml.providers[].allow_idp_initiated` | Boolean | `false` | No | Accept unsolicited IdP-initiated SAML login. |
| `auth.saml.providers[].sp_private_key_pem` | String (secret) | `Provider-specific` | No | SAML SP private key; encrypted in secrets.yml. |
| `auth.saml.providers[].sp_certificate_pem` | String | `Provider-specific` | No | SAML SP certificate. |
| `auth.saml.providers[].sp_private_key_pem_next` | String (secret) | `Provider-specific` | No | Staged SAML SP private key; encrypted in secrets.yml. |

### Well-known entries and health aliases

The project exposes `/.well-known/acme-challenge/{token}`, `/.well-known/change-password`, `/.well-known/llms.txt`, and `/.well-known/security.txt`; these entries have no per-entry configuration keys. `healthz.root.enabled` controls the optional `/healthz` alias; `/server/healthz` remains available.
## Additional configuration guidance


### Server

```yaml
server:
  mode: production
  address: 0.0.0.0
  # Port is chosen on first run from the configured/default range
  port: 64580
output:
  color: auto
```

Terminal output preferences are read from `server.yml` or a drop-in. `output.color`
defaults to `auto`; `output.emoji` is automatic when unset. The matching
`WTHR_OUTPUT_COLOR` and `WTHR_OUTPUT_EMOJI` variables apply at startup. A
non-empty `NO_COLOR` disables ANSI color and emoji with no override. Non-TTY
stdout also disables both. `TERM=dumb` disables configured color and all emoji;
`--color=on` restores ANSI color only when `NO_COLOR` is unset and stdout is a
TTY. Bold, underline, and italic text may remain under `NO_COLOR`.

### Request limits

The `limit.*` settings apply to the HTTP server and reload without a restart.
`max_active_requests` counts executing handlers; when full, new requests receive
`503 Service Unavailable` with `Retry-After: 1` and are not queued.

```yaml
limit:
  max_body_size: 10MB
  # Omit this key to use max(32, min(4096, logical CPUs × 64)).
  max_active_requests: 128
  read_timeout: 30s
  write_timeout: 30s
  idle_timeout: 120s
```

`max_active_requests` accepts integers from 1 through 65,536. An omitted value
uses the CPU-scaled default without a warning; a malformed or out-of-range
override uses that default and emits one warning. The other values are size or
duration settings and follow the normal invalid-value fallback rules.

### Database

SQLite is the single-instance default and uses `{data_dir}/db/server.db` plus
`{data_dir}/db/users.db`. Cluster Mode uses one shared PostgreSQL, MySQL/MariaDB,
or Microsoft SQL Server database. Configure it with a URL or individual fields:

```yaml
db:
  driver: postgres
  url: postgres://database:5432/wthr?sslmode=require
```

For Microsoft SQL Server, use the `sqlserver://` scheme and set the database name in the query:

```yaml
db:
  driver: mssql
  url: sqlserver://{user}:{password}@database:1433?database=wthr&encrypt=true
```

libSQL/Turso is supported as a remote database for a **single instance only**.
It does not use embedded or local libSQL mode and cannot be shared by a cluster
or used as a Mixed Mode primary. Set the URL on `db.url` and the
authentication token on `db.token` in `secrets.yml`:

```yaml
db:
  driver: libsql
  url: libsql://your-db-name.turso.io
  # Stored in secrets.yml, not server.yml.
  token: ${TURSO_AUTH_TOKEN}
```

`https://` is also accepted for a TLS-protected sqld endpoint. Plain `http://`
is accepted only when the host resolves entirely to loopback or private
addresses. Never put `authToken`, `auth_token`, or `jwt` in the URL query; an
older URL containing one is moved to `db.token` and removed from
the saved URL. A `tls` query parameter is rejected. The `ssl_ca` setting does
not configure libSQL TLS; install a private CA in the host system trust store.

`DATABASE_URL` seeds the URL on first run. A saved URL takes precedence over
the separate `host`, `port`, `name`, `username`, `password`, and `sslmode`
fields for SQL databases. libSQL authentication is always supplied separately
through `db.token` in `secrets.yml`.

Alternatively, set `DB_TYPE` with the separate `DB_HOST`, `DB_PORT`,
`DB_NAME`, `DB_USER`, `DB_PASSWORD`, and `DB_TOKEN` values on first run. A
SQLite `DB_HOST` is a `file:` URL or absolute file path. A host name or Unix
socket requires `DB_TYPE`; PostgreSQL and MySQL/MariaDB sockets use the
documented `unix:///...` form. A libSQL `DB_HOST` is stored as a host and
connected using `libsql://`. `DB_PASSWORD` and `DB_TOKEN` are stored in
`secrets.yml`. `DB_TYPE` accepts the aliases listed in the Connection Strings
reference; it takes precedence over deprecated `DATABASE_DRIVER`.

`CACHE_URL` is also read only on first run. Without it, `CACHE_HOST` seeds a
Valkey connection by default; set `CACHE_TYPE=redis` for Redis. `CACHE_HOST`
may be `unix:///...`, in which case `CACHE_PORT` is unused. The accepted URL
forms include `redis://`, `rediss://`, `valkey://`, `valkeys://`, and Unix
socket `unix://`; URL credentials and `CACHE_PASSWORD` are stored in
`secrets.yml`. With no cache environment variables, the built-in memory cache
remains selected.

When the primary is remote, the local SQLite mirror is always enabled. Its
configuration is under `db.cache`:

```yaml
db:
  cache:
    path: /var/lib/wthr/db/cache.db
    sync_interval: 30s
    max_age: 1h
```

The default mirror path is `{data_dir}/db/cache.db`; the mirror file is mode
`0600` and its directory is mode `0700`. Healthy background reconciliation
applies changed rows and remote deletions. Tables without `updated_at` are
refreshed in full. If the remote becomes unavailable, reads and writes use the
mirror and writes are journaled for ordered replay. When the remote returns,
the journal is replayed before the full table sync; mutating requests receive
`503 MAINTENANCE`, `Retry-After: 5`, and `details.reason: database_sync` while
that full sync runs. `/server/healthz` reports mirror state and pending writes.

Shared cluster settings are stored in `srv_config`/`srv_config_meta` and
written to each node's generated `server.d/cluster.yml`. Nodes poll shared
changes every five seconds. Local edits of shared values in `server.yml` or a
hand-written drop-in are shadowed by the generated cluster file. Uploaded
files in `assets/` are mirrored as validated, size-limited `assets.*` entries
with deletion tombstones; remotely fetched image caches stay local. `server.yml`
and connection TLS files remain node-local. Cluster secrets are synchronized
encrypted through `srv_secrets`; the encryption key travels in the authenticated
join payload. Remote SQL databases use `srv_` and `usr_` prefixes; SQLite
retains the split local database files. The topology comes from the primary
database: local SQLite is single-instance, and a shared remote SQL primary
selects cluster mode. There is no `cluster.enabled` setting.

Open **Nodes → Settings** to set this node's `cluster.node_id`,
`cluster.display_name`, and `cluster.public_url` in its node-local
`server.yml`. The node ID defaults to the normalized hostname label or a random
`node-` identifier; it becomes immutable after joining. The cluster ID is
created in the shared database and is not a node setting. The display name
defaults to the hostname. The public URL defaults to `https://{fqdn}` and is
validated against this node's healthy `/server/healthz` endpoint. Identity
changes apply before the next heartbeat without a restart. The node list and
detail pages are under `/server/{admin_path}/nodes`.

The first node enters cluster mode from the admin **Nodes → Add Node** wizard. It supplies a
shared PostgreSQL, MySQL/MariaDB, or Microsoft SQL Server URL and Valkey/Redis URL; the wizard tests the cache, migrates local
database data, and creates the first one-time join token. Restart that first node to activate the
saved shared connections. Automated joining uses `CLUSTER_API_KEY` and
`CLUSTER_API_SERVER` until the node has joined; otherwise use the one-time join
token from the primary. The endpoint requires HTTPS except for loopback and
private addresses or a single-label container service name. Bootstrap
credentials and connection TLS files are authenticated-encrypted with the token; the node then
replaces the supplied shared secrets and writes private TLS files before opening databases.
Environment connection values do not override the cluster values received by a joiner.

Mixed Mode adds node-local database replicas to a Cluster node while the shared PostgreSQL,
MySQL/MariaDB, or Microsoft SQL Server database remains the only application source of truth. Each replica entry needs a unique
name, driver, and connection URL; supported destinations are SQLite, PostgreSQL, MySQL, MariaDB,
and Microsoft SQL Server (`mssql`). Replicas are initialized with the standard server and users
schemas. A consistent initial snapshot seeds each replica, then database triggers capture changes
in a durable outbox which publishes to Valkey/Redis streams. Valkey/Redis is required when replicas
are configured. Consumers retry transient failures and apply only schema-whitelisted changes;
replicas recover missed events from their persisted stream positions. `db.sync.enabled`
defaults to `false`; set it to `true` to start synchronization. The interval defaults to `5s`.
Each replica's `sync` setting can disable synchronization for a manual copy; `read_only: true`
means application code does not write to that replica, while the synchronizer still requires write
access. A replica is never promoted automatically. All nodes must run the same application schema
version.

To leave, use **Nodes → Remove This Node** on the node being removed, or its authenticated
`POST /api/{api_version}/server/{admin_path}/nodes/leave` endpoint. This removes only that node's
membership, clears its remote database/cache and cluster encryption settings, archives any
pre-existing local SQLite files under `removed-nodes/`, and makes the active service refuse
requests until the node enrolls again. Remove the node from its own page while the service is
running, then stop the service. An offline node cannot be removed by another node; it remains
listed until it returns and removes itself or the cluster is rebuilt. On the next standalone
startup, fresh local databases are created; the archived files remain available for forensic
review. Other nodes and their shared database are left intact. After removing a compromised node,
use another live node to rotate `installation_secret` and `security.encryption_key` with
`--maintenance secret rotate {name}`, change the admin password (which rotates `csrf_token_secret`),
and rotate the project PGP keypair from the security page. `cookie_signing_key` rotates on its
90-day schedule.

### Weather Data

```yaml
weather:
  cache_ttl: 15m

severe_weather:
  poll_interval: 5m

earthquakes:
  min_magnitude: 2.5

hurricanes:
  update_interval: 15m
```

### GeoIP

```yaml
geoip:
  deny_countries: []
  allow_countries: []
  unknown_behavior: allow
  tor_behavior: allow
  content_restrictions: {}
  presets: {}
```

These controls use their documented configuration keys in the file that
currently supplies each key and are also available at
`/server/{admin_path}/network/geoip`. GeoIP database paths and weekly updates are managed by the
built-in scheduler; they are not configuration keys.

`content_restrictions` maps a country code, `UNKNOWN`, or `TOR` to stable public content IDs.
This project supports earthquake event IDs in `earthquake:{USGS_ID}` form, for example
`earthquake:us123`. A matching request is denied before the event is returned by the web page or
versioned API. Empty restrictions leave public earthquake details available everywhere.

### Trusted Proxies

```yaml
proxy:
  trusted: []
  ip_header: auto
```

Private ranges, link-local addresses and the same /24 as the listen address are always trusted. `additional` adds public upstream proxy IP addresses and CIDR ranges; DNS names are invalid. Proxy headers are read only when the TCP peer is trusted. The client IP is found by walking the forwarded chain from the right: the first hop that is not a trusted proxy is the client. `client_ip_header` is `auto` (first present of `X-Forwarded-For`, `Forwarded`, `CF-Connecting-IP`, `True-Client-IP`, `X-Real-IP`, `X-Client-IP`) or one header name that is the only header read. Pin it to the header your front proxy sets or appends to.

### Notifications

```yaml
notify:
  webui:
    duration: 3
    warning_duration: 5
  database_error:
    enabled: true
    failures: 3
    repeat: 24h
  disk_low:
    enabled: true
    threshold_percent: 85
    repeat: 24h
```

`webui.duration` sets the success/info toast time in seconds and
`webui.warning_duration` sets the warning time. Both accept `0` (manual
dismissal) through `60`; defaults are `3` and `5`. Errors always require
manual dismissal.

`database_error` runs direct database health probes and emails Server Admins
after the configured number of consecutive failures. A successful probe
logs recovery and resets the alert state. `disk_low` checks the filesystems
containing the data, log, and backup directories; it alerts at the configured
usage threshold, repeats at most once per interval, and clears after usage is
five percentage points below the threshold. These checks run through the
built-in `database_check` and `disk_check` scheduler tasks.

The public `/server/healthz` endpoint reads cached database, cache, disk,
scheduler, and cluster checks. The `health_probe` task refreshes that snapshot
every 30 seconds; health requests do not run those probes themselves.


### Metrics

The metrics endpoint is internal only and every service is gated by its own bearer token. Tokens
are `mtr_` secrets stored in `{config_dir}/secrets.yml` under
`metrics.prometheus.token`, `metrics.grafana.token`, or
`metrics.loki.token.pull`; they are compared in constant time and are not API
token rows. Missing service tokens are generated and saved at startup, so each
service has its own credential. Each token grants access only to its metrics
service. See
[Integrations](integrations.md) for the full route list and a Prometheus scrape example.

```yaml
metrics:
  enabled: true
  root:
    enabled: true
  allow_unauthenticated: false
  include_system: true
  include_runtime: true
  loki:
    enabled: false
```

### Scheduler

Editable task settings are available on the **Scheduler** admin page and apply without a restart. A
task that the file omits uses its built-in default; a critical task is always enabled. Durations
accept `s`, `m`, `h`, `d` and `w`. Every task timeout defaults to `1h`; a distributed task lock
lease is twice that timeout, with a ten-minute minimum. Rotation schedule, retention and compression
are controlled by the `log.*` settings, not by `scheduler.log_rotation` task fields.

```yaml
scheduler:
  timezone: America/New_York
  catch_up_window: 1h
  geoip_update:
    enabled: true
    schedule: "0 3 * * 0"
    retry_on_fail: true
    retry_delay: 1h
  blocklist_update:
    enabled: true
    schedule: "0 4 * * *"
    retry_on_fail: true
    retry_delay: 1h
  log_rotation:
    enabled: true
    schedule: "0 0 * * *"
  backup_daily:
    enabled: true
    schedule: "0 2 * * *"
  backup_hourly:
    enabled: false
    schedule: "@hourly"
  tor_health:
    enabled: true
    schedule: "@every 10m"
```

Scheduler state is stored in `server.db`. `scheduler_tasks` uses `id` and `name`, with `last_run`,
`next_run`, and `locked_at` stored as Unix-second integers. `scheduler_history` stores `task_id`,
`started_at`, and nullable `finished_at` as Unix-second integers; its `duration_ms` is nullable.
Older scheduler tables are migrated during database initialization.
The Database admin page can enqueue a one-off `database_vacuum` task for local SQLite files; the
request returns after scheduling, and the task runs `VACUUM` outside a request and transaction.

### Audit log rotation and retention

Audit settings live in the file that currently supplies each key and take
effect on startup or when configuration is reloaded. The default policy deletes each rotated audit archive immediately. A small `.chain`
checkpoint retains only the predecessor hash needed to verify the next active file; it contains
no audit entries.

```yaml
log:
  audit:
    enabled: true
    file: audit.log
    type: json
    rotate: daily
    keep: none
    compress: false
```

`type` must be `json`. `keep` accepts `none`, a count (`5`), a duration in days/weeks/months
(`30d`, `4w`, `12m`), or `forever`. Compression applies to retained archives. The active file
remains uncompressed and hash chained in every mode.

### CORS and CSRF

Both are editable on the **Web** admin page (CORS) and apply without a restart.

```yaml
web:
  cors: "*"
  csrf:
    enabled: true
    token_length: 32
    cookie_name: csrf_token
    header_name: X-CSRF-Token
    secure: auto
    exempt_paths: []
```

`cors` defaults to `*`: configured `DOMAIN` origins and hosts learned from trusted reverse proxies
are used when present, with `*` allowing all origins only when no origins resolve. Set `fqdn` to
use the resolved FQDN and configured `DOMAIN` entries, `remote` to use trusted-proxy hosts, or a
comma-separated mix with explicit origins. An empty string disables CORS. `csrf` applies to the
frontend only; `secure` is `auto`, `true` or `false`, and `exempt_paths` lists frontend paths that
skip the check. An invalid value is replaced by its default with a warning.

## Operator guidance

## URL detection and public origin

`url_detection` controls host learning from trusted reverse proxies. Learning is enabled
by default, requires three observations of a host within five minutes before it contributes to
wildcard inference, and logs newly learned hosts. With one `DOMAIN` entry, only strict
subdomains of that domain are learned; two or more explicit entries skip learning. Proxy
headers are considered only when the immediate TCP peer is in `proxy`.

```yaml
server:
  public_origin: "https://weather.example.com"
url_detection:
  learning: true
  min_samples: 3
  sample_window: 5m
  log_changes: true
  live_reload: true
```

`server.public_origin` is an optional absolute origin for links that must not depend on the
request host, such as account activation links. It accepts HTTPS for public hostnames and HTTP
only for loopback, private, or overlay hosts. It must not include a path, query, fragment, or
userinfo, and it has no environment-variable override. Leave it empty to use the primary valid
`DOMAIN` host with the scheme resolved from the configured HTTPS listener or the newest trusted
proxy observation. The authenticated Admin URL Detection page can update these settings without a
restart.

### Base URL and reverse-proxy prefixes

`server.baseurl` sets the path prefix when the application is mounted below the domain root, such
as `/weather`. The server accepts both prefixed and unprefixed backend paths and emits page links,
assets, redirects, and generated URLs with the resolved prefix. A trusted proxy may supply the
prefix per request with `X-Forwarded-Prefix`, `X-Forwarded-Path`, or `X-Script-Name`, in that order;
otherwise the configured `server.baseurl` is used. These headers are ignored unless the immediate
TCP peer is listed in `proxy`.

The same trusted-peer rule applies to forwarded host, scheme, and port headers. Configure the
proxy's address or CIDR in `proxy` before relying on those headers.

## Drop-in Config Directory (`server.d`)

The optional `{config_dir}/server.d/` directory contains operator-owned
configuration drop-ins. The server reads regular `*.yml` and `*.yaml` files in
byte-wise filename order; hidden files, backups, other extensions, and
subdirectories are ignored. Maps merge recursively; lists and scalars replace
the lower value. A missing or `null` key does not override a lower layer.

The server watches `server.yml` and `server.d/`. A valid edit reloads the
merged configuration; an invalid edit leaves the last good configuration
active. The startup log lists loaded drop-ins and overridden keys. The admin
panel shows each key's source. Drop-ins are operator-owned and are included in
backups. The server creates no drop-in file except generated
`server.d/cluster.yml` in Cluster Mode.

When only a default supplies a key, saving it creates that key in
`server.yml`. When an operator drop-in supplies it, the save updates that same
file and preserves other values and comments. Credentials always belong in
`secrets.yml`.

### Compliance standards

Compliance standards are configured in `compliance.*` in `server.yml` or a
`server.d/` drop-in.
All are disabled by default; enabling any standard activates compliance mode for backup
encryption. The server blocks unencrypted manual backups and skips scheduled backups with
an audit warning until an encryption password is set in **Admin Panel → Backup**.

```yaml
compliance:
  gdpr: false
  ccpa: false
  hipaa: false
  soc2: false
  pci_dss: false
  iso27001: false
  fedramp: false
  lgpd: false
  pipeda: false
  appi: false
  pdpa: false
```

## Branding and SEO

Branding, SEO, accent color, and operator-authored page content are stored in
the file that currently supplies each key. The admin UI updates only changed
keys in that file, preserving its other values and comments. Existing branding
values remain where the operator placed them. Uploaded images
are stored in the private `{data_dir}/assets/` directory; remote image URLs are fetched through
the same size, type, and image validation pipeline.

Raster uploads and remote images produce responsive logo variants (200px and 50px wide), favicon
variants (16, 32, 48, 180, 192, and 512px, including the Apple touch icon), and a 1200×630 Open
Graph image variant. The header advertises responsive logo sizes; the page head uses generated
favicon and social preview images. The shared shell loads `/static/css/runtime.css` with a version
derived from its configuration inputs. It contains configured toast durations and, when valid,
contrast-adjusted accent variables. The service worker fetches it network-first and uses its cached
copy only when the network is unavailable.

## HTTPS and Certificates

| Port setting | Result |
|--------------|--------|
| `8080` | HTTP only |
| `443` | HTTPS only |
| `80,443` / `8080,8443` | HTTP then HTTPS; the HTTP port redirects visitors to HTTPS |
| `8080` with `ssl.enabled: true` | HTTPS on that port |

The HTTP port in dual-port mode never redirects the Let's Encrypt HTTP-01 challenge, Tor or
I2P requests, or requests whose TCP peer is loopback (the container health check). Redirects
use the request hostname only when it matches the server FQDN or a configured domain; other
hostnames use the server FQDN. With HTTPS only, Tor and I2P reach the site through a
loopback-only plain listener.

On start the server looks for a certificate for its fully qualified domain name in this order and uses the first
valid one (readable, not expired, naming that domain):

| Order | Location | Renewed by |
|-------|----------|------------|
| 1 | `/etc/letsencrypt/live/domain/` | certbot (the app never renews it) |
| 2 | `/etc/letsencrypt/live/{fqdn}/` | certbot |
| 3 | `{config_dir}/ssl/letsencrypt/{fqdn}/` (`fullchain.pem`, `privkey.pem`) | the app, when 30 days or fewer remain |
| 4 | `{config_dir}/ssl/local/{fqdn}/` (`cert.pem`, `key.pem`) | you (never renewed) |

With none of them, `ssl.letsencrypt.enabled: true` requests a certificate for a public domain
using the configured `challenge` (`http-01`, `tls-alpn-01` or `dns-01`) and serves it without a
restart. If Let's Encrypt is disabled, the HTTPS listener fails to start and reports the paths
checked; it does not generate a self-signed certificate or downgrade to HTTP. `ssl.cert` and
`ssl.key` (absolute paths) override the lookup. The `ssl_renewal` task checks daily
at 03:00 and renews an app-managed certificate when 30 days or fewer remain. `ssl.min_version` is
`TLS1.2` or `TLS1.3`.

### DNS-01 provider

`ssl.letsencrypt.dns_provider` is a lego provider name (for example `cloudflare`) and
`ssl.letsencrypt.dns_credentials` is one flat map of that provider's lego variable names to values:

```yaml
ssl:
  letsencrypt:
    domains:
      - example.com
      - www.example.com
    challenge: dns-01
    dns_provider: cloudflare
    dns_credentials:
      CF_DNS_API_TOKEN: "your-token"
```

A plaintext value is accepted as input and rewritten in `secrets.yml` as `enc:v1:...`
(AES-256-GCM under `security.encryption_key`, file mode `0600`); it is removed from the
source YAML file. Values are never logged,
returned by the API, or shown in the admin SSL page. The provider is built
at startup and before every certificate request without touching DNS; a missing or invalid
variable fails the request and the error names the variable only. `dns_validated_at` is stored
in `server.db` after a certificate is issued or renewed through the provider and is cleared when
the provider or a credential changes. Rotating the encryption key re-encrypts the credentials.
With no provider set, the TXT records are listed on the admin SSL page for you to publish.

The `rfc2136` provider (also `dnsupdate`) uses `DNSUPDATE_NAMESERVER` and optional
`DNSUPDATE_TSIG_KEY`, `DNSUPDATE_TSIG_SECRET`, and `DNSUPDATE_TSIG_ALGORITHM`. The optional
`DNSUPDATE_TSIG_FILE` is a private key file name inside `{config_dir}/ssl/`; it replaces the
three inline TSIG fields. `DNSUPDATE_ZONES`, `DNSUPDATE_TTL`,
`DNSUPDATE_PROPAGATION_TIMEOUT`, `DNSUPDATE_POLLING_INTERVAL`,
`DNSUPDATE_SEQUENCE_INTERVAL`, `DNSUPDATE_DNS_TIMEOUT`, and the GSS-TSIG fields are also
available. Legacy `RFC2136_*` variable names are accepted. The admin form masks every saved
value and lets an operator add provider-specific variables not listed in its prefilled fields.

## Paths

wthr separates configuration, data, and logs:

| Type | Location |
|------|----------|
| Config | `{config_dir}/` |
| Data | `{data_dir}/` |
| Logs | `{log_dir}/` |

Docker deployments typically mount:

```bash
-v ./volumes/config:/config:z
-v ./volumes/data:/data:z
```

## Pages, Contact and Tracking

```yaml
server:
  admin_path: administration
contact:
  dpo:
    name: ""
    email: ""
page:
  help:
    mcp: ""
  contact:
    captcha: simple
    captcha_site_key: ""
    captcha_secret_key: ""
tracking:
  type: ""
  id: ""
  url: ""
i18n:
  default_language: en
  available_languages: [en, es, fr, de, it, ar, zh, ja]
```

- `admin_path` is one segment (`[a-z0-9-]`, 2-32 characters). An invalid value reverts to `administration`.
- `/server/dpo` shows `contact.dpo.email`, then `contact.general.email`, and never the admin address.
- Contact reports are configured under `page.contact`: `enabled`, `captcha`, provider keys, `success_message`, and `antispam`. Antispam defaults include a three-second minimum fill time, a 12-hour token lifetime, per-IP/email/global rate limits, same-site links, markup rejection, a three-strike ban, and 24-hour duplicate suppression. Set an individual numeric limit to `0` (or its string setting to empty) to disable that rule. `recaptcha` and `hcaptcha` need both keys; without them the built-in challenge is used, and requests through Tor or I2P always use the built-in challenge.
- Contact reports use a no-JavaScript two-step review. The first submission verifies the single-use form token and CAPTCHA, then returns a signed review; delivery occurs only after explicit confirmation.
- The cookie-consent banner stays visible until the visitor chooses an option. Configure its copy under `privacy.consent`; blank message, policy-label, button-label, or preferences-link text uses the visitor's localized built-in text. Non-empty configured text is shown verbatim in every language.
- Analytics run only after the visitor opts in, never over Tor or I2P, and never inline: the page loads `/server/tracking.js`. Only the configured provider's hosts are added to the Content-Security-Policy.
- `available_languages` may be narrowed but always keeps `en`, `es`, `fr`, `de`, `it`, `ar`.

### Security reports

Editable in the admin panel (Settings and Security sections); stored with the other live settings.

| Setting | Default | Purpose |
|---------|---------|---------|
| `web.security.report_url` | empty | Primary `Contact` line of security.txt, usually the repository's private vulnerability reporting URL |
| `web.security.keyservers` | `- keys.openpgp.org` | Bare keyserver host names; an empty list disables publication |
| `security.reports.retention_days` | `365` | Days after closing before a closed security report is deleted; open reports are never deleted |
| `security.encryption_key` | generated on first run | Base64 32-byte AES-256-GCM key; encrypts report bodies when no PGP keypair exists |

## Language and Theme

Language selection follows AI.md PART 31:

1. `?lang=` query parameter
2. `lang` cookie
3. `Accept-Language`
4. English fallback

The language can be changed only from the Language section on `/server/preferences`; the
footer's active-language link opens `/server/preferences#language`. The header and admin
preferences page do not contain language selectors. A `?lang=` query parameter applies to
that response without JavaScript. The server persists it in the `lang` cookie only when the
visitor has accepted the Preferences consent category.

## Validation

Validation runs as part of the test gate: `TestKeyConsistency` and `TestLocalesFS` fail when a language file's keys differ from `en.json`.

```bash
make test
```

## Next Steps

- [Installation](installation.md)
- [API Reference](api.md)
- [Admin Panel](admin.md)
- [CLI Reference](cli.md)
