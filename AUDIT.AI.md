# Project Audit

Started: 2026-11-30

## Pass 3: Logic and Correctness

- [ ] User settings page (`src/server/template/page/user/settings.tmpl:113-119`) and appearance page (`src/server/template/page/user/settings_appearance.tmpl:63-75`): the full E2E user matrix reports the time-format labels and font-size labels overflowing at 320 px in LTR and RTL. Keep the option text inside its radio row and confirm 320 px at both directions.
- [ ] Public preferences page (`src/server/template/page/preferences.tmpl:20-32`, `src/server/static/css/components.css:1774-1807`): the full E2E matrix reports document overflow on `/server/preferences/sync` at 375 px in Arabic. The fieldset starts at -20 px and the preferences form is narrower than its fieldset; make the form and options shrink within their card.
- [ ] Privacy page (`src/server/template/page/privacy.tmpl:20-34`, `51-58`): the full E2E matrix reports horizontal overflow on `/server/privacy` at 320 px in Arabic. Reflow or contain the overflowing section content while keeping the card within the mobile container.

## Pass 4: Documentation Completeness

- [ ] Component gallery (`src/server/template/page/debug_components.tmpl:6`, `227-231`): the full E2E matrix finds five main landmarks because an admin-shell sample nests another `<main>` inside the gallery page's `<main>`. Use a non-landmark wrapper for the sample.
- [ ] Component gallery (`src/server/template/page/debug_components.tmpl:26-277`): the full E2E matrix reports overlapping sample controls and badges, missing translation keys, and multiple accessibility defects. In particular, the sample uses unlabeled controls and the rendered gallery fails the no-overlap, no-raw-key, and contrast checks. Repair the sample markup and add missing locale keys or replace invalid sample values.
- [ ] Component gallery and shared status styles (`src/server/static/css/components.css:2523-2529`, `5652-5654`; `src/server/template/page/debug_components.tmpl:108-123`, `189`): axe reports insufficient contrast for `.status-error`, badge text, and alert-card title/description. Reconcile error text versus error-fill tokens and ensure each sample's foreground contrasts with its computed background in both themes.
- [ ] Security thank-you page (`src/server/template/page/security_thanks.tmpl:9-14`): the full E2E heading check reports that the screen-reader-only `<h2>` repeats the page `<h1>`. Give the section a distinct heading or remove the redundant heading while preserving an accessible section name.

## Pass 5: Spec Compliance

- [ ] Frontend layout and accessibility (`AI.md:25824-25860`, `AI.md:27708-27735`): the current browser conformance run fails mobile overflow, heading uniqueness, landmark uniqueness, text contrast, and gallery overlap checks on the routes above. Resolve and rerun the complete browser matrix.

## Completed

- Verified the repository is on `main` and confirmed the current worktree is already dirty; no pre-existing edits were changed by this audit.
- Inspected current AI.md frontend, layout-integrity, i18n/accessibility, and browser-testing requirements against the failing E2E output and relevant templates/stylesheets.
