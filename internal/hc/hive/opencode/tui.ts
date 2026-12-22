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
import { spawn, type ChildProcess } from "node:child_process"

const env = process.env
const hive = env.HIVE_BIN || "hc-hive"

// parseModel splits <provider>/<model>[#variant] at the first slash; a model id may hold more.
const parseModel = (s: string) => {
  const slash = s.indexOf("/")
  const [id, variant] = s.slice(slash + 1).split("#")
  return { providerID: s.slice(0, slash), id, ...(variant && { variant }) }
}

export default Plugin.define({
  id: "hc-hive-drone",
  setup(ctx) {
    const { HC_HIVE_PROMPT: text, HC_HIVE_PROMPT_ID: promptID, HC_HIVE_MODEL: name, HC_HIVE_SESSION: sessionID } = env
    if (!env.HIVE_DRONE || !text || !promptID || !name || !sessionID) return
    const { session, model } = ctx.client
    const location = { directory: process.cwd() }

    // Everything below waits through within, which throws once the plugin is disposed of: nothing
    // with an effect starts after that.
    const gone = new AbortController()
    const within = async <T>(ms: number, start: () => Promise<T>): Promise<T> => {
      gone.signal.throwIfAborted()
      let timer: ReturnType<typeof setTimeout> | undefined
      let abort = () => {}
      try {
        const value = await Promise.race([
          start(),
          new Promise<never>((_, reject) => {
            abort = () => reject(gone.signal.reason)
            gone.signal.addEventListener("abort", abort)
            if (ms) timer = setTimeout(() => reject(new Error("opencode does not answer")), ms)
          }),
        ])
        gone.signal.throwIfAborted()
        return value
      } finally {
        clearTimeout(timer)
        gone.signal.removeEventListener("abort", abort)
      }
    }
    const sleep = (ms: number) => within(0, () => new Promise<void>((resolve) => setTimeout(resolve, ms)))

    // hook runs an hc-hive hook with a JSON payload and gives its exit code and what it said. One
    // that is not done after ms (0: no limit, for the ear) is killed.
    const hook = (args: string[], payload: object, ms = 30_000) =>
      within(0, () => {
        let said = ""
        const signal = ms ? AbortSignal.any([gone.signal, AbortSignal.timeout(ms)]) : gone.signal
        const child = spawn(hive, ["hook", ...args], { stdio: ["pipe", "ignore", "pipe"], signal, killSignal: "SIGKILL" })
        return new Promise<{ code: number | null; said: string }>((resolve) => {
          child.on("error", () => resolve({ code: null, said }))
          child.on("close", (code) => resolve({ code, said: said.trim() }))
          child.stderr!.on("data", (d) => (said += d))
          child.stdin!.on("error", () => {})
          child.stdin!.end(JSON.stringify(payload))
        })
      })

    // retry until the call works: the private server may still be starting.
    const retry = async <T>(call: () => Promise<T>, times: number): Promise<T> => {
      for (let i = 1; ; i++) {
        try {
          return await within(30_000, call)
        } catch (e) {
          if (i >= times) throw e
          await sleep(1_000)
        }
      }
    }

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

    const listen = async () => {
      const startup = { hook_event_name: "SessionStart", source: "startup" }
      let event: object = startup
      for (;;) {
        const { code, said } = await hook(["drone-ear"], event, 0).catch(() => ({ code: null, said: "" }))
        if (code !== 2 || !said) {
          // An ear that was cut short may have counted letters as told that nobody heard.
          if (code !== 0) event = startup
          await sleep(5_000)
          continue
        }
        try {
          await retry(
            () => session.synthetic({ sessionID, text: said, description: "hc-hive: swarm mail", delivery: "steer" }),
            10,
          )
          event = { hook_event_name: "Stop" }
        } catch {
          // The ear counts these letters as told: start it over, so it tells them again.
          event = startup
          await sleep(5_000)
        }
      }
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
      await listen()
    })().catch(() => {}) // disposed of
    return () => gone.abort()
  },
})
