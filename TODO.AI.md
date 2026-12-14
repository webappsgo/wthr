# TODO.AI.md

Alignment work order (dependencies first):
1. Complete the implementation review and fixes against AI.md PARTS 0–15 and 18–37, including all referenced requirements and SPEC.md-activated parts.
2. Complete the server page, shared shell, CSS, and JavaScript review and fixes against PARTS 16–17.
3. Synchronize IDEA.md, README.md, API schemas, and operator/developer documentation with the completed implementation.
4. Verify the complete project with the required build, test, lint, documentation, browser, and CI checks; fix failures and confirm no project-local temporary artifacts remain.

## Unfinished work

- Review and implement all applicable AI.md requirements across the server, CLI/client, API, configuration, security, persistence, services, and SPEC.md-activated PART 34; update associated tests.
- Review and implement all AI.md PART 16–17 requirements across every public and admin server-rendered page, shared template, stylesheet, and client-side script.
- Bring README.md, IDEA.md, API descriptions, ReadTheDocs pages, release/deployment files, and project governance/configuration into sync with AI.md and the final implementation.
- Align all provider CI workflows and Jenkins with AI.md's project-scoped temporary paths, external build artifacts, cache policy, and required validation gates.
- Run the AI.md-required verification and CI workflow checks, fix every failure, and remove task-created artifacts from the checkout.
- Finish auth alignment: verify invite revocation retention, generic invalid-token responses, token redaction/no-store/no-referrer, email-delivery fallback, and duplicate-email non-disclosure across web and API flows.
- Replace the legacy recipient-bound Server Admin invite flow with the anonymous, configurable-expiry/use-count flow, including owner-scoped list/revoke UI and API behavior from PART 17.
- Implement and enforce the configured password length, complexity, compliance minimums, and history policy in every password creation/reset/activation/invite path.
- Remove legacy admin user update/delete routes under `/users/{id}` and synchronize their OpenAPI, IDEA, docs, and tests with the moderation route hierarchy.
- Move one-time admin secret reveal state to atomic cluster-shared cache when distributed, keep single-node behavior, and test cross-node consumption.
- Validate `PROJECT_TMP_DIR` as a project-scoped location and never change permissions on an arbitrary supplied directory.
- Review compliance-generated page values for translation coverage and add missing locale entries.
- Replace AST-derived route extraction with the AI.md PART 14 RouteRegistry so router mounting, OpenAPI, llms.txt, text serialization, and route drift checks consume one route definition.
- Complete and verify PART 5 migration of legacy encrypted DNS credentials into encrypted `secrets.yml` entries, including retry safety and all malformed, unsupported-provider, collision, backup, and health-degraded cases.
- Align cluster topology state with AI.md PARTS 5 and 10: derive membership from the primary database, remove persisted `cluster.enabled`, and keep node identity (`cluster.node_id`, `cluster.display_name`, `cluster.public_url`) local while cluster identity remains database state.
- Align cluster admin, health, config sync, enrollment, and documentation with the node-local identity contract; verify `cluster.prune_after` is the only shared `cluster.*` configuration key and `cluster.enabled` is read-only derived health output.
