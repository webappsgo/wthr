# Admin Panel

The Weather Service admin panel provides a web interface for managing the server, users, settings, and monitoring system health.

## Accessing the Admin Panel

Default path: `/server/administration` (the operator may configure another admin path).

### First-Time Setup

On first run, Weather Service stores only the setup token's SHA-256 hash and
displays the plaintext once on an interactive operator terminal. It never
prints the token to service-manager output, logs, or another non-interactive
stream. If no terminal is available, root can rotate the pending token later
with `wthr --maintenance setup-token` from an interactive terminal.

1. Open `/server/{admin_path}` using the configured admin path.
2. Submit the setup token at `/server/{admin_path}/setup`.
3. Create the primary admin with a username, email address, and password.
4. Generate and acknowledge the one-time API token.
5. Configure the app name, domain, and mode; the displayed timezone is read-only.
6. Set backup encryption and choose whether to enroll TOTP.
7. Review HTTPS/TLS settings, then complete setup. The final action activates the account and sends the browser to `/server/auth/login`.

The setup wizard is resumable until completion. After completion, access the admin panel at `/server/{admin_path}`.

### Setup API

Every setup API request uses `Authorization: Bearer <setup-token>`. Setup has
no session or token-delivery cookie. The token is checked on each call and is
invalidated only after all required steps are complete. Progress is durable
across restarts; the primary-admin row and API token remain inactive until the
completion transaction:

| Method and route | Purpose |
|------------------|---------|
| `GET /api/{api_version}/server/{admin_path}/setup` | Return durable per-step `done`/`pending` status |
| `POST /api/{api_version}/server/{admin_path}/setup/verify` | Verify the setup token |
| `POST /api/{api_version}/server/{admin_path}/setup/recovery` | Recover the primary admin password and disclose the replacement profile token once |
| `POST /api/{api_version}/server/{admin_path}/setup/account` | Create the pending primary admin (`username`, `email`, `password`, `confirm_password`) |
| `POST /api/{api_version}/server/{admin_path}/setup/token` | Generate and disclose the API token once; this acknowledges the API token step |
| `POST /api/{api_version}/server/{admin_path}/setup/config` | Save `app_name`, `domain`, and `mode`; the web form also requires `token_ack=1`; timezone is read-only |
| `POST /api/{api_version}/server/{admin_path}/setup/security` | Save `backup_password`, `confirm_password`, and `two_factor` |
| `POST /api/{api_version}/server/{admin_path}/setup/totp/setup` | Send no body; return the secret and QR payload. The setup Bearer token authorizes enrollment, so no current password is required |
| `POST /api/{api_version}/server/{admin_path}/setup/totp/verify` | Send `code`; return `recovery_keys` once and an `acknowledgement_id`; TOTP stays pending |
| `POST /api/{api_version}/server/{admin_path}/setup/totp/recovery-keys/ack` | Send `acknowledgement_id` and `acknowledged: true` to activate the pending TOTP credential |
| `POST /api/{api_version}/server/{admin_path}/setup/services` | Review or change HTTPS/TLS settings only |
| `POST /api/{api_version}/server/{admin_path}/setup/complete` | Complete setup and invalidate the setup token |

Steps run in order. Repeating the token step rotates an unacknowledged token;
its previous plaintext is never returned again. A missing web acknowledgement
shows a replacement token, never the previous value. The no-JavaScript setup
wizard posts TOTP enrollment to the corresponding server-rendered
`/server/{admin_path}/setup/totp/*` routes with CSRF and hidden setup-token
fields. The initial token-entry form is the exception: the typed token itself
is the credential and the form has no CSRF field. API clients use the same
stages under the versioned setup prefix and send the setup token only as a
Bearer credential. Setup creates no session; after completion the admin signs
in normally.

## Authentication

### Login

1. Go to `/server/auth/login`
2. Enter admin username and password
3. If the account has a passkey registered, complete the passkey prompt. Otherwise, enter the authenticator code or an unused recovery code when TOTP is enabled.
4. Click **Login**

### Passkeys

Register a passkey to add a second factor to password sign-in:

1. Go to your admin profile's **Security** section
2. Choose **Add a passkey**, enter your current password, and follow the browser prompt
3. Save the recovery keys shown after registration, check the acknowledgement box, and continue;
   the passkey cannot be used until this step is complete
4. Rename a passkey from the same page, or remove one by confirming your current password

Passkey setup requires JavaScript for the browser's WebAuthn ceremony. Administrators who cannot
use JavaScript can enroll TOTP from the same Security page instead. A passkey left unacknowledged
for 15 minutes is discarded; start setup again to replace it.

