# GitHub Repository Setup

## Actions and Package Permissions

Enable GitHub Actions for the repository and allow the workflows used by this
project. Keep the repository-wide workflow token at **read-only**. The Docker
jobs request `packages: write` only for image publication, and release jobs
request `contents: write` only when publishing release artifacts. Do not grant
workflows permission to create or approve pull requests.

For `ghcr.io/webappsgo/wthr`, set package visibility to **Public** if the images
are intended for public use. Package visibility is managed from the package's
GitHub settings.

## Workflows

The repository has these workflows under `.github/workflows/`:

| Workflow | Purpose |
|----------|---------|
| `ci.yml` | Build, test, lint, coverage, secret scanning, dependency/security checks, and workflow policy checks for eligible pushes and pull requests; weekly security scan; manual dispatch |
| `docker.yml` | Standard image builds for eligible pushes to `main`, version or beta tags, scheduled runs, and manual dispatch |
| `docker-aio.yml` | All-in-one image builds for eligible pushes, tags, and manual dispatch |
| `devel.yml` | Development builds on eligible `main` pushes, daily schedule, and manual dispatch |
| `beta.yml` | Beta artifacts for `*-beta` tags and manual dispatch |
| `release.yml` | Stable release artifacts for `v*` tags and manual dispatch |

The standard Docker workflow publishes images with the commit identifier and,
for stable version tags, the version, `latest`, and year-month tags. Beta tags
produce beta images. The release workflow builds the eight platform targets,
checksums, and source archive and publishes the release; it never deletes an
existing tag or release.

## Local Build Commands

Run project builds through the Docker-backed Makefile:

```bash
# Build debug binaries for all supported platforms
make build

# Build production binaries, a source archive, and checksums; this does not publish
make release

# Build and exercise the local host-platform image; this does not push
make docker

# Run the project's test, lint, security, and coverage gates
make test
```

`make release` does not create a GitHub Release. CI publishes tagged releases.
The Makefile has no `lint`, `dev`, or `release-check` target. MkDocs can be
built after installing `docs/requirements.txt`:

```bash
python -m mkdocs build --strict
```

## Workflow Validation

Use `actionlint` for GitHub workflow syntax and policy checks. `act` may help
with local job-level experiments, but a successful local run does not replace
the actual GitHub Actions result. Do not run publishing workflows locally with
production credentials.
