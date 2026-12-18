#!/usr/bin/env bash
# drone-context-guard.sh <drone-dir> — the drone's context guard, run by drone-ping.sh at every end
# of a drone's turn (Stop hook payload on stdin). A soft limit, not a hard one: it catches a
# coordinator that piles task after task onto one drone. Drones do not compact (drone-settings.json),
# so a drone grows until the model's window is full; Claude Code does not stop it at any smaller
# window while compaction is off.
#
# When the turn ends with the context over the limit for the first time, the guard prints a Stop
# hook "block" decision: the drone finishes its current step, writes report.md with STATUS: BLOCKED
# and a handoff, and ends its turn. drone-ping.sh then sends coord the letter that names the limit.
# A drone that has already reported its task (report.md newer than brief.md) is not held: the
# warning is only recorded, and its letter names the limit next to the report's status.
# The coordinator answers with 'hive ctx <drone> allow [<limit>|off]' (the drone goes on) or kills
# the drone and gives the handoff to a successor.
#
# The limit: meta.json "ctx_limit" ("off" or a token count; set by 'hive ctx allow' or a brief's
# 'Context:' line at 'hive task'), else HIVE_DRONE_WARN_TOKENS, else 600000.
# One warning per limit: a raised limit arms again at its new value. A context back under the limit
# (a /clear) arms the same limit again.
# State, <drone-dir>/.ctx-guard (JSON): tokens (the context at the last turn end), limit,
# warned_at (the limit last warned about), pending (warned, the letter naming the limit not sent
# yet), held (the turn end was held for a handoff; false when the task was already reported).
# The context size comes from ctx_size.py next to this script.
set -uo pipefail

dir="${1:?usage: drone-context-guard.sh <drone-dir>}"
python3 - "$dir" "${HIVE_DRONE_WARN_TOKENS:-600000}" "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" 3<&0 <<'PY'
import json, os, sys, tempfile
dirname, default, here = sys.argv[1:4]
sys.dont_write_bytecode = True     # no __pycache__ in the skill directory
sys.path.insert(0, here)
from ctx_size import last_context

try:
    with os.fdopen(3) as f:
        d = json.loads(f.read() or '{}')
except Exception:
    sys.exit(0)
if not isinstance(d, dict):
    sys.exit(0)
path = d.get('transcript_path') or ''
if not path or not os.path.isfile(path):
    sys.exit(0)

def load(p):
    try:
        with open(p) as f:
            v = json.load(f)
        return v if isinstance(v, dict) else {}
    except Exception:
        return {}

def tokens_of(v):
    """'off' -> None; '600000', '600k', '1m' -> an int; anything else -> ValueError."""
    s = str(v).strip().lower()
    if s == 'off':
        return None
    mult = {'k': 1000, 'm': 1000000}.get(s[-1:], 1)
    n = int(s[:-1] if mult > 1 else s) * mult
    if n <= 0:
        raise ValueError(s)
    return n

def reported(dirname):
    """The task's report is written: report.md exists and is not older than brief.md."""
    try:
        r = os.stat(os.path.join(dirname, 'report.md')).st_mtime_ns
    except OSError:
        return False
    try:
        return r >= os.stat(os.path.join(dirname, 'brief.md')).st_mtime_ns
    except OSError:
        return True

meta = load(os.path.join(dirname, 'meta.json'))
try:
    limit = tokens_of(meta.get('ctx_limit') or default)
except (ValueError, IndexError):
    limit = 600000
tokens = last_context(path)
if tokens is None:
    sys.exit(0)

state_path = os.path.join(dirname, '.ctx-guard')
st = load(state_path)
st['tokens'] = tokens
st['limit'] = limit if limit is not None else 'off'
block = False
if limit is not None:
    if tokens < limit:
        if st.get('warned_at') == limit:        # back under it (a /clear): arm the same limit again
            st.pop('warned_at', None)
    elif st.get('warned_at') != limit and not d.get('stop_hook_active'):
        st['warned_at'] = limit
        st['pending'] = True
        # A drone that already reported this task (report.md newer than brief.md) ended its turn on
        # purpose: done, or blocked on a question. Holding it would replace that report with a
        # handoff for finished work. Its letter still names the limit (drone-ping.sh).
        st['held'] = not reported(dirname)
        block = st['held']

fd, tmp = tempfile.mkstemp(dir=dirname, prefix='.ctx-guard.')
try:
    with os.fdopen(fd, 'w') as f:
        json.dump(st, f)
    os.replace(tmp, state_path)
except Exception:
    try: os.unlink(tmp)
    except OSError: pass
    sys.exit(0)        # a guard that cannot record its warning would warn at every turn end

if block:
    k, lk = tokens // 1000, limit // 1000
    report = os.path.join(dirname, 'report.md')
    reason = (
        f"Context limit {lk}k: this session's context is ~{k}k. The coordinator caps a drone's "
        f"context so that it does not pile too much work onto one drone. Finish only the step you are "
        f"in and start nothing new. Then write {report} with STATUS: BLOCKED, the line "
        f"'context limit {lk}k (context ~{k}k)' first under ## Issues, and a section ## Handoff: the "
        f"state on disk (repository, branch, worktree, uncommitted files, where the results are), "
        f"what is done, and what is left. Then end your turn. The coordinator either lets you go on "
        f"(you will get a message) or hands the rest to a fresh drone from your handoff.")
    print(json.dumps({"decision": "block", "reason": reason}, ensure_ascii=False))
PY
exit 0
