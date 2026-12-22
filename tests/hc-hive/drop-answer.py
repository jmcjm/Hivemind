#!/usr/bin/env python3
"""A core's socket that loses one answer: every request is passed on to the real core, and the answer to
the first one that holds TEXT is thrown away after the core gave it, as when a line breaks between the
work and the word that it is done.

With "hold" the caller is not even told that the line is gone: it waits until it gives up. With "never" it
waits too, and that request is not passed on.

usage: drop-answer.py LISTEN CORE TEXT LOG [hold|never]
"""
import socket
import sys
import threading

listen, core, text, log = sys.argv[1:5]
mode = "".join(sys.argv[5:])
lock, dropped = threading.Lock(), []


def serve(c):
    with c, socket.socket(socket.AF_UNIX) as s:
        line = c.makefile("rb").readline()
        if not line:
            return
        with lock:
            drop = text.encode() in line and not dropped
            if drop:
                dropped.append(1)
        if not (drop and mode == "never"):
            s.connect(core)
            s.sendall(line)
            answer = s.makefile("rb").readline()
        if not drop:
            c.sendall(answer)
            return
        with open(log, "w") as f:
            f.write("dropped\n")
        if mode:
            c.recv(1)


srv = socket.socket(socket.AF_UNIX)
srv.bind(listen)
srv.listen(16)
while True:
    threading.Thread(target=serve, args=(srv.accept()[0],), daemon=True).start()
