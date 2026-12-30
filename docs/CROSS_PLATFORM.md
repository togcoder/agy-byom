# Cross-Platform Guide (Linux / macOS / Windows)

## Default Paths by OS

| Component | Linux | macOS | Windows |
|---|---|---|---|
| Config Vault | `~/.config/agy-byom/config.json` | `~/Library/Application Support/agy-byom/config.json` | `%AppData%\agy-byom\config.json` |
| Telemetry Store | `~/.config/agy-byom/data/metrics.json` | `~/Library/Application Support/agy-byom/data/metrics.json` | `%AppData%\agy-byom\data\metrics.json` |
| Antigravity CLI Settings | `~/.gemini/antigravity-cli/settings.json` | `~/.gemini/antigravity-cli/settings.json` | `%USERPROFILE%\.gemini\antigravity-cli\settings.json` |
| Antigravity Plugin | `~/.gemini/config/plugins/agy-byom` | `~/.gemini/config/plugins/agy-byom` | `%USERPROFILE%\.gemini\config\plugins\agy-byom` |
| Background Service | `~/.config/systemd/user/agy-byom.service` | `~/Library/LaunchAgents/io.agy.byom.plist` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` (`agy-byom` → `serve --supervise`) |
| Desktop Hook / Launcher | `~/.config/agy-byom/env.sh` + Shell RC | `~/Library/Application Support/agy-byom/env.sh` + Shell RC | `%AppData%\agy-byom\launch-antigravity.cmd` |

> Set `AGY_BYOM_CONFIG_DIR` to override the config & telemetry directory on any OS.

---

## Linux

1. **Install binary:**
   ```bash
   make install-local
   ```
   Ensure `~/.local/bin` is in your `PATH`.
2. **Install background daemon & plugin:**
   ```bash
   agy-byom install
   agy-byom install-plugin
   ```
   Then open **BYOM Studio** in Antigravity (or use `agy-byom add-provider`, `agy-byom detect-local`, or `agy-byom chatgpt login`) to connect your models.
3. **Inspect service & logs:**
   ```bash
   systemctl --user status agy-byom.service
   journalctl --user -u agy-byom.service -n 50 --no-pager
   ```
4. **The background gateway and the CLI read the same vault:**
   - `agy-byom install` writes the systemd --user unit with `Environment="AGY_BYOM_CONFIG_DIR=<absolute path>"`, where the path is the configuration directory it resolves at install time. A systemd `--user` manager does not inherit `AGY_BYOM_CONFIG_DIR` exported in your shell, so without that line the background gateway can read a different vault than the CLI — a different provider list and a different model catalog.
   - **Already installed?** The unit file on disk keeps its old content until you reinstall it: run `agy-byom install` again (or reinstall the service) to pick up the change. If you set `AGY_BYOM_CONFIG_DIR` yourself, run the install with the same value. Until then the gateway may still be running with the old, unpinned vault.
   - `agy-byom doctor` shows both vaults: the config file the CLI reads (`[Config Vault]`) and the one the running gateway reports (`[Gateway Vault]`, `gatewayConfigPath` in `--json`). When they differ, doctor warns that the gateway may serve a different model list. When the gateway is running but does not report its vault, doctor says it is `unknown` instead of guessing.
5. **Uninstall confirms what it removed:**
   - `agy-byom uninstall` stops and disables the systemd --user unit and deletes the unit file only after systemd confirms the unit is inactive (or failed) **and** disabled. If that state cannot be confirmed — no user bus, an unknown state, a still-active unit, a failed `disable` — the unit file is **kept** and the command fails with the manual `systemctl --user disable --now agy-byom.service` command to run.
   - `agy-byom uninstall --purge` refuses a target whose path contains a symbolic link **anywhere**, including above `$HOME`. On such an installation the purge fails with a message that says the link has to be removed by hand; nothing is deleted.

---

## macOS (Apple Silicon & Intel)

> **Installer note:** the released `get.sh` installers up to v1.4.0 aborted silently on stock macOS (missing `sha256sum` under `pipefail`, before the `shasum` fallback). Current releases fall back to `shasum -a 256` and fail closed with a clear message when no hasher exists at all, so the one-liner works on stock macOS. The source build below stays a valid alternative. Common failure modes and read-only diagnostics: [TROUBLESHOOTING_MACOS.md](TROUBLESHOOTING_MACOS.md).

1. **Build & install binary:**
   ```bash
   go build -trimpath -ldflags="-s -w" -o agy-byom ./cmd/agy-byom
   mkdir -p ~/.local/bin
   install -m 755 agy-byom ~/.local/bin/agy-byom
   ```
   `~/.local/bin` is **not** in the default macOS `PATH`. Add it permanently (zsh is the default shell):
   ```bash
   echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc
   ```
   With a custom `$ZDOTDIR`, use `"${ZDOTDIR:-$HOME}/.zshrc"` instead of `~/.zshrc`.
2. **Install LaunchAgent & plugin:**
   ```bash
   agy-byom install
   agy-byom install-plugin
   ```
   - `agy-byom install` writes `~/Library/LaunchAgents/io.agy.byom.plist` (XML-escaped for special characters in paths, written atomically) and loads it via `launchctl bootstrap` (with `launchctl load` fallback).
   - Gateway logs are written to `~/Library/Logs/agy-byom.log`. The file is **not rotated**, and `KeepAlive` respawns a failing binary every ≥10 s — check its size if the gateway seems to restart repeatedly ([troubleshooting](TROUBLESHOOTING_MACOS.md)).
3. **Zsh / `$ZDOTDIR` handling:**
   - `sync-antigravity` honors `$ZDOTDIR` when set, backs up existing RC files to `.agy-byom.bak`, writes atomically while preserving file permissions, and restores `AGY_BYOM_ORIG_*` variables in child terminals.
   - The hook lives in `$ZDOTDIR/.zlogin` (login shells) and `$ZDOTDIR/.zshrc` (interactive shells), falling back to `$HOME` when `$ZDOTDIR` is unset.
   - **Known limitation — non-interactive children:** a plain `zsh -c '…'` (or any non-login, non-interactive shell an IDE/task runner spawns) reads neither `.zlogin` nor `.zshrc`, so it does **not** run the scrub. If such a process is spawned from an environment that already carries the injected variables, it keeps them. Interactive terminals inside Antigravity are scrubbed; for scripted children, rely on the `JETSKI_MCP_ENV_RESTORE_PREFIX` / `JETSKI_MCP_ENV_RESTORE_VARS` hints (consumed by the Antigravity MCP launcher) or unset `CLOUD_CODE_URL` / `GOOGLE_GEMINI_BASE_URL` / `AICODE_ENDPOINT_URL` / `GEMINI_API_KEY` explicitly in the script. A `.zshenv` hook would cover every zsh but runs in *all* shells (including `scp`/`rsync` non-interactive sessions), so it is deliberately not installed.
   - **After upgrading agy-byom**, re-run `agy-byom install` (or `agy-byom sync-antigravity`): both regenerate `env.sh` from the new binary. A running gateway keeps serving with the previously generated hook until then — e.g. hooks generated by v1.4.0 lack the Antigravity IDE 2.9 (`VSCODE_RESOLVING_ENVIRONMENT`) routing added afterwards.
4. **Local TLS & the Keychain / PEM trust split:**
   - The gateway serves plain HTTP **and** TLS on the same loopback port (first-byte sniff in `internal/server/tls.go`). TLS uses a generated ECDSA P-256 local CA (10 years) and a `127.0.0.1` / `::1` / `localhost` leaf (825 days) under `~/Library/Application Support/agy-byom/certs/` (dir `0700`, keys `0600`). The local CA is **not** added to your Keychain.
   - `ca-bundle.pem` = the system PEM bundle (`/etc/ssl/cert.pem`) + the local CA. The shell hook exports `SSL_CERT_FILE` pointing at it for PEM-consuming clients (Go gRPC, curl-with-OpenSSL, Python).
   - **macOS has two independent trust stores.** Security.framework clients (Safari, Chromium-based apps) use the Keychain and ignore `SSL_CERT_FILE`; PEM consumers use only the bundle. `/etc/ssl/cert.pem` is a static snapshot that does not track Keychain: corporate/custom CAs added to the Keychain (e.g. by MDM or a TLS-intercepting proxy) are **invisible** to `SSL_CERT_FILE` consumers, and some Apple-managed roots (ISRG Root X2, newer Sectigo/GlobalSign roots, Apple roots) exist only in the Keychain.
   - If a provider endpoint fails verification only while the hook is active, append the missing CA to the bundle (export just the CA by name with `-c`, rather than every certificate):
     ```bash
     security find-certificate -a -p -c "Your Corporate Root CA" /Library/Keychains/System.keychain >> \
       "$HOME/Library/Application Support/agy-byom/certs/ca-bundle.pem"
     ```
     Caveats: appending a certificate trusts it for `SSL_CERT_FILE` consumers even if it is explicitly distrusted in Keychain Access — only append CAs you actually trust; and `agy-byom install` rebuilds the bundle from `/etc/ssl/cert.pem` + local CA, so re-append after reinstalling.
   - `agy-byom doctor` reports the divergence read-only under `[Trust Store]` / `trustStore` in `--json` (macOS only; informational, never affects the exit code).
5. **Doctor checks the LaunchAgent on macOS:**
   - `agy-byom doctor --json` inspects `~/Library/LaunchAgents/io.agy.byom.plist` and the loaded launchd job, and reports it in the `[LaunchAgent]` section (`launchd` key in `--json`): plist presence and `plutil -lint` validity, job state, PID, last exit code, run count, and log size.
   - The inspection is **read-only and informational**: it never changes the doctor exit code, and it does not run on Linux or Windows. For deeper drill-down use `launchctl print gui/$(id -u)/io.agy.byom`, `launchctl list io.agy.byom`, and `plutil -lint` directly ([troubleshooting](TROUBLESHOOTING_MACOS.md)).

---

## Windows

1. **Install or prepare binary:**
   - **Recommended (Node.js 18+):** `npx.cmd -y agy-byom@latest install` (works in both PowerShell and Command Prompt; avoids PowerShell `ExecutionPolicy` blocks on `npx.ps1`; AI agents pass `--no-restart`).
   - **Fallback without Node.js (zero `.ps1`):**
     - Command Prompt: `curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "%TEMP%\agy-byom-get.cmd" && "%TEMP%\agy-byom-get.cmd"`
     - PowerShell: `curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "$env:TEMP\agy-byom-get.cmd"; if ($?) { & "$env:TEMP\agy-byom-get.cmd" }`
   - **Source build:** run `install.cmd` from a checkout (zero `.ps1`), or build directly (`go build -trimpath -ldflags="-s -w" -o agy-byom.exe .\cmd\agy-byom`) and place `agy-byom.exe` in a directory on your User `PATH`.
2. **Install & start background gateway:**
   ```powershell
   agy-byom.exe install
   agy-byom.exe install-plugin
   agy-byom.exe doctor
   ```
   - `install` registers `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` (`agy-byom` → `"<absBin>" serve --supervise`), launches the gateway hidden without a console window (`CREATE_NO_WINDOW | DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`), and automatically removes any legacy `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\agy-byom.vbs`.
   - The built-in supervisor holds `serve-supervisor.lock`, restarts crashed children with exponential backoff (`500ms` to `5s`, reset after `30s` healthy), and writes headless logs to `%APPDATA%\agy-byom\logs\gateway.log`.
   - Clean stops (`install`, `restart-service`, `uninstall`) signal a named Win32 event (`Local\agy-byom-shutdown-<pid>`) and wait up to 3s before falling back to `TerminateProcess`, so `HKCU\Environment` is released cleanly and `agy-byom mcp` processes are never killed.
3. **Launch Antigravity normally:**
   - Windows has no login shell for Antigravity to read, so `sync-antigravity` writes `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL` and, when no API key is set, `GEMINI_API_KEY=agy-byom-local` to the user environment (`HKCU\Environment`). The Desktop App, the Antigravity IDE (its `agy --hub` agent hub) and `agy` started from the Start menu, the taskbar or a new terminal then use the gateway. Native models pass through to Google.
   - **Local TLS & `SSL_CERT_FILE`:** `EnsureLocalCerts` exports non-expired, SHA-256 deduplicated Root CAs from the Windows `ROOT` stores (`CurrentUser` and `LocalMachine`) using native Win32 `crypt32.dll` (zero `powershell.exe`) into UTF-8 `ca-bundle.pem` without BOM. `HKCU\Environment` manages `SSL_CERT_FILE` via `AGY_BYOM_USER_SSL_CERT_FILE` (preserving user/machine overrides and honoring `AGY_BYOM_NO_USER_ENV=1`), and `launch-antigravity.cmd` only sets `SSL_CERT_FILE` when unset.
   - Values you set yourself (user or machine environment) are kept; `AGY_BYOM_USER_ENV` and `AGY_BYOM_USER_SSL_CERT_FILE` record what agy-byom wrote so a port change or `agy-byom uninstall` only touches those. Set `AGY_BYOM_NO_USER_ENV=1` before `agy-byom sync-antigravity` to opt out.
   - Like the POSIX hook's `/healthz` check, the variables exist only while the gateway runs: `agy-byom serve` writes them once it listens and removes them on a clean stop, and `sync-antigravity` only writes them while the gateway answers. Antigravity opened while the gateway is stopped uses Google directly. A gateway that crashes is restarted by `serve --supervise`.
   - The variables are written as soon as the gateway runs, before the first BYOM model exists, and they stay when every model is turned off. An Antigravity opened after install therefore already asks the gateway for its model list: models added later in BYOM Studio appear with the picker's refresh button, without quitting Antigravity.
   - Programs already running keep their old environment: run `agy-byom restart-antigravity` once after installing.
   - **Windows 11 Smart App Control & antivirus:** release `.exe` binaries are SHA-256 verified against `SHA256SUMS.txt` but are not yet Authenticode-signed (`Get-AuthenticodeSignature` reports `NotSigned`). Using `npx.cmd -y agy-byom@latest install` (and `get.cmd` / `install.cmd`) eliminates `.ps1` / `powershell.exe` / `.vbs` script blocks, **but** it still launches the same unsigned `agy-byom.exe`, so Smart App Control (Event 3077/3033) may still block it until releases are Authenticode-signed. Never disable your security software blindly; if you prefer, you can inspect and build from source with Go 1.26+.
   - `sync-antigravity` also writes `%APPDATA%\agy-byom\launch-antigravity.cmd`, which starts the first of `%LOCALAPPDATA%\Programs\Antigravity\Antigravity.exe`, `%LOCALAPPDATA%\Antigravity\Antigravity.exe`, `%ProgramFiles%\Antigravity\Antigravity.exe`, `%LOCALAPPDATA%\Programs\Antigravity IDE\Antigravity IDE.exe` and `%ProgramFiles%\Antigravity IDE\Antigravity IDE.exe` with the gateway variables set (setting `SSL_CERT_FILE` only when unset).

---

## Clean Uninstall

```bash
# Remove background service, desktop hooks, and BYOM entries in settings.json:
agy-byom uninstall

