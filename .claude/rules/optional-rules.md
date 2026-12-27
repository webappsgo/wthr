# Optional Feature Rules (PART 34, 35, 36)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never implement or activate PART 34, 35, or 36 unless that exact PART is activated in `SPEC.md`.
- Never use an IDEA.md non-goal to waive mandatory baseline requirements.
- Never infer organization, tenant, user, or custom-domain context from untrusted request data.
- Never present an optional feature as enabled when activation/configuration is absent.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- When activated, implement every requirement in that PART; “optional” means optional to select, never optional quality.
- Enforce ownership and authorization on every user/org/domain object, route, API, page, background task, and data access.
- Keep activation in SPEC.md and product behavior in IDEA.md; synchronize API, docs, configuration, and tests.
- Preserve the server-admin versus regular-user distinction and avoid cross-tenant data disclosure.
- Apply required invitation/registration, verification, session, deletion/export, and domain verification safeguards.
- When PART 34 is active, registration modes are only `open` or `private`; admins may invite/create users but never set or view user passwords or private credentials.
- User invites are single-use, expiring, hash-only tokens; invitees supply their own unique email/password, and invalid tokens disclose no state or token.
- For PART 34 external identities, first-login account creation honors `auto_register` and always uses the username-confirmation flow; a role or external group never grants Server Admin access by itself.
- Store Regular User reauthentication proofs separately from Server Admin reauthentication; use one shared single-use partial-session record for password-to-second-factor flows across browser and API transports.
- Keep PART 34 privacy-request functions and routes within the enabled Regular User feature contract; account deletion must end the requesting session and apply its required `Clear-Site-Data` behavior when configured.
- Every project feature that proves domain ownership uses the `_verify.{domain}` TXT token and DNS lookup contract; do not add HTTP-file or email proof alternatives.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Where is optional PART activation declared? | SPEC.md only. | PART 0, 34–36 |
| Does “optional” relax requirements after activation? | No; the whole PART is mandatory once activated. | PART 34–36 |
| How is tenant context trusted? | Only from the validated authenticated context defined by the relevant PART. | PART 35, 36 |
| Which optional PART is active here? | PART 34 is activated by this project's SPEC.md; PARTS 35–36 remain inactive unless SPEC.md enables them. | SPEC.md, PART 34–36 |

For complete details, see AI.md PART 34, 35, 36.