### TOTP and recovery codes

Open your admin profile's **Security** page, confirm your current password, then scan the setup
QR code or enter its manual key in an authenticator app. Confirm setup with the current six-digit
code and acknowledge that you saved the ten recovery codes. Each recovery code works once. Store
them offline; they are shown only when created or regenerated. To regenerate them, enter a current
authenticator code. Disabling TOTP requires an authenticator code or an unused recovery code.

The profile API uses Bearer authentication under
`/api/{api_version}/server/{admin_path}/{admin_username}/profile/security`: `GET` reports the
current security status; `POST /passkey/setup` starts registration; `POST /passkey/register`
completes it and returns recovery keys once; `POST /recovery-keys/ack` activates the pending
passkey after acknowledgement; and `PATCH` or `DELETE /passkey/{id}` renames or removes an
owned passkey. TOTP setup, verification, disable, and recovery-key rotation use
`POST /totp/setup`, `POST /totp/verify`, `POST /totp/disable`, and
`POST /totp/recovery-keys` under that profile security path.

Admins may also register or remove an armored OpenPGP public key from the profile Security page.
This personal key receives encrypted security-report maintainer notifications; it is not the
project key shown on the public security page.

### Password Requirements

By default, passwords need at least 8 characters. Uppercase, lowercase, number,
and special-character requirements are disabled unless an administrator enables
them. When HIPAA, SOC 2, or PCI-DSS compliance is enabled, the minimum rises to
12 characters and uppercase, number, and special-character requirements become
mandatory. Compliance mode also requires 90-day password expiry and prevents
reuse of the previous 12 passwords. Administrators may set stricter policies,
but cannot weaken these compliance minimums.

## Admin Panel Sections

### URL layout

Everything under `/server/{admin_path}/` (default `administration`) is either the dashboard, the
admin's own area (`/server/{admin_path}/{admin_username}/profile`, `/preferences`,
`/notifications`) or a fixed management section named directly: `settings`, `users`, `admins`,
`security`, `network`, `email`, `notifications`, `web`, `scheduler`, `logs`, `backup`, `updates`,
`ssl`, and so on. There is no `config` segment. The API mirrors the same layout under
`/api/v1/server/{admin_path}/`. An admin username can never equal a section name.

Logging out uses `/server/auth/logout` for admins and users alike.

The `/server/{admin_path}/admins` page shows the signed-in admin's own account and the total
admin count. It does not list other admins' usernames, email addresses, sessions, or credentials.
The admin API exposes only `GET /api/v1/server/{admin_path}/admins/count` for the aggregate
count; destructive admin actions require a username already known to the caller. There is no
admin listing or per-admin detail API. Use `/server/{admin_path}/admins/invite` to invite another
admin. Each admin's profile and security settings are under
`/server/{admin_path}/{admin_username}/`.

Admin web forms use the admin session cookie, CSRF protection, and POST-redirect-GET feedback.
They remain usable with JavaScript disabled. The separate `/api/v1/server/{admin_path}/` routes
are Bearer-token APIs and are not form targets.

### Dashboard

The dashboard shows total user accounts, administrator accounts, saved
locations, and service status. Its quick links open the server-rendered user,
invite, settings, security, database, SSL, backup, token, log, scheduler, and
administrator pages. Each management page owns its own forms and feedback.

### Cluster and Mixed Mode

Open **Nodes** to view cluster membership and node status, configure node-local settings, create a
one-time join token, inspect a node, or remove the current node from the cluster. Cluster setup
uses a shared PostgreSQL, MySQL/MariaDB, or Microsoft SQL Server database and Valkey/Redis. A joining node receives its shared
connection settings through the authenticated join flow and must restart to activate them.

**Nodes → Settings** stores the local node's ID, display name, and public URL in `server.yml`.
The ID is immutable after the first successful join; the display name and URL can change without
a restart. Public URLs must use HTTPS and a globally reachable DNS name, and are validated against
the node's healthy `/server/healthz` endpoint. **Nodes → Add Node** binds a short-lived token to a
required hostname and optional label. The token is shown once; a joining node sends only that
token, its version, and the bound hostname, then enrolls its own saved identity after bootstrap.

For unattended enrollment, set `CLUSTER_API_KEY` and `CLUSTER_API_SERVER` on an unjoined node.
The server retries primary discovery and enrollment when the primary is unavailable. Until it
joins, health checks remain available while application routes return `503 Service Unavailable`.
The global key never expires and grants unlimited admin authentication; remove it from **Nodes →
Settings** when automation no longer needs it.

