#!/usr/bin/env python3
"""A local stand-in for the Anthropic Messages API, for the hc-hive sandbox suite.

It plays the model just enough for a real Claude Code to run a swarm offline:
  - a prompt "Read <dir>/brief.md and carry out ..." gets one Bash call running the brief's
    `FAKE-RUN: <command>` lines;
  - a prompt or a mid-turn wake-up holding "HIVE-MAIL" gets one Bash call `hc-hive inbox`; a coordinator (its system
    prompt names the hc-hive coordinator) then answers every drone whose report letter it read
    with `hc-hive send <drone> ack`, and a drone runs the brief a task letter points it at;
  - anything else, and every turn after its tool calls, ends with a short text.
It plays the model for opencode too (a provider with the same API in its config): there the shell
tool is called "shell", the session id is in x-opencode-session, and a wake-up is a user message. A
brief with a `FAKE-FAIL: <message>` line fails its turn with that message (HTTP 400). One with a
`FAKE-ASK: <question>` line has the model put that question to the person, with the agent's question
tool, one with `FAKE-BG: <command>` runs the command as a background shell and ends the turn, and one
with `FAKE-THINK: <seconds>` has the model answer only after that time.
codex speaks the Responses API instead (/v1/responses): its input is read as the same conversation,
its shell tool is "exec_command", and its session id is the prompt_cache_key. A brief with a
`FAKE-TOKENS: <n>` line makes each answer to that conversation report a context of n tokens, until the agent
asks for the summary of a compaction, which gets a short text. From a provider called OpenAI codex
asks for it with a compaction_trigger item instead of a prompt, and gets a compaction item.
Every request is logged as one JSON line (the user texts it carried), so a test can tell which
prompts Claude Code received and that nothing else was ever submitted.

usage: fake-anthropic.py PORT LOGFILE
"""
import hashlib
import json
import re
import sys
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

PORT = int(sys.argv[1])
LOG = sys.argv[2]
BRIEF = re.compile(r"Read (\S+/brief\.md) and carry out the task it describes")
# A drone's report letter as hc-hive inbox lists it:
#   ── <ts>  from: <drone>  [finished]
#      turn ended (report: DONE)
WAKE = re.compile(r"HIVE-MAIL[^\n]*")
REPORTED = re.compile(r"from: ([a-z0-9][a-z0-9_-]*)  \[finished\]\n\s+turn ended \(report: (DONE|BLOCKED|FAILED)")


def texts_of(content):
    if isinstance(content, str):
        return [content]
    out = []
    for block in content or []:
        if block.get("type") == "text":
            out.append(block.get("text", ""))
        elif block.get("type") == "tool_result":
            c = block.get("content")
            out.extend(texts_of(c) if isinstance(c, list) else [c or ""])
    return out


def system_text(req):
    s = req.get("system")
    if isinstance(s, str):
        return s
    return "\n".join(b.get("text", "") for b in s or [] if isinstance(b, dict))


def openers(messages):
    """Every prompt and hook wake-up of the conversation, in order. Claude Code merges user
    content and puts tool results before text, so where a wake-up sits says nothing about when it
    came: the server remembers how many it has acted on instead. A wake-up that lands mid-turn
    comes after the next tool result as a message of role system, which grows with each further
    wake-up of that turn: each of its HIVE-MAIL lines is one."""
    out = []
    for m in messages:
        role = m.get("role")
        if role not in ("user", "system"):
            continue
        c = m.get("content")
        for b in [{"type": "text", "text": c}] if isinstance(c, str) else c or []:
            t = b.get("text", "") if b.get("type") == "text" else ""
            if role == "system":
                # One trailing message carries every wake-up of the turn so far.
                out.extend(WAKE.findall(t))
                continue
            if t and (not t.startswith("<system-reminder>") or "HIVE-MAIL" in t):
                out.append(t)
    return out


def tool_result(messages, tool_id):
    for m in messages:
        c = m.get("content")
        for b in [] if isinstance(c, str) else c or []:
            if b.get("type") == "tool_result" and b.get("tool_use_id") == tool_id:
                return "\n".join(texts_of([b]))
    return None


# Per conversation (keyed by its system prompt and session id): how many openers were acted on, and
# the tool call whose result is awaited.
STATE = {}
LOCK = threading.Lock()


def brief_line(path, mark):
    """What the brief's first `<mark>: ...` line says, or None."""
    try:
        with open(path) as f:
            return next((l[len(mark) + 2:].rstrip("\n") for l in f if l.startswith(mark + ": ")), None)
    except OSError:
        return None


