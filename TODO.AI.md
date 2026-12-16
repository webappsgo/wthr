# TODO.AI.md

## Unfinished work

- Complete a project-wide conformance review against applicable AI.md PARTS 0–36 and the PART 37 reference, covering every server page, API route, documentation page, and user-facing string. Implement and document remaining project gaps; keep AI.md defects in the parent TODO.SERVER.md.
- Complete the PART 31 API error-response localization review: replace raw literal helper messages with translation keys in all eight locales, prevent raw internal error details from reaching responses, preserve only safe structured validation details, and add focused regression tests.
- Finish API login alignment: verify admin and user 24-hour `login` Bearer tokens (including named-token-limit exemption and list labeling), shared `partial_sessions` single-use/expiry semantics, unified admin/user passkey completion, browser/API cookie separation, revocation behavior, and generated API docs.
- Complete the database page migration flow after the AI.md contract gap is resolved: expose and test the “Migrate & Switch” action, preserve local backups, and apply the restart/migration boundary consistently across the form and API.
- Re-run the required test and lint gates after the latest workflow and audit-script fixes; then commit and push `main`, resolve every GitHub CI failure, and remove task-created artifacts from the project checkout and project-scoped run directory.
