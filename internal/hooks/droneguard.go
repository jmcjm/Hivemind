package hooks

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// droneContextGuard is `hive hook drone-context-guard <drone-dir>` (bash drone-context-guard.sh):
// the drone's soft context limit, run by drone-ping at every end of a drone's turn with the Stop
// payload on stdin. See droneGuard.
func droneContextGuard(_ context.Context, e *Env, args []string) int {
	if len(args) == 0 || args[0] == "" {
		fmt.Fprintln(e.Stderr, "usage: hive hook drone-context-guard <drone-dir>")
		return 1
	}
	if v := droneGuard(e, args[0], readPayload(e.Stdin)); v != "" {
		fmt.Fprintln(e.Stdout, v)
	}
	return 0
}

// droneGuard catches a coordinator that piles task after task onto one drone. Drones do not
// compact, so a drone grows until the model's window is full. When a turn ends with the context
// over the limit for the first time, it returns a Stop "block" decision (JSON): the drone finishes
// its step, writes report.md with STATUS: BLOCKED and a handoff, and ends its turn. A drone that
// has already reported its task (report.md not older than brief.md) is not held: the warning is
// only recorded, and its letter names the limit next to the report's status.
//
// The limit: meta.json "ctx_limit" ("off" or a token count), else the brief's 'Context:' line, else
// HIVE_DRONE_WARN_TOKENS, else 600000. One warning per limit: a raised limit arms again at its new value, and a context back
// under the limit (a /clear) arms the same limit again.
//
// State, <drone-dir>/.ctx-guard: tokens (the context at the last turn end), limit, warned_at (the
// limit last warned about), pending (warned, the letter naming the limit not sent yet), held (the
// turn end was held for a handoff).
func droneGuard(e *Env, dir string, p payload) string {
	if !p.object {
		return ""
	}
	path := p.or("transcript_path", "")
	if path == "" || !regular(path) {
		return ""
	}
	tokens, ok := lastContext(path)
	if !ok {
		return ""
	}
	reason := GuardTurn(e, dir, tokens)
	if reason == "" {
		return ""
	}
	v := pyjson.NewObject()
	v.Set("decision", pyjson.NewString("block"))
	v.Set("reason", pyjson.NewString(reason))
	return string(pyjson.PythonLine(v, false))
}

// GuardTurn is the guard at one turn end of the drone in dir, its context tokens big: it records
// the state and returns the instruction to hold the turn with, "" when the turn ends as it is. The
// recorded warning alone keeps it from holding the same limit twice. Claude Code's stop_hook_active
// does not tell a held turn: it is also set in a turn that swarm mail started.
func GuardTurn(e *Env, dir string, tokens int64) string {
	def, _ := e.Cfg.Get("HIVE_DRONE_WARN_TOKENS")
	if def == "" {
		def = "600000"
	}
	meta := loadObject(filepath.Join(dir, "meta.json"))
	if meta == nil {
		meta = pyjson.NewObject()
	}
	src := def
	if v, ok := meta.Get("ctx_limit"); ok && v.Truthy() {
		src = v.PyStr()
	} else if text, err := os.ReadFile(filepath.Join(dir, "brief.md")); err == nil {
		if v, _, ok := brief.ContextLimit(text); ok && v != "" {
			src = v
		}
	}
	limit, off, ok := tokensOf(src)
	if !ok {
		limit, off = 600000, false
	}

	statePath := filepath.Join(dir, ".ctx-guard")
	st := loadObject(statePath)
	if st == nil {
		st = pyjson.NewObject()
	}
	st.Set("tokens", number(tokens))
	if off {
		st.Set("limit", pyjson.NewString("off"))
	} else {
		st.Set("limit", number(limit))
	}
	block := false
	if !off {
		w, hasW := st.Get("warned_at")
		warnedHere := hasW && numEquals(w, limit)
		switch {
		case tokens < limit:
			if warnedHere { // back under it (a /clear): the same limit arms again
				deleteMember(st, "warned_at")
			}
		case !warnedHere:
			st.Set("warned_at", number(limit))
			st.Set("pending", &pyjson.Value{Kind: pyjson.True})
			// A drone that reported this task ended its turn on purpose: done, or blocked on a
			// question. Holding it would replace that report with a handoff for finished work.
			held := !reported(dir)
			st.Set("held", boolValue(held))
			block = held
		}
	}
	// A guard that cannot record its warning would warn at every turn end.
	if !saveJSON(statePath, ".ctx-guard.", st) {
		return ""
	}
	if !block {
		return ""
	}
	k, lk := tokens/1000, limit/1000
	report := filepath.Join(dir, "report.md")
	return fmt.Sprintf("Context limit %dk: this session's context is ~%dk. The coordinator caps a drone's "+
		"context so that it does not pile too much work onto one drone. Finish only the step you are "+
		"in and start nothing new. Then write %s with STATUS: BLOCKED, the line "+
		"'context limit %dk (context ~%dk)' first under ## Issues, and a section ## Handoff: the "+
		"state on disk (repository, branch, worktree, uncommitted files, where the results are), "+
		"what is done, and what is left. Then end your turn. The coordinator either lets you go on "+
		"(you will get a message) or hands the rest to a fresh drone from your handoff.", lk, k, report, lk, k)
}

