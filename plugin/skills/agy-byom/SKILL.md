---
name: agy-byom
description: Configure, monitor, update, and diagnose the local agy-byom gateway for custom BYOM/BYOK models, local LLMs, and ChatGPT subscriptions in Google Antigravity. Use for provider setup, gateway health, cache hit rate, latency, routing, version and update checks, and filing a bug report (GitHub issue or email) for a persistent bug.
---

# agy-byom Agent Playbook

Use this skill when the user asks to configure third-party or local models in Antigravity, inspect gateway health, check cache hit rate / latency / routing, update agy-byom, or report a persistent bug.

## 1. Read-Only Observability (MCP First)

When the `agy-byom-telemetry` MCP server is enabled, prefer its read-only tools first:

- `byom_status` — gateway endpoint (`gateway`), uptime, active in-flight count, provider & circuit-breaker health, model summary, Antigravity sync state (`cli`, `hub`, `ide`, `desktopHook`), and an `update` object when a newer release exists
- `byom_stats` — request totals, cache hit rate, average latency, per-model/account breakdown, and capped recent request metadata
- `byom_routes` — active tier mappings (`flash`, `flash_lite`, `pro`), background guard, multimodal auto-route, fallback order
- `byom_models` — paginated configured-model metadata, filterable by provider, capability, or query

## 2. Non-Interactive CLI for Agents (`--json`)

When shell access is available, all common setup and diagnostics tasks run cleanly in one command:

- **Full diagnostics**: `agy-byom doctor --json` (masks every API key and token)
- **Auto-detect & add local runtimes** (Ollama, LM Studio, vLLM, llama.cpp): `agy-byom detect-local --add --sync --json`
- **List provider presets**: `agy-byom presets --json`
- **Add any cloud provider** (using env var for secret safety):
  `agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY --model anthropic/claude-sonnet-4.5 --sync --json`
  Presets: `anthropic`, `openai`, `openai-responses`, `openrouter`, `aimlapi`, `undersky`, `deepseek`, `groq`, `together`, `fireworks`, `gemini`, `qwen`, `dashscope`, `zai`, `kimi`, `kiro`, `ollama`, `lmstudio`, `vllm`, `llamacpp`, `chatgpt`, `nvidia`, `mistral`, `codestral`, `cerebras`, `sambanova`, `siliconflow`, `novita`, `huggingface`, `xai`, `minimax`, `opencode`, `opencode-go`, `workers-ai`. Presets without a default model require `--model`; Workers AI also requires `--account-id`.
- **Proxy, fallback statuses & hidden models**: `agy-byom settings --json` shows them; `--proxy-url <url>` / `--clear-proxy`, `--fallback-on-statuses 402,4xx` / `--clear-fallback-on-statuses`, and `--hide <provider>/<model>` / `--unhide <provider>/<model>` (add `--sync` to refresh Antigravity) change them.
- **Transfer redacted config**: `agy-byom export-config --format json --out config-export.json` and `agy-byom import-config --file config-export.json --mode merge --sync`. Base64 and replace mode are also supported. Credential values are cleared in exports; existing keys and headers are retained only for matching existing providers at the same origin.
- **Verify tool-calling compatibility**: `agy-byom test-tools --provider <id> --model <modelId> --json`
- **ChatGPT Subscription OAuth**: `agy-byom chatgpt status --json` / `agy-byom chatgpt models --add --sync --json`
- **Sync Antigravity (App 2.0 / IDE / CLI)**: `agy-byom sync-antigravity`
- **Check or apply verified self-update**: `agy-byom update --check --json` and `agy-byom update --yes --json` (supports `--force` to reinstall; CLI `--repo owner/repo` allows explicit override with a security warning, whereas HTTP/Studio updates always use the build-time official repository).

## 3. UI Control Planes

