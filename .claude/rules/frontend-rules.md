# Frontend Rules (PART 16, 17)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never let JavaScript be required for a page or form to work; never use `innerHTML`, `insertAdjacentHTML`, `document.write`, `eval`, or `new Function` in `app.js`.
- Never exceed the closed JavaScript allowlist or its 1,500 nonblank/noncomment-line budget; declare each additional product feature and rationale in IDEA.md.
- Never use unlayered CSS, undeclared colors/tokens/classes, framework utility classes, ID selectors, magic z-index values, physical directional properties, or `!important` outside the allowed print/reduced-motion blocks.
- Never ship inline style/script/handlers, broken links or assets, visible missing translations, browser errors, unlabeled controls, or horizontal overflow.
- Never put the fixed navigation drawer under clipping/transformed ancestors or keep it inside the header.
- Never render untrusted SVG from a same-origin URL or `data:` URI; active SVG is attachment-only unless represented by a safe raster derivative.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use server-rendered Go templates and the shared public/account/admin layouts and prescribed partials.
- Keep project CSS in `common.css`, `components.css`, `public.css`, and `admin.css`, with the prescribed layers, tokens, named breakpoints, and semantic classes.
- Make every route and form work as a normal server-rendered request without JavaScript; JavaScript may only enhance the same request.
- Passkey sign-in uses the shared route pair for admins and users. The browser challenge body is empty with a CSRF header; verification sends the challenge ID and credential as JSON.
- CORS preflight advertises only methods registered for the requested path plus `OPTIONS`; an unmatched preflight is `404` with no CORS headers.
- Provide both themes, RTL logical layout, reduced motion, visible focus, WCAG AA contrast, keyboard and screen-reader support, and 44px touch targets.
- Render the checkbox-based navigation panel and scrim after `<main>` as body-level siblings; verify focus and no-overflow behavior.
- Review every page across the viewport, theme, direction, content-stress, and state matrix; keep links, forms, CSRF, and translations aligned with routes.
- Give each page one `.container` within `<main>` and choose layout by page kind across base/sm/md/lg/xl; tables scroll in `.table-wrapper` and banners reserve footer space.
- Match the AI.md `/server/healthz` markup contract: status cells include icon, translated word and `status-*` class; statistics use one `dl.info-list.stats-grid`; include `auto-refresh` and `time[datetime]` rows.
- Render the six health sections in AI.md order, with translated section and status labels; degraded reasons use the translated title and reason keys.
- Health statistics and uptime are request-specific and must not receive shared public caching; only identical public reads use the 30-second public API cache contract.
- Keep Tor and I2P footer address rows inline in reading order at 320, 768 and 1280 px; long addresses wrap inside their `<code>` while icon and copy button stay beside it.
- Use native input semantics and autocomplete values from PART 16; never block password paste, and make JS an enhancement to a working POST/redirect flow.
- Render a refused admin form on the same page with the paired API error status and translated safe message; never redirect a refusal as success. Keep scheduler, compliance and profile refusal statuses aligned with their PART 17 table.
- The database page submits the flat driver/URL/token/host/port/name/username/password/SSL-mode fields, offers the specified drivers and connection test, and states that a saved change applies at next start without a live migration action.
- Provide log settings, filtered exports, generated Fail2ban files and a fixed-sample format test; the Fail2ban page must explain that operators install generated files themselves.
- Resolve WebAuthn RP ID and origin from the resolved URL; when it resolves to an IP address, explain that passkeys need a hostname and keep TOTP available.
- Validate present `Sec-Fetch-Dest` values for frontend documents against the effective CSP `frame-ancestors`; absent headers remain a supported-browser fallback.
- The language selector exists only on `/server/preferences`; supported locales come from the single checked registry and enabled-language list, with no duplicate hardcoded locale lists.
- Link the admin footer Docs entry to the canonical documentation URL: Read the Docs, then GitHub Pages, then the accessible repository `docs/` tree; omit it only when none answers without login.
- Include the same canonical Docs link in the public footer, including projects without an admin UI.
- Render all user-facing timestamps through `FormatTimeInZone` using the locale's `format.datetime` and the prescribed request/CLI time-zone resolution; a live clock may use the visitor device's locale-specific short form.
- On a fresh page, untouched controls must not show validation errors, and a button or button row below a form control must have at least `--space-4` separation.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which CSS breakpoints are standard? | Base plus 640, 768, 1024, and 1280 CSS pixels. | PART 16 |
| Where does the mobile drawer render? | After `<main>`, outside the header and clipping ancestors. | PART 16 |
| How much JavaScript is allowed? | Only the closed shared list plus declared project features; `app.js` is capped at 1,500 lines. | PART 16 |
| What defines admin behavior? | The isolated admin shell, routes, and authentication contract in PART 17. | PART 17 |

For complete details, see AI.md PART 16, 17.
