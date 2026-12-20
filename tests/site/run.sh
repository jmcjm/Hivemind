#!/usr/bin/env bash
# tests/site/run.sh — the site-configuration suite on the neutral fixture of tests/site/fixture/.
#
# The fixture is a site that configures hive (site/: hive.conf, text/*.md, coord-settings.local.json)
# with its own boundary blocks and briefs (cases/). expected/ is what that site's drones and
# coordinator are given, recorded from the bash hive patched the way the site once patched it, and
# matched by the compiled hive since. This runs tests/site/parity.sh against the stage HIVE_SKILL_DIR
# names. A real site runs tests/site/parity.sh itself with its own files, cases and recording.
set -uo pipefail

ROOT="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")/../.." && pwd)"
. "$ROOT/tests/lib/env.sh"
FIX="$ROOT/tests/site/fixture"
STAGE="$(hive_skill_dir "$ROOT")" || exit 2
bash "$ROOT/tests/site/parity.sh" --go "$STAGE" --site "$FIX/site" --cases "$FIX/cases" --expected "$FIX/expected"
