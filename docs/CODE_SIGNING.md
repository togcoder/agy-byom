# Code signing policy

**Current status: unsigned.** The [release workflow](../.github/workflows/release.yml) builds `agy-byom-windows-amd64.exe` on GitHub Actions. No SignPath integration or approval is in place. The npm installer and PowerShell installer fetch the same executable. `SHA256SUMS.txt` checks file integrity against the release, not publisher identity. If Windows blocks a download, do not disable its protections.

## Proposed process, not yet active

Only the plugin’s Windows executable, which runs the local gateway and CLI, would be submitted. Google Antigravity, provider clients, third-party executables and user-supplied files are out of scope. See the [Privacy policy](../PRIVACY.md) for data flows and system changes.

- Proposed committer, reviewer and release approver: repository owner [@minhdevtry](https://github.com/minhdevtry), subject to confirmation. There are no active signing roles. Contributing a patch does not grant signing rights.
- Before activation, confirm team membership and MFA for repository and signing access. Review external contributions, especially build scripts, workflow changes and embedded assets. Publish the confirmed roles and signing provider attribution on the project and release pages.
- Build from a reviewed release tag on a hosted runner. Verify source provenance, product name `agy-byom`, file description `agy-byom antigravity plugin`, and version against that tag (stamped into Windows PE `VERSIONINFO` by `scripts/build_winres.sh`). A trusted project approver must manually approve each signing request.
- Require a timestamp and verify the returned Authenticode signature, signer and version on Windows. Generate checksums **after** signing. If verification fails, stop publishing rather than silently substituting an unsigned file.

Report unexpected signatures or mismatched downloads through the [reporting guide](BUG_REPORTING.md). Include the version and download URL, not credentials or private logs.
