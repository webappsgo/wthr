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

1. Startup and banner behavior still needs a full PART 8/11 comparison,
   including FQDN fallback behavior and remaining single-banner/log-line rules.
2. The required frontend browser matrix has not been run for no-JavaScript
   behavior, viewport sizes, both themes, RTL, accessibility, and stress
   content.
3. The full AI.md implementation review remains incomplete, including the
   `/server/**` pages and documentation pages.
4. The runtime image has not been rebuilt and verified after recent GeoIP and
   admin changes.

## Validation status

- Primary reports the wrapped focused Go package suite passed for `config`,
  `database`, `server/handler`, `server/middleware`, `server/service`,
  `swagger/generator`, `util`, `app`, and `client`; the reported handler and
  service runs took 80.094s and 39.317s.
- Primary reports wrapped ShellCheck passed for `tests/docker.sh` and
  `tests/e2e.sh`.
- The latest recorded full Go suite had no package failures but missed the
  aggregate coverage gate: 58.6% versus 60% required. No newer full-suite result
  was reported.
- Strict docs, multi-platform, focused browser, and Docker route/header/
  accessibility passes were recorded earlier, before the current changes.
- This audit agent ran no validation commands.

## Additional findings from current documentation and mail audit

- [x] Breach email content was hardcoded English and made unsupported claims. Localized template rendering and timeline-derived actions are present; the focused handler/service packages passed. Remove after commit.
- [x] `docs/api.md` omitted the compliance admin API despite registered endpoints. The route reference and generated OpenAPI operations are present; the focused `swagger/generator` package passed. Remove after commit.

## Fixed in current worktree; remove after commit

- [x] PART 20 private/internal IP handling no longer applies the `unknown_behavior: block` policy to internal addresses, and failed/invalid refreshes record per-database degraded health state. AI.md `:39640`, `:39644`, `:39737`.
- [x] PART 5 `PUBLIC_ORIGIN` is no longer read as an environment override; current AI.md `:14879` says `server.public_origin` has no environment variable. The documented `DOMAIN` fallback remains.
- [x] PART 30 ReadTheDocs Python version was updated to 3.14. Strict docs verification after this change remains an open verification item in TODO.AI.md.
- [x] DOMAIN normalization now removes supported scheme, path/query/fragment, port, trailing dot, and case, and rejects other schemes/userinfo as required by AI.md `:14918`; shared resolver consumers use the normalized entries.

## Current review findings

- [ ] PART 8 / PART 10 mirror recovery implementation is present: the `database_mirror_sync` scheduler calls `DualDB.SyncMirror`, which invokes journal replay, full snapshot recovery, and connected-mirror reconciliation. Mirror transitions and conflicts emit audit events and notifications; `/server/healthz`, the admin banner, and maintenance middleware expose degraded/sync state. Tests cover replay, conflict handling, and maintenance writes. Primary validation is pending. AI.md `:13930-14008`.
- [ ] PART 8 startup ordering and PART 5/12 FQDN validation were updated in this worktree; primary validation is pending.
- [ ] PART 6 requires `IsAppModeDev()` to be true in development and debug modes; the helper and regression assertion were updated. Primary validation is pending.
- [ ] PART 5's closed environment-variable contract and `docs/configuration.md` reject `TEMP_DIR`, but `Paths.Override` applied it. Removed the unsupported override and changed path tests to isolate the OS temp root with `TMPDIR`; primary path tests are pending.
- [ ] PART 17 login rules forbid a link from the login card to the public site; login and registration templates had “Back to Weather” links. Removed those links and their unused translation keys from all locales; primary page/i18n tests are pending.
- [ ] `docs/admin.md` described a maintenance-mode toggle despite PART 5 requiring the page to be read-only with recovery via self-healing or CLI. Updated the description and troubleshooting guidance; primary docs verification is pending.
- [ ] The admin guide omitted current URL Detection, public content/footer editors, and announcements, and its CORS summary said “allow all” without the required fallback order. Updated these sections; primary docs verification is pending.
- [ ] `docs/admin.md` listed “database paths” and all SSL certificates as restart-required. PART 5/SSL rules specify `db.*`, the TLS listener keys, daemon/PID settings, and audit log setup; Let's Encrypt settings reload. Updated the list accordingly; primary docs verification is pending.
- [ ] Public server pages had external links using `target="_blank"` without `rel="noopener noreferrer"`. Added isolation attributes to hurricane, about, help, earthquake, and API documentation pages; primary template/security checks are pending.
- [ ] PART 16 operator-authored about/privacy/terms/help markup rendered outside labeled cards and headings were not re-leveled. Added labeled cards, translated headings, h3+ heading releveling and sanitization support; the page-shell test now renders these branches. Primary template/i18n tests are pending.
