# Changelog

All notable changes to **agy-byom** are documented here. Format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/); versions follow
[SemVer](https://semver.org/).

## [Unreleased]

### Added
- **Termux (Android)**: an `android-arm64` release binary, picked by `get.sh` and the npm installer. In Termux agy-byom reads DNS servers and CA certificates from `$PREFIX`, and `install` skips the background service instead of failing on a missing `systemctl`. See [docs/TERMUX.md](docs/TERMUX.md) ([#126](https://github.com/minhdevtry/agy-byom/issues/126)).

## [1.6.0] - 2026-12-29

### Added
- **Native Gemini provider dialect** (`gemini-native`, `x-goog-api-key` auth), the `gemini-level` thinking mode and per-model `stopSequences` ([#118](https://github.com/minhdevtry/agy-byom/pull/118)). Thanks [@SUGirlBae](https://github.com/SUGirlBae).
  - Requests and responses keep fields the gateway does not model (Google Search, code execution, response schemas, grounding metadata), and tool JSON Schema is sent as `parametersJsonSchema`.
  - Gemini 2.5 models get `thinkingBudget`, newer models a `thinkingLevel` they support; thinking tokens count as output tokens.
  - Inline audio covers the documented Gemini types, including M4A, AAC and FLAC.
  - `snake_case` requests are accepted, and fields the Gemini API rejects (`requestType`, `userAgent`, more than 5 stop sequences) are dropped.
  - Model discovery lists only `generateContent` models and takes reasoning support from the listing. Models added by hand get it from their ID.
- **Fallback pools** (`routing.fallbackPools`) that fail over only among their own models; BYOM Studio keeps them up to date when providers or models are renamed or removed ([#87](https://github.com/minhdevtry/agy-byom/issues/87), [#88](https://github.com/minhdevtry/agy-byom/pull/88)). Thanks [@alcantaraw](https://github.com/alcantaraw).
- **"Off" thinking level** in the model picker for models that declare it ([#107](https://github.com/minhdevtry/agy-byom/pull/107)). Thanks [@niyyistorm](https://github.com/niyyistorm).
- **Inline audio and sound-bearing MP4** on dialects that can send them ([#119](https://github.com/minhdevtry/agy-byom/pull/119)). Thanks [@merterenturkucu](https://github.com/merterenturkucu).
- **Windows: supervised autostart.** The gateway starts from `HKCU\...\Run` as `serve --supervise`, restarts after a crash and logs to `%APPDATA%\agy-byom\logs\gateway.log` ([#113](https://github.com/minhdevtry/agy-byom/pull/113), [#101](https://github.com/minhdevtry/agy-byom/issues/101)). Thanks [@alcantaraw](https://github.com/alcantaraw).

### Changed
- **Windows no longer uses PowerShell or VBScript.** `get.cmd` and `install.cmd` replace `get.ps1` and `install.ps1`; the old `.ps1` URLs stop working. Updating from 1.5.13 or earlier with Studio Update, `agy-byom update` or `install` moves the autostart from the Startup `agy-byom.vbs` to the `Run` key ([#113](https://github.com/minhdevtry/agy-byom/pull/113)).

### Fixed
- **Windows: voice dictation behind TLS inspection.** The gateway exports the Windows root certificates and sets `SSL_CERT_FILE` ([#97](https://github.com/minhdevtry/agy-byom/issues/97)). Thanks [@null000000000](https://github.com/null000000000) and [@kang49](https://github.com/kang49).
- **Windows: install and restart** wait for the gateway to answer, so the user environment variables are no longer removed by a startup race; `fix` repairs them when missing ([#114](https://github.com/minhdevtry/agy-byom/pull/114)).
- **Windows: a second `agy-byom serve`** (another port or config folder, or with `AGY_BYOM_NO_USER_ENV=1`) no longer repoints or removes the running gateway's variables in `HKCU\Environment`.
- **Large Cloud Code requests** are forwarded whole instead of being truncated, with synthetic thought signatures removed ([#104](https://github.com/minhdevtry/agy-byom/pull/104)). Thanks [@enderzcx](https://github.com/enderzcx).

### Upgrade notes
- **Downgrading:** 1.5.x cannot open a configuration that contains a `gemini-native` provider. Change or remove it first ([FAQ](docs/FAQ.md#going-back-to-an-older-version-after-adding-a-gemini-native-provider)). 1.5.x also drops `fallbackPools` when it saves the config. On Windows, run `agy-byom uninstall` with 1.6.0 before installing 1.5.x, because 1.5.x does not know `serve --supervise`.

## [1.5.13] - 2026-12-21

### Added
- **Swarm-native BYOM Studio UI.** Open matte canvas for Models, uppercase group headers, monochrome switches, quick model/tier filters (`All / Enabled / Fast / Off` and `Priority / Default`), `Undo` button on toggle toasts, click-to-expand inline **Activity Inspector**, quiet bottom sync status footer, and `/` / `Esc` search shortcuts.
- **Windows PE `VERSIONINFO` metadata.** `windows/amd64` release builds now embed resource version metadata (`FileDescription: agy-byom antigravity plugin`, `ProductName: agy-byom`, stamped from `internal/version/version.go`).
- **UnderSky & ChatGPT model metadata discovery.** Enriches UnderSky `/v1/models` with same-origin public `/api/v1/endpoints` specs (`contextWindow`, `maxOutput`, `reasoning`, `tools`, `vision`) without sending API keys, parses `prompt_per_1m` / `completion_per_1m` / `cache_hit_per_1m` pricing keys, updates the default `gemini-4-neon` preset limits to `1048576` / `65536`, parses `tools` from `supported_parameters`, and parses `max_output_tokens` / `max_tokens` for ChatGPT/Codex models.

### Fixed
- **Subagent identity detection with `"You are Antigravity"` header.** Explicit subagent identities and structural markers (`browser`, `image-generator`, `research`, `run-workflow`, `boost`, `teamwork`, and `teamwork` + `<subagent_reminder>` ahead of `self`) still route when Antigravity's base header is present, while keeping prose false-positive guards intact.
- **`kiro-cli` token refresh write-back ([#96](https://github.com/minhdevtry/agy-byom/issues/96)).** `saveKiro` now runs `SELECT key, value FROM auth_kv ...` so `kiroSQLiteQuery`'s two-column `0x1f` parser preserves the row instead of reporting `"sign-in row no longer exists"`.
- **Windows symlink path walk during uninstall purge.** Fixed `rejectSymlinkedPath` in `cmd/agy-byom/uninstall.go` to include the root separator after the drive volume (`C:\`).
- **Cross-platform CI tests.** Fixed macOS and Windows test portability in `uninstall_test.go`, `removesync_errors_test.go`, `syncstatus_test.go`, and `doctor_configpath_test.go`.

### Documentation & Community
- Added `CODE_OF_CONDUCT.md`, `CONTRIBUTING.md`, `SECURITY.md`, `SUPPORT.md`, `.github/PULL_REQUEST_TEMPLATE.md`, `.github/ISSUE_TEMPLATE/feature_request.md`, and `.github/ISSUE_TEMPLATE/config.yml`.
- Launched the GitHub Pages homepage (`https://minhdevtry.github.io/agy-byom/`) with one-command install tabs and refreshed, redacted Studio screenshots across READMEs.

## [1.5.12] - 2026-12-21

### Added
- **Service tiers in Studio Activity.** Compare the requested tier with the tier reported by the upstream response. A missing result is `Unknown`, not proof of priority processing.
- **Opt-in Fast switch for ChatGPT OAuth GPT models.** Adds a `Fast` toggle on the Models tab for ChatGPT OAuth providers with `gpt-*` models, sending `service_tier: "priority"` on Responses calls (including provider/tool probes) and displaying the upstream-returned `service_tier` in probe results when available. Off by default; priority processing may consume more quota and depends on upstream availability. Thanks [@merterenturkucu](https://github.com/merterenturkucu) ([#92](https://github.com/minhdevtry/agy-byom/pull/92)).
- **`agy-byom env` helper for plain `agy` CLI sessions.** Prints shell exports (`--shell sh|fish|powershell`, or `--json`) with `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL`, `GOOGLE_API_KEY='agy-byom-local'` (and `SSL_CERT_FILE` when a CA bundle exists), deliberately omitting `GEMINI_API_KEY` so native Orchestrator flows are unaffected ([#62](https://github.com/minhdevtry/agy-byom/issues/62)).

### Fixed
- **Safer settings and diagnostics.** Preserve IDE JSONC comments and user overrides, avoid overwriting malformed settings, and distinguish unconfirmed picker checks from failures. Improve Linux restart handling and service configuration, and make diagnostic JSON output consistent.
- **Windows: models added in BYOM Studio no longer stay hidden until Antigravity is quit and reopened.** The gateway variables were written to the user environment only once a BYOM model existed, and taken out again when every model was turned off. On Windows the running gateway now writes them whether or not a model exists yet, so before the first model Antigravity's native requests pass through unchanged and models added afterwards appear once the picker is refreshed. They still exist only while the gateway runs, and `agy-byom uninstall` and `AGY_BYOM_NO_USER_ENV=1` still remove them. Thanks [@tutamdev](https://github.com/tutamdev) ([#93](https://github.com/minhdevtry/agy-byom/pull/93)).
- **Tests no longer touch the real Windows user environment.** A test binary now reads an empty user environment and its writes go nowhere so `go test` on Windows cannot alter an installed gateway's `HKCU\Environment` variables. Thanks [@tutamdev](https://github.com/tutamdev) ([#93](https://github.com/minhdevtry/agy-byom/pull/93)).
- **`get.ps1` fails clearly on Windows ARM64.** No prebuilt `windows-arm64` release asset is published yet, so `get.ps1` now reports that cleanly (matching the npm installer) instead of failing with a download 404.

### Documentation
- Restored the standard MIT warranty disclaimer without changing the copyright notice. The npm installer now includes the license. See the [Privacy policy](PRIVACY.md) and [Code signing policy](docs/CODE_SIGNING.md).
- **Clarified Windows Smart App Control vs PowerShell script blocks** ([#94](https://github.com/minhdevtry/agy-byom/issues/94), [#95](https://github.com/minhdevtry/agy-byom/issues/95)): `npx` avoids `irm | iex` / `.ps1` script blocks, but launches the same unsigned `agy-byom.exe`; release binaries are not yet Authenticode-signed.

## [1.5.11] - 2026-12-18

### Added
- **Brand and provider icons in the Antigravity model picker.** BYOM entries now carry an `iconDetails` entry with an inline SVG data URI, so the picker can show a model or provider logo instead of a generic mark. The icons are embedded in the binary: no external request, no network call, no patching of Antigravity files. Thanks [@merterenturkucu](https://github.com/merterenturkucu) ([#81](https://github.com/minhdevtry/agy-byom/pull/81)). The upstream license notice ships with the plugin (`plugin/THIRD_PARTY_NOTICES.md`).

### Fixed
- **Extended OpenAI thinking efforts are forwarded when the model declares them.** `xhigh`, `max` and `ultra` reach OpenAI-compatible upstreams when the model lists those levels in `thinking.efforts`; models that do not declare them keep the previous `high` fallback, and unknown values still fall back to `high`. Thanks [@G0-0000](https://github.com/G0-0000) ([#44](https://github.com/minhdevtry/agy-byom/pull/44)).
- **`verify` names the gateway environment when a plain `agy` never reached the gateway.** The hint now names `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL` and `AICODE_ENDPOINT_URL`, and mentions `GOOGLE_API_KEY="agy-byom-local"` next to the recommended `agy-byom agy` launch, so a plain `agy` in an ordinary shell has an actionable next step ([#62](https://github.com/minhdevtry/agy-byom/issues/62)).

### Documentation
- **Windows installation leads with npm/npx.** The one-command install is `npx -y agy-byom@latest install`; the PowerShell script stays available as the fallback for machines without Node.js, and users whose antivirus blocks `irm | iex` or `.ps1` files are pointed to the npx command instead of to any way around their security software.

## [1.5.10] - 2026-12-17

### Added
- **UnderSky provider preset** (`--preset undersky`, and in BYOM Studio's Add API provider list): OpenAI-compatible gateway at `https://api.undersky.ai/v1` with bearer auth and `gemini-4-neon` as the default model; Fetch models works with any key. Thanks [@underskyapp](https://github.com/underskyapp) ([#65](https://github.com/minhdevtry/agy-byom/pull/65)).

### Changed
- **Windows: Antigravity uses the gateway when started normally.** `agy-byom install` / `sync-antigravity` now write `CLOUD_CODE_URL`, `GOOGLE_GEMINI_BASE_URL`, `AICODE_ENDPOINT_URL` and, when no API key is set, `GEMINI_API_KEY=agy-byom-local` to the user environment, so the Desktop App, the Antigravity IDE and `agy` started from the Start menu, the taskbar or a new terminal show the BYOM models with no shortcut. Native models pass through to Google. Values you set yourself are kept, `agy-byom uninstall` removes the variables, and `AGY_BYOM_NO_USER_ENV=1` opts out. Like the Linux/macOS hook, the variables are there only while the gateway runs: `agy-byom serve` writes them when it starts and removes them on a clean stop, so Antigravity opened while the gateway is stopped works as if agy-byom were not installed. `verify` shows whether the user environment is set.

### Fixed
- **Newer ChatGPT models such as GPT-6.3 Astra were missing for ChatGPT-subscription providers** ([#63](https://github.com/minhdevtry/agy-byom/issues/63)). The ChatGPT Codex backend only offers newer models to newer Codex CLI versions, and agy-byom announced a fixed old one (`0.167.1`). The gateway now announces the newest version it knows: the built-in one (now `0.177.3`), the version of a Codex CLI installed on the machine (`~/.codex`), or the latest release on npm/GitHub, checked in the background every 6 hours through `server.proxyUrl` and skipped with `AGY_BYOM_NO_UPDATE_CHECK=1`. `AGY_BYOM_CODEX_VERSION=X.Y.Z` pins it. Thanks [@nqd2](https://github.com/nqd2) ([#67](https://github.com/minhdevtry/agy-byom/pull/67)).
- **Windows with Antigravity IDE 2.10** ([#84](https://github.com/minhdevtry/agy-byom/issues/84), [#85](https://github.com/minhdevtry/agy-byom/issues/85)):
  - `npx agy-byom install` no longer aborts with `EPERM ... agy-byom.exe.old` when the previous binary is still running; the leftover file is removed by a later install.
  - `launch-antigravity.cmd` and `agy-byom restart-antigravity` now find `Antigravity IDE.exe` (`%LOCALAPPDATA%\Programs\Antigravity IDE`), not only the Desktop App's `Antigravity.exe`.
  - Restarting the gateway service stops only `agy-byom serve`, not the `agy-byom mcp` processes the open IDE is using.
  - `verify`, `doctor` and `restart-antigravity` no longer report the App as OK because the IDE window (`google-api-nodejs-client`) fetched the model list: the picker is filled by the IDE's agent hub, which only uses the gateway when the IDE was started with the gateway environment. They now say so and point to the launcher.
  - `verify` and `agy-byom agy` find `agy` in `~/.gemini/bin` (where the IDE installs it) when it is not on PATH.

## [1.5.9] - 2026-12-15

### Fixed
- **The npm installer could hang at "Waiting for it to ask the gateway for models..." and leave Antigravity closed.** `restart-antigravity` reopened the App while helper processes of the old copy were still closing; Electron allows one copy, so the new one handed over to the closing one and exited at once. It now waits until every Antigravity process (helpers included) is gone, writes the reopened App's output to `antigravity-relaunch.log` next to the vault, reaps the child (no zombie), and when the App exits within 5 seconds it tries once more, then stops with "open it yourself" and the log path instead of waiting 90 seconds.

## [1.5.8] - 2026-12-15

### Added
- **Simplified Chinese (简体中文)**: BYOM Studio has a third language next to EN and VI (`中文` in the header switch; any unknown stored value falls back to English), and the README and FAQ have Chinese editions (`README.zh-CN.md`, `docs/FAQ.zh-CN.md`). The Studio build now checks every locale against `en.json` for missing keys and placeholder mismatches.
- **`agy-byom restart-antigravity [--yes]`**: quits a running Antigravity App or IDE normally (SIGTERM, `osascript` quit, or `taskkill` without `/F`; nothing is force-killed), clears leftover App language servers, reopens it with the gateway environment, and waits until the App's catalog request reaches the gateway before reporting success. It asks first in a terminal; no answer (closed stdin) counts as no. It refuses to run from a terminal inside Antigravity, since quitting would kill itself. Tested with fakes and live on Linux; the macOS and Windows paths are cross-compiled and parser-tested only.
- **The npm installer now finishes the job**: after install it adds the install directory to your PATH (shell startup files on Linux/macOS, the user PATH on Windows; `AGY_BYOM_NO_MODIFY_PATH=1` opts out), reloads Antigravity with `restart-antigravity --yes` (`--no-restart` skips), and prints the next steps (add a provider, `agy-byom agy` for plain `agy`, `verify`, `fix`, `report`).

### Documentation
- **README (EN/VI) restructured for discovery**: a keyword-led title and opening line, the one-command install right at the top for every OS, a refreshed strengths table, a short "Common questions" section for the things people search for (custom models, OpenRouter/DeepSeek/Ollama, ChatGPT subscription, missing picker models), npm and contributors badges, and a contributor avatar wall. Repository description and homepage updated to match.

## [1.5.7] - 2026-12-15

### Added
- **`agy-byom fix` (also `doctor --fix`)**: checks and repairs what is safe to repair, re-checking each step: restarts a gateway that is down (reinstalling the service if needed), applies pending Antigravity sync (including a missing desktop hook), refreshes an outdated or missing BYOM Studio plugin (release builds only), tightens a vault that other users can read to `0600`, and removes `routing.fallbackOrder` entries that name no configured model (the vault is backed up to `config.json.bak-fix-<time>` first). A dangling single-value routing reference (default, background or multimodal model, tier map) is reported, never rewritten, because that could change which model answers. Exits non-zero when something is left unresolved.
- **`agy-byom report`**: writes a redacted Markdown report under `reports/` next to the vault and prints a pre-filled GitHub issue link and a `mailto:` link. Nothing is sent automatically. Provider names, URLs, model IDs, keys, tokens, e-mail addresses and the home directory are left out. `fix` and `verify` point to it when something cannot be fixed.
- The npm installer now also runs `fix` after installing, so one command installs, enables and repairs.
- **npm installer package** (`packages/npm/agy-byom`, published as `agy-byom` on npm): `npx -y agy-byom@latest install` downloads the release binary for the platform, verifies its SHA-256 against `SHA256SUMS.txt` (fails closed, like `get.sh`/`get.ps1`), installs it to the same directory the scripts use, then runs `install --sync`, `install-plugin` and `doctor`. It has no dependencies and no install scripts, downloads next to the destination instead of the temp directory, and swaps a running `agy-byom.exe` aside on Windows (stopping the process only if the rename fails). `--binary-only` stops after the verified download. Other commands run the installed binary. Tested on Linux, macOS and Windows in CI.

## [1.5.6] - 2026-12-15

### Added
- **`agy-byom verify` and a picker check in `doctor`**: runs `agy models` (read-only, no tokens) once with the gateway environment and once with the caller's own environment, then compares the listed `byom/...` entries with the enabled, non-hidden models. It reports which side is broken and the next step: gateway or sync problem (`sync-antigravity`), or a plain `agy` that never received the gateway environment (`agy-byom agy`). `verify` exits non-zero when agy cannot list the models even through the gateway environment; `doctor` shows the same lines but its exit status is unchanged (`doctor --no-picker` skips it, `doctor --json` gains a `picker` object). For the desktop App and IDE the picker itself cannot be read from outside, so `verify` checks the chain that fills it: whether the running `language_server` has the gateway URL in its environment (Linux), and whether it asked the gateway for the model catalog, with Google's status and the number of BYOM entries added. To support this the gateway keeps an in-memory record per client (User-Agent, time, status, count; no prompts or credentials), served at `GET /api/v1/catalog/fetches`. Requests from the `agy` CLI are not counted as proof for the App. On macOS and Windows the process environment is not inspected; only the gateway record is used.

### Fixed
- **A `null` `settings.json` no longer panics sync** ([PR #60](https://github.com/minhdevtry/agy-byom/pull/60)): a settings file whose content is the JSON literal `null` decoded to a nil map and made `sync-antigravity` panic when adding `customModelsConfig` (and returned an unwritable map for IDE settings). Both are now treated as an empty document.

### Documentation
- **Quickstart, Prerequisites and Verify at the top of the README (EN/VI)** and a new FAQ (`docs/FAQ.md`, `docs/FAQ.vi.md`) covering the repeated problems: models missing from the picker (App/IDE, plain `agy` CLI, `/fork`, missing ChatGPT models), `api key is required for Google AI backend`, HTTP 400/401/403 and fallback surprises, proxies, installer and update-check errors.
- Architecture notes for the Fallback Policy, Hidden Models, the Outbound Proxy, the `agy` 1.5.30 `customModels` shape and the `agy-byom agy` launch environment; new glossary terms (Hidden Model, Fallback Policy, Payload Error, Fallback Storm, Outbound Proxy, Env Hook); and ADR 0003 recording why payload-error fallbacks are capped at two attempts.

Thanks to [G0-0000](https://github.com/G0-0000) ([#62](https://github.com/minhdevtry/agy-byom/issues/62)) and [fireboykm00](https://github.com/fireboykm00) ([#63](https://github.com/minhdevtry/agy-byom/issues/63)), whose reports shaped the new FAQ entries.

## [1.5.5] - 2026-12-14

### Fixed
- **`agy-byom agy` now lists BYOM models** ([PR #58](https://github.com/minhdevtry/agy-byom/pull/58)): the launcher set only `GOOGLE_GEMINI_BASE_URL`/`GEMINI_API_BASE_URL`/`GEMINI_API_KEY`, but `agy` 1.5.30 discovers the BYOM catalog from `CLOUD_CODE_URL`, so `/model` (and `agy models`) under `agy-byom agy` showed no BYOM models. It now exports the full gateway env (`CLOUD_CODE_URL`, `AICODE_ENDPOINT_URL` and `SSL_CERT_FILE`), mirroring the desktop env hook.

## [1.5.4] - 2026-12-14

### Added
- **Opt-in VS Code Antigravity extension routing** ([PR #53](https://github.com/minhdevtry/agy-byom/pull/53) by [truongtv22](https://github.com/truongtv22)): `antigravity.vscodeExtension` (and `--vscode` on `install`/`sync-antigravity`, off by default) extends the desktop env hook to Visual Studio Code stable and Insiders, so the `google.google-antigravity` extension's `agy --hub` reaches the gateway. Integrated terminals are still scrubbed; Cursor/Windsurf never match. VS Code shares the env with its whole Extension Host, so it stays off by default with a README warning (the variables are all loopback plus the `agy-byom-local` placeholder key).

### Fixed
- **Label-keyed `customModels` for agy 1.5.30+** ([PR #49](https://github.com/minhdevtry/agy-byom/pull/49) by [G0-0000](https://github.com/G0-0000)): `agy` CLI 1.5.30 changed `customModelsConfig.customModels` from an array to a label-keyed object and rejects the legacy array at TUI startup (silently dropped in headless `-p`). `sync-antigravity` now probes the installed `agy` and writes the matching shape, migrating existing entries in either direction and preserving foreign ones.
- **ChatGPT subscription cache affinity & GPT-6.2+ Codex prefix** ([PR #48](https://github.com/minhdevtry/agy-byom/pull/48) by [lorianlee98-spec](https://github.com/lorianlee98-spec)): send the `session-id` header on cache-enabled ChatGPT requests (hashed from the prompt-cache key and hashed session scope, never a raw ID or path) so repeat turns reuse the cached prefix, and apply the leading cacheable `developer` prefix to every GPT >= 6.2 by numeric generation instead of two hardcoded IDs. Subscription unary calls now stream like Codex, the endpoint is centralized, and cache read/write token accounting is disjoint.

### Contributors
Thanks to [truongtv22](https://github.com/truongtv22), [G0-0000](https://github.com/G0-0000) and [lorianlee98-spec](https://github.com/lorianlee98-spec), and to [jinfeng0109](https://github.com/jinfeng0109) for the `/fork` model-picker report ([#51](https://github.com/minhdevtry/agy-byom/issues/51), [#52](https://github.com/minhdevtry/agy-byom/issues/52)).

## [1.5.3] - 2026-12-12

### Added
- **Real context windows for BYOM models in Antigravity** ([PR #40](https://github.com/minhdevtry/agy-byom/pull/40) by [lorianlee98-spec](https://github.com/lorianlee98-spec)): each BYOM catalog entry now carries a `CASCADE_USE_EXPERIMENT_CHECKPOINTER` experiment whose `max_token_limit` matches the model's `contextWindow`, cloned from the live native template when one exists. Antigravity no longer caps BYOM conversations at its 256K default; verified live with a 1M-context model past 370K prompt tokens.
- **Configurable outbound proxy** ([PR #30](https://github.com/minhdevtry/agy-byom/pull/30) by [Bascter-Main](https://github.com/Bascter-Main)): `server.proxyUrl` (`http`, `https`, `socks5`, `socks5h`) for upstream requests, with loopback bypass, `NO_PROXY`, `HTTP_PROXY`/`HTTPS_PROXY` fallback when unset, masked credentials, hot reload and a Studio field. Regression test for the environment fallback co-authored with [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38)).
- **Hidden models and configurable fallback statuses** ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37) by [alcantaraw](https://github.com/alcantaraw), [#36](https://github.com/minhdevtry/agy-byom/issues/36)): `ModelConfig.hidden` keeps a model routable (fallback order, tier map, subagent routes) while omitting it from the Antigravity catalog; `routing.fallbackOnStatuses` extends the default `408`/`429` fallback triggers with `4xx`/`5xx`/exact codes/`any`. BYOM Studio shows a `Hidden` badge and toggle.
- **AI/ML API provider preset** ([PR #33](https://github.com/minhdevtry/agy-byom/pull/33) by [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI)): `aimlapi` (`https://api.aimlapi.com/v1`) in the CLI, Studio and docs. OpenAI stays the first option in Studio.
- **Reasoning flags for `add-provider`** ([PR #43](https://github.com/minhdevtry/agy-byom/pull/43) by [G0-0000](https://github.com/G0-0000)): `--reasoning auto|on|off`, `--efforts`, `--default-effort` and `--thinking-mode` for reasoning models on custom endpoints, with validation that keeps the default effort on the effort ladder.
- **`agy-byom settings`**: CLI parity for the Studio-only settings: `--proxy-url`/`--clear-proxy`, `--fallback-on-statuses`/`--clear-fallback-on-statuses`, repeatable `--hide`/`--unhide provider/model`, plus `add-provider --hidden`.
- **Project logo** in the README, the BYOM Studio header and Antigravity's Customizations → Plugins list (`plugin.json` `logo`).

### Fixed
- **OpenCode Go session headers** ([PR #32](https://github.com/minhdevtry/agy-byom/pull/32) by [Talya1412](https://github.com/Talya1412), [#31](https://github.com/minhdevtry/agy-byom/issues/31)): send separate OpenCode Go session IDs for conversations and Studio probes, keep them stable across chat retries, and do not forward them outside OpenCode Go. The same PR fixed the CI plugin-sync comparison and made updater tests portable across macOS and Windows.
- **Windows PowerShell 5.1 installer** ([PR #35](https://github.com/minhdevtry/agy-byom/pull/35) by [Dev-priyaa](https://github.com/Dev-priyaa), [#34](https://github.com/minhdevtry/agy-byom/issues/34)): `get.ps1` decodes `SHA256SUMS.txt` returned as `byte[]`, strips a UTF-8 BOM and splits on `\r?\n`; `launch-antigravity.cmd` is written as pure ASCII with CRLF line endings.
- **CloudCode 429 fallback** ([PR #39](https://github.com/minhdevtry/agy-byom/pull/39) by [ThucVan](https://github.com/ThucVan)): a `429` from the daily CloudCode host now falls back to the production host, like auth, not-found and `5xx` responses.
- **Gemini tool-call signatures over Chat Completions** ([PR #41](https://github.com/minhdevtry/agy-byom/pull/41) by [GoodlPlus](https://github.com/GoodlPlus)): Gemini behind any OpenAI-compatible gateway gets its own `extra_content.google.thought_signature` back on the next turn (recognized by model name or learned per endpoint), Google's own endpoint keeps the skip-validation sentinel for unsigned calls, and an unknown `extra_content` shape no longer breaks tool-call decoding.
- **Fallback storms and error hygiene** ([PR #37](https://github.com/minhdevtry/agy-byom/pull/37) by [alcantaraw](https://github.com/alcantaraw) + follow-up hardening): canceled clients and payload-level rejections no longer walk the whole fallback chain; upstream errors are classified and stored as normalized labels in `metrics.json`/`errors.jsonl` instead of raw upstream text; client cancellation consistently reports `499` on OpenAI, Responses, Kiro and pre-canceled requests; `import-config --mode merge` keeps `fallbackOnStatuses`; telemetry recording is nil-safe.
- **Kiro honors `server.proxyUrl`**: Kiro sign-in, token refresh and usage calls now use the gateway's outbound transport instead of a private client that only saw `HTTP_PROXY`.
- **Protocol sibling parity**: Anthropic and Responses translators synthesize deterministic IDs for empty upstream tool-call IDs and demote duplicate tool results the same way the OpenAI translator does.

### Contributors
Thanks to [Bascter-Main](https://github.com/Bascter-Main), [Talya1412](https://github.com/Talya1412), [Dev-priyaa](https://github.com/Dev-priyaa), [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN), [Lookoff-AIMLAPI](https://github.com/Lookoff-AIMLAPI), [alcantaraw](https://github.com/alcantaraw), [ThucVan](https://github.com/ThucVan), [lorianlee98-spec](https://github.com/lorianlee98-spec), [GoodlPlus](https://github.com/GoodlPlus) and [G0-0000](https://github.com/G0-0000).

## [1.5.2] - 2026-12-09

### Added
- **In-app confirm modal for BYOM Studio** ([PR #28](https://github.com/minhdevtry/agy-byom/pull/28) by [Talya1412](https://github.com/Talya1412) + follow-up hardening): Replaced webview-blocked `window.confirm` across model/provider/account deletes, redacted config import, and update apply with accessible `#confirm-backdrop` (`confirmAction`), `isConfirmOpen()` poll guards, target ID re-lookup after confirmation, `inert`/focus-trap accessibility, and `pointerdown` backdrop drag protection.
- **Safe verified self-updater & release plugin auto-sync** (contributed via [PR #27](https://github.com/minhdevtry/agy-byom/pull/27) by [Talya1412](https://github.com/Talya1412), hardened for Mức 1 security & Windows):
  - Added `agy-byom update` (`--check`, `--yes`/`-y`, `--force`, `--repo owner/repo` with custom-repo security warning, `--json`), compile-time official repo default (`minhdevtry/agy-byom` via `UPDATE_REPO`), fail-closed `SHA256SUMS.txt` single-pass streaming verification, detached `_finish-update` helper (`install-plugin --if-installed`, `sync-antigravity` with `--config` forwarding, and `antigravity.RestartService()`), and release startup plugin auto-sync (`syncInstalledPluginOnStartup`).
  - Added loopback admin endpoints `GET /api/v1/update/status` and `POST /api/v1/update/apply` (rejecting HTTP `repository`/`repo` overrides with 400 and concurrent applies with 409; flushing 200 OK before Unix restart and reporting accurate `restartScheduled`), `update.mode: notify | off` + `checkIntervalHours`, and the compact `Version & updates` card in BYOM Studio.
- **Modular bilingual BYOM Studio (EN/VI, English default)** (contributed via [PR #27](https://github.com/minhdevtry/agy-byom/pull/27) by [Talya1412](https://github.com/Talya1412), refactored into semantic source files):
  - Extracted `plugin/sidecars/byom_studio/src/{en.json,vi.json,ui.tmpl.html}` compiled via zero-dependency `scripts/build_studio.mjs` (`616` verified semantic keys, excluding `src/` from `internal/plugin/dist/` and installed plugins), header `EN | VI` switcher, natural Vietnamese aligned with `README.vi.md`, and offline/online re-rendering while preserving `(Codex OAuth works on Free plans)`.

### Fixed
- **PR #27 salvaged fixes & Windows upgrade hardening** ([PR #27](https://github.com/minhdevtry/agy-byom/pull/27)):
  - Prioritized embedded plugin assets on `release` builds (`cliBuildOrigin != "release"`), rolled back partial `syncPluginFiles` failures cleanly, skipped `sidecars/byom_studio/src` on source installs, serialized `Store.Reload()` under `writeMu` notifying `OnChange` listeners, rejected empty comma-only `--model ","`, and added partial pricing tests plus Studio `parseModelPricing` validation blocking saves to the `Connect` tab.
  - Handled locked running `.exe` and consecutive `.old.<timestamp>` backups in `swap_windows.go` and `get.ps1`, added `CleanupStaleUpdateFiles` and symlink target resolution, and explicitly documented that `agy-byom` never patches Antigravity app files (`Antigravity.app`, `app.asar`, `language_server`).

## [1.5.1] - 2026-12-08

### Added
- **GPT-6.2 Codex cacheable system-prompt prefix** (PR #17 + `#20`): Placed Antigravity system instructions in the leading cacheable `developer` message for `gpt-6.2-astra` and `gpt-6.2-sol`, composed with per-model `systemPrompt`, while retaining the required top-level `instructions`.
- **Expanded provider onboarding, redacted transfer, pricing & read-only MCP models** (PR #18 + `#24`, `#25`):
  - Unified provider presets (`agy-byom presets --json` / `/api/v1/presets`, including Cloudflare Workers AI with non-mutating `{accountId}` URL templates), bounded same-origin paginated model discovery with restored Google AI Studio Gemini defaults and OpenRouter pricing extraction, and lock-safe Windows plugin/settings refresh (`readFileRetry` + symlink-safe `installPluginFrom`).
  - Added redacted configuration export/import (`export-config` / `import-config` and BYOM Studio Transfer card) with Same-Origin Credential Binding, per-model `pricing` (`inputPerM`, `outputPerM`, `cacheReadPerM`, `cacheCreatePerM`) for Configured Estimated Cost, and the strictly read-only paginated MCP tool `byom_models`.
- **Opt-in OpenAI-compatible `preserveReasoning`** (Issue #16 / `#22`): Added per-model `preserveReasoning` (default `false`; Studio `.m-preserve-reasoning` toggle) to forward multi-turn `reasoning_content` (with `ReplayCache` fallback) on both plain assistant and tool-call turns without breaking strict OpenAI/Azure endpoints.
- **Opt-in context trimming & compaction effort control** (`#23`): Added `antigravity.enableContextTrim` (default `false`) with lazy shallow-copy trimming, automatic fallback to larger-context models on `ErrContextBudgetExceeded`, and `compactionEffort` overrides (preserving `"none"` on official OpenAI Responses and clamping `"none"` → `"low"` on Codex).

### Fixed
- **Non-Claude Anthropic Messages unsigned thinking boundary** (Issue #15 / `#21`, ADR `0002`): Added `OfficialAnthropic` protocol separation so compatible non-Claude backends (such as DeepSeek) retain unsigned thinking blocks and backfill missing thinking blocks before `tool_use` after `applyThinkingConfig`, fixing HTTP 400 errors; fixed streaming `content_block_start` signature accumulation and `content_block_stop` cleanup.
- **Selective PR #18 hardening & safety exclusions** (`#23`–`#26`):
  - Decoupled `/compact` requests from Background Utility Guard so compaction stays on the user's primary model with `SkipCache: true`; aligned media degradation/placeholder parity across all four translators; clamped telemetry cost `+Inf` overflow instead of resetting totals to zero; hardened CLI `--out` symlink/OS-case checks and `add-provider --json` error parity; and restored BYOM Studio quick-add `reasoning: true` for Anthropic Messages and OpenAI Responses.
  - Intentionally excluded from PR #18 per ADRs `0001`/`0002`: active `byom_delegate` MCP tool (MCP stays strictly read-only), unverified `NativeCheckpointer` / `CASCADE_USE_EXPERIMENT_CHECKPOINTER` / `compactionThresholdPercent`, text `<DSML|invoke>` parser, and `GeminiContent.UnmarshalJSON` double-unmarshal.

## [1.5.0] - 2026-12-07

### Added
- **Opt-in per-subagent mode routing & BYOM Studio controls** (PR #14 + follow-up hardening):
  - Added `routing.subagentRoutingEnabled` and `routing.subagentRoutes` for 9 recognized subagent modes (`research`, `browser`, `self`, `swarm`, `image-generator`, `run-workflow`, `teamwork`, `boost`, `find-skills`), leaving native Google OAuth / CloudCode passthrough untouched.
  - Added the **Subagent modes** card in BYOM Studio (`More → Routing`) with draft-safe editing, **Auto-assign suggestions**, **Reset overrides**, capability warnings, and live `BySubagent` stats + `Mode:` badges in Activity and MCP (`byom_routes`, `byom_stats`).
  - Added `ui.html` mtime hot-reloading in the Studio sidecar bridge (`main.mjs`).
- **Extended `max` / `ultra` thinking efforts & 979-slot catalog support** (PR #13 + follow-up hardening):
  - Added `"max"` and `"ultra"` thinking effort levels across protocol translators and subagent routing (`config.IsSubagentEffortSupported` and Studio dropdown), with provider-aware clamping for ChatGPT Codex (`codexSupportedEfforts`), official OpenAI Responses (`officialOpenAIResponsesEfforts`), Anthropic adaptive, and Kiro context-headroom protection.
  - Expanded ordinary BYOM catalog capacity from 32 to 979 placeholder slots (`MODEL_PLACEHOLDER_M334..M399` and `MODEL_PLACEHOLDER_M738..M1650`, filling `M334..M365` first) with shared catalog/role key planning, duplicate-ID disambiguation, and `router.ModelIndex` reuse across request handling.

### Fixed
- **Unified `UnlockOrchestrator` catalog pipeline:** Merged the legacy `UnlockOrchestrator` branch into the main catalog pipeline so unlocked tiers also receive expanded slots, `max`/`ultra` efforts, and collision-safe key planning while keeping `gemini-pro-orchestrator` injection and BYOM-first role ordering.
- **Protocol & Kiro sibling parity:** Restored official `api.openai.com` Responses clamping on direct requests, clamped `"ultra"` safely on `anthropic-adaptive` with empty `Efforts`, aligned `"off"` handling across all four dialects, unified Kiro `"minimal"`/`"low"`/`Model.Reasoning: false` behavior through `GeminiToAnthropic` with a 1,024-token output headroom reserve and single-translation 403 retries, and prevented flat reasoning models with unrecognized `DefaultLevel` from disappearing from the picker.
- **Subagent signal, cache & telemetry hardening:** Tightened `detectSubagentMode` against turn-1 user-text hijacking, main `"you are antigravity"` prompts, and generic `send_message` MCP tools; removed duplicate `ExtractRequestSignals` execution on ordinary OpenAI Responses requests; prevented parent `@effort` from leaking onto model-only subagent overrides; gated `:subagent:<mode>` prompt cache key partitioning on `SubagentRoutingActive()`; excluded `background-guard` hits from `BySubagent` aggregates; and unified 4-dialect wire-effort telemetry.

## [1.4.4] - 2026-12-07

### Fixed
- **Outgoing tool-call normalization across all dialects.** Anthropic
  Messages, OpenAI Chat Completions, OpenAI Responses (before replay-cache
  storage), and Kiro responses now pass through a shared normalization step:
  - Misplaced `ArtifactMetadata` on non-artifact workspace file writes/edits
    (`write_file`, `edit_file`, and related file tools) is stripped so the
    native client does not misclassify ordinary workspace writes as artifact
    writes; genuine artifact writes keep their metadata untouched, and
    ambiguous cases fail closed.
  - JSON-stringified object tool arguments are auto-parsed via schema-aware
    coercion (object-typed parameters, including unions, plus the untyped
    `call_mcp_tool.Arguments` bridge). Explicit string parameters, arrays,
    primitives, and malformed JSON are never touched.
- **Shared `maxOutputTokens` clamping.** A single resolver now caps the
  outgoing output limit at the target model's `MaxTokens` and the remaining
  `ContextWindow` headroom across Anthropic, OpenAI Chat, and OpenAI
  Responses. Oversized parent-requested output limits no longer overflow
  smaller custom subagent/executor models, and Anthropic thinking budgets
  stay valid against the clamped limit.

### Changed
- **Streamlined documentation.** `README.md` and `README.vi.md` gained a
  scannable "Why agy-byom?" architecture/safety highlight table; bug-report
  guidance moved into a dedicated `docs/BUG_REPORTING.md`, and a
  privacy-first `LLM_GUIDE.md` was added for AI assistants.

## [1.4.3] - 2026-12-07

### Added
- **Self-reported build origin metadata.** `agy-byom doctor` and
  `doctor --json` now include a `build` block with `origin` (`release` vs
  `source`), `os`, `arch`, `vcsRevision`, and `vcsModified`. GitHub Release
  binaries are stamped with `BUILD_ORIGIN=release` at build time; locally
  built binaries report `source` with the VCS revision and dirty-tree state,
  so bug reports can distinguish published releases from self-built copies.

### Changed
- **Upgraded agent bug-reporting playbook** (`plugin/skills/agy-byom/SKILL.md`),
  the GitHub bug report template, and the READMEs. The playbook now filters
  out non-plugin issues (API quota/billing, bad API keys, upstream outages,
  offline network), investigates release vs self-built install origin plus
  redacted `git diff` reason analysis for local modifications, asks the user
  for details and explicit approval before sending anything, files issues via
  `gh issue create` when available, and otherwise packages a structured email
  to `minhdevtry+bug@gmail.com` (naming the repo `agy-byom`) so non-developer
  and no-git users can still report bugs.

## [1.4.2] - 2026-12-07

### Added
- **macOS `get.sh` checksum fallback.** `sha256sum` is not present on stock
  macOS, so the installer now falls back to `shasum -a 256`. Covered by
  `tests/get_checksum_test.sh`, which runs on both the Ubuntu and macOS CI
  runners (stock-macOS tools, GNU Linux, tampered payload, and "no hasher at
  all" fail-closed cases).
- **Verified macOS LaunchAgent uninstall.** `launchctl unload`/`bootout` is
  only treated as "the agent is gone" for exit code `113` or the
  "Could not find service" wording; a domain, permission, or SSH-session
  error keeps the plist in place and returns an actionable message instead
  of silently deleting a still-loaded agent.
- **Atomic plist writes.** The LaunchAgent plist and the shell env-hook
  files are written to a temp file and renamed into place, so a crash
  mid-write can never leave a truncated plist behind.
- **Read-only macOS diagnostics.** `doctor` now reports LaunchAgent state
  (including "job is loaded but its plist file is missing") and the
  Keychain trust-store gap without writing anything or prompting for
  credentials.
- **Fail-open GitHub release update notifications.** The gateway checks the
  latest GitHub release in the background and surfaces it in the Studio
  banner, the MCP `byom_status` payload, `agy-byom status`, and the new
  standalone `agy-byom check-update` command. Every check is fail-open: a
  network, rate-limit, or parse error never blocks or delays the gateway.
  Set `AGY_BYOM_NO_UPDATE_CHECK=1` to disable it entirely.
- **macOS troubleshooting guide** (`docs/TROUBLESHOOTING_MACOS.md`) and a
  refreshed cross-platform guide.
- **GitHub bug report template** and agent guidance for filing issues.

### Changed
- **`ReadTimeout` is now `0` on the gateway HTTP server.** A whole-request
  deadline would cut off large proxied uploads; only the header read is
  still bounded.
- **Local guardrail `429` responses are now unambiguous.** The error message
  is prefixed with `[agy-byom local guardrail]` and carries a `Retry-After`
  header, so a locally throttled request is easy to tell apart from an
  upstream Google/quota `429`.
- **Streamlined READMEs** (English and Vietnamese) and refreshed
  architecture docs.

### Fixed
- **CI now passes on Windows.** The repository had no `.gitattributes`, and
  Git for Windows checks out with `core.autocrlf=true`, which turned the
  stored LF line endings into CRLF and made `gofmt -l .` report every Go
  file as unformatted. Adding `* text=auto eol=lf` normalizes the working
  tree on all platforms (binary assets are auto-detected and left untouched).
  The CI test matrix also no longer cancels the remaining operating systems
  when one fails.

## [1.4.1] - 2026-12-07

### Added
- **Antigravity IDE 2.9+ hub routed through the gateway** (PR #9). The new
  unified hub settings are synced to the gateway and reported by
  `sync-antigravity`.
- **`POST /api/v1/reload`** lets the CLI tell a running daemon to reload its
  config; `add-provider`, `detect-local --add` and `chatgpt models --add`
  notify the gateway automatically (offline is a no-op).
- **`make check` gate** (format, plugin-dist sync, vet, node/bash syntax)
  enforced locally and in CI.

### Changed
- **Leaner MCP tools.** `byom_status`/`byom_stats`/`byom_routes` payloads
  trimmed to what the model needs.
- **BYOM Studio polish**: request timeouts, Kiro model-ID handling, and
  model selections preserved across provider test/discovery refreshes.

### Security
- **Browser request guard on every credential-spending route.** The
  wire-proxy routes (`/v1beta/`, `/v1/`, `/models`) and the CloudCode /
  AICode / gRPC passthrough had no browser checks, so any website could make
  the gateway spend the user's stored provider keys or Google quota with a
  CORS-simple `POST`. Requests that carry `Origin` or `Sec-Fetch-Site` must
  now target a loopback `Host` and be same-origin (or come from a
  `vscode-file` / `vscode-webview` origin); everything else gets `403`.
  Non-browser clients (IDE, CLI, plugin sidecar) send neither header and are
  unaffected.
- **Admin API no longer trusts other localhost origins.** `protectAdminAPI`
  accepted and echoed any `http://localhost:<port>` origin, allowed
  `Sec-Fetch-Site: same-site`, and skipped the JSON check when
  `Content-Type` was missing, so a page from another local dev server could
  call `/api/v1/providers/test` and exfiltrate a saved key. CORS is now
  echoed only for the gateway's own origin, and bodied
  `POST`/`PUT`/`PATCH`/`DELETE` requests must send `application/json`.
- DNS-rebinding pages (attacker hostname resolving to 127.0.0.1) are
  rejected on all guarded routes.

### Fixed
- **Forced token refresh after an upstream 401 was skipped** while the
  provider's `earliest_refresh_at` was in the future, so the gateway retried
  with the rejected token and benched a healthy ChatGPT account. A forced
  refresh now ignores that gate; scheduled refreshes keep honouring it.
- **A token refresh no longer reverts account edits.** Disabling or
  reordering a ChatGPT account in BYOM Studio while its token was refreshing
  was silently undone. The refresh now writes back only the fields it owns.
- **CLI and gateway no longer lose ChatGPT account updates.** Both processes
  rewrote `chatgpt-accounts.json` with only an in-process mutex, which could
  drop a newly added account or a rotated refresh token and force a re-login.
  Every read-modify-write now holds a cross-process file lock (moved to the
  shared `internal/filelock` package), and each account's refresh-token
  exchange holds a per-account lock, so a refresh token is spent once and one
  slow account never blocks the others.
- **Kiro token save failures are reported.** `saveKiro` dropped write errors,
  so a refreshed Kiro token could go unsaved and the next start reused a
  rotated refresh token. The token is still served, and the failure is now
  logged and shown with the Kiro sign-in state.
- **Open circuit breakers now apply to fallbacks.** A provider whose breaker
  had tripped still received every fallback attempt, so a failing upstream
  kept getting hammered. Fallback targets with an open breaker are now
  skipped (the primary is still always tried), and the skip is noted in the
  request's route reason.
- **An empty or garbage OpenAI-Responses stream is an error, not a success.**
  An empty body, keepalive-only, `[DONE]`-only or unparseable stream used to
  finish as a clean `STOP` with no content, so the gateway recorded success,
  the breaker never tripped and no fallback ran. It now fails like the
  OpenAI-compatible path, and because the stream response is only committed
  once the first chunk arrives, the request falls back to the next provider.
- **Empty Anthropic SSE streams fail the same way.** A stream with zero
  valid events is an error instead of a fake `STOP`, matching the
  OpenAI-compatible paths.
- **Anthropic `video/*` inline data no longer breaks Gemini upstreams.**
  Video parts sent through the Anthropic-to-Gemini translation degrade to a
  text note instead of an unsupported part.
- **Model IDs containing a literal `@` are matched before effort parsing**,
  an explicit effort suffix survives fallback to another provider, and
  ChatGPT OAuth pool-cooldown `429`s no longer trip the account's circuit
  breaker.
- **Duplicate BYOM catalog IDs are disambiguated** as `provider/id` (with a
  warning), provider/model refs win over bare-ID collisions, and exhausting
  the 32-slot placeholder cap warns once instead of silently dropping models.
- **CLI UX**: `status --json`, `test-tools --json` (JSON error object and
  exit 1 on failure/offline), `chatgpt --help` and flags after positional
  args, `agy --help` without a running gateway, `doctor` reports plugin
  version and dangling routing refs and exits non-zero on failure, and
  `serve` waits for the telemetry flush on shutdown. `install` refreshes an
  already-installed plugin.
- **Headless ChatGPT sign-in works** when no browser can be opened (the URL
  is surfaced and sign-in continues), and Kiro sign-in gained usage support
  for kiro-cli/IDE credentials plus callback hardening (loopback-only,
  `ReadHeaderTimeout`, no-store, race-free cancel/expire).
- **IPv6 loopback listen (`::1`) works** via `net.JoinHostPort`, and the
  Fish shell env hook is fixed.

## [1.4.0] - 2026-12-04

### Added
- **Kiro subscription provider** (`api: "kiro"`): ported from magpie's
  CodeWhisperer integration. Reuses the sign-in already held by `kiro-cli`
  (SQLite `auth_kv`, read/written through the system `sqlite3`) or the Kiro
  IDE (`~/.aws/sso/cache/kiro-auth-token.json`), with social, IAM Identity
  Center and external-IdP refresh, Builder ID profiles, or a `ksk_…` API key.
  Models are fetched from Kiro's `List-Available-Models`, requests are sent
  to `generateAssistantResponse`, and the AWS event stream (text, thinking,
  tool calls, usage) is translated back to Gemini. Available as the **Kiro**
  preset in BYOM Studio and `add-provider --preset kiro`.
- **Browser-served BYOM Studio**: `http://127.0.0.1:24180/studio` serves the
  same UI outside Antigravity, with `/api/*` mapped onto the gateway's
  `/api/v1/*` so every panel (providers, Kiro sign-in, usage, routing) works
  in an ordinary browser. The Antigravity sidecar panel is unchanged.
- **Kiro browser sign-in** (**Connect → Kiro Sign-in**): Google, GitHub, AWS
  Builder ID, and IAM Identity Center through Kiro's own sign-in page, with a
  loopback callback, PKCE, and an AWS client registered per sign-in. The
  account is stored under the gateway's data directory and used ahead of
  `kiro-cli`/IDE credentials; Sign out removes it.
- **Kiro account credits**: once signed in, the **Kiro Sign-in** card shows the
  account's email, plan, sign-in method (IAM Identity Center, AWS Builder ID,
  Google, GitHub…), live credit use with a progress bar, and the next reset,
  with a **Refresh credits** button. The same quota appears in the **Usage**
  tab under the Kiro provider (and as a summary pill), backed by
  `GET/POST /api/v1/kiro/usage` (`Get-Usage-Limits`, cached for a minute).
- **`antigravity.extraOrchestrators` config option** ([PR #3](https://github.com/minhdevtry/agy-byom/pull/3)):
  opt-in list to append native model IDs into Antigravity's
  `orchestrator-model-roles` orchestrators allowlist.

### Fixed
- **Kiro cache is shown as unknown, not 0%**: Kiro caches repeated prompts but
  sends no token counts; Usage now shows `n/a` for Kiro instead of a misleading
  `0%`.
- **CloudCode daily upstream pinning** ([Issue #4](https://github.com/minhdevtry/agy-byom/issues/4)):
  keep `daily-cloudcode-pa.googleapis.com` primary across requests so a single
  fallback to `cloudcode-pa.googleapis.com` never pins the model catalog to
  legacy models.
- **Sync cleanup, Google AI Studio presets, and picker default effort** ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5)):
  clean up Gemini proxy env overrides when all BYOM models are disabled, match
  `models/`-prefixed catalog IDs, pass through real Google credentials on
  `/v1beta/models/`, update the `gemini` preset (`gemini-3.8-flash`, reasoning
  and 1M/65K defaults), increase probe timeouts to 45s with `low` reasoning
  effort, and honor `thinking.defaultLevel` in Antigravity's model picker.
- **Voice gRPC routing** ([Issue #7](https://github.com/minhdevtry/agy-byom/issues/7)):
  route `google.gca.aicode.*` bidi RPCs to AICode over TLS/HTTP2, preserving
  Cloud Code routing for its own services.
- **Native Gemini misrouting guard** ([Issue #5](https://github.com/minhdevtry/agy-byom/issues/5)):
  reject unmapped `gemini-*` requests carrying the local placeholder instead
  of silently sending native model IDs to the BYOM default provider; explicit
  Google credentials still pass through.
- **Settings sync under concurrent edits**: report bounded retry exhaustion as
  a retryable conflict, and test that sync converges after the competing writer
  stops.

## [1.3.0] - 2026-12-02

### Added
- **Usage tab with per-provider breakdown and live ChatGPT account quotas**:
  expandable provider cards (requests, errors, cache hit rate, latency/TTFT,
  token totals, per-model breakdown), persistent per-account telemetry
  (`byAccount` with automatic backfill from recent history), and
  `GET`/`POST /api/v1/chatgpt/usage` querying ChatGPT's
  `/backend-api/wham/usage` endpoint with 60s caching, 401 refresh retry, and
  dynamic window labels (5h, 7d, 30d) plus reset countdowns.
- **ChatGPT multi-account pool & Codex OAuth**: Free/Plus/Pro support via
  Codex OAuth and `~/.codex/auth.json` import, Fill-First and Round-Robin
  (sticky window) rotation, automatic cooldowns on HTTP 429, and account
  reordering/enable controls.
- **Server-side `ReplayCache`**: bounded, TTL-expiring, thread-safe in-memory
  cache for Anthropic thinking signatures and official OpenAI Responses
  encrypted reasoning prefixes (zero disk persistence).
- **Accurate `settingsChanged` sync status**: `ApplySync` and `RemoveSync`
  compare on-disk bytes before writing CLI, IDE, and desktop hook files so
  BYOM Studio only suggests restarting Antigravity when settings actually
  changed.
- **Bilingual documentation**: refreshed `README.md` and new Vietnamese
  `README.vi.md` with updated screenshots (Usage, Models, Orchestrator &
  Executor, Swarm) and Antigravity Additional Terms Section 6 clarity.

### Changed
- **BYOM Studio UX overhaul**: host-native Antigravity theme tokens via
  `/preload.js` (automatic light/dark sync), 4-tab layout
  (`Models`, `Usage`, `Connect`, `More`), quiet live status header (removed
  permanent green Ready banner), immediate auto-apply on model toggles,
  offline recovery guidance, and progressive `<details>` disclosure in
  `Connect`.
- **Removed OMP dependency**: removed `sync-omp`, `/api/v1/import/omp`, and
  OMP UI references; existing configs are migrated automatically from
  `source: "omp"` to `"manual"` without losing providers, models, or keys.

### Fixed
- **Cross-model `HTTP 400 INVALID_THOUGHT_SIGNATURE`**: stopped emitting
  BYOM-synthetic signatures on the Gemini wire (always emitting
  `PlaceholderThoughtSignature` and keeping replay state server-side), gated
  Responses prefix caching to official endpoints with non-empty
  `encrypted_content`, and added a fail-open Cloud Code / AICode passthrough
  sanitizer for legacy transcripts.
- **Service installer diagnostics**: `systemctl --user` and `launchctl`
  failures during `install` now surface actionable errors instead of being
  silently ignored.

## [1.2.0] — 2026-12-01

### Added
- **ChatGPT Subscription (OAuth)** — use your ChatGPT Plus/Pro plan in
  Antigravity with no separate API billing: `agy-byom chatgpt
  login/status/models/use/logout` or "Sign in with ChatGPT" in BYOM Studio.
  PKCE S256 + OIDC with strict ID-token verification (iss/aud/azp/nonce/exp,
  JWKS host pinning, RSA ≥ 2048), multi-account `0600` vault, automatic
  token refresh, best-effort revocation on logout.
- **OpenAI Responses API** — third native dialect (`/v1/responses`) with
  streaming, tool calling, reasoning summaries and encrypted reasoning
  replay across turns (`--preset openai-responses`).
- **Agent-friendly CLI** — `add-provider`, `detect-local`, `test-tools`,
  `doctor` all support non-interactive `--json`; `agy-byom agy` launches an
  isolated CLI session routed through the gateway.
- **Test Tools probe** — verify function-calling compatibility before
  relying on a model for agent loops (CLI, dashboard, sidecar).
- **Detect Local** — 1-click discovery of Ollama / LM Studio / vLLM /
  llama.cpp runtimes.
- **Executor + Orchestrator slots** — BYOM models are injected into both
  `orchestrators` and `executors` with per-model `roles` filters.
- BYOM Studio: ChatGPT account panel, live sign-in progress, Responses API
  and OAuth options; dashboard parity.

### Fixed
- **Circuit breaker**: half-open probes are released on every terminal
  outcome (non-retryable 4xx, client cancellation) plus a 10-minute probe
  timeout — providers can no longer get stuck out of failover rotation.
- **OpenAI-compatible streaming**: mid-stream `{"error":…}` events and
  error bodies on HTTP 200 now surface as errors instead of a silent
  truncated STOP; streams with zero valid chunks fail loudly.
- **Settings sync**: cross-process file lock + mutex around App 2.0 / IDE /
  CLI sync prevents lost updates; a failed backup aborts the write.
- **ChatGPT OAuth hardening**: non-blocking sign-in with status polling
  (fixes IDE proxy timeout), refresh-and-retry once on upstream 401 with
  concurrent-refresh dedupe, `earliest_refresh_at` respected, fsync before
  token-file rename, CSPRNG failures abort the flow.
- DeepSeek `prompt_cache_hit_tokens` counted as cache reads.
- Gemini action-path parsing for model IDs containing `models/`
  (e.g. Fireworks `accounts/.../models/...`).
- Provider base URLs with `/v2`…`/v4`, `/v1beta`, `/openai` suffixes build
  correct endpoint URLs.

### Security
- **Installers fail closed**: SHA-256 verification aborts on missing or
  mismatched checksums; explicit opt-out via `AGY_BYOM_SKIP_CHECKSUM=1`
  with loud warnings. Pinned versions build from the pinned tag; exact
  checksum filename matching on Windows.

## [1.0.1] — 2026-11-30

- Baseline public release: Anthropic Messages + OpenAI Chat Completions
  translation, BYOM Studio sidecar, MCP telemetry, CloudCode catalog
  injection, loopback-only security model.

[1.4.0]: https://github.com/minhdevtry/agy-byom/compare/v1.3.0...v1.4.0
[1.3.0]: https://github.com/minhdevtry/agy-byom/compare/v1.2.0...v1.3.0
[1.2.0]: https://github.com/minhdevtry/agy-byom/compare/v1.0.1...v1.2.0
[1.0.1]: https://github.com/minhdevtry/agy-byom/releases/tag/v1.0.1
