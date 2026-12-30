# API Reference

Weather Service provides a RESTful JSON API for accessing weather data, managing locations, and more.

The route examples below include project endpoints whose IDEA.md contracts are
incomplete and which are not currently mounted. Only operations present in the
generated OpenAPI document are available; an endpoint absent from that document
must not be treated as supported.

## Base URL

`/api/v1`

For runnable examples, replace `YOUR_SERVER` with the base URL of your deployed
instance. These examples do not use the project's official website as a server.

The canonical versioned API root is `GET /api/v1`. It returns the same discovery
envelope and schema as `GET /api/autodiscover`. The trailing-slash path
`/api/v1/` is not a route; it redirects with `301` to `/api/v1`.

## Authentication

Most endpoints are public and don't require authentication.

Tokens are presented one way on every API route: `Authorization: Bearer {token}`. Other
headers (`X-API-Key`, `X-Auth-Token`, Basic, Digest) and a `?token=` query parameter are
ignored, so a request that uses them is anonymous. A missing, invalid, expired or revoked token
returns `401` with `WWW-Authenticate: Bearer realm="wthr"` (plus `error="invalid_token"` for an
invalid, expired or revoked token). A valid token without the needed scope returns `403`.

Browser sessions use a cookie; the API never needs or checks a CSRF token.

### Authentication Flow

1. **Login** - `POST /api/v1/server/auth/login` with `identifier` and `password`.
2. **Complete 2FA when requested** - submit `partial_token` and `two_factor_code` to
   `POST /api/v1/server/auth/2fa` (or use the passkey challenge and verification routes).
3. **Access protected endpoints** - send the returned `data.token` as
   `Authorization: Bearer {token}`. API login and 2FA completion never set cookies.
4. **Revoke the login token** - remove it from the caller's token list when it is no longer
   needed; each successful API login issues a separate, revocable token.

### Regular-user invitations and activation

These routes are part of the project's required PART 34 implementation. The
`user.registration.mode` setting controls public self-registration; admin
invitations and direct account creation remain available in either mode.
Admin-created accounts do not receive an administrator-set password. `POST
/api/v1/server/{admin_path}/users` accepts `username`, `email`, and optional
`role` (`admin`, `moderator`, or `user`; default `user`), creates a pending account, and sends a one-time activation link when
SMTP is available. Its `201` response includes a masked email, `pending_activation`
status, delivery status, and the copyable `activation_url` when email delivery
is unavailable. `GET /api/v1/server/auth/activate/{token}` validates without
consuming the link; `POST` accepts `{ "password": "…" }` and atomically sets
the password and consumes the activation token.

Administrator user-list and moderation responses expose only the documented
privacy-safe fields. User email addresses are masked, and responses omit
notification email, phone, private profile settings, and client IP addresses.
The moderation detail endpoint returns up to 20 successful or failed login
timestamps and daily API request totals for the previous 30 days.

Admins can also issue single-use links bound to an administrator-selected
username with `POST /api/v1/server/{admin_path}/users/invites`. The JSON body
accepts `username`, optional `role` (default `user`), and optional future RFC3339
`expires_at`; the response returns the invite code and URL once. The list and
detail responses never reveal token hashes. `GET
/api/v1/server/auth/invite/user/{token}` validates the invite without consuming
it and returns its fixed username and expiry. `POST` accepts `{ "email": "…",
"password": "…" }`; it atomically consumes the invite and creates the account.
When email verification is required and SMTP is available, the new account
remains pending until the verification link is used. Otherwise it becomes active.

### Server Admin invitations

`GET /api/v1/server/auth/invite/server/{token}` validates an anonymous admin
invite and returns `{ "valid": true, "expires_at": "…" }` when valid. Invalid,
expired, exhausted, and revoked tokens share the same `404 INVALID_INVITE`
response. `POST` accepts `{ "username": "…", "email": "…", "password": "…" }`;
the invite has no recipient identity, and each successful use creates an admin
with the submitted identity while atomically consuming one use. Creation uses
`POST /api/v1/server/{admin_path}/admins/invite` with optional `expires_at` and
`max_uses` (`1` by default, `0` for unlimited use); it returns the invite URL
once. The URL is never logged, and invite listing never returns the URL or its
token hash. Each administrator can list and revoke only invites they created.

### GraphQL API

GraphQL is query-only at `POST /api/v1/server/graphql`; `GET` accepts a `query` and optional
`variables` and `operationName`. The unversioned `/api/graphql` route serves the same handler.
Only public reads are exposed. The `Query` fields are mapped from the public-read rows in
`IDEA.md`; versioned fields take `apiVersion: String!` plus the route's path and query arguments.
Successful fields return the REST response's `data` value without the REST `{ok, data}` envelope.
Queries are limited to a complexity score of 1,000; requests above the limit return HTTP 422
with the `COMPLEXITY_LIMIT_EXCEEDED` error code.
Execution errors use `errors[].extensions.code` for the REST error code and
`errors[].extensions.status` for the REST HTTP status. GraphQL execution responses use HTTP 200;
authentication, throttling, and malformed requests that fail before execution retain their HTTP
status and canonical API error body. The committed `schema.graphql` and OpenAPI JSON are generated
candidates and are checked for drift during builds, tests, and provider workflows.

### Server Admin email template tests

`POST /api/v1/server/{admin_path}/email/templates/{name}/test` sends one real test message
using the saved/default template or the optional unsaved `subject` and `body` values. The JSON
body requires a valid `to` address. Sample values are substituted and the subject is prefixed
with `[TEST]`. Success returns `sent_to`, `template`, and `subject`; invalid values return `422`,
and unavailable SMTP returns `503`. Successful sends write the `email.template_test` audit event.
The session-authenticated form route is `POST /server/{admin_path}/email/templates/{name}/test`;
it submits the current editor fields and defaults the recipient field to the signed-in admin's
email address. Previewing is separate and never sends mail: `POST
/api/v1/server/{admin_path}/email/templates/{name}/preview` accepts optional unsaved `subject` and
`body` values and returns the rendered `template`, `subject`, and `body`; the session-authenticated
form route `POST /server/{admin_path}/email/templates/{name}/preview` answers with the editor and
rendered preview at status `200`, without saving either value.

### Server discovery

`GET /api/autodiscover` is the unversioned discovery endpoint used by clients
before they know the API version. It returns the standard JSON envelope:

```json
{
  "ok": true,
  "data": {
    "name": "wthr",
    "version": "1.2.3",
    "api": { "current_version": "v1" },
    "urls": ["https://weather.example"],
    "cli_versions": {},
    "cli_min_version": ""
  }
}
```

`urls` lists public origins, with the request origin first and duplicates
removed. Tor and I2P addresses never appear in that list. The `onion` and `i2p`
fields are included only when the corresponding overlay is enabled and its
operator exposure setting is on. A Tor or I2P request receives no clearnet
origins in `urls`. `cli_versions` contains available CLI platform versions and
their SHA-256 checksums; an empty map means no downloadable CLI versions are
available. `cli_min_version` is empty when the server enforces no minimum.
Discovery publishes no settings or configuration schema. The CLI carries its
own configuration.

