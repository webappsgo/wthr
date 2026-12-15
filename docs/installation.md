# Installation

This guide covers the supported install paths for Weather.

## Requirements

- Linux, macOS, Windows, or FreeBSD
- amd64 or arm64
- Docker for containerized deployment, or a system service manager for native installs

## Install the web app

Open the service over HTTPS and visit `/server/help#install` for the browser-specific steps. The
Help page's Install button appears only when the browser offers an installation prompt. Safari on
iPhone and iPad uses **Share → Add to Home Screen**; Firefox on desktop does not support app
installation. The site does not show installation controls elsewhere.

The service worker caches static assets and public pages that the server marks as safe for offline
use. A previously visited public page may therefore be available without a connection. Account
pages and API requests require a live server connection; offline changes are not queued or synced.

## Docker

### Single Container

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

## Binary

### Download

```bash
curl -q -LSsf -O https://github.com/webappsgo/wthr/releases/latest/download/wthr-linux-amd64
chmod +x wthr-linux-amd64
sudo mv wthr-linux-amd64 /usr/local/bin/wthr
```

### Run

```bash
wthr
```

On first run, wthr generates `server.yml` in `{config_dir}` and creates its data/log directories automatically.

## Service Installation

### All platforms

Let the binary install itself. `--service --install` detects the service manager of the machine (systemd, OpenRC, runit or SysVinit on Linux; rc.d on BSD; launchd on macOS; Windows Service), writes the service file, enables the service and starts it:

```bash
sudo wthr --service --install
```

Without root or administrator access the command offers to escalate, and falls back to a user service (`systemd --user` on Linux, a LaunchAgent on macOS) when escalation is declined or impossible. On Windows run it from an elevated prompt; the service runs as the Virtual Service Account `NT SERVICE\wthr`.

The service starts as root only to bind its ports, then the binary drops privileges to the `wthr` account (no `User=`, `command_user` or `--chuid` in any service file). Control and inspect it with:

```bash
sudo wthr --service restart
wthr --service status
sudo wthr --service --disable
sudo wthr --service --uninstall
```

`--disable` stops the service and removes it from auto-start but keeps the service file, data and account, so `--install` enables it again. `--uninstall` asks for confirmation, then stops and removes the service, deletes the config, data, cache, log and backup directories and the service account, and leaves the binary for you to remove.

Typical runtime locations follow AI.md PART 4:

- Config: `{config_dir}`
- Data: `{data_dir}`
- Logs: `{log_dir}`

## Setup

The server is functional immediately on first run. Replace `YOUR_SERVER` with
the URL of your deployed instance. Open the configured admin base path, then
submit the setup token at its `/setup` path. For example, when the admin path
is `administration`, use these URLs:

- `/server/administration`
- `/server/administration/setup`

After setup, use:

- Admin panel: `/server/{admin_path}`
- Health: `/server/healthz`
- Swagger UI: `/server/docs/swagger`
- OpenAPI JSON: `/api/v1/server/swagger`

## Verification

```bash
wthr --version
wthr --status
curl -q -LSsf https://YOUR_SERVER/server/healthz
```

## Building From Source

Use the existing project targets:

```bash
make build
make release
make test
```

## Next Steps

- [Configuration](configuration.md)
- [Admin Panel](admin.md)
- [API Reference](api.md)
