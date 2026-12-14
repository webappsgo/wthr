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

- Server settings: `https://wthr.top/server/administration`
- User settings: `https://wthr.top/users/settings`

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

## Where changes are saved

The admin panel, CLI, and setup write a changed key to the file that currently
supplies it. A key supplied only by a built-in default is written to
`server.yml`; credentials are written to `secrets.yml`; in Cluster Mode, shared
keys are written to the database. A save changes only the key and preserves
the rest of its source file, including comments. Writes to read-only sources
are refused. The server does not move settings between files, except that a
credential found outside `secrets.yml` is moved into `secrets.yml` with a
redacted `.bak` copy of the source.

## Environment variables

Every-start variables override files and are never persisted. Init-only
variables seed configuration on first run and are ignored after that; secrets
seed `secrets.yml`.

### Every-start values

| Variable | Purpose |
|----------|---------|
| `DOMAIN`, `HOSTNAME` | Hostname resolution inputs |
| `PORT`, `LISTEN`, `MODE`, `BASE_URL` | Listener, mode, and base URL |
| `CONFIG_DIR`, `DATA_DIR`, `CACHE_DIR`, `LOG_DIR`, `BACKUP_DIR` | Runtime paths; flags take precedence |
| `NO_COLOR`, `TERM`, `WTHR_OUTPUT_COLOR`, `WTHR_OUTPUT_EMOJI` | Terminal output behavior |
| `DEBUG`, `PID_FILE`, `TZ` | Per-start debugging, PID file, and timezone behavior |

### First-run values

| Variable | Purpose |
|----------|---------|
| `APPLICATION_NAME`, `APPLICATION_TAGLINE` | Seed branding |
| `DATABASE_URL`, `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_TOKEN` | Seed the database connection; credentials go to `secrets.yml` |
| `CACHE_URL`, `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | Seed the cache connection |
| `I2P_ENABLED` | Seed I2P enablement |
| `SMTP_*` | Seed email settings; `SMTP_PASSWORD` goes to `secrets.yml` |
| `CLUSTER_API_KEY`, `CLUSTER_API_SERVER` | Used on each start until the node joins a cluster |

No undeclared environment variable is read as a configuration override.

### Command-scoped values

### URL detection and public origin

`server.url_detection` controls host learning from trusted reverse proxies. Learning is enabled
by default, requires three observations of a host within five minutes before it contributes to
wildcard inference, and logs newly learned hosts. With one `DOMAIN` entry, only strict
subdomains of that domain are learned; two or more explicit entries skip learning. Proxy
headers are considered only when the immediate TCP peer is in `server.trusted_proxies`.

```yaml
server:
  url_detection:
    learning: true
    min_samples: 3
    sample_window: 5m
    log_changes: true
    live_reload: true
  public_origin: "https://weather.example.com"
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
TCP peer is listed in `server.trusted_proxies`.

The same trusted-peer rule applies to forwarded host, scheme, and port headers. Configure the
proxy's address or CIDR in `server.trusted_proxies` before relying on those headers.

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

### Upgrading from `server.d/`

On startup, when only legacy `server.d/` exists and the config directory is
writable, the server renames it to `server.d/`. If both exist, `server.d/`
wins, a warning is logged, and `server.d/` is left untouched. On a read-only
config directory, the legacy directory is read in place with a warning. Legacy
configuration keys are renamed in the file where they occur, with a `.bak`
copy; the server does not split settings into area files.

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

### Compliance standards

Compliance standards are configured in `server.d/ drop-in` under `server.compliance`.
All are disabled by default; enabling any standard activates compliance mode for backup
encryption. The server blocks unencrypted manual backups and skips scheduled backups with
an audit warning until an encryption password is set in **Admin Panel → Backup**.

```yaml
server:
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
are stored in the private `{config_dir}/assets/` directory; remote image URLs are fetched through
the same size, type, and image validation pipeline.

Raster uploads and remote images produce responsive logo variants (200px and 50px wide), favicon
variants (16, 32, 48, 180, 192, and 512px, including the Apple touch icon), and a 1200×630 Open
Graph image variant. The header advertises responsive logo sizes; the page head uses generated
favicon and social preview images. The shared shell loads `/static/css/runtime.css` with a version
derived from its configuration inputs. It contains configured toast durations and, when valid,
contrast-adjusted accent variables. The service worker fetches it network-first and uses its cached
copy only when the network is unavailable.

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
| `TERM` | `TERM=dumb` selects plain output and disables emoji |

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
`secrets.yml`; other settings go to `server.yml`.

| Variable | Setting |
|----------|---------|
| `APPLICATION_NAME` | `server.branding.title` |
| `APPLICATION_TAGLINE` | `server.branding.tagline` |
| `DATABASE_URL` | Database connection URL; credentials are stored in `secrets.yml` |
| `DB_TYPE`, `DB_HOST`, `DB_PORT`, `DB_NAME`, `DB_USER`, `DB_PASSWORD`, `DB_TOKEN` | Separate database settings when `DATABASE_URL` is unset; `DB_TYPE` replaces deprecated `DATABASE_DRIVER` |
| `CACHE_URL` | Cache connection URL |
| `CACHE_TYPE`, `CACHE_HOST`, `CACHE_PORT`, `CACHE_DB`, `CACHE_USER`, `CACHE_PASSWORD` | Separate cache settings when `CACHE_URL` is unset |
| `I2P_ENABLED` | Seeds `server.i2p.enabled`; ignored after first run. The `--i2p` flag applies at each start |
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

## Common Settings

### Server

```yaml
server:
  mode: production
  address: 0.0.0.0
  # Port is chosen on first run from the configured/default range
  port: 64580
