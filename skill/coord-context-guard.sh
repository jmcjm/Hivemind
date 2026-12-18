#!/usr/bin/env bash
# coord-context-guard.sh — Stop hook of the COORDINATOR session, wired in coord-settings.json only
# (drones never load that file).
#
# The coordinator runs with auto-compaction (coord-settings.json). Compaction keeps a summary, and
# what a summary drops is exactly the running state: which drone was told what, what waits on the
# user. That state belongs outside the conversation before the compaction comes, so once the context
# passes HIVE_COORD_WARN_TOKENS (default 330000) this hook blocks ONE
# end of turn per epoch and asks for the save. An epoch ends when the context falls back under the
# threshold — i.e. after the compaction — and then the guard arms again.
#
# The context size is the input of the last main-thread API call, read from the transcript by
# ctx_size.py (next to this script). A synthetic entry (an API error) is skipped there: read as 0 it
# would end the epoch and warn twice.
# The payload is read from stdin by Python itself, never passed as an argument: it carries the last
# assistant message, and one over 128 KB (MAX_ARG_STRLEN) would not even start the interpreter.
# The margin: a 400000 window leaves an effective window of 380000 (Claude Code's debug log:
# "autocompact: ... effectiveWindow=380000") and compacts below that. Compaction strikes mid-turn,
# the guard only at the end of one — so the warning sits a whole large turn (~40-50k) under it.
#
# Settings: HIVE_COORD_WARN_TOKENS (threshold), HIVE_COORD_GUARD_NOTIFY=0 (no desktop notification),
# HIVE_COORD_GUARD_MSG (the reason text; {k} is replaced by the context size in thousands, {front} by
# the session's front — HIVE_FRONT, which coord-start sets — or 'default').
set -uo pipefail

[ -n "${HIVE_DRONE:-}" ] && exit 0                 # never in a drone, whatever loaded this file
HIVE_DIR="${HIVE_DIR:-$HOME/.herdr-hive}"
STATE="$HIVE_DIR/.context-guard"
python3 - "$STATE" "${HIVE_COORD_WARN_TOKENS:-330000}" "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" 3<&0 <<'PY'
import json, os, subprocess, sys, tempfile
state, warn = sys.argv[1], sys.argv[2]
sys.dont_write_bytecode = True     # no __pycache__ in the skill directory
sys.path.insert(0, sys.argv[3])
from ctx_size import last_context      # the measurement, shared with drone-context-guard.sh
try:
    with os.fdopen(3) as f:
        d = json.loads(f.read() or '{}')
except Exception:
    sys.exit(0)
if not isinstance(d, dict):
    sys.exit(0)
if d.get('stop_hook_active'):          # this stop was already held once — never loop
    sys.exit(0)
path, sid = d.get('transcript_path') or '', d.get('session_id') or ''
try:
    warn = int(warn)
except ValueError:
    warn = 330000
if not path or not os.path.isfile(path):
    sys.exit(0)

def save(st):
    """Atomic for several coordinators (one per front) ending turns at the same moment: each writes its
    own temporary file, where a shared 'state.tmp' could be replaced under another and fail the hook.
    Two read-modify-writes in the same instant can still drop the other's entry; that costs at most
    one repeated warning."""
    fd, tmp = tempfile.mkstemp(dir=os.path.dirname(state) or '.', prefix='.context-guard.')
    try:
        with os.fdopen(fd, 'w') as f: json.dump(st, f)
        os.replace(tmp, state)
    except Exception:
        try: os.unlink(tmp)
        except OSError: pass

tokens = last_context(path)
if tokens is None:
    sys.exit(0)
try:
    with open(state) as f:
        st = json.load(f)
except Exception:
    st = {}
if tokens < warn:
    # Under the threshold: a new epoch (after a compaction, or a fresh session) — arm again.
    if st.get(sid):
        st.pop(sid, None)
        save(st)
    sys.exit(0)
if st.get(sid):                        # already warned in this epoch
    sys.exit(0)
st[sid] = tokens
save(st)
k = f"{tokens // 1000}"
msg = os.environ.get('HIVE_COORD_GUARD_MSG') or (
    "Context ~{k}k — auto-compaction is close. Save the coordinator state now (drones in flight, "
    "what each was told, open questions, decisions pending from the owner) wherever you keep it, "
    "and only then end the turn.")
front = os.environ.get('HIVE_FRONT') or 'default'
print(json.dumps({"decision": "block", "reason": msg.replace('{k}', k).replace('{front}', front)},
                 ensure_ascii=False))
if os.environ.get('HIVE_COORD_GUARD_NOTIFY', '1') != '0':
    try:
        subprocess.run(['notify-send', '-a', 'hive', f'Coordinator context ~{k}k',
                        'Auto-compaction is near; the coordinator was asked to save its state.'],
                       timeout=5, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    except Exception:
        pass
PY
exit 0
