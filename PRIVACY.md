# Privacy and system changes

agy-byom is an independent plugin for Antigravity. Its local gateway listens on `127.0.0.1:24180` by default. **A local gateway does not mean offline processing.** Review your providers and fallback routes in BYOM Studio or the CLI before sending sensitive material.

## What leaves your computer

- **Model requests.** The [gateway](internal/server/proxy.go) sends prompts, conversation context, code, attachments and tool results included in a request to the selected endpoint, with the configured credentials. [Fallback routing](internal/router/router.go) can send the same content to another provider. Each remote provider applies its own retention and privacy policies.
- **Native Antigravity traffic.** With integration enabled, the gateway can receive requests even before you select a BYOM model. It [forwards native requests](internal/server/cloudcode.go) to Google, including applicable client authentication headers. It does not need to extract credentials from Google's account storage.
- **Account and model services.** Sign-in, token refresh, usage checks, model discovery and diagnostic probes can contact providers, including [OpenAI](internal/auth/siwc.go) and [Kiro/AWS](internal/auth/kiro.go). [Codex version detection](internal/auth/codex_version.go) can query npm and GitHub.
- **Updates.** By default, [release checks](internal/version/update.go) contact GitHub to notify you of updates, with a six-hour check interval. Set `update.mode` to `off` or `AGY_BYOM_NO_UPDATE_CHECK=1` to disable automatic checks. Applying an update downloads a release and [verifies its checksum](internal/version/selfupdate.go). Release builds can refresh an installed Studio plugin at startup.

The [outbound proxy](README.md#optional-outbound-proxy) configured in Studio or via `agy-byom settings --proxy-url` applies to the shared upstream client and ChatGPT CLI, not the updater or Antigravity itself. Otherwise, environment proxy settings may apply. A proxy can see destinations and any unencrypted traffic. Use trusted endpoints and HTTPS.

## What stays on disk

The [configuration directory](internal/config/store.go) defaults to `agy-byom` under your OS user configuration directory. `AGY_BYOM_CONFIG_DIR` overrides it. Protect this directory and its backups:

- `config.json` stores settings, API keys, custom headers and supplied proxy credentials **without application-level encryption**. The CLI and Studio share these settings. Use `agy-byom export-config` for a redacted copy and review it before sharing.
- [ChatGPT](internal/auth/siwc.go) and [Kiro](internal/server/server.go) sign-ins can store access and refresh tokens locally. Importing an existing login can read credentials from another client's files.
- [Local metrics](internal/telemetry/store.go) in `data/metrics.json` include model and account identifiers, timing, token counts and estimated costs, not full conversations. `data/errors.jsonl` records failure summaries and fallback attempts. Error text and service logs may contain sensitive details. The [report command](cmd/agy-byom/report.go) prepares a report locally; you decide whether to share it.

## Installation and removal

The npm installer may change your user PATH and reopen Antigravity. Use `AGY_BYOM_NO_MODIFY_PATH=1` and `--no-restart` to opt out of those steps. Setup can install a [background service](internal/antigravity/service.go) and Studio plugin, edit [Antigravity settings](internal/antigravity/settings.go), generate [local TLS certificates and private keys](internal/antigravity/localcerts.go), and add [shell hooks](internal/antigravity/envhook.go) or [Windows user environment variables](internal/antigravity/winenv.go). On Windows, other applications can inherit gateway URLs and placeholder keys. Set `AGY_BYOM_NO_USER_ENV=1` to opt out. agy-byom does **not** patch Google's Antigravity binaries, `app.asar` or `language_server`.

[Unlock Orchestrator](README.md#unlock-orchestrator-and-swarm) is off by default. Studio's Advanced setting or `agy-byom sync-antigravity --unlock-orchestrator` adds a BYOM-backed Orchestrator to the local catalog even when the account tier lacks it. This can enable `/swarm`; it does not change your Google subscription. Use `--unlock-orchestrator=false` to disable it.

[Uninstall](cmd/agy-byom/uninstall.go) with `agy-byom uninstall` to remove the service and integration settings. `--keep-settings` skips integration cleanup. **`--purge` also deletes the entire configured directory and installed Studio plugin.** Check any directory override first. Remove the executable separately. Purging does not revoke provider credentials, erase external logs or delete data already sent to third parties.
