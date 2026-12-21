package spawn

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// ReportArchive is where kill keeps a copy of the drone's report (HIVE_REPORT_ARCHIVE, a template
// with {hive}, {front} and {drone}), "" when no copy is kept.
func (e *Env) ReportArchive(name string) string {
	t := e.Cfg.String("HIVE_REPORT_ARCHIVE", "")
	if t == "" {
		return ""
	}
	return strings.NewReplacer("{hive}", e.machine().Dir, "{front}", e.Front.Label(), "{drone}", name).Replace(t)
}

// Kill ends a drone. A living drone's tab (or workspace, or pane) is closed and its directory
// stays, marked .killed: a living drone is usually killed for its report. A dead one is archived
// and removed. purge removes it with its mailbox and history, without an archive. Its temp files
// go in every case: nothing resumes them, and they run to gigabytes.
func (e *Env) Kill(ctx context.Context, name string, purge bool) error {
	f, m := e.Front.Front, e.machine()
	// A name hive would not spawn is no drone: '..' would name the front's directory.
	if !drone.ValidName(name) {
		return e.UnknownDrone(name)
	}
	if fi, err := os.Stat(f.DroneDir(name)); err != nil || !fi.IsDir() {
		return e.UnknownDrone(name)
	}
	// The report is evidence: copied out before anything is closed or removed.
	if dst := e.ReportArchive(name); dst != "" {
		if data, err := os.ReadFile(filepath.Join(f.DroneDir(name), "report.md")); err == nil {
			if os.MkdirAll(filepath.Dir(dst), 0o777) == nil && os.WriteFile(dst, data, 0o666) == nil {
				fmt.Fprintf(e.Out, "kill: report of %s kept as %s\n", name, dst)
			} else {
				fmt.Fprintf(e.Err, "kill: warning — could not copy the report of %s to %s\n", name, dst)
			}
		}
	}
	// The state is read BEFORE anything is closed: afterwards every drone looks dead.
	state := drone.State(ctx, e.Herdr, f, name)
	meta, _ := drone.Load(f, name)
	// The event carries the drone as it was: a dead or purged one is gone once it is sent.
	ev := DroneEvent(hiveplugin.EventDroneKilled, f, name, map[string]any{"state": state, "purged": purge, "report_archive": e.ReportArchive(name)})
	defer func() { e.emit(ctx, ev) }()
	closed, err := drone.Close(ctx, e.Herdr, m, f, name)
	if err != nil {
		// The agent may still be running: its temp files, state and directory stay.
		return Die("kill: %s — %v; nothing removed", name, err)
	}
	e.cleanup(ctx, name, meta)
	if name != "coord" { // .wake-coord is the coordinator's
		os.Remove(f.WakeMarker(name))
	}
	if t, ok := drone.Tmp(m, f, name); ok {
		m.RemovePath(t)
	}
	if purge {
		if err := drone.Remove(m, f, name); err != nil {
			return Die("kill: %s closed, but not all of it could be removed — %v", name, err)
		}
		fmt.Fprintf(e.Out, "kill: %s (removed along with mailbox and history)\n", name)
		return nil
	}
	if state == "dead" {
		// A corpse is archived and removed, as prune does, so it stops haunting hive status.
		arch, err := drone.Archive(f, "kill-"+name, name)
		if err != nil {
			return Die("kill: %s is dead but archiving failed — nothing removed", name)
		}
		if err := drone.Remove(m, f, name); err != nil {
			return Die("kill: %s was already dead — archived to %s, but not all of it could be removed — %v", name, arch, err)
		}
		fmt.Fprintf(e.Out, "kill: %s was already dead — archived to %s and removed\n", name, arch)
		return nil
	}
	// Concluded on purpose: the sweep must not keep reporting it as an anomaly.
	touch(filepath.Join(f.DroneDir(name), ".killed"))
	if closed == "" {
		closed = "nothing"
	}
	fmt.Fprintf(e.Out, "kill: %s (%s closed, report kept)\n", name, closed)
	return nil
}