// tokensOf reads a limit: "off" gives off; "600000", "600k", "1m" a count. ok is false for
// anything else, a count of 0 or less included.
func tokensOf(v string) (n int64, off, ok bool) {
	s := strings.ToLower(strings.TrimSpace(v))
	if s == "off" {
		return 0, true, true
	}
	mult := int64(1)
	switch {
	case strings.HasSuffix(s, "k"):
		mult, s = 1000, s[:len(s)-1]
	case strings.HasSuffix(s, "m"):
		mult, s = 1000000, s[:len(s)-1]
	}
	i, good := pyIntText(s)
	if !good || i*mult <= 0 {
		return 0, false, false
	}
	return i * mult, false, true
}

// reported: report.md exists and is not older than brief.md (no brief: any report counts).
func reported(dir string) bool {
	r, err := os.Stat(filepath.Join(dir, "report.md"))
	if err != nil {
		return false
	}
	b, err := os.Stat(filepath.Join(dir, "brief.md"))
	if err != nil {
		return true
	}
	return r.ModTime().UnixNano() >= b.ModTime().UnixNano()
}

// numEquals is Python's == between a JSON value and an int: a number of the same value (1e3 ==
// 1000), a boolean as 0 or 1.
func numEquals(v *pyjson.Value, n int64) bool {
	switch v.Kind {
	case pyjson.Number:
		if i, err := strconv.ParseInt(v.Num, 10, 64); err == nil {
			return i == n
		}
		f, err := strconv.ParseFloat(v.Num, 64)
		return err == nil && f == float64(n)
	case pyjson.True:
		return n == 1
	case pyjson.False:
		return n == 0
	}
	return false
}

// isInt is isinstance(v, int) for a parsed JSON value: an integer literal, or a boolean.
func isInt(v *pyjson.Value) (int64, bool) {
	switch v.Kind {
	case pyjson.Number:
		if strings.ContainsAny(v.Num, ".eE") {
			return 0, false
		}
		i, err := strconv.ParseInt(v.Num, 10, 64)
		return i, err == nil
	case pyjson.True:
		return 1, true
	case pyjson.False:
		return 0, true
	}
	return 0, false
}

// pyIntOf is int(v or 0) for a stored token count.
func pyIntOf(v *pyjson.Value, ok bool) int64 {
	if !ok || !v.Truthy() {
		return 0
	}
	if v.Kind == pyjson.Number {
		if i, err := strconv.ParseInt(v.Num, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(v.Num, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return int64(f)
		}
	}
	return pyInt(v)
}

func boolValue(b bool) *pyjson.Value {
	if b {
		return &pyjson.Value{Kind: pyjson.True}
	}
	return &pyjson.Value{Kind: pyjson.False}
}
