# Makefile Rules (PART 26)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never add Makefile targets beyond `build`, `test`, `lint`, `release`, `docker`, `clean`, and `help`.
- Never use Makefile as CI/CD orchestration, build Go on the host, or bypass the prescribed Docker toolchain.
- Never put build outputs or caches in the checkout or use broad cleanup paths.
- Never let the Makefile tag, publish, or push release artifacts.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use IDEA.md/remote/path fallback for project identity and stable `internal_name` for the project-scoped temp root.
- Build all eight server/CLI targets through one bounded toolchain container invocation; preserve the shared cache and resource limits.
- Keep caches and outputs under the project-scoped temp root, outside the checkout.
- Make `test` run the prescribed lint, security, unit/coverage, and binary checks; maintain its coverage gate.
- Keep local build/version behavior aligned with `release.txt` and PART 13; CI owns tags and publishing.
- Use a unique ephemeral container name, resource limits, timeout, and cache mounts.
- Set `CGO_ENABLED=0` and `GOFLAGS=-buildvcs=false`; pass project-scoped Go caches and binary output paths into the toolchain container.
- Keep `test` within its specified Phase 1 gate; CI, release publication, and provider workflows stay outside Makefile targets.
- Keep `.ci-tmp/` out of the checkout and container build context; use the prescribed external project temp directories for all generated output.
- Read only the first line of `site.txt` for `OFFICIAL_SITE`; fall back to the environment variable only when the file is absent.
- Before build, release, and test work, clear the Go compile cache when it is at or above the 20 GB (`20480 MB`) cap.
- Collect Go coverage through `-test.gocoverdir` and `go tool covdata textfmt` under an exact project-scoped run directory; never use `-coverprofile` or leave coverage in the checkout.
- Use the rolling `casjaysdev/go:latest` toolchain without pinning a Go toolchain version; clear the shared compile cache at its configured size cap before build, release, or test work.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which targets are allowed? | Exactly `build`, `test`, `lint`, `release`, `docker`, `clean`, `help`; `help` is default. | PART 26 |
| Where do outputs go? | `$PROJECT_TMP_DIR/go/bin` and `release`; caches are also project-scoped and external to checkout. | PART 26 |
| Does the Makefile publish? | No; CI/CD handles tags and publication. | PART 26, 28 |

For complete details, see AI.md PART 26.
