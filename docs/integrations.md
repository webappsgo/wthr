# Integrations

## Weather Data Sources

All weather data sources used by wthr are free and public — no API keys are required.

| Source | Data | Endpoint |
|--------|------|----------|
| [Open-Meteo](https://open-meteo.com/) | Current conditions and local time/timezone, 16-day forecasts, hourly weather, feels-like temperatures, wind and solar radiation | `https://api.open-meteo.com/v1/forecast` |
| [Open-Meteo Air Quality](https://open-meteo.com/en/docs/air-quality-api) | Current AQI/category and pollutant readings with an hourly AQI and pollutant outlook | `https://air-quality-api.open-meteo.com/v1/air-quality` |
| [NOAA/NWS](https://www.weather.gov/documentation/services-web-api) | US severe weather alerts | `https://api.weather.gov/alerts/active` |
| [NOAA NHC](https://www.nhc.noaa.gov/data/) | Hurricane/tropical storm tracking | `https://www.nhc.noaa.gov/CurrentStorms.json` |
| [Environment Canada](https://weather.gc.ca/warnings/index_e.html) | Canadian weather alerts | `https://weather.gc.ca/warnings/` (Atom feed) |
| [UK Met Office](https://www.metoffice.gov.uk/services/data/datapoint) | UK weather warnings | Met Office DataPoint API |
| [Australia BOM](http://www.bom.gov.au/catalogue/data-feeds.shtml) | Australian weather warnings | BOM data feeds |
| [Japan JMA](https://www.jma.go.jp/bosai/) | Japan weather alerts | `https://www.jma.go.jp/bosai/warning/data/r8/map.json` (JMA website data feed; not a documented API) |
| [Mexico CONAGUA](https://smn.conagua.gob.mx/) | Mexico weather warnings | SMN data feeds |
| [USGS Earthquake Hazards](https://earthquake.usgs.gov/earthquakes/feed/) | Real-time seismic data | GeoJSON feeds |

Data is fetched on a configurable schedule (default: weather alerts every 15 minutes, earthquake
data every 1 minute). No API keys, accounts, or registration are required for any of these sources.

## Location Reference Data

Location lookup uses maintained public reference datasets:

| Dataset | Source | Refresh and use |
|---------|--------|-----------------|
| US ZIP codes | [GeoNames postal-code data](https://download.geonames.org/export/zip/US.zip) ([license and format](https://download.geonames.org/export/zip/readme.txt)) | The server downloads the US archive at startup and during its scheduled data refresh. Postal-code coordinates are representative locations, not official USPS delivery boundaries. GeoNames requires attribution under CC BY 4.0 and provides the data without accuracy, timeliness, or completeness guarantees. |
| Airports | [OurAirports airport data](https://ourairports.com/data/airports.csv) ([data terms](https://ourairports.com/data/)) | The airport lookup service downloads the CSV when instantiated and can refresh it on demand. The dataset is public domain and community maintained, with no accuracy or fitness guarantee; use it for location lookup, not flight operations or navigation. |

The ZIP and airport loaders validate the downloaded schema, record counts, codes, and coordinate bounds before replacing the in-memory snapshot. If a refresh fails, the last validated airport cache remains available; ZIP lookup retains its previous in-memory snapshot. These directories are reference data and can lag authoritative postal or aviation records. JMA changed its warning feed in 2026; the server reads the current Reiwa 8 map feed and tracks the latest update or cancellation for each area and warning code. JMA may change this website feed without notice, so consult [JMA's warnings](https://www.jma.go.jp/bosai/warning/) directly for current official information.

---

## GeoIP

wthr uses the [sapics/ip-location-db](https://github.com/sapics/ip-location-db) databases for automatic location detection from IP address. The databases are downloaded on first
run and updated weekly (Sunday 03:00) via the built-in scheduler — never embedded in the binary.

Databases used:

- `dbip-city-ipv4` — IPv4 city-level geolocation (DB-IP, CC BY 4.0)
- `dbip-city-ipv6` — IPv6 city-level geolocation (DB-IP, CC BY 4.0)
- `user-country` — country lookup (ip-location-db public network data, PDDL)
- `origin-asn` — autonomous system number lookup (ip-location-db public routing data, PDDL)

Files are fetched from the sapics/ip-location-db GitHub Release assets.

GeoIP is always active and supports automatic location detection on the weather page. The admin page
configures allow/deny country policies, unknown-location and active Tor-host behavior, content rules,
and operator-authored country-list presets. Content rules use stable IDs such as
`earthquake:us123` and apply to both the public earthquake detail page and versioned API. Country
policy is one risk signal: it never grants access or replaces authentication or authorization.
Missing databases and lookup failures fail open for GeoIP, while the rest of the security pipeline
continues. Private and internal addresses are not looked up, and configured
`security.allowlist` addresses bypass country blocking. Settings are available at
`/server/{admin_path}/network/geoip`.

---

## External Authentication

### OIDC regular-user accounts

OIDC login matches returning users by the provider name and stable `sub` claim. When an
authenticated identity has no local mapping and that provider has `auto_register: true`, the user
is sent to `/server/auth/external/username` before an account is created. The server keeps the
verified identity in a short-lived, HttpOnly pre-auth cookie and in-memory record (10-minute
expiry). The page displays an editable candidate derived from the mapped preferred-username claim,
email local part, display name, or provider name, in that order. The server normalizes the candidate
and suggests a numeric suffix when it is unavailable; the user confirms the final username in a
plain POST form. The selected name is stored once, and later OIDC logins use the provider plus `sub`
mapping.

With `auto_register: false`, an unmatched OIDC identity is denied and no local account is created;
the user must contact the operator. Existing mapped OIDC accounts can still sign in.

Native clients can start OIDC login with `GET /api/{api_version}/server/auth/oidc/{provider}`.
The JSON response contains `redirect_url` and a 256-bit `request_id`; open the URL in a system
browser. The browser completes the provider callback and, for a new account, the username
confirmation page. The client polls `POST /api/{api_version}/server/auth/oidc/{provider}/callback`
with `{"request_id":"…"}` and receives `202` while the browser flow is pending, then `200` with a
bearer token. If the account requires two-factor authentication, `data` instead contains
`requires_2fa: true` and a short-lived `partial_token`; complete the challenge through
`POST /api/{api_version}/server/auth/2fa`. A one-time `code` may be supplied as additional proof
when a deep link captures it; it does not replace the request ID. Transactions expire after five
minutes and are single-use.

### LDAP authentication

LDAP login uses a selected, enabled provider and verifies the submitted username and password
against that directory. The family switch `auth.ldap.enabled` and the provider's `enabled` field
must both be on. `auto_register` controls whether an unmatched identity may create a local account;
when it does, the first-login username confirmation page is required just as it is for OIDC and
SAML. The page uses the mapped username attribute as its candidate and applies the provider's
`username_resolution` policy when the name is already taken. With `auto_register: false`, an
unmatched identity is denied.

LDAP `attributes` maps the directory's username, email, display name, group membership and stable
unique ID fields. `admin_groups` independently grants Server Admin access; `role_mapping` maps
groups to the regular-user role. These mappings are evaluated at login, so directory group changes
take effect on the next successful sign-in. LDAP supports both browser login and the native API
handoff: `POST /api/{api_version}/server/auth/ldap/{provider}` verifies credentials, and a new
account requiring username confirmation returns `202` with a `request_id` and `redirect_url`.
Complete that page in a system browser, then exchange the request with
`POST /api/{api_version}/server/auth/ldap/{provider}/exchange`; the password is not stored.

### SAML authentication

When a SAML provider is enabled, the shared login page links to the provider chooser at
`/server/auth/saml`. The chooser lists enabled providers using server-rendered links and works
without JavaScript. SAML providers are configured in the server authentication settings. Browser-initiated login uses
`/server/auth/saml/{provider}`, publishes SP metadata at
`/server/auth/saml/{provider}/metadata`, and accepts IdP responses at
`/server/auth/saml/{provider}/acs`. IdP metadata must use HTTPS. The SP signing private key is
encrypted with the configured server encryption key before it is written to the private secrets
file. Assertions are validated by the SAML protocol library, request IDs are correlated to the
browser state, and assertion IDs are recorded in the server database for replay rejection.
Only `NameID` and mapped attributes in the standard SAML assertion namespace are used for identity
and role mapping; elements with the same local names in another XML namespace are ignored.

New users with `auto_register: true` complete the shared plain POST username confirmation step at
`/server/auth/external/username`. Existing identities match by provider name and persistent NameID.
For transient NameID, configure a stable external ID attribute or login is rejected. With
`auto_register: false`, unmatched identities are denied.

SAML browser login also supports Server Admin provisioning when an assertion's mapped groups match
the provider's `admin_groups`. New Server Admins choose a username before provisioning, and later
logins use the stored provider/external identity mapping. During first login, the admin also sets a
local fallback password, which allows password login if the identity provider becomes unavailable;
the mapping uses provider name plus stable external ID and never links by email alone.
`role_mapping` assigns regular-user roles.

### External admin group changes

For OIDC, LDAP, and SAML, the server checks `admin_groups` on every sign-in. If a
linked Server Admin no longer matches, the existing admin row is disabled and
its groups are cleared; the row and its local password and MFA credentials are
retained. The transition revokes that admin's API tokens and web sessions, then
continues login as the matching regular-user account when one exists. If no
regular-user account exists, `auto_register: true` starts the usual first-login
username confirmation flow; `false` denies the unmatched login. The server
does not create a regular-user account before confirmation or copy the admin's
credentials to it. If the provider groups match again later, the same admin
row is re-enabled and an `admin.enabled` audit event is recorded.

IdP-initiated login is accepted only when enabled for that provider. The admin page supports provider
testing, metadata download, key regeneration or upload, and provider removal. A daily cluster task rotates
generated certificates when they have 30 days or less remaining, or when 10% of their configured
validity is shorter. SP metadata publishes both certificates for seven days; rotation failures are
logged and retried at the next daily run. Provider removal revokes sessions associated with that
provider and deletes its stored signing key and certificate.

SP-initiated and IdP-initiated SLO validate signed messages and terminate mapped sessions using
Redirect or POST bindings. Native API-mode login provides a browser redirect followed by one-time
request exchange. Its exchange request is bound to the originating IP address and user-agent; API
clients can exchange the request ID alone or provide the one-time code shown on the browser completion
page. No application URI scheme is configured, so the code is presented for manual return rather than
in a custom app deep link. API SLO accepts authenticated regular-user/admin sessions and API tokens.
Browser-initiated requests and first-login confirmation remain process-local, so a load-balanced
deployment requires sticky routing through completion. Existing administrators with TOTP must verify
it after SAML; passkey-only administrators are directed to the local login flow. Operators may use
external SP certificate/key paths; private key files must be regular files with mode 0400 or 0600, and
certificate/key match and validity are checked. For generated certificates, an administrator can
upload a PEM X.509 certificate and an unencrypted PKCS#8 or PKCS#1 PEM private key using
`POST /server/{admin_path}/security/auth/saml/{provider}/certificate` with `mode=upload` and
multipart fields `certificate` and `private_key`. A mismatched key and certificate are rejected
with `422`; uploaded private keys are stored encrypted at rest. MFA remains optional for newly provisioned administrators,
matching the admin policy in AI.md.

---

## API Access

### REST API

Full REST API documentation is available at `/server/docs/swagger` (OpenAPI/Swagger UI). Set
`WTHR_URL` to the base URL of your wthr instance before using these examples.
The JSON document is served at `/api/{api_version}/server/swagger`. Example usage:

```sh
# Current weather for a location
curl -q -LSsf "$WTHR_URL/api/v1/weather?location=New+York"

# Active severe weather alerts (US)
curl -q -LSsf "$WTHR_URL/api/v1/severe-weather?country=US"

# Earthquake data
curl -q -LSsf "$WTHR_URL/api/v1/earthquakes?feed=significant_day"
```

For authenticated endpoints, pass the session token as a Bearer token:

```sh
curl -q -LSsf -H "Authorization: Bearer YOUR_API_TOKEN" \
  "$WTHR_URL/api/v1/users/locations"
```

### GraphQL

GraphQL is read-only (queries only). Send queries with `POST /api/v1/server/graphql`
(unversioned alias: `/api/graphql`). The interactive playground is at `/server/docs/graphql`.
The `weather` and `weatherForecast` fields expose the same typed current, today/hourly forecast,
and available air quality data as REST. Air quality fields include AQI, category, PM2.5, PM10,
ozone, nitrogen dioxide, sulphur dioxide, carbon monoxide, timestamps, timezone, and hourly samples.
Every write operation (sign-in, settings, saved locations, passkeys) uses the REST API, which is
described in the OpenAPI document at `/api/v1/server/swagger` (Swagger UI: `/server/docs/swagger`).

### Discovery and protocol endpoints

`GET /api/autodiscover` provides the current API version, public origins and available client
versions without exposing configuration or a settings schema. The versioned API root returns the
same discovery data. `GET /server/docs/swagger` and `/server/docs/graphql` serve the browser API
explorers; `/api/swagger` and `/api/graphql` are their machine-facing aliases, and `/api/healthz`
is the unversioned health alias. The generated agent-discovery document is available at
`/.well-known/llms.txt` and `/llms.txt`. MCP is always enabled and requires a Bearer token at
`/api/{api_version}/server/mcp`; `/api/mcp` and `/mcp` are aliases, and `/server/help/mcp` explains
how to connect a client. Autodiscovery lists clearnet public origins; its `onion` and `i2p` fields
are included only when the corresponding operator exposure is enabled, and a Tor or I2P request
receives no clearnet origins. The implemented well-known entries and their conditional behavior
are listed in [Security](security.md); unknown or unimplemented well-known paths return `404`.

### Terminal / curl-friendly Output

Request plain-text output for terminal use:

```sh
# ASCII weather for current location
curl -q -LSsf "$WTHR_URL/"

# Weather for a named location
curl -q -LSsf "$WTHR_URL/New+York"

# Shell function (add to .bashrc / .zshrc)
curl -q -LSsf "$WTHR_URL/:bash.function"
```

---

## WebSocket Alerts

Real-time severe weather and earthquake alerts are pushed over WebSocket at:

```
<ws-or-wss>://<configured-domain>/ws/notifications
```

Use `wss` when connecting to an HTTPS instance and `ws` for an HTTP instance.

Connect with any WebSocket client. Messages are JSON-encoded alert objects matching the REST API
schema. Authenticated users may subscribe to alerts for specific locations; unauthenticated
connections receive global alert broadcasts.

---

## Prometheus Metrics

wthr exposes Prometheus text-exposition metrics, prefixed `wthr_`. The endpoint is **internal
only** — block it at your firewall, reverse proxy, or NetworkPolicy and never expose it to the
public internet.

The same handler is mounted at every one of these paths (no redirects):

| Path | Notes |
|------|-------|
| `/metrics` | Root alias, gated by `metrics.root.enabled` (default `true`) |
| `/server/metrics` | Frontend route tree |
| `/api/v1/server/metrics` | Versioned API route |
| `/api/metrics` | Unversioned API alias |

Each path also accepts a trailing service segment — `/metrics/prometheus`, `/metrics/grafana`,
`/metrics/loki` — selecting which consumer the request is authenticated as.

Access is gated by a **per-service bearer token**, sent in the `Authorization` header only
(query-string tokens are forbidden). A service whose token is empty is disabled and answers `403`
with an empty body. Tokens are compared in constant time, never logged, and always displayed
masked as `xxxxx` in the admin panel and API responses.

Configure metrics behavior under `metrics.*` in `server.yml` or a `server.d/`
drop-in. Per-service tokens live in `secrets.yml` as `metrics.prometheus.token`,
`metrics.grafana.token`, and `metrics.loki.token.pull`; they can also be managed
from `/server/{admin_path}/metrics`:

SQLite write contention is exposed through `wthr_db_busy_total` (busy or locked writes retried) and
`wthr_db_write_wait_seconds` (write wait duration histogram). Writes waiting more than one second
also emit a `WARN db.busy` log with the wait duration and caller, without SQL parameters.

```yaml
metrics:
  enabled: true
  root:
    enabled: true
  allow_unauthenticated: false
  include_system: true
  include_runtime: true
  loki:
    # Enables outbound log delivery.
    enabled: true
    url: https://logs.example.com/loki/api/v1/push
    max_entries: 1000
    max_age: 1h
    tenant: production
    environment: production
```

Outbound delivery is optional and controlled by the same `metrics.loki.enabled`
and `metrics.loki.url` settings. The URL must be the full push endpoint. Set
`metrics.loki.token.push` for Bearer authentication, or set
`metrics.loki.username` and `metrics.loki.password` for Basic authentication;
these credentials belong in `secrets.yml`, never in the URL or this file.

The protected `/server/metrics/loki` endpoint reports only outbound delivery
status: `enabled`, `state`, `queue_depth`, `last_success_at`, and
`last_failure_code`. It never probes Loki or returns log lines, target URLs,
tenant IDs, credentials, or raw error text. Its pull token is
`metrics.loki.token.pull`, separate from the push credentials.

`allow_unauthenticated: true` turns off the token check for every service. It exists only for
deployments where the endpoint is already unreachable from outside, and defaults to `false`.

Example `prometheus.yml` scrape config:

```yaml
scrape_configs:
  - job_name: wthr
    metrics_path: /metrics/prometheus
    static_configs:
      - targets: ['wthr:80']
    authorization:
      credentials: your-prometheus-token
```

---

## Tor Hidden Service

When `tor.enabled` is true (the default) and the Tor binary is available, wthr starts its own
app-scoped Tor hidden service alongside the clearnet service. The address is private by default:
set `tor.expose: true` to publish it in `/api/autodiscover`, the shared footer, the Help page, and
the `/server/healthz` technical status view. The admin **Network → Tor** page shows the address
and service status. With exposure disabled, public pages and discovery responses do not reveal the
address. Set `tor.enabled: false` to stop the hidden service; it does not disable clearnet service.

---

## I2P Eepsite

With `i2p.enabled` on, wthr publishes its own `.b32.i2p` eepsite through the
SAMv3 bridge. The default is enabled inside an application container and
disabled elsewhere. If `i2pd` is available, wthr starts a private managed
router; otherwise, set `i2p.sam_address` to use an existing router's SAM
bridge. The external router keeps its own configuration. wthr creates its SAM
session and forwards streams to a dedicated loopback HTTP listener.

The destination key is stored under the data directory and reused across
restarts, so the address stays stable. `i2p.expose: true` publishes the address
in `/api/autodiscover`, the public footer, the Help page, and the health view.
With exposure disabled, public pages and discovery responses do not reveal it.
Set `i2p.enabled: false` to stop the eepsite; clearnet service remains
available.

---

## Email / SMTP

wthr can send email notifications for:

- User account verification
- Password reset requests
- Alert subscription notifications (severe weather, earthquakes)
- Admin notifications (backup complete, update available)

Configure SMTP in the admin panel under **Settings → Email**, or in `server.yml` with `notify.email.smtp_host`, `notify.email.smtp_port`, `notify.email.smtp_username`, `notify.email.smtp_tls`, `notify.email.from_name`, and `notify.email.from_email`. The `notify.email.smtp_password` secret belongs in `secrets.yml`.
TLS and STARTTLS are both supported.

## Outbound Contact Webhooks

The Contact admin page (`/server/{admin_path}/contact`) supports role-specific webhook
transports for Admin, Security, Abuse, and General contacts. Built-in adapters support
Telegram, Discord, Slack, Mattermost, Pushover, Gotify, and generic HTTPS JSON endpoints.
Role fallback follows the same chain as contact email. Webhook URLs are private and are
never returned by public endpoints or configuration responses.

Each URL receives a separate random 32-byte HMAC key. The key is generated when the URL
is configured and no key exists, then stored at
`contact.<role>.webhooks.<transport>_secret` in `secrets.yml` (mode `0600`). It is
never shown in the admin UI or returned by an API. The operator reads it from that file
to configure a receiver. Requests include `X-Webhook-Signature` (HMAC-SHA256 over the
exact request body), `X-Webhook-Timestamp`, `X-Webhook-ID` (UUID v7), `X-Webhook-Event`,
and a project `User-Agent`. Receivers should reject timestamps more than five minutes
from their current time and compare signatures in constant time.

Failed non-2xx deliveries retry after 1 minute, 5 minutes, 15 minutes, 1 hour, 6 hours,
and 24 hours, reusing the original webhook ID for deduplication. After the final retry,
the failure is logged as `notify.webhook_failed` with rate limiting. Security report
notifications to Admin contain a summary only. Security-role reports contain the full
report only through its encrypted/PGP-protected path; abuse/general contact submissions
include the submission fields after spam filtering.

---

## Optional and Unsupported Integrations

LDAP, OIDC and SAML identity providers are supported, but a fresh installation has no identity
provider configured. Configure providers through the server authentication settings before users
can sign in through them.

The following integrations are not implemented or are excluded from this project:

- Native app association files (`/.well-known/apple-app-site-association`, `/.well-known/assetlinks.json`)
- Autodiscovery protocols (no CalDAV, CardDAV, Autoconfig)
- Federation (no ActivityPub or other federated protocols)
- Custom domain per-user routing (PART 36 not adopted)
- Organization/multi-tenant features (PART 35 not adopted)
