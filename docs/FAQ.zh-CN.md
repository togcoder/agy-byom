# 常见问题与疑难解答

**从这里开始：** 运行 `agy-byom doctor`。它会检查网关、Antigravity 的同步状态，并实时探测每个服务商，通常在你读下面的内容之前就能指出原因。想找安装步骤？请看[快速开始](../README.zh-CN.md#快速开始)。

各平台的说明见 [TROUBLESHOOTING_MACOS.md](TROUBLESHOOTING_MACOS.md)（英文）和 [CROSS_PLATFORM.md](CROSS_PLATFORM.md)（英文）。

## 我的模型没有显示

这是最常见的问题。按你查看的位置选择对应的情况。

### 在 Antigravity App 或 IDE 中

0. 运行 `agy-byom fix` 自动修复可以安全修复的问题，然后运行 `agy-byom verify`（两者都需要 agy-byom v1.5.7 或更新版本；单独的 `verify` 从 v1.5.6 起可用）。对于 App 和 IDE，它会显示正在运行的 `language_server` 是否拿到了网关 URL（Linux）、是否向网关请求了模型目录、Google 是否有响应，以及添加了多少个 BYOM 条目；对于 CLI，它会直接调用 `agy models`。它会给出最可能的修复方法。
1. 运行 `agy-byom doctor`，查看 `[Antigravity ...]` 开头的行。`pending=0` 和 `inSync=true` 表示设置已生效。如果 `pending` 大于 0，运行 `agy-byom sync-antigravity`。
2. 确认模型已启用且未被隐藏：`agy-byom settings` 会列出隐藏的模型，`agy-byom settings --unhide <provider>/<model>` 可以让它重新显示。隐藏的模型仍然可以路由，但永远不会出现在模型选择器中。
3. 完全退出 Antigravity 后重新打开。仅重新加载窗口是不够的，因为 shell hook 只在应用启动时读取。
4. 从桌面启动器，或在安装之后新打开的终端中启动 Antigravity。macOS 用户请看 [TROUBLESHOOTING_MACOS.md 第 4 节](TROUBLESHOOTING_MACOS.md#4-antigravity-ide-29-requests-are-not-routed-stale-shell-hook)。
5. 在普通的 Visual Studio Code 中使用 Antigravity 扩展？该支持默认关闭：请看[可选的 VS Code Antigravity 扩展支持](../README.zh-CN.md#可选的-vs-code-antigravity-扩展支持)。

### 在 `agy` CLI 中（`/model` 或 `agy models` 没有 `byom/...` 条目）

CLI 根据环境变量中的网关 URL 构建模型列表，而只有 Antigravity App/IDE 会自动获得该变量。两种方法任选其一：

- 用 `agy-byom agy` 启动 CLI（需要 agy-byom v1.5.5 或更新版本），或
- 在 shell 配置文件中导出以下变量，让直接运行的 `agy` 也能生效：

```bash
export CLOUD_CODE_URL="http://127.0.0.1:24180"
export GOOGLE_GEMINI_BASE_URL="http://127.0.0.1:24180"
export AICODE_ENDPOINT_URL="http://127.0.0.1:24180"
```

在 `agy` 1.5.30 及更新版本上，你还需要 agy-byom v1.5.4 或更新版本，它会写入新的设置格式。升级后运行 `agy-byom sync-antigravity`。

### `api key is required for Google AI backend`

该问题在 [#62](https://github.com/minhdevtry/agy-byom/issues/62) 中被报告，场景是在直接运行的 CLI 上使用原生 Orchestrator 搭配 BYOM Executor。这是 `agy` 内部的检查，网关并不校验 key。报告者通过导出任意非空的占位值解决了问题：

```bash
export GOOGLE_API_KEY="agy-byom-local"
```

同一报告还提醒不要在这种配置下使用 `GEMINI_API_KEY`，据称它会把 CLI 切换到 API key 模式，并移除原生 Orchestrator 那一行。这一点我们还没有亲自复现。

### 缺少某个 ChatGPT 模型（例如 GPT-6.3 Astra）

agy-byom 只列出 ChatGPT 为你的账号报告的模型。运行 `agy-byom chatgpt models`：如果模型在列表中，用 `agy-byom chatgpt models --add --sync` 添加它并重启 Antigravity；如果不在，说明你的账号或套餐暂时还不提供该模型（有多个账号时，可以试试 `--account <id>`）。参见 [#63](https://github.com/minhdevtry/agy-byom/issues/63)。

### 在 `agy` CLI 中执行 `/fork` 后模型消失

在 [#52](https://github.com/minhdevtry/agy-byom/issues/52) 中跟踪。fork 出来的对话会把请求直接发给 Google，完全不经过网关，所以 agy-byom 根本看不到这些请求；这看起来是 `agy` 自身的 fork 逻辑。临时解决办法：在 fork 出来的对话中重新选择 BYOM 模型。

## 已登录 ChatGPT，如何另外添加使用 API 密钥的网关？

请使用新的服务商 ID。复用已有 ID 会更新原来的配置。把网关签发的密钥放入环境变量 `TEAM_GATEWAY_KEY`，将示例中的网址和模型 ID 换成实际值。保留原有的 ChatGPT 登录配置，不要把 OAuth 令牌或其他服务商的请求头复制到新配置中。

```bash
agy-byom add-provider --id team-gateway --base-url https://gateway.example/team/v1 \
  --api openai-compatible --auth bearer --api-key-env TEAM_GATEWAY_KEY \
  --model example-model
```

根据网关支持的协议选择对应的参数。使用上面的基础网址时，在 BYOM Studio 中点击 **Test** 会向下表中的路径发送 POST 请求。

| `--api` | `--auth` | 请求路径 |
| --- | --- | --- |
| `openai-compatible` | `bearer` | `/team/v1/chat/completions` |
| `openai-responses` | `bearer` | `/team/v1/responses` |
| `anthropic-messages` | `apiKey` | `/team/v1/messages` |

遇到 404 时先检查基础路径和协议。遇到 401 时检查网关密钥和认证方式。`--api-key-env` 可以避免密钥出现在命令行中，CLI 仍会将密钥[保存在本机](../PRIVACY.md)。

## 请求失败

### HTTP 400，提到 tool call、tool ID 或 thought signature

通常是服务商配置了错误的 API 方言（`openai-compatible`、`openai-responses` 或 `anthropic-messages`），或者该服务商对 tool call 格式要求严格。运行 `agy-byom test-tools --provider <id> --model <model>` 检查 function calling。网关在遇到两次请求级拒绝后会有意停止，而不是尝试所有 fallback（见英文的 [ADR 0003](adr/0003-payload-error-fallback-cap.md)），因此 400 会很快返回，而不是在一长串重试之后。

### 服务商返回 401 或 403

key 错误、已过期，或者没有该模型的访问权限。`agy-byom doctor` 会实时探测每个模型，并显示哪一个失败。添加服务商时建议使用 `--api-key-env <VAR>`，这样 key 不会留在 shell 历史中。

### 遇到 402、403 或 404 时没有触发 fallback

默认情况下，网关只在网络错误、`5xx`、`408`、`429` 和上下文溢出时触发 fallback。可以用 `agy-byom settings --fallback-on-statuses 402,403` 添加更多状态码（接受具体状态码、`4xx`、`5xx` 或 `any`；请求级的 400 类错误仍按上文所述受次数限制）。

### 让故障转移限制在一组密钥或模型内（回退池）

默认情况下，所有模型共用 `routing.fallbackOrder`，之后是其余已启用的模型。要把某一组单独隔开，请在 `config.json` 的 `routing.fallbackPools` 中添加，或在 **BYOM Studio → More → Routing → Fallback pools** 中设置：

```json
"fallbackPools": {
  "carbon": { "models": ["paid-1/gemini-4-carbon", "paid-2/gemini-4-carbon"] }
}
```

- 仅当 `routing.fallbackEnabled` 开启时才会回退。
- 每一项都写成 `provider/model-id`。单独的模型 ID 和别名会被忽略，`agy-byom doctor` 会报告它们。
- 一个模型只能属于一个池。
- 除非设置 `"isolated": false`，否则池是隔离的：当请求的主模型在池内时，只尝试池内成员。设为 `false` 时，先尝试池内成员，再按全局顺序继续。
- 隔离只作用于回退。路由规则（tier、subagent、多模态改道）仍然决定主模型，再由主模型决定使用哪个池。

### 我在公司代理后面

设置 `agy-byom settings --proxy-url http://proxy.example.net:8080`。回环地址始终直连，会遵循 `NO_PROXY`，未设置 URL 时则使用 `HTTP_PROXY`/`HTTPS_PROXY`。详情：[出站代理（可选）](../README.zh-CN.md#出站代理可选)。

## 安装、更新与卸载

### 添加 `gemini-native` 服务商后退回旧版本

1.5.13 及更早版本不认识 `gemini-native` 方言，会拒绝整个配置，导致所有服务商都无法加载。降级前请先备份，再编辑 `config.json`（Linux 在 `~/.config/agy-byom/`，macOS 在 `~/Library/Application Support/agy-byom/`，Windows 在 `%AppData%\agy-byom\`）。对每个 `gemini-native` 服务商，要么删除它，要么（Google AI Studio）改为：

```json
"api": "openai-compatible",
"auth": "bearer",
"baseUrl": "https://generativelanguage.googleapis.com/v1beta/openai"
```

如果已经降级，做同样的修改后重新启动网关即可。

### `agy-byom: command not found`

把 `~/.local/bin` 加入 `PATH`。macOS 上请看 [TROUBLESHOOTING_MACOS.md 第 2 节](TROUBLESHOOTING_MACOS.md#2-agy-byom-command-not-found-after-installing)。

### Windows 安装程序在读取 `SHA256SUMS` 时失败

已在 v1.5.3 修复（[#34](https://github.com/minhdevtry/agy-byom/issues/34)）。重新运行 [README](../README.zh-CN.md#安装与更新) 中的 `npx.cmd -y agy-byom@latest install` 或 `get.cmd` 备选命令获取最新安装程序（`.ps1` 安装程序已替换为 `get.cmd` / `install.cmd`）。

### `agy-byom check-update` 报 403 或 "update check failed"

GitHub 会按 IP 地址限制匿名 API 调用的频率。这无害，过一段时间会自行恢复。设置 `AGY_BYOM_NO_UPDATE_CHECK=1` 可以关闭该检查。

### agy-byom 会修改我的 Antigravity 安装吗？如何卸载？

它从不修改 Antigravity 自身的文件。它只会向 Antigravity 的 `settings.json` 文件写入模型条目，并添加一个 shell hook 和一个插件文件夹。`agy-byom uninstall` 会撤销这些改动，`agy-byom uninstall --purge` 还会删除你的 vault、遥测数据和插件。各操作系统的默认文件位置见 [CROSS_PLATFORM.md](CROSS_PLATFORM.md)。

## 仍未解决？

运行 `agy-byom doctor --json`，并按照 [BUG_REPORTING.md](BUG_REPORTING.md)（英文）操作：其中列出了需要附带的信息，以及在提交 issue 之前如何隐去密钥等敏感信息。
