# TODO.AI.md

- [ ] Complete PART 34 automated cluster enrollment, including the global cluster key lifecycle, constant-time admin authentication, identity route, safe primary discovery, retrying background join, and `cluster_join` maintenance behavior that prevents application data from being served before enrollment.
- [ ] Implement the PART 8 / PART 10 remote-database SQLite mirror, degraded write journal, conflict-safe replay, full resynchronization, health state, alerts, and admin banner.
- [ ] Implement AI.md PART 2 / PART 10 libSQL/Turso remote-only support for Single Instance mode, including secure URL/token normalization, prefixed schemas, and configuration documentation.
- [ ] Move process startup and graceful shutdown out of `src/main.go` into the prescribed testable `src/app` package, keeping `main()` limited to loading configuration/build metadata and calling `app.Run`.
- [ ] Complete the PART 16 registered-page browser matrix for responsive layout, keyboard, RTL, JavaScript-disabled, theme, accessibility, and stress content. The focused root page now passes at 320 px in the tested browser run.
- [ ] Raise aggregate Go test coverage from 49.2% to the required 60% and pass the full test, lint, strict documentation, browser, runtime-image, and provider CI checks; then commit and push from `main` and resolve provider CI failures.
- [ ] Continue comparing the current AI.md against all source, server pages, and documentation; remove each completed item in the same change that completes it.
