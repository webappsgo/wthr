# TODO.AI.md

## Unfinished work

- Finish the current AI.md conformance review across PARTS 0–36 and the PART 37 reference, covering every server page, API route, documentation page, generated schema, and user-facing string. Implement remaining project gaps; record AI.md defects only in the parent TODO.SERVER.md.
- Complete the PART 31 API error-localization review across all routes and locales: remove raw internal details from responses, preserve only safe structured validation details, and add regression coverage.
- Run and verify the current API login contracts: 24-hour `login` Bearer tokens, token-limit exemption/list labeling/revocation, shared one-use partial sessions, admin and user passkey completion, browser/API cookie separation, and generated API docs.
- Align the canonical passkey schema, credential persistence, RP ID handling and old-table migration with PARTS 5, 10, 17 and 34. The AI.md startup RP ID source is unresolved in the parent TODO.SERVER.md; do not migrate existing credentials until that contract is clarified.
- Finish database settings alignment with the current AI.md flat typed fields, driver/URL/token support, secret preserve/clear behavior, test-connection endpoint, restart-only save, and synchronized UI/API/docs.
- Implement and verify the current AI.md log settings, filtered exports, generated Fail2ban files, and format-test APIs and pages, including route metadata, audit events, limits, and documentation.
- Run the required test, lint, build, strict docs, localization/accessibility, and browser/page checks. Fix all failures, commit and push `main`, resolve GitHub CI failures, and remove task-created artifacts from the checkout and project-scoped run directories.