# Also purge vault config, telemetry metrics, and the installed plugin:
agy-byom uninstall --purge
```

> **macOS:** `uninstall` verifies the unload before deleting anything. It runs `launchctl bootout` / `launchctl unload` and then checks with `launchctl print` that the job is really gone. If the job is still loaded, or the launchd domain is unreachable (e.g. no GUI session) so the state cannot be verified, the plist is **kept** and uninstall returns an error naming the plist path — it does not report success. The plist is removed only once the unload is confirmed. If a job is still loaded, remove it by label: `launchctl bootout gui/$(id -u)/io.agy.byom`. See [TROUBLESHOOTING_MACOS.md](TROUBLESHOOTING_MACOS.md).

> **A failed step is a failure, not a success.** On every platform `agy-byom uninstall` verifies each step before it reports it: if the service cannot be stopped, or the Antigravity settings cannot be cleaned, the command exits non-zero and **nothing sensitive is purged**. Re-run it after fixing what the error names.

> **It also says what it left behind.** When the Antigravity IDE settings still carry something agy-byom does not own — a value you set yourself, or a value that points at the gateway but is not agy-byom's — uninstall cleans the rest and names what is left instead of reporting a complete removal. That is a note, not a failure: the command still succeeds, and it is your value, so it stays.

> **`--purge` only removes what it is sure about.** It deletes the vault and the plugin only when **both** targets are exact, clean, absolute paths ending in an `agy-byom` directory, when no symbolic link appears anywhere in either path, and when the two targets are neither the same directory nor one inside the other. Both targets are inspected **before** the first deletion, so a refused or unreadable target leaves your vault and your plugin untouched. The plugin goes first: if it cannot be removed, the vault stays so your configuration can still be exported and installed again. A path that contains a symbolic link is refused with an error that says the link has to be removed by hand — that includes a symlinked `$HOME` or `~/.config`, which some setups have.

> Uninstall strips only the agy-byom marker blocks and owned JSON entries from your settings and RC files, and keeps the one-time `.agy-byom.bak` backups beside each modified file so you can inspect the pre-install state.
