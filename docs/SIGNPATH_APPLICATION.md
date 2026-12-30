# SignPath Foundation application — original draft

> **Historical note.** This draft and checklist were written before applying. The application has since gone ahead: test signing is set up and SignPath is reviewing it. Releases are still unsigned. Current status: [Code signing policy](CODE_SIGNING.md).

**Project:** [agy-byom](https://github.com/minhdevtry/agy-byom) · [MIT](https://github.com/minhdevtry/agy-byom/blob/main/LICENSE) · [Releases](https://github.com/minhdevtry/agy-byom/releases) · [Privacy policy](https://github.com/minhdevtry/agy-byom/blob/main/PRIVACY.md) · [Code signing policy](https://github.com/minhdevtry/agy-byom/blob/main/docs/CODE_SIGNING.md)

**Subject: Eligibility review for an independent Antigravity plugin**

We maintain agy-byom, an independent open-source plugin for Google Antigravity. Its local gateway, written in Go, connects the App, IDE and CLI to user-configured models. We are not affiliated with Google or the model providers. We request an eligibility assessment for our own Windows x64 executable, `agy-byom-windows-amd64.exe`, not for any third-party binary. Windows users have reported distribution problems in [#94](https://github.com/minhdevtry/agy-byom/issues/94) and [#95](https://github.com/minhdevtry/agy-byom/issues/95).

As of 2026-12-21, the [v1.5.11 release API](https://api.github.com/repos/minhdevtry/agy-byom/releases/tags/v1.5.11) recorded 3,652 downloads of the Windows executable. This is a download count, not a count of unique users. An external contributor documented Windows setup and proposed a fix in [PR #93](https://github.com/minhdevtry/agy-byom/pull/93).

The gateway listens on loopback by default. It changes which endpoints the client uses, augments model catalog responses and translates selected requests to APIs configured by the user. These may be local models, cloud providers accessed with user-supplied keys, or supported account-based integrations such as ChatGPT OAuth. It can route retries to other configured models. Native traffic can pass through the gateway to Google. The gateway processes request content; the client binaries are not patched or redistributed.

Setup can install a background service and a Studio plugin, change user PATH, environment variables and client settings, and reopen the client. On Windows, endpoint variables may be present while the service runs even with no custom models enabled. We provide an uninstall command. See [integration details](https://github.com/minhdevtry/agy-byom/blob/main/docs/CROSS_PLATFORM.md) and our [privacy disclosures](https://github.com/minhdevtry/agy-byom/blob/main/PRIVACY.md).

**Question for review:** Our optional [Unlock Orchestrator mode](https://github.com/minhdevtry/agy-byom#unlock-orchestrator-and-swarm) is off by default. It changes model-role and experiment data returned to the client so users can select their own models for Orchestrator and `/swarm` workflows, including on account tiers where the native Orchestrator model is not offered. Those BYOM calls use the configured provider rather than supplying Google model quota. We do not assume this distinction settles eligibility. Does this behavior fall under your restriction on circumventing security measures? We would appreciate an assessment before enabling signing. The relevant implementation is in [cloudcode.go](https://github.com/minhdevtry/agy-byom/blob/main/internal/server/cloudcode.go).

Our [GitHub Actions workflow](https://github.com/minhdevtry/agy-byom/blob/main/.github/workflows/release.yml) currently publishes unsigned builds from release tags. If accepted, we intend to use verifiable builds, restricted signing permissions, manual project approval for every release and verification of the signed executable before generating release checksums.

## Maintainer checklist before sending

- [x] Canonical MIT license published and detected as `MIT` by GitHub API (`v1.5.12`).
- [x] Public `PRIVACY.md` and `docs/CODE_SIGNING.md` published on `main`.
- [x] Windows PE `VERSIONINFO` resource generation added (`scripts/build_winres.sh` + `cmd/agy-byom/winres/winres.json`): `ProductName` = `agy-byom`, `FileDescription` = `agy-byom antigravity plugin`, `OriginalFilename` = `agy-byom.exe`, `ProductVersion` / `FileVersion` stamped from `internal/version/version.go`.
- [ ] Confirm applicant identity, contact address, repository control, team roles and MFA privately.
- [ ] Submit the application at [signpath.org/apply](https://signpath.org/apply). Do not configure signing secrets or grant the GitHub App access before approval.
- [ ] After acceptance, publish the required linked attribution “Free code signing provided by SignPath.io, certificate by SignPath Foundation” and confirmed team roles per the [terms](https://signpath.org/terms).
