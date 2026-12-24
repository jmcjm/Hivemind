package guard

import (
	"fmt"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine/codex"
)

// CodexDeny is a codex drone's PreToolUse hook: a shell command that matches the deny list
// (codex.DefaultDeny plus HIVE_CODEX_DENY) is refused with exit 2 and the reason on stderr, which codex
// hands to the model as "Blocked by hook". Everything else exits 0 with nothing printed. prog is the
// program the reason names.
func CodexDeny(e *Env, prog string) int {
	defer func() { recover() }()
	p := readPayload(e.Stdin)
	if !p.object {
		return 0
	}
	in, ok := p.v.Get("tool_input")
	if !ok {
		return 0
	}
	cmd := ""
	if c, ok := in.Get("command"); ok {
		cmd = c.PyStr()
	}
	if cmd == "" {
		return 0
	}
	pats := append([]string{}, codex.DefaultDeny...)
	// A setting, not a fact about the calling process: hive.conf counts, the environment wins.
	extra, _ := e.Cfg.Get("HIVE_CODEX_DENY")
	for _, x := range strings.Split(extra, ",") {
		if x = strings.TrimSpace(x); x != "" {
			pats = append(pats, x)
		}
	}
	if m := codex.Denied(cmd, pats); m != "" {
		fmt.Fprintf(e.Stderr, "%s: '%s' is denied to drones (deny list: %s) — report the need to the coordinator with %[1]s send coord instead\n", prog, m, m)
		return 2
	}
	return 0
}
