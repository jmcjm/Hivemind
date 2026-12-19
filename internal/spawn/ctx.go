package spawn

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// The drone's context guard (its Stop hook) holds a drone whose context grew past a soft limit:
// the drone stops with a handoff report (STATUS: BLOCKED) and its letter names the limit. The
// guard's state is F/drones/<name>/.ctx-guard, a JSON object: tokens (the context at the last turn
// end), limit, warned_at, pending, held.

func readGuard(p string) *pyjson.Value {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	v, err := pyjson.Decode(data)
	if err != nil || v.Kind != pyjson.Object {
		return nil
	}
	return v
}

// pyOr is Python's `st.get(key) or '-'`.
func pyOr(st *pyjson.Value, key string) string {
	if st == nil {
		return "-"
	}
	v, ok := st.Get(key)
	if !ok || !v.Truthy() {
		return "-"
	}
	return v.PyStr()
}

// kilo is bash's $(( n / 1000 )) followed by k; a value that is no whole number stays as it is.
func kilo(n string) string {
	if i, ok := new(big.Int).SetString(n, 10); ok {
		return new(big.Int).Quo(i, big.NewInt(1000)).String() + "k"
	}
	return n
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Ctx shows the drone's context and its limit (allow=false), or lets a drone the guard held go on
// with a new limit: limit given ("800k", "off"), or the last measured context plus 200k rounded
// up to 100k. A drone the guard held has its handoff report archived and is told to continue;
// for any other only the limit changes.
func (e *Env) Ctx(ctx context.Context, name string, allow bool, value string) error {
	f := e.Front.Front
	dir := f.DroneDir(name)
	mp := drone.MetaPath(f, name)
	if !fileExists(mp) {
		return e.UnknownDrone(name)
	}
	meta, _ := drone.Load(f, name)
	gp := filepath.Join(dir, ".ctx-guard")
	st := readGuard(gp)
	limit := ""
	if meta != nil {
		limit = meta.Get("ctx_limit")
	}
	if limit == "" {
		limit = e.Cfg.String("HIVE_DRONE_WARN_TOKENS", "600000")
	}
	tokens, warned := pyOr(st, "tokens"), pyOr(st, "warned_at")
	// An engine that measures its drone's context itself (opencode records each turn end in the
	// drone's .context, codex reads its rollout) has the latest figure; the guard's state is
	// written at turn ends only.
	if r, ok := engineOf(meta).(engine.ContextReader); ok && meta != nil {
		if n, err := r.ContextTokens(ctx, meta); err == nil && n > 0 {
			tokens = strconv.Itoa(n)
		}
	}
	if !allow {
		k := "?"
		if tokens != "-" {
			k = "~" + kilo(tokens)
		}
		lk := limit
		if isDigits(limit) {
			lk = kilo(limit)
		}
		w := ""
		if warned != "-" {
			w = ", warned at " + kilo(warned)
		}
		fmt.Fprintf(e.Out, "ctx: %s — context %s at its last turn end, limit %s%s\n", name, k, lk, w)
		return nil
	}
	var nw string
	if value != "" {
		t, ok := brief.CtxTokens(value)
		if !ok {
			return Die("ctx: not a limit: %s (a token count such as 800000 or 800k, or off)", value)
		}
		nw = t
	} else {
		base := int64(0)
		if tokens != "-" {
			base, _ = strconv.ParseInt(tokens, 10, 64)
		}
		if isDigits(limit) {
			if l, err := strconv.ParseInt(limit, 10, 64); err == nil && l > base {
				base = l
			}
		}
		nw = strconv.FormatInt((base+200000+99999)/100000*100000, 10)
	}
	if drone.SetMeta(mp, "ctx_limit", nw) != nil {
		return Die("ctx: cannot write meta.json of %s", name)
	}
	lk := nw
	if nw != "off" {
		lk = kilo(nw)
	}
	// The warning is answered: a letter still pending would call the drone's next report a
	// handoff. Only a drone the guard held has a handoff to archive and a task to go back to.
	held := false
	writeGuard := func() {
		tmp := gp + ".tmp"
		if os.WriteFile(tmp, pyjson.PythonLine(st, true), 0o666) == nil {
			os.Rename(tmp, gp)
		}
	}
	var wasPending, wasHeld *pyjson.Value
	if st != nil {
		w, _ := st.Get("warned_at")
		h, hok := st.Get("held")
		held = w != nil && w.Truthy() && (!hok || h.Truthy())
		wasPending, _ = st.Get("pending")
		wasHeld, _ = st.Get("held")
		st.Set("pending", &pyjson.Value{Kind: pyjson.False})
		st.Set("held", &pyjson.Value{Kind: pyjson.False})
		writeGuard()
	}
	if !held {
		fmt.Fprintf(e.Out, "ctx: %s — limit %s (it was not stopped at its limit: its report stays, nothing sent)\n", name, lk)
		return nil
	}
	msg := "Context limit: the coordinator lets you go on (new limit: " + lk + ")."
	report := filepath.Join(dir, "report.md")
	prev := ""
	if fileExists(report) {
		p := filepath.Join(dir, "report-"+time.Now().Format("20060102-150405")+".md")
		if os.Rename(report, p) == nil {
			prev = p
			msg += " Your handoff report was archived as " + prev + "."
		}
	}
	drone.ClearVerdicts(f, name, false)
	fmt.Fprintf(e.Out, "ctx: %s — limit %s\n", name, lk)
	err := e.Say(ctx, name, []string{msg + " Continue the task from where you stopped and write the final report when it is done."}, nil)
	if err != nil {
		// Nothing reached the drone: it still waits held, with its handoff in place, so that a
		// later ctx allow finds a held drone and tells it to go on.
		if prev != "" && !fileExists(report) {
			os.Rename(prev, report)
		}
		if wasPending != nil {
			st.Set("pending", wasPending)
		}
		if wasHeld != nil {
			st.Set("held", wasHeld)
		} else {
			st.Set("held", &pyjson.Value{Kind: pyjson.True}) // absent read as held
		}
		writeGuard()
		fmt.Fprintf(e.Err, "ctx: %s was not told to go on: it is still held and its report stays — once it can take a prompt: hive ctx %s allow %s\n", name, name, nw)
	}
	return err
}
