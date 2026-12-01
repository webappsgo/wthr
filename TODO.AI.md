# TODO.AI.md

- [ ] Complete GeoIP alignment with AI.md PART 20: always-active behavior, unknown/Tor policy, content restrictions, admin controls, docs/translations, and final runtime verification.
- [ ] Review all AI.md parts against implementation, including every `/server/**` page and documentation page; resolve all concrete gaps.
- [x] Complete the PART 16 CSS architecture cleanup: move public/admin page placement into `public.css` and `admin.css`, define component dimensions through shared tokens, bring all touch controls to the required target size, and align public header classes with the component catalog.
- [ ] Complete the PART 16 frontend review matrix for JavaScript-disabled behavior, responsive viewports, themes, RTL, accessibility, and stress content; repair any findings.
- [ ] Finish the PART 8/11 startup and banner audit, including FQDN fallback behavior and ensuring all startup output follows the single-banner/log-line rules. This pass removed duplicate startup status messages, routed standard-library logs through the application logger, and stopped inventing a localhost URL when no host resolves; a full spec comparison remains.
- [ ] Rebuild and verify the runtime image after the latest GeoIP and admin changes, including packages, Tor, and database health.
- [ ] Validate all provider workflows, commit and push the completed alignment on `main`, then resolve any failing GitHub Actions checks.