// Prune removes dead drones (all of the front's, or the named ones) after archiving them, unless
// purge. Living drones are never touched, not even a blocked one. With herdr unreachable every
// drone would read as dead: nothing is pruned then.
func (e *Env) Prune(ctx context.Context, names []string, purge, dry bool) error {
	f, m := e.Front.Front, e.machine()
	if len(names) == 0 {
		names = drone.Names(f)
	}
	if len(names) == 0 {
		fmt.Fprintln(e.Out, "prune: no drones")
		return nil
	}
	if !e.Herdr.Reachable(ctx) {
		return Die("prune: herdr server unreachable (down, or older than this client) — every drone would read as dead; nothing pruned")
	}
	var dead []string
	for _, n := range names {
		if fi, err := os.Stat(f.DroneDir(n)); !drone.ValidName(n) || err != nil || !fi.IsDir() {
			fmt.Fprintf(e.Err, "prune: unknown drone: %s\n", n)
			continue
		}
		if st := drone.State(ctx, e.Herdr, f, n); st == "dead" {
			dead = append(dead, n)
		} else {
			fmt.Fprintf(e.Out, "prune: keeping %s (%s)\n", n, st)
		}
	}
	if len(dead) == 0 {
		fmt.Fprintln(e.Out, "prune: nothing to prune (0 dead drones)")
		return nil
	}
	if dry {
		how := " after archiving"
		if purge {
			how = " without archiving"
		}
		fmt.Fprintf(e.Out, "prune: would remove %d dead drone(s)%s:\n", len(dead), how)
		for _, n := range dead {
			fmt.Fprintf(e.Out, "  %s\n", n)
		}
		return nil
	}
	arch := ""
	if !purge {
		a, err := drone.Archive(f, "prune", dead...)
		if err != nil {
			return Die("prune: archiving failed — nothing removed (use --purge to delete without an archive)")
		}
		arch = a
	}
	var evs []plugin.Event
	var removed, failed []string
	for _, n := range dead {
		meta, _ := drone.Load(f, n)
		evs = append(evs, DroneEvent(hiveplugin.EventDroneKilled, f, n, map[string]any{"state": "dead", "purged": purge, "pruned": true}))
		e.cleanup(ctx, n, meta)
		if err := drone.Remove(m, f, n); err != nil {
			fmt.Fprintf(e.Err, "prune: %s not fully removed — %v\n", n, err)
			failed = append(failed, n)
			continue
		}
		removed = append(removed, n)
	}
	for _, ev := range evs {
		e.emit(ctx, ev)
	}
	if len(removed) > 0 {
		fmt.Fprintf(e.Out, "prune: removed %d dead drone(s): %s\n", len(removed), strings.Join(removed, " "))
	}
	if arch != "" {
		fmt.Fprintf(e.Out, "prune: archive %s\n", arch)
	}
	if len(failed) > 0 {
		return Die("prune: %d dead drone(s) not fully removed: %s", len(failed), strings.Join(failed, " "))
	}
	return nil
}

// cleanup removes what the drone's engine staged outside its directory (engine.Cleaner); a
// failure is a warning, the drone is gone either way.
func (e *Env) cleanup(ctx context.Context, name string, meta *drone.Meta) {
	if meta == nil {
		return
	}
	eng, err := engine.ForMeta(meta)
	if err != nil {
		return
	}
	if c, ok := eng.(engine.Cleaner); ok {
		if err := c.Cleanup(ctx, meta); err != nil {
			fmt.Fprintf(e.Err, "warning: %s: %s left files behind — %s\n", name, eng.Name(), err)
		}
	}
}

