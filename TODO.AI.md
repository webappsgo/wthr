# TODO.AI.md

- [ ] Finish and test PART 34 automated cluster enrollment: verify the global key lifecycle, constant-time authentication, identity route, primary discovery and retry behavior end to end; the pending-join application-route gate and `cluster_join` health state are now implemented.
- [ ] Implement the PART 8 / PART 10 remote-database SQLite mirror, degraded write journal, conflict-safe replay, full resynchronization, health state, alerts, and admin banner.
- [ ] Complete libSQL/Turso support by safely rebuilding legacy scheduler-history schemas where SQLite-compatible migrations cannot drop `NOT NULL`; remote-only Single Instance support, URL/token handling, prefixed schemas, and configuration docs are implemented.
- [ ] Move process startup and graceful shutdown out of `src/main.go` into the prescribed testable `src/app` package, keeping `main()` limited to loading configuration/build metadata and calling `app.Run`.
- [ ] Complete the PART 16 registered-page browser matrix for responsive layout, keyboard, RTL, JavaScript-disabled, theme, accessibility, and stress content. The focused root page now passes at 320 px in the tested browser run.
- [ ] Raise aggregate Go test coverage from 49.1% to the required 60% and pass the full test, lint, strict documentation, browser, runtime-image, and provider CI checks; then commit and push from `main` and resolve provider CI failures. The strict docs build, multi-platform build, focused browser matrix, and Docker route/header/accessibility matrix pass; the verbose full test gate exceeded its 600-second command bound before reporting coverage.
- [ ] Continue comparing the current AI.md against all source, server pages, and documentation; remove each completed item in the same change that completes it.
