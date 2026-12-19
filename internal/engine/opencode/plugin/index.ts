// hive-drone: the opencode plugin of an opencode drone. It turns the drone's session events into
// the signals a Claude Code drone sends from its hook settings, and hands each one to the hive
// core as `hive hook drone-event <turn|decision|failed|session-start> --engine opencode` with a
// JSON payload on stdin: {"message", "session_id", "subagent", "tokens"}. opencode, not hive, makes
// the drone's session; session-start reports its id once, the first time the root session shows,
// and the core records it in meta.json for revive. The core builds the subject, reads the
// report, honours .mute and sends the letter; nothing of the swarm protocol lives here.
//
// hive install writes this file from the hive binary into $HIVE_DIR/engines/opencode/hive-drone/,
// and spawn lists that directory in the drone's OPENCODE_CONFIG_CONTENT. Outside a drone
// (HIVE_DRONE unset) the plugin does nothing. The drone's model comes from the same config: on
// opencode 2.5 a new session takes the configured model over the one the TUI remembers, so the
// plugin does not pin it.
import { Plugin } from "@opencode/plugin"
import { spawn } from "node:child_process"

// The path of the hive that spawned the drone; the pane's PATH is the herdr server's.
const hive = process.env.HIVE_BIN || "hive"

type Tokens = { input: number; output: number; reasoning: number; cache: { read: number; write: number } }
type Kind = "turn" | "decision" | "failed" | "session-start"

// signal runs the core entry and never waits for it: a slow hive must not hold back the next event.
const signal = (kind: Kind, payload: { message: string; session_id: string; subagent: boolean; tokens?: Tokens }) => {
  try {
    const child = spawn(hive, ["hook", "drone-event", kind, "--engine", "opencode"], {
      stdio: ["pipe", "ignore", "ignore"],
      timeout: 60_000,
    })
    child.on("error", () => {})
    child.stdin.on("error", () => {})
    child.stdin.end(JSON.stringify(payload))
  } catch {
    // a missing hive must not take the session down
  }
}

// formText is a form (what the question tool raises) as one message: its title and its fields.
const formText = (form: { title?: string; fields?: { key: string; title?: string; description?: string }[] }) =>
  [form.title, ...(form.fields ?? []).map((f) => [f.title ?? f.key, f.description].filter(Boolean).join(": "))]
    .filter(Boolean)
    .join("\n")

export default Plugin.define({
  id: "hive-drone",
  async setup(ctx) {
    if (!process.env.HIVE_DRONE) return

    // Root sessions (the drone's own), child sessions (subagents), the children still running, and
    // the token usage of each session's last model step in its current execution.
    const roots = new Set<string>()
    const children = new Set<string>()
    const running = new Set<string>()
    const tokens = new Map<string, Tokens>()
    // Set once the stream was subscribed again: events from the gap are lost, a child's
    // session.created among them.
    let afterGap = false
    // The drone's session id goes to the core once: the first root session is the drone's.
    let reported = false
    const addRoot = (id: string) => {
      roots.add(id)
      if (reported) return
      reported = true
      signal("session-start", { message: "", session_id: id, subagent: false })
    }

    // isChild tells a subagent's session from the drone's own. session.created names the parent;
    // a session the plugin never saw created is the root it started on (opencode run creates it
    // before the plugin subscribes), unless a root is known already and the session first shows up
    // after a gap: then it is a child created during the gap.
    const isChild = (id: string) => {
      if (children.has(id)) return true
      if (roots.has(id)) return false
      if (afterGap && roots.size > 0) {
        children.add(id)
        return true
      }
      addRoot(id)
      return false
    }
    const payload = (sessionID: string, message = "") => ({
      message,
      session_id: sessionID,
      subagent: isChild(sessionID),
      ...(tokens.has(sessionID) && { tokens: tokens.get(sessionID) }),
    })

    // A subagent's turn end or failure is not the drone's: the core drops it (subagent: true). A
    // subagent runs in the background: the root session's execution ends while the child still
    // works, and a new root execution starts once the child's result arrives. That early end is
    // not the end of the drone's turn, so it sends nothing while a child runs. A permission
    // request or a question is a real decision whoever raised it, and the core forwards it. An
    // interrupted turn sends nothing: a human pressed escape in the pane, or the coordinator
    // interrupted it, so nobody is waiting to be told; it also ends the drone's background children
    // as far as the turn-end hold is concerned, since their own ends may never be delivered.
    type Event = ReturnType<typeof ctx.event.subscribe> extends AsyncIterable<infer E> ? E : never
    const handle = (event: Event) => {
      const e = event as { type: string; data: any }
      switch (e.type) {
        case "session.created":
          if (e.data.parentID) children.add(e.data.sessionID)
          else addRoot(e.data.sessionID)
          break
        case "session.execution.started":
          // Tokens are per execution: a turn that fails before its first step has none.
          tokens.delete(e.data.sessionID)
          if (isChild(e.data.sessionID)) running.add(e.data.sessionID)
          break
        case "session.execution.interrupted":
          if (isChild(e.data.sessionID)) running.delete(e.data.sessionID)
          else running.clear()
          break
        case "session.step.ended":
          if (e.data.tokens) tokens.set(e.data.sessionID, e.data.tokens)
          break
        case "session.execution.succeeded": {
          const child = isChild(e.data.sessionID)
          running.delete(e.data.sessionID)
          if (child || running.size === 0) signal("turn", payload(e.data.sessionID))
          break
        }
        case "session.execution.failed": {
          running.delete(e.data.sessionID)
          const err = e.data.error ?? {}
          signal("failed", payload(e.data.sessionID, String(err.message || err.type || "unknown error")))
          break
        }
        case "permission.asked": {
          const d = e.data
          const what = d.message || [d.action ?? d.permission, ...(d.resources ?? d.patterns ?? [])].filter(Boolean).join(" ")
          signal("decision", { ...payload(d.sessionID, what), subagent: false })
          break
        }
        case "form.created":
          signal("decision", { ...payload(e.data.form.sessionID, formText(e.data.form)), subagent: false })
          break
      }
    }

    // A stream that breaks (the server restarted, the connection dropped) is subscribed again after
    // 1 s, 2 s, 4 s ... capped at 30 s; the wait starts over once events flow again. Without it all
    // mail from this drone would stop silently. Events from the gap are lost: a child that ended in
    // the gap would hold every later turn end, so the running children and the token counts from
    // before it are dropped, and sessions first seen after it count as children (isChild).
    const controller = new AbortController()
    const sleep = (ms: number) =>
      new Promise<void>((resolve) => {
        const timer = setTimeout(resolve, ms)
        controller.signal.addEventListener("abort", () => (clearTimeout(timer), resolve()), { once: true })
      })
    void (async () => {
      let delay = 1_000
      while (!controller.signal.aborted) {
        try {
          for await (const event of ctx.event.subscribe({ signal: controller.signal })) {
            delay = 1_000
            try {
              handle(event)
            } catch {
              // one malformed event must not end the subscription
            }
          }
        } catch {
          // an aborted or broken stream must not take the session down
        }
        if (controller.signal.aborted) return
        await sleep(delay)
        delay = Math.min(delay * 2, 30_000)
        running.clear()
        tokens.clear()
        afterGap = true
      }
    })()

    return () => controller.abort()
  },
})
