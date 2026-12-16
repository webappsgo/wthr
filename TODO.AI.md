# TODO.AI.md

## Unfinished work

- Complete a project-wide conformance review against applicable AI.md PARTS 0–36 and the PART 37 reference, covering every server page, API route, documentation page, and user-facing string. Implement and document remaining project gaps; keep AI.md defects in the parent TODO.SERVER.md.
- Complete the PART 31 API error-response localization review: replace raw literal helper messages with translation keys in all eight locales, prevent raw internal error details from reaching responses, preserve only safe structured validation details, and add focused regression tests.
- Finish API login alignment: verify admin and user 24-hour `login` Bearer tokens, partial-session single-use and expiry semantics, admin passkey completion, revocation behavior, and OpenAPI/docs; current partial credentials still use legacy session/cache storage.
- The logging APIs for CEF settings, log export, Fail2ban configuration/update, and format testing are not defined in AI.md. Keep them unmounted and out of OpenAPI/help until AI.md defines method/path auth, request limits, response/status, persistence, failure behavior, and audit contracts.
- Run final test, build, release, Docker image, strict documentation, accessibility/browser, and provider workflow gates against the completed implementation; resolve failures, push main, wait for GitHub CI to pass, and remove task-created artifacts from the project checkout and project-scoped temporary root.