// Rename gives a drone another name: its directory, mailbox and the paths its brief names follow.
// A running swarm drone is refused: its process keeps the name it was started with (HIVE_DRONE,
// the mailbox its inbox reads, the brief and report paths it was told), so its hooks and mail
// would go on under the old name, and a new drone of that name would read its mail. Killed, it
// keeps its report; renamed, it comes back with the new name through revive. A dead drone has
// nothing in herdr to rename: its old tab or agent name may be another's by now. An adopted agent
// has no swarm environment and is renamed live, its herdr agent first: say and task address it
// by that name, so a refused agent rename renames nothing.
func (e *Env) Rename(ctx context.Context, old, new string) error {
	f, m := e.Front.Front, e.machine()
	if !drone.ValidName(old) || !isDir(f.DroneDir(old)) {
		return e.UnknownDrone(old)
	}
	if !drone.ValidName(new) {
		return Die("name '%s' rejected: herdr requires [a-z][a-z0-9_-]{0,31}", new)
	}
	if drone.Reserved(new) {
		return Die("name '%s' rejected: coord, all and lock are the swarm's own addresses", new)
	}
	if _, err := os.Lstat(f.DroneDir(new)); err == nil {
		return Die("drone %s already exists — pick another name", new)
	}
	if err := e.NameFreeElsewhere(new); err != nil {
		return err
	}
	meta, err := drone.Load(f, old)
	if err != nil {
		return e.UnknownDrone(old)
	}
	// An unreachable server makes every living drone read as dead.
	if !e.Herdr.Reachable(ctx) {
		return Die("rename: herdr server unreachable (down, or older than this client) — every drone would read as dead; nothing renamed")
	}
	st := drone.State(ctx, e.Herdr, f, old)
	if st != "dead" {
		if meta.Get("adopted") != "True" {
			return Die("rename: %s is running (%s) — its process keeps the name %s (HIVE_DRONE, its mailbox, its brief and report paths). Kill it first (its report stays), rename it, then bring it back: hive revive %s", old, st, old, new)
		}
		ws, pane, tab := meta.Get("workspace_id"), meta.Get("pane_id"), meta.Get("tab_id")
		if err := e.Herdr.AgentRename(ctx, pane, new); err != nil {
			return Die("rename: herdr refused the name '%s' for %s (taken by another live agent?) — nothing renamed", new, old)
		}
		// A drone in a tab renames its tab: the workspace is its coordinator's. A workspace's
		// label follows the drone only while the workspace is still its own alone.
		if tab != "" {
			e.Herdr.TabRename(ctx, tab, new)
		} else if ws != "" && drone.WorkspaceExclusive(ctx, e.Herdr, m, ws) {
			e.Herdr.WorkspaceRename(ctx, ws, new)
		}
	}
	src, dst := f.DroneDir(old), f.DroneDir(new)
	if err := os.Rename(src, dst); err != nil {
		return Die("rename: could not move %s to %s", src, dst)
	}
	meta.Set("name", new)
	if err := drone.WriteMeta(f, new, meta); err != nil {
		return Die("rename: could not write %s", drone.MetaPath(f, new))
	}
	if w := handOverMail(f, f, old, new); w != "" {
		fmt.Fprintf(e.Err, "rename: warning — %s\n", w)
	}
	if !rewriteBrief(src, dst) {
		fmt.Fprintf(e.Err, "rename: warning — %s still names the old paths\n", filepath.Join(dst, "brief.md"))
	}
	fmt.Fprintf(e.Out, "rename: %s -> %s\n", old, new)
	e.emit(ctx, DroneEvent(hiveplugin.EventDroneRenamed, f, new, map[string]any{"old": old, "new": new}))
	return nil
}

// handOverMail gives drone old of front sf's mailbox to drone new of front df and drops its
// wake-up marker. A drone called coord (from before the name was reserved) has no mailbox of its
// own: mail/coord and .wake-coord are the coordinator's, and they stay where they are.
func handOverMail(sf, df paths.Front, old, new string) string {
	if old == "coord" {
		return ""
	}
	w := moveMailbox(sf.Mailbox(old), df.Mailbox(new))
	os.Remove(sf.WakeMarker(old))
	return w
}

// moveMailbox hands the letters of mailbox smail to dmail. A mailbox that exists at dmail already
// (an inbox run, a letter sent there first) takes them; they are never nested under it where
// nobody reads. It returns a warning when letters stayed behind, "" otherwise.
func moveMailbox(smail, dmail string) string {
	if !isDir(smail) {
		return ""
	}
	if _, err := os.Lstat(dmail); err != nil {
		if os.MkdirAll(filepath.Dir(dmail), 0o777) != nil || os.Rename(smail, dmail) != nil {
			return "the mailbox stayed behind in " + smail
		}
		return ""
	}
	letters, _ := filepath.Glob(filepath.Join(smail, "*.json"))
	okAll := true
	for _, l := range letters {
		if os.Rename(l, filepath.Join(dmail, filepath.Base(l))) != nil {
			okAll = false
		}
	}
	// rmdir, not a recursive remove: a letter still being written keeps the old mailbox.
	if !okAll || os.Remove(smail) != nil {
		return "letters stayed behind in " + smail
	}
	return ""
}

