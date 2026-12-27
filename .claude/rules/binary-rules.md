# Binary Rules (PART 7, 8, 33)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never make the server depend on a working directory, shell wrapper, CGO, or host-installed runtime.
- Never print credentials or place bearer tokens in URLs, logs, or output.
- Never confuse server CLI flags with client flags or accept undocumented flag behavior.
- Never hand-roll the server's primary argument parser or let command-help flags be consumed as another option's value.
- Never let the CLI or optional agent bypass the documented API contract.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Build the static Go binaries with `CGO_ENABLED=0` and embedded assets for all eight required OS/architecture targets.
- Provide the required CLI client; include the agent only when the project enables it.
- Implement documented flags, help, exit codes, NO_COLOR/color, display-mode, and output-stream behavior.
- Keep setup-token rotation fail-closed: atomically replace the stored hash before disclosure, show plaintext only on an interactive TTY, and return the specified error if output or flush fails.
- Pre-scan `--shell`, `--service`, `--maintenance`, and `--update` help requests before parsing; `<flag> --help` and `<flag> help` both print help and exit 0.
- Keep command output/error streams, sysexits, path flags, and system-only operations exactly within the relevant binary's contract.
- Use canonical binary names and build metadata while displaying a user-renamed executable's actual name where required.
- Resolve client/server URLs through the documented validation and autodiscovery flow; send each binary's prescribed User-Agent.
- Keep system-only commands API/CLI-only where AI.md says no browser credential exists.
- Treat `agents.id` as the sole agent identity; project host or workspace records reference that UUID as `agent_id` and never invent a second agent identifier.
- Use the shared startup-banner renderer only for the server and enabled agent; the CLI has no startup banner, and its TUI/GUI title bar is drawn by the interface. Follow the exact PART 7/33 lines for binaries that print a banner.
- Render the non-TTY startup banner as plain text; never emit terminal-only formatting to a pipe or file.
- Follow the responsive startup-banner layouts exactly: small layout omits the version; line 4 uses the resolved global address and line 8 uses only a resolved FQDN, never the raw bind address.
- Keep terminal text width based on display cells, not UTF-8 byte length; Unicode symbols and ANSI color must not shift table columns or borders.
- Use the client pager only under the PART 33 rules: never for non-TTY stdout, streaming output, prompts, or TUI; under `auto`, never page JSON. Run `PAGER` without a shell, fall back to direct output if unavailable, and preserve the command exit code when the user quits early.
- Treat the client response cache as a private RFC 9111 cache: only cache eligible successful GETs, key by token hash and representation headers, never serve stale on revalidation failure, and invalidate that server/token's entries after successful mutation.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Which binary is required? | Static server plus the required CLI; agent is project-optional. | PART 7, 33 |
| How are binaries built? | Container-only, pure Go, embedded assets, eight platform targets. | PART 7, 26 |
| Where are server commands defined? | In the server CLI contract; client behavior has its own PART 33 contract. | PART 8, 33 |

For complete details, see AI.md PART 7, 8, 33.
