# TODO

## Restore API routes after contract completion

- The incomplete API rows were removed from `IDEA.md`, and their catalog definitions are excluded from mounted routes, OpenAPI, and GraphQL. Before restoring any route, document verified request fields and limits, response bodies and statuses, persistence, failure behavior, audit behavior, and resource ownership or selectors. `docs/api.md` provides partial coverage; `/ssl/status` and `/ssl/dns-records` response contracts remain undefined, and backup, SMTP, audit, metrics, notification, settings, SSL-action, and admin notification/profile-session routes still need verified details. Do not infer product behavior. Restore each route only after its complete contract is recorded and reconcile its catalog and generated API artifacts.
