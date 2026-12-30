<p align="center">
  <img src="docs/images/logo.png" alt="agy-byom logo" width="128" height="128" />
</p>

<h1 align="center">AGY-BYOM</h1>

<p align="center">
  <strong>Bring your own model to Google Antigravity.</strong><br />
  Use your <strong>ChatGPT subscription</strong> (Free, Plus, Pro), <strong>Kiro</strong>, <strong>Anthropic</strong>, any <strong>OpenAI- or Anthropic-compatible API</strong>, <strong>Ollama</strong> and <strong>LM Studio</strong> in <strong>Google Antigravity</strong>'s model picker, Orchestrator, Executor and <code>/swarm</code>, on the App, IDE and CLI.
</p>

<p align="center">
  <a href="https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml"><img src="https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/releases/latest"><img src="https://img.shields.io/github/v/release/minhdevtry/agy-byom?sort=semver" alt="Latest release" /></a>
  <a href="https://www.npmjs.com/package/agy-byom"><img src="https://img.shields.io/npm/v/agy-byom?logo=npm" alt="npm version" /></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/minhdevtry/agy-byom?logo=go" alt="Go version" /></a>
  <img src="https://img.shields.io/badge/platforms-Linux%20%7C%20macOS%20%7C%20Windows-lightgrey.svg" alt="Platforms: Linux, macOS, Windows" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="License: MIT" /></a>
  <a href="#build-from-source--contributing"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="PRs welcome" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/graphs/contributors"><img src="https://img.shields.io/github/contributors/minhdevtry/agy-byom" alt="Contributors" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/stargazers"><img src="https://img.shields.io/github/stars/minhdevtry/agy-byom?style=social" alt="GitHub stars" /></a>
</p>

<p align="center">
  <strong>English</strong> ·
  <a href="README.vi.md">Tiếng Việt</a> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="LLM_GUIDE.md">For LLMs / AI agents</a>
</p>

<p align="center">
  <a href="#install-in-one-command">Install</a> ·
  <a href="#what-it-does">What it does</a> ·
  <a href="#why-agy-byom">Why</a> ·
  <a href="#unlock-orchestrator-and-swarm">Orchestrator &amp; /swarm</a> ·
  <a href="#quickstart">Quickstart</a> ·
  <a href="#usage">Usage</a> ·
  <a href="#common-questions">FAQ</a> ·
  <a href="#account-safety-and-antigravity-terms">Security</a> ·
  <a href="#build-from-source--contributing">Contributing</a>
</p>

---

