// hc-hive-drone: the TUI side of an opencode drone in hc-hive, loaded only by the drone's own
// opencode (OPENCODE_CLI_CONFIG_CONTENT, written by `hc-hive drone-run`). It does the two things
// a Claude Code drone gets from its command line and its hooks, without a key typed into the
// prompt:
//
//   - the brief: a new drone gets a session on its model, shown in the TUI, with the brief's
//     pointer as the first message. Both ids come from hc-hive, which has them on record, and
//     opencode answers a repeat with what it has: a call whose answer was lost, or a start cut
//     short, is made again without a second session or a second brief. opencode's own --prompt is
//     no way to do it: it can submit before the providers of the config are known, and the turn
//     then runs on whatever model is.
//   - the ear: `hc-hive hook drone-ear` waits for a letter and exits 2 with one HIVE-MAIL line,
//     which goes into the session as a synthetic message, opencode's word for one the user did
//     not type. It starts an idle session and is taken into a running turn before its next model
//     call. A draft in the prompt is not touched.
//
// Turn ends and failures are reported by the hive-drone plugin in the server.
import { Plugin } from "@opencode/plugin/tui"
import { parseModel, until } from "./hook.ts"

const env = process.env

export default Plugin.define({
  id: "hc-hive-drone",
  setup(ctx) {
    const { HC_HIVE_PROMPT: text, HC_HIVE_PROMPT_ID: promptID, HC_HIVE_MODEL: name, HC_HIVE_SESSION: sessionID } = env
    if (!env.HIVE_DRONE || !text || !promptID || !name || !sessionID) return
    const { session, model } = ctx.client
    const location = { directory: process.cwd() }

    const gone = new AbortController()
    const { sleep, hook, retry, listen } = until(gone.signal)

    // open makes the drone's session on its model, or finds it made, and shows it.
    const open = async () => {
      const want = parseModel(name)
      await retry(async () => {
        const { data } = await model.list({ location })
        if (!data.some((m) => m.providerID === want.providerID && m.id === want.id))
          throw new Error(`opencode knows no model ${name} (opencode models lists them)`)
      }, 20)
      await retry(() => session.create({ id: sessionID, location, model: want }), 20)
      ctx.ui.router.navigate({ type: "session", sessionID })
    }

    const brief = () => retry(() => session.prompt({ sessionID, id: promptID, text }), 20)

    // confirm puts on record that opencode has the brief, however long that takes: until then
    // the drone gets no other task.
    const confirm = async () => {
      for (let wait = 1_000; ; wait = Math.min(wait * 2, 60_000)) {
        const done = await hook(["drone-event", "briefed"], {}).catch(() => undefined)
        if (done?.code === 0) return
        await sleep(wait)
      }
    }

    const tell = async (text: string) => {
      await retry(
        () => session.synthetic({ sessionID, text, description: "hc-hive: swarm mail", delivery: "steer" }),
        10,
      )
    }

    const failed = (e: any) =>
      hook(["drone-event", "failed"], { message: String(e?.message ?? e), session_id: "", subagent: false })

    void (async () => {
      if (!env.HC_HIVE_BRIEFED) {
        try {
          await open()
        } catch (e) {
          await failed(e) // no session: nothing to hand letters to
          return
        }
        try {
          await brief()
          void confirm().catch(() => {}) // beside the ear, which does not wait for it
        } catch (e) {
          await failed(e).catch(() => {})
        }
      }
      await listen("drone-ear", tell)
    })().catch(() => {}) // disposed of
    return () => gone.abort()
  },
})
