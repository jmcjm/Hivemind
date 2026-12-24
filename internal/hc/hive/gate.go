package hive

import (
	"os"

	"github.com/jmcjm/Hivemind/internal/gate"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// Gate is the machine's gate: one queue for the drones of every front, of coordinators on other machines,
// and of a classic hive still in use (HIVE_GATE_CAPACITY, a setting of the machine).
func (e *Env) Gate() *gate.Gate {
	cp, _ := e.SharedCfg.Get("HIVE_GATE_CAPACITY")
	os.MkdirAll(e.Shared.Dir, 0o777) // the lock is a file in it; never makes the classic directory again
	return &gate.Gate{Machine: e.Shared, Who: e.gateWho(), Capacity: cp, Out: e.Out, Err: e.Err, Now: e.Now, Prog: "hc-hive",
		Locate: func() paths.Machine { return gatePaths(e.Shared, e.Classic.Dir) }}
}

// gateWho is the caller as the gate log names it: the drone, else the coordinator as hc-coord,
// so it never releases the window of today's coordinator, logged as coord.
func (e *Env) gateWho() string {
	if d := e.Getenv("HIVE_DRONE"); d != "" {
		return d
	}
	if e.Front.Name != "" {
		return e.Front.Name + ":hc-coord"
	}
	return "hc-coord"
}
