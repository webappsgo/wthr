# TODO.AI.md

- [ ] Complete the GeoIP PART 20 implementation and its page, translation, documentation, and runtime checks.
- [ ] Reconcile all `/server/**` pages and docs with current AI.md; current review found missing DNS credential GET/PATCH and write-only form flows, user/admin token rotation and profile-token flows, and passkey revoke form flows.
- [ ] Complete security-report recipient delivery and record the `notified` boolean in `security.report_received`.
- [ ] Reconcile user language/timezone storage and render all timestamps according to the current request locale and privacy rules.
- [ ] Add and integrate the required `src/signal/`, `src/svcmgr/`, `src/paths/`, and `src/ssl/` packages plus the project-specific `src/admin/` extension package, and update the development guide.
- [ ] Preserve existing cluster-state data while migrating legacy `server_cluster_state` databases to the `cluster_state` composite-key schema, and reconcile generated GraphQL fields with the OpenAPI operationId mapping.
- [ ] Finish PART 16 page-shell, responsive, keyboard, RTL, JavaScript-disabled, theme, accessibility, and stress-content verification. The shared consent/update banner dock, site footer, and Help-only install flow were updated but are not yet validated.
- [ ] Audit current AI.md against all implementation and documentation, including the latest config-revision, cluster join, GraphQL, and toast-attribute updates; resolve all concrete gaps.
- [ ] Run the complete test, lint, documentation, browser, runtime-image, and provider CI checks; fix failures, prepare the required commit, push from `main`, and resolve provider CI failures.