The versioned API root has the same envelope and discovery data. API clients
can read `data.api.current_version` before constructing versioned request URLs.

### Server information endpoints

| Route | Description |
|-------|-------------|
| `GET /api/v1/server/about`, `/privacy`, `/terms`, `/help` | Page content as JSON |
| `GET /api/v1/server/help/mcp` | How to connect an MCP client; this help endpoint is always available |
| `GET /api/v1/server/dpo` | Data protection officer contact: `name`, `email`, `privacy_url` |
| `GET /api/v1/server/security` | Security contacts, expiry, PGP state, policy and thanks links |
| `GET /api/v1/server/security/policy` | Disclosure policy (`policy`, Markdown) |
| `GET /api/v1/server/security/thanks` | Acknowledgments (`entries`) |
| `GET /api/v1/server/contact` | Contact form description: conditional `fields`, offered `types`, a fresh `form_token`, `captcha` (`{provider, captcha_id, question}` for the built-in challenge; provider configurations also include a built-in `fallback`), `security_url`, and `abuse_email` |
| `POST /api/v1/server/contact` | Two calls: `step=submit` sends the fields, `form_token`, and one CAPTCHA proof and returns `review: {type, email, subject}`, `review_token`, and `confirm_after_seconds` without delivery; `step=confirm` repeats the fields with that token and `confirmed: true`, then delivers. A valid `security_id` selects the coordinated-disclosure fields and follows the same review flow. |
| `GET /api/v1/server/preferences/sync` | Portable guest-preference export as JSON, text, or an HTML sync page, depending on `Accept` |
| `GET /api/v1/server/preferences/sync/import` | Import preferences from URL query parameters or a `code` |
| `POST /api/v1/server/preferences/sync` | Import preferences from submitted form/query values or a `code` |
| `GET /api/v1/server/auth/check` | Token check: `200` with `{"kind": "operator" \| "owner" \| "user"}` for a valid `Authorization: Bearer` token, `401` otherwise; no side effects, the token is never echoed |
| `POST /api/v1/server/mcp` | MCP endpoint (Streamable HTTP); aliases `/api/mcp` and `/mcp` |

### Public browser report endpoints

These anonymous telemetry endpoints accept browser reports and return `204 No Content` for
supported media types, including malformed payloads. Unsupported media types return `415`,
unknown report names return `404`, and unsupported methods return `405`. Requests share a
per-IP rate limit across report types. The server allow-lists and sanitizes report fields before
appending them to the operational log; it never writes report data to the application database
or returns report content to the caller. Security logs and per-IP rate limits retain the real
client address; access is controlled through log permissions and retention.

| Route | Content type | Log event and file |
|-------|--------------|--------------------|
| `POST /api/v1/server/reports/csp` | `application/csp-report` or `application/reports+json` | `security.csp_violation` in `security.log` |
| `POST /api/v1/server/reports/nel` | `application/reports+json` | `security.browser_report` in `security.log` |
| `POST /api/v1/server/reports/deprecation` | `application/reports+json` | `security.browser_report` in `server.log` |
| `POST /api/v1/server/reports/intervention` | `application/reports+json` | `security.browser_report` in `server.log` |
| `POST /api/v1/server/reports/crash` | `application/reports+json` | `security.browser_report` in `server.log` |
| `POST /api/v1/server/reports/error` | `application/json` | `security.browser_report` in `security.log` |
| `POST /api/v1/server/reports/default` | `application/reports+json` | `security.browser_report` in `server.log` |

Operators review sanitized entries in the authenticated Admin Log Viewer using the `q`,
`since`, and `until` filters. There is no separate reports page.

### User data requests

Fresh identity verification is session-bound and expires after 15 minutes. Users with two-factor
authentication enabled must also provide a current TOTP code, unused recovery key, or passkey
assertion. A successful `POST /api/v1/users/reauthenticate` issues one proof for a single request.
Passkey reauthentication uses `POST /api/v1/users/reauthenticate/passkey/challenge` before the
proof request.

| Route | Description |
|-------|-------------|
| `POST /api/v1/users/data/export` | Queue the caller's export; returns `202` with `request_id` and `status_url` |
| `GET /api/v1/users/data/requests/{request_id}` | Read the caller's request state |
| `GET /api/v1/users/data/export/{id}` | Download the caller's ready export |
| `POST /api/v1/users/data/delete` | Queue account deletion after `{"confirm":true}` and fresh identity verification; returns a one-time status capability |
| `POST /api/v1/users/data/delete/{request_id}/cancel` | Cancel a queued deletion after fresh identity verification |

Exports contain only the authenticated user's profile and owned records, are encrypted at rest,
and expire seven days after readiness. Deletion has a 24-hour cooling-off period. The one-time
status capability is accepted only through the CSRF-protected form at
`GET/POST /users/data/requests/{request_id}/status`; it is not placed in a URL.

### Server Admin logging settings and exports

The logging settings routes use the administrator Bearer token and the standard
JSON envelope. `GET /api/v1/server/{admin_path}/logs/settings` returns
`data.log` with the configured format keys, access custom formats, compression,
and syslog settings, plus `data.allowed_types`. TLS file fields reveal only the
configured filename. `PATCH` accepts a partial object under `log`; unknown or
invalid keys return `422 VALIDATION_FAILED` naming the field and do not change
configuration. Successful changes take effect without a restart and write a
`config.updated` audit event with key names only.

`GET /api/v1/server/{admin_path}/logs/{type}/export` accepts `format` (`json`,
`text`, or `cef` for security logs configured as CEF), UTC RFC 3339 `since` and
`until`, case-sensitive raw-line substring `q`, and a `limit` from 1 to 100000.
Text and CEF exports preserve each stored line. JSON is NDJSON with one object
per entry: `{ "time": "RFC 3339 UTC", "line": "raw stored line" }`; stored JSON
entries use `entry` in place of `line`. Responses are attachments with
`Cache-Control: no-store`; exports larger than 100 MiB return `413`.
`log.exported` records the type, filters and entry count.

`GET /api/v1/server/{admin_path}/logs/security/fail2ban` generates filter and
jail text only. `?part=filter` and `?part=jail` download the individual files;
the route returns `409` unless the security format is Fail2ban. The server
never installs or changes Fail2ban or firewall configuration.

`POST /api/v1/server/{admin_path}/logs/test-format` accepts `kind`, `type`,
and optional `custom`, renders one fixed sample using documentation address
`192.0.2.1`, and returns `kind`, `type`, and `line`. It writes no log entry and
contacts no sink.

### Server Admin database settings

`PUT /api/v1/server/{admin_path}/settings/database` replaces the database
connection settings for the next start. Its JSON body uses flat typed fields:
`driver`, `url`, `token`, `host`, `port`, `name`, `username`, `password`, and
`ssl_mode`. Supported drivers are `sqlite`, `libsql`, `postgres`, `mysql`
(including MariaDB), and `mssql`. `url` is required for libSQL and optional for
the other drivers. A secret omitted or submitted as an empty string is
preserved; `null` clears it. Passwords and tokens are stored in `secrets.yml`
and never returned. A successful save returns the standard success envelope
with `data: { "saved": true, "restart_required": true, "driver": "…" }`.
Validation errors return `422 VALIDATION_FAILED` with the field name. Saving
does not migrate data or change the running database.