// rewriteBrief points the brief in dst at its new directory: the brief tells the drone where its
// report goes, and hive wrote that path. False when the brief could not be rewritten.
func rewriteBrief(src, dst string) bool {
	bp := filepath.Join(dst, "brief.md")
	if !fileExists(bp) {
		return true
	}
	data, err := os.ReadFile(bp)
	if err == nil {
		err = writeAtomic(bp, []byte(strings.ReplaceAll(string(data), src+"/", dst+"/")))
	}
	return err == nil
}

// Unblock answers the dialog a drone is stuck on: resume (the preselected summary), trust (down
// to "Yes" first: the default button quits Claude Code), consent (option 2). A permission dialog
// or a question is a decision and is refused. It returns Silent (exit 1) when there was no dialog
// to answer or one is still shown after answering.
func (e *Env) Unblock(ctx context.Context, name string) error {
	meta, pane, err := e.paneOf(name)
	if err != nil {
		return err
	}
	eng := engineOf(meta)
	d := e.DialogOf(ctx, eng, pane)
	switch d.Kind {
	case engine.Resume, engine.Trust, engine.Consent:
		if e.Answer(ctx, name, pane, d) != nil {
			return Die("unblock: could not send the key to %s", name)
		}
	case engine.Permission:
		return Die("unblock: %s waits on a PERMISSION dialog — that is a decision, not a formality. Look first: hive peek %s", name, name)
	case engine.Question:
		return Die("unblock: %s waits on a QUESTION from its agent — an answer is a decision, not a formality. Read it with hive peek %s and answer it in its pane", name, name)
	default:
		fmt.Fprintf(e.Out, "unblock: %s is not stuck on a dialog hive can answer (status: %s) — nothing sent\n", name, herdr.Status(ctx, e.Herdr, pane))
		return Silent
	}
	for range 10 {
		e.sleep(time.Second)
		if e.DialogOf(ctx, eng, pane).Kind == engine.None {
			fmt.Fprintf(e.Out, "unblock: %s answered (%s dialog cleared, status: %s)\n", name, d.Kind, herdr.Status(ctx, e.Herdr, pane))
			return nil
		}
	}
	fmt.Fprintf(e.Err, "unblock: %s still shows a dialog after answering — look: hive peek %s\n", name, name)
	return Silent
}

