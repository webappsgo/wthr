# TODO.AI.md

Alignment work order (dependencies first):
1. Complete the implementation review and fixes against AI.md PARTS 0–15, 18–29, and 32–34.
2. Complete the server page, shared shell, CSS, and JavaScript review and fixes against PARTS 16–17.
3. Synchronize IDEA.md, README.md, API schemas, and operator/developer documentation with the completed implementation.
4. Verify the complete project with the required build, test, lint, documentation, browser, and CI checks; fix failures and confirm no project-local temporary artifacts remain.

## Unfinished work

- Review and implement all applicable AI.md requirements across the server, CLI/client, API, configuration, security, persistence, services, and optional PART 34; update associated tests.
- Fix CSS architecture gate failures for long copyable values and the `.illustration` catalog, then rerun the complete test gate.
- Remove the now-unused E2E run ID and rerun the full gate after ShellCheck rejected it.
- Review and implement all AI.md PART 16–17 requirements across every public and admin server-rendered page, shared template, stylesheet, and client-side script.
- Bring README.md, IDEA.md, API descriptions, ReadTheDocs pages, release/deployment files, and project governance/configuration into sync with AI.md and the final implementation.
- Align all provider CI workflows and Jenkins with AI.md's project-scoped temporary paths, external build artifacts, cache policy, and required validation gates.
- Run the AI.md-required verification and CI workflow checks, fix every failure, and remove task-created artifacts from the checkout.