`POST /api/v1/server/{admin_path}/settings/database/test` accepts the same
fields, tests the submitted connection without saving it, and returns
`200 { "ok": true }` on success. A failed test returns a generic
`422 VALIDATION_FAILED`; credentials and driver errors are not included.

### Server Admin database maintenance

`POST /api/v1/server/{admin_path}/database/vacuum` enqueues a one-off
`database_vacuum` maintenance task for local SQLite databases and returns `202 Accepted`.
The request does not run `VACUUM`; the disabled-by-default scheduler task performs it in the
background outside a transaction. The route is unavailable for remote databases.
Remote database requests return `409 Conflict`; if the SQLite maintenance scheduler is not
available, the route returns `503 Service Unavailable` in the standard API error envelope.

### Server Admin URL detection settings

Both routes require a Server Admin Bearer token. The `GET` response returns the nested
`server.url_detection` and `server.public_origin` settings, plus readonly `detected_domains` and
`inferred_wildcard` values. `PATCH` accepts a partial JSON object with those writable settings;
unknown or readonly keys return `400`, and invalid values return `422` with the field name. A
`public_origin` must be an absolute origin without a path, query, fragment, or userinfo. Clearnet
origins require HTTPS; HTTP is accepted only for loopback, private, and overlay hosts. Clearing
`public_origin` restores the `DOMAIN` fallback and the request-independent scheme resolution.

| Method and route | Description |
|------------------|-------------|
| `GET /api/v1/server/{admin_path}/url/settings` | Read URL detection settings and learned domain state |
| `PATCH /api/v1/server/{admin_path}/url/settings` | Update URL detection policy or public origin |

The browser settings page is `GET /server/{admin_path}/url` and its CSRF-protected form submits
to `POST /server/{admin_path}/url`.

### Server Admin compliance API

These routes are mounted at `/api/v1/server/{admin_path}/compliance` and require a Server Admin
Bearer token. The configured `admin_path` replaces the placeholder. Compliance standards are
disabled by default. Report generation is queued and returns `202 Accepted`; poll its report route
until it returns the completed JSON report. Breach reports support `format=json` or `format=md` and
an enabled standard selected with `authority`. Human-readable assessment text follows the active
request language; standard IDs, control IDs, and status codes remain stable.

| Method and route | Description |
|------------------|-------------|
| `GET /api/v1/server/{admin_path}/compliance` | Read enabled standards, control assessment, and breach count |
| `GET /api/v1/server/{admin_path}/compliance/standards` | List available standards and enabled state |
| `PATCH /api/v1/server/{admin_path}/compliance/standards` | Enable or disable a standard |
| `POST /api/v1/server/{admin_path}/compliance/report` | Queue a report for all enabled standards or the requested enabled `standard` |
| `GET /api/v1/server/{admin_path}/compliance/report/{report_id}` | Poll a queued report or download its completed JSON snapshot |
| `GET /api/v1/server/{admin_path}/compliance/audit` | List compliance audit events |
| `GET /api/v1/server/{admin_path}/compliance/breaches` | List breach records |
| `POST /api/v1/server/{admin_path}/compliance/breaches` | Record a breach |
| `GET /api/v1/server/{admin_path}/compliance/breaches/{breach_id}` | Read a breach |
| `PATCH /api/v1/server/{admin_path}/compliance/breaches/{breach_id}` | Update investigation details and status |
| `GET /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/affected` | List affected users |
| `GET /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/timeline` | Read the breach timeline |
| `GET /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/report` | Download an authority report using `authority` and `format` query parameters |
| `POST /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/investigate` | Start or update investigation |
| `POST /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/contain` | Mark a breach contained |
| `POST /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/notify` | Queue affected-user notifications |
| `POST /api/v1/server/{admin_path}/compliance/breaches/{breach_id}/resolve` | Resolve a breach with root-cause and remediation details |

The admin Contact API reads, patches, and tests role-specific recipient settings.
`GET` omits webhook signing secrets; `PATCH` accepts only canonical `contact.*`
keys and returns `422` for an unknown key.

| Method and route | Description |
|------------------|-------------|
| `GET /api/v1/server/{admin_path}/contact` | Read contact recipient emails, DPO details, and webhook URLs |
| `PATCH /api/v1/server/{admin_path}/contact` | Update canonical contact recipient, DPO, and webhook URL settings |
| `POST /api/v1/server/{admin_path}/contact/test` | Send a sample notification through every configured transport for `role` |

### First-run setup API

Every setup API request requires `Authorization: Bearer <setup-token>`; the
token is checked on every call and remains valid until setup completes. Setup
has no session. The pending primary-admin row, token hash, and durable step
progress are stored before completion. The pending admin cannot sign in and
its API token cannot authenticate until the final transaction activates the
account. API token disclosure acknowledges the token step; the web wizard
requires the `token_ack` checkbox on the configuration form and issues a
replacement token if the acknowledgement is missing. A repeated token step
rotates an unacknowledged token and never returns the previous plaintext.

The three TOTP routes are setup-scoped and use the setup Bearer credential in
place of a current-password check. The web wizard posts to matching
CSRF-protected HTML routes and carries the setup token in a hidden field,
except for the initial token-entry POST, which uses the entered token as its
credential and has no CSRF field.

| Method and route | Request | Response |
|------------------|---------|----------|
| `GET /api/v1/server/{admin_path}/setup` | No body; setup Bearer token | Durable per-step `done`/`pending` status |
| `POST /api/v1/server/{admin_path}/setup/verify` | No body; setup token in `Authorization` | Verified setup status |
| `POST /api/v1/server/{admin_path}/setup/recovery` | `password`; credentials-recovery setup token in `Authorization` | New profile token disclosed once; `409 SETUP_STEP_ORDER` unless credentials recovery is pending |
| `POST /api/v1/server/{admin_path}/setup/account` | `username`, `email`, `password`, `confirm_password` | Pending primary admin; no session is created |
| `POST /api/v1/server/{admin_path}/setup/token` | No body | One-time API token disclosure; API response acknowledges the step |
| `POST /api/v1/server/{admin_path}/setup/config` | Server-config fields: `app_name`, `domain`, `mode`; no timezone or skip field | Saved configuration and step status |
| `POST /api/v1/server/{admin_path}/setup/security` | `backup_password`, `confirm_password`, `two_factor` | Saved security choice; enrollment remains pending until TOTP recovery-key acknowledgement when enabled |
| `POST /api/v1/server/{admin_path}/setup/totp/setup` | No body | Pending TOTP secret and QR payload |
| `POST /api/v1/server/{admin_path}/setup/totp/verify` | Six-digit `code` | One-time recovery keys and opaque `acknowledgement_id`; TOTP remains pending |
| `POST /api/v1/server/{admin_path}/setup/totp/recovery-keys/ack` | `acknowledgement_id`, `acknowledged: true` | Confirmation that TOTP is active |
| `POST /api/v1/server/{admin_path}/setup/services` | HTTPS/TLS fields only | Saved TLS configuration and step status |
| `POST /api/v1/server/{admin_path}/setup/complete` | No body | Completes setup only when all steps and acknowledgements are done; otherwise `409 SETUP_STEP_ORDER` with pending steps |