Mixed Mode configures additional node-local replicas in `server.yml` under
`db.replicas`. Supported replicas include SQLite, PostgreSQL, MySQL, MariaDB, and
Microsoft SQL Server. The shared cluster database stays authoritative; replicas receive a
consistent snapshot and then durable, commit-ordered change events through Valkey/Redis. The
primary must be a shared remote database; the local SQLite server and users files are separate
databases and cannot provide one cluster-wide commit sequence. A single lease holder publishes the
primary outbox, and each replica applies the shared stream in sequence before acknowledging it.
Set `db.sync.enabled: true` to start replication; it defaults to `false`. Replicas
are never promoted automatically, and every node must use the same application schema version.
Remove a node
from that node's own **Nodes → Remove This Node** page while it is running, then stop its service.

### Roles

The Roles page reads and updates `user.roles`. It lists configured roles
and assigned user counts, sets the default role for new accounts, and lets
admins create custom roles with `read`, `write`, and `moderate` permissions.
Custom permissions can be updated in place. Built-in `admin` and `user` roles
are locked. A custom role cannot be deleted while assigned to users or while it
is the default role.

**Quick Actions:**
- Restart server (type `RESTART`; requires a service supervisor and shuts down gracefully)
- Clear cache
- Download logs
- Run backup

### Users

Open `/server/{admin_path}/moderation/users` to search and filter accounts. The
user detail page shows the selected account's masked email and read-only name,
avatar, and bio, plus role, two-factor status, the 20 most recent successful or
failed login timestamps, and daily API request totals for the last 30 days. It
does not expose private account data, session identifiers, or client IP
addresses. Server Admins never act as users or see a user's private data.
Session-authenticated forms can disable or enable the account, change its role,
send a password-reset link, disable its authenticator app, revoke all sessions,
or delete it. Sensitive changes require the confirmations and audit reasons
defined by AI.md. These forms use CSRF protection and POST-redirect-GET
feedback, so the moderation pages remain usable without JavaScript.

### API token registry

The API token page lists only the signed-in administrator's own tokens, with
names, masked prefixes, creation and use times, and expiry. Admins can revoke
or rotate an owned token through CSRF-protected forms. Rotation preserves its
name, scopes and expiry policy, and displays the replacement plaintext once
through a no-store response. Copy it before leaving the page because it cannot
be retrieved later. The stored token remains hashed. Browser token forms do
not call the Bearer API. Issue or regenerate the `profile` token on the
administrator's profile page; the token registry does not create named tokens.

Regular users manage their own API tokens at `/users/tokens`. They can create,
revoke, or rotate a token; rotation keeps the same token row, name, scope and
expiry while immediately invalidating its old value. Token values are shown
once, and later reads return metadata only.

The admin user page supports moderation and two account-creation flows when
multi-user mode is enabled. Admins can issue a single-use invitation bound to
the username they choose, or create a pending account and issue its one-time
activation link. Neither flow lets an administrator set the user's password.

The moderation list supports server-side search and status filtering. It shows
the display name or username, masked email, account status, and a link to the
read-only detail view. Administrators cannot edit user profile fields.

**Inviting a User:**

1. Open `/server/{admin_path}/users/invites` and choose **Invite New User**.
2. Enter the username and role, then choose an expiry (1, 6, 24, or 48 hours,
   or seven days by default).
3. Copy and share the one-time invite link. Its plaintext is shown only once.
4. The invited person supplies a unique email address and chooses their password;
   the username is fixed by the invitation.

**Creating a User Directly:**

1. Create the account from the admin user page without setting a password.
2. Share the one-time activation link shown by the page, or let the server email it
   when SMTP is configured.
3. The new user opens the link and chooses a password. If email verification is
   required and SMTP is available, sign-in remains pending until verification.

### Settings

Configure server-wide settings through the web UI.

Admin settings and operational changes use session-authenticated HTML POST forms with CSRF
tokens and redirect-after-save feedback, so those controls remain usable with JavaScript disabled.
Read-only status pages explain current state and recovery guidance. JavaScript adds live dashboards,
previews, and other optional enhancements.

#### General Settings

- **Server Name** - Display name for the service
- **Server Mode** - Production or development
- **Debug Mode** - Enable verbose logging
- **Maintenance Status** - Read-only status and recovery guidance; self-healing or the local CLI
  exits maintenance after a critical failure, and this page has no toggle or mutating action

