# Unfinished AI.md Work

- Complete user API token policy from AI.md PART 34: apply
  `user.tokens.expiration_days` when expiry is omitted; accept the documented
  `expires_in` presets and custom `expires_at`; enforce the configured
  `security.tokens.max_expiry`; and return the plaintext token once in the
  required `200` page response for browser and API creation. Update the route
  model, form, handler, and focused tests together.
