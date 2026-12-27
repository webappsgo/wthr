# Configuration Rules (PART 5, 6, 12)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never hardcode runtime configuration or secrets in source, images, or documentation.
- Never log secret values or accept invalid values silently.
- Never read undeclared environment variables as configuration overrides.
- Never let an optional dependency failure prevent the server from starting.
- Never persist `cluster.enabled` or another node's `cluster.node_id`, `cluster.display_name`, or `cluster.public_url`; `cluster.enabled` is derived health output and `cluster.prune_after` is shared.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Apply the specified precedence across CLI, environment, config, and built-in defaults.
- Distinguish every-start variables from init-only variables; never persist every-start values.
- Validate paths and merged configuration; warn once and use the next valid layer/default.
- Store credentials in the prescribed secrets file, redact them in views and diagnostics, and preserve operator-owned settings.
- Enforce private configuration permissions before reading: `server.yml`, `secrets.yml`, and drop-ins are mode `0600`, and `server.d/` is `0700`; an unfixable world/group-readable file is fatal at startup and rejected as a whole on reload.
- Resolve config/data/cache/log/backup/database app paths, including symlinks, before the root phase; repairs apply to resolved targets. Never delete a file or link at a user-selected path outside the app-owned tree to make it fit a directory setting.
- Keep production/development/debug mode and debug-flag behavior separate and consistent.
- Keep the source of truth for shared and node-local configuration aligned with single-instance/cluster mode; `db.*` and `cache.*` connection credentials, including credentials embedded in URLs, are node-local and never synced.
- Do not define or read a CORS methods setting: preflight methods come from the matched route plus `OPTIONS`; unmatched paths return `404` without CORS headers.
- Treat `web.security.keyservers` as shared configuration; `maintenance.notify.on_exit` gates only the recovery email, while the audit event is always written.
- Load YAML, drop-ins, database settings, and encrypted secrets in their specified precedence; persist only declared persistent settings and retain each setting's owning source.
- Default global rotated-log compression to `log.compress: false`; per-kind compression overrides it, and the legacy scheduler-wide compression setting maps to the global key unless a canonical key exists.
- Treat `backup.encryption.enabled` as derived and read-only: it is false until an optional backup password is set.
- When `security.mfa.enabled` or `user.auth.require_2fa` is true, only a verified TOTP secret or registered passkey satisfies the account policy; enabling the requirement requires the current admin to have a factor first.
- Parse every boolean through the named project truthy/falsey helper and its shared accepted-word list; do not compare config/environment values directly with boolean words or digits.
- A secure-cookie/HTTPS-only listener setting must keep health, status, and control operations aligned with the configured transport and port contract; a port value may explicitly select HTTPS-only operation.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| What happens to an invalid config value? | Warn once and use the next lower valid layer or built-in default; a rejected DB URL enters maintenance mode while the server remains up. | PART 5, 12 |
| Which sources configure mode? | `--mode`, then `MODE`, then `server.mode`, then production; debug is a separate opt-in. | PART 6 |
| What is the cluster config source? | Shared settings come from the primary database; node-local files remain node-local. | PART 12 |
| Which cluster values are local? | Node ID, display name, and public URL; enablement is derived and prune_after is shared. | PART 5, 10, 12 |

For complete details, see AI.md PART 5, 6, 12.
