# API Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never retain superseded project routes or add compatibility redirects for legacy routes.
- Never put native bearer credentials in query parameters or accept them from noncanonical locations.
- Never change public routes, response/error shapes, or content negotiation without updating OpenAPI/docs and compatibility tests.
- Never disable certificate verification or let a page/API pair diverge from its specified contract.
- Never derive API contracts from route/source AST; the typed route registry drives mounting, OpenAPI, GraphQL, llms.txt, and drift checks.

## CRITICAL - ALWAYS DO
- Re-read the live AI.md PART before each task; this summary never supersedes it.
- Use versioned, lowercase, plural-noun API routes and documented unversioned aliases only; aliases mount the same handler.
- Propagate request IDs, validate input, negotiate HTML/JSON/text exactly as specified, and use the canonical success/error response formats.
- Accept a request ID only as a valid UUID, checking `X-Request-ID`, then `X-Correlation-ID`, then `X-Trace-ID`; otherwise generate a UUID v4, warn on invalid input, return `X-Request-ID`, and propagate it to downstream calls and request logs.
- Native API, MCP, and bearer-protected management actions accept credentials only as `Authorization: Bearer`; ignore alternate credential headers and `?token=`, while one-shot action links remain separate single-use hashed tokens.
- Keep health/version endpoints public-safe and at their prescribed paths.
- Every list route accepts `page` (starting at 1) and `limit`; return `pagination` with exactly `page`, `limit`, `total`, and `pages`. Default `limit` is 250 and maximum 250 unless the route specifies a lower value; `per_page` and `total_pages` are forbidden.
- Render `/server/healthz` from registered checks: translate finite keys and dynamic kinds with emoji labels; never display `health.check.unknown`.
- Keep health degraded reasons distinct (`config_conflict` versus `config_migration_failed`) and label every reason with `health.degraded_reasons.*` translations.
- Pair user-facing pages and APIs; machine-only and privileged exceptions follow PART 1/PART 14.
- Implement Let's Encrypt HTTP-01, TLS-ALPN-01, and DNS-01 through the prescribed listeners/provider flow; validate TLS.
- Keep API schemas, GraphQL, Swagger, docs, examples, and routes in IDEA.md synchronized.
- Construct API paths through `src/common/urlutil.BuildAPIURL`; interpolate and encode every path placeholder, including the configured `server.api_version`, and encode query values through the same helper.
- Give operations unique IDs and explicit request/response/error contracts; disabled conditional routes are absent from both mounting and served schemas.
- Preserve method, path, auth class, media type, status, and required cache/security headers across route metadata and handlers.
- Derive CORS preflight methods from the methods registered for that exact path plus `OPTIONS`; `HEAD` follows registered `GET`, and unmatched paths return `404` without CORS headers.
- Use one passkey route pair for admins and users; resolve the owner from the stored credential. Browser verification sets that account's session cookie, while API verification returns `data.token` and no cookie.
- Rate-limit both passkey route pairs, require CSRF on browser routes only, and verify the same single-use challenge in both transports.
- Apply the route's typed response allow-list recursively at the API output boundary; preserve only declared response fields and fail closed on malformed JSON.
- Implement the log settings, export, Fail2ban generation and format-test contracts, including their validation, filter, size, cache, and audit requirements; generation must never modify Fail2ban or firewall state.
- Never obtain or generate public or self-signed certificates for `.onion`, `.i2p`, or `.exit` overlay hosts.
- Log CSP reports as `security.csp_violation` and other sanitized browser reports as `security.browser_report` in the report scope's configured log; never log a raw request body.
- Validate `Sec-Fetch-Dest` on frontend documents and reject framed requests only when the effective CSP forbids framing; absent browser headers pass through.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| How are native API errors returned? | Canonical error response with request ID and documented status semantics. | PART 14 |
| How are legacy routes handled? | Remove them; compatibility APIs are a separate explicitly defined case. | PART 14 |
| Where are health/docs served? | At the canonical PART 13/14 routes and documented aliases. | PART 13, 14 |
| How is HTTPS provisioned? | Through built-in ACME support and verified certificate handling. | PART 15 |
| What defines an API operation? | The route registry entry, including its typed request/response and mount condition. | PART 14 |
| What is the list pagination contract? | `page`, `limit`, `total`, `pages`; query `page` and `limit`. | PART 14 |

For complete details, see AI.md PART 13, 14, 15.
