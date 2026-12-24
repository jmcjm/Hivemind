package hive

import (
	"github.com/jmcjm/Hivemind/internal/gate"
)

// Gate is today's hive's machine gate on the shared files, so a window held by a drone of either
// hive counts against one capacity (HIVE_GATE_CAPACITY, read from the shared hive.conf).
func (e *Env) Gate() *gate.Gate {
	cp, _ := e.SharedCfg.Get("HIVE_GATE_CAPACITY")
	return &gate.Gate{Machine: e.Shared, Who: e.gateWho(), Capacity: cp, Out: e.Out, Err: e.Err, Now: e.Now, Prog: "hc-hive"}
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
