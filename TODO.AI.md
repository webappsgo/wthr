# TODO.AI.md

Implementation work remaining for full alignment with `AI.md`.

- [ ] Complete Mixed Mode end to end: configured replica connections, trigger-based primary outbox capture, durable Valkey/Redis publication, consumer retries, schema-whitelisted row application, and consistent initial snapshot/bootstrap.
- [ ] Bring the configured MSSQL replica example into support: connect, create/verify the standard schema, capture/apply changes, and cover SQL Server placeholder, DDL, and upsert behavior.
- [ ] Reconcile Mixed Mode startup, shutdown, offline replica recovery, and schema compatibility behavior with the required database lifecycle.
- [ ] Review affected configuration, admin pages, translations, and documentation; update every surface that exposes or explains the completed replication behavior.
- [ ] Finish the shared frontend alignment: enumerate every stylesheet class and reconcile it with documented components or approved utilities, add every project feature component to IDEA.md and `/debug/components`, remove remaining duplicate and legacy utility rules, meet logical-property/token rules, and verify public/admin stylesheet isolation.
- [ ] Extend the browser review to every registered `/server/**` HTML page and run the complete AI.md layout matrix, fixing route rendering, responsive layout, themes, RTL, keyboard behavior, and browser-console failures.
- [ ] Run the existing `make test` gate and resolve every failure; it already includes `govulncheck`, `shellcheck`, `shfmt -d`, coverage, `tests/run_tests.sh`, and the pure-Go CSS architecture parser tests.
- [ ] Re-read the remaining applicable `AI.md` sections, address any additional project gaps, and keep template contradictions only in the parent `TODO.SERVER.md` inbox.
- [ ] Run and resolve the prescribed tests, linters, build, strict documentation build, CI checks, and final `main`-branch/diff review after implementation is integrated.
