# Service Rules (PART 24, 25)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never run the long-lived application as root or use elevation as a substitute for correct service permissions.
- Never let install, uninstall, repair, or service-support commands silently mutate host configuration.
- Never broaden privileged work beyond the narrowly authorized operation or expose secret values in errors.
- Never infer the service manager from OS name alone or silently overwrite operator-owned unit/configuration files.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use the prescribed least-privilege service account and bind privileged ports before dropping privileges.
- On every start, create the service identity and required paths, repair ownership/modes, resolve app symlink targets, bind privileged listeners, then drop privileges as the final root step.
- Detect the active service manager on the target host; do not infer it from the OS name alone.
- Keep service files, account/group, paths, permissions, signals, logs, and restart behavior aligned across supported platforms.
- Make support and lifecycle commands explicit, scoped, reversible where possible, and actionable on failure.
- Keep elevated operations isolated behind the specified privilege boundary and validate every path/argument.
- Bind privileged sockets before dropping identity/capabilities, then retain only the capabilities required by the selected server mode.
- Keep install, upgrade, repair, uninstall, and control operations explicit and report refused or unsupported operations.
- Keep `--service`, `--maintenance`, and `--update` help complete and pre-scanned; help must not accidentally run a host mutation or consume a following help token as an option value.
- For runit, link the service into the running `runsvdir` scan directory, wait for `supervise/ok`, and issue service controls against that resolved directory.
- On Windows, use the prescribed service-control boundary and ACLs; do not treat POSIX ownership or executable-bit behavior as a substitute for Windows permissions.
- Set systemd `Documentation=` to the canonical responding docs host, falling back to the accessible repository `docs/` tree; omit the line only when no canonical URL answers without login.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Should the server run as root? | No; use a dedicated least-privileged service identity. | PART 24 |
| When are privileged ports bound? | Before the process drops privileges. | PART 24 |
| How is service behavior chosen? | From the live platform/service-manager environment and prescribed support rules. | PART 25 |

For complete details, see AI.md PART 24, 25.
