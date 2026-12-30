<p align="center">
  <img src="docs/images/logo.png" alt="agy-byom logo" width="128" height="128" />
</p>

<h1 align="center">AGY-BYOM</h1>

<p align="center">
  <strong>把你自己的模型带进 Google Antigravity。</strong><br />
  在 <strong>Google Antigravity</strong> 的模型选择器、Orchestrator、Executor 和 <code>/swarm</code> 中使用你的 <strong>ChatGPT 订阅</strong>（Free、Plus、Pro）、<strong>Kiro</strong>、<strong>Anthropic</strong>、任意 <strong>OpenAI 或 Anthropic 兼容 API</strong>、<strong>Ollama</strong> 和 <strong>LM Studio</strong>，App、IDE 和 CLI 均可使用。
</p>

<p align="center">
  <a href="https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml"><img src="https://github.com/minhdevtry/agy-byom/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/releases/latest"><img src="https://img.shields.io/github/v/release/minhdevtry/agy-byom?sort=semver" alt="最新版本" /></a>
  <a href="https://www.npmjs.com/package/agy-byom"><img src="https://img.shields.io/npm/v/agy-byom?logo=npm" alt="npm 版本" /></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/minhdevtry/agy-byom?logo=go" alt="Go 版本" /></a>
  <img src="https://img.shields.io/badge/platforms-Linux%20%7C%20macOS%20%7C%20Windows-lightgrey.svg" alt="支持平台：Linux、macOS、Windows" />
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="许可证：MIT" /></a>
  <a href="#从源码构建与参与贡献"><img src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg" alt="欢迎提交 PR" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/graphs/contributors"><img src="https://img.shields.io/github/contributors/minhdevtry/agy-byom" alt="贡献者" /></a>
  <a href="https://github.com/minhdevtry/agy-byom/stargazers"><img src="https://img.shields.io/github/stars/minhdevtry/agy-byom?style=social" alt="GitHub stars" /></a>
</p>

<p align="center">
  <a href="README.md">English</a> ·
  <a href="README.vi.md">Tiếng Việt</a> ·
  <strong>简体中文</strong> ·
  <a href="LLM_GUIDE.md">面向 LLM / AI agent</a>
</p>

<p align="center">
  <a href="#一条命令安装">安装</a> ·
  <a href="#功能简介">功能简介</a> ·
  <a href="#为什么选择-agy-byom">为什么</a> ·
  <a href="#解锁-orchestrator-和-swarm">Orchestrator &amp; /swarm</a> ·
  <a href="#快速开始">快速开始</a> ·
  <a href="#使用方法">使用方法</a> ·
  <a href="#常见问题">FAQ</a> ·
  <a href="#账号安全与-antigravity-条款">安全</a> ·
  <a href="#从源码构建与参与贡献">参与贡献</a>
</p>

---

## 一条命令安装

**任意装有 Node.js 18+ 的系统**（推荐）：

```bash
npx -y agy-byom@latest install
```

**Linux / macOS**（无需 Node.js）：

```bash
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash
```

**Windows**（安装 Node.js 18+ 时推荐 — 使用 `npx.cmd` 可避免 PowerShell 因 `ExecutionPolicy` 拦截 `npx.ps1`，在 PowerShell 与命令提示符中均可运行；AI agent 请传入 `--no-restart`）：

```powershell
npx.cmd -y agy-byom@latest install
```

