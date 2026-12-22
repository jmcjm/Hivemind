#!/usr/bin/env bash
# tests/go.sh — every Go test of the module, as 'go test ./...' runs them. The tests of internal/cli
# mostly wait on commands they start, and set environment variables, so t.Parallel is closed to them:
# each one runs in a process of its own, several at a time.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/.." && pwd)"
. "$ROOT/tests/lib/parallel.sh"
cd "$ROOT" || exit 2
T="$(mktemp -d)" || exit 2
trap 'rm -rf "$T"' EXIT

rest="$(go list ./...)" && rest="$(grep -v '/internal/cli$' <<<"$rest")" || { echo "cannot list the packages" >&2; exit 2; }
go test -c -o "$T/cli.test" ./internal/cli || exit 1
# What those tests build for themselves, built once here: with a cold cache each process would compile it all.
mkdir "$T/bin" && go build -o "$T/bin/" ./cmd/hive ./tests/fakes/codex ./tests/fakes/opencode &&
  CGO_ENABLED=0 go build -o "$T/bin/" ./cmd/hive || exit 1
names="$(cd internal/cli && "$T/cli.test" -test.list .)" && [ -n "$names" ] || { echo "no tests in internal/cli" >&2; exit 2; }

others() { go test -count=1 $rest; }
one() {  # one <test of internal/cli>
  local start=$SECONDS
  if (cd internal/cli && "$T/cli.test" -test.paniconexit0 -test.timeout=10m "-test.run=^$1\$") >"$T/$1.log" 2>&1; then
    printf 'ok  \tinternal/cli %s\t%ss\n' "$1" "$((SECONDS - start))"
  else
    cat "$T/$1.log"; echo "FAIL internal/cli $1"; return 1
  fi
}
run() { if [ "$1" = others ]; then others; else one "$1"; fi; }
parallel 12 run others $names
