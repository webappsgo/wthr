# Project Rules (PART 2, 3, 4)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never change AI.md to fit the product; use IDEA.md for WHAT and SPEC.md for technical overrides.
- Never add generated-by or AI attribution to project files.
- Never put source outside the prescribed source tree or hardcode host-specific paths.
- Never omit required third-party license notices or ship unverified embedded datasets.

## CRITICAL - ALWAYS DO
- Use the required MIT license and keep `LICENSE.md` dependency attributions current.
- Keep project metadata, features, and public behavior accurate in README.md and docs.
- Keep Go sources under `src/`; resolve project values from IDEA.md, then remote, then path.
- Resolve runtime paths through OS-aware helpers using stable internal identifiers.
- Keep committed team AI configuration synchronized with AI.md and preserve personal settings.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Where does Go source live? | Under `src/`; entry point is `./src`. | PART 3 |
| What is the product definition? | IDEA.md describes behavior; AI.md defines implementation. | PART 0, 3 |
| How are runtime paths formed? | By platform-aware path helpers and `{internal_org}/{internal_name}`. | PART 4 |
| What license and attribution are required? | MIT for project code; third-party notices in `LICENSE.md`. | PART 2 |

For complete details, see AI.md PART 2, 3, 4.