// Adopt pulls a Claude Code started outside hive into the swarm as drone name. It records what
// the agent owns (a workspace it is alone in, else a tab it is alone in, else only its pane), so
// kill and revive never close more. An adopted drone has no swarm env until revive.
func (e *Env) Adopt(ctx context.Context, name, pane, account string) error {
	f, m := e.Front.Front, e.machine()
	if _, err := accounts.AccountDir(m.Home, account); err != nil {
		// An agent of another engine is adopted by that engine (engine.Adopter), on an account
		// of its own kind: a codex account is no Claude Code account.
		p, perr := e.Herdr.PaneGet(ctx, pane)
		other, ok := engine.Engine(nil), false
		if perr == nil {
			other, ok = engine.ForKind(p.Agent)
		}
		if _, adopts := other.(engine.Adopter); !ok || !adopts || other.Name() == engine.Default {
			return Die("%s", err)
		}
	} else {
		account = normal(account)
	}
	if !drone.ValidName(name) {
		return Die("name '%s' rejected: herdr requires [a-z][a-z0-9_-]{0,31}", name)
	}
	if drone.Reserved(name) {
		return Die("name '%s' rejected: coord, all and lock are the swarm's own addresses", name)
	}
	if fileExists(drone.MetaPath(f, name)) {
		return Die("drone %s already exists — pick another name", name)
	}
	if err := e.NameFreeElsewhere(name); err != nil {
		return err
	}
	p, err := e.Herdr.PaneGet(ctx, pane)
	if err != nil {
		return Die("no such pane: %s", pane)
	}
	eng, _ := engine.Get(engine.Default)
	if other, ok := engine.ForKind(p.Agent); ok && other.Name() != engine.Default {
		if _, ok := other.(engine.Adopter); !ok {
			// Started outside hive it lacks what an engine other than claude gets at launch (the
			// swarm environment, its config, its signals), and none of it attaches to a running
			// agent: only an engine that can read it back from the agent's own records adopts.
			return Die("pane %s hosts an agent of engine %s — hive cannot adopt it; such a drone is started by hive: end that agent and run 'hive spawn <name> --engine %s'", pane, other.Name(), other.Name())
		}
		eng = other
	} else if p.Agent != eng.HerdrKind() {
		agent := p.Agent
		if agent == "" {
			agent = "nothing"
		}
		return Die("pane %s does not host a claude agent (it hosts: %s)", pane, agent)
	}
	pane, ws := p.PaneID, p.WorkspaceID
	// --resume looks the session up by the directory Claude Code runs in: the foreground cwd.
	cwd := p.ForegroundCwd
	if cwd == "" {
		cwd = p.Cwd
	}
	sid := ""
	if p.AgentSession != nil && p.AgentSession.Kind == "id" {
		sid = p.AgentSession.Value
	}
	var adopted *drone.Meta
	if a, ok := eng.(engine.Adopter); ok {
		if adopted, err = a.Adopt(ctx, p, account); err != nil {
			return Die("adopt: %s — nothing adopted", err)
		}
		sid, cwd, account = adopted.Get("session_id"), adopted.Get("cwd"), adopted.Get("account")
	}
	// Adopting the coordinator's pane, or another drone's, would hand its place to the wrong owner.
	if cf, ok := m.FrontOfPane(pane); ok {
		return Die("pane %s is the coordinator's pane (front %s)", pane, paths.Label(cf))
	}
	for _, fr := range m.FrontNames() {
		fd := m.Front(fr)
		for _, n := range drone.Names(fd) {
			if dm, err := drone.Load(fd, n); err == nil && dm.Get("pane_id") == pane {
				return Die("pane %s already belongs to drone %s", pane, n)
			}
		}
	}
	if _, err := e.Herdr.WorkspaceGet(ctx, ws); err != nil {
		return Die("herdr could not describe workspace %s — cannot tell what the agent owns; nothing adopted", ws)
	}
	tab, ownWS := "", ""
	if drone.WorkspaceExclusive(ctx, e.Herdr, m, ws) {
		ownWS = ws
	} else {
		tab = p.TabID
		if tab == "" || !drone.TabExclusive(ctx, e.Herdr, m, tab) {
			tab = ""
			fmt.Fprintf(e.Err, "adopt: %s shares its tab — the drone owns only its pane; kill and revive close just that pane\n", pane)
		}
	}
	// The name is claimed in herdr first: agent names are unique among live agents.
	if e.Herdr.AgentRename(ctx, pane, name) != nil {
		return Die("herdr refused the name '%s' (taken by another live agent?) — nothing adopted", name)
	}
	if ownWS != "" {
		e.Herdr.WorkspaceRename(ctx, ws, name)
	} else if tab != "" {
		e.Herdr.TabRename(ctx, tab, name)
	}
	if err := os.MkdirAll(f.DroneDir(name), 0o777); err != nil {
		return Die("cannot create %s", f.DroneDir(name))
	}
	drone.ClearVerdicts(f, name, true)
	meta := drone.NewMeta()
	meta.Set("name", name, "pane_id", pane, "session_id", sid, "cwd", cwd, "account", account)
	if adopted != nil {
		for _, k := range []string{"engine", "model", "transcript_path"} {
			if v := adopted.Get(k); v != "" {
				meta.Set(k, v)
			}
		}
	}
	meta.SetBool("adopted", true)
	if ownWS != "" {
		meta.Set("workspace_id", ownWS)
	} else {
		meta.Set("home_workspace_id", ws)
		if tab != "" {
			meta.Set("tab_id", tab)
		}
	}
	if err := drone.WriteMeta(f, name, meta); err != nil {
		return Die("cannot write %s", drone.MetaPath(f, name))
	}
	tabPart := ""
	if tab != "" {
		tabPart = " tab=" + tab
	}
	fmt.Fprintf(e.Out, "adopt: %s  ws=%s%s pane=%s account=%s cwd=%s\n", name, ws, tabPart, pane, accounts.Label(account), cwd)
	var missing []string
	if sid == "" {
		missing = append(missing, "session_id")
	}
	if cwd == "" {
		missing = append(missing, "cwd")
	}
	if len(missing) > 0 {
		fmt.Fprintf(e.Err, "warning: herdr reported no %s — 'hive revive' would lose the history and refuses to run for %s\n", strings.Join(missing, " and "), name)
		return nil
	}
	fmt.Fprintf(e.Out, "sid=%s\n", sid)
	how := "--resume"
	if eng.Name() != engine.Default {
		how = eng.Name() + "'s resume"
	}
	fmt.Fprintf(e.Out, "note: an adopted agent has no swarm hooks (it will not report in), no swarm env and no mail protocol.\nFull integration: hive revive %s   (restart with %s; the conversation history survives)\n", name, how)
	return nil
}

