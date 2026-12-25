#!/usr/bin/env bash
set -euo pipefail

# Generate cmd/agy-byom/rsrc_windows_amd64.syso with Windows PE VERSIONINFO
# stamped from internal/version/version.go (single source of truth).
# Uses `go run` with a pinned version so go.mod stays dependency-free.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"

VERSION="$(sed -n 's/^const Version = "\([^"]*\)"/\1/p' "$ROOT/internal/version/version.go")"
if [[ ! "$VERSION" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)(-.*)?$ ]]; then
  echo "error: could not parse semver Version from internal/version/version.go (got '$VERSION')" >&2
  exit 1
fi
FILE_VERSION="${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.${BASH_REMATCH[3]}.0"

TMP_JSON="$(mktemp)"
trap 'rm -f "$TMP_JSON"' EXIT

python3 - "$ROOT/cmd/agy-byom/winres/winres.json" "$TMP_JSON" "$VERSION" "$FILE_VERSION" <<'PY'
import json, sys
src, dst, ver, fver = sys.argv[1:]
with open(src, "r", encoding="utf-8") as f:
    data = json.load(f)
vblock = data["RT_VERSION"]["#1"]["0000"]
vblock["fixed"]["file_version"] = fver
vblock["fixed"]["product_version"] = fver
info = vblock["info"]["0409"]
info["FileVersion"] = fver
info["ProductVersion"] = ver
with open(dst, "w", encoding="utf-8") as f:
    json.dump(data, f, indent=2)
PY

GO_WINRES_VERSION="${GO_WINRES_VERSION:-v0.3.3}"
(
  cd "$ROOT"
  go run "github.com/tc-hib/go-winres@${GO_WINRES_VERSION}" make \
    --in "$TMP_JSON" \
    --out "$ROOT/cmd/agy-byom/rsrc" \
    --arch amd64
)
echo "Generated cmd/agy-byom/rsrc_windows_amd64.syso (ProductVersion=$VERSION, FileVersion=$FILE_VERSION)"
