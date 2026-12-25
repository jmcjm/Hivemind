package hive

import (
	"fmt"
	"slices"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Rename gives drone old the name name, in its front.
func (e *Env) Rename(old, name string, force bool) error {
	f, ok := e.droneFront(old)
	if !ok || reservedName(old) {
		return Die("rename: no drone %s — nothing changed", old)
	}
	if err := e.nameFree(name, ""); err != nil {
		return Die("rename: %v — nothing changed", err)
	}
	return e.relocate(relocation{cmd: "rename", from: f, to: f, old: old, name: name, force: force,
		event: hiveplugin.EventDroneRenamed, data: map[string]any{"old": old, "new": name},
		subject: "your name is " + name + " now",
		body:    "You were drone '" + old + "'. Letters to the old name still reach you. Sign with the new one, for the gate too."})
}

// nameFree says why a drone cannot get name: it is not a drone's name, or somebody has it. The terminal at
// address except may have it.
func (e *Env) nameFree(name, except string) error {
	if why := nameProblem(name); why != "" {
		return fmt.Errorf("invalid drone name %q: %s", name, why)
	}
	if f, ok := e.droneFront(name); ok {
		return fmt.Errorf("there is a drone %s in front %s", name, f.Label())
	}
	for _, fn := range e.Machine.FrontNames() {
		if p := e.Machine.Front(fn).DroneDir(name); isDir(p) {
			return fmt.Errorf("%s is there already", p)
		}
	}
	if dir, ok := e.classicDrone(name); ok {
		return fmt.Errorf("drone name %s is taken by the classic hive (%s)", name, dir)
	}
	ctx, cancel := e.ctx()
	defer cancel()
	t, err := e.Core.Get(ctx, name)
	switch {
	case core.NotFound(err):
	case err != nil:
		return fmt.Errorf("cannot tell whether a terminal is called %s: %v", name, err)
	case t.Live() && t.Address != except:
		return fmt.Errorf("terminal %s is called %s", t.Address, name)
	}
	return nil
}

// formerly is the drone that was called name before a rename.
func (e *Env) formerly(name string) (paths.Front, string, bool) {
	for _, fn := range e.Machine.FrontNames() {
		there := *e
		there.Front = e.Machine.Front(fn)
		for _, n := range there.droneNames() {
			if d, _ := there.drone(n); d != nil && slices.Contains(d.Former, name) {
				return there.Front, n, true
			}
		}
	}
	return paths.Front{}, "", false
}