```

### Database

SQLite is the single-instance default and uses `{data_dir}/db/server.db` plus
`{data_dir}/db/users.db`. Cluster Mode uses one shared PostgreSQL, MySQL/MariaDB,
or Microsoft SQL Server database. Configure it with a URL or individual fields:

```yaml
server:
  database:
    driver: postgres
    url: postgres://database:5432/wthr?sslmode=require
```

For Microsoft SQL Server, use the `sqlserver://` scheme and set the database name in the query:

```yaml
server:
  database:
    driver: mssql
    url: sqlserver://{user}:{password}@database:1433?database=wthr&encrypt=true
```

libSQL/Turso is supported as a remote database for a **single instance only**.
It does not use embedded or local libSQL mode and cannot be shared by a cluster
or used as a Mixed Mode primary. Set the URL on `server.database.url` and the
authentication token on `server.database.token` in `secrets.yml`:

```yaml
server:
  database:
    driver: libsql
    url: libsql://your-db-name.turso.io
    token: ${TURSO_AUTH_TOKEN} # Stored in secrets.yml, not server.yml
```

`https://` is also accepted for a TLS-protected sqld endpoint. Plain `http://`
is accepted only when the host resolves entirely to loopback or private
addresses. Never put `authToken`, `auth_token`, or `jwt` in the URL query; an
older URL containing one is moved to `server.database.token` and removed from
the saved URL. A `tls` query parameter is rejected. The `ssl_ca` setting does
not configure libSQL TLS; install a private CA in the host system trust store.

`DATABASE_URL` seeds the URL on first run. A saved URL takes precedence over
the separate `host`, `port`, `name`, `username`, `password`, and `sslmode`
fields for SQL databases. libSQL authentication is always supplied separately
through `server.database.token` in `secrets.yml`.

When the primary is remote, the local SQLite mirror is always enabled. Its
configuration is under `server.database.cache`:

```yaml
server:
  database:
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

Open **Nodes → Settings** to set this node's `server.cluster.node_id`,
`server.cluster.display_name`, and `server.cluster.public_url` in its node-local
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
saved shared connections. On a joining node, set `CLUSTER_JOIN_URL` and `CLUSTER_JOIN_TOKEN`
before its first start. The endpoint requires HTTPS except for loopback development. Bootstrap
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
replicas recover missed events from their persisted stream positions. `server.database.sync.enabled`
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
use another live node to rotate `installation_secret` and `server.security.encryption_key` with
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
server:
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
server:
  trusted_proxies:
    additional: []
    client_ip_header: auto
```

Private ranges, link-local addresses and the same /24 as the listen address are always trusted. `additional` adds public upstream proxies (IP, CIDR or DNS name). Proxy headers are read only when the TCP peer is trusted. The client IP is found by walking the forwarded chain from the right: the first hop that is not a trusted proxy is the client. `client_ip_header` is `auto` (first present of `X-Forwarded-For`, `Forwarded`, `CF-Connecting-IP`, `True-Client-IP`, `X-Real-IP`, `X-Client-IP`) or one header name that is the only header read. Pin it to the header your front proxy sets or appends to.

### Notifications

```yaml
server:
  notifications:
    enabled: true
    email_enabled: true
    webui:
      duration: 3
      warning_duration: 5
    database_error:
      enabled: true
      failures: 3
      check_interval: 1m
      repeat: 24h
    disk_low:
      enabled: true
      threshold_percent: 85
      check_interval: 5m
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
`server.metrics.auth.tokens.{service}`; they are compared in constant time and are not API token
rows. Missing service tokens are generated and saved at startup, so each service has its own
credential. Each token grants access only to its metrics service. See
[Integrations](integrations.md) for the full route list and a Prometheus scrape example.

```yaml
server:
  metrics:
    enabled: true
    root:
      enabled: true
    auth:
      allow_unauthenticated: false
      tokens:
        prometheus: ""
        grafana: ""
        loki: ""
    include_system: true
    include_runtime: true
    loki:
      max_entries: 1000
      max_age: 1h
