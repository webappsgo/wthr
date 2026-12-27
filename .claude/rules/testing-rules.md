# Testing Rules (PART 29, 30, 31)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never claim tests, lint, docs, accessibility, or browser review passed without checking actual output.
- Never run Go or project binaries on the host; use the prescribed Docker/container workflow.
- Never use tests dependent on live production state or leave test data/build output in the checkout.
- Never skip the strict documentation build or the required page/accessibility review.
- Never ship missing translations, invalid locale metadata, inaccessible controls, or undocumented behavior.
- Never leave run data, coverage, compose volumes, logs, or generated binaries in the checkout; run artifacts belong under `$PROJECT_TMP_DIR/runs/{run-id}/` and exact run dirs are removed afterward.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Run Phase 1 (`make test`) as the toolchain gate; it includes lint/security scans, unit tests, coverage, and basic binary validation as specified.
- Treat Phase 2 `tests/*.sh` binary-validation tiers as developer-initiated; run only when the task explicitly calls for binary testing/debugging or AI.md requires it.
- Use table-driven unit tests, project-scoped temporary test data, and the specified coverage threshold.
- Test route-specific CORS preflights, including GET-implied HEAD and the `404`/no-CORS response for unmatched paths.
- Test passkey login for both stored owner types, browser/API cookie separation, partial-session single use, and login-token revocation.
- Build ReadTheDocs strictly and verify internal links, routes, config examples, and commands.
- Check translations for key parity, placeholders, plurals, fallback, RTL, and layout; check keyboard, focus, labels, contrast, reduced motion, and screen-reader behavior.
- Run required browser/page matrices and report the actual environment and result.
- Render every registered page over HTTP and review layout in a headless browser; assert health markup and footer labels/address-row ordering against AI.md at 320, 768 and 1280 px.
- Validate every health check label, degraded-reason key, and section heading across all eight locales; reject generic unknown-check labels in rendered output.
- Test admin routes through setup-token account creation and prove unauthenticated, valid-session, and invalid-credential behavior; debug never bypasses auth.
- Keep capacity and soak checks explicitly started and separate from routine `make test`; reports are outside the project tree.
- Capacity acceptance holds 500,000 connections for 2–3 minutes (3 by default), then runs a 2-minute soak at the specified share with its own baseline. A 24-hour soak runs only when the user explicitly requests it.
- Test typed API response allow-lists, malformed response handling, log API filters/size limits/audit events, and database credential preserve/clear semantics.
- Run both required phases for full alignment: the `make test` toolchain gate and the route-complete binary/browser tiers required by the current task; exercise every project endpoint and admin route.
- Keep `tests/run_tests.sh` as the Docker-only basic tier; the Incus, VM, and Chromium E2E suites are separate tiers with isolated networks and exact cleanup.
- Keep browser E2E deterministic and offline: seed fresh fixtures, stub external dependencies, start one server per suite, and retain failure artifacts only in the exact project-scoped run directory.
- Build docs locally even without a configured host; use a responding Read the Docs URL, then GitHub Pages, then the public repository `docs/` URL for badges and links, and report `docs host not configured` as an owner follow-up when no hosted docs URL answers.
- In layout tests, assert untouched controls have no invalid styling, buttons have at least `--space-4` below their preceding control, and visible timestamps match locale `format.datetime` (except a live clock).
- Preserve every unedited field in partial form updates; exercise exact success status codes and validate request dates/timestamps in UTC as defined by the owning route contract.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| What is the routine toolchain gate? | Phase 1: `make test` in Docker. | PART 29 |
| When are binary scripts run? | Phase 2 is manual/developer-initiated, with the triggers defined by PART 29. | PART 29 |
| What verifies docs? | The strict configured documentation build, not a successful source compile. | PART 30 |
| What does accessibility verification include? | Automated and manual keyboard, assistive technology, contrast, RTL, and responsive checks. | PART 31 |

For complete details, see AI.md PART 29, 30, 31.
