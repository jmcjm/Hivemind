// hc-hive-coord, the server half: what a coordinator on Claude Code gets from its hooks beside its
// letters, which are the TUI half's (tui.ts). The text is hc-hive's, from the same hooks; here is when
// it is asked for and how it reaches the model:
//
//   - before a person's message: the owner's reminder line and, in a session that has not had them
//     since opencode started, the rules and the board;
//   - for a compaction: what the summary must keep, and after it the rules and the board again;
//   - at a turn's end past the context limit: the request to save the state, which starts one more
//     turn, since opencode has no way to hold the end of one.
//
// Subagents get none of it.
import { Plugin } from "@opencode/plugin"
import { writeFileSync } from "node:fs"
import { until } from "./hook.ts"

const env = process.env

export default Plugin.define({
  id: "hc-hive-coord",
  async setup(ctx) {
    const { HC_HIVE_PID: pid, HC_HIVE_SOURCE: source, HC_HIVE_USAGE: usage } = env
    if (pid !== String(process.ppid) || !usage) return // the server is opencode's child
    const gone = new AbortController()
    const { sleep, hook } = until(gone.signal)

    const roots = new Map<string, boolean>()
    const isRoot = async (sessionID: string) => {
      let is = roots.get(sessionID)
      if (is === undefined) roots.set(sessionID, (is = !(await ctx.session.get({ sessionID })).parentID))
      return is
    }
    // context gives the model text beside what comes next, without a turn of its own.
    const context = async (sessionID: string, text: string, description: string) => {
      if (text) await ctx.session.synthetic({ sessionID, text, description, resume: false })
    }

    await ctx.session.hook("prompt", async (e) => {
      try {
        if (!(await isRoot(e.sessionID))) return
        const rules = await hook(["coord-enter"], { session_id: e.sessionID, source })
        await context(e.sessionID, rules.out, "hc-hive: the coordinator's rules")
        const { out } = await hook(["coord-prompt"], { session_id: e.sessionID, hook_event_name: "UserPromptSubmit" })
        if (out) await context(e.sessionID, JSON.parse(out).hookSpecificOutput.additionalContext, "hc-hive: reminder")
      } catch {
        // a person's message goes through without them
      }
    })
    await ctx.session.hook("compaction", async (e) => {
      try {
        if (!(await isRoot(e.sessionID))) return
        const { out } = await hook(["coord-compact"], { session_id: e.sessionID, hook_event_name: "PreCompact" })
        if (out) e.system.push({ type: "text", text: out })
      } catch {
        // a summary without them is better than none
      }
    })

    // guard asks for the state to be saved when a turn of tokens tokens ended near the compaction.
    const guard = async (sessionID: string, tokens: number) => {
      const { model } = await ctx.session.get({ sessionID })
      const { data } = await ctx.model.list()
      const limit = data.find((m) => m.providerID === model?.providerID && m.id === model?.id)?.limit
      const window = limit?.input && limit.context ? Math.min(limit.input, limit.context) : limit?.input || limit?.context || 0
      writeFileSync(usage, JSON.stringify({ tokens, window }))
      const { out } = await hook(["coord-guard"], { session_id: sessionID, hook_event_name: "Stop", transcript_path: usage })
      if (out) await ctx.session.synthetic({ sessionID, text: JSON.parse(out).reason, description: "hc-hive: context limit" })
    }

    const tokens = new Map<string, number>()
    const handle = async (e: { type: string; data: any }) => {
      const id = e.data?.sessionID
      switch (e.type) {
        case "session.step.ended": {
          const t = e.data.tokens
          if (t) tokens.set(id, t.input + t.cache.read + t.cache.write + t.output + t.reasoning)
          break
        }
        case "session.execution.succeeded":
          if (tokens.has(id) && (await isRoot(id))) await guard(id, tokens.get(id)!)
          break
        case "session.compaction.ended":
          tokens.delete(id)
          if (await isRoot(id)) {
            const { out } = await hook(["coord-creed"], { session_id: id, hook_event_name: "SessionStart", source: "compact" })
            await context(id, out, "hc-hive: the coordinator's rules")
          }
          break
      }
    }
    void (async () => {
      for (;;) {
        try {
          for await (const e of ctx.event.subscribe({ signal: gone.signal })) await handle(e as any).catch(() => {})
        } catch {
          // a stream that breaks is subscribed to again
        }
        await sleep(1_000)
      }
    })().catch(() => {}) // disposed of
    return () => gone.abort()
  },
})
