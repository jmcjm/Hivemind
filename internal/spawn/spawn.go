// Package spawn starts drones: a tab in the coordinator's workspace (or a workspace of their own),
// the agent started in it with the swarm's environment and protocol, and the startup dialogs
// answered. revive and move resume a drone through the same path.
package spawn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/engine/claude"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Error ends a lifecycle command with exit 1. A non-empty Msg is printed as "hive: <Msg>"; an
// empty one was reported already.
type Error struct{ Msg string }

func (e *Error) Error() string { return e.Msg }

// Die is an *Error with a formatted message.
func Die(format string, a ...any) error { return &Error{Msg: fmt.Sprintf(format, a...)} }

// Silent is an *Error whose message is on stderr already.
var Silent = &Error{}

// Env is what the lifecycle commands share.
type Env struct {
	Cfg      *config.Config
	Front    paths.Resolved
	Herdr    herdr.Client
	Accounts *accounts.Engine
	SkillDir string
	// Plugins are the machine's plugins: brief gates, events, text slots. nil: none.
	Plugins  *plugin.Registry
	Out, Err io.Writer
	// Sleep pauses between polls; time.Sleep when nil.
	Sleep func(time.Duration)
}

func (e *Env) sleep(d time.Duration) {
	if e.Sleep != nil {
		e.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (e *Env) machine() paths.Machine { return e.Front.Machine }

// Model is the model drones run: HIVE_MODEL, default opus.
func (e *Env) Model() string { return e.Cfg.String("HIVE_MODEL", "opus") }

// DisallowedTools are the tools a drone runs without: HIVE_DRONE_DISALLOWED_TOOLS (comma list),
// default PushNotification, so a drone cannot reach the human's phone or desktop on its own. Set
// to the empty string it removes none.
func (e *Env) DisallowedTools() []string {
	v, ok := e.Cfg.Get("HIVE_DRONE_DISALLOWED_TOOLS")
	if !ok {
		v = "PushNotification"
	}
	var out []string
	for _, t := range strings.Split(v, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// CheckLayout refuses a HIVE_DRONE_LAYOUT spawn could not honour; callers check it before they
// close anything.
func (e *Env) CheckLayout() error {
	switch l := e.layout(); l {
	case "tab", "workspace":
		return nil
	default:
		return Die("HIVE_DRONE_LAYOUT='%s' — tab or workspace", l)
	}
}

func (e *Env) layout() string { return e.Cfg.String("HIVE_DRONE_LAYOUT", "tab") }

// NameFreeElsewhere refuses a name another front already has a drone of: herdr's agent names are
// machine-wide, so a second 'review' would be handed the first one's tasks.
func (e *Env) NameFreeElsewhere(name string) error {
	owner, ok := e.machine().DroneFront(name)
	if !ok || paths.Label(owner) == e.Front.Label() {
		return nil
	}
	return Die("drone %s belongs to front %s — drone names are unique across fronts (herdr agent names are machine-wide). Pick another name, or bring it over: hive move %s %s",
		name, paths.Label(owner), name, e.Front.Label())
}

// Options of one spawn.
type Options struct {
	Name    string
	Cwd     string
	Account string // --account, else HIVE_ACCOUNT
	// AccountGiven: --account was on the command line.
	AccountGiven bool
	// Resume the drone's recorded session instead of starting a new one.
	Resume bool
	// Force a named account without room.
	Force bool
	// KeepCoord: register nobody as the coordinator (a move: the front it lands in keeps its own).
	KeepCoord bool
	// Engine of a new drone (--engine), else HIVE_ENGINE, else claude. A resumed drone keeps the
	// engine its meta names.
	Engine string
	// Model of a new drone of an engine other than claude (--model), else HIVE_<ENGINE>_MODEL.
	// Claude drones run HIVE_MODEL.
	Model string
}

// EngineName is the engine a new drone gets when --engine names none: HIVE_ENGINE, else claude.
func (e *Env) EngineName() string { return e.Cfg.String("HIVE_ENGINE", engine.Default) }

// modelOf is the model a drone of eng runs and the refusal of a model that cannot be honoured.
// A resumed drone keeps the model it was started with.
func (e *Env) modelOf(eng engine.Engine, o Options, old *drone.Meta) (string, error) {
	if eng.Name() == engine.Default {
		if o.Model != "" {
			return "", Die("--model is for drones of other engines; claude drones run HIVE_MODEL (%s)", e.Model())
		}
		return e.Model(), nil
	}
	if o.Resume && old != nil && old.Get("model") != "" {
		return old.Get("model"), nil
	}
	if o.Model != "" {
		return o.Model, nil
	}
	return e.Cfg.String("HIVE_"+strings.ToUpper(eng.Name())+"_MODEL", ""), nil
}

// effortOf is the reasoning effort a claude drone runs at, "" for none: HIVE_EFFORT, and for a
// resumed drone the one it was started with. Drones of other engines have none.
func (e *Env) effortOf(eng engine.Engine, o Options, old *drone.Meta) (string, error) {
	if eng.Name() != engine.Default {
		return "", nil
	}
	what, v := "HIVE_EFFORT", e.Cfg.String("HIVE_EFFORT", "")
	if o.Resume && old != nil && old.Get("effort") != "" {
		what, v = "the effort in "+drone.MetaPath(e.Front.Front, o.Name), old.Get("effort")
	}
	return v, claude.CheckEffort(what, v)
}

// Spawn starts a drone, or resumes one (Resume), and prints the spawn lines:
//
//	spawn: <name>  ws=<ws>[ tab=<tab>] pane=<pane> model=<m> account=<acc> cwd=<cwd>
//	sid=<session id>
func (e *Env) Spawn(ctx context.Context, o Options) error {
	name := o.Name
	if !drone.ValidName(name) {
		return Die("name '%s' rejected: herdr requires [a-z][a-z0-9_-]{0,31}", name)
	}
	if err := e.NameFreeElsewhere(name); err != nil {
		return err
	}
	if fi, err := os.Stat(o.Cwd); err != nil || !fi.IsDir() {
		return Die("cwd does not exist: %s", o.Cwd)
	}
	// Recorded absolute: revive resolves it from wherever it runs, and a relative "repo" would
	// resume the drone in another checkout of that name.
	if abs, err := filepath.Abs(o.Cwd); err == nil {
		o.Cwd = abs
	}
	if err := e.CheckLayout(); err != nil {
		return err
	}
	f, m := e.Front.Front, e.machine()
	old, oldErr := drone.Load(f, name)
	if oldErr != nil {
		old = nil
	}
	if drone.Reserved(name) && !fileExists(drone.MetaPath(f, name)) {
		return Die("name '%s' rejected: coord, all and lock are the swarm's own addresses", name)
	}
	var eng engine.Engine
	var err error
	if o.Resume && old != nil {
		eng, err = engine.ForMeta(old)
	} else {
		en := o.Engine
		if en == "" {
			en = e.EngineName()
		}
		eng, err = engine.Get(en)
	}
	if err != nil {
		return Die("spawn: %s — nothing started", err)
	}
	model, err := e.modelOf(eng, o, old)
	if err != nil {
		return err
	}
	effort, err := e.effortOf(eng, o, old)
	if err != nil {
		return Die("spawn: %s — nothing started", err)
	}
	resume, sid := o.Resume, ""
	if resume && old != nil {
		sid = old.Get("session_id")
	}
	if sid == "" {
		resume = false
		if sid, err = eng.NewSessionID(); err != nil {
			return Die("spawn: cannot make a session id: %s", err)
		}
	}
	// What the drone will be started from is checked before anything is written or opened: its
	// engine, model and session id, and the engine's binary.
	probe := drone.NewMeta()
	probe.Set("name", name, "session_id", sid)
	if o.Resume && old != nil {
		// The session is looked up in the account it ran on.
		probe.Set("account", old.Get("account"))
	}
	if eng.Name() != engine.Default {
		probe.Set("engine", eng.Name(), "model", model)
	}
	if err := eng.ValidateMeta(probe); err != nil {
		return Die("spawn: %s — nothing started", err)
	}
	if err := eng.Check(ctx); err != nil {
		return Die("spawn: %s — nothing started", err)
	}
	if err := e.launchCheck(ctx, eng, name, o.Cwd, model); err != nil {
		return Die("spawn: %s — nothing started", err)
	}

	account, picked := o.Account, false
	accDir := ""
	acc := e.Accounts
	withAccounts := eng.Caps().Accounts
	homes, ownHomes := eng.(engine.AccountHomes)
	if ownHomes && withAccounts {
		// The engine's accounts are directories of its own: the one named is used as it is.
		// HIVE_ACCOUNT names a Claude Code account and does not apply.
		switch {
		case o.Resume && !o.AccountGiven && old != nil:
			account = old.Get("account")
		case !o.AccountGiven:
			account = e.Cfg.String("HIVE_"+strings.ToUpper(eng.Name())+"_ACCOUNT", "")
		}
		// accounts.conf can list accounts of this engine too: then a new drone nobody named an
		// account for lands on the one with room, and a named one listed there is checked for room.
		// Without such lines the engine's default account is used, as before.
		var conf *accounts.Conf
		if acc.Exists() {
			conf, _ = accounts.LoadConf(acc.Conf, acc.Example)
		}
		if conf != nil && !o.Resume {
			listed := conf.HasEngine(eng.Name())
			switch {
			case account == "" && listed:
				n, why, err := acc.PickFor(eng.Name(), "", "")
				if err != nil {
					if _, print := accounts.ExitCode(err); print {
						fmt.Fprintf(e.Err, "hive: %s\n", err)
					}
					return Die("spawn: no %s account for %s — nothing started", eng.Name(), name)
				}
				account, picked = n, true
				fmt.Fprintf(e.Out, "spawn: account %s — %s\n", account, why)
			case account != "" && !o.Force:
				// Only an account listed for this engine has measurements to check: a name listed for
				// Claude Code is the engine's own account of that name (~/.codex-<name>), as before.
				if a, ok := conf.Find(accounts.Label(normal(account))); ok && a.Engine == eng.Name() {
					if err := acc.RefreshFor(false, eng.Name()); err != nil {
						fmt.Fprintln(e.Err, "hive: accounts: checking on the measurements already stored")
					}
					if ok, why, err := acc.RoomFor(eng.Name(), a.Name); err == nil && !ok {
						return Die("spawn: account %s has no room (%s) — nothing started. The reset is in 'hive accounts'; pass --force to start it anyway",
							a.Name, why)
					}
				}
			}
		}
		account = normal(account)
		if accDir, err = homes.AccountDir(m.Home, account); err != nil {
			return Die("spawn: %s — nothing started", err)
		}
		if err := homes.CheckAccount(ctx, account, accDir); err != nil {
			return Die("spawn: %s — nothing started", err)
		}
		withAccounts = false // nothing of accounts.conf applies below
	}
	if !withAccounts && !ownHomes {
		if normal(account) != "" {
			fmt.Fprintf(e.Err, "spawn: account %s ignored — %s drones run without hive accounts\n", account, eng.Name())
		}
		account = ""
	}
	switch {
	case !withAccounts:
		// Nothing to pick: the engine keeps its credentials itself, or names its own account.
	case o.Resume && !o.AccountGiven && fileExists(drone.MetaPath(f, name)):
		// A resumed session stays on the account it ran on unless moved explicitly: HIVE_ACCOUNT is
		// the default for NEW drones and must not quietly carry an existing one elsewhere.
		if oldErr == nil {
			account = old.Get("account")
		} else {
			account = ""
		}
	case !o.AccountGiven && acc.Auto():
		// Nobody named an account for this new drone: it lands on the one with room.
		n, why, err := acc.Pick("", "")
		if err != nil {
			if _, print := accounts.ExitCode(err); print {
				fmt.Fprintf(e.Err, "hive: %s\n", err)
			}
			return Die("spawn: no account for %s — nothing started", name)
		}
		account, picked = n, true
		fmt.Fprintf(e.Out, "spawn: account %s — %s\n", account, why)
	}
	// A named account is checked too: a drone started on a full account takes its brief and then
	// sits on the usage-limit screen until the reset, looking alive. Only a new drone is checked.
	// A broken accounts.conf cannot say anything about room; the named account wins then.
	if withAccounts && !o.Resume && !picked && !o.Force && acc.Exists() {
		if _, err := accounts.LoadConf(acc.Conf, acc.Example); err == nil {
			if err := acc.RefreshFor(false, accounts.EngineClaude); err != nil {
				fmt.Fprintln(e.Err, "hive: accounts: checking on the measurements already stored")
			}
			ok, why, err := acc.Room(accounts.Label(normal(account)))
			if err == nil && !ok {
				return Die("spawn: account %s has no room (%s) — nothing started. The reset is in 'hive accounts'; pass --force to start it anyway",
					accounts.Label(normal(account)), why)
			}
		}
	}
	if withAccounts {
		if accDir, err = accounts.AccountDir(m.Home, account); err != nil {
			return Die("%s", err)
		}
	}
	account = normal(account)

	// What this spawn creates is undone when it fails: the drone's directory and temp directory
	// when they are new, and the files a new drone's engine staged. A resumed drone keeps what it had.
	dir := f.DroneDir(name)
	dirExisted, newTmp, prepared := isDir(dir), false, false
	var tmp string
	undo := func() {
		if prepared && old == nil {
			cm := drone.NewMeta()
			cm.Set("name", name, "account", account)
			if eng.Name() != engine.Default {
				cm.Set("engine", eng.Name())
			}
			e.cleanup(ctx, name, cm)
		}
		if newTmp {
			m.RemovePath(tmp)
		}
		if !dirExisted {
			m.RemoveAll(f.Drones, name)
		}
	}
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return Die("cannot create %s", dir)
	}
	// Until meta.json names the pane the directory looks like a dead drone's: the marker keeps
	// clean and prune off it while the agent starts.
	defer drone.MarkSpawning(f, name)()
	drone.ClearVerdicts(f, name, true)

	coord := e.coordinator(ctx, o.KeepCoord)

	tmp, ok := drone.Tmp(m, f, name)
	if ok {
		newTmp = !isDir(tmp)
		if os.MkdirAll(tmp, 0o700) != nil || os.Chmod(tmp, 0o700) != nil {
			undo()
			return Die("spawn: cannot create the temp directory %s", tmp)
		}
	} else {
		if err := os.MkdirAll(m.Tmp, 0o777); err != nil {
			undo()
			return Die("spawn: cannot create a temp directory in %s", m.Tmp)
		}
		if tmp, err = tmpfile.Dir(m.Tmp, name+"."); err != nil {
			undo()
			return Die("spawn: cannot create a temp directory in %s", m.Tmp)
		}
		newTmp = true
	}

	extra, _ := brief.Slot(m.Dir, brief.SlotSystemPrompt)
	if more := e.pluginText(ctx, hiveplugin.SlotSystemPrompt, name); len(more) > 0 {
		extra = strings.TrimPrefix(extra+"\n\n"+strings.Join(more, "\n\n"), "\n\n")
	}
	tools := e.droneTools(ctx, name)
	spec := engine.LaunchSpec{
		Drone: name, Front: f.Label(), HiveDir: m.Dir, DroneDir: dir, Cwd: o.Cwd, SessionID: sid,
		Resume: resume, Model: model, Effort: effort, Account: account, AccountDir: accDir,
		SystemPrompt: brief.DroneProtocol(name, dir, f.Name, extra), TmpDir: tmp,
		Home: m.Home, SkillDir: e.SkillDir, CoordPane: coord, DisallowedTools: tools,
		HiveBin: hiveBin(), Conf: e.Cfg.Get,
	}
	// The launch was checked before anything was written (launchCheck); it is built only now,
	// since it may name what Prepare stages.
	prepared = true
	if err := eng.Prepare(ctx, spec); err != nil {
		undo()
		return Die("%s", err)
	}
	if w, ok := eng.(engine.Warner); ok {
		for _, msg := range w.Warnings(spec) {
			fmt.Fprintf(e.Err, "spawn: %s\n", msg)
		}
	}
	launch, err := eng.Launch(spec)
	if err != nil {
		undo()
		return Die("%s", err)
	}
	// Whatever the engine, the pane says it hosts a drone: tools that are not hive (the owner's
	// CLAUDE.md, shell prompts) tell a drone from a coordinator by HERDR_HIVE_ROLE.
	if launch.Env == nil {
		launch.Env = map[string]string{}
	}
	launch.Env["HERDR_HIVE_ROLE"] = "drone"
	opts := herdr.CreateOpts{Label: name, Cwd: o.Cwd, Env: launch.EnvList()}

	var ws, tab, pane string
	if home := e.home(ctx); home != "" {
		c, err := e.Herdr.TabCreate(ctx, home, opts)
		if err == nil {
			ws, tab, pane = home, c.TabID, c.PaneID
		} else {
			// The coordinator's workspace went away since it was looked up.
			fmt.Fprintf(e.Err, "spawn: no tab in workspace %s (gone?) — %s gets a workspace of its own\n", home, name)
		}
	}
	if pane == "" {
		c, err := e.Herdr.WorkspaceCreate(ctx, opts)
		if err != nil {
			undo()
			return Die("failed to create workspace")
		}
		ws, pane = c.WorkspaceID, c.PaneID
	}

	// agent start targets the existing pane and waits for readiness itself. On a startup dialog
	// it returns agent_not_ready, but the agent name stays live: the bootstrap below answers it.
	// A fresh pane's shell may still be initialising (agent_pane_busy): retried.
	ready := false
	var startErr error
	for range 10 {
		startErr = e.Herdr.AgentStart(ctx, name, eng.HerdrKind(), pane, 60*time.Second, launch.Argv)
		if startErr == nil {
			ready = true
			break
		}
		if !herdr.HasCode(startErr, "agent_pane_busy") {
			break
		}
		e.sleep(e.retrySleep())
	}
	// Only what this spawn opened: a tab's workspace is the coordinator's.
	closeOwn := func() {
		if tab != "" {
			e.Herdr.TabClose(ctx, tab)
		} else {
			e.Herdr.WorkspaceClose(ctx, ws)
		}
	}
	if !ready && !herdr.HasCode(startErr, "agent_not_ready") {
		closeOwn()
		undo()
		return Die("failed to start the agent: %s", output(startErr))
	}

	// The account is recorded because revive must resume on it. What the drone owns: a tab in a
	// shared workspace, or a workspace of its own; a drone in a tab never carries workspace_id.
	meta := drone.NewMeta()
	meta.Set("name", name, "pane_id", pane, "session_id", sid, "cwd", o.Cwd, "account", account, "tmp", tmp)
	if eng.Name() != engine.Default {
		// Absent means claude: a claude drone's meta stays what the bash hive wrote.
		meta.Set("engine", eng.Name())
		if model != "" {
			meta.Set("model", model)
		}
	}
	if effort != "" {
		meta.Set("effort", effort)
	}
	if tab != "" {
		meta.Set("tab_id", tab, "home_workspace_id", ws)
	} else {
		meta.Set("workspace_id", ws)
	}
	if o.Resume && old != nil {
		// What else the drone carried (its engine, its context limit, a plugin's keys) stays;
		// where it lived and the adopted mark are this spawn's to say.
		for _, k := range old.Keys() {
			if !meta.Has(k) && !ownKeys[k] {
				meta.CopyKey(old, k)
			}
		}
	}
	if err := drone.WriteMeta(f, name, meta); err != nil {
		// An agent nobody recorded would run on untracked: it goes with the rest.
		closeOwn()
		undo()
		return Die("cannot write %s", drone.MetaPath(f, name))
	}

	ready, compacted := e.bootstrap(ctx, eng, name, pane, ready)
	e.sleep(2 * time.Second) // let SessionStart hooks finish and release the prompt
	if !ready {
		fmt.Fprintf(e.Err, "warning: %s did not confirm readiness — check: hive peek %s\n", name, name)
	}
	if compacted {
		fmt.Fprintf(e.Err, `warning: %s had a long session and resumed FROM A SUMMARY (compaction can take ~2 min).
Compaction drops detail. Before tasking it: wait until its status is no longer 'working', then
restate what binds in one 'hive say' — state on disk, scope, boundaries. Do not assume it remembers.
`, name)
	}
	tabPart := ""
	if tab != "" {
		tabPart = " tab=" + tab
	}
	// An engine without hive accounts shows its name there, as hive status does.
	accLabel := accounts.Label(account)
	if !withAccounts {
		accLabel = eng.Name()
	}
	fmt.Fprintf(e.Out, "spawn: %s  ws=%s%s pane=%s model=%s account=%s cwd=%s\n", name, ws, tabPart, pane, model, accLabel, o.Cwd)
	fmt.Fprintf(e.Out, "sid=%s\n", sid)
	e.emit(ctx, DroneEvent(hiveplugin.EventDroneSpawned, f, name, map[string]any{
		"resumed": resume, "engine": eng.Name(), "cwd": o.Cwd, "account": accounts.Label(account)}))
	return nil
}

// ownKeys are the keys a spawn decides; a resume does not carry them over from the old meta.
var ownKeys = map[string]bool{"tab_id": true, "home_workspace_id": true, "workspace_id": true, "adopted": true}

// hiveBin is the absolute path of the running hive, "" when the system cannot tell.
func hiveBin() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

func normal(account string) string {
	if account == "default" {
		return ""
	}
	return account
}

func (e *Env) retrySleep() time.Duration {
	v := e.Cfg.String("HIVE_SPAWN_RETRY_SLEEP", "2")
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || f < 0 {
		f = 2
	}
	return time.Duration(f * float64(time.Second))
}

// coordinator decides the HIVE_COORD_PANE of a new drone, registering the calling pane as the
// front's coordinator when that is what the spawn means. Spawning from a local pane makes that
// pane the coordinator: a stale remote marker would divert the fleet's mail to another machine.
// Over ssh there is no calling pane, and a remote registration survives. Nobody is registered by a
// move (keep), by a drone that spawns, by a session coord-start pinned to another front, by a pane
// that coordinates another front (its coordinator hands a drone over), nor by a spawn into a named
// front from a pane that coordinates nothing while that front's coordinator lives elsewhere.
func (e *Env) coordinator(ctx context.Context, keep bool) string {
	f, m := e.Front.Front, e.machine()
	coord, err := e.Herdr.PaneCurrent(ctx)
	if err != nil {
		coord = ""
	}
	owner, owned := m.FrontOfPane(coord)
	current := mail.CoordPane(f)
	if d, _ := e.Cfg.Env("HIVE_DRONE"); d != "" {
		keep = true
	}
	if e.Front.PinnedElsewhere() {
		keep = true
	}
	if owned && paths.Label(owner) != f.Label() {
		keep = true
	}
	if e.Front.Named && !owned && current != "" && herdr.Status(ctx, e.Herdr, current) != "dead" {
		keep = true
	}
	if keep {
		return current
	}
	if coord != "" {
		mail.RegisterCoord(m, f, coord, e.Err)
	}
	return coord
}

// home is the workspace a new drone opens a tab in: its coordinator's, "" when it gets a
// workspace of its own (HIVE_DRONE_LAYOUT=workspace, a remote or no coordinator, a pane herdr
// cannot find).
func (e *Env) home(ctx context.Context) string {
	f := e.Front.Front
	if e.layout() != "tab" || mail.CoordRemote(f) != "" {
		return ""
	}
	pane := mail.CoordPane(f)
	if pane == "" {
		return ""
	}
	p, err := e.Herdr.PaneGet(ctx, pane)
	if err != nil {
		return ""
	}
	return p.WorkspaceID
}

// DialogOf reads the drone's visible screen and classifies the dialog on it; None when the screen
// cannot be read.
func (e *Env) DialogOf(ctx context.Context, eng engine.Engine, pane string) engine.Dialog {
	screen, err := e.Herdr.PaneRead(ctx, pane, herdr.ReadOpts{Lines: 30})
	if err != nil {
		return engine.Dialog{Kind: engine.None}
	}
	return eng.Dialog(screen)
}

// Answer gives the answer of an answerable dialog: its text into the pane, then its keys to the
// agent, with the pauses Claude Code needs between them.
func (e *Env) Answer(ctx context.Context, name, pane string, d engine.Dialog) error {
	if d.Text != "" {
		e.Herdr.PaneSendText(ctx, pane, d.Text)
		e.sleep(time.Second)
	}
	for i, k := range d.Keys {
		if i > 0 {
			e.sleep(300 * time.Millisecond)
		}
		if err := e.Herdr.AgentSendKeys(ctx, name, k); err != nil {
			return err
		}
	}
	return nil
}

// bootstrap answers the startup dialogs: trust (despite --dangerously-skip-permissions, for a new
// cwd), the bypass consent on a machine's first use, and the resume dialog of a long session
// revived. herdr reports them all as blocked. A permission dialog is never answered.
func (e *Env) bootstrap(ctx context.Context, eng engine.Engine, name, pane string, ready bool) (bool, bool) {
	compacted := false
	for range 12 {
		// A ready agent can still sit on the resume dialog when herdr classifies it as idle.
		d := e.DialogOf(ctx, eng, pane)
		if ready && d.Kind != engine.Resume {
			break
		}
		switch d.Kind {
		case engine.Trust:
			e.Answer(ctx, name, pane, d)
			e.sleep(2 * time.Second)
		case engine.Consent:
			e.Answer(ctx, name, pane, d)
			e.sleep(2 * time.Second)
		case engine.Resume:
			// The summary is preselected and far cheaper; compaction drops detail, hence the warning.
			e.Answer(ctx, name, pane, d)
			compacted = true
			e.sleep(3 * time.Second)
		}
		if e.Herdr.AgentWait(ctx, name, []string{"idle", "done"}, 5*time.Second) == nil {
			ready = true
		}
	}
	return ready, compacted
}

// output is herdr's output of a failed call as $(… 2>&1) captured it.
func output(err error) string {
	var he *herdr.Error
	if errors.As(err, &he) {
		if s := strings.TrimRight(he.Output, "\n"); s != "" {
			return s
		}
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// droneTools are the tools drone name is to lose: HIVE_DRONE_DISALLOWED_TOOLS and what the plugins
// add to it.
func (e *Env) droneTools(ctx context.Context, name string) []string {
	tools := e.DisallowedTools()
	for _, t := range e.pluginTools(ctx, name) {
		if !slices.Contains(tools, t) {
			tools = append(tools, t)
		}
	}
	return tools
}

// launchCheck runs the engine's own launch checks for drone name (its model, the tools it is to
// lose) and checks its working directory, starting nothing. Spawn runs it before it writes or
// opens anything; revive and move run it before they close the living drone, which a launch
// refused afterwards would leave closed.
func (e *Env) launchCheck(ctx context.Context, eng engine.Engine, name, cwd, model string) error {
	if fi, err := os.Stat(cwd); err != nil || !fi.IsDir() {
		return fmt.Errorf("cwd does not exist: %s", cwd)
	}
	m := e.machine()
	_, err := eng.Launch(engine.LaunchSpec{Drone: name, Front: e.Front.Label(), HiveDir: m.Dir,
		DroneDir: e.Front.DroneDir(name), Cwd: cwd, Model: model, Home: m.Home, SkillDir: e.SkillDir,
		DisallowedTools: e.droneTools(ctx, name), HiveBin: hiveBin(), Conf: e.Cfg.Get})
	return err
}
