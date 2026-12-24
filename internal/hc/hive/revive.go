package hive

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// ReviveOptions are revive's flags.
type ReviveOptions struct {
	// Account moves the drone to another Claude account ("" keeps it, unless accounts.conf finds
	// no room on its own).
	Account string
	// Force revives on a named account without room.
	Force bool
	// stay keeps the drone on its account with no look at accounts.conf: the ear's revive of a
	// Claude that died alone must not wait for a usage refresh.
	stay bool
	// of is the terminal whose end the revive is for: one that has another by now is left alone.
	of string
}

// errReplaced is a revive for a terminal that another start replaces, or did.
var errReplaced = errors.New("it is being started anew already")

// Revive brings drone name back in its conversation (--resume of its session) in a new terminal
// under the coordinator: a drone whose terminal ended (hc kill, an exit), one whose Claude died
// alone and left a plain shell, or one that should go on on another account. A drone whose
// Claude works, or has not reported a state yet, is refused: its turn would be lost. Every
// refusal comes before anything is ended.
func (e *Env) Revive(name string, o ReviveOptions) error {
	if reservedName(name) {
		return Die("revive: invalid drone name %q", name)
	}
	if d, err := e.drone(name); err != nil || d == nil {
		return Die("revive: no drone %s in front %s", name, e.Front.Label())
	}
	coord, _, err := e.liveCoord()
	if err != nil {
		return err
	}
	if d, _ := e.drone(name); d.remote() {
		ctx, cancel := e.ctx()
		e.followMachines(ctx, new(sync.Mutex))
		cancel()
	}
	unlock, ok, err := lock.TryFlock(filepath.Join(e.Front.DroneDir(name), ".task.lock"))
	if err != nil {
		return Die("revive: cannot lock %s: %v", name, err)
	}
	if !ok && o.of != "" {
		return errReplaced
	}
	if !ok {
		return Die("revive: a task or revive for drone %s is under way right now — retry", name)
	}
	defer unlock()
	d, err := e.drone(name)
	if err != nil || d == nil {
		return Die("revive: cannot read the meta of %s: %v", name, err)
	}
	if o.of != "" && d.Terminal != o.of {
		return errReplaced
	}
	if d.remote() {
		return e.reviveRemote(d, coord, o)
	}
	if d.SessionID == "" && !d.waitsForBrief() || len(d.Argv) == 0 {
		return Die("revive: %s has no recorded session — hc-hive task %s <brief> starts it afresh", name, name)
	}
	ctx, cancel := e.ctx()
	defer cancel()
	var old core.Terminal
	live := false
	if d.CoreID == coord.CoreID {
		if t, err := e.Core.Get(ctx, d.Terminal); err == nil && t.Labels[LabelDrone] == name {
			old, live = t, t.Live()
		}
	}
	if live {
		if err := d.revivable(old); err != nil {
			return err
		}
	}

	eng, err := engineNamed(d.Engine)
	if err != nil {
		return err
	}
	l, err := eng.revive(e, d, o)
	if err != nil {
		return err
	}

	if live {
		e.markEnded(name, old.Address)
		if _, err := e.Core.Kill(ctx, old.Address); err != nil {
			return Die("revive: cannot end %s's terminal %s: %v", name, old.Address, err)
		}
	}
	if err := e.startDrone(d, coord, l); err != nil {
		return Die("revive: %v", err)
	}
	if err := e.agentNamed(name).write(d); err != nil {
		return Die("revive: cannot record drone %s: %v", name, err)
	}
	how := "in its conversation"
	if d.waitsForBrief() {
		how = "with its brief, which " + titleOf(d) + " had not confirmed"
	}
	fmt.Fprintf(e.Out, "revive: drone %s back in %s, %s (session %s, %s)\n", name, d.Terminal, how, d.SessionID, l.where)
	e.emit(hiveplugin.EventDroneSpawned, name, map[string]any{"resumed": true, "engine": d.engineName(), "cwd": d.Cwd, "account": d.Account})
	return nil
}

// revivable refuses drone d, live in t, while its agent works or is not up yet. As task: a drone just
// started reports no state until its agent is up.
func (d *Session) revivable(t core.Terminal) error {
	switch {
	case !agentIn(t):
		return nil
	case t.Status == nil || t.Status.State == "":
		return Die("revive: drone %s has not reported a state yet (just started?) — a revive now would end it before its brief ran. Wait for it, or hc kill %s first", d.Name, d.hcName())
	case t.Status.State == "working":
		return Die("revive: drone %s is working — a revive now would lose its turn. Wait for it, or hc kill %s first", d.Name, d.hcName())
	}
	return nil
}

// revive resumes the session with --resume on its account, or on the one o names or accounts.conf
// picks; every refusal comes before anything is ended.
func (claudeEngine) revive(e *Env, d *Session, o ReviveOptions) (launch, error) {
	name := d.Name
	acc := e.accountsEngine()
	was := accounts.Label(normalAccount(d.Account))
	label := was
	switch {
	case o.stay:
	case o.Account != "":
		label = accounts.Label(normalAccount(o.Account))
		if !o.Force && acc.Exists() {
			if _, err := accounts.LoadConf(acc.Conf, acc.Example); err == nil {
				if err := acc.RefreshFor(false, accounts.EngineClaude); err != nil {
					fmt.Fprintln(e.Err, "hc-hive: accounts: checking on the measurements already stored")
				}
				if ok, why, err := acc.Room(label); err == nil && !ok {
					return launch{}, Die("revive: account %s has no room (%s) — nothing changed. Pass --force to revive there anyway", label, why)
				}
			}
		}
	case acc.Auto() && e.SharedCfg.String("HIVE_ACCOUNT", "") == "":
		n, why, err := acc.Pick(d.SessionID, was)
		if err != nil {
			if _, print := accounts.ExitCode(err); print {
				fmt.Fprintf(e.Err, "hc-hive: %s\n", err)
			}
			return launch{}, Die("revive: no account for %s — nothing changed. To bring it back where it ran: hc-hive revive %s --account %s", name, name, was)
		}
		if label = n; n != was {
			fmt.Fprintf(e.Out, "revive: %s moves %s -> %s — %s\n", name, was, n, why)
		}
	}
	accDir, err := accounts.AccountDir(e.Machine.Home, normalAccount(label))
	if err != nil {
		return launch{}, Die("revive: %v — nothing changed", err)
	}
	if err := e.bypassAccepted(label, accDir, d.Cwd); err != nil {
		return launch{}, Die("revive: %v — nothing changed", err)
	}
	// A session resumes only where its transcript is: another account must share projects/.
	seen := acc.SeesSession(accDir, d.SessionID)
	if label != was && !seen {
		return launch{}, Die("revive: account %s does not see session %s of %s (projects/ not shared with account %s?) — nothing changed", label, d.SessionID, name, was)
	}
	if _, err := e.writeSettings(RoleDrone); err != nil {
		return launch{}, Die("revive: cannot write the drones' settings: %v", err)
	}
	command := e.withoutTools(offAccount(d.Argv))
	recorded := onAccount(command, accDir)
	// No transcript: the first prompt never arrived, so it goes again.
	argv := onAccount(ResumeArgv(command, d.SessionID, d.Prompt, seen), accDir)
	accounts.EnsureTrusted(e.Machine.Home, accDir, d.Cwd)
	d.Argv, d.Account = recorded, label
	return launch{argv: argv, env: claudeEnv(accDir), labels: map[string]string{LabelSession: d.SessionID}, where: "account " + label}, nil
}
