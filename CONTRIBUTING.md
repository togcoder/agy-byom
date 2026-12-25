# Contributing to agy-byom

Thank you for your interest in contributing to **agy-byom**! Contributions of all kinds—bug reports, documentation improvements, tests, and code changes—are welcome.

## Code of Conduct

By participating in this project, you agree to abide by our [Code of Conduct](CODE_OF_CONDUCT.md).

## Getting Started

- **Architecture & module map:** [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md)
- **Coding standards & review checklist:** [`CODING_STANDARDS.md`](CODING_STANDARDS.md)
- **Domain glossary & ADRs:** [`GLOSSARY.md`](GLOSSARY.md) and `docs/adr/`
- **Privacy & data flows:** [`PRIVACY.md`](PRIVACY.md)

### Prerequisites

- Go (version declared in `go.mod`)
- Node.js (for BYOM Studio build checks and npm package tests)
- Bash (for shell script and checksum tests)

### Local Setup

```bash
git clone https://github.com/minhdevtry/agy-byom.git
cd agy-byom
make check
go test -race -count=1 ./...
```

## Making Changes

1. Fork the repository and create a focused branch from `main`.
2. Keep changes minimal and scoped to a single issue or feature.
3. Follow the rules in [`CODING_STANDARDS.md`](CODING_STANDARDS.md):
   - Keep sibling protocol translators in sync (`internal/protocol/`).
   - Maintain OAuth callback server hardening (`ReadHeaderTimeout`, `GET`-only, loopback `Host` check, `Cache-Control: no-store`, single-use state tokens).
   - Keep CLI (`cmd/agy-byom/`) and Gateway API (`internal/server/api.go`) behavior aligned.
4. **If you edit `plugin/`:** run `make sync-plugin` so `internal/plugin/dist/` stays in sync.
   - To test locally in Antigravity: `agy-byom install-plugin --source ./plugin`.
   - When adding or changing Studio UI strings, update all locales (`en`, `vi`, `zh`) and run `node scripts/build_studio.mjs --check`.
5. **If you edit model catalog, routing, or IDE sync:** check `internal/server/cloudcode.go`, `internal/router/router.go`, and `internal/antigravity/settings.go` together.
6. Add or update unit/regression tests covering your change.

## Verification Checklist

Before opening a pull request, run:

```bash
make check
go test -race -count=1 ./...
```

Both commands must pass.

## Pull Request Process

- Fill out the pull request template with a clear summary, root cause (for bug fixes), and test evidence.
- Never include API keys, OAuth tokens, personal emails, or raw local config files in commits, issues, or PRs.
- Keep user-facing documentation (`README.md`, `README.vi.md`, `README.zh-CN.md`, and `docs/`) updated when behavior or flags change.

## Reporting Bugs

Before filing a bug report:

1. Check if you are running the latest release (`agy-byom update --check --json`).
2. Reproduce with redacted diagnostics (`agy-byom doctor --json`).
3. Open an issue on [GitHub Issues](https://github.com/minhdevtry/agy-byom/issues) using the appropriate template.

For security vulnerabilities, please follow [`SECURITY.md`](SECURITY.md) instead of opening a public issue.
