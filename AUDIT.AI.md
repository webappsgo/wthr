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