#### Weather Settings

- **Enable Weather** - Toggle weather forecasts
- **Enable Earthquakes** - Toggle earthquake data
- **Enable Hurricanes** - Toggle hurricane tracking
- **Enable Severe Weather** - Toggle severe weather alerts
- **Enable Moon Phase** - Toggle lunar information
- **Cache Duration** - Weather data cache TTL

The weather settings page is `/server/{admin_path}/settings/weather`. Its HTML form posts to the
same path and is paired with the administrator API at
`POST /api/v1/server/{admin_path}/settings/weather`.

#### GeoIP Settings

- **GeoIP lookups** - Always active; the built-in scheduler updates the databases weekly
- **Deny Countries** - Block selected ISO 3166-1 alpha-2 country codes
- **Allow Countries** - Allow only selected codes; this takes precedence over the deny list
- **Unknown and Tor behavior** - Choose whether unknown-location and active Tor-host requests are allowed or blocked
- **Content restrictions** - Assign operator-defined country, `UNKNOWN`, or `TOR` rules to stable public earthquake IDs such as `earthquake:us123`; matching events are denied on both the detail page and versioned API
- **Saved Country Lists** - Save operator-defined lists as named presets and load them into either list

The controls are available at `/server/{admin_path}/network/geoip`. Database paths and update
schedules are built in and are not configurable there. Missing databases and lookup failures fail
open for GeoIP while the remaining security checks still run. IPs in `security.allowlist`
bypass country blocking.

#### Firewall and Trusted IPs

`/server/{admin_path}/security/firewall` is a read-only overview linking to the rate-limit,
blocklist, GeoIP, blocked-IP, allowlist, and locked-account pages. Trusted addresses are managed at
`/server/{admin_path}/security/allowlist`; they bypass IP blocks, rate limits, and country blocking
while still requiring authentication. Runtime IP blocks are managed at
`/server/{admin_path}/security/blocked-ips`, where an optional duration uses `m`, `h`, or `d` from
one minute through 365 days; an empty duration creates a permanent block. Released and expired
blocks remain in history for the configured retention period.

#### Authentication Settings

- **Session Duration** - How long sessions last
- **Password Requirements** - Enforce password complexity
- **Login Rate Limit** - Max login attempts
- **Registration Mode** - Choose open public self-registration or private mode; invitations and direct account creation remain available in both modes
- **Email Verification** - Require account email verification when SMTP delivery is available

#### Notification Settings

- **Enable Notifications** - WebSocket notifications
- **Toast Notifications** - Pop-up toast messages
- **Banner Notifications** - Top banner messages
- **Notification Center** - Notification history panel
- **Sound Alerts** - Audio notification alerts

#### Email/SMTP Settings

- Configure `notify.email.smtp_host`, `notify.email.smtp_port`, `notify.email.smtp_username`, `notify.email.smtp_tls`, `notify.email.from_name`, and `notify.email.from_email` from the Email page. The write-only `notify.email.smtp_password` secret is stored in `secrets.yml`.
- An empty SMTP host enables local relay autodetection. Detected relays stay process-local and are not written to configuration.
- The page tests delivery and can run relay autodetection. Email availability is derived from a successful SMTP check; there is no `smtp.enabled` setting.
- The password field is write-only. The password is stored in `secrets.yml` and never rendered or returned by the API.
- `SMTP_*` environment variables seed the canonical settings only on first run; later changes belong in the Email page or configuration files.

#### Database Settings

- The Database page reports the active database/cache status and edits the next-start database connection. Drivers are SQLite, libSQL/Turso, PostgreSQL, MySQL/MariaDB, and Microsoft SQL Server.
- The form accepts `driver`, `url`, `token`, `host`, `port`, `name`, `username`, `password`, and `ssl_mode`. The URL is required for libSQL and optional for other drivers; MariaDB uses the MySQL driver. URL/native connection-string credentials are stored in `secrets.yml` and displayed redacted. The password and libSQL token inputs are write-only; blank values preserve saved credentials.
- Test Connection checks the submitted connection without saving it and displays a result on the same page. Saving only updates the configured connection; it does not migrate data or switch the active database. The new connection is applied at the next server start, where the configured startup migration/join behavior runs.
- The connection-pool setting remains a separate `db.pool.max_open` form setting.

#### Security Settings