// Revive restarts a drone with --resume, its conversation history intact. It comes back on the
// account it ran on; given names another; with accounts.conf and no HIVE_ACCOUNT pin it moves only
// off an account without room, to one that sees its transcript. Every refusal comes before
// anything is closed.
func (e *Env) Revive(ctx context.Context, name, given string, accountGiven bool) error {
	f, m := e.Front.Front, e.machine()
	if err := e.CheckLayout(); err != nil {
		return err
	}
	meta, err := drone.Load(f, name)
	if err != nil {
		return e.UnknownDrone(name)
	}
	cwd, sid, was := meta.Get("cwd"), meta.Get("session_id"), meta.Get("account")
	account := was
	if accountGiven {
		account = given
	}
	eng, err := engine.ForMeta(meta)
	if err != nil {
		return Die("revive: %s — nothing closed", err)
	}
	if sid == "" {
		sid = e.discoverSession(ctx, eng, drone.MetaPath(f, name), meta)
	}
	if cwd != "" && sid == "" && eng.Caps().ResumeNeedsSession {
		return Die("revive: %s has no %s session yet — the agent makes it at the first prompt and it was never recorded; nothing to resume (hive kill %s and spawn it again); nothing closed", name, eng.Name(), name)
	}
	if cwd == "" || (sid == "" && !assignsSession(eng)) {
		return Die("revive: %s has no recorded session id or cwd — it cannot be resumed; nothing closed", name)
	}
	if err := eng.ValidateMeta(meta); err != nil {
		return Die("revive: %s — nothing closed", err)
	}
	if err := eng.Check(ctx); err != nil {
		return Die("revive: %s — nothing closed", err)
	}
	if model, err := e.modelOf(eng, Options{Resume: true}, meta); err != nil {
		return err
	} else if err := e.launchCheck(ctx, eng, name, cwd, model); err != nil {
		return Die("revive: %s — nothing closed", err)
	}
	if _, err := e.effortOf(eng, Options{Resume: true, Name: name}, meta); err != nil {
		return Die("revive: %s — nothing closed", err)
	}
	if sid == "" {
		fmt.Fprintf(e.Out, "revive: %s never got its first prompt — no session to resume, it starts afresh\n", name)
	}
	if h, ok := eng.(engine.AccountHomes); ok && eng.Caps().Accounts {
		// The session belongs to the account it ran on: no move between accounts.
		if accountGiven && accounts.Label(normal(given)) != accounts.Label(was) {
			return Die("revive: %s drones stay on the account they ran on (%s) — no account move on revive; nothing closed", eng.Name(), accounts.Label(was))
		}
		dir, err := h.AccountDir(m.Home, normal(was))
		if err == nil {
			err = h.CheckAccount(ctx, normal(was), dir)
		}
		if err != nil {
			return Die("revive: %s — nothing closed", err)
		}
		drone.Close(ctx, e.Herdr, m, f, name)
		return e.Spawn(ctx, Options{Name: name, Cwd: cwd, Account: was, AccountGiven: true, Resume: true})
	}
	if !eng.Caps().Accounts {
		if accountGiven {
			fmt.Fprintf(e.Err, "revive: --account ignored — %s drones run without hive accounts\n", eng.Name())
		}
		drone.Close(ctx, e.Herdr, m, f, name)
		return e.Spawn(ctx, Options{Name: name, Cwd: cwd, AccountGiven: true, Resume: true})
	}
	if !accountGiven && e.Accounts.Auto() {
		wasL := accounts.Label(was)
		n, why, err := e.Accounts.Pick(sid, wasL)
		if err != nil {
			if _, print := accounts.ExitCode(err); print {
				fmt.Fprintf(e.Err, "hive: %s\n", err)
			}
			return Die("revive: no account for %s — nothing closed. To bring it back where it ran: hive revive %s --account %s", name, name, wasL)
		}
		account = n
		if n == wasL {
			fmt.Fprintf(e.Out, "revive: %s stays on %s — %s\n", name, n, why)
		} else {
			fmt.Fprintf(e.Out, "revive: %s moves %s -> %s — %s\n", name, wasL, n, why)
		}
	}
	accDir, err := accounts.AccountDir(m.Home, account)
	if err != nil {
		return Die("%s", err)
	}
	// A move between accounts resumes only when the target sees the transcript (a shared
	// projects/). Checked while the drone still lives.
	if accounts.Label(normal(account)) != accounts.Label(was) && !e.Accounts.SeesSession(accDir, sid) {
		return Die("revive: account '%s' does not see session %s (projects/ not shared with the drone's account?) — nothing closed", accounts.Label(normal(account)), sid)
	}
	drone.Close(ctx, e.Herdr, m, f, name)
	return e.Spawn(ctx, Options{Name: name, Cwd: cwd, Account: account, AccountGiven: true, Resume: true})
}