def brief_commands(path):
    try:
        with open(path) as f:
            return [l[len("FAKE-RUN: "):].rstrip("\n") for l in f if l.startswith("FAKE-RUN: ")]
    except OSError:
        return []


def brief_tokens(path):
    try:
        with open(path) as f:
            return next((int(l[len("FAKE-TOKENS: "):]) for l in f if l.startswith("FAKE-TOKENS: ")), None)
    except OSError:
        return None


# What a request holds, wherever in it: a coordinator's rules, its creed and board, and what a
# compaction's summary must keep.
PARTS = {"rules": "You are the hc-hive coordinator of front", "creed": "coordinator discipline restored",
         "board": "--- Board (", "compact": "CONTEXT CHECKPOINT COMPACTION", "keep": "Every drone started"}

# opencode's request for a summary, which must have the sections of its template.
OPENCODE_SUMMARY = "<template>\n## Objective"


def parts_of(req):
    text = system_text(req) + "\n".join(t for m in req.get("messages", []) for t in texts_of(m.get("content")))
    return [k for k, v in PARTS.items() if v in text or k == "compact" and OPENCODE_SUMMARY in text] + ["trigger"] * bool(req.get("compacts"))


def shell_tool(req):
    """The name of the shell tool the request offers: Claude Code's, opencode's, codex's, or None."""
    tools = {t.get("name") for t in req.get("tools") or []}
    return next((n for n in ("Bash", "shell", "exec_command") if n in tools), None)


def tool_call(req, action, arg):
    """The name and the input of the tool call an action makes, or None."""
    if action == "ask":
        options = [{"label": "yes", "description": "go on"}, {"label": "no", "description": "stop"}]
        name = "AskUserQuestion" if shell_tool(req) == "Bash" else "question"
        return name, {"questions": [{"question": arg, "header": "Fake", "options": options, "multiSelect": False}]}
    if action in ("bash", "background"):
        more = {}
        if shell_tool(req) == "Bash":
            more["timeout"] = 600000  # after its default two minutes a command goes on in the background
        if action == "background":
            more["run_in_background" if shell_tool(req) == "Bash" else "background"] = True
        return shell_tool(req), dict({"command": arg, "description": "fake model step"}, **more)
    return None


def conversation(req, session):
    """A conversation's key: its system prompt and Claude Code's session id (kept by a resume), so
    a second coordinator of the same front does not inherit the first one's state. opencode's session
    id is enough, and codex's thread id: their system prompt is built anew on every start."""
    if session.startswith("ses_") or req.get("codex"):
        return session
    return hashlib.sha256((system_text(req) + "\0" + (session or "")).encode()).hexdigest()


def decide(req, session=""):
    """The next action: ("bash" or "background", command, kind), ("ask", question, kind),
    ("think", seconds, kind), ("fail", message, kind) or ("text", reply, None)."""
    messages = req.get("messages", [])
    key = conversation(req, session)
    last = texts_of(messages[-1].get("content")) if messages else []
    if last and OPENCODE_SUMMARY in last[-1]:
        with LOCK:
            STATE.pop(key, None)
        return ("text", "## Objective\n- FAKE-SUMMARY", None)
    if req.get("compacts") or req.get("codex") and last and PARTS["compact"] in last[-1]:
        with LOCK:
            STATE.pop(key, None)  # what follows is a new conversation: a few old prompts and the summary
        return ("compaction" if req.get("compacts") else "text", "FAKE-SUMMARY", None)
    if not shell_tool(req) or not messages:
        return ("text", "FAKE-REPLY", None)
    coordinator = "hc-hive coordinator" in system_text(req) or "rules" in parts_of(req)
    with LOCK:
        st = STATE.setdefault(key, {"handled": 0, "pending": None})
        ops = openers(messages)
        if session.startswith("ses_"):  # a person may take messages back (/undo): count what is still there
            was = st.get("ops", [])
            st["handled"] = min(st["handled"], next((i for i, (a, b) in enumerate(zip(was, ops)) if a != b), len(ops)))
            st["ops"] = ops
        if len(ops) > st["handled"]:
            st["handled"], st["pending"] = len(ops), None
            prompt = ops[-1]
            m = BRIEF.search(prompt)
            if m and brief_tokens(m.group(1)):
                st["tokens"] = brief_tokens(m.group(1))
            for mark, action in (("FAKE-FAIL", "fail"), ("FAKE-ASK", "ask"), ("FAKE-BG", "background"),
                                 ("FAKE-THINK", "think")):
                if m and brief_line(m.group(1), mark):
                    return (action, brief_line(m.group(1), mark), "brief")
            if m and brief_commands(m.group(1)):
                return ("bash", "\n".join(brief_commands(m.group(1))), "brief")
            if "HIVE-MAIL" in prompt:
                return ("bash", "hc-hive inbox", "inbox")
            return ("text", "FAKE-REPLY", None)
        pend, st["pending"] = st["pending"], None
    if not pend:
        return ("text", "FAKE-REPLY", None)
    result = tool_result(messages, pend["id"]) or ""
    if pend["kind"] == "inbox" and not coordinator:
        m = BRIEF.search(result)  # a task letter for a running drone
        if m and brief_commands(m.group(1)):
            return ("bash", "\n".join(brief_commands(m.group(1))), "brief")
    if pend["kind"] == "inbox" and coordinator:
        drones = sorted(set(d for d, _ in REPORTED.findall(result)))
        if drones:
            return ("bash", "\n".join(f"hc-hive send {d} 'ack: report read' --body 'FAKE-ACK from the coordinator'" for d in drones), "ack")
    return ("text", "FAKE-DONE after " + pend["kind"], None)


