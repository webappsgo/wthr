# API Rules (PART 13, 14, 15)

⚠️ **These rules are NON-NEGOTIABLE. Violations are bugs.** ⚠️

## CRITICAL - NEVER DO
- Never retain superseded project routes or add compatibility redirects for legacy routes.
- Never put native bearer credentials in query parameters or accept them from noncanonical locations.
- Never change public routes, response/error shapes, or content negotiation without updating OpenAPI/docs and compatibility tests.
- Never disable certificate verification or let a page/API pair diverge from its specified contract.

## CRITICAL - ALWAYS DO
- Use versioned, lowercase, plural-noun API routes and documented unversioned aliases only; aliases mount the same handler.
- Propagate request IDs, validate input, negotiate HTML/JSON/text exactly as specified, and use the canonical success/error response formats.
- Keep health/version endpoints public-safe and at their prescribed paths.
- Pair user-facing pages and APIs; machine-only and privileged exceptions follow PART 1/PART 14.
- Implement Let's Encrypt HTTP-01, TLS-ALPN-01, and DNS-01 through the prescribed listeners/provider flow; validate TLS.
- Keep API schemas, GraphQL, Swagger, docs, examples, and routes in IDEA.md synchronized.

## KEY DECISIONS
| Question | Answer | Spec Reference |
|---|---|---|
| How are native API errors returned? | Canonical error response with request ID and documented status semantics. | PART 14 |
| How are legacy routes handled? | Remove them; compatibility APIs are a separate explicitly defined case. | PART 14 |
| Where are health/docs served? | At the canonical PART 13/14 routes and documented aliases. | PART 13, 14 |
| How is HTTPS provisioned? | Through built-in ACME support and verified certificate handling. | PART 15 |

For complete details, see AI.md PART 13, 14, 15.
