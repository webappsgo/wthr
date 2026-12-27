# CI/CD Rules (PART 28)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never use floating third-party workflow actions or unpinned third-party CI images where a SHA/digest is required.
- Never expose secrets to untrusted pull requests or grant workflows broader permissions than necessary.
- Never install toolchains inline in workflow steps or use Makefile as CI orchestration.
- Never report completion while a pushed provider CI run is pending or failing.
- Never omit `.env.example` and `.env.sample` from the placeholder-only exclusions in `.github/trufflehog-exclude.txt`.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Maintain provider-appropriate workflows and equivalent gates for the active hosting provider; keep the root Jenkinsfile current.
- Keep every present provider (GitHub, GitLab, Gitea, Forgejo, Jenkins) aligned; use explicit CI commands and run only checks/builds for files and features present.
- Use the prescribed Go toolchain container, least privilege, concurrency/cancellation, SHA/digest pinning, Renovate, and blocking secret/vulnerability scans.
- Configure truffleHog exclusions only for `AI.md`, `go.sum`, placeholder-only `.env.example`/`.env.sample`, and `testdata/`, plus any specifically justified non-production paths.
- Build/test directly in the CI container; do not require a runner-host Docker daemon except where the provider-specific rules explicitly require it.
- Validate staged workflow changes with the prescribed local workflow listing/checks before commit.
- After every push, inspect the actual triggered provider run and fix failures before completion.
- Keep releases reproducible and verify artifacts, checksums, and attestations as specified.
- Generate release provenance/attestations where the build platform supports them; do not make host-platform support a prerequisite.
- Keep workflow artifacts in provider-required ephemeral staging only; Jenkins staging is run-scoped and removed by workspace cleanup.
- Enforce the same minimum 60% Go unit-test coverage on every provider; endpoint and admin-route coverage is a separate 100% integration-test requirement.
- Expand release names, descriptions, links, and artifact paths before publishing; generate checksums/SBOM/provenance from the verified staged asset set.
- Mirror standard, devel, and AIO Docker tags when `DOCKER_USERNAME` is set, using `DOCKER_TOKEN` and optional `DOCKER_REGISTRY`/`DOCKER_ORG`; Jenkins uses a Secret Text credential named `DOCKER_TOKEN`.
- Set OCI documentation labels and manifest annotations from optional `DOCS_URL`, defaulting to the provider-appropriate repository `docs/` tree URL.
- Treat license scanning as recommended rather than a required project workflow; keep the required build, test, vulnerability, and secret-scan gates blocking.
- Never pin the Go compiler version in CI; use the rolling `casjaysdev/go:latest` toolchain image specified for Go projects.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Is local workflow validation the same as CI? | No; the provider's real run is final verification. | PART 28 |
| Which dependency updater is supported? | Renovate; do not configure Dependabot. | PART 28 |
| What follows a push? | Check every actual triggered CI run and resolve failures; pending is not complete. | PART 28 |

For complete details, see AI.md PART 28.
