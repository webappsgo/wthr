# Docker Rules (PART 27)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never bake secrets, mutable runtime data, or host-specific values into an image.
- Never create or load a real `.env` file; committed `.env.example` and `.env.sample` may contain placeholder documentation only and are never loaded.
- Never run the production service as root, publish undeclared ports, or bind undeclared host paths.
- Never replace the specified base/toolchain image or change ENTRYPOINT/CMD without an explicit spec rule.
- Never use the human-only compose files for automated AI tests or run compose against the checkout when the test rule requires a temp copy.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use the prescribed multi-stage Dockerfile, minimal runtime, non-root identity, `tini`/signal handling, health check, labels, and rootfs layout.
- Keep container ports, volumes, environment, paths, timezone, and entrypoint aligned with server configuration.
- Bind production HTTP ports as specified; keep raw protocol listeners on their standard ports and outside HTTP middleware/proxies.
- Use the designated production, dev, test, and deployment compose patterns and project-scoped networks/volumes.
- Build and smoke-test images in the documented isolated workflow.
- Use `docker/docker-compose.test.yml` only through the test workflow; AI must not start production or development compose files or use checkout-relative runtime volumes.
- Keep build contexts free of runtime state and credentials; preserve required labels, non-root runtime identity, and signal-forwarding init behavior.
- Exclude `.ci-tmp/` from container build contexts; never create it as a CI staging directory.
- Keep raw TCP/UDP services on their standard ports outside HTTP proxies and HTTP middleware.
- Run builds and tests in named, resource-limited, bounded containers with the required cache mounts and an isolated test network; remove task-created containers and networks afterward.
- When `DOCKER_USERNAME` is configured, mirror each standard, devel, and AIO image to the optional third-party registry using `DOCKER_TOKEN`; keep GHCR publication independent.
- Set `org.opencontainers.image.documentation` on the image and manifest to `DOCS_URL` when configured, otherwise the current provider's repository `docs/` tree URL; never use the repository root.
- Set `org.opencontainers.image.licenses` on each image and manifest to `{distribution_license}` (default `GPL-3.0-or-later`), not the source-file license.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| Where does persistent data live? | In declared runtime volumes, outside image layers. | PART 27 |
| Which user runs the service? | The configured least-privileged service account. | PART 27 |
| How are HTTP and raw ports exposed? | HTTP follows the configured bridge/reverse-proxy rules; raw protocols use their standard 1:1 ports. | PART 27 |

For complete details, see AI.md PART 27.
