# TODO.AI.md

- [ ] Complete the GeoIP PART 20 implementation and its page, translation, documentation, and runtime checks.
- [ ] Complete the regular-user pending TOTP setup, verification, recovery-key acknowledgement, and mutual invalidation with passkey enrollment; complete admin and user passkey flows, pages, docs, and API inventory.
- [ ] Implement the missing AI.md/IDEA.md page and API contracts exposed by `TestPageAndActionRoutesMatchContract` and `TestGeneratedOpenAPIRoutesMatchRouter`, including user activation, consent and data requests, notifications, organization endpoints, and the documented admin compliance, network, security, scheduler, backup, page, and settings routes.
- [ ] Bring email verification storage and flows into alignment with PART 18 and PART 34: configurable 48-hour default expiry, pending account/notification email changes that apply only after confirmation, registration and email-change delivery, response-time floor, and verified route behavior.
- [ ] Preserve existing cluster-state data while migrating legacy `server_cluster_state` databases to the `cluster_state` composite-key schema, and reconcile generated GraphQL fields with the OpenAPI operationId mapping.
- [ ] Finish PART 16 page-shell, responsive, keyboard, RTL, JavaScript-disabled, theme, accessibility, and stress-content verification. The shared consent/update banner dock, site footer, and Help-only install flow were updated but are not yet validated.
- [ ] Audit current AI.md against all implementation and documentation, including the latest config-revision, cluster join, GraphQL, and toast-attribute updates; resolve all concrete gaps.
- [ ] Run the complete test, lint, documentation, browser, runtime-image, and provider CI checks; fix failures, prepare the required commit, push from `main`, and resolve provider CI failures.
