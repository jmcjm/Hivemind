#!/usr/bin/env python3
"""Type into an hc terminal the way a person does: as a framed viewer, key by key.

The core counts DATA frames of an attached viewer as human keys, unlike `hc keys` or `hc send`.
usage: person-types.py TERMINAL TEXT    (the socket: $HC_SOCKET, else the core's default path)
"""
import json
import os
import socket
import struct
import sys
import time


def sock_path():
    if os.environ.get("HC_SOCKET"):
        return os.environ["HC_SOCKET"]
    session = os.environ.get("HC_SESSION") or "default"
    return os.path.join(os.environ["XDG_RUNTIME_DIR"], "herdr-core", session + ".sock")


def frame(channel, kind, payload):
    return struct.pack("<IBI", channel, kind, len(payload)) + payload


def read_frame(f):
    channel, kind, n = struct.unpack("<IBI", f.read(9))
    return channel, kind, f.read(n)


def main(terminal, text):
    s = socket.socket(socket.AF_UNIX)
    s.connect(sock_path())
    f = s.makefile("rb")
    s.sendall((json.dumps({"jsonrpc": "2.0", "id": 1, "method": "hello",
                           "params": {"framed": True, "generation": 1}}) + "\n").encode())
    f.readline()
    msg = json.dumps({"jsonrpc": "2.0", "id": 2, "method": "terminal.attach",
                      "params": {"terminal": terminal, "cols": 120, "rows": 40}}).encode()
    s.sendall(frame(0, 0, msg))
    while True:
        channel, kind, payload = read_frame(f)
        if channel == 0 and kind == 0:
            reply = json.loads(payload)
            if reply.get("id") == 2:
                break
    if "error" in reply:
        sys.exit("attach failed: %s" % reply["error"])
    channel = reply["result"]["channel"]
    for ch in text:
        s.sendall(frame(channel, 0, ch.encode()))
        time.sleep(0.05)
    time.sleep(0.3)
    s.close()


if __name__ == "__main__":
    main(sys.argv[1], sys.argv[2])
