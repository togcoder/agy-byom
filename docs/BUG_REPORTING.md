# Reporting bugs in agy-byom

Found something broken? This guide gets your report to the maintainer fast — with or without a GitHub account. Back to the [README](../README.md) · [Tiếng Việt README](../README.vi.md).

## 1. Update first

A newer release often already fixes the symptom:

```bash
agy-byom check-update
```

If an update is available, re-run the installer (it updates in place):

```bash
# macOS / Linux
curl -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.sh | bash

# Windows (recommended; avoids PowerShell npx.ps1 ExecutionPolicy blocks)
npx.cmd -y agy-byom@latest install

# Windows (Command Prompt fallback, no Node.js)
curl.exe -fsSL https://raw.githubusercontent.com/minhdevtry/agy-byom/main/get.cmd -o "%TEMP%\agy-byom-get.cmd" && "%TEMP%\agy-byom-get.cmd"
```

## 2. What to include

- OS and architecture (e.g. `macOS 14.7 arm64`, `Ubuntu 24.04 x86_64`).
- `agy-byom --version`, and whether you use the Antigravity **Desktop App** or the **IDE**.
- Install origin from `agy-byom doctor --json` → `build.origin`: `release` (official binary) vs `source` (self-built).
- The exact error — the **Copy debug info** button in BYOM Studio produces an ideal redacted payload — plus steps to reproduce.

**Redaction checklist — remove before sharing anything:**

- [ ] API keys and `ksk_…` tokens
- [ ] OAuth access/refresh tokens and cookies
- [ ] Passwords and SSH keys
- [ ] Personal email addresses and private hostnames/paths
- [ ] Unrelated files, chats, or prompt contents

`agy-byom doctor --json` already masks every API key and token, so its output is safe to attach after a quick scan.

## 3. Four ways to report

### Option 0 — `agy-byom report` (recommended)

```bash
agy-byom fix      # repairs what is safe to repair (service, sync, plugin, dangling fallback entries)
agy-byom report   # prepares a redacted report if something is still broken
```

`report` saves a Markdown file under `reports/` next to your config vault and prints a pre-filled GitHub issue link and a `mailto:` link. **Nothing is sent by agy-byom.** The report leaves out API keys, tokens, provider names, base URLs, model IDs, e-mail addresses and your home path; read it before you send it.

### Option 1 — GitHub issue (fastest if you have an account)

Use the [bug report template](https://github.com/minhdevtry/agy-byom/issues/new?template=bug_report.md), or with the `gh` CLI:

```bash
gh issue create --repo minhdevtry/agy-byom --title "<title>" --body "<body>"
```

### Option 2 — Email (no GitHub, no git needed)

Send to **`minhdevtry+bug@gmail.com`**:

- **Subject:** include `agy-byom`, e.g. `[agy-byom][bug] <summary> (v<version>, <os>/<arch>)`
- **Body:** start with `Repository: minhdevtry/agy-byom`, then your scenario, environment, redacted diagnostics, and repro steps.

### Option 3 — Ask your Antigravity AI agent

Just describe the problem to your AI assistant in Antigravity. The bundled `agy-byom` skill follows [LLM_GUIDE.md](../LLM_GUIDE.md): it diagnoses your setup, checks for updates, redacts all secrets, and drafts a GitHub issue or an email for you. It is **strictly opt-in** — nothing is collected or sent without your explicit approval of the full draft, and personal or sensitive data is never included.