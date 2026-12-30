# Eliminate `.ps1` scripts and runtime `powershell.exe` / `.vbs` invocations on Windows in favor of `.cmd` and native Win32 APIs

On Windows, `agy-byom` ships no `.ps1` scripts and spawns neither `powershell.exe` nor `wscript.exe` (`.vbs`) at runtime. The six settled decisions are:

1. **Installers (`npx.cmd`, `get.cmd`, `install.cmd`)**: Recommend `npx.cmd -y agy-byom@latest install` (avoids PowerShell `ExecutionPolicy` blocks on `npx.ps1` and works in both PowerShell and Command Prompt; AI agents pass `--no-restart`). Replace `get.ps1` and `install.ps1` with pure-ASCII CRLF `get.cmd` (using built-in `curl.exe` and `certutil.exe -hashfile ... SHA256`, failing closed on checksum mismatch) and `install.cmd` (source build + plugin sync).
2. **Background autostart and supervision**: Replace `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\agy-byom.vbs` (`WScript.Shell`) with an `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` value (`agy-byom`) launching `"<absBin>" serve --supervise` hidden (`CREATE_NO_WINDOW | DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP`). The built-in supervisor holds `serve-supervisor.lock`, restarts crashed children with exponential backoff (`500ms` to `5s`, reset after `30s` healthy), and writes headless logs to `%APPDATA%\agy-byom\logs\gateway.log`.
3. **Graceful shutdown via Named Win32 Event**: Because Windows has no `SIGTERM` and `Stop-Process -Force` skips `defer releaseUserEnv()`, `serve` and `serve --supervise` wait on a per-process named event (`Local\agy-byom-shutdown-<pid>`). `install`, `restart`, and `uninstall` signal the event and wait up to 3 seconds before falling back to `TerminateProcess`, keeping `HKCU\Environment` clean and never killing `agy-byom mcp` processes.
4. **Zero external Go dependencies via `syscall.NewLazyDLL`**: All Windows registry writes (`advapi32.dll`), `WM_SETTINGCHANGE` broadcasts (`user32.dll`), process enumeration (`CreateToolhelp32Snapshot` + `NtQueryInformationProcess`), named shutdown events (`kernel32.dll`), and Root CA exports (`crypt32.dll`) use pure Go stdlib `syscall.NewLazyDLL` without adding `golang.org/x/sys/windows`.
5. **Auto-cleanup of legacy `agy-byom.vbs`**: Both `install` and `uninstall` automatically remove any existing `%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\agy-byom.vbs` so upgraded machines do not run duplicate launchers.
6. **Native Win32 Root CA export for `SSL_CERT_FILE` (#97)**: `EnsureLocalCerts` exports non-expired, SHA-256 deduplicated certificates from the Windows `ROOT` stores (`CurrentUser` and `LocalMachine`) via `crypt32.dll` (`CertOpenStore` / `CertOpenSystemStoreW`, `CertEnumCertificatesInStore`, `CertCloseStore`) into UTF-8 `ca-bundle.pem` without BOM. `HKCU\Environment` tracks `SSL_CERT_FILE` via `AGY_BYOM_USER_SSL_CERT_FILE` (preserving user/machine overrides and honoring `AGY_BYOM_NO_USER_ENV=1`), and `launch-antigravity.cmd` only sets `SSL_CERT_FILE` when unset.

## Considered Options

- **Keep `get.ps1` / `install.ps1` and `powershell.exe` helpers**: Rejected because PowerShell `ExecutionPolicy`, Constrained Language Mode, and AV/ASR heuristics block `.ps1` scripts and hidden `powershell.exe` subprocesses on locked-down Windows 11 machines.
- **Extend `agy-byom.vbs` with `serve --supervise` (PR #102)**: Rejected because `wscript.exe` / VBScript is deprecated on Windows 11 24H2+, often blocked by ASR rules, discards crash logs, and still relied on `powershell.exe` + `Stop-Process -Force` for stops.
- **Export Root CAs via `powershell.exe` (PR #98 / PR #111)**: Rejected in favor of native `crypt32.dll` calls that eliminate the subprocess, UTF-8 BOM quirks, and extra latency while keeping PR #98's expiry filter and strict ownership cleanup plus PR #111's guarded `SSL_CERT_FILE` assignment.
- **Add `golang.org/x/sys/windows`**: Rejected to preserve the repository's zero-external-dependency Go build, matching the existing `syscall.NewLazyDLL` pattern across Windows helpers.

## Consequences

- `make check` enforces that no `.ps1` files exist in the repository root.
- Windows `agy-byom env --shell powershell` remains intact because it only formats stdout text for users running `agy` in PowerShell and spawns no subprocess.
- Releases remain unsigned until SignPath Foundation onboarding completes; eliminating `.ps1`/`.vbs`/`powershell.exe` removes script-policy blocks and reduces heuristic risk, but Smart App Control may still block unsigned `agy-byom.exe` until Authenticode signing is active.