```

### Scheduler

Editable task settings are available on the **Scheduler** admin page and apply without a restart. A
task that the file omits uses its built-in default; a critical task is always enabled. Durations
accept `s`, `m`, `h`, `d` and `w`.

```yaml
server:
  scheduler:
    timezone: America/New_York
    catch_up_window: 1h
    tasks:
      geoip_update:
        enabled: true
        schedule: "0 3 * * 0"
      blocklist_update:
        enabled: true
        schedule: "0 4 * * *"
        retry_on_fail: true
        retry_delay: 1h
      log_rotation:
        enabled: true
        schedule: "0 0 * * *"
        max_age: 30d
        max_size: 100MB
        compress: true
      backup_daily:
        enabled: true
        schedule: "0 2 * * *"
      backup_hourly:
        enabled: false
        schedule: "@hourly"
      database_vacuum:
        enabled: false
        schedule: "@yearly"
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
server:
  logs:
    audit:
      enabled: true
      filename: audit.log
      format: json
      rotate: daily
      keep: none
      compress: false
```

`format` must be `json`. `keep` accepts `none`, a count (`5`), a duration in days/weeks/months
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

With none of them the server starts on a self-signed certificate in `ssl/local/{fqdn}/`, so a
first run works with no configuration. `ssl.cert` and `ssl.key` (absolute paths) override the
lookup. With `ssl.letsencrypt.enabled: true` and a public domain name, the server then requests
a certificate with the configured `challenge` (`http-01`, `tls-alpn-01` or `dns-01`) and serves
it without a restart. The `ssl_renewal` task checks daily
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

A plaintext value is accepted at load and rewritten in `server.yml` as `enc:v1:...`
(AES-256-GCM under `server.security.encryption_key`, file mode `0600`). Values are never logged,
returned by the API, or shown in the admin SSL page. The provider is built
at startup and before every certificate request without touching DNS; a missing or invalid
variable fails the request and the error names the variable only. `dns_validated_at` is stored
in `server.db` after a certificate is issued or renewed through the provider and is cleared when
the provider or a credential changes. Rotating the encryption key re-encrypts the credentials.
With no provider set, the TXT records are listed on the admin SSL page for you to publish.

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
    # Shown on /server/dpo; empty values are never invented
    dpo:
      name: ""
      email: ""
  pages:
    help:
      # Markdown shown as the project section of /server/help/mcp
      mcp: ""
    contact:
      # simple (built-in, default), recaptcha, hcaptcha
      captcha: simple
      captcha_site_key: ""
      captcha_secret_key: ""
  tracking:
    # google, matomo, piwik, owa, fathom, plausible, umami, simple, cloudflare, or empty
    type: ""
    id: ""
    url: ""
  mcp:
    enabled: true
  i18n:
    default_language: en
    available_languages: [en, es, fr, de, it, ar, zh, ja]
```

- `admin_path` is one segment (`[a-z0-9-]`, 2-32 characters). An invalid value reverts to `administration`.
- `/server/dpo` shows `contact.dpo.email`, then `contact.general.email`, and never the admin address.
- Contact reports are configured under `server.pages.contact`: `enabled`, `captcha`, provider keys, `success_message`, and `antispam`. Antispam defaults include a three-second minimum fill time, a 12-hour token lifetime, per-IP/email/global rate limits, same-site links, markup rejection, a three-strike ban, and 24-hour duplicate suppression. Set an individual numeric limit to `0` (or its string setting to empty) to disable that rule. `recaptcha` and `hcaptcha` need both keys; without them the built-in challenge is used, and requests through Tor or I2P always use the built-in challenge.
- Contact reports use a no-JavaScript two-step review. The first submission verifies the single-use form token and CAPTCHA, then returns a signed review; delivery occurs only after explicit confirmation.
- The cookie-consent banner stays visible until the visitor chooses an option. Configure its copy under `server.privacy.consent`; blank message, policy-label, button-label, or preferences-link text uses the visitor's localized built-in text. Non-empty configured text is shown verbatim in every language.
- Analytics run only after the visitor opts in, never over Tor or I2P, and never inline: the page loads `/server/tracking.js`. Only the configured provider's hosts are added to the Content-Security-Policy.
- `available_languages` may be narrowed but always keeps `en`, `es`, `fr`, `de`, `it`, `ar`.

### Security reports

Editable in the admin panel (Settings and Security sections); stored with the other live settings.

| Setting | Default | Purpose |
|---------|---------|---------|
| `web.security.report_url` | empty | Primary `Contact` line of security.txt, usually the repository's private vulnerability reporting URL |
| `web.security.keyservers` | `https://keys.openpgp.org` | Comma-separated keyservers the project public key is published to |
| `server.security.reports.retention_days` | `365` | Days after closing before a closed security report is deleted; open reports are never deleted |
| `server.security.encryption_key` | generated on first run | Base64 32-byte AES-256-GCM key; encrypts report bodies when no PGP keypair exists |

## Language and Theme

Language selection follows AI.md PART 31:

1. `?lang=` query parameter
2. `lang` cookie
3. `Accept-Language`
4. English fallback

The language can be changed only from the Language section on `/server/preferences`; the
footer's active-language link opens `/server/preferences#language`. The header and admin
preferences page do not contain language selectors. Selection and the `?lang=` query
parameter work without JavaScript and persist through the `lang` cookie.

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
