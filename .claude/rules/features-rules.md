# Feature Rules (PART 18, 19, 20, 21, 22, 23)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never let email, notifications, scheduler, GeoIP, metrics, backup, or update failures crash the server.
- Never expose credentials, personal data, or unsanitized external content through feature output.
- Never claim backup, restore, or update success before verifying the resulting artifact and state.
- Never run scheduled work without bounded timeouts, observable outcomes, safe retries, and specified permissions.
- Never emit high-cardinality or sensitive metric labels.
- Never treat backup passwords as login credentials: scheduled backup key material is encrypted at rest and never returned or logged; restore separately asks for the future scheduled password.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Follow each feature's enablement, provider, retention, retry, encryption, and access-control contract.
- Keep scheduler execution bounded, idempotent, and visible to operators.
- Download external security data to its prescribed data directory; keep it out of the binary.
- Validate backup integrity before restore and use the specified safe/atomic replacement flow.
- Keep update checks, downloads, signature/integrity validation, and installation separate and verifiable.
- Ensure optional failures degrade only the relevant feature and preserve server availability.
- Keep metric labels bounded and non-sensitive; health exposes stable dependency status rather than detailed provider errors.
- Authenticate/decrypt and validate archive structure, manifest, and checksums before restore can replace live data; preserve backup-pair and retention rules.
- Keep global log rotation compression off by default (`log.compress: false`), with per-kind overrides; map the legacy scheduler setting to the global key without overriding canonical values.
- Keep backup encryption optional and disabled until a password exists; expose its enabled state as derived, read-only configuration.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| May optional-feature failures stop the server? | No; report degraded state and keep available services running. | PART 18–23 |
| How is a restore accepted? | Only after integrity validation and the documented safe replacement flow. | PART 22 |
| How are external security databases handled? | Downloaded and updated outside the binary at the prescribed location. | PART 20, 23 |

For complete details, see AI.md PART 18, 19, 20, 21, 22, 23.
