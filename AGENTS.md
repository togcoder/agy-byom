## Agent skills

### Issue tracker

Issues and external PRs are tracked in GitHub (`minhdevtry/agy-byom` via `gh` CLI), with PRs enabled as a triage surface. See `docs/agents/issue-tracker.md`.

### Triage labels

Uses the five default triage labels (`needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`). See `docs/agents/triage-labels.md`.

### Domain docs

Single-context repo (`GLOSSARY.md` and `docs/adr/` at the repo root). See `docs/agents/domain.md`.

## Codebase pointers

- Architecture & module map → `docs/ARCHITECTURE.md`.
- Editing `plugin/` → run `make sync-plugin` to mirror `internal/plugin/dist/`; run `agy-byom install-plugin --source ./plugin` to sync local Antigravity.
- Editing model catalog / routing / IDE sync → review `internal/server/cloudcode.go`, `internal/router/router.go`, and `internal/antigravity/settings.go` together.
- Editing subagent detection or model discovery → review `internal/protocol/anthropic.go`, `internal/server/api.go`, `internal/auth/codex.go`, and `plugin/sidecars/byom_studio/src/ui.tmpl.html` together.
- Reviewing diffs → enforce `CODING_STANDARDS.md`.
- Before committing → run `make check` and `go test -race -count=1 ./...`.