A step whose prerequisites are incomplete returns `409 SETUP_STEP_ORDER`.
Configuration, security, and services may be saved again until completion;
the account step cannot be repeated. Completion activates the primary admin
atomically, then removes the setup-token file. The web completion action
returns `303` to `/server/auth/login` and creates no session.

The contact form checks the signed, single-use `form_token` and CAPTCHA on the first call only.
The built-in challenge is the default (`captcha_id` plus `captcha_answer`); with `recaptcha` or
`hcaptcha` configured, send the provider token as `captcha_response`. The second call does not
repeat CAPTCHA: the signed review token binds the confirmed values. Origin checks apply to browser
form posts; the JSON API is not subject to browser-origin checks. Content, link, rate, duplicate,
and honeypot rules run before delivery. Failed validation returns `400 VALIDATION_FAILED`; rate
limits return `429` with `Retry-After`.

Contact field limits count Unicode characters after trimming: `name` 100, `email` 254,
`subject` 200, `message` 5000.

### Fixed-format files

These routes are plain `GET` and `HEAD` files with no content negotiation, built per request with
absolute URLs for the origin the client used.

| Route | Content-Type | Description |
|-------|--------------|-------------|
| `/robots.txt` | `text/plain` | Generated from `web.robots.allow` and `web.robots.deny`, with the `Sitemap:` line |
| `/sitemap.xml` | `application/xml` | Public frontend pages that `robots.txt` allows; always served |
| `/sitemap-{n}.xml` | `application/xml` | One numbered sitemap file when the URL set exceeds 50,000 entries; otherwise `404` |
| `/feed.xml` | `application/atom+xml` | Atom 1.0 feed of the most recent earthquakes (magnitude 2.5 and above); always served |
| `/rss.xml` | `application/rss+xml` | The same items as RSS 2.0; always served |

Both feeds carry `ETag` and `Last-Modified`, answer `304` to a matching conditional request and set
`Cache-Control: public, max-age=300`. The number of entries (`server.seo.feed.max_items`, 1 to 200,
default 50) and the feed title (`server.seo.feed.title`) are set in the admin panel under Web.

## API Endpoints

### Admin profile report key

These authenticated self-service routes use the admin username in the path:

| Method and route | Description |
|------------------|-------------|

The key is public material and is used to encrypt maintainer security-report notifications sent to
the registering admin.

### Admin profile token

`GET /api/v1/server/{admin_path}/{admin_username}/profile/token` returns metadata for that
admin's named `profile` token, with the value masked; it returns `404` until the token exists.
`POST` creates the token or rotates that same row in place. It requires `current_password` and,
when a second factor is enrolled, either `totp_code` or a passkey assertion. A passkey assertion
starts with `POST /api/v1/server/{admin_path}/{admin_username}/profile/security/reauthenticate/passkey/challenge`,
which returns a five-minute `challenge_id` and WebAuthn `public_key` options bound to the current
admin token. The web profile uses the matching CSRF-protected form route. The new value is returned once with `Cache-Control: no-store`
and `Referrer-Policy: no-referrer`; the previous value stops working immediately and other admin
tokens are unchanged.

The passkey challenge requires an authenticated admin, is bound to that exact API token or web
session, and is consumed by the profile-token or recovery-key operation. The request credential is
verified against its stored session data, origin, RP ID, and registered passkeys.

### Admin API token registry

