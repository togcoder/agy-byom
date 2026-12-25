# Coding standards

Review checklist: apply every rule to the diff under review.

## Protocol translator sibling parity

Files: `internal/protocol/openai.go`, `responses.go`, `translate_req.go`, `translate_resp.go`.

- Apply each behavior change to every sibling translator that shares the path.
- Empty or malformed SSE streams error cleanly (typed error, no silent success).
- Unsupported media (images, audio, files) degrades to text notes describing the omission.

## OAuth callback server hardening

Files: `internal/auth/siwc.go`, `internal/auth/kiro_signin.go`, `internal/server/kiro_signin.go`.

- Callback `http.Server` sets `ReadHeaderTimeout`.
- Callback handler accepts `GET` only, validates a loopback `Host`, and sends `Cache-Control: no-store`.
- Browser-open failure falls back to printing the URL for headless use.
- State tokens are single-use, with cancel and expiry guards on the waiting flow.

## CLI & Gateway parity

Files: `cmd/agy-byom/`, `internal/server/api.go`.

- Every subcommand handles `--help`.
- `--json` mode emits JSON errors and exits non-zero on failure.
- CLI config mutations call `notifyGatewayReload` → `POST /api/v1/reload` so a running gateway picks up changes.
- New gateway API behavior gets matching CLI coverage (and vice versa).

## Tests & mock seams

- Cross-platform tests: construct absolute paths with `filepath.Join(t.TempDir(), ...)` and match `%q`-formatted paths with `strconv.Quote` rather than hardcoded POSIX literals.
- Query/parser stubs (e.g. `kiroSQLiteQuery`): assert the query contract (column count, separator, or required columns) instead of returning canned rows unconditionally.

## Automated gate

Run before committing; both must pass:

- `make check` — `gofmt -l .` empty, `node scripts/build_studio.mjs --check` (Studio build and i18n keys), `diff -ru --exclude=src plugin internal/plugin/dist` empty, `go vet ./...`, JS and shell syntax checks, `tests/get_checksum_test.sh`.
- `go test -race -count=1 ./...`