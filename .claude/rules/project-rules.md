# Project Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never change AI.md to fit the product; use IDEA.md for WHAT and SPEC.md for technical overrides.
- Never add generated-by or AI attribution to project files.
- Never put source outside the prescribed source tree or hardcode host-specific paths.
- Never omit required third-party license notices or ship unverified embedded datasets.
- Never add forbidden project files such as `CHANGELOG.md`, `AUDIT.md`, or `REPORT.md`; only the temporary `AUDIT.AI.md` workflow is allowed for audit findings.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use the required MIT license and keep `LICENSE.md` dependency attributions current.
- Keep project metadata, features, and public behavior accurate in README.md and docs.
- Require IDEA.md route inventory contracts to identify the owning account/organization and how each request selects it; IDEA.md project-specific settings must declare their key, type, default, and validation.
- Keep Go sources under `src/`; resolve project values from IDEA.md, then remote, then path.
- Resolve runtime paths through OS-aware helpers using stable internal identifiers.
- Keep committed team AI configuration synchronized with AI.md and preserve personal settings.
- Record provenance and license compatibility before embedding datasets; regenerate license attribution when dependency lockfiles change.
- Keep `.ci-tmp/` ignored and out of image build contexts; it is not a CI-created project artifact.
- Keep Go source directories singular and match the exact allowed layout and root-file rules in PART 3.
- Keep the checkout source-only: runtime data, test output, caches, binaries, and generated candidates belong under the stable project temp root; only intentional source snapshots may be generated in-tree.
- Keep root `AGENTS.md` and `CLAUDE.md` as short synchronized loaders; do not duplicate AI.md or IDEA.md content in them.
- Declare project API operations in the IDEA.md route inventory with complete request, response, auth, status, persistence, and audit contracts; route metadata and generated schemas implement that inventory.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Where does Go source live? | Under `src/`; entry point is `./src`. | PART 3 |
| What is the product definition? | IDEA.md describes behavior; AI.md defines implementation. | PART 0, 3 |
| How are runtime paths formed? | By platform-aware path helpers and `{internal_org}/{internal_name}`. | PART 4 |
| What license and attribution are required? | MIT for project code; third-party notices in `LICENSE.md`. | PART 2 |

For complete details, see AI.md PART 2, 3, 4.