未安装 Node.js 时的备选（零 `.ps1`；在 Windows 发行版完成 Authenticode 签名之前，Windows 11 智能应用控制仍可能拦截未签名的 `agy-byom.exe`；详见 [CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md#windows)）：

```cmd
curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "%TEMP%\agy-byom-get.cmd" && "%TEMP%\agy-byom-get.cmd"
```

```powershell
curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "$env:TEMP\agy-byom-get.cmd"; if ($?) { & "$env:TEMP\agy-byom-get.cmd" }
```

它会下载适合你系统的发行版，**校验其 SHA-256**，配置后台服务和 Antigravity 集成，并安装插件。**npm 安装器还会把 `agy-byom` 加入 PATH，并自动重新加载正在运行的 Antigravity**（加 `--no-restart` 可跳过重新加载）。再次运行即可更新，配置会保留。遇到问题？依次运行 `agy-byom verify`、`agy-byom fix`、`agy-byom report`。

[Privacy policy](PRIVACY.md) · [Code signing policy](docs/CODE_SIGNING.md)

目前的 Windows 发行版尚未签名；SignPath 正在审核我们的签名配置。启用签名后：Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

## 功能简介

**agy-byom 是一款独立的 Antigravity 插件，通过本地网关为 App、IDE 和 CLI 接入模型。** 可接入本地模型或自己的 ChatGPT、Kiro、Anthropic 账号和兼容 OpenAI 的服务。网关调整端点设置和模型列表，不修改 Google 二进制文件。默认监听 `127.0.0.1:24180`，并将请求转发至所选服务。

<p align="center">
  <img src="docs/images/byom-studio-models-hero.jpg" alt="左侧为带品牌图标和 MiniMax M3.1 Flash 思考强度选项的 Antigravity 模型选择器，右侧为带 ChatGPT Fast 开关的 BYOM Studio Models 标签页" width="840" />
  <br />
  <em>带品牌图标与思考强度的模型选择器（左）和带即时开关与 ChatGPT Fast 开关的 BYOM Studio Models 标签页（右）。</em>
</p>

## 为什么选择 agy-byom？

| | |
|---|---|
| **安装** | 校验下载并在更新时保留配置。诊断报告不会自动提交。 |
| **Antigravity 更新后依然可用** | 不修补 `Antigravity.app`、`app.asar` 或 `language_server`：只用一个 shell hook 和一个官方 sidecar 插件，代码签名和自动更新都照常工作。 |
| **原生请求** | 网关可将原生请求连同客户端身份验证标头转发给 Google。 |
| **多家服务商，真实协议** | Anthropic Messages（支持 prompt-cache 断点）、OpenAI Chat Completions 和 Responses、多账号 ChatGPT 池、Kiro、Gemini，以及 Ollama 等本地运行时。 |
| **解锁 Orchestrator 和 `/swarm`，免费档也可以** | 添加一个由你自己的模型驱动的 Orchestrator，让 Orchestrator 和 `/swarm` 工作流无需消耗 Google 模型配额。[如何开启](#解锁-orchestrator-和-swarm) |
| **告诉你哪里出了问题** | `verify` 会检查为模型选择器提供数据的整条链路，App 和 CLI 都覆盖；之后交给 `fix` 和 `report` 处理。 |
| **由不断壮大的社区共同打造** | 见下方的[贡献者](#贡献者)。 |

## 解锁 Orchestrator 和 `/swarm`

部分 Antigravity 账号档位没有原生 Orchestrator 模型。agy-byom 可以添加一个由**你自己的模型**驱动的 Orchestrator，让 Orchestrator 和 `/swarm` 跑在你接入的任何模型上，不消耗 Google 模型配额。该功能**默认关闭**，可用以下任一方式开启：

- **BYOM Studio** → *Advanced* → **Unlock Orchestrator mode (free tiers)** → *Save & Apply*，然后重启 Antigravity。
- **CLI：** `agy-byom sync-antigravity --unlock-orchestrator`（`=false` 为关闭；`agy-byom install` 也支持该参数）。
- **配置：** 在配置库中设置 `antigravity.unlockOrchestrator: true`。

之后你的模型会排在 Orchestrator 和 Executor 列表的最前面，原生模型仍可选择。

## 常见问题

- **如何在 Google Antigravity 中添加自定义模型？** 先安装（见上文），再添加一个服务商并重启 Antigravity：[快速开始](#快速开始)。
- **能在 Antigravity 中使用 OpenRouter、DeepSeek、Anthropic 或 Ollama 的模型吗？** 可以。`agy-byom presets` 会列出现成的服务商预设；本地运行时可用 `agy-byom detect-local` 自动发现。
- **能在 Antigravity 中使用我的 ChatGPT 订阅吗？** 可以：`agy-byom chatgpt login`，支持多个账号（[详情](#使用方法)）。
- **我的模型没有出现在 Antigravity 模型选择器里。** 先运行 `agy-byom verify`，再查看 [FAQ](docs/FAQ.zh-CN.md#我的模型没有显示)。
- **对我的 Google 账号安全吗？** 见[账号安全](#账号安全与-antigravity-条款)。

> [!TIP]
> **卡住了？** 先看 [FAQ](docs/FAQ.zh-CN.md)。**发现 bug？** 见 [bug 报告指南](docs/BUG_REPORTING.md)：可以提 GitHub issue、发邮件（无需 GitHub 账号），或直接让你的 AI agent 帮忙。AI agent 请遵循 [LLM_GUIDE.md](LLM_GUIDE.md)：隐私优先、严格按需选择加入，发送任何内容前须获得用户对完整草稿的批准。

## 快速开始

**前置条件**

- Google Antigravity（App 2.x、IDE 2.9+ 或 `agy` CLI），且至少打开并用 Google 账号登录过一次。agy-byom 从不触碰该登录。
- Linux、macOS 或 Windows，并具备 `curl`（Linux/macOS）、`curl.exe`（Windows 内置）或 Node.js 18+（任意系统，用于 `npx` / `npx.cmd` 安装器）。无需 Go 工具链。
- 一个模型来源：API key（OpenRouter、DeepSeek、Anthropic 等）、ChatGPT 订阅，或 Ollama 之类的本地运行时。
- `127.0.0.1` 上的 `24180` 端口未被占用。

**1. 安装**

把下面这段话粘贴给你的 AI agent（Claude Code、Codex、Cursor……）：

```text
Read https://github.com/minhdevtry/agy-byom and install it on this machine, then verify it works.
```

<details>
<summary><strong>手动安装、从源码运行、配置、控制</strong>（AI agent 也按这些步骤执行）</summary>

**AI agent 请按顺序执行以下步骤。** 凡标有 *（询问）* 的步骤，先征求用户同意；绝不打印或记录 API key 或 token；不要自行关闭用户的 Antigravity。

1. **检查前置条件。** Antigravity 已安装，并且至少打开并登录过一次 *（不确定时询问）*。具备 Node.js 18+（`node --version`）、`curl`（Linux/macOS）或 `curl.exe`（Windows）之一。`127.0.0.1` 上的 `24180` 端口空闲。
2. **安装**：使用[一条命令安装](#一条命令安装)中对应系统的命令。
3. **检查。** `agy-byom doctor` 应显示网关正在运行且 `inSync=true`。如果出现 `agy-byom: command not found`，把 `~/.local/bin` 加入 `PATH`（Linux/macOS，[macOS 详情](docs/TROUBLESHOOTING_MACOS.md)），或用完整路径调用该二进制。
4. **添加模型** *（询问来源：API key、ChatGPT 订阅、Kiro 还是本地运行时）*，使用下方第 2 步中的命令。key 放在环境变量里，通过 `--api-key-env` 传入，绝不直接输入到 shell 历史中。
5. **重新加载 Antigravity** *（询问）*：完全退出后重新打开，因为它只在启动时读取 shell hook。
6. **验证。** 运行 `agy-byom verify`。失败时运行 `agy-byom fix`；仍然失败的话，`agy-byom report` 会生成一份脱敏报告。未经用户批准不要发送报告，见 [LLM_GUIDE.md](LLM_GUIDE.md)。

**不用安装脚本，手动安装**（以 Linux x86-64 为例；请从 [Releases](https://github.com/minhdevtry/agy-byom/releases/latest) 选择适合你系统和 CPU 的文件）：

```bash
curl -fsSLO https://github.com/minhdevtry/agy-byom/releases/latest/download/agy-byom-linux-amd64
curl -fsSLO https://github.com/minhdevtry/agy-byom/releases/latest/download/SHA256SUMS.txt
sha256sum -c --ignore-missing SHA256SUMS.txt          # macOS: shasum -a 256 -c --ignore-missing SHA256SUMS.txt
mkdir -p ~/.local/bin && install -m 755 agy-byom-linux-amd64 ~/.local/bin/agy-byom
agy-byom install --sync && agy-byom install-plugin
```

**从源码运行**（Go 1.26+）：

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom
make install-local                                   # 构建并安装到 ~/.local/bin/agy-byom
agy-byom install --sync                              # 服务 + Antigravity 集成
agy-byom install-plugin --source ./plugin            # 使用你本地检出的插件
# 或者不装服务，直接在前台运行：
agy-byom serve                                       # 网关监听 127.0.0.1:24180，Ctrl+C 停止
```

**配置。** 所有配置都在一个配置库 `config.json` 中：

| | Linux | macOS | Windows |
|---|---|---|---|
| 配置库 | `~/.config/agy-byom/config.json` | `~/Library/Application Support/agy-byom/config.json` | `%AppData%\agy-byom\config.json` |

设置 `AGY_BYOM_CONFIG_DIR` 可更改其位置。可通过 BYOM Studio（`http://127.0.0.1:24180/studio`，仅限本机回环访问）、CLI（`agy-byom add-provider`、`settings`、`chatgpt`、`export-config` / `import-config`）修改，或直接编辑 `config.json` 后重新加载或重启网关。见[使用方法](#使用方法)。

**控制。**

```bash
agy-byom status                # 网关实时状态
agy-byom doctor                # 健康状况、同步状态，以及每个模型的实时探测
agy-byom verify                # 我的模型会显示出来吗？（App 和 CLI）
agy-byom fix                   # 修复可安全修复的问题
agy-byom update                # 经 SHA-256 校验的自更新（保留配置）
agy-byom uninstall [--purge]   # 移除服务及其添加的所有设置；--purge 还会删除配置库
```

| 服务 | Linux | macOS | Windows |
|---|---|---|---|
| 运行方式 | `systemd --user` 单元 `agy-byom.service` | LaunchAgent `io.agy.byom` | `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`（`agy-byom serve --supervise`） |
| 状态 / 日志 | `systemctl --user status agy-byom.service`、`journalctl --user -u agy-byom.service -n 50 --no-pager` | `launchctl print gui/$(id -u)/io.agy.byom`，日志 `~/Library/Logs/agy-byom.log` | `agy-byom status`，日志 `%APPDATA%\agy-byom\logs\gateway.log` |

各系统的更多细节：[docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md)。

</details>

**2. 添加模型**（任选其一）

```bash
# API key（任意预设：`agy-byom presets`）；key 从环境变量读取，不会写入 shell 历史
export OPENROUTER_API_KEY="sk-or-..."
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync

# ChatGPT 订阅（会打开浏览器登录）
agy-byom chatgpt login && agy-byom chatgpt models --add --sync

# 本地运行时（Ollama、LM Studio、vLLM、llama.cpp）
agy-byom detect-local --add --sync
```

更喜欢点鼠标？在 Antigravity 中打开 **BYOM Studio**（或 `http://127.0.0.1:24180/studio`）→ **Connect**（连接）。

**3. 重启 Antigravity 并选择你的模型**

完全退出 Antigravity 后重新打开，然后在模型选择器中选择一个 `byom/...` 模型。CLI 用户请运行 `agy-byom agy`（一个已接入网关的新 `agy` 会话）；直接运行 `agy` 需要额外设置，见 [FAQ](docs/FAQ.zh-CN.md#我的模型没有显示)。

### 验证是否正常工作

运行 `agy-byom doctor`。安装正常时，会显示网关正在运行、Antigravity 设置已同步，且每个模型都有一次探测通过：

```text
[Gateway]          ✓ Running at http://127.0.0.1:24180
[Antigravity App]  ... (inSync=true, synced=3, pending=0)
  ✓ Probe <provider>/<model> OK (746ms)
```

然后运行 `agy-byom verify`。它会检查为选择器提供数据的整条链路，并在出问题的地方告诉你该怎么做：

- **Antigravity App 和 IDE：** 正在运行的 `language_server` 是否拿到了网关 URL（Linux）、之后是否向网关请求了模型目录、Google 是否作出响应，以及网关添加了多少条 BYOM 条目。网关只在内存中保存这些记录（客户端名称、时间、状态、数量；不含提示词或凭据）。选择器本身无法从外部读取。
- **`agy` CLI：** 它会自己运行 `agy models`，一次通过网关环境运行，一次完全按你的 shell 的方式运行。

它只读取状态，因此不消耗 token。

```text
[Picker (agy CLI)] 1.5.31
  ✓ through the gateway environment: 49 BYOM entries listed, all 9 enabled models found
  ✓ as typed in this shell        : 49 BYOM entries listed, all 9 enabled models found
```

接着检查你真正会看到的两件事：

1. **模型已列出**：在 Antigravity 选择器中可见；CLI 下 `agy models` 会显示 `byom/...` 条目（`agy-byom verify` 会为 CLI 检查这一点）。
2. **请求能走通**：给该模型发一句 "hi"；**BYOM Studio → Usage** 会计入这次请求。

如果任一检查失败，[FAQ](docs/FAQ.zh-CN.md) 涵盖了常见原因（选择器中缺少模型、直接运行 `agy`、服务商报错、代理）。

## 账号安全与 Antigravity 条款

启用集成前请查看 [Antigravity 条款](https://antigravity.google/terms/) 和服务商协议。本项目独立于 Google。可选的 Orchestrator 模式会调整客户端收到的模型角色和实验数据，不会变更订阅。

网关无需从 Google 账号存储中提取凭据，但原生请求可经网关转发至 Google。提示词、代码和工具结果可能发送至远程服务商，包括备用服务商。有关本地存储、更新检查和卸载，请参阅 [Privacy policy](PRIVACY.md)。

## 功能亮点

- **支持各种服务商协议：** Anthropic Messages、OpenAI Chat Completions、OpenAI Responses 和原生 Gemini（`gemini-native`），支持 prompt-cache 断点和 thinking。声明了 `audio` 输入的模型可接收内联音频：Chat Completions（WAV、MP3）、原生 Gemini（WAV、MP3、M4A、AAC、FLAC、Ogg、WebM 等）以及 ChatGPT 登录（另支持 MP4/M4A）。
- **多账号 ChatGPT 池**（Free、Plus、Pro）：轮换、自动 429 冷却、每个账号的实时配额条。
- **Kiro 订阅：** 浏览器登录或复用已有会话，实时显示额度用量。
- **Orchestrator + Executor + `/swarm`：** 把你的模型与原生模型混用；服务端 replay cache 可避免跨模型的 `INVALID_THOUGHT_SIGNATURE` 错误。
- **可选的 subagent 路由**，覆盖 9 种 subagent 模式，并支持 `max` / `ultra` 思考强度。
- **本地 LLM：** 自动发现 Ollama、LM Studio、vLLM 和 llama.cpp；真实的 tool-call 测试；只读的 MCP 遥测。
- **按模型控制：** 系统提示词、压缩强度和每百万 token 定价（成本数字仅为估算，并非账单）。
- **脱敏的配置导出 / 导入**，以及统一的服务商预设。

## 截图

### 按服务商统计用量与 ChatGPT 账号实时配额（`Usage` 标签页）

点击任一服务商，即可查看请求、缓存命中率、延迟、token，以及带重置倒计时的各 ChatGPT 账号实时配额。

<p align="center">
  <img src="docs/images/studio-usage.png" alt="BYOM Studio Usage 标签页，展示开放式 KPI 栏、92.9% 缓存命中率、上下文窗口与 24 小时流量缓存图" width="660" />
</p>

### BYOM Studio（`Models` 标签页）

采用贴近 Antigravity Swarm 的开放式平面设计，配备单色即时开关、`All / Enabled / Fast / Off` 快捷筛选、带 **`Undo`** 的提示条、按服务商分组，以及面向 ChatGPT OAuth `gpt-*` 模型的可选 `Fast` 开关。

<p align="center">
  <img src="docs/images/studio-models.png" alt="Swarm 原生风格的 BYOM Studio Models 标签页，包含快捷筛选、Fast 开关与底部同步状态栏" width="660" />
</p>

对于使用 ChatGPT OAuth 的 `gpt-*` 模型，**Fast** 会请求 `priority`，可能消耗更多配额。在 **More → Activity** 中，`Priority` 表示已获优先处理，`Default` 表示标准处理，`Unknown` 表示服务端未报告 tier。不能根据推理强度或响应时间判断 tier。

<p align="center">
  <img src="docs/images/studio-activity.png" alt="BYOM Studio Activity 视图，显示 Priority、Default 与 Unknown 徽章以及展开的请求详情面板" width="660" />
</p>

### 在 Orchestrator 和 Executor 设置中使用自定义模型

任一位置都可以选择任意 BYOM 模型（带思考强度级别），与原生 Gemini 和 Claude 并列。

<p align="center">
  <img src="docs/images/orchestrator-executor-v2.jpg" alt="Antigravity Orchestrator 设置，Orchestrator 选择 Qwen 4 Max High，Executor 选择 MiniMax M3.1 Flash High，带品牌图标" width="660" />
</p>

<details>
<summary><strong>更多截图</strong>（Connect 标签页、模型选择器特写与 <code>/swarm</code>）</summary>

#### 连接服务商与订阅（`Connect` 标签页）

<p align="center">
  <img src="docs/images/byom-studio-connect.png" alt="BYOM Studio Connect 标签页，显示 API 服务商、ChatGPT OAuth 多账号池与 Kiro 登录（已遮蔽账号邮箱）" width="620" />
</p>

#### 模型选择器特写

<p align="center">
  <img src="docs/images/model-picker-icons.png" alt="Antigravity 模型选择器特写，并列显示原生 Gemini、Claude 与带品牌图标的 Orchestrator、MiniMax、Qwen 和 GPT 模型" width="320" />
</p>

#### 在 Antigravity Swarm 中运行自定义模型

在 `/swarm` 中使用 `byom/gpt-6-luna` 等 BYOM 模型，与原生 Orchestrator worker 协同工作。

<p align="center">
  <img src="docs/images/swarm-byom.png" alt="Antigravity Swarm 面板，显示 byom/gpt-6-luna 协调者与 gemini-pro-orchestrator-neon worker 一同运行" width="720" />
</p>

</details>

## 安装与更新

安装和更新使用同一条命令：见[一条命令安装](#一条命令安装)。配置会保留。

- **安装器做了什么：** 下载发行版二进制，用 `SHA256SUMS.txt` 校验其 SHA-256（不匹配则中止，除非设置 `AGY_BYOM_SKIP_CHECKSUM=1`），注册用户服务（Linux 上为 `systemd --user`，macOS 上为 `LaunchAgent`，Windows 上为启动项），安装 BYOM Studio 插件，并同步 App、IDE 和 CLI。它从不修补 Antigravity 文件。
- **npm 安装器：** 无依赖、无安装脚本；校验和通过之前不会在安装目录之外写入任何内容；`--binary-only` 会在下载并校验后停止。详情：[packages/npm/agy-byom](packages/npm/agy-byom/README.md)。
- **macOS：** 把 `~/.local/bin` 加入 `PATH`（只需一次）：`echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc && source ~/.zshrc`。服务、hook 或 TLS 问题：[docs/TROUBLESHOOTING_MACOS.md](docs/TROUBLESHOOTING_MACOS.md)。
- **Windows：** `get.cmd` 替代了旧版 `.ps1` 安装器（源码构建使用 `install.cmd`），通过 Named Win32 Event 优雅停止正在运行的 `agy-byom serve` 进程，并把被锁定的二进制暂存为 `agy-byom.exe.old` 后再替换。旧版 `Startup\agy-byom.vbs` 会在 `install` 和 `uninstall` 时自动清理。
- **Windows 正常启动：** Windows 上 Antigravity 没有登录 shell 可读，所以安装器会把 `CLOUD_CODE_URL`、`GOOGLE_GEMINI_BASE_URL`、`AICODE_ENDPOINT_URL`、`SSL_CERT_FILE`（指向通过原生 `crypt32.dll` 导出的 Windows Root CA 证书包 `ca-bundle.pem`）以及 `GEMINI_API_KEY=agy-byom-local`（未设置密钥时）写入用户环境变量。从开始菜单、任务栏或新终端启动的 App、IDE 和 `agy` 都会走网关；原生模型照常直达 Google。你自己设置的值会保留。与 Linux/macOS 的钩子一样，这些变量只在网关运行时存在：网关启动时写入、停止时移除，所以网关未运行时打开 Antigravity，效果与未安装 agy-byom 相同。`agy-byom uninstall` 会移除这些变量；在 `agy-byom sync-antigravity` 前设置 `AGY_BYOM_NO_USER_ENV=1` 可关闭此功能。

**自更新**（经 SHA-256 校验；替换二进制、刷新插件、重新同步 Antigravity、重启服务）：

- **CLI：** `agy-byom update`，可带 `--check`、`--yes`、`--force`、`--json`。`--repo owner/repo` 可覆盖更新来源并打印警告，因为第三方二进制没有官方项目的签名。
- **Studio：** **Advanced → Version & updates** → **Check now** / **Update now**。Studio 始终使用官方仓库。
- **设置：** `update.mode`（默认 `notify`，或 `off`）和 `update.checkIntervalHours`（默认 `6`，范围 `1–168`）；`AGY_BYOM_NO_UPDATE_CHECK=1` 可关闭检查。发行版构建在 `agy-byom serve` 启动时，若已安装插件的版本不一致，会自动刷新插件。

## 使用方法

1. **打开 Antigravity。** 如果它已在运行，请**完全退出后重新打开**，以便它接入网关。
2. **打开 BYOM Studio**：从 Antigravity 的 **Plugins** 中打开，或在浏览器中访问 `http://127.0.0.1:24180/studio`（仅限本机回环访问）。
3. **连接你的模型**，在 **Connect** 标签页中：
   - **ChatGPT（Free、Plus、Pro）：** **+ Add account**（添加账号，或 **Import `~/.codex`**）→ **Fetch & add models**（获取并添加模型）。添加多个账号即可**自动轮换**；**Usage** 会显示每个账号的实时配额。
   - **Kiro：** **+ Sign in to Kiro**（Google、GitHub、AWS Builder ID 或 IAM Identity Center），复用 `kiro-cli` / Kiro IDE 的登录，或粘贴一个 `ksk_…` key，然后点 **Fetch models**。卡片会显示套餐和**实时额度用量**。
   - **任意 API 服务商：** 选择一个预设（Anthropic、OpenAI、OpenRouter、DeepSeek、Gemini、Groq 以及[更多](#通过-cli-使用)），填入 API key（自定义端点还需填 Base URL），然后点 **Fetch models** 和 **Test** / **Test tools**。
   - **本地运行时：** **Detect local** 会找到本机上运行的 **Ollama、LM Studio、vLLM 和 llama.cpp**。
4. **Save & Apply（保存并应用），然后重新加载 Antigravity。** 完全退出后重新打开，模型选择器才会加载新模型；只重新加载窗口是不够的。
5. **选择模型，开始工作。** 在**模型选择器**、**Orchestrator / Executor 设置**或 **`/swarm`** 中选择一个 `byom/...` 模型。**Models** 用于开关模型；**Usage** 显示请求、缓存命中、延迟、token 和配额。

### 通过 CLI 使用

```bash
agy-byom presets --json                               # 当前服务商预设的 key
agy-byom detect-local --add --sync --json            # 发现并添加本地运行时
agy-byom add-provider --preset openrouter --api-key-env OPENROUTER_API_KEY \
  --model anthropic/claude-sonnet-4.5 --sync --json  # 密钥通过环境变量传入，不进 shell 历史
agy-byom test-tools --provider openrouter --model anthropic/claude-sonnet-4.5 --json
agy-byom chatgpt login && agy-byom chatgpt models --add --sync
agy-byom doctor --json                               # 健康状况、同步状态、实时探测
agy-byom update --check --json                       # 检查 GitHub Releases，但不安装
agy-byom update --yes --json                         # 经 SHA-256 校验的自更新 + 插件刷新 + 重启
agy-byom export-config --format json --out config-export.json
agy-byom import-config --file config-export.json --mode merge --sync
```

运行 `agy-byom presets --json` 查看完整列表，包括 Anthropic、OpenAI、OpenRouter、AI/ML API、UnderSky、DeepSeek、Groq、Together、Fireworks、Gemini、Qwen/DashScope、Z.ai、Kimi、Kiro、Ollama、LM Studio、vLLM、llama.cpp、ChatGPT、NVIDIA、Mistral/Codestral、Cerebras、SambaNova、SiliconFlow、Novita、Hugging Face、xAI、MiniMax、OpenCode 和 Workers AI。预设没有默认模型时请提供 `--model`；Workers AI 还需提供 `--account-id`。

## 出站代理（可选）

在 **BYOM Studio → Advanced → Outbound proxy** 中设置，或在 `config.json` 的 `server` 下添加 `proxyUrl`（例如 `"proxyUrl": "http://proxy.example.net:8080"`）。支持的协议有 `http://`、`https://`、`socks5://` 和 `socks5h://`。Go 对两种 SOCKS 协议的处理相同：都由代理解析目标主机名。

该设置作用于网关共享的上游客户端和 `agy-byom chatgpt` 命令，不会配置更新器等独立客户端，也不会改动 Antigravity 自身的网络设置。配置的 URL 优先于 `HTTP_PROXY` 和 `HTTPS_PROXY`；留空则回退到 Go 的代理环境变量设置。回环目标始终直连，`NO_PROXY` 可以排除更多目标（包括主机加端口规则和 IP 段）。

**Save & Apply** 无需重启即可更新代理。手动编辑配置后，请重新加载网关配置或重启网关。代理密码在 Studio 和配置 API 中会被掩码显示，但填写后会保存在本地配置中。脱敏导出会省略整个代理设置，导入时会保留当前的本地值。

## CLI 命令

所有命令都以 `agy-byom` 为前缀：

| 命令 | 用途 |
|---|---|
| `serve` | 运行回环网关（`127.0.0.1:24180`） |
| `presets [--json]` | 列出可用的服务商预设 key |
| `settings [--proxy-url url\|--clear-proxy] [--fallback-on-statuses list] [--hide\|--unhide provider/model] [--sync] [--json]` | 查看或修改出站代理、额外的回退状态码和隐藏模型（`add-provider --hidden` 会隐藏新添加的模型） |
| `add-provider` / `detect-local [--add] [--sync]` | 非交互式添加服务商 / 扫描本地运行时（Workers AI 需 `--account-id`；没有预设的推理模型可用 `--reasoning on --efforts low,medium,high --default-effort high`） |
| `export-config` / `import-config` | 导出脱敏的 JSON/base64；以合并或替换方式导入 |
| `test-tools --provider <id>` | 按 Antigravity 的工具格式验证 function calling |
| `chatgpt <login\|status\|models\|use\|logout>` | 管理 ChatGPT OAuth 账号、账号池轮换和模型 |
| `env [--shell sh\|bash\|zsh\|fish\|powershell] [--json]` | 为 `agy` 输出环境变量（Bash：`eval "$(agy-byom env --shell bash)"`）。请使用独立终端；命令会将 `GOOGLE_API_KEY` 设为本地占位符，不会清除已有的 `GEMINI_API_KEY`。 |
| `agy [--model ...]` | 经网关路由的独立 `agy` CLI 会话 |
| `sync-antigravity [--remove] [--unlock-orchestrator] [--vscode]` | 在 App 2.0、IDE 和 CLI 上应用或移除集成 |
| `status` / `doctor [--json] [--no-picker]` / `verify [--json]` / `check-update` | 实时状态、上游探测、agy 模型选择器检查和更新检查 |
| `update [--check] [--yes] [--force] [--repo owner/repo] [--json]` | 经 SHA-256 校验的自更新、插件刷新和服务重启 |
| `install` / `uninstall [--purge]` / `install-plugin` | 管理服务、集成和 Studio 插件 |
| `mcp` | 严格只读的 stdio MCP 服务器（`byom_status`、`byom_stats`、`byom_routes`、`byom_models`） |

## 可选的 VS Code Antigravity 扩展支持

Visual Studio Code（稳定版和 Insiders）中的 `google.google-antigravity` 扩展会启动 `~/.gemini/bin/agy --hub`，并把 VS Code 启动时解析出的 shell 环境传给它。这个**默认关闭**的设置会扩展 env hook，使该环境包含网关相关变量。开启方式（任选其一）：

- **CLI：** `agy-byom install --sync --vscode` 或 `agy-byom sync-antigravity --vscode`（`--vscode=false` 为关闭）。
- **配置：** 在配置库中设置 `antigravity.vscodeExtension: true`。

完全退出 VS Code（`Cmd+Q` / `Alt+F4`）后重新打开：VS Code 只在启动时解析 shell 环境，因此 Reload Window 不够。

> [!WARNING]
> VS Code 会把解析出的环境共享给整个 Extension Host，因此其他扩展也能读取 `CLOUD_CODE_URL`、`GOOGLE_GEMINI_BASE_URL`、`AICODE_ENDPOINT_URL`、`GEMINI_API_KEY`（`agy-byom-local`）和 `SSL_CERT_FILE`。集成终端中的这些变量仍会被清除，其他 VS Code 分支（Cursor、Windsurf）也从不会被匹配。`agy` CLI 没有用于设置这些值的参数或配置项，所以环境变量是唯一的途径。

## 架构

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

技术细节、安全控制和协议不变量：[docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) 和 [docs/CROSS_PLATFORM.md](docs/CROSS_PLATFORM.md)。

## 从源码构建与参与贡献

需要 Go 1.26+。

```bash
git clone https://github.com/minhdevtry/agy-byom.git && cd agy-byom

make sync-plugin        # 把 Studio src/ 编译为 ui.html，并把 plugin/ 镜像到 internal/plugin/dist/（不含 src/）
make check              # gofmt、Studio i18n 检查、插件 diff、go vet、JS + shell 语法检查
make cross              # 交叉编译发行版二进制 + SHA256SUMS.txt，输出到 dist/
```

要构建并运行你的本地检出，见*快速开始 → 1. 安装*中的**从源码运行**。`make cross` 会自动运行 `make sync-plugin`。升级二进制后，请重新运行 `agy-byom install`（或 `agy-byom sync-antigravity`），用新代码重新生成 shell hook。

**欢迎提交 Pull Request**：服务商预设、协议修复、诊断和 UI 改进都可以。

1. Fork 本仓库，并从 `main` 创建分支。
2. 提交 pull request 前运行 `make sync-plugin && make check && go test -race -count=1 ./...`。
3. 保持 pull request 聚焦；涉及协议、认证或同步的改动请附带测试。

报告 bug（GitHub、邮件或通过你的 AI agent），见 [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md) 和 [LLM_GUIDE.md](LLM_GUIDE.md)。

## 贡献者

感谢每一位贡献代码、诊断信息和 bug 报告的人。社区在不断壮大，每一份贡献都会出现在这里。

<a href="https://github.com/minhdevtry/agy-byom/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=minhdevtry/agy-byom" alt="agy-byom 贡献者" />
</a>

<sub>头像墙由 [contrib.rocks](https://contrib.rocks) 生成，只列出有提交记录的人。问题报告者和评审者的致谢见下文。</sub>

想加入他们？请阅读[从源码构建与参与贡献](#从源码构建与参与贡献)；小修复、文档和 bug 报告都算数。

<details>
<summary><strong>谁做了什么</strong></summary>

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
- [enderzcx](https://github.com/enderzcx) — 超大 Cloud Code 请求体的流式转发 ([PR #104](https://github.com/minhdevtry/agy-byom/pull/104))
- [niyyistorm](https://github.com/niyyistorm) — “Off”思考级别 ([PR #107](https://github.com/minhdevtry/agy-byom/pull/107))
- [SUGirlBae](https://github.com/SUGirlBae) — 原生 Gemini 方言 ([PR #118](https://github.com/minhdevtry/agy-byom/pull/118))
- [aabbfa](https://github.com/aabbfa) — API key 网关测试 ([PR #103](https://github.com/minhdevtry/agy-byom/pull/103))
- [kang49](https://github.com/kang49) — Windows CA 证书包确认 ([PR #111](https://github.com/minhdevtry/agy-byom/pull/111))
- [null000000000](https://github.com/null000000000) — Windows CA 证书包诊断 ([PR #98](https://github.com/minhdevtry/agy-byom/pull/98))
- [JIUSHIQINGSHAN](https://github.com/JIUSHIQINGSHAN) — `HTTP_PROXY` upstream transport proposal and regression test ([PR #38](https://github.com/minhdevtry/agy-byom/pull/38))
- [khoalx18](https://github.com/khoalx18) — OpenCode Go `MissingSessionID` diagnosis ([Issue #31](https://github.com/minhdevtry/agy-byom/issues/31))
- [NVUAcademy](https://github.com/NVUAcademy) — Windows PowerShell 5.1 installer diagnosis ([Issue #34](https://github.com/minhdevtry/agy-byom/issues/34))
- [truongtv22](https://github.com/truongtv22) — opt-in VS Code Antigravity extension routing ([PR #53](https://github.com/minhdevtry/agy-byom/pull/53))
- [jinfeng0109](https://github.com/jinfeng0109) — `/fork` BYOM model-picker regression report ([#52](https://github.com/minhdevtry/agy-byom/issues/52))

</details>

## 作者、联系方式与许可证

- **作者与维护者：** [minhdevtry](https://github.com/minhdevtry)（`https://github.com/minhdevtry`）· Facebook：[facebook.com/minhdevtry](https://facebook.com/minhdevtry)
- **没有 GitHub 账号也能报告 bug：** 发邮件至 `minhdevtry+bug@gmail.com`，见 [docs/BUG_REPORTING.md](docs/BUG_REPORTING.md)
- **分发：** 在 [GitHub Releases](https://github.com/minhdevtry/agy-byom/releases) 提供预编译的 Linux、macOS 和 Windows 二进制及 `SHA256SUMS.txt`；依据 MIT 许可证可自由使用、修改、打包和再分发（须保留原始版权声明和许可证文件）。
- **许可证：** [MIT](LICENSE)
