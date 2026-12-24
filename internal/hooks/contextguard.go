package hooks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// contextGuard is the coordinator's Stop guard (coord-context-guard), wired in coord-settings.json
// only. The coordinator runs with auto-compaction, and what a summary drops is exactly the running
// state. Once the context passes HIVE_COORD_WARN_TOKENS (330000) this blocks ONE end of turn per
// epoch and asks for the state to be saved. An epoch ends when the context falls back under the
// threshold, after the compaction, and the guard arms again. stop_hook_active is no reason to stay
// silent: it is also set in a turn that swarm mail started.
//
// State: HIVE_DIR/.context-guard, {"<session id>": <tokens warned at>}, shared by every front.
// HIVE_COORD_GUARD_MSG sets the reason ({k}: the context in thousands, {front}: the session's
// front); HIVE_COORD_GUARD_NOTIFY=0 turns the desktop notification off.
func contextGuard(ctx context.Context, e *Env, _ []string) int {
	if e.env("HIVE_DRONE") != "" { // never in a drone, whatever loaded the settings
		return 0
	}
	p := readPayload(e.Stdin)
	if !p.object || p.subagent() {
		return 0
	}
	path, sid := p.or("transcript_path", ""), p.or("session_id", "")
	warn, set := int64(330000), false
	if v, _ := e.Cfg.Get("HIVE_COORD_WARN_TOKENS"); v != "" {
		if n, ok := pyIntText(v); ok {
			warn, set = n, true
		}
	}
	if path == "" || !regular(path) {
		return 0
	}
	var tokens int64
	var ok bool
	if e.Context == nil {
		tokens, ok = lastContext(path)
	} else {
		var own int64
		if tokens, own, ok = e.Context(path); own > 0 && !set {
			warn = own
		}
	}
	if !ok {
		return 0
	}
	state := filepath.Join(e.Cfg.Dir, ".context-guard")
	st := loadObject(state)
	if st == nil { // a state that is JSON but no object: the Python guard died on it
		return 0
	}
	cur, has := st.Get(sid)
	if tokens < warn {
		// Under the threshold: a new epoch (after a compaction, or a fresh session), armed again.
		if has && cur.Truthy() {
			deleteMember(st, sid)
			saveJSON(state, ".context-guard.", st)
		}
		return 0
	}
	if has && cur.Truthy() { // warned in this epoch already
		return 0
	}
	st.Set(sid, number(tokens))
	if !saveJSON(state, ".context-guard.", st) { // it would block every turn end
		return 0
	}
	k := strconv.FormatInt(tokens/1000, 10)
	msg, _ := e.Cfg.Get("HIVE_COORD_GUARD_MSG")
	if msg == "" {
		msg = "Context ~{k}k — auto-compaction is close. Save the coordinator state now (drones in flight, " +
			"what each was told, open questions, decisions pending from the owner) wherever you keep it, " +
			"and only then end the turn."
	}
	front := e.env("HIVE_FRONT")
	if front == "" {
		front = defaultFront
	}
	printDecision(e, strings.ReplaceAll(strings.ReplaceAll(msg, "{k}", k), "{front}", front), false)
	if v, set := e.Cfg.Get("HIVE_COORD_GUARD_NOTIFY"); !set || v != "0" {
		nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(nctx, "notify-send", "-a", "hive", "Coordinator context ~"+k+"k",
			"Auto-compaction is near; the coordinator was asked to save its state.")
		cmd.Run()
	}
	return 0
}

// pyIntText is int(s) in Python for a decimal text: blanks around it, a sign and underscores
// between digits are allowed.
func pyIntText(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "__") || strings.HasPrefix(strings.TrimLeft(s, "+-"), "_") || strings.HasSuffix(s, "_") {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(s, "_", ""), 10, 64)
	return n, err == nil
}

// loadObject reads a JSON state file: an empty object when it is missing or unreadable, nil when
// it holds JSON that is not an object.
func loadObject(path string) *pyjson.Value {
	b, err := os.ReadFile(path)
	if err != nil {
		return pyjson.NewObject()
	}
	v, err := pyjson.Decode(b)
	if err != nil {
		return pyjson.NewObject()
	}
	if v.Kind != pyjson.Object {
		return nil
	}
	return v
}

// saveJSON writes v as Python's json.dump did (one line, ", " and ": ", ASCII), atomically through
// a temporary file with prefix next to path. It reports whether the write succeeded.
func saveJSON(path, prefix string, v *pyjson.Value) bool {
	f, err := tmpfile.Create(filepath.Dir(path), prefix)
	if err != nil {
		return false
	}
	tmp := f.Name()
	_, werr := f.Write(pyjson.PythonLine(v, true))
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp)
		return false
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return false
	}
	return true
}

func deleteMember(v *pyjson.Value, name string) {
	for i, m := range v.Obj {
		if m.Name == name {
			v.Obj = append(v.Obj[:i], v.Obj[i+1:]...)
			return
		}
	}
}

func number(n int64) *pyjson.Value {
	return &pyjson.Value{Kind: pyjson.Number, Num: strconv.FormatInt(n, 10)}
}
