#!/usr/bin/env python3
"""A core's socket that loses one answer: every request is passed on to the real core, and the answer to
the first one that holds TEXT is thrown away after the core gave it, as when a line breaks between the
work and the word that it is done.

With "hold" the caller is not even told that the line is gone: it waits until it gives up.

usage: drop-answer.py LISTEN CORE TEXT LOG [hold]
"""
import socket
import sys
import threading

listen, core, text, log = sys.argv[1:5]
hold = sys.argv[5:] == ["hold"]
lock, dropped = threading.Lock(), []


def serve(c):
    with c, socket.socket(socket.AF_UNIX) as s:
        line = c.makefile("rb").readline()
        if not line:
            return
        s.connect(core)
        s.sendall(line)
        answer = s.makefile("rb").readline()
        with lock:
            drop = text.encode() in line and not dropped
            if drop:
                dropped.append(1)
                with open(log, "w") as f:
                    f.write("dropped\n")
        if not drop:
            c.sendall(answer)
        elif hold:
            c.recv(1)


srv = socket.socket(socket.AF_UNIX)
srv.bind(listen)
srv.listen(16)
while True:
    threading.Thread(target=serve, args=(srv.accept()[0],), daemon=True).start()
