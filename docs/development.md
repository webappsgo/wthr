# Development Guide

This guide describes the current Go project layout, containerized build and test workflow, and the documentation that must stay in sync with code.

## Requirements

- Docker with BuildKit/buildx for Go builds, tests, and container images
- Git
- Go is not required on the local machine; the Makefile uses `casjaysdev/go:latest`

The Makefile mounts the repository and the Go module/build caches into named, resource-limited containers. Do not run Go build or test commands directly on the local machine.

Do not run project binaries on the host during development, including `--help` and
`--version`. Run them in a project container or use the Incus-based test scripts.

## Project Layout

```text
src/
├── admin/          # Project-specific admin settings and validation
├── backup/         # Backup and restore
├── cli/            # Server CLI commands
├── client/         # Companion API client
├── cluster/        # Cluster enrollment and node management
├── config/         # Configuration and validation
├── database/       # Database setup and schemas
├── graphql/        # GraphQL schema and resolvers
├── paths/          # OS-specific directories and path resolution
├── scheduler/      # In-process scheduled work
├── signal/         # Platform-specific signal handling
├── server/
│   ├── handler/    # HTTP handlers
│   ├── middleware/ # HTTP middleware
│   ├── model/      # Server and user models
│   ├── service/    # Server-side services
│   ├── static/     # Embedded CSS, JavaScript and images
│   └── template/   # Embedded Go HTML templates
├── ssl/            # Certificate management and TLS configuration
├── svcmgr/         # OS service installation and control
└── util/           # Shared utilities
docker/             # Container definitions and compose files
docs/               # MkDocs source for Read the Docs and GitHub Pages
scripts/            # Project scripts
tests/              # Test runners and test support
```

## Build

Use the six existing Makefile targets. `make build` first removes prior build artifacts, then creates debug binaries for the supported platforms in `$PROJECT_TMP_DIR/go/bin/`; `make release` creates optimized production binaries, a source archive, and checksums in `$PROJECT_TMP_DIR/go/release/`. The default project temp path is `${TMPDIR:-$HOME/.local/tmp}/webappsgo/wthr`. Set `TMPDIR` to change its root, or set `PROJECT_TMP_DIR` to another external directory ending in `/webappsgo/wthr`; the Makefile rejects paths inside the checkout or outside that project namespace. Build, release, and test commands generate OpenAPI and GraphQL candidates under a unique `$PROJECT_TMP_DIR/runs/{run-id}/generated-api/` directory and compare both with the committed snapshots using `cmp`. Candidate generation never writes into the checkout.

```bash
make build
make release
make docker
make clean
```

`make docker` builds the image locally. CI publishes release images.

CI creates published releases and container images from the configured version tags. Local Makefile targets only build artifacts; they never create or push tags or publish releases.

GitHub Actions and Jenkins can mirror each published container tag to another
registry. Set `DOCKER_USERNAME` to enable mirroring. GitHub Actions also needs
the `DOCKER_TOKEN` secret; its `DOCKER_REGISTRY` and `DOCKER_ORG` values are
optional and default to Docker Hub and `DOCKER_USERNAME`. In Jenkins, add a
Secret text credential with the ID `DOCKER_TOKEN`; `DOCKER_REGISTRY` and
`DOCKER_ORG` are optional environment values with the same defaults. When
`DOCKER_USERNAME` is unset, the mirror steps are skipped.

Container image documentation labels and manifest annotations use the optional
`DOCS_URL` CI variable. When it is unset, each provider uses the repository's
`docs/` tree URL.

## Tests

Run the commit gate when validating a complete change:

```bash
make test
```

`make test` runs the Go tests in the project Go container, enforces the coverage threshold, and runs `tests/run_tests.sh` for the basic binary and route checks. Do not run `tests/run_tests.sh` again after `make test`; that repeats the same tier. Run `tests/incus.sh` separately for full init-system validation when Incus is available. `tests/e2e.sh` is a separate, on-demand browser suite.

Keep package tests beside the code they cover as `*_test.go`. Integration and binary tests belong under `tests/`. Do not bypass authentication in tests.

Set `WTHR_TEST_REDIS_URL` to a disposable Redis/Valkey URL to run the stream
consumer-group bootstrap regression test; the test removes only its unique
prefixed stream key when it finishes.

Set `WTHR_TEST_MSSQL_URL` to a disposable SQL Server database URL, or set
`WTHR_TEST_MSSQL_URL_FILE` to an owner-only file containing only that URL, to
run the Mixed Mode replica integration test. The test creates or verifies the
standard schemas and capture triggers, then exercises captured insert and
update events with the primary commit sequence; it removes its uniquely keyed
row and outbox entries afterward.

Remote database pools route the server and users schemas through separate
`srv_` and `usr_` table scopes. This keeps identically named replication
metadata tables isolated while both schemas share one remote database.
Both scopes allocate from the shared server sequence row, publish to one
ordered Valkey stream under a renewable publisher lease, and use a durable
per-replica cursor to reject gaps and ignore events already included in a
snapshot.

## Source Changes

Use the existing `src/admin`, `src/paths`, `src/signal`, `src/ssl`, `src/svcmgr`, `src/server/handler`, `src/server/model`, `src/server/service`, `src/config`, and `src/database` packages. `src/paths` is the explicit AI.md exception to singular Go source directory names because `path` would collide with the standard library package. HTTP handlers use the existing `net/http` and router patterns in `src/main.go`; do not introduce a second web framework.

Project-specific admin settings logic belongs in `src/admin`; HTTP rendering and routing stay in `src/server/handler`. Path resolution, certificate management, signal handling, and OS service management belong in their corresponding packages shown above.

Before changing a public API route, update the `### API routes` inventory in `IDEA.md`; before changing a project page or HTML action, update `### Page routes`. Then update the registered route, its tests, generated OpenAPI and GraphQL snapshots, and the relevant documentation. Run the candidate generator and compare its results with the committed snapshots; do not hand-edit generated files.

For configuration changes, update the relevant config definitions, validation, defaults, tests, and `docs/configuration.md`. User-visible strings must use the existing i18n catalog, with the same keys in every locale.

For scheduled work, use the in-process scheduler and its registered task definitions. Do not add machine cron or systemd timers for application tasks.

## Code Style

- Format Go with `gofmt` through the project build environment.
- Check errors and wrap them with useful operation context.
- Keep comments above the code they describe.
- Use Go `html/template` for HTML and keep page behavior usable with JavaScript disabled.
- Keep CSS mobile-first and use the shared theme tokens.
- Keep JavaScript in `src/server/static/js/app.js`; use progressive enhancement and no inline handlers.

## Contributor Workflow

Keep changes focused, update the relevant documentation, and run the project test and lint gates before submitting a GitHub pull request. Include a clear summary of the change and list the files it affects.

## Documentation

`docs/` contains only MkDocs documentation source. When user-visible behavior, API routes, configuration, CLI flags, or integrations change, update the corresponding pages and README in the same change. The canonical documentation URL is the responding Read the Docs host, then responding GitHub Pages, then the public repository's `docs/` directory. `IDEA.md` describes product behavior; `AI.md` is the read-only implementation specification.

Build or preview the documentation in an isolated documentation environment with the dependencies from `docs/requirements.txt` and `mkdocs.yml`.

## Next Steps

- [Installation](installation.md)
- [Configuration](configuration.md)
- [API Reference](api.md)
- [CLI Reference](cli.md)
- [Admin Panel](admin.md)
