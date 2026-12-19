package hooks

import (
	"context"
	"fmt"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine/codex"
)

// droneDeny is a codex drone's PreToolUse hook (hive hook drone-deny --engine codex): a shell
// command that matches the deny list (codex.DefaultDeny plus HIVE_CODEX_DENY) is refused with exit
// 2 and the reason on stderr, which codex hands to the model as "Blocked by hook". Everything else
// exits 0 with nothing printed. Other engines enforce their deny lists themselves.
func droneDeny(_ context.Context, e *Env, args []string) int {
	_, eng, err := hookEngineArg(args)
	if err != nil || eng != "codex" || e.env("HIVE_DRONE") == "" {
		return 0
	}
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
		fmt.Fprintf(e.Stderr, "hive: '%s' is denied to drones (deny list: %s) — report the need to the coordinator with hive send coord instead\n", m, m)
		return 2
	}
	return 0
}

// hookEngineArg reads `[<word>] [--engine <name>|--engine=<name>]`.
func hookEngineArg(args []string) (word, eng string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--engine":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--engine needs a name")
			}
			i++
			eng = args[i]
		case strings.HasPrefix(a, "--engine="):
			eng = strings.TrimPrefix(a, "--engine=")
		case strings.HasPrefix(a, "-"):
			return "", "", fmt.Errorf("unknown flag '%s'", a)
		case word == "":
			word = a
		default:
			return "", "", fmt.Errorf("unexpected argument '%s'", a)
		}
	}
	return word, eng, nil
}
