// The hive at a glance: accounts, every front's mail and drones, the machine gate.
// Read-only: it runs `hc-hive state --json` and `hive accounts` (both read stored files only)
// and reads the swarm files; it never writes, mails, starts or kills anything.

import { View, div } from "gpui-kit";
import { v_flex, h_flex } from "gpui-base";
import { exec, readTextFile, watchFolder, home, checking, terminals, theme, run, window } from "herdr";

const REFRESH_MS = 30000;
// A finished drone stays listed this long after its last brief, report or kill.
const RECENT_S = 2 * 3600;
// Holds the widest ago(), "20h00": 38.4 px at text size 12 in Geist, the app's default UI font.
const AGE_W = 40;

const now = () => Date.now() / 1000;

function ago(sec) {
  const s = Math.max(0, Math.floor(sec));
  if (s < 60) return "<1m";
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h${String(Math.floor((s % 3600) / 60)).padStart(2, "0")}`;
  return `${Math.floor(s / 86400)}d`;
}

async function sh(cmd, args) {
  try {
    return await exec(cmd, args, { timeout: 10000 });
  } catch (e) {
    return { code: -1, stdout: "", stderr: String(e) };
  }
}

// `hive` and `hc-hive` for the default front. An app started from the desktop may have neither
// ~/.local/bin (they and the `hc` they call) nor Homebrew's folder (`herdr`, which `hive` needs) in PATH.
const swarm = (...cmd) => sh("sh", ["-c",
  'export PATH="$PATH:$HOME/.local/bin:/home/linuxbrew/.linuxbrew/bin"; exec env -u HIVE_DIR -u HIVE_FRONT -u HIVE_DRONE "$@"', "sh", ...cmd]);

const reportStatus = (text) => /^STATUS:\s*([A-Z]+)/m.exec(text ?? "")?.[1] ?? "";

// accounts.conf: the thresholds the table shows; the ranking itself comes from `hive accounts`.
function parseConf(text) {
  const out = { maxAge: 10, accounts: {} };
  for (const raw of (text ?? "").split("\n")) {
    const line = raw.replace(/#.*/, "").trim();
    const age = /^max_age\s*=\s*(\d+)$/.exec(line);
    if (age) out.maxAge = Number(age[1]);
    const words = line.split(/\s+/);
    if (words[0] !== "account" || !words[1]) continue;
    const a = { week: 90, disabled: words.includes("disabled") };
    for (const w of words) {
      const m = /^week_threshold=(\d+)$/.exec(w);
      if (m) a.week = Number(m[1]);
    }
    out.accounts[words[1]] = a;
  }
  return out;
}

// The account a spawn would take: the row `hive accounts` marks SELECTED.
function selected(table) {
  for (const line of (table ?? "").split("\n")) if (line.includes("SELECTED")) return line.trim().split(/\s+/)[0];
  return null;
}

function capacity(conf) {
  const m = /^\s*HIVE_GATE_CAPACITY\s*=\s*"?(\d+)/m.exec(conf ?? "");
  return m ? Number(m[1]) : 2;
}

// gate.log: "<stamp> <who> ENTER|RELEASE <desc>"; a window is open while its who's last record is ENTER.
function gateState(log, queue) {
  const last = new Map();
  for (const line of (log ?? "").split("\n")) {
    const f = line.trim().split(/[ \t]+/);
    if (f.length < 3) continue;
    last.set(f[1], { who: f[1], kind: f[2], at: Date.parse(f[0]) / 1000, desc: f.slice(3).join(" ") });
  }
  const open = [...last.values()].filter((r) => r.kind === "ENTER").sort((a, b) => a.at - b.at);
  const names = (queue ?? "").split("\n").map((s) => s.trim()).filter(Boolean);
  return { open, queue: names.map((n) => ({ name: n, inside: last.get(n)?.kind === "ENTER" })) };
}

function tidyReset(text) {
  return (text ?? "").replace(/\s*\([^)]*\)/g, "").replace(/\s*·.*$/, "").replace(",", "").trim();
}

export default class Hive extends View {
  init(_props, cx) {
    this.data = null;
    this.error = null; // why the last load failed; data keeps what the one before read
    this.busy = false;
    this.again = false;
    this.dirty = false;
    this.sig = "";
    this.reports = new Map();
    this.watching = new Map();
    if (checking()) return;
    this.refresh(cx);
    cx.timer.every(REFRESH_MS, (cx) => {
      if (window()?.visible !== false) this.refresh(cx);
    });
    // A drone terminal appearing or ending shows in render; it asks for a reload here.
    cx.timer.every(3000, (cx) => {
      if (!this.dirty) return;
      this.dirty = false;
      this.refresh(cx);
    });
  }

  async close() {
    this.closed = true;
    for (const w of this.watching.values()) w?.cancel();
  }

  refresh(cx) {
    if (this.busy) {
      this.again = true;
      return;
    }
    this.busy = true;
    cx.spawn(async (cx) => {
      try {
        do {
          this.again = false;
          try {
            this.data = await this.load();
            this.error = null;
          } catch (e) {
            this.error = String(e);
          }
          cx.notify();
        } while (this.again && !this.closed);
      } finally {
        this.busy = false;
      }
      this.watch(cx);
    });
  }

  // Letters and hc-hive drone files change when something happens: watch them, poll the rest.
  watch(cx) {
    const dirs = [...(this.data?.mailDirs ?? [])];
    if (this.data?.hcDir) dirs.push(`${this.data.hcDir}/drones`);
    for (const dir of dirs) {
      if (this.watching.has(dir) || this.closed) continue;
      this.watching.set(dir, null);
      cx.spawn(async (cx) => {
        for (;;) {
          const w = watchFolder(dir);
          this.watching.set(dir, w);
          try {
            await w;
          } catch {
            this.watching.delete(dir);
            return;
          }
          if (this.closed) return;
          this.refresh(cx);
        }
      });
    }
  }

  async load() {
    const H = home();
    const tui = `${H}/.herdr-hive`;
    const [hcState, table, cache, conf, hiveConf, log, queue, frontList] = await Promise.all([
      swarm("hc-hive", "state", "--json"),
      swarm("hive", "accounts"),
      readTextFile(`${tui}/usage-cache.json`),
      readTextFile(`${tui}/accounts.conf`),
      readTextFile(`${tui}/hive.conf`),
      readTextFile(`${tui}/gate.log`),
      readTextFile(`${tui}/gate.queue`),
      sh("find", [`${tui}/fronts`, "-mindepth", "1", "-maxdepth", "1", "-type", "d", "-printf", "%f\n"]),
    ]);
    const errors = [];

    let hc = null;
    try {
      hc = JSON.parse(hcState.stdout);
    } catch {
      errors.push(`hc-hive state: ${(hcState.stderr || "no output").trim().split("\n")[0]}`);
    }
    const hcFronts = (hc?.fronts ?? []).map((f) => ({ kind: "hc", name: f.name, dir: f.dir, coord: f.coord_pane, drones: f.drones ?? [] }));
    const tuiFronts = [{ kind: "tui", name: "default", dir: tui }].concat(
      frontList.stdout.split("\n").filter(Boolean).sort().map((n) => ({ kind: "tui", name: n, dir: `${tui}/fronts/${n}` })));

    const mailDirs = [...hcFronts, ...tuiFronts].map((f) => `${f.dir}/mail/coord`);
    const [mail, files] = await Promise.all([
      sh("find", [...mailDirs, "-mindepth", "1", "-maxdepth", "1", "-type", "f", "!", "-name", ".*", "-printf", "%h\n"]),
      sh("find", [...tuiFronts.map((f) => `${f.dir}/drones`), "-mindepth", "2", "-maxdepth", "2",
        "(", "-name", ".killed", "-o", "-name", "report.md", "-o", "-name", "brief.md", ")", "-printf", "%h\t%f\t%T@\n"]),
    ]);
    const unread = new Map();
    for (const d of mail.stdout.split("\n").filter(Boolean)) unread.set(d, (unread.get(d) ?? 0) + 1);

    // Today's hive: from its files. Its live state would need `hive state --json`, which asks the
    // TUI for every pane and takes seconds, so the panel shows report and kill state only.
    const tuiDrones = new Map();
    for (const line of files.stdout.split("\n")) {
      const [dir, file, mtime] = line.split("\t");
      if (!file) continue;
      const d = tuiDrones.get(dir) ?? { dir, files: {} };
      d.files[file] = Number(mtime);
      tuiDrones.set(dir, d);
    }
    const t = now();
    for (const f of tuiFronts) {
      const prefix = `${f.dir}/drones/`;
      f.drones = [];
      for (const d of tuiDrones.values()) {
        if (!d.dir.startsWith(prefix) || d.dir.slice(prefix.length).includes("/")) continue;
        const killed = ".killed" in d.files;
        const latest = Math.max(...Object.values(d.files));
        if (killed && t - latest > RECENT_S) continue;
        let report = "";
        if ("report.md" in d.files) {
          const key = `${d.dir}:${d.files["report.md"]}`;
          if (!this.reports.has(key)) this.reports.set(key, reportStatus(await readTextFile(`${d.dir}/report.md`)));
          report = this.reports.get(key);
        }
        f.drones.push({ name: d.dir.slice(prefix.length), killed, report, hasReport: "report.md" in d.files });
      }
      f.drones.sort((a, b) => Number(a.killed) - Number(b.killed) || a.name.localeCompare(b.name));
    }

    let usage = {};
    try {
      usage = JSON.parse(cache ?? "{}").accounts ?? {};
    } catch {
      errors.push("usage-cache.json: not valid JSON");
    }
    const c = parseConf(conf);
    const pick = selected(table.stdout);
    if (!pick && table.code !== 0) errors.push(`hive accounts: ${(table.stderr || "failed").trim().split("\n")[0]}`);
    const names = [...new Set([...Object.keys(c.accounts), ...Object.keys(usage)])];
    const accounts = names.filter((n) => !c.accounts[n]?.disabled).map((n) => {
      const u = usage[n] ?? {};
      return { name: n, week: u.week_pct, threshold: c.accounts[n]?.week ?? null, reset: tidyReset(u.week_reset_text),
        measured: u.measured_at ?? null, error: u.error ?? null, pick: n === pick,
        models: (Array.isArray(u.model_weeks) ? u.model_weeks : []).map((m) => ({ name: m.name, pct: m.pct, reset: tidyReset(m.reset_text) })) };
    });

    return {
      hcDir: hc?.dir ?? null, mailDirs, unread, hcFronts, tuiFronts, accounts, maxAge: c.maxAge, pick,
      gate: gateState(log, queue), capacity: capacity(hiveConf), errors, at: t,
    };
  }

  // An hc-hive drone's state: the core's live status, else what the last read said.
  hcState(d, live) {
    const term = d.meta?.terminal;
    const tt = term ? live.get(term) : null;
    if (tt?.state === "live") return tt.status ?? "live";
    if (d.status !== "dead") return d.status || "unknown";
    if (d.killed) return "killed";
    return d.report?.written ? "gone" : "crashed";
  }

  render() {
    const t = theme();
    const D = this.data;
    const list = terminals();
    const live = new Map(list.map((x) => [x.address, x]));
    if (D) {
      const coords = new Set(D.hcFronts.map((f) => f.coord).filter(Boolean));
      const drones = new Set(D.hcFronts.flatMap((f) => f.drones.map((d) => d.meta?.terminal)).filter(Boolean));
      const sig = list.filter((x) => drones.has(x.address) || coords.has(x.parent)).map((x) => `${x.address}:${x.state}`).sort().join(",");
      if (sig !== this.sig) {
        if (this.sig !== "") this.dirty = true;
        this.sig = sig;
      }
    }

    const color = {
      working: t.working, blocked: t.blocked, done: t.done, idle: t.idle,
      killed: t.dim, gone: t.dim, crashed: t.blocked, unknown: t.unknown,
    };
    const head = (text, right) => h_flex().px(12).pt(10).pb(4).items_center().justify_between()
      .child(div().text_size(11).text_color(t.muted).font_semibold().child(text))
      .when(right != null, (el) => el.child(right));
    const dot = (c) => div().size(7).rounded(4).flex_none().bg(c);
    const badge = (report, has) => {
      if (!has) return div().text_color(t.dim).child("no report");
      const c = report === "DONE" ? t.done : report === "BLOCKED" || report === "FAILED" ? t.blocked : t.muted;
      return div().text_color(c).font_semibold().child(report || "report");
    };
    const row = (id) => h_flex().id(id).px(12).py(2).gap(6).items_center().text_size(12);

    const body = v_flex().w_full();
    if (!D) {
      return v_flex().id("hive").size_full().bg(t.chrome).text_color(t.muted).p(12).text_size(12)
        .child(this.error ? `Cannot read the hive: ${this.error}` : "Reading the hive…");
    }

    if (this.error) body.child(row("err-load").child(div().truncate().text_color(t.blocked).child(`not refreshed: ${this.error}`)));

    // Accounts
    body.child(head("ACCOUNTS", div().text_size(11).text_color(t.dim).child(D.pick ? `next: ${D.pick}` : "next: ?")));
    for (const a of D.accounts) {
      const age = a.measured ? now() - a.measured : null;
      const stale = age == null || age > D.maxAge * 60;
      const over = a.week != null && a.threshold != null && a.week >= a.threshold;
      body.child(row(`acc-${a.name}`)
        .child(dot(a.pick ? t.accent : t.dim))
        .child(div().flex_1().truncate().text_color(t.foreground).when(a.pick, (el) => el.font_semibold()).child(a.name))
        .child(div().text_color(a.week >= 100 || over ? t.blocked : t.foreground).child(a.week == null ? "—" : `${a.week}%`))
        .child(div().w(74).flex_none().truncate().text_color(t.muted).child(a.reset || ""))
        .child(div().w(AGE_W).flex_none().whitespace_nowrap().text_color(stale ? t.blocked : t.dim).child(age == null ? "never" : ago(age))));
      // Per-model weekly limits (drones run on one model, so this is often the binding one).
      for (const m of a.models) {
        body.child(row(`acc-${a.name}-${m.name}`).pl(25).text_size(11.5)
          .child(div().flex_1().truncate().text_color(t.muted).child(`week (${m.name})`))
          .child(div().text_color(m.pct >= 100 ? t.blocked : t.foreground).child(m.pct == null ? "—" : `${m.pct}%`))
          .child(div().w(74).flex_none().truncate().text_color(t.dim).child(m.reset && m.reset !== a.reset ? m.reset : ""))
          .child(div().w(AGE_W).flex_none()));
      }
    }

    // Gate
    const g = D.gate;
    const full = g.open.length >= D.capacity;
    body.child(head("GATE", div().text_size(11).text_color(full ? t.blocked : t.dim).child(`${g.open.length}/${D.capacity} open`)));
    for (const w of g.open) {
      body.child(row(`g-${w.who}`)
        .child(dot(t.working))
        .child(div().w(96).flex_none().truncate().text_color(t.foreground).child(w.who))
        .child(div().flex_1().truncate().text_color(t.muted).child(w.desc))
        .child(div().text_color(t.dim).child(Number.isFinite(w.at) ? ago(now() - w.at) : "")));
    }
    body.child(row("g-queue").child(div().flex_1().truncate().text_color(t.dim).child(
      g.queue.length ? `queue: ${g.queue.map((q, i) => `${i + 1}. ${q.name}${q.inside ? " (in)" : ""}`).join("  ")}` : "queue empty")));


    // Fronts
    const fronts = [...D.hcFronts, ...D.tuiFronts];
    for (const f of fronts) {
      const n = D.unread.get(`${f.dir}/mail/coord`) ?? 0;
      body.child(head(`${f.kind === "hc" ? "HC" : "TUI"} · ${f.name.toUpperCase()}`,
        div().text_size(11).text_color(n > 0 ? t.blocked : t.dim).when(n > 0, (el) => el.font_semibold())
          .child(n === 1 ? "1 letter" : `${n} letters`)));
      const shown = f.kind === "hc"
        ? f.drones.filter((d) => d.status !== "dead" || now() - Math.max(d.brief?.mtime ?? 0, d.report?.mtime ?? 0) < RECENT_S)
        : f.drones;
      // Killed drones are routine: one line counts them instead of a row each.
      const killed = shown.filter((d) => d.killed).length;
      const rows = shown.filter((d) => !d.killed);
      if (!rows.length && !killed) body.child(row(`none-${f.kind}-${f.name}`).child(div().text_color(t.dim).child("no drones")));
      for (const d of rows) {
        if (f.kind === "hc") {
          const s = this.hcState(d, live);
          const term = d.meta?.terminal;
          const canFocus = term && live.get(term)?.state === "live";
          body.child(row(`d-hc-${f.name}-${d.name}`)
            .when(canFocus, (el) => el.hover((st) => st.bg(t.hover)).on_click(() => run("agent.focus", { terminal: term })))
            .child(dot(color[s] ?? t.unknown))
            .child(div().flex_1().truncate().text_color(t.foreground).child(d.name))
            .child(div().text_color(t.muted).child(s))
            .child(badge(d.report?.status, d.report?.exists)));
        } else {
          body.child(row(`d-tui-${f.name}-${d.name}`)
            .child(dot(t.idle))
            .child(div().flex_1().truncate().text_color(t.foreground).child(d.name))
            .child(div().text_color(t.muted).child("not killed"))
            .child(badge(d.report, d.hasReport)));
        }
      }
      if (killed) body.child(row(`killed-${f.kind}-${f.name}`).child(div().text_color(t.dim).child(`${killed} killed in the last ${RECENT_S / 3600}h`)));
    }

    for (const [i, e] of D.errors.entries()) body.child(row(`err-${i}`).child(div().truncate().text_color(t.blocked).child(e)));
    body.child(div().h(10));

    return v_flex().id("hive").size_full().bg(t.chrome).child(
      div().id("hive-scroll").size_full().overflow_y_scrollbar().child(body));
  }
}
