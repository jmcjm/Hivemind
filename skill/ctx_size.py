"""ctx_size.py — the context size of a Claude Code session, read from its transcript.

Shared by the coordinator's guard (coord-context-guard.sh) and the drones' guard
(drone-context-guard.sh). The size is the input of the last main-thread API call:
input_tokens + cache_read_input_tokens + cache_creation_input_tokens. The transcript is written
asynchronously and may miss the newest message; one call late is close enough. Subagent calls
(isSidechain) are not the session's context. A synthetic entry (an API error Claude Code writes as
a message: model "<synthetic>", usage all zero) is no call and says nothing about the context.
"""
import json
import os


def last_context(path):
    """Input size of the last main-thread assistant message, reading from the end of the file;
    None when the transcript holds no such message."""
    size = os.path.getsize(path)
    for chunk in (4 << 20, 32 << 20, size):
        with open(path, 'rb') as f:
            f.seek(max(0, size - chunk))
            data = f.read()
        best = None
        for line in data.split(b'\n'):
            if b'"assistant"' not in line or b'"usage"' not in line:
                continue
            try:
                e = json.loads(line)
            except Exception:
                continue
            if e.get('type') != 'assistant' or e.get('isSidechain') or e.get('isApiErrorMessage'):
                continue
            m = e.get('message') or {}
            if m.get('model') == '<synthetic>':
                continue
            u = m.get('usage') or {}
            n = sum(int(u.get(k) or 0) for k in
                    ('input_tokens', 'cache_read_input_tokens', 'cache_creation_input_tokens'))
            if n > 0:
                best = n
        if best is not None or chunk >= size:
            return best
    return None
