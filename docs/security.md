# Security

## Authentication

### Admin Authentication

Server Admins sign in at the shared `/server/auth/login` page with their username (or email) and
password (Argon2id). An admin who has registered a passkey (WebAuthn: YubiKey, Touch ID, Windows
Hello or any FIDO2 device) must complete the passkey prompt before the session is created. If no
passkey is registered and TOTP is enabled, the admin must enter a current authenticator code or an
unused recovery code before the session is created.
Passkeys are stored in the `passkeys` table of `users.db`; the authenticator private key never
leaves the device. An unauthenticated request to `/server/{admin_path}` redirects to the login page
(`administration` is the default admin path).

| Flow | Description |
|------|-------------|
| **Sign in** | `/server/auth/login` → account credentials or the operator token; admin MFA is required when enabled → persistent admin session |
| **Register a passkey** | Admin profile → Security → Add a passkey → confirm the current password → follow the browser prompt → save and acknowledge the one-time recovery keys |
| **Enable TOTP** | Admin profile → Security → confirm password → scan QR/manual key → verify code and save ten one-time recovery codes |
| **Recovery codes** | Admin profile → Security; regenerate with a current TOTP code. Each code is stored hashed and consumed once |
| **Register report key** | Admin profile → Security → register or remove an armored OpenPGP public key for encrypted maintainer notifications |
| **Rename or revoke** | Admin profile → Security → rename a passkey, or remove it after confirming the current password |

Passkey registration requires JavaScript for the browser's WebAuthn ceremony. TOTP enrollment is
available as the no-JavaScript alternative. A passkey stays unusable until its one-time recovery
keys are acknowledged and is discarded if acknowledgement does not happen within 15 minutes.

Admin TOTP secrets are encrypted at rest with `security.encryption_key`; recovery codes are
stored only as hashes. Enabling, disabling, or regenerating recovery codes requires a fresh
authenticator or recovery code where applicable.

### User Authentication

Regular user accounts authenticate with **email + password (Argon2id)** and a persistent session
cookie. Users may enroll TOTP or register passkeys from the Security pages after confirming their
current password. Each enrollment returns recovery keys once and stays pending until the user
acknowledges saving them; pending credentials expire after 15 minutes. Only one MFA enrollment can
be pending for an account, so starting TOTP or passkey setup invalidates the previous pending
setup. Passkey IDs are opaque and are not WebAuthn credential IDs.

| Parameter | Value |
|-----------|-------|
| Hash algorithm | Argon2id |
| Time cost | 3 iterations |
| Memory cost | 64 MB |
| Parallelism | 4 threads |
| Hash length | 32 bytes |
| Session validity | 30 days (configurable) |

### Session Tokens

All session tokens are 32 bytes of `crypto/rand`, stored as SHA-256 in the database. The raw token
is returned to the client once (in the `Set-Cookie` header) and never stored in plaintext. Admin
sessions are prefixed `adm:` to distinguish them from user sessions.

---

## Authorization

| Role | Admin Panel | API (authenticated) | API (anonymous) |
|------|-------------|---------------------|-----------------|
| Anonymous | ✗ | ✗ | Read-only weather/public endpoints |
| Regular User | ✗ | Saved locations, subscriptions | — |
| Server Admin | ✓ full access | All endpoints + admin API | — |

In a single-instance installation, Server Admins and Regular Users are stored in separate
`admins` and `users` tables in `users.db`, with admin login sessions in `server.db`. Cluster Mode
stores shared server and user tables in the configured remote database using `srv_` and `usr_`
prefixes. A Regular User account can never be elevated to Server Admin status through normal
user-facing flows.

---

## Rate Limiting

All endpoints are rate-limited with a sliding window: per IP for anonymous requests, and per token
for requests carrying a valid Bearer token, so clients behind a shared IP never throttle one another.
Failed authentication is always counted per IP. The defaults below live under
`limit.*` in `server.yml` or a `server.d/` drop-in and are editable at
`/server/{admin_path}/security/ratelimit`. Rate limiting is always on; the admin
page changes thresholds and windows only.