- **CSRF Protection** - Enable CSRF tokens
- **Rate Limiting** - Always-on limits by request class, editable at `/server/{admin_path}/security/ratelimit`; there is no enable/disable switch.
- **IP Blocking** - Block specific IPs or countries
- **CORS** - Configure the origin policy on the **Web** page; resolved DOMAIN and trusted-proxy origins are used when present, with the wildcard as the final fallback, and the page previews the resulting headers
- **Clear browser data** - Choose whether logout and session revocation, account deletion, and consent withdrawal send `Clear-Site-Data: "cache", "storage"`. Each switch defaults on; disabling one leaves session revocation, cookie expiry, and auditing in place.

#### SSL/TLS Settings

- Configure the TLS listener, Let's Encrypt settings, provider, and certificate domains; view
  certificate source, validity dates, and renewal information.
- Obtain or renew certificates through HTTP-01, TLS-ALPN-01, or a supported DNS-01 provider.
- Start auto-renewal for a domain list and challenge type, or revoke a certificate.
- DNS credentials use write-only password fields. The page shows configured variable names but
  never stored values; saving requires the current password, and the provider is checked without
  changing DNS records.
- Settings, obtain, renew, auto-renew, DNS credential save, and revoke actions use
  CSRF-protected POST forms. The matching SSL API settings resource supports `GET` and `PATCH`;
  DNS credential status and updates have a separate write-only API resource.

### Branding and SEO

