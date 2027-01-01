# Weather Service

[![Build](https://github.com/webappsgo/wthr/actions/workflows/ci.yml/badge.svg)](https://github.com/webappsgo/wthr/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/webappsgo/wthr)](https://github.com/webappsgo/wthr/releases)
[![Docs](https://img.shields.io/badge/docs-repository-blue)](https://github.com/webappsgo/wthr/tree/main/docs)
[![License](https://img.shields.io/badge/license-MIT%20source%20%7C%20GPL--3.0%20binaries-blue.svg)](LICENSE.md)

## About

A unified weather information platform that aggregates global meteorological data from authoritative sources into a single, accessible service for developers, businesses, and end users.

Weather Service combines forecasts, severe weather alerts, earthquakes, hurricanes, and lunar data from 10+ government agencies worldwide through one consistent API and web interface.

## Official Site

https://wthr.top

## Features

- Global weather forecasts (16-day), hourly weather and air quality via Open-Meteo, available through typed GraphQL weather queries
- Severe weather alerts from 6 countries (NOAA, Environment Canada, UK Met Office, BOM, JMA, CONAGUA)
- Real-time earthquake monitoring via USGS
- Hurricane/tropical storm tracking via NOAA NHC
- Moon phase calculations
- Installable web app with an offline fallback for previously visited public pages
- Automatic IP-based location detection
- Operator-configured GeoIP country rules for public earthquake details, alongside the standard security checks
- WebSocket real-time notifications
- Signed role-based contact and security webhooks with durable retries
- Single static binary with all assets embedded
- Multi-platform (Linux, macOS, Windows, FreeBSD - amd64/arm64)
- Production grade with always-on, configurable rate limiting, caching, and health checks
- Cluster administration for node enrollment, status, shared settings, and removal
- Tor hidden service (enabled by default when the Tor binary is found; can be disabled by the operator)
- I2P eepsite support with a container-aware default, a managed i2pd router or an external SAM bridge
- User accounts with saved locations and alert subscriptions (password auth, optional TOTP/passkey 2FA)
- Guest and per-user theme/language preferences (`/server/preferences`)
- Eight languages: English, Spanish, French, German, Italian, Arabic (right-to-left), Chinese, Japanese; see [Translating](docs/translating.md)
- Locale-aware dates and times, with human-readable counts, sizes, and durations on server pages
- MCP server (Streamable HTTP) so AI assistants can use the weather API; help at `/server/help/mcp`
- Server Admin sign-in with passwords and optional passkey verification
- TOTP and WebAuthn/passkey two-factor enrollment for regular users
- One-time recovery keys for account recovery (shown once, hashed at rest)
- Public user profiles with visibility controls and Gravatar or uploaded avatars
- Registration modes configurable by the operator (see Configuration)
- LDAP and OIDC single sign-on for user accounts
- SAML single sign-on with configurable providers
- User self-service: change email/password, manage sessions, download data, delete account
- Email verification for new accounts and email changes, with operator-configurable registration modes
- Account security: passkeys, TOTP, one-time recovery keys, and fresh identity checks for sensitive actions
- Privacy and compliance controls for configurable standards, audit trails, data requests, and breach response
- Encrypted backups, scheduled retention, integrity verification, and controlled restore workflows
- Configurable log formats, filtered exports, format previews, and generated Fail2ban rules
- Optional asynchronous RFC 5424 syslog delivery over UDP, TCP, or verified TLS
- Optional bounded, asynchronous Loki log delivery with redaction and Bearer or Basic authentication
- Admin panel: dashboard, server/security/network config, users, notifications, scheduler, cluster, help
- GraphQL API alongside the REST and Swagger surfaces

Not adopted for this project: organization/multi-tenant features (AI.md PART 35)
and custom domains (AI.md PART 36). Neither appears in the codebase.

## Production

### Docker (Recommended)

```bash
docker run -d \
  --name wthr \
  -p 172.17.0.1:64580:80 \
  -v ./volumes/config:/config:z \
  -v ./volumes/data:/data:z \
  ghcr.io/webappsgo/wthr:latest
```

### Docker Compose

```bash
curl -q -LSsf -O https://raw.githubusercontent.com/webappsgo/wthr/main/docker/docker-compose.yml
docker compose up -d
```

For a single-container deployment with bundled PostgreSQL and Valkey, use the
all-in-one image and compose file:

```bash
curl -q -LSsf -O https://raw.githubusercontent.com/webappsgo/wthr/main/docker/all-in-one.yml
docker compose -f all-in-one.yml up -d
```

### Binary

```bash
# Download latest release
curl -q -LSsf -O https://github.com/webappsgo/wthr/releases/latest/download/wthr-linux-amd64

# Make executable and run
chmod +x wthr-linux-amd64
./wthr-linux-amd64
```

### Service

The binary installs itself as a service for systemd, OpenRC, runit, SysVinit (Linux), rc.d (BSD), launchd (macOS) or Windows Service. It starts as root so it can bind privileged ports, then drops to its own unprivileged `wthr` account.

```bash
sudo mv wthr-linux-amd64 /usr/local/bin/wthr
sudo wthr --service --install
wthr --service status
```

`--service --install` enables and starts the service; it falls back to a user service when no administrator access is available.

## CLI Client

A companion CLI client is available for interacting with the server API.

### Install

```bash
# Download latest release
curl -q -LSsf -O https://github.com/webappsgo/wthr/releases/latest/download/wthr-cli-linux-amd64
chmod +x wthr-cli-linux-amd64
sudo mv wthr-cli-linux-amd64 /usr/local/bin/wthr-cli
```

### Configure

```bash
# Replace YOUR_SERVER with your deployed instance URL.
# Connect to your server (creates ~/.config/webappsgo/wthr/cli.yml)
wthr-cli --server https://YOUR_SERVER --token YOUR_API_TOKEN
```

### Usage

```bash
wthr-cli --help
wthr-cli --lang es --help
wthr-cli --update check
wthr-cli --update
wthr-cli current --location "Brooklyn,NY"
wthr-cli forecast --zip 10001
wthr-cli alerts
wthr-cli moon
```

The client checks for a newer version on each invocation. It offers an update
in an interactive terminal; `--update check` reports availability. Explicit
`--update yes` installs without prompting. A non-interactive `--update` or
`--update yes` installs only when `update.auto` is enabled in `cli.yml`; otherwise
the command reports an error. Updates use the connected server's HTTPS
autodiscovery endpoint and SHA-256 checksum.
Use `--lang CODE` to choose the output language; `auto` detects the locale.
See the [CLI reference](docs/cli.md) for configuration and details.

For screen-reader use, set `display.mode: tui` in `cli.yml`, or use CLI commands,
which print plain text in order.

## Configuration

Configuration is auto-generated on first run. Edit it through the configured admin panel at `/server/{admin_path}` (`/server/administration` by default).

Key settings:
- `server.port` - Listen port (auto-selected in the 64000-64999 range on first run, then persisted; set explicitly to override)
- `server.address` - Listen address (default: `[::]`)
- `server.mode` - production or development
- `user.registration.mode` - controls public self-registration. `open` is the
  default; `private` disables public registration while admin invitations and
  direct account creation remain available. Existing users can still sign in.
- Admin direct-create never sets a user's password. It sends a single-use
  24-hour password-setup link through SMTP or returns a copyable link for
  manual delivery; the user sets the password and activates the account.

The configuration directory is selected from `CONFIG_DIR` or the operating
system user's standard configuration path. `server.yml` contains this node's
listener and database settings. Operator drop-ins live in `server.d/`; shared
settings in Cluster Mode come from the database and are written to the generated
`server.d/cluster.yml`. Credentials live in `secrets.yml`. Configuration files
are reloaded when changed.

The administrator's Logs pages configure log formats and optional remote sinks.
They also provide filtered exports, an optional 30-second page refresh that
preserves filters, and generated Fail2ban filter and jail files; the server does
not install or modify Fail2ban or firewall settings.

```yaml
server:
  port: 64580
  address: "[::]"
  mode: production
  admin_path: administration
  api_version: v1
user:
  registration:
    mode: open
```

The administrator's **Branding** page edits the application title, theme,
custom page content and SEO metadata. Uploaded branding images are stored in
the private assets directory. Existing branding keys remain in their source
file. Installations older than the reset cutoff have their application tables
and app-owned configuration, data, cache, log and backup contents deleted
without a backup. Database connection settings, TLS/overlay directories, and
the audit log are kept; operators must reconfigure the server after reset.

## API

Full API documentation is available at `/server/docs/swagger`, with OpenAPI JSON at `/api/v1/server/swagger`. GraphQL (queries only) is at `/api/v1/server/graphql`, with an interactive playground at `/server/docs/graphql`.
The GraphQL `weather` and `weatherForecast` fields expose typed current weather, today's hourly
forecast, multi-day hourly forecasts, and air quality when available, matching the REST data.
The versioned API root, `/api/v1/`, returns the current API version and links to its documentation.
The admin API also exposes validated log settings, filtered log exports, generated Fail2ban
files, and log format previews under `/api/v1/server/{admin_path}/logs`.

### Health Endpoints

| Endpoint | Description |
|----------|-------------|
| `GET /server/healthz` | Frontend health/status route |
| `GET /healthz` | Optional root alias when `healthz.root.enabled` is true |
| `GET /api/v1/server/healthz` | API health route (unversioned alias: `/api/healthz`) |

The frontend health route negotiates HTML, localized human-readable text, or
JSON with `Accept: application/json`. The API route returns JSON by default;
`/api/v1/server/healthz.txt` and `Accept: text/plain` return machine-readable
text. Health output includes safe component status, Tor/I2P lifecycle state,
and whether local rate-limit counters are serving as an external-cache fallback.

### Weather Endpoints

| Endpoint | Description |
|----------|-------------|
| `GET /api/v1/weather` | Current weather (auto-detect location) |
| `GET /api/v1/weather/:location` | Current weather, today's hourly forecast, and air quality when available for a location |
| `GET /api/v1/weather/forecast` | Multi-day forecast (up to 16 days), hourly conditions, and air quality when available |
| `GET /api/v1/ip` | Client IP and geolocation info |
| `GET /api/v1/weather/locations` | Auto-detect location from IP |

### Severe Weather & Natural Events

| Endpoint | Description |
|----------|-------------|
| `GET /api/v1/severe-weather` | Active severe weather alerts |
| `GET /api/v1/severe-weather/:id` | Get specific alert by ID |
| `GET /api/v1/earthquakes` | Recent earthquake data (USGS) |
| `GET /api/v1/earthquakes/:id` | Get specific earthquake by ID |

### Astronomical Data

| Endpoint | Description |
|----------|-------------|
| `GET /api/v1/moon` | Moon phase, illumination, rise/set |
| `GET /api/v1/moon/calendar` | Moon phases for a month |
| `GET /api/v1/sun` | Sunrise, sunset, day length |

### Location Management (authenticated)

| Endpoint | Description |
|----------|-------------|
| `GET /api/v1/users/locations` | List saved locations |
| `POST /api/v1/users/locations` | Save a new location |
| `GET /api/v1/locations/search` | Search for locations |

### Examples

Replace `YOUR_SERVER` with the base URL of your deployed instance.

```bash
# Weather for location
curl -q -LSsf https://YOUR_SERVER/api/v1/weather/Brooklyn,NY

# Severe weather
curl -q -LSsf https://YOUR_SERVER/api/v1/severe-weather

# Moon phase
curl -q -LSsf https://YOUR_SERVER/api/v1/moon
```

## Other

### Data Sources

- **Weather**: [Open-Meteo](https://open-meteo.com/)
- **US Alerts**: [NOAA NWS](https://www.weather.gov/)
- **Hurricanes**: [NOAA NHC](https://www.nhc.noaa.gov/)
- **Earthquakes**: [USGS](https://earthquake.usgs.gov/)
- **US ZIP-code locations**: [GeoNames postal-code data](https://download.geonames.org/export/zip/US.zip), licensed under [CC BY 4.0](https://download.geonames.org/export/zip/readme.txt). Coordinates represent ZIP-code locations and are not USPS delivery boundaries.
- **GeoIP**: [sapics/ip-location-db](https://github.com/sapics/ip-location-db)

### Troubleshooting

- Check logs: `docker logs wthr`
- Health check: `curl -q -LSsf https://YOUR_SERVER/server/healthz` (replace `YOUR_SERVER` with your deployed instance URL)
- Port in use: `netstat -tulpn | grep :80`

### Support

- Documentation: https://github.com/webappsgo/wthr/tree/main/docs
- Issues: https://github.com/webappsgo/wthr/issues

## Development

**Development instructions are for contributors only.**

### Prerequisites

- Docker (for containerized builds)
- Make

### Build

```bash
# Clone
git clone https://github.com/webappsgo/wthr
cd wthr

# Debug build (all supported platforms, outputs to $PROJECT_TMP_DIR/go/bin/)
make build

# Production build and checksums (outputs to $PROJECT_TMP_DIR/go/release/)
make release

# Test
make test
```

### Browser end-to-end tests

Run the on-demand browser suite with Docker and headless Chromium:

```bash
./tests/e2e.sh
```

It exercises server-rendered pages, no-JavaScript login and navigation, full-browser account flows, linked administration pages, and responsive theme/language layouts. This longer beta check is separate from `make test`. To run one Go E2E test by name, set `WTHR_E2E_TEST_FILTER`, for example:

```bash
WTHR_E2E_TEST_FILTER=TestBrowserAdminLogin ./tests/e2e.sh
```

For a focused responsive layout run, set `WTHR_E2E_LAYOUT_PATH` to one page route,
such as `/debug/components`, and `WTHR_E2E_LAYOUT_WIDTH` to one viewport width,
such as `320`. These options limit the layout matrix to that page and width while
keeping the selected E2E test intact. `WTHR_E2E_TIMEOUT` adjusts the run timeout,
and `WTHR_E2E_ADMIN_PATHS` selects registered admin pages.

### Project Structure

```
src/           # Source code
tests/         # Test files
docker/        # Docker files
```

## Disclaimer

This software is provided "as is" without warranty of any kind. Use at your own risk.

- **No Warranty**: The authors are not responsible for any damages, data loss, or issues arising from use of this software
- **Not Professional Advice**: Weather data is provided for informational purposes only and should not be used as the sole basis for safety decisions during severe weather
- **Third-Party Services**: This software aggregates data from external APIs (Open-Meteo, NOAA, USGS, etc.) - their terms of service and data accuracy apply separately
- **Security**: While we strive to follow security best practices, no software is guaranteed to be free of vulnerabilities
- **Production Use**: Evaluate thoroughly before deploying in production environments

By using this software, you acknowledge that you have read and understood this disclaimer.

## License

Source: MIT. Binaries: GPL-3.0-or-later. See [LICENSE.md](LICENSE.md).
