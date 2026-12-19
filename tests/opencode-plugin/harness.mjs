// Drives the hive-drone opencode plugin with a scripted event stream and a stand-in for opencode's
// plugin context. @opencode/plugin is replaced by a stub whose define() returns the plugin as it
// is, so no node_modules are needed.
//
//   node harness.mjs <plugin index.ts> <script.json>
//
// script.json is a list of streams, each a list of events {type, data}; {"throw": "why"} breaks
// the stream there, the way a dropped connection does. Once a stream ends without breaking, the
// harness waits HARNESS_RUN_MS (default 3000) and stops the plugin. It prints one JSON line:
// {"subscribes": n, "gapMs": ms between the first two subscriptions}.
import { registerHooks } from "node:module"
import { readFileSync } from "node:fs"
import { pathToFileURL } from "node:url"

registerHooks({
  resolve(specifier, context, next) {
    if (specifier === "@opencode/plugin")
      return { url: "data:text/javascript,export const Plugin={define:(p)=>p}", shortCircuit: true }
    return next(specifier, context)
  },
})

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const plugin = (await import(pathToFileURL(process.argv[2]).href)).default
const script = JSON.parse(readFileSync(process.argv[3], "utf8"))

const subscribed = []
const ctx = {
  session: { switchModel: async () => {} },
  event: {
    subscribe(options) {
      subscribed.push(Date.now())
      const events = script[subscribed.length - 1]
      return (async function* () {
        if (!events) return await new Promise((resolve) => options.signal.addEventListener("abort", resolve, { once: true }))
        for (const e of events) {
          if (e.throw) throw new Error(e.throw)
          yield e
        }
        await new Promise((resolve) => options.signal.addEventListener("abort", resolve, { once: true }))
      })()
    },
  },
}

const cleanup = await plugin.setup(ctx)
await sleep(Number(process.env.HARNESS_RUN_MS ?? 3000))
cleanup?.()
console.log(JSON.stringify({ subscribes: subscribed.length, gapMs: subscribed.length > 1 ? subscribed[1] - subscribed[0] : null }))
process.exit(0)
