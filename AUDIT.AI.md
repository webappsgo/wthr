# AI.md Alignment Audit

## Completed in this work

- Corrected invalid head markup and moved page data carriers into the body.
- Fixed public/admin stylesheet selection and skip-navigation targets.
- Moved scheduler startup after task registration and routed scheduler logs to
  file-only logging.
- Replaced the standalone data-refresh ticker with a built-in scheduler task.
- Added warning-and-default boolean parsing for mode, debug, daemon, reverse
  proxy, cluster, setup, and I2P configuration paths.
- Applied configured development/debug mode to debug logging after config
  loads.
- Removed duplicate startup readiness/documentation output and made banner
  output a single synchronized write.
- Raised notification and avatar controls to the shared minimum target size.

## Remaining findings

1. GeoIP behavior still needs a PART 20 implementation comparison, especially
   always-active processing, source and database validation, unknown/Tor policy,
   content restrictions, admin controls, docs/translations and health states.
2. Startup and banner behavior still needs a full PART 8/11 comparison,
   including FQDN fallback behavior and remaining single-banner/log-line rules.
3. The required frontend browser matrix has not been run for no-JavaScript
   behavior, viewport sizes, both themes, RTL, accessibility, and stress
   content.
4. The full AI.md implementation review remains incomplete, including the
   `/server/**` pages and documentation pages.
5. The runtime image has not been rebuilt and verified after recent GeoIP and
   admin changes.

## Validation

- `gofmt` completed in the maintained Go toolchain container.
- `git diff --check` completed with no reported whitespace errors.
- Go tests, lint, and browser checks were not run in this session.

## Additional findings from current documentation and mail audit

- [ ] Breach email content was hardcoded English and made unsupported claims; route through localized template rendering and derive actions from the breach timeline. Implementation and locale updates are in the working tree; primary validation and commit remain.
- [ ] README feature summary omitted email verification, recovery/MFA details, compliance incident response, and backup encryption/restore. Feature bullets added; commit remains.
- [ ] IDEA.md API route inventory omitted all compliance admin API operations. Registered operations are now listed; generator snapshot must be refreshed and committed.
- [ ] IDEA.md page route inventory omitted compliance admin pages and actions. Registered page routes are now listed; commit remains.
- [ ] `docs/api.md` omitted the compliance admin API despite registered endpoints. Route reference added; commit remains.
- [ ] `docs/admin.md` omitted the compliance settings and breach response workflow. Guidance and API link added; commit remains.
- [ ] Generated `src/swagger/openapi.json` omitted registered compliance API operations. Do not edit the generated snapshot by hand; primary must regenerate and verify it from the IDEA inventory.

## Follow-up findings from 2026-12-06

- [ ] PART 10 requires libSQL/Turso remote-only support, but the remote driver registry and configuration normalization do not implement it; configuration documentation also omits it. Implement before documenting it as supported.
- [ ] PART 34 Automated Join requires no application data while enrollment is pending. The join gate is mounted, but `StartAutomatedJoin` clears it when bootstrap has written `Cluster.ID` even if `completePendingJoin` intentionally left `.cluster-join-pending` for a missing/invalid public URL or duplicate node ID. Keep the gate until the joined marker is written and exempt only the authenticated Node Identity settings recovery GET/POST route.
- [ ] PART 5's closed environment-variable inventory (`AI.md:8600-8618`) omits runtime reads of `SERVER_ADDRESS`, `REVERSE_PROXY`, `DAEMON`, and `ENVIRONMENT` in `src/app/run.go` and `src/app/rootphase.go`. Remove these unsupported overrides unless an authoritative AI.md rule is added.
- [ ] `AI.md:8600` says no other environment variable is read, while `AI.md:23084` explicitly accepts `PUBLIC_ORIGIN` as an environment alias for `server.public_origin`. This AI.md contradiction is already recorded in `~/Projects/github/webappsgo/TODO.SERVER.md:69`; template owner must classify its timing and precedence.
- [ ] PART 30 specifies ReadTheDocs Python 3.14, while `.readthedocs.yaml` used 3.12. Updated to 3.14; verify the strict MkDocs build and commit.
- [ ] `docs/security.md` misstated security headers and project-secret behavior. Updated browser/API header differences, the CSRF previous-key one-hour overlap, and SQLite versus remote restore behavior; review and commit.
