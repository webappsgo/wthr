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
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use parameterized queries, bounded connections/retries/timeouts, transactions, and idempotent schema creation/updates.
- Keep the configured primary authoritative; replicas never promote themselves, and cluster writes obey the specified ordering and ownership rules.
- Store `app_secrets` only in the configured primary database; with a remote primary, the local SQLite copy is an encrypted, read-only mirror and backups read secrets from the primary.
- Include the canonical `delivery_views` and `security_allowlist` server tables and the schema-driven in-place legacy passkey migration. For the older canonical `passkeys` schema, follow the live AI.md contract: delete unparseable serialized credentials in the same transaction, log one WARN naming only the row id and user, then enforce the canonical required columns.
- Treat database-file ownership explicitly: `admins` and their tokens belong to `users.db`, while admin sessions belong to `server.db`; never claim a cross-file SQLite transaction is atomic.
- Keep each node's `db.*` and `cache.*` connection credentials local, including `db.password`, `db.token`, `cache.password`, and credentials embedded in `db.url` or `cache.url`; they are excluded from shared secret sync.
- Resolve a credential's WebAuthn RP ID and expected origin from the resolved request URL; reject IP-address RP IDs and use `BuildStartupURL` for request-free startup migration.
- A required MFA policy does not lock an unenrolled account out: allow sign-in, then restrict the account to security enrollment, acknowledgement, reauthentication, CSRF refresh, and logout until a verified TOTP or active passkey exists.
- Hash credentials with the prescribed algorithms, compare secrets safely, and enforce auth, authorization, CSRF, rate limits, and path validation at the required boundaries.
- Normalize every client IP to a canonical `netip.Addr` before trust checks or use; unmap IPv4-mapped IPv6, strip ports/brackets/zones, and never group IPv6 addresses by prefix. Bound and expire per-IP limiter state.
- Walk trusted proxy chains right-to-left, stop safely on invalid/obfuscated hops, and ignore every proxy header when the TCP peer is not trusted.
- Apply private-path checks to resolved symlink targets; recursive repair must not follow nested symlinks. Apply service ownership/modes to resolved app-path targets and do not overwrite links.
- Log structured, privacy-safe events; redact credentials and sensitive data.
- Return translated safe errors to callers; log operation/request context without credentials when an internal cause cannot safely be logged.
- Keep cache TTL, invalidation, and atomic one-time operations aligned with their declared local or cluster-shared scope.
- Store Partial-sessions in the shared `partial_sessions` table; browser and API transports use the same single-use record and configured TTL.
- API `login` tokens are one-per-login, expire after 24 hours, do not count against named-token limits, remain listed and revocable, and expire through token cleanup.
- `log.custom` applies only to the access log when its type is `custom`; other kinds keep their own formats, and invalid custom kinds warn once before using defaults.
- Apply the declared output-field allow-list recursively to every API response; malformed JSON fails closed, and panic stacks go only to logs while callers receive a generic error in every mode.
- The Fail2ban settings and download APIs only generate text; never install, edit, reload or configure Fail2ban or the firewall.
- Degrade optional features safely and expose only public-safe health information.
- Include Tor and I2P support as specified; runtime enablement and provider absence follow their separate rules.
- For I2P SAM, keep `SESSION CREATE` on the control socket and `STREAM FORWARD ... SILENT=true` on a second socket; keep both open for the eepsite lifetime.
- Drive both I2P provider models through SAM. Model A starts an app-owned i2pd with only its private SAM bridge enabled and empty `tunnels.conf`/`tunnels.d`; the app owns the destination key and forwarding session.
- Build API URLs through `src/common/urlutil.BuildAPIURL`; encode every path parameter, including the configured `server.api_version`, and all query values.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which database wins during conflict? | The configured primary; replicas never promote themselves. | PART 10 |
| How are schemas updated? | `CREATE TABLE IF NOT EXISTS` and idempotent additive updates at startup. | PART 10 |
| What does an optional service outage do? | Degrade the feature and keep the server available. | PART 9, 32 |
| What may public endpoints reveal? | Only data explicitly classified as public-safe; secrets and user-correlated private data stay private. | PART 11 |
| Where do cluster tables exist? | Only a shared remote PostgreSQL, MySQL/MariaDB or MSSQL database; libSQL/Turso is single-instance. | PART 10 |

For complete details, see AI.md PART 9, 10, 11, 32.
