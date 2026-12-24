# CLI Reference

Weather ships with the server binary (`wthr`) and a companion client (`wthr-cli`).

## Server CLI

Basic usage:

```bash
wthr [flags] [command]
```

Common flags:

| Flag | Purpose |
|------|---------|
| `--help` | Show help |
| `--version` | Show version |
| `--status` | Show server health and status |
| `--mode` | Set `production` or `development` |
| `--config {config_dir}` | Override config directory |
| `--data {data_dir}` | Override data directory |
| `--cache {cache_dir}` | Override cache directory |
| `--log {log_dir}` | Override log directory |
| `--backup {backup_dir}` | Override backup directory |
| `--pid {file}` | Override PID file path |
| `--port N` | Override listen port |
| `--address HOST` | Override listen address |
| `--baseurl PATH` | Set the URL path prefix (default `/`) |
| `--daemon` | Run as a background daemon |
| `--debug` | Enable debug mode |
| `--i2p` | Enable the I2P eepsite for this start |
| `--color {auto|yes|no}` | Set terminal color behavior |
| `--lang CODE` | Set output language |
| `--service CMD` | Manage the installed service; see `wthr --service --help` |
| `--maintenance CMD` | Run maintenance operations; see `wthr --maintenance --help` |
| `--update [CMD]` | Check or perform updates; see `wthr --update --help` |
| `--shell CMD` | Print shell completions or initialization; see `wthr --shell --help` |

Useful commands:

```bash
wthr --status
wthr --maintenance
wthr --update
wthr --service
```

## Client CLI

Global flags:

| Flag | Purpose |
|------|---------|
| `--server URL` | Select a server; it must pass `/api/autodiscover` validation |
| `--token TOKEN` | Authenticate with an API token |
| `--token-file FILE` | Read the API token from a file |
| `--user NAME` | Weather commands do not accept a user context |
| `--config NAME` | Load a named `cli.yml` profile |
| `--format FORMAT` | Select `table`, `json`, or `plain` output |
| `--debug` | Enable debug output |
| `--color MODE` | Select `auto`, `on`, or `off` color output |
| `--update MODE` | Check or install an update (`check` or `yes`) |
| `--lang CODE` | Select output language (`auto`, `en`, `es`, `zh`, `fr`, `ar`, `de`, `ja`) |
| `--shell completions` | Print shell completion definitions |
| `--shell init` | Print a shell initialization command |
| `-v`, `--version` | Show version information |
| `-h`, `--help` | Show help |

Weather commands are `current`, `forecast`, `alerts`, `moon`, `moon-calendar`,
`sun`, `locations`, `severe-weather`, `history`, `earthquakes`, and `hurricanes`.
Authentication commands are `login` and `logout`. There are no `config` or
`version` subcommands; use the documented flags. Run `wthr-cli --help` for the
complete syntax and examples.

Server administration requests use `--admin server request METHOD PATH [JSON]`.
The path must stay under `/api/{api_version}/server/{admin_path}/`; the command
uses the configured bearer token and prints the JSON response. See the server
API reference for endpoint contracts.

Install the companion client:

```bash
curl -q -LSsf -O https://github.com/webappsgo/wthr/releases/latest/download/wthr-cli-linux-amd64
chmod +x wthr-cli-linux-amd64
sudo mv wthr-cli-linux-amd64 /usr/local/bin/wthr-cli
```

The client resolves its server in this order: `--server`,
`WTHR_SERVER_PRIMARY`, `DOMAIN` with optional `PORT`, `server.primary` in
`cli.yml`, configured cluster nodes, then the embedded official site. Each
candidate must answer `/api/autodiscover` with this project's identity. The
interactive client opens setup when none passes; noninteractive commands
report the sources tried and require a valid server.

The client refreshes cluster nodes from the server health response and tries
those configured nodes after connection failures to the preferred server.

`WTHR_SERVER_PRIMARY` selects this project's server for one run and is checked
before `DOMAIN`. `DOMAIN` is the server host or full URL, optionally with
`PORT`, shared by the server and clients in the same container or CI job. Both
values are validated through `/api/autodiscover` and neither is saved. Token
Token lookup starts with `--token` and `--token-file`, then uses `WTHR_TOKEN`
or the generic `TOKEN` fallback, followed by `cli.yml` `auth.token`,
`auth.token_file`, and the default `token` file. Environment tokens are never
saved to `cli.yml`.

To select a server explicitly:

