# AI Assistant Rules (PART 0, 1; PART 37 reference)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never modify `AI.md`; it is the read-only implementation source of truth.
- Never guess about product behavior, paths, or requirements. Search first and ask when the specification is silent or ambiguous.
- Never claim completion without running and checking the required verification.
- Never skip a requirement, leave partial work, or silently fix a defect.
- Never use `IDEA.md` to waive a mandatory requirement or put implementation rules there.
- Never put project implementation work in `TODO.SERVER.md`; it is only the shared SERVER-template issue inbox.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Read the relevant AI.md PART and scoped rule before each task; follow cross-references and return to the original section.
- Regenerate all 14 topic rules whenever AI.md is newer; preserve their mandatory sections and summarize current requirements rather than copying stale text.
- Read files before editing and search for existing implementations before adding new ones.
- Keep AI.md, IDEA.md, SPEC.md, TODO files and PLAN files current; use the newest on-disk versions and check their fingerprints before work and before commit.
- For an explicit project audit, enumerate every AI.md PART and verify each normative requirement against the real implementation; do not claim compliance from a partial scan.
- Before changing a rule, inventory its terminology, paths, names, limits, and normative wording across the complete topic; read every match, update each place that states the rule, then search again and account for remaining matches.
- Check every filesystem path's actual type. Treat symlinks as links, distinguish missing paths from permission/I/O errors, and never replace a wrong-type path except for the explicitly scoped regular-file-at-app-directory case in PART 4.
- Use `TODO.AI.md` for unfinished project implementation work. A committed task list must not claim completed work remains open.
- If an explicit audit has more than five findings, use temporary `AUDIT.AI.md`; remove it after all findings are resolved.
- Report AI.md defects under the project heading in the parent template inbox through `TODO.SERVER.md` for SERVER projects; preserve its symlink and do not edit AI.md.
- Treat PART 37 as read-only worked examples for IDEA.md; PARTS 0–36 define implementation rules.
- Keep README, docs, OpenAPI, GraphQL, and IDEA synchronized with actual behavior.
- Keep the live project path on the requested branch, preserve all existing edits, and verify the current spec fingerprint again before commit.
- Verify every changed area; run project validation only from the primary session.
- Treat subagent edits as hand-back only; the main session owns gates, commits, push, and post-push CI.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which file defines implementation rules? | AI.md, read-only and authoritative. | PART 0 |
| Which file defines product behavior? | IDEA.md. SPEC.md alone records project-specific technical overrides. | PART 0 |
| Where does implementation work go? | TODO.AI.md; template defects go to the parent TODO.SERVER.md inbox. | PART 0 |
| When may optional PARTS 34–36 be implemented? | Only when activated by SPEC.md; once activated, every rule in that PART is mandatory. | PART 0, 34–36 |
| What does an explicit audit require? | Walk all applicable PART requirements before generic checks; use AUDIT.AI.md only when more than five findings exist. | PART 0 |

For complete details, see AI.md PART 0, 1.