def from_responses(req):
    """A Responses API request as the Messages API one it corresponds to. The developer messages
    that open it are the system prompt: codex sends the drone's instructions as one."""
    system, messages = [req.get("instructions") or ""], []
    for it in req.get("input") or []:
        kind = it.get("type", "message")
        if kind == "message":
            text = "\n".join(c.get("text", "") for c in it.get("content") or [])
            if it.get("role") in ("developer", "system"):
                # Before the first prompt it is the drone's instructions, later a hook's context.
                if any(m["role"] == "user" for m in messages):
                    messages.append({"role": "system", "content": [{"type": "text", "text": text}]})
                else:
                    system.append(text)
            else:
                messages.append({"role": it.get("role"), "content": [{"type": "text", "text": text}]})
        elif kind == "function_call":
            messages.append({"role": "assistant", "content": [{"type": "tool_use", "id": it["call_id"], "name": it["name"]}]})
        elif kind == "function_call_output":
            out = it.get("output")
            out = out if isinstance(out, str) else "\n".join(c.get("text", "") for c in out or [])
            messages.append({"role": "user", "content": [{"type": "tool_result", "tool_use_id": it["call_id"], "content": out}]})
    compacts = any(it.get("type") == "compaction_trigger" for it in req.get("input") or [])
    return {"codex": True, "compacts": compacts, "model": req.get("model"), "effort": (req.get("reasoning") or {}).get("effort"), "stream": True, "tools": req.get("tools"), "system": "\n".join(system), "messages": messages}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def record(self, entry):
        with open(LOG, "a") as f:
            f.write(json.dumps(dict(entry, t=time.time(), path=self.path)) + "\n")

    def reply(self, code, data, ctype="application/json"):
        self.send_response(code)
        self.send_header("content-type", ctype)
        self.send_header("content-length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.record({"method": "GET"})
        self.reply(404, b'{"type":"error","error":{"type":"not_found_error","message":"fake"}}')

    def do_HEAD(self):
        self.reply(200, b"")

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("content-length") or 0))
        try:
            req = json.loads(raw or b"{}")
        except ValueError:
            req = {}
        if "count_tokens" in self.path:
            return self.reply(200, b'{"input_tokens":10}')
        codex = self.path.startswith("/v1/responses")
        if codex:
            session, req = req.get("prompt_cache_key") or "", from_responses(req)
        elif not self.path.startswith("/v1/messages"):
            self.record({"method": "POST"})
            return self.reply(404, b'{"type":"error","error":{"type":"not_found_error","message":"fake"}}')
        messages = req.get("messages", [])
        user_texts, system_texts = [], []
        for m in messages:
            if m.get("role") == "user":
                user_texts.extend(t for t in texts_of(m.get("content")) if t)
            elif m.get("role") == "system":
                system_texts.extend(t for t in texts_of(m.get("content")) if t)
        if not codex:
            session = self.headers.get("X-Claude-Code-Session-Id") or self.headers.get("X-Opencode-Session") or ""
        action, arg, kind = decide(req, session)
        if action == "think":
            time.sleep(float(arg))
        call = tool_call(req, action, arg)
        tool_id = "toolu_fake%d" % int(time.time() * 1e6)
        if call:
            with LOCK:
                STATE[conversation(req, session)]["pending"] = {"id": tool_id, "kind": kind}
        self.record({"method": "POST", "model": req.get("model"), "effort": req.get("effort"), "tools": bool(req.get("tools")),
                     "tool_names": [t.get("name") for t in req.get("tools") or []],
                     "system_has_coordinator": "hc-hive coordinator" in system_text(req),
                     "user_texts": [t[:400] for t in user_texts], "system_texts": [t[:400] for t in system_texts], "wakes": [w for t in system_texts for w in WAKE.findall(t)],
                     "session": session, "marks": sorted(set(re.findall(r"MARK-[A-Z]+", system_text(req)))),
                     "parts": parts_of(req),
                     "protocol_of": re.findall(r"You are drone '([^']+)'", system_text(req)),
                     "action": action, "arg": arg[:400],
                     "shape": [[m.get("role"), [b.get("type") for b in m.get("content")] if isinstance(m.get("content"), list) else "str"] for m in messages]})
        if action == "fail":
            return self.reply(400, json.dumps({"type": "error", "error": {"type": "invalid_request_error", "message": arg}}).encode())
        with LOCK:
            tokens = STATE.get(conversation(req, session), {}).get("tokens", 15)
        if codex:
            return self.reply_responses(action, arg, tool_id, tokens)
        model = req.get("model", "fake")
        usage = {"input_tokens": tokens - 5, "output_tokens": 5, "cache_creation_input_tokens": 0,
                 "cache_read_input_tokens": 0}
        if call:
            block = {"type": "tool_use", "id": tool_id, "name": call[0], "input": call[1]}
            stop = "tool_use"
        else:
            block = {"type": "text", "text": arg}
            stop = "end_turn"
        if not req.get("stream"):
            body = {"id": "msg_fake", "type": "message", "role": "assistant", "model": model,
                    "content": [block], "stop_reason": stop, "stop_sequence": None, "usage": usage}
            return self.reply(200, json.dumps(body).encode())
        if call:
            start = dict(block, input={})
            delta = {"type": "input_json_delta", "partial_json": json.dumps(block["input"])}
        else:
            start = {"type": "text", "text": ""}
            delta = {"type": "text_delta", "text": arg}
        events = [
            ("message_start", {"type": "message_start", "message": {
                "id": "msg_fake", "type": "message", "role": "assistant", "model": model, "content": [],
                "stop_reason": None, "stop_sequence": None, "usage": usage}}),
            ("content_block_start", {"type": "content_block_start", "index": 0, "content_block": start}),
            ("content_block_delta", {"type": "content_block_delta", "index": 0, "delta": delta}),
            ("content_block_stop", {"type": "content_block_stop", "index": 0}),
            ("message_delta", {"type": "message_delta", "delta": {"stop_reason": stop, "stop_sequence": None},
                               "usage": {"output_tokens": 5}}),
            ("message_stop", {"type": "message_stop"}),
        ]
        data = "".join(f"event: {e}\ndata: {json.dumps(d)}\n\n" for e, d in events).encode()
        self.reply(200, data, "text/event-stream")

    def reply_responses(self, action, arg, tool_id, tokens):
        if action in ("bash", "background"):
            item = {"type": "function_call", "id": "fc_" + tool_id, "call_id": tool_id, "name": "exec_command",
                    "arguments": json.dumps({"cmd": arg, "yield_time_ms": 1000 if action == "background" else 30000})}
        elif action == "compaction":
            item = {"type": "compaction", "id": "cmp_" + tool_id, "encrypted_content": arg}
        else:
            item = {"type": "message", "id": "msg_" + tool_id, "role": "assistant",
                    "content": [{"type": "output_text", "text": arg, "annotations": []}]}
        events = [
            {"type": "response.created", "response": {"id": "resp_" + tool_id}},
            {"type": "response.output_item.done", "output_index": 0, "item": item},
            {"type": "response.completed", "response": {"id": "resp_" + tool_id, "usage": {
                "input_tokens": tokens - 5, "input_tokens_details": {"cached_tokens": 0}, "output_tokens": 5,
                "output_tokens_details": {"reasoning_tokens": 0}, "total_tokens": tokens}}},
        ]
        self.reply(200, "".join(f"event: {e['type']}\ndata: {json.dumps(e)}\n\n" for e in events).encode(), "text/event-stream")


ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