- **BYOM Studio Sidecar** inside Antigravity (App 2.0 / IDE, right pane) — tabs `Models`, `Usage`, `Connect`, `More`, `Advanced`, with an `EN` | `VI` header language switcher (English default, persisted in `localStorage`). Model toggles save and apply immediately; `Connect` adds providers, ChatGPT/Kiro sign-in, and local-runtime detection. Model settings include system prompt, `compactionEffort`, `preserveReasoning` (opt-in), and per-million-token pricing (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`); `Advanced` offers redacted transfer, opt-in context-trim (`enableContextTrim`, off by default), and the **Version & updates** card (in-app confirmation modal, `update.mode: notify | off`, `update.checkIntervalHours`, always targeting the build-time official repository).
- **Usage accounting** — **Configured Estimated Cost** and **Reference API Equivalent** are separate telemetry estimates, not invoices. Missing pricing does not mean actual cost is zero.
- **Compaction & Thinking** — compaction stays on your selected primary model with `SkipCache: true` and configurable `compactionEffort`; official `api.anthropic.com` / Claude strips unsigned thinking blocks while compatible non-Claude backends keep them, and cache-enabled ChatGPT requests use `session-id` affinity with a leading `developer` message on SIWC and GPT-6.2+ Codex.
- **Browser Studio** — the same page at `http://127.0.0.1:24180/studio` (loopback only), for users who prefer a tab.

## 4. Update Awareness & Verified Self-Updater

- `byom_status` carries an `update` object (`currentVersion`, `latestVersion`, `updateAvailable`, `releaseUrl`) whenever the gateway knows about a newer release.
- When `updateAvailable` is true, tell the user the version jump and offer the verified self-updater (or Studio **Advanced** → **Version & updates** → **Update now**):
  - **CLI (all OSes, SHA-256 verified + plugin refresh + service restart):** `agy-byom update --yes --json` (or `agy-byom update` interactively; `--force` reinstalls)
  - **Fresh install / fallback one-liners:**
    - macOS / Linux: `curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash`
    - Windows (recommended, avoids PowerShell `npx.ps1` ExecutionPolicy blocks; pass `--no-restart` when an AI agent must not reload Antigravity): `npx.cmd -y agy-byom@latest install`
    - Windows (fallback without Node.js, zero `.ps1`): `curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "%TEMP%\agy-byom-get.cmd" && "%TEMP%\agy-byom-get.cmd"` (lock-safe `.old` staging for running `agy-byom.exe`)
- `agy-byom update --check --json` (or `agy-byom check-update --json`) runs an on-demand check; `update.mode: "off"` in config/Studio or `AGY_BYOM_NO_UPDATE_CHECK=1` turns automatic checks off.
- **Repository boundary:** HTTP updates (`POST /api/v1/update/apply` / Studio) always use the build-time official repository (`minhdevtry/agy-byom` by default, or `UPDATE_REPO` at build time) and reject repo overrides; only CLI `agy-byom update --repo owner/repo` allows an explicit override and emits a security warning. Note that `agy-byom` never patches Antigravity app files (`Antigravity.app`, `app.asar`, `language_server`), and release builds (`BUILD_ORIGIN=release`) automatically refresh an already-installed Studio plugin on `serve` startup when versions differ.

## 5. Troubleshooting & Filing a Bug Report

Built to help non-technical users who do not use Git or GitHub: strictly opt-in, never auto-send, never collect personal or sensitive data (API keys, OAuth tokens, cookies, passwords, SSH keys, personal emails, private hostnames, unrelated files/chats), and always get explicit user approval on the full redacted draft (recipient, subject, body) before anything is sent. Full playbook for LLMs / AI agents: `LLM_GUIDE.md` at the repo root (`https://github.com/minhdevtry/agy-byom/blob/main/LLM_GUIDE.md`).

**Step 1 — Confirm it is an `agy-byom` bug.** File only for gateway/proxy/translator errors, Antigravity sync/hook breakage, plugin/sidecar/MCP bugs, install/update failures, routing/circuit-breaker bugs, or native-model interference. When the root cause is user-side or external — provider API credits exhausted or billing limit, invalid/expired API key, upstream provider outage, local internet disconnect — explain the cause and its fix instead of filing. Done when the failure is attributed to `agy-byom` itself.

**Step 2 — Check for updates first.** Read `update.updateAvailable` from `byom_status`, or run `agy-byom update --check --json` (`agy-byom check-update --json`). When a newer release exists, recommend updating (`agy-byom update --yes --json`) and retesting before filing: an outdated build is the cheapest fix.

**Step 3 — Auto-investigate environment & install origin.** Collect on your own, without asking the user:

- OS and architecture (e.g. `macOS 14.7 arm64`, `Ubuntu 24.04 x86_64`)
- Whether the user runs the Antigravity **Desktop App** or the Antigravity **IDE**
- `agy-byom --version`
- `agy-byom doctor --json` (masks secrets), including `build.origin` (`release` vs `source`), `build.vcsRevision`, and `build.vcsModified`
- The relevant `byom_stats` / `byom_routes` output for the failing request
- The exact error text — the Studio **Copy debug info** payload when available

**Release vs self-built:** when `build.origin == "source"`, `build.vcsModified == true`, or a local repo clone is found, inspect the source: `git rev-parse HEAD`, `git status --short`, `git log --oneline origin/main..HEAD`, and a redacted `git diff`. Analyze and explicitly explain **why** this machine's code differs from upstream (local patch, agent workaround, uncommitted edits) — the local modification may itself be the bug.

**Step 4 — Ask the user, redact, get approval.** Ask the user to describe the exact scenario in detail: what they were doing, which model/provider failed, when it started, consistent vs intermittent, and any **Copy debug info** payload. Redact per the zero-sensitive-data rule above — only the tool's own masked diagnostics leave the machine. Present the full drafted report and let the user review, edit, and explicitly approve it before sending.

**Step 5 — Route delivery.**

- **Priority 1 — `gh` CLI** (installed and authenticated per `gh auth status`): file directly after approval:
  ```bash
  gh issue create --repo minhdevtry/agy-byom --title "<title>" --body "<body>"
  ```
  With git but no `gh`, hand the user the same title and body for the [bug report template](https://github.com/minhdevtry/agy-byom/issues/new?template=bug_report.md).
- **Priority 2 — Email fallback** (no `git`/`gh`, or a non-dev user): package an email:
  - **To:** `minhdevtry+bug@gmail.com`
  - **Subject:** `[agy-byom][bug] <short summary> (v<version>, <os>/<arch>)`
  - **Body:** first line `Repository: minhdevtry/agy-byom`, then User Scenario; Environment & Install Origin (OS/arch, App vs IDE, version, `release` vs `source`, plus redacted `git diff` and the reason analysis when modified); Redacted Diagnostics (`doctor --json`, `byom_status`/`byom_stats`, exact error / debug info); Steps to Reproduce.

  When an email/Gmail tool is connected in Antigravity, offer to send or draft it through that tool after explicit user confirmation; otherwise output the ready-to-copy To / Subject / Body, and offer to save a local redacted `.txt` file when the body is long.

Done means: the issue is filed — or the email is sent, drafted, or handed over as ready-to-copy text — with a redacted diagnostic summary and reproducible steps, after explicit user approval, and the user knows what happens next.
