# Security Policy

## Supported Versions

Security fixes are released for the latest minor/patch version on `main`. Please upgrade to the latest release before reporting an issue:

```bash
agy-byom update --check --json
```

| Version | Supported |
| --- | --- |
| Latest release (`v1.5.x`) | Yes |
| Older releases | No |

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues or pull requests.**

Report suspected vulnerabilities privately using GitHub's Security Advisories:

- **Preferred:** [Report a vulnerability privately on GitHub](https://github.com/minhdevtry/agy-byom/security/advisories/new)

When submitting a report, please include:

- A clear description of the vulnerability and its potential impact.
- Steps to reproduce (minimal proof of concept if available).
- Affected version, operating system, and install method (GitHub Release binary, npm, or source build).
- Any suggested fix or mitigation, if you have one.

**Redact all secrets** (API keys, OAuth tokens, session cookies, local vault credentials, and personal information) before sending any logs or configuration snippets.

## Response Timeline

This is an independent open-source project maintained by volunteers. We aim to:

- Acknowledge receipt within **72 hours**.
- Provide an initial assessment and triage decision within **7 days**.
- Publish a patched release and advisory as soon as a verified fix is ready, crediting the reporter if desired.

## Security Model & Scope

**agy-byom** is an independent Antigravity plugin backed by a local loopback gateway (`127.0.0.1` by default). Key boundaries:

- **In scope:** Local gateway authentication/access-control bypasses, OAuth callback handling issues, path traversal/symlink bugs during install/uninstall/update, checksum verification bypasses in installers, secret leakage in logs/exports/diagnostics, and unintended exposure beyond loopback.
- **Out of scope:** Vulnerabilities in upstream model providers, third-party API endpoints configured by the user, or Google Antigravity itself (please report those directly to the respective vendor).

For details on local data storage and outbound network requests, see [`PRIVACY.md`](PRIVACY.md). For binary signing status and verification instructions, see [`docs/CODE_SIGNING.md`](docs/CODE_SIGNING.md).
