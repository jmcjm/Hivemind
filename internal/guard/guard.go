// Package guard holds the checks a session's hooks run on itself: the context guards of the coordinator
// and the drones, and the deny list of codex drones. A guard that fails, or panics,
// lets the session go on.
package guard

import (
	"io"
	"os"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// Env is what a guard's hook runs with.
type Env struct {
	Cfg *config.Config
	// Context reads a coordinator's transcript: its size, and the size to warn at when no setting names
	// one (0: the usual one). nil reads Claude Code's.
	Context func(transcript string) (tokens, warn int64, ok bool)

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

func (e *Env) env(key string) string {
	v, _ := e.Cfg.Env(key)
	return v
}

// decision is the answer of a Stop hook that keeps the turn going with reason.
func decision(reason string) string {
	v := pyjson.NewObject()
	v.Set("decision", pyjson.NewString("block"))
	v.Set("reason", pyjson.NewString(reason))
	return string(pyjson.PythonLine(v, false))
}

func regular(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
