# Contributing to Wthr

## Local Setup

**Builds run in Docker; no local Go installation is required. Python is needed only for the optional documentation build.**

```bash
# Clone
git clone https://github.com/webappsgo/wthr.git
cd wthr

# Run tests
make test

# Build debug binaries for all supported platforms
make build

# Build production binaries and checksums without publishing
make release

# Install documentation dependencies
python -m pip install -r docs/requirements.txt

# Build documentation with strict link checking
python -m mkdocs build --strict
```

## Branch & PR Workflow

1. Fork the repository
2. Create a feature branch: `git checkout -b feat/my-feature`
3. Make your changes with tests
4. Run `make test` — it runs the project's lint and security gates as well as tests
5. Update documentation in `docs/` if behavior changes
6. Open a pull request against `main`

## Code Requirements

- `make test` must pass, including lint and security checks
- New behavior requires a test that fails before and passes after
- Documentation in `docs/` must be updated for any user-facing, admin-facing, or API-facing changes
- Swagger annotations must be added for any new REST endpoints
- GraphQL schema must be updated for any schema changes
- Config options must be documented in `docs/configuration.md`

## Security Issues

**Do not open a public issue for security vulnerabilities.**

See `.github/SECURITY.md` for the private reporting path. Vulnerabilities are NOT filed as public bug reports.

## License

By contributing, you agree your contributions will be licensed under the MIT License.
