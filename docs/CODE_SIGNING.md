# Code signing policy

**Current status: releases are unsigned.** SignPath test signing is set up and SignPath is reviewing it. The production certificate has not been issued, and there is no date for the first signed release.

- [`release.yml`](../.github/workflows/release.yml) builds and publishes `agy-byom-windows-amd64.exe` without signing it. The npm installer and `get.cmd` download that same file.
- [`signpath-test.yml`](../.github/workflows/signpath-test.yml) is run by hand and signs a build with a test certificate that Windows does not trust ([successful run](https://github.com/minhdevtry/agy-byom/actions/runs/51237277921)). Its output is not published as a release.
- `SHA256SUMS.txt` checks file integrity against the release, not publisher identity. If Windows blocks a download, do not disable its protections.

## Attribution

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org). This applies once production signing is active; no release carries that certificate today.

## Team roles

- Committers and reviewers: [@minhdevtry](https://github.com/minhdevtry) (repository owner). Changes from anyone else are reviewed before merge.
- Approvers: [@minhdevtry](https://github.com/minhdevtry).

Team members must use multi-factor authentication for GitHub and SignPath. Contributing a patch does not grant signing rights.

## Privacy

See the [Privacy policy](../PRIVACY.md) for data flows, system changes and uninstalling.

## Release signing process (not yet active)

Only the plugin’s Windows executable, which runs the local gateway and CLI, is submitted. Google Antigravity, provider clients, third-party executables and user-supplied files are out of scope.

- Review external contributions, especially build scripts, workflow changes and embedded assets.
- Build from a reviewed release tag on a hosted runner. Verify source provenance, product name `agy-byom`, file description `agy-byom antigravity plugin`, and version against that tag (stamped into Windows PE `VERSIONINFO` by `scripts/build_winres.sh`). A trusted project approver must manually approve each signing request.
- Require a timestamp and verify the returned Authenticode signature, signer and version on Windows. Generate checksums **after** signing. If verification fails, stop publishing rather than silently substituting an unsigned file.

Report unexpected signatures or mismatched downloads through the [reporting guide](BUG_REPORTING.md). Include the version and download URL, not credentials or private logs.