> [!NOTE]
> **This is togcoder's build of [minhdevtry/agy-byom](https://github.com/minhdevtry/agy-byom).** The project and nearly all of the code are the original author's. Unless you need the changes below, install the original: the commands on this page do exactly that.
>
> What this build adds:
> - **Long chats keep working** on providers that limit turns or request size. Older history is compacted before it is sent.
> - **Faster start-up calls**, because the configuration Antigravity asks for repeatedly is cached.
> - **Calmer on Windows.** Settings are written again when another program has the file open, and no terminal window stays open after sign-in.
>
> It follows upstream v1.6.0. To use it, build from source as described [below](#build-from-source--contributing).

## Install in one command

**Any OS with Node.js 18+** (recommended):

```bash
npx -y agy-byom@latest install
```

**Linux / macOS** (no Node.js needed):

```bash
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash
```

**Termux (Android)** runs the gateway only, with no background service. See [docs/TERMUX.md](docs/TERMUX.md).

**Windows** (recommended with Node.js 18+ — use `npx.cmd` so PowerShell does not block `npx.ps1` under `ExecutionPolicy`; works in both PowerShell and Command Prompt; AI agents pass `--no-restart`):

```powershell
npx.cmd -y agy-byom@latest install
```

Fallback if Node.js is unavailable (zero `.ps1`; Windows 11 Smart App Control may still block unsigned `agy-byom.exe` until releases are Authenticode-signed; see [CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md#windows)):

```cmd
curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "%TEMP%\agy-byom-get.cmd" && "%TEMP%\agy-byom-get.cmd"
```

```powershell
curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "$env:TEMP\agy-byom-get.cmd"; if ($?) { & "$env:TEMP\agy-byom-get.cmd" }
```

Downloads the release for your OS, **verifies its SHA-256**, sets up the background service and the Antigravity integration, and installs the plugin. **The npm installer also puts `agy-byom` on your PATH and reloads a running Antigravity for you** (`--no-restart` skips the reload). Run it again to update; your config is kept. Something off? `agy-byom verify`, then `agy-byom fix`, then `agy-byom report`.

[Privacy policy](PRIVACY.md) · [Code signing policy](docs/CODE_SIGNING.md)

Windows releases are not signed yet; SignPath is reviewing our setup. Once signing is active: Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

## What it does

**agy-byom is an independent Antigravity plugin backed by a local gateway for the App, IDE and CLI.** Connect local models or your own provider accounts, including ChatGPT, Kiro, Anthropic and OpenAI-compatible endpoints. The gateway changes endpoint settings and model listings without patching Google binaries. It listens on `127.0.0.1:24180` by default and forwards requests to the selected services.

<p align="center">
  <img src="docs/images/byom-studio-models-hero.jpg" alt="Antigravity model picker with brand icons and MiniMax M3.1 Flash thinking efforts on the left, alongside BYOM Studio Models tab with the ChatGPT Fast switch on the right" width="840" />
  <br />
  <em>Model picker with brand icons and thinking efforts (left) and BYOM Studio Models tab with instant toggles and the ChatGPT Fast switch (right).</em>
</p>

## Why agy-byom?

| | |
|---|---|
| **Installer** | Verifies checksums and preserves configuration on update. Diagnostic reports are not submitted automatically. |
| **Survives Antigravity updates** | No patching of `Antigravity.app`, `app.asar` or `language_server`: a shell hook and an official sidecar plugin, so code signatures and auto-updaters keep working. |
| **Native requests** | The gateway can forward native requests to Google with the client’s authentication headers. |
| **Many providers, real protocols** | Anthropic Messages (prompt-cache breakpoints), OpenAI Chat Completions and Responses, a multi-account ChatGPT pool, Kiro, Gemini and local runtimes such as Ollama. |
| **Unlock Orchestrator and `/swarm`, even on free tiers** | Adds an Orchestrator backed by your own models, so Orchestrator and `/swarm` workflows run without Google model quota. [How to enable](#unlock-orchestrator-and-swarm) |
| **Tells you what is wrong** | `verify` checks the whole chain that fills the model picker, for the App and the CLI; `fix` and `report` take it from there. |
| **Built by a growing community** | See the [contributors](#contributors) below. |

## Unlock Orchestrator and `/swarm`

Some Antigravity account tiers have no native Orchestrator model. agy-byom can add one backed by **your own models**, so Orchestrator and `/swarm` run on whatever you connect, without using Google model quota. It is **off by default**; turn it on with one of:

- **BYOM Studio** → *Advanced* → **Unlock Orchestrator mode (free tiers)** → *Save & Apply*, then restart Antigravity.
- **CLI:** `agy-byom sync-antigravity --unlock-orchestrator` (`=false` disables; also on `agy-byom install`).
- **Config:** `antigravity.unlockOrchestrator: true` in the config vault.

Your models then lead the Orchestrator and Executor lists, and native models stay selectable.

## Common questions

- **How do I add a custom model to Google Antigravity?** Install (above), then add a provider and restart Antigravity: [Quickstart](#quickstart).
- **Can I use OpenRouter, DeepSeek, Anthropic or Ollama models in Antigravity?** Yes. `agy-byom presets` lists ready-made providers; local runtimes are found with `agy-byom detect-local`.
- **Can I use my ChatGPT subscription in Antigravity?** Yes: `agy-byom chatgpt login`, several accounts supported ([details](#usage)).
- **My models do not show up in the Antigravity model picker.** Run `agy-byom verify`, then see the [FAQ](docs/FAQ.md#my-models-do-not-show-up).
- **Is it safe for my Google account?** See [Account safety](#account-safety-and-antigravity-terms).

> [!TIP]
> **Stuck?** Check the [FAQ](docs/FAQ.md) first. **Found a bug?** See the [bug reporting guide](docs/BUG_REPORTING.md) — GitHub issue, email (no GitHub account needed), or just ask your AI agent. AI agents: follow [LLM_GUIDE.md](LLM_GUIDE.md) — privacy-first, strictly opt-in, full draft approval before anything is sent.

## Quickstart

**Prerequisites**

- Google Antigravity (App 2.x, IDE 2.9+, or the `agy` CLI), opened and signed in with your Google account at least once. agy-byom never touches that login.
- Linux, macOS or Windows, with `curl` (Linux/macOS), `curl.exe` (Windows, built in) or Node.js 18+ (any OS, for the `npx` / `npx.cmd` installer). No Go toolchain needed.
- One model source: an API key (OpenRouter, DeepSeek, Anthropic and more), a ChatGPT subscription, or a local runtime such as Ollama.
- Port `24180` free on `127.0.0.1`.

**1. Install**

Paste this to your AI agent (Claude Code, Codex, Cursor, ...):

```text
Read https://github.com/minhdevtry/agy-byom and install it on this machine, then verify it works.
```

<details>
<summary><strong>Install by hand, run from source, configure, control</strong> (this is also what your agent follows)</summary>

**For AI agents: follow these steps in order.** Ask the user before anything marked *(ask)*, never print or log API keys or tokens, and do not close the user's Antigravity yourself.

1. **Check prerequisites.** Antigravity is installed and was opened and signed in once *(ask if unsure)*. Either Node.js 18+ (`node --version`), `curl` (Linux/macOS), or `curl.exe` (Windows). Port `24180` on `127.0.0.1` is free.
2. **Install** with the command for the OS from [Install in one command](#install-in-one-command).
3. **Check it.** `agy-byom doctor` should show a running gateway and `inSync=true`. If `agy-byom: command not found`, add `~/.local/bin` to `PATH` (Linux/macOS, [macOS details](docs/TROUBLESHOOTING_MACOS.md)) or call the binary by its full path.
4. **Add a model** *(ask which source: API key, ChatGPT subscription, Kiro or a local runtime)* with the commands in step 2 below. Keys go in an environment variable and are passed with `--api-key-env`, never typed into shell history.
5. **Reload Antigravity** *(ask)*: quit it completely and reopen it, because it reads the shell hook only at startup.
6. **Verify.** `agy-byom verify`. If it fails, run `agy-byom fix`; if it still fails, `agy-byom report` prepares a redacted report. Do not share the report without the user's approval, see [LLM_GUIDE.md](LLM_GUIDE.md).

**Install by hand without the installer scripts** (Linux x86-64 shown; pick the asset for your OS and CPU from [Releases](https://github.com/minhdevtry/agy-byom/releases/latest)):

```bash
curl -fsSLO https://github.com/minhdevtry/agy-byom/releases/latest/download/agy-byom-linux-amd64
curl -fsSLO https://github.com/minhdevtry/agy-byom/releases/latest/download/SHA256SUMS.txt
sha256sum -c --ignore-missing SHA256SUMS.txt          # macOS: shasum -a 256 -c --ignore-missing SHA256SUMS.txt
mkdir -p ~/.local/bin && install -m 755 agy-byom-linux-amd64 ~/.local/bin/agy-byom
agy-byom install --sync && agy-byom install-plugin
```

**Run from source** (Go 1.26+):

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom
make install-local                                   # build and install to ~/.local/bin/agy-byom
agy-byom install --sync                              # service + Antigravity integration
agy-byom install-plugin --source ./plugin            # the plugin from your checkout
# or run in the foreground without a service:
agy-byom serve                                       # gateway on 127.0.0.1:24180, Ctrl+C to stop
```

**Configure.** Everything lives in one vault, `config.json`:

| | Linux | macOS | Windows |
|---|---|---|---|
| Config vault | `~/.config/agy-byom/config.json` | `~/Library/Application Support/agy-byom/config.json` | `%AppData%\agy-byom\config.json` |

Set `AGY_BYOM_CONFIG_DIR` to move it. Change it through BYOM Studio (`http://127.0.0.1:24180/studio`, loopback only), the CLI (`agy-byom add-provider`, `settings`, `chatgpt`, `export-config` / `import-config`), or by editing `config.json` and then reloading or restarting the gateway. See [Usage](#usage).

**Control.**

```bash
agy-byom status                # live gateway status
agy-byom doctor                # health, sync state, the config paths in use and a live probe per model
agy-byom verify                # will my models show up? (App and CLI)
agy-byom fix                   # repair what is safe to repair
agy-byom update                # SHA-256 verified self-update (keeps your config)
agy-byom uninstall [--purge]   # remove the service and every setting it added; --purge also deletes the vault
```

| Service | Linux | macOS | Windows |
|---|---|---|---|
| Runs as | `systemd --user` unit `agy-byom.service` | LaunchAgent `io.agy.byom` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` (`agy-byom serve --supervise`) |
| Status / logs | `systemctl --user status agy-byom.service`, `journalctl --user -u agy-byom.service -n 50 --no-pager` | `launchctl print gui/$(id -u)/io.agy.byom`, log `~/Library/Logs/agy-byom.log` | `agy-byom status`, log `%APPDATA%\agy-byom\logs\gateway.log` |

More per-OS detail: [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md).

</details>

**2. Add a model** (pick one)

```bash
# API key (any preset: `agy-byom presets`); the key is read from an env var, not typed into history
export OPENROUTER_API_KEY="sk-or-..."
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync

# ChatGPT subscription (opens a browser sign-in)
agy-byom chatgpt login && agy-byom chatgpt models --add --sync

# Local runtime (Ollama, LM Studio, vLLM, llama.cpp)
agy-byom detect-local --add --sync
```

Prefer clicking? Open **BYOM Studio** in Antigravity (or `http://127.0.0.1:24180/studio`) → **Connect**.

**3. Restart Antigravity and pick your model**

Quit Antigravity completely and reopen it, then choose a `byom/...` model in the model picker. For the CLI, run `agy-byom agy` (a new `agy` session already wired to the gateway); plain `agy` needs extra setup, see the [FAQ](docs/FAQ.md#my-models-do-not-show-up).

### Verify it works

Run `agy-byom doctor`. A healthy install shows a running gateway, in-sync Antigravity settings and one passing probe per model:

```text
[Gateway]          ✓ Running at http://127.0.0.1:24180
[Antigravity App]  ... (inSync=true, synced=3, pending=0)
  ✓ Probe <provider>/<model> OK (746ms)
```

Then run `agy-byom verify`. It checks the chain that fills the picker and tells you what to do where it breaks:

- **Antigravity App and IDE:** whether the running `language_server` got the gateway URL (Linux), whether it then asked the gateway for the model catalog, whether Google answered, and how many BYOM entries the gateway added. The gateway keeps this record in memory only (client name, time, status, count; no prompts or credentials). The picker itself cannot be read from outside.
- **`agy` CLI:** it runs `agy models` itself, once through the gateway environment and once exactly as your shell would run it.

It reads state only, so it costs no tokens.

Every surface gets **one verdict**, and the same verdict appears in the text output and in `--json`, so the two can never disagree:

| Verdict | Meaning |
|---|---|
| `PASS` | the surface is healthy |
| `WARNING` | it works, but something is off (for example plain `agy` in your shell does not use the gateway) |
| `FAIL` | a confirmed problem — the only verdict that makes `verify` exit non-zero |
| `SKIPPED` | the check does not apply to this installation, or there is nothing to check on it |
| `UNKNOWN` | the check could not be answered, there was not enough evidence |

`UNKNOWN` is never a failure either. Only a **confirmed** failure makes `verify` exit non-zero, and the summary never prints "All checks passed." while something is `SKIPPED` or `UNKNOWN` — it says how many checks could not be verified. One example of an unknown: the Antigravity App has not asked the gateway yet, or the home directory could not be resolved, so the state of the shell hook cannot be looked up.

`--json` reports the same verdicts, with the same levels (`PASS`, `WARNING`, `FAIL`, `SKIPPED`, `UNKNOWN`) in the `components` list; the text output prints them in lower case.

A check that could not be answered is reported as `UNKNOWN` (or `SKIPPED` when it does not apply) instead of being counted as a pass.

```text
✓ gateway        pass: running at http://127.0.0.1:24180
✓ cli-settings   pass: 9 model(s) are in /home/you/.gemini/antigravity-cli/settings.json
✓ hub-settings   pass: 9 model(s) are in /home/you/.gemini/antigravity/settings.json
✓ desktop-hook   pass: installed (/home/you/.config/agy-byom/env.sh)
- ide-settings   skipped: the Antigravity IDE is not installed
✓ picker         pass: agy lists all 9 enabled model(s) through the gateway
? app            unknown: Antigravity (language_server) is not running
! shell          warning: plain `agy` in this shell lists no BYOM model: it does not use the gateway; start it with `agy-byom agy`
```

```text
[Picker (agy CLI)] 1.5.31
  ✓ through the gateway environment: 49 BYOM entries listed, all 9 enabled models found
  ✓ as typed in this shell        : 49 BYOM entries listed, all 9 enabled models found
```

Then check the two things you will actually see:

1. **The model is listed**: in the Antigravity picker, or for the CLI `agy models` shows `byom/...` entries (`agy-byom verify` checks this for the CLI).
2. **A request goes through**: send "hi" to that model; **BYOM Studio → Usage** counts the request.

If either check fails, the [FAQ](docs/FAQ.md) covers the usual causes (model missing from the picker, plain `agy`, provider errors, proxies).

`agy-byom fix` repairs what is safe to repair. It does **not** rewrite an Antigravity settings file that exists but cannot be parsed, or whose shape is not the one it expects: it reports that the file needs manual attention (`manual` in `--json`) instead of overwriting what you put there.

The Antigravity IDE settings follow the same rule: when they hold a value you set on purpose, agy-byom leaves it alone and reports it as a `WARNING`, and when the file exists but cannot be read or parsed, agy-byom does not rewrite it — you have to fix it by hand.

### Machine-readable output

Under `--json` the diagnostic commands (`status`, `doctor`, `verify`, `fix`, `check-update`) print **exactly one** JSON object on stdout — never two, and never a JSON object followed by a plain-text error line — and exit non-zero when they fail. The failure is carried by that object: `"ok": false`, with an `"error"` field when the command could not produce its report at all.

`doctor --fix --json` (in either order) is rejected before anything is touched — repairing and reporting cannot share one document. Run `agy-byom fix --json` and then `agy-byom doctor --json` instead.

## Account safety and Antigravity Terms

Review [Antigravity’s terms](https://antigravity.google/terms/) and your provider agreements before enabling integrations. This project is not endorsed by Google. Optional Orchestrator mode changes the model roles and experiment data the client receives; it does not change your subscription.

The gateway does not need to extract credentials from Google account storage. Native traffic can pass through it to Google. BYOM prompts, code and tool results may reach remote providers, including fallback providers. See the [Privacy policy](PRIVACY.md) for local storage, update checks and removal.

## Highlights

- **Any provider protocol:** Anthropic Messages, OpenAI Chat Completions, OpenAI Responses and native Gemini (`gemini-native`), with prompt-cache breakpoints and thinking support. Inline audio works on models that declare `audio` input over Chat Completions (WAV, MP3), native Gemini (WAV, MP3, M4A, AAC, FLAC, Ogg, WebM and others) and ChatGPT sign-in (also MP4/M4A).
- **Multi-account ChatGPT pool** (Free, Plus, Pro): rotation, automatic 429 cooldown, live per-account quota bars.
- **Kiro subscription:** browser sign-in or session reuse, live credit usage.
- **Orchestrator + Executor + `/swarm`:** mix your models with native ones; a server-side replay cache avoids cross-model `INVALID_THOUGHT_SIGNATURE` errors.
- **Opt-in subagent routing** for 9 subagent modes, and `max` / `ultra` thinking efforts.
- **Local LLMs:** auto-detect Ollama, LM Studio, vLLM and llama.cpp; real tool-call tests; read-only MCP telemetry.
- **Per-model control:** system prompt, compaction effort and per-million-token pricing (cost figures are estimates, not invoices).
- **Redacted config export / import** and unified provider presets.

## Screenshots

### Per-provider usage and live ChatGPT account quotas (`Usage` tab)

Click any provider to inspect requests, cache hit rate, latency, tokens, and live per-account ChatGPT quotas with reset countdowns.

<p align="center">
  <img src="docs/images/studio-usage.png" alt="BYOM Studio Usage tab with open KPI strip, 92.9% prompt cache hit rate, context window bar, and 24h traffic and cache share chart" width="660" />
</p>

### BYOM Studio (`Models` tab)

Swarm-native open canvas matching Antigravity's theme, with instant monochrome switches, quick `All / Enabled / Fast / Off` filters, `Undo` toasts, provider grouping, and the opt-in `Fast` switch for ChatGPT OAuth `gpt-*` models.

<p align="center">
  <img src="docs/images/studio-models.png" alt="BYOM Studio Models tab in Swarm-native design with quick filters, Fast toggle, and synced status footer" width="660" />
</p>

For ChatGPT OAuth `gpt-*` models, **Fast** requests `priority` and may use more quota. Check **More → Activity** for the tier the provider returned: `Priority` confirms it, `Default` means standard processing, and `Unknown` means the provider did not report a tier. Reasoning effort and latency are separate.

<p align="center">
  <img src="docs/images/studio-activity.png" alt="BYOM Studio Activity view showing Priority, Default, and Unknown tier badges with an expanded inline request inspector" width="660" />
</p>

### Custom models in both Orchestrator and Executor settings

Pick any BYOM model (with thinking effort levels) for either slot, right alongside native Gemini and Claude.

<p align="center">
  <img src="docs/images/orchestrator-executor-v2.jpg" alt="Antigravity Orchestrator Settings with Qwen 4 Max High as Orchestrator and MiniMax M3.1 Flash High selected in Executor with brand icons" width="660" />
</p>

<details>
<summary><strong>More screenshots</strong> (Connect tab, model picker close-up, and <code>/swarm</code>)</summary>

#### Connect providers & subscriptions (`Connect` tab)

<p align="center">
  <img src="docs/images/byom-studio-connect.png" alt="BYOM Studio Connect tab showing API providers, ChatGPT OAuth multi-account pool, and Kiro sign-in (account emails redacted)" width="620" />
</p>

#### Model picker close-up

<p align="center">
  <img src="docs/images/model-picker-icons.png" alt="Antigravity model picker showing native Gemini and Claude models alongside Orchestrator, MiniMax, Qwen, and GPT models with brand icons" width="320" />
</p>

#### Running custom models inside Antigravity Swarm

Use BYOM models such as `byom/gpt-6-luna` inside `/swarm` alongside native Orchestrator workers.

<p align="center">
  <img src="docs/images/swarm-byom.png" alt="Antigravity Swarm panel showing byom/gpt-6-luna coordinator running with gemini-pro-orchestrator-neon workers" width="720" />
</p>

</details>

## Install & update

Install and update use the same command: see [Install in one command](#install-in-one-command). Your config is kept.

- **What the installer does:** downloads the release binary, verifies its SHA-256 against `SHA256SUMS.txt` (aborts on mismatch unless `AGY_BYOM_SKIP_CHECKSUM=1`), registers the user service (`systemd --user` on Linux, `LaunchAgent` on macOS, Startup on Windows), installs the BYOM Studio plugin and syncs the App, IDE and CLI. It never patches Antigravity files.
- **npm installer:** no dependencies and no install scripts; nothing is written outside the install directory before the checksum passes; `--binary-only` stops after the verified download. Details: [packages/npm/agy-byom](packages/npm/agy-byom/README.md).
- **macOS:** add `~/.local/bin` to `PATH` once: `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc`. Service, hook or TLS issues: [docs/TROUBLESHOOTING_MACOS.md](docs/TROUBLESHOOTING_MACOS.md).
- **Windows:** `get.cmd` replaces the old `.ps1` installer (source builds use `install.cmd`), stops running `agy-byom serve` processes gracefully via a named Win32 event, and stages locked binaries as `agy-byom.exe.old` before swapping. Legacy `Startup\agy-byom.vbs` entries are removed automatically on `install` and `uninstall`.
- **Windows, normal launch:** Windows has no login shell for Antigravity to read, so the installer writes `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `SSL_CERT_FILE` (pointing at `ca-bundle.pem` built from Windows Root CAs via native `crypt32.dll`) and `GEMINI_API_KEY=agy-byom-local` (when no key is set) to your user environment. The App, the IDE and `agy` then use the gateway when started from the Start menu, the taskbar or a new terminal; native models pass through to Google. Values you set yourself are kept. Like the Linux/macOS hook, they are only there while the gateway runs: the gateway writes them when it starts and removes them when it stops, so Antigravity opened while it is stopped works as if agy-byom were not installed. `agy-byom uninstall` removes the variables; `AGY_BYOM_NO_USER_ENV=1` before `agy-byom sync-antigravity` opts out.

**Self-updater** (SHA-256 verified; swaps the binary, refreshes the plugin, re-syncs Antigravity, restarts the service):

- **CLI:** `agy-byom update` with `--check`, `--yes`, `--force`, `--json`. `--repo owner/repo` overrides the source and prints a warning, because third-party binaries are not signed by the official project.
- **Studio:** **Advanced → Version & updates** → **Check now** / **Update now**. Studio always uses the official repository.
- **Settings:** `update.mode` (`notify` by default, or `off`) and `update.checkIntervalHours` (default `6`, range `1–168`); `AGY_BYOM_NO_UPDATE_CHECK=1` disables checks. Release builds refresh an installed plugin on `agy-byom serve` startup when the versions differ.

## Usage

1. **Open Antigravity.** If it is already running, **quit it completely and reopen it** so it picks up the gateway.
2. **Open BYOM Studio** from Antigravity's **Plugins**, or in a browser at `http://127.0.0.1:24180/studio` (loopback only).
3. **Connect your models** in the **Connect** tab:
   - **ChatGPT (Free, Plus, Pro):** **+ Add account** (or **Import `~/.codex`**) → **Fetch & add models**. Add several accounts for **automatic rotation**; **Usage** shows each account's live quota.
   - **Kiro:** **+ Sign in to Kiro** (Google, GitHub, AWS Builder ID or IAM Identity Center), reuse a `kiro-cli` / Kiro IDE sign-in, or paste a `ksk_…` key, then **Fetch models**. The card shows the plan and **live credit use**.
   - **Any API provider:** pick a preset (Anthropic, OpenAI, OpenRouter, DeepSeek, Gemini, Groq and [many more](#from-the-cli)), enter the API key (and the Base URL for a custom endpoint), then **Fetch models** and **Test** / **Test tools**.
   - **Local runtimes:** **Detect local** finds **Ollama, LM Studio, vLLM and llama.cpp** running on this machine.
4. **Save & Apply, then reload Antigravity.** Quit it completely and reopen it so the model picker loads your new models; reloading only the window is not enough.
5. **Pick a model and work.** Choose a `byom/...` model in the **model picker**, in **Orchestrator / Executor settings** or in **`/swarm`**. **Models** switches models on and off; **Usage** shows requests, cache hits, latency, tokens and quotas.

### From the CLI

```bash
agy-byom presets --json                               # current provider preset keys
agy-byom detect-local --add --sync --json            # find & add local runtimes
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync --json  # secrets via env, not shell history
agy-byom test-tools --provider openrouter --model anthropic/claude-sonnet-4.5 --json
agy-byom chatgpt login && agy-byom chatgpt models --add --sync
agy-byom doctor --json                               # health, sync state, live probes
agy-byom update --check --json                       # check GitHub Releases without installing
agy-byom update --yes --json                         # SHA-256 verified self-update + plugin refresh + restart
agy-byom export-config --format json --out config-export.json
agy-byom import-config --file config-export.json --mode merge --sync
```

Run `agy-byom presets --json` for the full list. It includes Anthropic, OpenAI, OpenRouter, AI/ML API, UnderSky, DeepSeek, Groq, Together, Fireworks, Gemini, Qwen/DashScope, Z.ai, Kimi, Kiro, Ollama, LM Studio, vLLM, llama.cpp, ChatGPT, NVIDIA, Mistral/Codestral, Cerebras, SambaNova, SiliconFlow, Novita, Hugging Face, xAI, MiniMax, OpenCode and Workers AI. Supply `--model` when a preset has no default, and `--account-id` for Workers AI.

## Optional outbound proxy

Set **BYOM Studio → Advanced → Outbound proxy**, or add `proxyUrl` under `server` in `config.json` (for example, `"proxyUrl": "http://proxy.example.net:8080"`). Supported schemes are `http://`, `https://`, `socks5://`, and `socks5h://`. Go treats both SOCKS schemes the same: the proxy resolves the destination hostname.

The setting covers the gateway's shared upstream client and `agy-byom chatgpt` commands. It does not configure separate clients such as the updater, or Antigravity's own network settings. A configured URL takes precedence over `HTTP_PROXY` and `HTTPS_PROXY`; leaving it blank falls back to Go's proxy environment settings. Loopback destinations always connect directly, and `NO_PROXY` can exclude additional destinations (including host-and-port rules and IP ranges).

**Save & Apply** updates the proxy without restarting. After a manual config edit, reload the gateway config or restart it. Proxy passwords are masked in Studio and the config API, but are stored in the local config when supplied. Redacted exports omit the entire proxy setting, and imports preserve the current local value.

## CLI commands

All commands take the `agy-byom` prefix:

| Command | Purpose |
|---|---|
| `serve` | Run the loopback gateway (`127.0.0.1:24180`) |
| `presets [--json]` | List available provider preset keys |
| `settings [--proxy-url url\|--clear-proxy] [--fallback-on-statuses list] [--hide\|--unhide provider/model] [--sync] [--json]` | Show or change the outbound proxy, extra fallback statuses and hidden models (`add-provider --hidden` hides new models) |
| `add-provider` / `detect-local [--add] [--sync]` | Add providers / scan local runtimes non-interactively (`--account-id` for Workers AI; `--reasoning on --efforts low,medium,high --default-effort high` for reasoning models without a preset) |
| `export-config` / `import-config` | Export redacted JSON/base64; import with merge or replace |
| `test-tools --provider <id>` | Verify function calling against Antigravity's tool format |
| `chatgpt <login\|status\|models\|use\|logout>` | Manage ChatGPT OAuth accounts, pool rotation, and models |
| `env [--shell sh\|bash\|zsh\|fish\|powershell] [--json]` | Print exports for plain `agy` (Bash: `eval "$(agy-byom env --shell bash)"`). Sets `GOOGLE_API_KEY` to a local placeholder; does not clear an existing `GEMINI_API_KEY`. Use a dedicated shell. |
| `agy [--model ...]` | Isolated `agy` CLI session routed through the gateway |
| `sync-antigravity [--remove] [--unlock-orchestrator] [--vscode]` | Apply or remove integration across App 2.0, IDE, and CLI |
| `status` / `doctor [--json] [--no-picker] [--fix]` / `verify [--json]` / `fix [--json]` / `check-update` | Live status, upstream probes, the agy model-picker check, the safe repairs, and update check |
| `update [--check] [--yes] [--force] [--repo owner/repo] [--json]` | SHA-256 verified self-update, plugin refresh, and service restart |
| `install` / `uninstall [--purge]` / `install-plugin` | Manage the service, integrations, and Studio plugin |
| `mcp` | Strictly read-only stdio MCP server (`byom_status`, `byom_stats`, `byom_routes`, `byom_models`) |

## Optional VS Code Antigravity extension support

The `google.google-antigravity` extension in Visual Studio Code (stable and Insiders) starts `~/.gemini/bin/agy --hub` and passes it the shell environment that VS Code resolves at startup. This **off-by-default** setting extends the env hook so that environment contains the gateway variables. Enable it (pick one):

- **CLI:** `agy-byom install --sync --vscode` or `agy-byom sync-antigravity --vscode` (`--vscode=false` disables).
- **Config:** `antigravity.vscodeExtension: true` in the config vault.

Quit VS Code completely (`Cmd+Q` / `Alt+F4`) and reopen it: VS Code resolves the shell environment only at startup, so Reload Window is not enough.

> [!WARNING]
> VS Code shares the resolved environment with its whole Extension Host, so other extensions can also read `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `GEMINI_API_KEY` (`agy-byom-local`) and `SSL_CERT_FILE`. Integrated terminals are still scrubbed, and other VS Code forks (Cursor, Windsurf) are never matched. The `agy` CLI has no flag or setting for these values, so the environment is the only way to reach it.

## Architecture

```mermaid
flowchart LR
    A["Antigravity App 2.0 / IDE / CLI"] -->|"Gemini wire"| B["agy-byom (127.0.0.1:24180)"]
    A -->|"CloudCode / AICode"| C["Catalog + Orchestrator & Executor Roles"]
    B --> D["Guardrails + Smart Router"]
    D --> E["Protocol Translator + ReplayCache\n(Anthropic / OpenAI Chat / Responses)"]
    E -->|"HTTPS + SSRF guard"| F["Your API Keys / Local LLMs / ChatGPT Pool"]
    C -.->|"Direct OAuth passthrough"| G["Native Google / Claude / GPT"]
    B --> H["BYOM Studio (Models · Usage · Connect · More · Advanced) + MCP"]
```

Technical details, security controls, and protocol invariants: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md).

## Build from source & contributing

Requires Go 1.26+.

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom

make sync-plugin        # compile Studio src/ -> ui.html and mirror plugin/ into internal/plugin/dist/ (excludes src/)
make check              # gofmt, Studio i18n check, plugin diff, go vet, JS + shell syntax
make cross              # cross-compile release binaries + SHA256SUMS.txt into dist/
```

To build and run your checkout, see **Run from source** under *Quickstart → 1. Install*. `make cross` runs `make sync-plugin` for you. After upgrading the binary, re-run `agy-byom install` (or `agy-byom sync-antigravity`) to regenerate the shell hook from the new code.

**Pull requests are welcome** — provider presets, protocol fixes, diagnostics, and UI improvements:

1. Fork the repository and branch from `main`.
2. Run `make sync-plugin && make check && go test -race -count=1 ./...` before opening the pull request.
3. Keep pull requests focused and include tests for protocol, auth, or sync changes.

For bug reports (GitHub, email, or via your AI agent), see [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md) and [LLM_GUIDE.md](LLM_GUIDE.md).

## Contributors

Thank you to everyone who contributed code, diagnostics and bug reports. The community keeps growing, and every contribution shows up here.

<a href="https://github.com/minhdevtry/agy-byom/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=minhdevtry/agy-byom" alt="agy-byom contributors" />
</a>

<sub>Avatar wall by [contrib.rocks](https://contrib.rocks); it lists people with commits. Reporters and reviewers are credited below.</sub>

Want to join them? Read [Build from source & contributing](#build-from-source--contributing); small fixes, docs and bug reports all count.

<details>
<summary><strong>Who did what</strong></summary>

- [MinhBienK2](https://github.com/MinhBienK2) — opt-in Orchestrator/Executor support ([PR #1](https://github.com/minhdevtry/agy-byom/pull/1))
- [Talya1412](https://github.com/Talya1412) — `antigravity.extraOrchestrators` ([PR #3](https://github.com/minhdevtry/agy-byom/pull/3)), extended `max`/`ultra` thinking efforts & 979-slot catalog support ([PR #13](https://github.com/minhdevtry/agy-byom/pull/13)), opt-in per-subagent mode routing & Studio controls ([PR #14](https://github.com/minhdevtry/agy-byom/pull/14)), expanded presets, paginated discovery, redacted transfer, pricing/context controls, `byom_models`, & Windows hardening ([PR #18](https://github.com/minhdevtry/agy-byom/pull/18)), verified self-updater, plugin rollback/priority, `Store.Reload`, partial pricing, & bilingual EN/VI Studio ([PR #27](https://github.com/minhdevtry/agy-byom/pull/27)), in-app confirm dialogs for BYOM Studio ([PR #28](https://github.com/minhdevtry/agy-byom/pull/28)), and OpenCode Go session headers & cross-OS CI fixes ([PR #32](https://github.com/minhdevtry/agy-byom/pull/32))
- [lorianlee98-spec](https://github.com/lorianlee98-spec) — cacheable GPT-6.2 Codex `developer` system-prompt prefix ([PR #17](https://github.com/minhdevtry/agy-byom/pull/17)), real per-model BYOM context windows in Antigravity ([PR #40](https://github.com/minhdevtry/agy-byom/pull/40)), and ChatGPT cache affinity & GPT-6.2+ Codex prefix ([PR #48](https://github.com/minhdevtry/agy-byom/pull/48))
- [monkira99](https://github.com/monkira99) — Kiro subscription provider, sign-in, credits, and browser `/studio` ([PR #6](https://github.com/minhdevtry/agy-byom/pull/6))
- [HuyVibeCode](https://github.com/HuyVibeCode) — CloudCode upstream catalog pinning diagnosis ([Issue #4](https://github.com/minhdevtry/agy-byom/issues/4))
- [DoNguyenHoangNhan](https://github.com/DoNguyenHoangNhan) — native Gemini routing, Google AI Studio preset, and picker diagnostics ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5))
- [Svarkovsky](https://github.com/Svarkovsky) — `voice-rap` gRPC TLS diagnostics and test matrix ([Issue #7](https://github.com/minhdevtry/agy-byom/issues/7))
- [dangtai111325](https://github.com/dangtai111325) — DeepSeek Executor Anthropic Messages HTTP 400 diagnosis ([Issue #15](https://github.com/minhdevtry/agy-byom/issues/15))
- [alcantaraw](https://github.com/alcantaraw) — opt-in OpenAI-compatible `reasoning_content` Preserve Thinking proposal ([Issue #16](https://github.com/minhdevtry/agy-byom/issues/16)), and hidden models, configurable fallback statuses & fallback-storm guards ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37))
- [Bascter-Main](https://github.com/Bascter-Main) — configurable outbound proxy `server.proxyUrl` ([PR #30](https://github.com/minhdevtry/agy-byom/pull/30))
- [Dev-priyaa](https://github.com/Dev-priyaa) — Windows PowerShell 5.1 `get.ps1` and CRLF launcher fixes ([PR #35](https://github.com/minhdevtry/agy-byom/pull/35))
- [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI) — AI/ML API provider preset ([PR #33](https://github.com/minhdevtry/agy-byom/pull/33))
- [underskyapp](https://github.com/underskyapp) — UnderSky provider preset ([PR #65](https://github.com/minhdevtry/agy-byom/pull/65))
- [ThucVan](https://github.com/ThucVan) — CloudCode `429` fallback to the secondary host ([PR #39](https://github.com/minhdevtry/agy-byom/pull/39))
- [GoodlPlus](https://github.com/GoodlPlus) — Gemini tool-call signatures over Chat Completions ([PR #41](https://github.com/minhdevtry/agy-byom/pull/41))
- [G0-0000](https://github.com/G0-0000) — `add-provider` reasoning/effort flags ([PR #43](https://github.com/minhdevtry/agy-byom/pull/43)), label-keyed `customModels` for agy 1.5.30+ ([PR #49](https://github.com/minhdevtry/agy-byom/pull/49)) and extended OpenAI thinking efforts ([PR #44](https://github.com/minhdevtry/agy-byom/pull/44))
- [merterenturkucu](https://github.com/merterenturkucu) — brand and provider icons in the model picker ([PR #81](https://github.com/minhdevtry/agy-byom/pull/81)); ChatGPT OAuth Fast mode ([PR #92](https://github.com/minhdevtry/agy-byom/pull/92))
- [tutamdev](https://github.com/tutamdev) — Windows first-model fix and testing ([PR #93](https://github.com/minhdevtry/agy-byom/pull/93))
- [enderzcx](https://github.com/enderzcx) — streaming oversized Cloud Code bodies ([PR #104](https://github.com/minhdevtry/agy-byom/pull/104))
- [niyyistorm](https://github.com/niyyistorm) — "Off" thinking level ([PR #107](https://github.com/minhdevtry/agy-byom/pull/107))
- [SUGirlBae](https://github.com/SUGirlBae) — native Gemini dialect ([PR #118](https://github.com/minhdevtry/agy-byom/pull/118))
- [aabbfa](https://github.com/aabbfa) — API-key gateway tests ([PR #103](https://github.com/minhdevtry/agy-byom/pull/103))
- [kang49](https://github.com/kang49) — Windows CA bundle confirmation ([PR #111](https://github.com/minhdevtry/agy-byom/pull/111))
- [null000000000](https://github.com/null000000000) — Windows CA bundle diagnosis ([PR #98](https://github.com/minhdevtry/agy-byom/pull/98))
- [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) — `HTTP_PROXY` upstream transport proposal and regression test ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38))
- [khoalx18](https://github.com/khoalx18) — OpenCode Go `MissingSessionID` diagnosis ([Issue #31](https://github.com/minhdevtry/agy-byom/issues/31))
- [NVUAcademy](https://github.com/NVUAcademy) — Windows PowerShell 5.1 installer diagnosis ([Issue #34](https://github.com/minhdevtry/agy-byom/issues/34))
- [truongtv22](https://github.com/truongtv22) — opt-in VS Code Antigravity extension routing ([PR #53](https://github.com/minhdevtry/agy-byom/pull/53))
- [jinfeng0109](https://github.com/jinfeng0109) — `/fork` BYOM model-picker regression report ([#52](https://github.com/minhdevtry/agy-byom/issues/52))

</details>

## Author, contact & license

- **Author & maintainer:** [minhdevtry](https://github.com/minhdevtry) (`https://github.com/minhdevtry`) · Facebook: [facebook.com/minhdevtry](https://facebook.com/minhdevtry)
- **Bug reports without GitHub:** email `minhdevtry+bug@gmail.com` — see [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md)
- **Distribution:** prebuilt Linux, macOS, and Windows binaries on [GitHub Releases](https://github.com/minhdevtry/agy-byom/releases) with `SHA256SUMS.txt`; free to use, modify, package, and redistribute under the MIT License (retain the original copyright notice and license file).
- **License:** [MIT](LICENSE)
