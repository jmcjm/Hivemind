#!/usr/bin/env bash
# tests/clickup/run-go.sh — runs tests/clickup/test-clickup.sh in Go mode against this checkout:
# builds cmd/hive with CGO_ENABLED=0, writes its test stage with 'hive install --stage' into a
# throwaway directory and points the suite at it. The suite builds hive-clickup and fakecu itself
# (or takes HIVE_CLICKUP_BIN / HIVE_CLICKUP_FAKE_BIN). Exit status: the suite's.
set -uo pipefail

HERE="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
ROOT="$(cd "$HERE/../.." && pwd)"
W="$(mktemp -d)"
trap 'rm -rf "$W"' EXIT

(cd "$ROOT" && CGO_ENABLED=0 go build -o "$W/hive" ./cmd/hive) || { echo "cannot build hive" >&2; exit 2; }
"$W/hive" install --stage "$W/stage" || { echo "cannot write the test stage" >&2; exit 2; }
HIVE_SKILL_DIR="$W/stage" bash "$HERE/test-clickup.sh"