| Bucket | Default limit |
|--------|---------------|
| Read (GET and other safe methods) | 120 requests / minute |
| Write (POST, PUT, PATCH, DELETE) | 10 requests / minute |
| Health endpoints | 120 requests / minute |
| Global burst across all buckets | 240 requests / minute |
| Strict operator-token and restore actions | 10 requests / 15 minutes |
| Invalid, revoked, or expired Bearer tokens | 5 failures / 15 minutes; locks the IP, including valid-token requests |
| Login | 5 requests / 15 minutes per IP and identifier |
| Password reset | 3 requests / hour per IP |
| Registration | 5 requests / hour per IP |

Counters use Redis/Valkey when configured and are persisted to `server.db` every 30 seconds and at shutdown. Without a shared backend, the in-process sliding-window state is loaded from and flushed to `server.db`. Exceeding a limit returns **HTTP 429 Too Many Requests** with a `Retry-After` header; retry timing is not included in the response body.

### Trusted IP allowlist

The read-only Firewall overview at `/server/{admin_path}/security/firewall` summarizes active rate
limits, blocklists, and GeoIP protections, with links to the pages that manage each list.

Trusted IP addresses and CIDRs are managed at `/server/{admin_path}/security/allowlist` and stored
in `security.allowlist` in `server.yml` or a `server.d/` drop-in. They bypass IP blocklists, rate
limits, and GeoIP country blocking, but never bypass administrator authentication, API token
validation, CSRF protection, path security, or TLS requirements.

Runtime IP blocks are reviewed and managed at `/server/{admin_path}/security/blocked-ips`.
Manual blocks accept an optional duration from one minute through 365 days; omitting it creates a
permanent block. Released and expired blocks remain in history for 90 days by default, configured
with `security.ip_block.history_retention_days` (range 1–3650); the daily `security_cleanup` task
removes only history past that retention period. Active and permanent blocks are never removed by
retention. The explicit expired-block purge removes only unreleased temporary blocks whose expiry
has passed; manually released history is retained. Locked user and administrator accounts are
reviewed separately at `/server/{admin_path}/security/locked-accounts`.

---

## Service Account and Privilege Drop

When the server starts as root (a system service, or a container), it runs a root phase and then
runs as a dedicated account:

1. It creates the `wthr` system user and group when they do not exist. The UID and GID are the same
   value, chosen from 899 downward in the range 200-899 and never one of the reserved
   well-known IDs.
2. It gives that account ownership of the config, data, cache, log, database and backup directories
   and of the per-service PID directory `/var/run/webappsgo/wthr/`.
3. It makes every private path owner-only on every start: `server.yml`, `server.d/`, `ssl/`, `tor/`
   and `i2p/` below the config directory, and `security/` and `tor/` below the data directory,
   with everything inside them (directories `0700`, files `0600`).
4. It binds any port below 1024 while still root, so a service can listen on port 80 without
   running as root.
5. It drops to the service account and checks the drop: the process is no longer root and cannot
   become root again. If the drop fails the server exits instead of continuing as root.

A server started by a regular user skips this phase and keeps its own account. On Windows the
service runs as a Virtual Service Account instead.

## Transport Security

When a server FQDN is configured (non-localhost), wthr automatically obtains and renews a
TLS certificate via Let's Encrypt (ACME HTTP-01 challenge). HTTP traffic is redirected to HTTPS.

Certificates obtained by wthr are stored in `{config_dir}/ssl/letsencrypt/{fqdn}/` as
`fullchain.pem` and `privkey.pem`, and are renewed automatically when 30 days or fewer remain.
Self-signed and operator-supplied certificates live in `{config_dir}/ssl/local/{fqdn}/`
as `cert.pem` and `key.pem` and are never auto-renewed. Explicit certificate paths can be
set in `server.yml` under `ssl.cert_file` and `ssl.key_file`.

---

## Security Headers

Browser pages use the following baseline headers. API routes keep the same content-type and
XSS protections but use stricter framing and referrer policies because they do not render HTML.
The content security policy is built from the configured per-directive policy; in development it
is report-only unless explicitly enforced.