// In returns the environment of another front: what a command does there, it does as if run
// with --front <name>.
func (e *Env) In(front string) *Env {
	c := *e
	m := e.machine()
	c.Front = paths.Resolved{Front: m.Front(front), Machine: m, Named: true,
		Inherited: e.Front.Inherited, InheritedSet: e.Front.InheritedSet}
	return &c
}

// Move hands a drone to another front's coordinator. Its directory and mailbox go along, and a
// living drone is restarted there with --resume: its environment names its front, and a running
// process cannot be given another. It is told the new paths of its brief and report.
func (e *Env) Move(ctx context.Context, name, to string, force bool) error {
	m := e.machine()
	if to != paths.DefaultLabel && !(paths.ValidFront(to) && isDir(filepath.Join(m.Fronts, to))) {
		return Die("move: unknown front '%s' — hive fronts lists them", to)
	}
	// An unreachable server makes every living drone read as dead, and a living drone moved as a
	// dead one keeps running with its old front and paths.
	if !e.Herdr.Reachable(ctx) {
		return Die("move: herdr server unreachable (down, or older than this client) — every drone would read as dead; nothing moved")
	}
	if err := e.CheckLayout(); err != nil {
		return err
	}
	from, ok := m.DroneFront(name)
	if !drone.ValidName(name) || !ok {
		return Die("move: unknown drone: %s", name)
	}
	fromL, toL := paths.Label(from), paths.Label(to)
	if fromL == toL {
		return Die("move: %s already belongs to front %s", name, toL)
	}
	src := e.In(fromL)
	sf := src.Front.Front
	srcDir := sf.DroneDir(name)
	st := drone.State(ctx, e.Herdr, sf, name)
	live := st != "dead"
	meta, _ := drone.Load(sf, name)
	if meta == nil {
		meta = drone.NewMeta()
	}
	cwd, sid, account := meta.Get("cwd"), meta.Get("session_id"), meta.Get("account")
	if live {
		if st == "working" && !force {
			return Die("move: %s is working — the move restarts it and would cut its turn off. Wait until its turn ends, or pass --force", name)
		}
		if meta.Get("adopted") == "True" {
			return Die("move: %s is adopted and has no swarm env yet — revive it where it is first: hive --front %s revive %s", name, fromL, name)
		}
		eng, err := engine.ForMeta(meta)
		if err != nil {
			return Die("move: %s — nothing moved", err)
		}
		if sid == "" {
			sid = e.discoverSession(ctx, eng, drone.MetaPath(sf, name), meta)
		}
		if cwd != "" && sid == "" && eng.Caps().ResumeNeedsSession {
			return Die("move: %s has no %s session yet — the agent makes it at the first prompt and it was never recorded; it could not be resumed in front %s; nothing moved", name, eng.Name(), toL)
		}
		if cwd == "" || (sid == "" && !assignsSession(eng)) {
			return Die("move: %s has no recorded session id or cwd — it could not be resumed in front %s; nothing moved", name, toL)
		}
		if err := eng.ValidateMeta(meta); err != nil {
			return Die("move: %s — nothing moved", err)
		} else if err := eng.Check(ctx); err != nil {
			return Die("move: %s — nothing moved", err)
		}
		if model, err := e.modelOf(eng, Options{Resume: true}, meta); err != nil {
			return err
		} else if err := e.launchCheck(ctx, eng, name, cwd, model); err != nil {
			return Die("move: %s — nothing moved", err)
		}
		if _, err := e.effortOf(eng, Options{Resume: true, Name: name}, meta); err != nil {
			return Die("move: %s — nothing moved", err)
		}
		if h, ok := eng.(engine.AccountHomes); ok && eng.Caps().Accounts {
			dir, err := h.AccountDir(m.Home, normal(account))
			if err == nil {
				err = h.CheckAccount(ctx, normal(account), dir)
			}
			if err != nil {
				return Die("move: %s — nothing moved", err)
			}
		}
	}
	dst := e.In(toL)
	df := dst.Front.Front
	dstDir := df.DroneDir(name)
	if _, err := os.Lstat(dstDir); err == nil {
		return Die("move: %s exists already — nothing moved", dstDir)
	}
	if live {
		drone.Close(ctx, e.Herdr, m, sf, name)
	}
	os.MkdirAll(df.Drones, 0o777)
	os.MkdirAll(df.Mail, 0o777)
	if err := os.Rename(srcDir, dstDir); err != nil {
		closed := ""
		if live {
			closed = " — it is closed already: hive --front " + fromL + " revive " + name
		}
		return Die("move: could not move %s to %s%s", srcDir, dstDir, closed)
	}
	if w := handOverMail(sf, df, name, name); w != "" {
		fmt.Fprintf(e.Err, "move: warning — %s\n", w)
	}
	drone.ClearVerdicts(df, name, false)
	if !rewriteBrief(srcDir, dstDir) {
		fmt.Fprintf(e.Err, "move: warning — %s still names the old paths\n", filepath.Join(dstDir, "brief.md"))
	}
	fmt.Fprintf(e.Out, "move: %s  front %s -> %s\n", name, fromL, toL)
	// The plugins hear of it once its files are in the new front, whether or not it starts there.
	e.emit(ctx, DroneEvent(hiveplugin.EventDroneMoved, df, name, map[string]any{"from": fromL, "to": toL, "live": live}))
	if !live {
		fmt.Fprintf(e.Out, "move: %s was not running — bring it back in its new front: hive --front %s revive %s\n", name, toL, name)
		return nil
	}
	if err := dst.Spawn(ctx, Options{Name: name, Cwd: cwd, Account: accounts.Label(account), AccountGiven: true, Resume: true, KeepCoord: true}); err != nil {
		if msg := err.Error(); msg != "" {
			fmt.Fprintf(e.Err, "hive: %s\n", msg)
		}
		return Die("move: %s moved to front %s but did not start there — resume it: hive --front %s revive %s", name, toL, toL, name)
	}
	// Its conversation still names the old paths; one line puts it right.
	quiet := *dst
	quiet.Out = io.Discard
	if err := quiet.Say(ctx, name, []string{"hive: you were moved to front '" + toL + "' — 'coord' is now that front's coordinator. Your files moved with you: the brief is " +
		dstDir + "/brief.md, the report goes to " + dstDir + "/report.md (the old paths are gone). Nothing else changed."}, nil); err != nil {
		if msg := err.Error(); msg != "" {
			fmt.Fprintf(e.Err, "hive: %s\n", msg)
		}
		fmt.Fprintf(e.Err, "move: could not tell %s its new paths — tell it: report to %s/report.md\n", name, dstDir)
	}
	return nil
}