These routes list and manage only the authenticated admin's own tokens. Listing returns metadata
without token values. Revoke returns `204`; a missing token and a token owned by another admin both
return `404`. Rotation keeps the token row and its name, scopes, and expiry policy, invalidates the
old value immediately, and returns the replacement value once with `Cache-Control: no-store`.
Login tokens are included with `name: "login"` and `is_login_token: true`; they are individually
revocable through the same delete route and do not replace the named `profile` token.
The CSRF-protected browser forms are `POST /server/{admin_path}/security/tokens/{token_id}/revoke`
and `POST /server/{admin_path}/security/tokens/{token_id}/rotate`; rotation shows the replacement
once. New or regenerated `profile` tokens are issued only through the admin profile-token action.

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/server/{admin_path}/security/tokens` | List the caller's token metadata |
| `DELETE` | `/api/v1/server/{admin_path}/security/tokens/{token_id}` | Revoke one token owned by the caller |
| `POST` | `/api/v1/server/{admin_path}/security/tokens/{token_id}/rotate` | Rotate one token owned by the caller and return its replacement once |

### Admin appearance preferences and restart

The signed-in admin can read or patch only `theme`, `font_size`, `reduce_motion`,
`date_format`, and `time_format` at `/api/v1/server/{admin_path}/{admin_username}/preferences`.
The matching CSRF-protected form posts those fields to
`/server/{admin_path}/{admin_username}/preferences`. Date and time formats accept `auto`
alongside the explicit formats; `auto` follows the selected interface language.

`POST /api/v1/server/{admin_path}/restart` requires JSON `{ "confirm": "RESTART" }`.
It returns `202` with `{ "restarting": true }` when a service supervisor can restart the
process, and `409 NO_SUPERVISOR` when it cannot. The admin Updates page has the matching
CSRF-protected form at `POST /server/{admin_path}/restart`.

### SSL/TLS settings

The administrator SSL resource is available at `/api/v1/server/{admin_path}/ssl`. `GET` returns
the writable TLS and Let's Encrypt settings plus certificate metadata. It never returns private
keys, certificate PEM, or DNS credential values. `PATCH` accepts only writable settings; omitted
fields remain unchanged. Invalid domains, challenge types, or providers return `422`, and unknown,
read-only, or secret fields return `400`. Changing whether the TLS listener is enabled returns
`202` with `restart_required: true`; other successful changes return `200` with
`restart_required: false`.

DNS-01 credentials use the separate `/api/v1/server/{admin_path}/ssl/dns-credentials` resource.
`GET` returns the provider, variable names and whether each is configured, plus the last
validation time. `PATCH` requires the current password and accepts `{ "credentials": { ... },
"clear": false }`. Values are write-only; `null` removes one variable, omitted names stay
unchanged, and `clear: true` removes all credentials. Provider validation constructs the lego
provider without making a DNS change. Responses include configured variable names and warnings,
never values.

The SSL settings `GET` response includes the certificate source, expiry, last attempt, and
sanitized last error. The project inventory also includes `/ssl/status` and `/ssl/dns-records`,
but their response contracts are not defined; clients should use the documented `/ssl` settings
and `/ssl/dns-credentials` resources instead.

### Weather Endpoints

#### Get Current Weather

Get current weather for client's IP location or specific location.

```http
GET /api/v1/weather
GET /api/v1/weather/:location
```

**Parameters:**

| Parameter | Type | Description |
|-----------|------|-------------|
| `location` | string | Location name, coordinates (lat,lon), or ZIP code |

**Response:**

```json
{
  "location": {
    "name": "New York",
    "lat": 40.7128,
    "lon": -74.0060,
    "country": "US",
    "timezone": "America/New_York"
  },
  "current": {
    "temperature": 72.5,
    "feels_like": 70.2,
    "humidity": 65,
    "pressure": 1013.25,
    "wind_speed": 10.5,
    "wind_direction": 180,
    "description": "Partly cloudy",
    "icon": "partly_cloudy",
    "timestamp": "2025-01-15T14:30:00Z",
    "timezone": "America/New_York"
  },
  "airQuality": {
    "time": "2025-01-15T14:00",
    "aqi": 32,
    "category": "Good",
    "pm2_5": 5.1,
    "pm10": 8.3,
    "ozone": 62,
    "nitrogenDioxide": 14,
    "sulphurDioxide": 1.2,
    "carbonMonoxide": 210,
    "hourly": [],
    "timezone": "America/New_York"
  }
}
```

The current-weather response omits `airQuality` when its provider is unavailable. Forecast
responses include `airQuality` as `null` in that case; otherwise it contains hourly AQI and
pollutant readings. Each forecast day includes an `hourly` array with timestamped weather
conditions for its local date.

#### Get Weather Forecast

Get 16-day weather forecast.

```http
GET /api/v1/forecasts
GET /api/v1/forecasts/:location
```

**Response:**

```json
{
  "location": {
    "name": "New York",
    "lat": 40.7128,
    "lon": -74.0060
  },
  "forecast": [
    {
      "date": "2025-01-15",
      "temperature_max": 75.0,
      "temperature_min": 62.0,
      "precipitation": 0.2,
      "humidity": 70,
      "wind_speed": 12.0,
      "description": "Partly cloudy"
    }
  ]
}
```

#### Get Historical Weather

Get historical weather data.

```http
GET /api/v1/history
```

**Query Parameters:**

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `lat` | float | Yes | Latitude |
| `lon` | float | Yes | Longitude |
| `start_date` | string | Yes | Start date (YYYY-MM-DD) |
| `end_date` | string | Yes | End date (YYYY-MM-DD) |

**Example:**

```bash
curl -q -LSsf "https://YOUR_SERVER/api/v1/history?lat=40.7128&lon=-74.0060&start_date=2025-01-01&end_date=2025-01-07"
```

### Natural Events

#### Get Earthquakes

Get recent earthquake data from USGS. Feed selection uses the same feed names as
the USGS summary feed API. A single event can be read with
`GET /api/v1/earthquakes/{id}`; its optional PAGER alert level is included when
USGS provides one.

```http
GET /api/v1/earthquakes
```

**Query Parameters:**

| Parameter | Type | Default | Description |
|-----------|------|---------|-------------|
| `feed` | string | `all_day` | USGS feed, such as `all_hour`, `all_week`, `4.5_day`, or `significant_month` |

**Response:**

```json
{
  "ok": true,
  "data": {
    "earthquakes": [
      {
        "id": "us6000abcd",
        "magnitude": 5.2,
        "place": "10 km E of Los Angeles, CA",
        "latitude": 34.05,
        "longitude": -118.24,
        "depth": 15.3,
        "time": "2025-01-15T12:34:56Z",
        "url": "https://earthquake.usgs.gov/earthquakes/eventpage/us6000abcd",
        "tsunami": 0,
        "status": "reviewed",
        "alert": "orange",
        "magnitudeType": "mw",
        "network": "us"
      }
    ],
    "metadata": {
      "count": 1,
      "title": "M 4.5+ Earthquakes, Past Day"
    }
  }
}
```

The API returns the event identifier as `id`; choose the `feed` query value for
the time and magnitude window in which an event is expected to appear. The
`alert` field is omitted when USGS has not assigned a PAGER alert level.
If every upstream feed is unavailable, the endpoint returns `503` with error
code `EXTERNAL_SERVICE_ERROR` and `Retry-After: 60`. The browser detail page
uses the same status and displays a localized message without exposing
upstream details.

#### Get Severe Weather Alerts

Get severe weather alerts for a location.

```http
GET /api/v1/severe-weather
```

**Query Parameters:**

| Parameter | Type | Description |
|-----------|------|-------------|
| `lat` | float | Latitude |
| `lon` | float | Longitude |
| `country` | string | Country code (US, CA, UK, AU, JP, MX) |

**Response:**

```json
{
  "alerts": [
    {
      "type": "tornado_warning",
      "severity": "extreme",
      "headline": "Tornado Warning",
      "description": "A tornado warning has been issued...",
      "start": "2025-01-15T14:00:00Z",
      "end": "2025-01-15T16:00:00Z",
      "affected_areas": ["New York County", "Kings County"]
    }
  ],
  "count": 3
}
```

#### Get Moon Phase

Get moon phase and lunar information.

```http
GET /api/v1/moon
```

**Query Parameters:**

| Parameter | Type | Description |
|-----------|------|-------------|
| `date` | string | Date (YYYY-MM-DD), defaults to today |
| `lat` | float | Latitude for rise/set times |
| `lon` | float | Longitude for rise/set times |

**Response:**

```json
{
  "phase": "waxing_gibbous",
  "illumination": 0.73,
  "age": 10.5,
  "distance": 384400,
  "next_full_moon": "2025-01-20T12:00:00Z",
  "next_new_moon": "2025-02-03T08:00:00Z",
  "moonrise": "2025-01-15T15:30:00Z",
  "moonset": "2025-01-16T04:15:00Z"
}
```

### Location Endpoints

#### Search Locations

Search for locations by name.

```http
GET /api/v1/locations/search
```

**Query Parameters:**

| Parameter | Type | Required | Description |
|-----------|------|----------|-------------|
| `q` | string | Yes | Search query |
| `limit` | int | No | Result limit (default: 10) |

**Response:**

```json
{
  "results": [
    {
      "name": "New York",
      "lat": 40.7128,
      "lon": -74.0060,
      "country": "US",
      "state": "NY",
      "population": 8336817
    }
  ]
}
```

#### Lookup by ZIP Code

```http
GET /api/v1/locations/lookup/zip/:code
```

**Example:**

```bash
curl -q -LSsf https://YOUR_SERVER/api/v1/locations/lookup/zip/10001
```

#### Lookup by Coordinates

```http
GET /api/v1/locations/lookup/coords
```

**Query Parameters:**

| Parameter | Type | Required |
|-----------|------|----------|
| `lat` | float | Yes |
| `lon` | float | Yes |

### User Location Management

Requires authentication.

#### List Saved Locations

```http
GET /api/v1/users/locations
```

**Response:**

```json
{
  "locations": [
    {
      "id": 1,
      "name": "Home",
      "lat": 40.7128,
      "lon": -74.0060,
      "alerts_enabled": true,
      "created_at": "2025-01-15T10:00:00Z"
    }
  ]
}
```

#### Save Location

```http
POST /api/v1/users/locations
```

**Request Body:**

```json
{
  "name": "Home",
  "lat": 40.7128,
  "lon": -74.0060,
  "alerts_enabled": true
}
```

#### Update Location

```http
PUT /api/v1/users/locations/:id
```

#### Delete Location

```http
DELETE /api/v1/users/locations/:id
```

### Authentication Endpoints

#### Login

```http
POST /api/v1/server/auth/login
```

**Request Body:**

```json
{
  "identifier": "weather-user",
  "password": "REDACTED_EXAMPLE"
}
```

**Response without 2FA:** HTTP `200` returns a revocable `adm_` or `usr_` Bearer token in
`data.token`. It is named `login`, expires after 24 hours, and is returned only once. The API
does not set a session cookie. Store the token securely and send it in the Authorization header.

```json
{
  "ok": true,
  "data": {
    "token": "REDACTED_EXAMPLE",
    "expires_at": "2026-12-17T12:00:00Z",
    "user": {
      "id": 1,
      "username": "weather-user",
      "email": "{user_email}",
      "role": "user"
    }
  }
}
```

When the account requires a second factor, the password step returns HTTP `200` with
`data.requires_2fa: true` and a single-use `data.partial_token`. Its lifetime uses the shared
`user.auth.partial_session_ttl` setting (default `5m`, allowed `1m` to `15m`); it does not issue a
full token or set a cookie. TOTP completion accepts
`{ "partial_token": "…", "two_factor_code": "…" }` at `POST /api/v1/server/auth/2fa` and
returns the same full-token response. A passkey login starts with
`POST /api/v1/server/auth/passkey/challenge` and completes with
`POST /api/v1/server/auth/passkey/verify`; passkey verification resolves the account type from
the stored credential and returns a 24-hour `login` Bearer token directly as `data.token` for
either a regular user or an administrator without setting a cookie. This passwordless passkey
entry has no partial-session step. When the password step already returned
`data.partial_token`, include it in the challenge request to use the passkey as that login's
second factor; verification consumes the same single-use partial session and still returns
`data.token`. The browser route pair
uses the same WebAuthn verification service and sets the resolved account's session cookie. Browser
password MFA carries that same partial-session value in the HttpOnly `partial_session` cookie and
the form's hidden `partial_token`; the form rejects mismatched values. Browser TOTP and recovery
completion consume the shared record, issue the corresponding account session cookie, and clear the
partial-session cookie.

#### Logout

```http
POST /api/v1/server/auth/logout
```

#### Register

```http
POST /api/v1/server/auth/register
```

**Request Body:**

```json
{
  "username": "newuser",
  "email": "{user_email}",
  "password": "SecurePassword123!"
}
```

### Utility Endpoints

#### Get Client IP

```http
GET /api/v1/ip
```

**Response:**

```json
{
  "ip": "203.0.113.45",
  "country": "US",
  "city": "New York",
  "latitude": 40.7128,
  "longitude": -74.0060
}
```

#### Get GeoIP Location

```http
GET /api/v1/weather/locations
```

Returns location for client's IP address.

#### Health Check

```http
GET /server/healthz
GET /api/v1/server/healthz
GET /api/healthz
GET /healthz
```

`/server/healthz` is the canonical route; `/api/{api_version}/server/healthz`
and `/api/healthz` are its API counterparts. The root `/healthz` alias is
mounted only when `server.healthz.root.enabled` is true (default: false).

**Response (abridged):**

```json
{
  "project": {"name": "Weather", "tagline": "", "description": ""},
  "status": "healthy",
  "version": "1.0.0",
  "go_version": "go1.25.0",
  "build": {"commit": "abc1234", "date": "2025-01-15T12:00:00Z"},
  "uptime": "1d 2h 5m",
  "mode": "production",
  "timestamp": "2025-01-15T14:30:00Z",
  "public_ips": {"ipv4": "203.0.113.50", "ipv6": "2001:db8::1", "last_checked": "2025-01-15T10:00:00Z"},
  "cluster": {"enabled": false},
  "features": {
    "tor": {"enabled": true, "running": true, "status": "healthy", "hostname": "{56 characters}.onion"},
    "i2p": {"enabled": false, "running": false, "status": "disabled", "hostname": "", "provider": "none"},
    "geoip": "active",
    "multi_user": true
  },
  "checks": {
    "database": "ok", "cache": "ok", "disk": "ok", "scheduler": "ok", "tor": "ok",
    "geoip_city_ipv4": "ok", "geoip_city_ipv6": "ok", "geoip_country": "ok", "geoip_asn": "ok"
  },
  "stats": {"requests_total": 0, "requests_24h": 0, "active_connections": 0}
}
```

The overall `status` is `healthy`, `degraded`, `restart_required`, `maintenance`, `shutting_down` or `unhealthy`. It is `unhealthy` (HTTP 503) only when the database or disk fails or the server is still initializing. `degraded_reasons` appears only with `degraded` when no component check explains it; values include `server_token_invalid` and `secrets_unreadable`.

When the legacy `rate_limit` and `limits` sections conflict without a canonical `limit`, or the two legacy DNS-provider aliases conflict without canonical `ssl.letsencrypt.dns_provider`, health remains available with HTTP 200 and reports `checks.configuration: "degraded"` until the operator resolves the aliases.

**Tor and I2P status.** `features.tor.status` and `features.i2p.status` are always exactly one of four words, never free text. No error message, path or exit code appears in a health response; the detail goes to the server log.

| `status` | `enabled` | `running` | `hostname` | `checks.tor` / `checks.i2p` | Meaning |
|----------|-----------|-----------|------------|-----------------------------|---------|
| `disabled` | `false` | `false` | empty | omitted | Not active on this instance: no `tor` binary, or I2P not opted in or no provider found |
| `starting` | `true` | `false` | empty | `ok` | The provider was launched and is bootstrapping |
| `healthy` | `true` | `true` | the address | `ok` | Serving at `hostname` |
| `unavailable` | `true` | `false` | empty | `degraded` | The provider exists but is not serving (failed to start, bootstrap timeout, provider exited) |

A missing `tor` binary is `disabled`, never an error. An `unavailable` network makes the overall status `degraded` (HTTP 200), never `unhealthy`.

### User API tokens and passkeys

The user token routes require the signed-in user's session or user Bearer token. `GET
/api/v1/users/tokens` lists metadata; `GET /api/v1/users/tokens/{token_id}` returns one owned
token's metadata. Neither route returns a token value. `POST /api/v1/users/tokens` creates a
token and returns its value once. `POST /api/v1/users/tokens/{token_id}/rotate` replaces the
value in the same row, preserving its name, scope, and expiry; the old value stops working
immediately and the replacement is returned once. `DELETE /api/v1/users/tokens/{token_id}`
revokes that user's token. Login tokens appear in the list with `name: "login"` and
`is_login_token: true`; the reserved `login` name and `login:` storage prefix cannot be used for
named tokens. Login tokens expire after 24 hours, are excluded from named-token limits, and can
be revoked through the same route.

`GET /api/v1/users/security/passkeys` lists the caller's passkeys. Registration uses
`POST /api/v1/users/security/passkeys/registration/start` with `current_password`, followed by
`POST /api/v1/users/security/passkeys/registration/complete` with the challenge ID, WebAuthn
credential, and name. Completion returns the recovery keys once and leaves the new passkey pending
until `POST /api/v1/users/security/recovery-keys/ack` confirms they were saved. An unacknowledged
registration expires after 15 minutes. `DELETE /api/v1/users/security/passkeys/{passkey_id}`
revokes an owned passkey; the browser settings page provides a CSRF-protected revoke form. Passkey
IDs are opaque and are never the WebAuthn credential IDs.

User TOTP uses a pending setup sequence. `POST /api/v1/users/security/2fa/start` accepts
`current_password` and returns the secret and QR payload; the pending secret expires after 15
minutes. `POST /api/v1/users/security/2fa/verify` accepts the six-digit code and returns recovery
keys once with an `acknowledgement_id`. TOTP stays inactive until
`POST /api/v1/users/security/recovery-keys/ack` acknowledges those keys. Each account may have one
pending MFA enrollment; starting TOTP or passkey enrollment invalidates the other pending setup.
Disabling TOTP at `POST /api/v1/users/security/2fa/disable` requires `current_password` and exactly
one of `totp_code` or `recovery_key`; a recovery key is consumed atomically and cannot be replayed.
Regenerating recovery keys at `POST /api/v1/users/security/recovery/regenerate` requires
`current_password` and also `totp_code` when TOTP is enabled. A passkey-only account can regenerate
keys with its password. The replacement keys are returned once; all previous keys stop working.

### User sessions

`GET /api/v1/users/security/sessions` lists only the signed-in user’s active sessions in the standard paginated envelope. It accepts `page` and `limit` (default 250, maximum 250) and returns `session_id`, `created_at`, `last_seen_at`, `ip`, `user_agent`, `source`, and `current` for each session, newest activity first. `current` is true only for the browser session cookie making the request; it is false for every item when authenticated by a Bearer token. `DELETE /api/v1/users/security/sessions/{session_id}` revokes one active session after checking ownership. The browser page at `/users/security/sessions` provides a CSRF-protected POST form for each session; revoking the current session clears its cookie and redirects to login.

### User settings

These routes require the signed-in user's session or user Bearer token. Each resource is flat;
settings sections are not nested together. `PATCH` accepts only fields from that resource, preserves
omitted fields, returns `400` for unknown fields, and returns `422` for invalid values.

| Method | Path | Fields |
|--------|------|--------|
| `GET` / `PATCH` | `/api/v1/users/settings` | Account: `display_name`, `bio`, `location`, `website`, `timezone` |
| `GET` / `PATCH` | `/api/v1/users/settings/privacy` | Privacy: `visibility`, `show_email`, nullable `use_tor_network` |
| `GET` / `PATCH` | `/api/v1/users/settings/appearance` | Appearance: `theme`, `font_size`, `date_format`, `time_format`, `reduce_motion` |

`website` must be an HTTPS URL or empty. `timezone` is an IANA name or `null` for automatic
server-timezone fallback. Appearance values are validated against the supported theme, font-size,
date-format, and time-format choices.

### Operator Token

Admin session or admin token required. The value is never returned by a read.

| Method | Path | Description |
|--------|------|-------------|

The operator token itself is presented as `Authorization: Bearer adm_...` on the `/debug/*` endpoints.

### Rate limit settings

These server admin API routes require an authenticated admin session or an authorized server admin
API token. Rate limiting is always on; `PATCH` changes thresholds and windows only.

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/server/{admin_path}/security/ratelimit` | Read current rate limit settings |
| `PATCH` | `/api/v1/server/{admin_path}/security/ratelimit` | Update all configured rate limit thresholds and windows |

The update body accepts `global_burst`, `strict_requests`, `strict_window`,
`auth_failures_requests`, `auth_failures_window`, `read_requests`, `read_window`, `write_requests`,
`write_window`, `health_requests`, `health_window`, `login_requests`, `login_window`,
`password_reset_requests`, `password_reset_window`, `registration_requests`, and
`registration_window`, each as a positive integer.

### Firewall and IP blocks

These routes are under `/api/v1/server/{admin_path}/security/` and require an administrator Bearer
token. Manual blocks accept a valid normalized `ip` or CIDR in `ip`, an optional `reason` of at
most 500 characters (default `manual`), and an optional `duration` from one minute through 365
days written with `m`, `h`, or `d`. A duration creates a temporary block expiring after that
interval; omitting it creates a permanent block. An already active block returns `409`; invalid
input returns `422`.

| Method and route | Description |
|------------------|-------------|
| `GET /blocked-ips` | List active and expired runtime IP/CIDR block records |
| `POST /blocked-ips` | Add `{ "ip": "203.0.113.9", "reason": "manual", "duration": "24h" }`; omit `duration` for a permanent block |
| `GET /blocked-ips/{ip}` | Get one block record; encode `/` in a CIDR as `_` in the path |
| `PATCH /blocked-ips/{ip}` | Extend with `{ "extend": "24h" }` or make permanent with `{ "permanent": true }` |
| `DELETE /blocked-ips/{ip}` | Release a block; the released record remains in history |
| `POST /blocked-ips/bulk` | Unblock 1–500 addresses with `{ "action": "unblock", "ips": ["203.0.113.9"] }` |
| `GET /blocked-ips/export?format=csv` | Download current blocks as CSV (default) or JSON |
| `DELETE /blocked-ips/expired` | Purge only unreleased temporary blocks whose non-null expiry has passed |
| `GET /allowlist` | List trusted IP/CIDR entries |
| `POST /allowlist` | Add `{ "cidr": "203.0.113.0/24", "description": "office" }` |
| `DELETE /allowlist/{id}` | Remove an entry by its stable identifier |
| `GET /allowlist/check/{ip}` | Check whether an IP matches a trusted entry |

Trusted entries bypass IP blocks, rate limits, and GeoIP country blocking. They do not bypass
authentication or API token validation. Released and expired blocks remain in history for 90 days
by default (`security.ip_block.history_retention_days`, range 1–3650); the daily
`security_cleanup` task removes history past that period but never removes active or permanent
blocks. The detail route displays related block, unblock, and extension audit events.

### Cluster nodes

These routes require an authorized server admin API token. Node identity settings are local to the
authenticated node and take effect before the next heartbeat; identity changes do not require a
restart.

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/api/v1/server/{admin_path}/nodes` | List nodes with heartbeat status, uptime, version, and last-seen time |
| `GET` | `/api/v1/server/{admin_path}/nodes/{node}` | Read safe node, system, database, and Tor details |
| `GET` | `/api/v1/server/{admin_path}/nodes/settings` | Read this node's ID, display name, and public URL |
| `PATCH` | `/api/v1/server/{admin_path}/nodes/settings` | Update this node's identity and public URL |
| `PUT` | `/api/v1/server/{admin_path}/nodes/api-key` | Replace the cluster automation key; only its hash is stored |
| `DELETE` | `/api/v1/server/{admin_path}/nodes/api-key` | Remove the cluster automation key without affecting joined nodes |
| `POST` | `/api/v1/server/{admin_path}/nodes/tokens` | Create a hostname-bound one-time cluster join token |
| `POST` | `/api/v1/server/{admin_path}/nodes/leave` | Remove this node from cluster membership |
| `POST` | `/api/v1/server/{admin_path}/nodes/join` | HTTPS-only, one-time node enrollment; publishes encrypted bootstrap configuration |
| `GET` | `/api/v1/server/cluster/identity` | Cluster API key authenticated identity and primary join endpoint for automated enrollment |

The settings response is `{"id":"node-1","display_name":"Weather node 1","public_url":"https://node1.example.com"}`.
`PATCH` accepts `display_name` and `public_url`; `id` is changeable only before the node joins.
Node IDs are unique lowercase labels of 1–63 letters, digits, or hyphens. The public URL must use
HTTPS and a publicly reachable DNS name; it is checked with a five-second request to this node's
`/server/healthz`, without redirects and with normal TLS certificate validation.

Create a join token with `{"hostname":"node2.example.com","label":"optional operator label"}`.
The hostname is required and bound to the token. The response includes the token, hostname, label,
and expiry; the token value is returned once and only its hash is stored in `cluster_join_tokens`.
The join request itself contains only `token`, `version`, and `hostname`; identity is read from
the joining node's local Node Identity settings after bootstrap. A cluster API key can instead be
sent as a Bearer token for unattended enrollment.
The joining node's version must exactly match the version of the node receiving the request. A
mismatch returns `409 CONFLICT` with `VERSION_MISMATCH` before the one-time token is consumed.

## Content Negotiation

`/api/**` routes pick the response format in this order:

1. `.txt` extension: plain text.
2. `Accept: application/json`: JSON, even for curl or wget.
3. `Accept: text/plain`: plain text.
4. A non-interactive client (curl, wget, httpie, empty User-Agent) that sent no explicit `Accept`: plain text.
5. Everything else: JSON.

Frontend routes (`/`, `/server/*`) follow a similar order: `Accept: application/json` returns the same data as the API route, `Accept: text/html` returns HTML, `Accept: text/plain` returns formatted text, browsers get HTML and curl, wget and httpie get the page rendered as formatted terminal text. `/server/healthz`, `/healthz` and `/api/{api_version}/server/healthz` share one health result, so the JSON is identical on all three.

Text responses on API routes use one mapping. A scalar is the bare value. An object is `OK: {message}` followed by `key: value` lines in field order (nested keys joined with dots, a list of scalars on one line). A list is `OK: {n} items found` followed by one item per line, or one block of `key: value` lines per object separated by a blank line. An error is `ERROR: {code}: {message}` with the same HTTP status as the JSON error.

```bash
WTHR_URL=https://YOUR_SERVER
# Replace YOUR_SERVER with the base URL of your deployed instance.
curl -q -LSsf -H 'Accept: application/json' "$WTHR_URL/server/healthz"
curl -q -LSsf "$WTHR_URL/server/healthz"
curl -q -LSsf "$WTHR_URL/api/v1/server/healthz.txt"
```

## Rate Limiting

API endpoints are rate-limited:

| Endpoint Type | Default limit |
|---------------|---------------|
| Reads (GET, HEAD) | 120 requests/minute |
| Writes (POST, PUT, PATCH, DELETE) | 10 requests/minute |
| Health | 120 requests/minute |
| Global burst | 240 requests/minute |
| Strict operator-token and restore actions | 10 requests/15 minutes |
| Invalid, revoked, or expired Bearer tokens | 5 attempts/15 minutes; locks the IP |
| Login | 5 requests/15 minutes per IP and identifier |
| Password reset | 3 requests/hour per IP |
| Registration | 5 requests/hour per IP |

Anonymous requests are limited per IP. Requests with a valid Bearer token are limited per
token, so clients that share an egress IP do not throttle each other. Failed authentication is
always counted per IP; reaching the failed-token limit also rejects valid-token requests from that IP until its sliding-window count drops. Redis/Valkey is authoritative when configured; otherwise counters persist through `server.db`. Configurable limits are editable in the admin panel.

Rate limit headers:

```http
X-RateLimit-Limit: 60
X-RateLimit-Remaining: 45
X-RateLimit-Reset: 1642252800
```

When rate limited, the response uses the canonical error shape with a
`RATE_LIMITED` code. Retry timing is returned in the `Retry-After` HTTP header only:

```http
HTTP/1.1 429 Too Many Requests
Retry-After: 30
```

```json
{
  "ok": false,
  "error": "RATE_LIMITED",
  "message": "Too many requests. Please try again later."
}
```

## Error Responses

Standard error format:

```json
{
  "ok": false,
  "error": "ERROR_CODE",
  "message": "Human-readable error message",
  "details": {}
}
```

HTTP status codes:

| Code | Meaning |
|------|---------|
| 200 | Success |
| 400 | Bad Request |
| 401 | Unauthorized |
| 403 | Forbidden |
| 404 | Not Found |
| 429 | Rate Limited |
| 500 | Server Error |

## Examples

### Using cURL

```bash
# Get current weather
curl -q -LSsf https://YOUR_SERVER/api/v1/weather

# Get weather for New York
curl -q -LSsf https://YOUR_SERVER/api/v1/weather/New%20York

# Get forecast
curl -q -LSsf "https://YOUR_SERVER/api/v1/forecasts?lat=40.7128&lon=-74.0060"

# Get earthquakes
curl -q -LSsf "https://YOUR_SERVER/api/v1/earthquakes?feed=4.5_day"

# Login
curl -q -LSsf -X POST https://YOUR_SERVER/api/v1/server/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"user","password":"pass"}' \
  -c cookies.txt

# Use authenticated endpoint
curl -q -LSsf https://YOUR_SERVER/api/v1/users/locations \
  -b cookies.txt
```

### Using JavaScript

```javascript
// Replace YOUR_SERVER with the base URL of your deployed instance.
// Get current weather
fetch('https://YOUR_SERVER/api/v1/weather')
  .then(res => res.json())
  .then(data => console.log(data));

// Get forecast
fetch('https://YOUR_SERVER/api/v1/forecasts/New%20York')
  .then(res => res.json())
  .then(data => console.log(data.forecast));

// Login
fetch('https://YOUR_SERVER/api/v1/server/auth/login', {
  method: 'POST',
  headers: {'Content-Type': 'application/json'},
  body: JSON.stringify({username: 'user', password: 'pass'})
})
  .then(res => res.json())
  .then(data => console.log(data));
```

### Using Python

```python
import requests

# Replace YOUR_SERVER with the base URL of your deployed instance.
# Get current weather
response = requests.get('https://YOUR_SERVER/api/v1/weather')
weather = response.json()
print(weather)

# Get forecast
response = requests.get('https://YOUR_SERVER/api/v1/forecasts',
                       params={'lat': 40.7128, 'lon': -74.0060})
forecast = response.json()
print(forecast)

# Login
session = requests.Session()
response = session.post('https://YOUR_SERVER/api/v1/server/auth/login',
                       json={'username': 'user', 'password': 'pass'})
print(response.json())

# Use authenticated endpoint
response = session.get('https://YOUR_SERVER/api/v1/users/locations')
locations = response.json()
print(locations)
```

## API Versioning

Current API version: `v1`

The API version is included in the URL path: `/api/v1/`

Future versions will be available at `/api/v2/`, etc.

## Next Steps

- [Admin Panel](admin.md) - Manage the service via web UI
- [CLI Reference](cli.md) - Use command-line tools
- [Configuration](configuration.md) - Configure API settings
