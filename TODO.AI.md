# TODO

## Complete IDEA-only API contracts

- Resolve the 123 IDEA-only API rows in `IDEA.md` under `### API routes` (current lines 461–584). 112 rows still use generic request or response summaries, and the remaining 11 omit required contract details. For each route, document verified request fields and limits, response body and status, persistence, failure behavior, audit behavior, and resource owner/selector. `docs/api.md` gives partial coverage, but explicitly leaves `/ssl/status` and `/ssl/dns-records` response contracts undefined; most backup, SMTP, audit, metrics, notification, settings, SSL-action, and admin notification/profile-session routes also lack complete contracts. Do not infer missing product behavior. Reconcile the route catalog, generated OpenAPI, and page/API inventory only after the route contract is complete or the product owner explicitly removes that route from scope.