// discoverSession finds the session id of a drone whose agent assigns it and whose first event
// has not recorded it in meta.json, and records it there. Only an engine that cannot resume
// without one (Caps.ResumeNeedsSession) is asked; an engine that starts such a drone afresh is
// left to do so. "" when nothing is found.
func (e *Env) discoverSession(ctx context.Context, eng engine.Engine, metaPath string, meta *drone.Meta) string {
	d, ok := eng.(engine.SessionDiscoverer)
	if !ok || !eng.Caps().ResumeNeedsSession {
		return ""
	}
	var p herdr.Pane
	if id := meta.Get("pane_id"); id != "" {
		p, _ = e.Herdr.PaneGet(ctx, id)
	}
	sid, err := d.DiscoverSession(ctx, p, meta)
	if err != nil || sid == "" {
		return ""
	}
	if err := drone.SetMeta(metaPath, "session_id", sid); err != nil {
		return ""
	}
	meta.Set("session_id", sid)
	return sid
}

// assignsSession: the engine's agent assigns the session id (NewSessionID is ""). A drone of
// such an engine that never got its first prompt has none, and is started afresh.
func assignsSession(eng engine.Engine) bool {
	sid, err := eng.NewSessionID()
	return err == nil && sid == ""
}

func touch(p string) {
	if f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666); err == nil {
		f.Close()
	}
	now := time.Now()
	os.Chtimes(p, now, now)
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
