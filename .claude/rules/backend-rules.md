# Backend Rules (PART 9, 10, 11, 32)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never concatenate untrusted values into SQL, store raw passwords/tokens, or expose internal errors and secrets.
- Never allow a cache, replica, or optional integration to replace the configured primary as source of truth.
- Never perform destructive schema changes or use versioned migration files instead of idempotent startup updates.
- Never fail startup or restart the service because an optional integration or overlay-network provider is unavailable.
- Never expose private data, account-existence signals, internal addresses, or untrusted remote content publicly.
- Never inline or preview untrusted HTML/SVG/XML; active MIME types including `image/svg+xml` must be attachments or safe raster/text derivatives.

## CRITICAL - ALWAYS DO
- Use parameterized queries, bounded connections/retries/timeouts, transactions, and idempotent schema creation/updates.
- Keep the configured primary authoritative; replicas never promote themselves, and cluster writes obey the specified ordering and ownership rules.
- Store `app_secrets` only in the configured primary database; with a remote primary, the local SQLite copy is an encrypted, read-only mirror and backups read secrets from the primary.
- Hash credentials with the prescribed algorithms, compare secrets safely, and enforce auth, authorization, CSRF, rate limits, and path validation at the required boundaries.
- Log structured, privacy-safe events; redact credentials and sensitive data.
- Return translated safe errors to callers; log operation/request context without credentials when an internal cause cannot safely be logged.
- Keep cache TTL, invalidation, and atomic one-time operations aligned with their declared local or cluster-shared scope.
- Store Partial-sessions in the shared `partial_sessions` table; browser and API transports use the same single-use record and configured TTL.
- API `login` tokens are one-per-login, expire after 24 hours, do not count against named-token limits, remain listed and revocable, and expire through token cleanup.
- `log.custom` applies only to the access log when its type is `custom`; other kinds keep their own formats, and invalid custom kinds warn once before using defaults.
- Degrade optional features safely and expose only public-safe health information.
- Include Tor and I2P support as specified; runtime enablement and provider absence follow their separate rules.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which database wins during conflict? | The configured primary; replicas never promote themselves. | PART 10 |
| How are schemas updated? | `CREATE TABLE IF NOT EXISTS` and idempotent additive updates at startup. | PART 10 |
| What does an optional service outage do? | Degrade the feature and keep the server available. | PART 9, 32 |
| What may public endpoints reveal? | Only data explicitly classified as public-safe; secrets and user-correlated private data stay private. | PART 11 |

For complete details, see AI.md PART 9, 10, 11, 32.
