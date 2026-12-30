# agy-byom (npm installer)

Installs [agy-byom](https://github.com/minhdevtry/agy-byom), an independent BYOM/BYOK plugin for Google Antigravity, and its local gateway, without a Go toolchain and without `curl | bash` or `irm | iex`.

```bash
npx -y agy-byom@latest install
```

On Windows PowerShell, use `npx.cmd` to avoid script execution policy prompts:

```powershell
npx.cmd -y agy-byom@latest install
```

Before installing, save your work. Setup may reopen Antigravity and add the binary directory to your user PATH. To keep the current session open, run `npx -y agy-byom@latest install --no-restart` and reopen Antigravity yourself later. On Windows, the running gateway can set user-level endpoint variables even before you add your first model.

[Privacy policy](https://github.com/minhdevtry/agy-byom/blob/main/PRIVACY.md) · [Code signing policy](https://github.com/minhdevtry/agy-byom/blob/main/docs/CODE_SIGNING.md)

What it does:

1. Downloads the release binary for your platform from the matching [GitHub release](https://github.com/minhdevtry/agy-byom/releases).
2. Verifies its SHA-256 against the release's `SHA256SUMS.txt`. A missing or mismatching checksum aborts the install (override only with `AGY_BYOM_SKIP_CHECKSUM=1`, not recommended).
3. Installs it to `~/.local/bin` (`%LOCALAPPDATA%\agy-byom\bin` on Windows), the same place as `get.sh` and `get.cmd`.
4. Runs `agy-byom install --sync`, `agy-byom install-plugin`, `agy-byom fix` and `agy-byom doctor`: background service, Antigravity integration, BYOM Studio plugin, then a check that repairs what is safe to repair.

Then open Antigravity and run `agy-byom verify` to check that your models show up. Running the same command again updates agy-byom and keeps your config. If something cannot be repaired automatically, `agy-byom report` prepares a redacted report you can send (nothing is sent automatically).

| Option / variable | Effect |
| --- | --- |
| `--no-restart` | Skip reopening Antigravity after setup |
| `AGY_BYOM_NO_MODIFY_PATH=1` | Leave your PATH unchanged |
| `--binary-only` | Only download and verify the binary; skip the service, integration and plugin setup |
| `AGY_BYOM_VERSION=vX.Y.Z` | Install a specific release (default: the release matching this package version) |
| `AGY_BYOM_BIN_DIR=<dir>` | Install directory |
| `AGY_BYOM_SKIP_CHECKSUM=1` | Skip SHA-256 verification (not recommended) |

The package has no dependencies and no `postinstall` script; everything happens when you run the command. Any command other than `install` runs the installed binary, so `npx agy-byom doctor` also works.

Requires Node.js 18 or newer. Windows arm64 has no published build yet.

Note on Windows 11 Smart App Control: `npx` avoids `irm | iex` / `.ps1` script blocks and verifies `SHA256SUMS.txt`, but it launches the same release `agy-byom.exe`, which is not yet Authenticode-signed ([Code signing policy](https://github.com/minhdevtry/agy-byom/blob/main/docs/CODE_SIGNING.md)). See [Windows troubleshooting](https://github.com/minhdevtry/agy-byom/blob/main/docs/CROSS_PLATFORM.md) for details.

To remove the integration, run `agy-byom uninstall`. Review the [removal instructions](https://github.com/minhdevtry/agy-byom/blob/main/PRIVACY.md#installation-and-removal) before removing saved data.

License: MIT (included in the npm package).
