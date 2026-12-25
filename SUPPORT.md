# Support

Need help installing, configuring, or troubleshooting **agy-byom**? Use the channels below so your question reaches the right place.

## Quick Diagnostics First

Before asking for help, check that you are on the latest release and inspect your local setup:

```bash
agy-byom update --check --json
agy-byom doctor --json
agy-byom verify
```

> **Redact secrets:** Never post API keys, OAuth tokens, session cookies, personal email addresses, or raw `config.json` files publicly.

## Where to Go

- **Usage questions, setup help, and ideas:** [GitHub Discussions](https://github.com/minhdevtry/agy-byom/discussions)
- **Bug reports and feature requests:** [GitHub Issues](https://github.com/minhdevtry/agy-byom/issues/new/choose)
- **Security vulnerabilities (private only):** [GitHub Security Advisories](https://github.com/minhdevtry/agy-byom/security/advisories/new) — see [`SECURITY.md`](SECURITY.md)
- **Homepage & quick install:** [https://minhdevtry.github.io/agy-byom/](https://minhdevtry.github.io/agy-byom/)
- **Architecture & contributing:** [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) and [`CONTRIBUTING.md`](CONTRIBUTING.md)
- **Privacy & outbound data flows:** [`PRIVACY.md`](PRIVACY.md)

## Scope & Project Focus

**agy-byom** is an independent open-source plugin backed by a local loopback gateway. We focus on:

- Reliable Antigravity App, IDE, and CLI integration without patching Google binaries.
- Clean local routing, BYOM Studio UX, cross-platform stability (Linux, macOS, Windows), and accurate telemetry.
- Transparent security, privacy, and checksum-verified releases.

Large architectural additions (such as multi-provider virtual pools or major protocol rewrites) are evaluated carefully against maintenance complexity and may be scheduled for later releases rather than merged immediately.

## Response Expectations

This project is maintained by volunteers in their spare time. We try to acknowledge new issues and discussions as soon as we can, but there is no guaranteed SLA. Providing your OS, `agy-byom --version`, Antigravity version, and redacted `doctor` output helps speed things up dramatically.