```bash
wthr-cli --server "$SERVER_URL" --token "$WTHR_TOKEN"
```

Common usage:

```bash
wthr-cli --help
wthr-cli --lang es --help
wthr-cli --update check
wthr-cli --update yes
wthr-cli current --location "Brooklyn,NY"
wthr-cli forecast --zip 10001
wthr-cli alerts
wthr-cli moon
```

The client checks `/api/autodiscover` for a newer platform build on each
command. In an interactive terminal it offers to install an available update;
`--update check` prints the update status. Explicit `--update yes` installs
without prompting. In non-interactive runs, bare `--update` and `--update yes`
install only when `update.auto` is enabled in `cli.yml`; otherwise they return
an error. Updates require an HTTPS server and a matching SHA-256
checksum from autodiscovery. If the server requires a newer minimum client
version, ordinary requests stop until the client is updated.

Set `lang` in `cli.yml` or pass `--lang CODE` to choose the output language.
The default `auto` value detects the language from `LC_ALL` or `LANG`, then
falls back to English.

## Output and Status

```bash
wthr --status
wthr-cli --help
```

The CLI honors the project color/plain-output rules. A non-empty `NO_COLOR` and
non-TTY stdout disable ANSI color and emoji. `TERM=dumb` disables configured
color and emoji; `--color=on` can restore ANSI color when `NO_COLOR` is unset and
stdout is a TTY. Inaccessible or non-interactive terminals use plain CLI mode. Every
TUI action has a corresponding command for screen-reader use. Shell completion
scripts are built in for bash, zsh, fish, powershell, and pwsh; `--shell init`
prints the appropriate initialization command.

## Configuration

- Server config: `{config_dir}/server.yml`
- Client config: `~/.config/webappsgo/wthr/cli.yml`

### Environment Variables

The client binary (`wthr-cli`) reads these environment variables
(command-line flags take precedence):

| Variable | Purpose |
|----------|---------|
| `WTHR_SERVER_PRIMARY` | Default server URL to connect to |
| `DOMAIN` | Server host or URL used when `WTHR_SERVER_PRIMARY` is unset |
| `PORT` | Optional port added to `DOMAIN` |
| `WTHR_SERVER_TIMEOUT` | Request timeout |
| `WTHR_TOKEN` | API token for authenticated requests; the environment value is never saved to `cli.yml` |
| `WTHR_OUTPUT_FORMAT` | Default output format (`table`, `json`, or `plain`) |
| `WTHR_OUTPUT_COLOR` | Color output mode |
| `WTHR_OUTPUT_EMOJI` | Enable or disable emoji in output |
| `WTHR_DEBUG` | Enable client debug output |

The default location is read from `cli.yml` or supplied with a command flag.
On Unix, the config and standalone token files must have mode `0600`; on
Windows, their ACL must restrict access to the running user and approved system
administrators. The client refuses to use credentials from files with broader
permissions. A revoked stored token is removed and the CLI reports that login
is required again.

When an unauthenticated create request returns an `owner_token`, the client
saves it to `auth.token` in the active `cli.yml` with mode `0600`. It reports
the save location once and sends the token on later requests. Explicit tokens
from `--token`, `--token-file`, or `WTHR_TOKEN` are never replaced.
`WTHR_OUTPUT_COLOR` accepts `auto` or a boolean value; `WTHR_OUTPUT_EMOJI`
accepts a boolean. A non-empty `NO_COLOR` always disables color and emoji, and
non-TTY stdout always disables both. `TERM=dumb` disables configured color and
emoji, while `--color=on` restores ANSI color only on a TTY without `NO_COLOR`.
Output preferences cannot override these gates.

Client update behavior can also be set in `cli.yml`:

```yaml
lang: auto
update:
  auto: false
  check_interval: per_invocation
  channel: stable
```

The client is short-lived and checks once per invocation. Interactive runs
prompt when an update is available. A non-interactive `--update` or
`--update yes` installs only when `update.auto` is true; otherwise it returns
an error.

The server binary (`wthr`) reads these directory overrides, used by its
`--maintenance` subcommands and by first-run directory resolution
(the matching `--config` / `--data` / `--log` flags take precedence):

| Variable | Purpose |
|----------|---------|
| `CONFIG_DIR` | Override the server config directory |
| `DATA_DIR` | Override the server data directory |
| `LOG_DIR` | Override the server log directory |

## Next Steps

- [Installation](installation.md)
- [Configuration](configuration.md)
- [API Reference](api.md)
