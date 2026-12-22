// What hc-hive's opencode plugins share: calls that end with the plugin, and hc-hive's hooks.
import { spawn } from "node:child_process"

const hive = process.env.HIVE_BIN || "hc-hive"

export type Said = { code: number | null; out: string; said: string }

// parseModel splits <provider>/<model>[#variant] at the first slash; a model id may hold more.
export const parseModel = (s: string) => {
  const slash = s.indexOf("/")
  const [id, variant] = s.slice(slash + 1).split("#")
  return { providerID: s.slice(0, slash), id, ...(variant && { variant }) }
}

// until gives the calls of a plugin that is disposed of when gone aborts. Everything waits through
// within, which throws from then on: nothing with an effect starts after that.
export const until = (gone: AbortSignal) => {
  const within = async <T>(ms: number, start: () => Promise<T>): Promise<T> => {
    gone.throwIfAborted()
    let timer: ReturnType<typeof setTimeout> | undefined
    let abort = () => {}
    try {
      const value = await Promise.race([
        start(),
        new Promise<never>((_, reject) => {
          abort = () => reject(gone.reason)
          gone.addEventListener("abort", abort)
          if (ms) timer = setTimeout(() => reject(new Error("opencode does not answer")), ms)
        }),
      ])
      gone.throwIfAborted()
      return value
    } finally {
      clearTimeout(timer)
      gone.removeEventListener("abort", abort)
    }
  }
  const sleep = (ms: number) => within(0, () => new Promise<void>((resolve) => setTimeout(resolve, ms)))

  // hook runs an hc-hive hook with a JSON payload and gives its exit code and what it said, on
  // stdout (out) and stderr (said). One that is not done after ms (0: no limit, for the ear) is killed.
  const hook = (args: string[], payload: object, ms = 30_000) =>
    within(0, () => {
      let out = ""
      let said = ""
      const signal = ms ? AbortSignal.any([gone, AbortSignal.timeout(ms)]) : gone
      const child = spawn(hive, ["hook", ...args], { stdio: "pipe", signal, killSignal: "SIGKILL" })
      return new Promise<Said>((resolve) => {
        child.on("error", () => resolve({ code: null, out, said }))
        child.on("close", (code) => resolve({ code, out: out.trim(), said: said.trim() }))
        child.stdout.setEncoding("utf8").on("data", (d) => (out += d))
        child.stderr.setEncoding("utf8").on("data", (d) => (said += d))
        child.stdin.on("error", () => {})
        child.stdin.end(JSON.stringify(payload))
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

  // listen is the ear: `hc-hive hook <ear>` waits for a letter and exits 2 with one HIVE-MAIL line,
  // which tell hands to the model.
  const listen = async (ear: string, tell: (line: string) => Promise<void>) => {
    const startup = { hook_event_name: "SessionStart", source: "startup" }
    let event: object = startup
    for (;;) {
      const { code, said } = await hook([ear], event, 0).catch(() => ({ code: null, said: "" }))
      if (code !== 2 || !said) {
        // An ear that was cut short may have counted letters as told that nobody heard.
        if (code !== 0) event = startup
        await sleep(5_000)
        continue
      }
      try {
        await tell(said)
        event = { hook_event_name: "Stop" }
      } catch {
        // The ear counts these letters as told: start it over, so it tells them again.
        event = startup
        await sleep(5_000)
      }
    }
  }
  return { within, sleep, hook, retry, listen }
}