The `/server/{admin_path}/branding` page manages site identity, SEO metadata, accent color,
and operator-authored page content. Changes are saved to the file supplying
each setting. Logo and favicon
uploads are validated and saved under the private `{data_dir}/assets/` directory; the server generates
responsive logo sizes, favicon sizes, an Apple touch icon, and an Open Graph image variant. Remote
image URLs are also supported and are fetched through the validated image pipeline. See
[Configuration](configuration.md#branding-and-seo) for the supported settings and generated sizes.

### URL Detection

The `/server/{admin_path}/url` page shows learned domains and controls trusted-proxy host
learning. Proxy headers are considered only when the TCP peer is in `proxy`.
`server.public_origin` sets a fixed origin for links that cannot depend on an incoming request;
it must be an origin without a path, query, fragment or userinfo. Public clearnet origins require
HTTPS. HTTP is accepted only for loopback, private or overlay hosts. These settings apply without
a restart and have no environment-variable override.

### Public Content and Announcements

- `/server/{admin_path}/pages` edits About, Privacy, Contact, Help and Terms content. About and
  Privacy append to built-in sections, Help adds project documentation, Contact controls the
  reporting form, and Terms replaces the built-in terms. The built-in About and Privacy content
  remains in place.
- `/server/{admin_path}/footer` previews sanitized operator HTML inside the shared footer. It adds
  a block above the built-in footer rows, which remain visible.
- `/server/{admin_path}/announcements` manages enabled state and messages with a type, title,
  message, optional start/end times, and dismissible setting. Messages apply immediately; a
  dismissal remains in effect while the announcement ID is unchanged.

### Web Settings

`/server/{admin_path}/web` is the Web section overview. Its dedicated pages are:

- **`/web/robots`** - one allowed path and one denied path per line; `{admin_path}` stands for the
  configured admin path. A read-only preview shows the generated file. The sitemap never lists a
  path that `robots.txt` disallows.
- **`/web/security`** - the security reporting URL, security email, RFC 3339 expiry date and bare
  keyserver host names. The preview shows the generated `security.txt`; an empty keyserver list
  disables public-key publication.
- **`/web/well-known`** - read-only metadata and previews for supported `/.well-known/` entries.
  Required, feature-gated and optional entries are identified; unknown paths return `404`.
- **Syndication feeds** - entries per feed (1 to 200) and the feed title for `/feed.xml` and
  `/rss.xml`, which are always served.
- **MCP endpoint** - Always available at the displayed endpoint URL and authenticated with the
  same Bearer tokens as the API. AI.md does not define an admin toggle for MCP.

### Security reports

`/server/{admin_path}/security/` holds the coordinated-disclosure tools: `reports` (list, filter,
decrypted view, status, comment and disclosure date), `policy` (edit the public policy page),
`thanks` (hall of fame entries) and `keypair` (the project PGP key: generate, rotate, publish to
keyservers, download the public key, export or import the private key, delete). Exporting or
importing the private key and deleting the keypair ask for your password; the export also needs a
reason and is limited to once per hour. See [Security](security.md#security-reporting).

### Settings owned by drop-in files

Settings supplied by a `server.d/` drop-in are listed at the top of the Settings page with the file
that owns them. The panel never writes them into `server.yml`; edit the drop-in file instead.

### Logs

View and manage server logs, formats, exports, and generated Fail2ban text.

**Log Types:**
- **Application Logs** - Server events and errors
- **Access Logs** - HTTP request logs
- **Audit Logs** - Admin actions and security events
- **Error Logs** - Error-only logs

**Features:**
- Enable the page's 30-second auto-refresh or turn it off with a link. It keeps
  the selected file and filters and reloads the newest first page without
  JavaScript or API polling.
- Real-time log streaming
- Filter by log level (debug, info, warn, error)
- Search logs by keyword
- Search audit events by actor, IP, event, category, severity, or result; an IP
  query without a date filter searches retained audit history.
- Review sanitized browser CSP, NEL, deprecation, intervention, crash, and frontend error reports; search by report type or source address
- Configure per-kind formats, access custom-format strings, compression and
  syslog output on the Log Settings page; changes apply without restarting.
- Render one fixed sample entry for the selected kind and format without
  writing to a log or contacting a sink.
- Export filtered log entries by UTC time range, case-sensitive raw-line query
  and entry limit. Text and CEF preserve stored lines; JSON is NDJSON.
- Generate Fail2ban filter and jail files for operators to copy and install.
  The server never installs or changes Fail2ban or firewall configuration.
- Download logs as files and clear eligible old logs; audit logs stay
  append-only.

**Log Levels:**
- **DEBUG** - Detailed debugging information
- **INFO** - General informational messages
- **WARN** - Warning messages (non-critical)
- **ERROR** - Error messages (failures)

### Metrics

Monitor system performance and usage.

**Metrics Displayed:**
- API request rate (requests/minute)
- Response time percentiles (p50, p95, p99)
- Cache hit/miss ratio
- Database query performance
- Memory usage over time
- Active WebSocket connections
- GeoIP lookup performance
- External API call statistics

**Charts:**
- Request rate over time
- Response time distribution
- Memory usage timeline
- Cache performance
- Top API endpoints
- Geographic distribution of requests

The Metrics page's settings form works without JavaScript. Its no-JavaScript links open the
registered-metrics listing and the Prometheus, JSON, or OpenMetrics export through the
session-authenticated admin web routes. Prometheus, Grafana, and Loki use separate `mtr_`
bearer tokens stored in `secrets.yml`; missing tokens are generated at startup and masked in the
settings page. **Allow unauthenticated access** skips token checks for all three services and is
intended only for endpoints protected by a firewall or proxy.

### Scheduler

The built-in scheduler always runs; there is no switch to turn it off and no external cron is used.
The page at **Scheduler** lists every task with its status, schedule, last run and next run, all
shown in the scheduler timezone. It works without JavaScript: every button is a plain form.

**Built-in tasks:**
- **SSL Renewal**, **Session Cleanup**, **Token Cleanup**, **Log Rotation**, **Health Check**,
  **Tor Health**, **I2P Health** and **Cluster Heartbeat** are critical and can never be disabled
- **GeoIP Update**, **Blocklist Update**, **CVE Update**, **Update Check** and **Backup Daily** can
  be disabled
- **Backup Hourly** is an hourly incremental and is disabled by default
- Weather, earthquake, hurricane and notification tasks run on their own schedules

**Task actions:**
- Run a task immediately
- Enable or disable a task (critical tasks cannot be disabled)
- Change a task's schedule: a cron expression, `@hourly`, `@daily`, `@weekly`, `@monthly` or
  `@every 15m`
- Adjust only the settings exposed for that task; backup verification and health-task restart
  behavior are fixed by the task definition
- View a task's last 100 runs, with duration and error text

**Scheduler settings:** the timezone that schedules are evaluated in (default `America/New_York`)
and the catch-up window (default `1h`): a run missed while the server was down is executed at
startup when it was due inside that window. Changes are saved to `server.yml` and applied
immediately, without a restart.

Scheduled task failure emails are limited per task: one is sent when a task starts failing, then
at most one every 24 hours while it continues to fail. A successful run resets the limit, and
retries do not send separate emails. Every run remains in scheduler history, the audit log, and
the server log. The in-memory limit may reset after a restart or when a cluster task moves to
another node.

### Backup & Restore

Create and restore backups.

**Backup Features:**
- Manual backup creation
- Automated scheduled backups
- Optional backup encryption; set or change the password during setup or from the Backup page
- Enabling any `compliance.*` standard makes encryption mandatory; the Backup page requires
  a password before creating backups, and scheduled jobs skip with an audit warning until one is saved
- Backup to local filesystem
- Download backups
- View backup history
- Restore from backup

**Creating a Backup:**

1. Go to **Admin Panel** → **Backup**
2. Click **Create Backup**
3. Wait for backup to complete
4. Download backup file or leave on server

The backup password is encrypted at rest in `{config_dir}/secrets.yml` using the server encryption
key. It is not returned by an API or displayed again. Scheduled backups use the saved password;
restoring an encrypted archive still requires the password to be supplied for that restore.

Backups include configuration, local database files, account credential hashes, every shared
`app_secrets` row (also when the primary database is remote), and any referenced database/cache
TLS files. External manual server certificates are included and their paths are rewritten on
restore. Without a backup password, the archive is unencrypted and its contents are readable by
anyone who obtains the file. Store backups with access controls appropriate for credentials, or
set a backup encryption password before creating one.

**Restoring a Backup:**

!!! danger "Service Interruption"
    Restoring a backup will stop the server and replace all data.
    All current sessions will be terminated.

1. Go to **Admin Panel** → **Backup**
2. Select backup file
3. Click **Restore**
4. Confirm restoration
5. Restart the server after the restore completes

Restoring on the same server replaces its configuration and database state without generating a
new setup token. Restoring to a new server generates a one-time setup token for primary-admin
reauthentication; the existing password and settings remain in the restored database.

### Compliance and breach response

Open **Admin Panel** → **Compliance** to review implementation checks, enable or disable supported
standards, queue a report, and review recorded incidents. The assessment describes configured
controls; it is not a certification. Standards are disabled by default and are saved to
`server.yml` or a `server.d/` drop-in. Enabling any standard also requires encrypted backups; configure the backup
password on the Backup page before creating manual backups or allowing scheduled backups to run.
Assessment requirements, evidence, and remediation guidance use the active page language.

The breach history lists incidents and notification deadlines. From a breach record, Server Admins
can add investigation notes, record containment and remediation, queue affected-user notices, and
download a JSON or Markdown authority report for an enabled standard. The public admin API exposes
the same compliance status and incident operations under
`/api/v1/server/{admin_path}/compliance`; see the [compliance API reference](api.md#server-admin-compliance-api)
for routes and request behavior. API assessment text follows the active request language, while
standard IDs, control IDs, and status codes remain stable. Reports and incident changes are recorded
in the compliance audit trail.

### Notifications

Manage admin panel notifications.

Each notification uses an external ID of `notif_` followed by a ULID. Browser actions
and WebSocket frames use that same ID; database compatibility keys are never exposed.

The **Contact** page (`/server/{admin_path}/contact`) configures Admin, Security, Abuse,
and General contact email and webhook transports, plus the DPO name and email. Its test action sends a sample through
the configured transports. Every webhook request carries an HMAC signature, timestamp,
UUID v7 delivery ID, event type, and project User-Agent. If delivery fails, it retries at
1 minute, 5 minutes, 15 minutes, 1 hour, 6 hours, and 24 hours using the same delivery
ID, then drops the event. Webhook URLs and signing keys are never displayed; read the
signing key from `{config_dir}/secrets.yml` (mode `0600`).

The admin preferences page saves the signed-in administrator's theme (`dark`, `light`, or
`auto`), font size, reduced-motion setting, date format, and time format. Language is managed
separately at `/server/preferences#language`.

**Notification Types:**
- **Success** - Operation completed successfully
- **Info** - Informational message
- **Warning** - Warning or caution
- **Error** - Error or failure
- **Security** - Security-related events

**Display Modes:**
- **Toast** - Pop-up notification (auto-dismiss)
- **Banner** - Top banner (requires dismiss)
- **Center** - Notification center panel

**Features:**
- View notification history
- Mark notifications as read
- Dismiss notifications
- Configure notification preferences
- Enable/disable notification types

### Tor Hidden Service

The Tor settings page is `/server/{admin_path}/network/tor` (**Network → Tor**). When
`tor.enabled` is true (the default) and the Tor binary is available, the server starts its own
hidden service and retains its generated v3 onion address across restarts. The page shows the
service status and address, lets an administrator enable or disable Tor, and can regenerate the
address. The hidden-service backend port is managed by the server; it is not an operator setting.

Public address publication is a separate choice. `tor.expose` defaults to `false`, so the address
is visible only to authenticated administrators. Set it to `true` to publish the address in
autodiscovery, the shared footer, the Help page, and the health response. Turn exposure off to hide
the address from public surfaces without stopping the hidden service. Tor requests stay on plain
HTTP: the onion address is the cryptographic identity, so the server does not redirect overlay
requests to HTTPS or add HSTS.

## Admin Panel Features

### Live Settings Updates

Most settings can be updated without restarting the service:

1. Change setting in admin panel
2. Click **Save**
3. Setting takes effect immediately

Settings requiring restart:
- Listen address/port
- TLS listener settings (`ssl.enabled`, certificate, key, minimum version). Let's Encrypt settings
  and renewal configuration apply at the next issuance or renewal without restarting the server.
- Daemonization and PID-file settings
- Database driver and connection-pool settings (`db.*`)
- Audit log group and file settings, which are prepared before privilege drop

### Audit Trail

All admin actions are logged:

- User created/edited/deleted
- Settings changed
- Backups created/restored
- Domains added/verified/deleted
- System maintenance performed

View audit logs at **Admin Panel** → **Logs** → **Audit**. Each JSONL entry includes
`prev`, the lowercase SHA-256 hash of the preceding exact log line (excluding its
newline). The first entry starts with 64 zeroes; after rotation, the new file starts
from the previous file's final line hash. Startup and rotation verify the chain. A
mismatch produces one critical `security.audit_chain_broken` event with only the file
name and line number; the server continues running. By default, rotation deletes the
closed archive after verification and stores its final hash in `audit.log.chain` so the
next active file remains verifiable. This detects edits, removals, and reordering, but
cannot prevent someone with file access from rewriting the entire chain and checkpoint
and recomputing their hashes.

### Keyboard Shortcuts

| Shortcut | Action |
|----------|--------|
| `Ctrl + K` | Global search |
| `Ctrl + /` | Show shortcuts |
| `Esc` | Close modals/dialogs |
| `g d` | Go to dashboard |
| `g u` | Go to users |
| `g s` | Go to settings |

### Mobile Support

The admin panel is fully responsive and works on:
- Desktop browsers
- Tablets
- Mobile phones (portrait and landscape)

## Security Best Practices

### Admin Account Security

- **Use strong passwords** - At least 12 characters with complexity
- **Passkeys** - Add a WebAuthn passkey as a second factor for admin sign-in
- **Regular password rotation** - Change passwords every 90 days
- **Unique passwords** - Don't reuse passwords from other services
- **Secure password storage** - Use a password manager

### Session Security

- Sessions expire after 7 days of inactivity (configurable)
- Sessions are invalidated on password change
- Logout from all devices available
- Session cookies are HTTP-only and secure

### Access Control

- Only server admins can access `/server/{admin_path}`
- Regular users cannot access admin panel
- Failed login attempts are rate-limited
- Suspicious activity triggers security notifications

### Audit and Monitoring

- Review audit logs regularly
- Monitor failed login attempts
- Check for unusual API activity
- Review user account changes

## Troubleshooting

### Cannot Access Admin Panel

**Problem:** Admin panel shows "Access Denied"

**Solution:**
- Ensure you're logged in as an admin
- Check that admin role is set correctly in database
- Verify session cookie is present

### Forgot Admin Password

**Problem:** The primary admin cannot sign in and has lost the password or API token.

**Solution:**
1. On the server, run `wthr --maintenance setup` as root and confirm the
   selected recovery scope. The `credentials` scope recovers the primary
   admin's password and profile API token together; `mfa` is a separate,
   explicitly confirmed recovery. Other admin and user accounts, data, and
   configuration remain intact.
2. Open the admin URL and enter the one-time setup token on the recovery page.
3. Set a new password for the existing primary admin and retrieve the
   replacement API token.

The `mfa` scope removes the primary admin's TOTP secret, passkeys, recovery
keys, and pending recovery acknowledgements. It preserves the account password,
profile API token, sessions, other accounts, and configuration, and records
`admin.mfa_recovered` in the audit log. MFA recovery does not issue a setup token.

Setup tokens are disclosed only once on an interactive operator terminal. If
the token was not visible, root can rotate a pending token with
`wthr --maintenance setup-token` from an interactive terminal. Rotation stops
after setup completes; the plaintext token is never written to logs or files.

### Settings Not Saving

**Problem:** Changes to settings don't persist

**Solution:**
- Check file permissions on config directory
- Verify database is writable
- Check server logs for errors
- Check the maintenance page for a reported failure and follow its recovery guidance or use the CLI

## Next Steps

- [Configuration](configuration.md) - Manual configuration file editing
- [CLI Reference](cli.md) - Command-line management
- [API Reference](api.md) - Programmatic access
- [Development](development.md) - Contributing to Weather Service
