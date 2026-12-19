#!/usr/bin/env bash
# tests/site/run.sh — the site-configuration parity suite on the neutral fixture of tests/site/fixture/.
#
# The fixture is a site that once patched the bash hive (hive.patch, coord-settings.json.patch, its own
# creed) and now configures the Go hive instead (site/: hive.conf, text/*.md, coord-settings.local.json).
# This builds the patched bash skill from skill/ of this checkout and runs tests/site/parity.sh against
# the Go stage HIVE_SKILL_DIR names. Without a Go stage there is nothing to compare: it says so and
# passes. A real site runs tests/site/parity.sh itself with its own patches, files and cases.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
FIX="$ROOT/tests/site/fixture"
GO_STAGE="${HIVE_SKILL_DIR:-}"
if [ -z "$GO_STAGE" ] || [ "$(readlink -f "$GO_STAGE")" = "$(readlink -f "$ROOT/skill")" ] || [ "$(head -c 2 "$GO_STAGE/hive" 2>/dev/null)" = '#!' ]; then
  echo "site: HIVE_SKILL_DIR names no compiled hive (a Go stage, 'hive install --stage <dir>'): nothing to compare, skipped"
  exit 0
fi

W="$(mktemp -d)"
trap 'rm -rf "$W"' EXIT
cp -a "$ROOT/skill" "$W/bash"
( cd "$W/bash" && for p in "$FIX/hive.patch" "$FIX/coord-settings.json.patch"; do
    git apply -p1 "$p" || { echo "site: $p no longer applies to skill/ of this checkout" >&2; exit 2; }
  done ) || exit 2
cp "$FIX/site/text/coord.creed.md" "$W/bash/coord-creed.md"
bash "$ROOT/tests/site/parity.sh" --bash "$W/bash" --go "$GO_STAGE" --site "$FIX/site" --cases "$FIX/cases"