| Header | Value |
|--------|-------|
| `X-Content-Type-Options` | `nosniff` |
| `X-Frame-Options` | `SAMEORIGIN` for browser pages; `DENY` for API responses |
| `X-XSS-Protection` | `1; mode=block` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` for browser pages; `no-referrer` for API responses |
| `Content-Security-Policy` | Configured per directive; defaults include `default-src 'self'`, `script-src 'self'`, and `style-src 'self' 'unsafe-inline'` for browser pages. API responses use `default-src 'none'; frame-ancestors 'none'`. |

---

## CSRF Protection

CSRF protects the browser pages and forms that authenticate with a session cookie. A state-changing
request (`POST`, `PUT`, `PATCH`, `DELETE`) to a frontend page must carry the token (a `crypto/rand`
value with an HMAC signature, set as a cookie and sent back in a hidden `csrf_token` field or the
`X-CSRF-Token` header). A token is replaced on login and logout, and a token that does not verify
(forged, or signed before a rotation) is never accepted.

CSRF never applies to the backend: no `/api/**` route issues, requires or checks a token, whatever
the authentication method. It is also skipped for `Authorization: Bearer` requests, public
endpoints, `GET`/`HEAD`/`OPTIONS`, WebSocket upgrades and paths listed in `web.csrf.exempt_paths`.
A failed check returns `403` with the error code `CSRF_FAILED`. See [Configuration](configuration.md)
for the `web.csrf` settings.

---

## Project Secrets

The server keeps three shared secrets in the `app_secrets` table (`server.db` in single-instance
mode and `srv_app_secrets` in Cluster Mode). Each is 32 bytes from
`crypto/rand`, generated on first start, included in every backup and never logged or returned by
any API:

| Secret | Used for | Rotation |
|--------|----------|----------|
| `installation_secret` | The root secret the security-report ids and the PGP key encryption are derived from | Manual from the admin panel; the previous value stays valid for 7 days |
| `cookie_signing_key` | Signs the session cookies, so a forged or tampered cookie is dropped | Every 90 days; the previous value stays valid for 7 days |
| `csrf_token_secret` | Signs the CSRF tokens | Every 180 days and on every admin password change; the previous value stays valid for one hour |

Backups export every `app_secrets` row to `app_secrets.json`, including previous values during
their grace periods. A restore into SQLite replaces matching rows. A restore into a remote database
imports secrets only when the corresponding rows are absent, preserving live values already shared
with other cluster nodes. This also preserves the secrets needed to decrypt cluster-shared PGP keys
when the primary database is remote.

In Cluster Mode, the project PGP public key and its installation-secret-encrypted private key are
stored in the shared `app_secrets` rows `pgp_pub` and `pgp_priv_enc`. Each node writes its local
key files from those versioned rows at startup and when a row version changes. A join bootstrap
includes both rows, and key generation, import, deletion, and rotation update the pair together.

A rotation writes the previous value first, then the new one, then re-encrypts what depends on it,
so a crash loses nothing. The upkeep task deletes previous values once their grace period has
passed.

For a potentially compromised cluster node, remove it from its own page while its service is still running. Then,
from another live node, rotate `installation_secret` and `security.encryption_key` with
`--maintenance secret rotate {name}`, change the admin password (which rotates
`csrf_token_secret`), and rotate the project PGP keypair from the security page.
`cookie_signing_key` rotates on its 90-day schedule. Cluster secret rotations require a healthy-node
quorum.

The optional scheduled-backup password is separate from these three application secrets. It is
AES-256-GCM encrypted with `security.encryption_key` and stored in `{config_dir}/secrets.yml`.
It is included in backups, never returned by an API, and re-encrypted when the server encryption key
rotates.

**Rotating from the admin panel** always asks for your password, the typed word `ROTATE`, and a
10–500 character reason. Both forms submit to
`POST /server/{admin_path}/security/secrets/{name}/rotate`; the `name` is `installation_secret` or
`encryption_key`. Each rotation writes its named audit event with the reason:

- **Installation secret** (Security > Keypair > *Rotate installation secret*, event
  `security.installation_secret_rotated`): the PGP private key is re-encrypted under the new secret
  and security report links issued before the rotation keep working for 7 days.
- **Encryption key** (Security > Encryption, event `security.encryption_key_rotated`): the key
  `security.encryption_key` is replaced and its `encryption_key_version` incremented. Two-factor
  secrets, security report bodies and contacts, and the scheduled-backup password are re-encrypted immediately. The previous key is
  stored wrapped under the new one and stays valid for 30 days. A second rotation is refused while any
  row is still readable only with the previous key, and a re-encryption that a crash interrupted is
  finished at the next start. The API is `GET /api/v1/server/{admin_path}/security/encryption`; secret
  rotation is available through the admin form and maintenance CLI. After an upgrade that first
  enables cookie signing, every existing session cookie is
unsigned and is treated as logged out, so users and admins sign in once more.

---

## Operator Token

The operator token is one global credential for the `/debug/*` endpoints and operator-only
operations. It is a server setting, not a user account.

- It is `server.token` in `secrets.yml`: `adm_` followed by 32 random base62 characters. It is
  generated on first start when the key is absent or empty, saved with mode `0600`, and printed
  once as `Admin token (shown once): adm_...` immediately after the startup banner.
- Only `SHA-256(server.token)` is kept in memory. A presented token is hashed and compared in
  constant time. The raw value is never logged, returned by an API, or included in a backup export.
- Send it as `Authorization: Bearer adm_...`. `--debug` turns the debug endpoints on; it never
  replaces the token.
- `GET /debug/components` renders the shared and weather component gallery in dark/light themes
  and left-to-right/right-to-left directions for browser review.
- The pprof command-line endpoint and the `cmdline` value in expvar expose only the binary name;
  process arguments are not returned.
- The **Security** admin page shows it masked. **Regenerate operator token** is a CSRF-protected
  web action at `POST /server/{admin_path}/security/token/regenerate`. It reauthenticates with the
  current session method (`current_password` or `server_token`) and requires TOTP when enabled,
  records `security.operator_token_regenerated`, shows the new value once, and immediately disables
  the previous value. The plaintext is never returned by an API response.
- You can also blank `server.token` in `secrets.yml` and restart to get a new value.
- A nonempty token with the wrong format is preserved and fails closed. Startup logs one error naming
  `server.token` without its value, and health reports `degraded_reasons: [server_token_invalid]`.

If `secrets.yml` cannot be read or parsed, the server never replaces it with
defaults. A running process keeps the last valid secrets it loaded; a process
with no valid copy treats every secret as unavailable and disables operator
authentication. It does not generate or persist replacement credentials while
the file is unreadable. Health reports
`degraded_reasons: [secrets_unreadable]`, and one error names the file and line
without logging its contents. Repair the file and reload configuration or
restart the server.

---

## CORS

One policy covers every route, pages and API alike. The allow-list is built on each request, in
this order:

1. `web.cors`: the origins listed there. An empty value turns CORS off. The shipped default `*`
   means "unset" and lets the next steps run.
2. The `DOMAIN` environment variable: each hostname is added as an `https://` origin.
3. Hostnames seen in `X-Forwarded-Host` from a trusted proxy.
4. If none of those produced a list: `*`.

Cookies and credentials (`Access-Control-Allow-Credentials: true`) are sent only to an origin that
is on an explicit list, never with `*`. A preflight request gets the CORS headers and a `204`.
Edit the setting under **Web** in the admin panel, where a preview shows the headers it produces.

---

## Input Validation

All input — URL parameters, request bodies, form fields, headers — is validated server-side before
use. Client-side validation is for UX only; the server never trusts client-supplied data.

Database queries use parameterized statements exclusively. String concatenation in SQL is never used.

---

## Audit Logging

Security-relevant events are written to the audit log:

- Admin login / logout / failed login
- Admin passkey registration and removal
- User registration, login, logout, failed login
- Password and email changes
- Settings changes (admin panel)
- Backup and restore operations
- Rate-limit blocks

Audit logs are append-only and never contain raw credentials or tokens. Every JSONL row
has a `prev` field containing the lowercase SHA-256 of the preceding exact line without
its newline. The first row uses 64 zeroes, and rotation anchors the new log to the final
hash of the preceding file. With the default `keep: none`, the archive is deleted after it
is verified and its final hash is stored in the small `audit.log.chain` checkpoint. The
server verifies the active file at startup and the closed file during rotation. It emits
one critical `security.audit_chain_broken` event containing only the affected filename and
line number if verification fails, then continues appending. The chain is tamper-evident,
not tamper-proof: an actor able to rewrite the whole file and checkpoint can recompute the
hashes. Forward logs to a separate machine when that threat is in scope.

---

## Well-Known & Public Endpoints

| Path | Purpose |
|------|---------|
| `/.well-known/acme-challenge/` | Let's Encrypt HTTP-01 ACME challenge (automatic TLS) |
| `/.well-known/security.txt` | RFC 9116 security contact and disclosure policy; see [Security Reporting](#security-reporting) |
| `/.well-known/llms.txt` | Generated AI-agent discovery document; also available at `/llms.txt` |
| `/.well-known/change-password` | Redirects signed-in users to password settings and other visitors to password recovery; sends `Cache-Control: no-store` |
| `/.well-known/pgp-key.asc` | Project PGP public key; returns `404` until a keypair exists |
| `/server/healthz` | Health status — content-negotiated (HTML for browsers, JSON for `Accept: application/json`, text for curl and wget) |
| `/api/{api_version}/server/healthz` | API health status — JSON by default, text via standard API text rules |
| `/api/healthz` | Unversioned alias for machine-friendly versionless probing |
| `/metrics` | Prometheus-compatible metrics (configurable auth) |

The well-known namespace contains only implemented standards and protocol entries. Optional
entries such as OAuth protected-resource metadata are present only when the corresponding feature
is configured; unsupported or unknown `/.well-known/*` paths return `404` and never expose a
directory listing.

Metrics authentication uses separate `mtr_` bearer secrets for Prometheus, Grafana and Loki.
The values live in `{config_dir}/secrets.yml`, are compared in constant time, and never
authenticate API or admin requests. Missing service tokens are generated at startup. The
unauthenticated-access option bypasses all three tokens and is safe only behind a firewall or
equivalent network control.

---

## Security Reporting

Vulnerabilities in a running instance are reported through the coordinated-disclosure pipeline.
Everything is derived from live configuration; there is nothing to edit.

| Page | Purpose |
|------|---------|
| `/.well-known/security.txt` | RFC 9116 file. `Contact` lines in preference order: the repository's private vulnerability reporting URL (`web.security.report_url`), the report form `/server/contact?security_id={id}`, then the `mailto:` address. Also `Policy`, `Acknowledgments`, `Expires` and, once a keypair exists, `Encryption` |
| `/server/security` | Human-readable version of the same information with reporting instructions |
| `/server/security/policy` | Disclosure policy (editable in the admin panel, default text with safe-harbor language) |
| `/server/security/thanks` | Hall of fame; each credit follows the researcher's own preference (real name, handle, anonymous or none) |
| `/server/security/report/{tracking_id}?token=...` | Researcher status page behind a one-shot token emailed to the researcher |

**The report form.** `/server/contact?security_id={id}` switches the contact form to security mode
(fields: PGP key, affected component and endpoint, severity, summary, steps to reproduce, impact,
suggested fix, CVE request, disclosure window, credit preference, agreement). The id is
`HMAC-SHA256(installation_secret, floor(unix_seconds / 172800))`, first 16 hex characters. It rotates
every 48 hours and the current and previous values are accepted. An invalid or expired id silently
falls back to the normal contact form; only the first 8 hex characters of its SHA-256 are logged.
`GET /api/v1/server/contact?security_id={id}` returns the security field list, including the
`required_when` and `max_length_when` rules the server enforces, and `POST /api/v1/server/contact`
with the same `security_id` uses two steps: `step=submit` verifies the signed form token and CAPTCHA
and returns a review without storing or notifying; `step=confirm` repeats the fields with the
signed `review_token` and `confirmed: true`, then stores the encrypted report and sends notifications.
The HTML form follows the same review flow without requiring JavaScript. A honeypot hit receives the
same review and success responses while storing and sending nothing.

**Storage.** A report body and the researcher's contact are encrypted before they are stored: with
the project PGP key when one exists, otherwise AES-256-GCM with `security.encryption_key`.
Plaintext is never written to disk or to a log. The status link works once per day and stops working
30 days after the report is closed; closed reports are deleted `security.reports.retention_days`
(default 365) after closing. Maintainer notifications contain the report only when PGP-encrypted to
each active admin who registered a personal public key in their profile. If no active admin has
registered a key, each active admin with an email address receives an AES-256-GCM-encrypted
attachment and a warning that it must be decrypted with the configured server encryption key. The
researcher email carries only the tracking id and status link, encrypted to the researcher's key
when one was given.

**Admin panel.** `/server/{admin_path}/security/reports` lists and updates reports (status moves
forward only), `/security/policy` edits the policy, `/security/thanks` manages the hall of fame and
`/security/keypair` generates, rotates, publishes, exports, imports and deletes the keypair. Viewing a
report, exporting the private key and the other sensitive actions are written to the audit log; the
sensitive actions ask for the admin password again.
