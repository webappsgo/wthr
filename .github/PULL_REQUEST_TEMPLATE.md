## Summary

<!-- What does this PR change? -->

## Why

<!-- Why is this change needed? What problem does it solve? -->

## Test Evidence

<!-- How was this tested? Paste relevant output, test results, or screenshots. -->

## Documentation & Config Updates

- [ ] `docs/` updated for any user/admin/API behavior changes
- [ ] Swagger annotations added/updated for new or changed endpoints
- [ ] GraphQL schema updated if applicable
- [ ] `IDEA.md` updated if features changed

## Breaking Changes

<!-- Does this change break existing behavior, APIs, config, or CLI flags? If yes, describe. -->

- [ ] No breaking changes
- [ ] Breaking change: <!-- describe what breaks and migration path -->

## Security & Privacy Impact

- [ ] No security or privacy impact
- [ ] Security impact: <!-- describe -->
- [ ] This PR touches auth, crypto, session, token, or update code paths

## Checklist

- [ ] Tests pass: `make test`
- [ ] Test, lint, security, and coverage gates pass: `make test`
- [ ] No placeholder/stub/TODO behavior introduced
- [ ] No hardcoded credentials, tokens, or machine-specific values
- [ ] CGO_ENABLED=0 maintained (pure Go, no C)
