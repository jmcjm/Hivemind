package hive

import (
	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// What a Tab offers. Everything is read from the files: the core is never asked, nothing is
// validated and nothing is created, so a Tab is instant and works with the core down.

// CompleteFront points e at the front the command line being completed acts on: --front when it
// is on the line, else HIVE_FRONT, else the default front. A front that does not exist has no
// drones.
func (e *Env) CompleteFront(flag string, flagSet bool) {
	name := flag
	if !flagSet {
		name = e.Getenv("HIVE_FRONT")
	}
	e.Front = e.Machine.Front(paths.Normalize(name))
}

// DroneNames are the drones of the front, sorted.
func (e *Env) DroneNames() []string { return e.droneNames() }

// FrontNames are the fronts, "default" first.
func (e *Env) FrontNames() []string { return e.Machine.FrontNames() }

// SendTargets are the addresses send takes: coord, all, the front's drones, and <front>:coord
// of every other front.
func (e *Env) SendTargets() []string {
	out := append([]string{"coord", "all"}, e.droneNames()...)
	for _, f := range e.Machine.FrontNames() {
		if e.Machine.Front(paths.Normalize(f)).Dir != e.Front.Dir {
			out = append(out, f+":coord")
		}
	}
	return out
}

// AccountNames are the accounts --account takes: the ones of today's hive, on the shared files.
func (e *Env) AccountNames() []string { return accounts.Names(e.Shared) }
