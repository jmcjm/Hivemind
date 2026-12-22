// hc-hive-coord, the TUI half: the letters of an opencode coordinator in hc-hive, loaded only by its
// own opencode (written and listed by `hc-hive drone-run coord`). `hc-hive hook coord-ear` waits for a
// letter and watches over the drones meanwhile; its HIVE-MAIL line goes, as a synthetic message, into
// the session the person has on the screen. It starts an idle session, or is taken into the running
// turn before its next model call. Nothing is typed, and a draft in the prompt is not touched.
//
// A line that waits for a turn the person stops with Esc is taken up by opencode itself, at once.
// Others it loses, or leaves lying: one that waited for the answer to a question the person dismissed
// stays in the session's inbox and wakes nobody, one that came while messages were being undone is
// dropped with them, and a session opened with /new knows nothing of any. So each line is followed until it is in
// the conversation. When it is not going to be, the ear tells again of every letter still in the mailbox.
import { Plugin } from "@opencode/plugin/tui"
import { parseModel, until } from "./hook.ts"

const env = process.env
const MAIL = "hc-hive: swarm mail"
const RULES = "hc-hive: the coordinator's rules"

export default Plugin.define({
  id: "hc-hive-coord",
  setup(ctx) {
    const { HC_HIVE_MODEL: model, HC_HIVE_SOURCE: source } = env
    if (env.HC_HIVE_PID !== String(process.pid) || !model) return
    const { session } = ctx.client
    const gone = new AbortController()
    const { sleep, hook, retry, listen } = until(gone.signal)

    // root is the session a subagent's belongs to, itself for any other.
    const roots = new Map<string, string>()
    const root = async (id: string) => {
      let at = roots.get(id)
      if (!at) {
        at = id
        for (let up; (up = (await session.get({ sessionID: at })).parentID); ) at = up
        roots.set(id, at)
      }
      return at
    }

    // onScreen is the session the person looks at: "" on the home screen, undefined on any other.
    const onScreen = async () => {
      const at = ctx.ui.router.current()
      if (at.type === "session") return root(at.sessionID)
      return at.type === "home" ? "" : undefined
    }

    // blank: the home screen with nothing typed. Going to a session from there would drop a draft.
    const blank = () => ctx.ui.router.current().type === "home" && ctx.renderer.currentFocusedEditor?.plainText === ""

    // target is where a letter goes: the session on the screen, a new one from a blank home screen,
    // or nowhere for now.
    let spare: string | undefined
    const target = async () => {
      const at = await onScreen()
      if (at || !blank()) return at
      spare ??= (await session.create({ location: { directory: process.cwd() }, model: parseModel(model) })).id
      if (!blank()) return
      const made = spare
      spare = undefined
      ctx.ui.router.navigate({ type: "session", sessionID: made })
      return made
    }

    // lines are those not yet seen in the conversation of told, the last session letters went to.
    // owed: letters the model may not know of are to be told again.
    let lines: { id: string; idle: number }[] = []
    let told = ""
    let owed = false
    let undoing = false // messages of told are being taken back
    // patience is how many looks a line may lie in an idle session. It grows while lines get lost, so
    // that an opencode that takes none is not asked every other second.
    let patience = 2

    const drop = (sessionID: string, inboxID: string) => session.inbox.cancel({ sessionID, inboxID })

    // leave gives up told for another session, whose model knows nothing of the letters told there.
    const leave = async () => {
      const [from, left] = [told, lines]
      ;[told, lines, undoing] = ["", [], false]
      if (from) owed = true
      for (const l of left) await drop(from, l.id).catch(() => {})
    }

    const tell = async (text: string) => {
      const sessionID = await retry(target, 10)
      if (!sessionID) {
        owed = true
        return
      }
      const { out: rules } = await hook(["coord-enter"], { session_id: sessionID, source })
      if (rules) await retry(() => session.synthetic({ sessionID, text: rules, description: RULES, resume: false }), 10)
      const { id } = await retry(
        () => session.synthetic({ sessionID, text, description: MAIL, delivery: "steer" }),
        10,
      )
      if (told !== sessionID) await leave()
      told = sessionID
      lines.push({ id, idle: 0 })
    }

    // look follows the lines, once a second.
    const look = async () => {
      const at = await onScreen()
      if (told && at !== undefined && at !== told) await leave()
      if (told) {
        // Messages the person takes back are gone with their next one.
        const revert = !!(await session.get({ sessionID: told })).revert
        if (undoing && !revert) owed = true
        undoing = revert
      }
      if (lines.length) {
        const waiting = new Set((await session.inbox.list({ sessionID: told })).map((i) => i.id))
        const busy = undoing || told in (await session.active())
        for (const l of [...lines]) {
          if (waiting.has(l.id)) {
            l.idle = busy ? 0 : l.idle + 1
            if (l.idle < patience) continue
            await drop(told, l.id)
          } else if (await arrived(l.id)) {
            lines = lines.filter((o) => o !== l)
            patience = 2
            continue
          }
          lines = lines.filter((o) => o !== l)
          patience = Math.min(patience * 2, 60)
          owed = true
        }
      }
      if (owed && (at || blank())) {
        owed = false
        if ((await hook(["coord-forget"], {})).code !== 0) owed = true
      }
    }
    const arrived = (messageID: string) =>
      session.message.get({ sessionID: told, messageID }).then(
        () => true,
        (e) => {
          if (e?._tag === "MessageNotFoundError") return false
          throw e
        },
      )

    // What an earlier run left waiting comes again by itself: the ear starts over, and so do the rules.
    const clean = async () => {
      const sessionID = await onScreen()
      if (!sessionID) return
      for (const i of await session.inbox.list({ sessionID }))
        if (i.type === "synthetic" && [MAIL, RULES].includes(i.payload.description ?? "")) await drop(sessionID, i.id)
    }

    void (async () => {
      await retry(clean, 20).catch(() => {})
      void (async () => {
        for (;;) {
          await sleep(1_000)
          await look().catch(() => {}) // asked again in a second
        }
      })().catch(() => {}) // disposed of
      await listen("coord-ear", tell)
    })().catch(() => {}) // disposed of
    return () => gone.abort()
  },
})
