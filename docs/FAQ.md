# FAQ & common problems

**Start here:** run `agy-byom doctor`. It checks the gateway, the Antigravity sync state and every provider live, and it usually points at the cause before you read anything below. Looking for the install steps? See the [Quickstart](../README.md#quickstart).

Platform notes live in [TROUBLESHOOTING_MACOS.md](TROUBLESHOOTING_MACOS.md) and [CROSS_PLATFORM.md](CROSS_PLATFORM.md).

## My models do not show up

This is the most common problem. Pick the case that matches where you look.

### In the Antigravity App or IDE

0. Run `agy-byom fix` to repair what is safe to repair automatically, then `agy-byom verify` (both need agy-byom v1.5.7 or newer; `verify` alone works from v1.5.6). For the App and IDE it shows whether the running `language_server` got the gateway URL (Linux), whether it asked the gateway for the model catalog, whether Google answered and how many BYOM entries were added; for the CLI it asks `agy models` directly. It prints the likely fix. Every surface gets one verdict — `PASS`, `WARNING`, `FAIL`, `SKIPPED` or `UNKNOWN` — and only a confirmed `FAIL` makes the command exit non-zero; a check that could not be answered is reported as `UNKNOWN` instead of as a pass.
1. Run `agy-byom doctor` and read the `[Antigravity ...]` lines. `pending=0` and `inSync=true` mean the settings are applied. If `pending` is above 0, run `agy-byom sync-antigravity`. When the gateway is running, doctor also shows the config file the CLI reads (`[Config Vault]`) next to the one the gateway reports (`[Gateway Vault]`); when they differ it warns, because the gateway then serves a different model list. On Linux, re-run `agy-byom install` so the systemd unit points at the same directory.
2. Make sure the model is enabled and not hidden: `agy-byom settings` lists hidden models, and `agy-byom settings --unhide <provider>/<model>` shows one again. Hidden models stay routable but never appear in the picker.
3. Quit Antigravity completely and reopen it. A window reload is not enough, because the shell hook is only read when the app starts.
4. Start Antigravity from the desktop launcher or a fresh terminal opened after the install. macOS users: [TROUBLESHOOTING_MACOS.md, section 4](TROUBLESHOOTING_MACOS.md#4-antigravity-ide-29-requests-are-not-routed-stale-shell-hook).
5. Using plain Visual Studio Code with the Antigravity extension? That is off by default: see [Optional VS Code Antigravity extension support](../README.md#optional-vs-code-antigravity-extension-support).

### In the `agy` CLI (`/model` or `agy models` shows no `byom/...` entries)

The CLI builds its model list from the gateway URL in its environment, and only the Antigravity App/IDE get that variable automatically. Either:

- start the CLI with `agy-byom agy` (needs agy-byom v1.5.5 or newer), or
- export these in your shell profile so plain `agy` works:

```bash
export CLOUD_CODE_URL="http://127.0.0.1:24180"
export GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:24180"
export AICODE_ENDPOINT_URL="http://127.0.0.1:24180"
```

On `agy` 1.5.30 and newer you also need agy-byom v1.5.4 or newer, which writes the new settings format. After upgrading, run `agy-byom sync-antigravity`.

### `api key is required for Google AI backend`

Reported in [#62](https://github.com/minhdevtry/agy-byom/issues/62) for a native Orchestrator with a BYOM Executor on the plain CLI. This is a check inside `agy`, and the gateway does not validate keys. The reporter fixed it by exporting any non-empty dummy value:

```bash
export GOOGLE_API_KEY="agy-byom-local"
```

The same report warns against using `GEMINI_API_KEY` for this setup, because it reportedly switches the CLI to API-key mode and removes the native Orchestrator row. We have not reproduced that part ourselves yet.

### A ChatGPT model is missing (for example GPT-6.3 Astra)

agy-byom lists only what ChatGPT reports for your account. Run `agy-byom chatgpt models`: if the model is listed, add it with `agy-byom chatgpt models --add --sync` and restart Antigravity; if it is not, your account or plan does not offer it yet (with several accounts, try `--account <id>`). See [#63](https://github.com/minhdevtry/agy-byom/issues/63).

### The model vanishes after `/fork` in the `agy` CLI

Tracked in [#52](https://github.com/minhdevtry/agy-byom/issues/52). The forked conversation sends its requests straight to Google without touching the gateway, so agy-byom never sees them; this looks like `agy`'s own fork logic. Workaround: re-select the BYOM model in the forked conversation.

## How do I add an API-key gateway alongside ChatGPT?

Choose an unused provider ID. Reusing an ID updates that provider. Set `TEAM_GATEWAY_KEY` to a key issued by the gateway, then replace the example URL and model ID below. Keep ChatGPT sign-in separate. Never copy OAuth tokens or another provider's headers into this entry.

```bash
agy-byom add-provider --id team-gateway --base-url https://gateway.example/team/v1 \
  --api openai-compatible --auth bearer --api-key-env TEAM_GATEWAY_KEY \
  --model example-model
```

Choose the pair that matches the gateway's protocol. With the base URL above, **Test** in BYOM Studio sends a POST to the path shown.

| `--api` | `--auth` | Request path |
| --- | --- | --- |
| `openai-compatible` | `bearer` | `/team/v1/chat/completions` |
| `openai-responses` | `bearer` | `/team/v1/responses` |
| `anthropic-messages` | `apiKey` | `/team/v1/messages` |

A 404 usually calls for checking the base path and protocol. For a 401, check the gateway key and authentication type. `--api-key-env` keeps the key out of the command line, but the CLI still [saves it locally](../PRIVACY.md).

## Requests fail

### HTTP 400 mentioning tool calls, tool IDs or thought signatures

The provider is usually set to the wrong API dialect (`openai-compatible`, `openai-responses` or `anthropic-messages`), or it is strict about tool-call formats. Run `agy-byom test-tools --provider <id> --model <model>` to check function calling. The gateway deliberately stops after two request-level rejections instead of trying every fallback ([ADR 0003](adr/0003-payload-error-fallback-cap.md)), so a 400 is returned quickly rather than after a long chain of retries.

### 401 or 403 from a provider

The key is wrong, expired or lacks access to that model. `agy-byom doctor` probes every model live and shows which one fails. Prefer `--api-key-env <VAR>` when adding a provider so the key stays out of your shell history.

### A fallback did not trigger on 402, 403 or 404

By default the gateway falls back only on network errors, `5xx`, `408`, `429` and context overflow. Add more statuses with `agy-byom settings --fallback-on-statuses 402,403` (accepts codes, `4xx`, `5xx` or `any`; request-level 400-class errors stay capped as described above).

### Keep failover inside a group of keys or models (fallback pools)

By default every model shares `routing.fallbackOrder`, followed by the remaining enabled models. To keep a group apart, add it to `routing.fallbackPools` in `config.json` or in **BYOM Studio → More → Routing → Fallback pools**:

```json
"fallbackPools": {
  "carbon": { "models": ["paid-1/gemini-4-carbon", "paid-2/gemini-4-carbon"] }
}
```

- Fallbacks apply only while `routing.fallbackEnabled` is on.
- Write every entry as `provider/model-id`. Bare model IDs and aliases are ignored, and `agy-byom doctor` reports them.
- A model can belong to one pool only.
- A pool is isolated unless you set `"isolated": false`: when the request's primary model is in the pool, only pool members are tried. With `false`, pool members go first, then the global order.
- Isolation applies to fallbacks. Routing rules (tiers, subagents, multimodal reroute) still choose the primary model, and that model decides which pool is used.

### I am behind a corporate proxy

Set `agy-byom settings --proxy-url http://proxy.example.net:8080`. Loopback targets always connect directly, `NO_PROXY` is honored, and `HTTP_PROXY`/`HTTPS_PROXY` apply when no URL is set. Details: [Optional outbound proxy](../README.md#optional-outbound-proxy).

## Install, update and removal

### Going back to an older version after adding a `gemini-native` provider

Version 1.5.13 and older do not know the `gemini-native` dialect and reject the whole configuration, so none of your providers load. Before you downgrade, edit `config.json` (`~/.config/agy-byom/` on Linux, `~/Library/Application Support/agy-byom/` on macOS, `%AppData%\agy-byom\` on Windows) and keep a copy of it. For each `gemini-native` provider, either remove it, or for Google AI Studio set:

```json
"api": "openai-compatible",
"auth": "bearer",
"baseUrl": "https://generativelanguage.googleapis.com/v1beta/openai"
```

If you already downgraded, make the same edit and start the gateway again.

### `agy-byom: command not found`

Add `~/.local/bin` to your `PATH`. On macOS: [TROUBLESHOOTING_MACOS.md, section 2](TROUBLESHOOTING_MACOS.md#2-agy-byom-command-not-found-after-installing).

### The Windows installer fails while reading `SHA256SUMS`

Fixed in v1.5.3 ([#34](https://github.com/minhdevtry/agy-byom/issues/34)). Re-run `npx.cmd -y agy-byom@latest install` or the `get.cmd` fallback from the [README](../README.md#install--update) to get the current installer (`.ps1` installers have been replaced by `get.cmd` / `install.cmd`).

### `agy-byom check-update` says 403 or "update check failed"

GitHub rate-limits anonymous API calls per IP address. It is harmless and clears on its own after a while. Set `AGY_BYOM_NO_UPDATE_CHECK=1` to turn the check off.

### Does agy-byom change my Antigravity installation? How do I remove it?

It never patches Antigravity's files. It writes model entries into Antigravity's `settings.json` files, a shell hook and a plugin folder. `agy-byom uninstall` reverses them, and `agy-byom uninstall --purge` also deletes your vault, telemetry and the plugin. It reports what really happened: if the service cannot be stopped, or the Antigravity settings cannot be cleaned, the command fails and nothing sensitive is purged, and when the IDE settings still carry a value you set yourself, uninstall names what it left behind instead of reporting a complete removal. `--purge` deletes only exact, clean, absolute `.../agy-byom` directories whose path contains no symbolic link, and it checks both targets before deleting anything. Default file locations per OS are in [CROSS_PLATFORM.md](CROSS_PLATFORM.md).

## Still stuck?

Run `agy-byom doctor --json` and follow [BUG_REPORTING.md](BUG_REPORTING.md): it lists what to include and how to redact secrets before you open an issue.
