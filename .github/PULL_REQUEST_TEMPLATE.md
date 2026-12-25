## Summary

<!-- Describe what this PR changes and why. -->

## Related Issues

<!-- e.g., Fixes #123, Closes #456 -->

## Type of Change

- [ ] Bug fix (non-breaking change that fixes an issue)
- [ ] New feature (non-breaking change that adds functionality)
- [ ] Documentation / Community files
- [ ] Refactor / Tests / CI

## Checklist

- [ ] My changes follow [`CODING_STANDARDS.md`](CODING_STANDARDS.md).
- [ ] `make check` passes locally.
- [ ] `go test -race -count=1 ./...` passes locally.
- [ ] If I edited `plugin/`, I ran `make sync-plugin` and verified `internal/plugin/dist/` matches.
- [ ] I added or updated tests for the changed behavior.
- [ ] I updated relevant docs/READMEs if user-facing behavior or CLI flags changed.
- [ ] No API keys, OAuth tokens, personal emails, or raw local configs are included in this PR.

## Test Notes

<!-- Paste key command outputs or manual verification notes (OS, Antigravity version, etc.). -->
