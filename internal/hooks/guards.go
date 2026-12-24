package hooks

import (
	"context"
	"fmt"
	"strings"

	"github.com/jmcjm/Hivemind/internal/guard"
)

// The guards (internal/guard) as hooks of this hive.

func (e *Env) guard() *guard.Env {
	return &guard.Env{Cfg: e.Cfg, Context: e.Context, Stdin: e.Stdin, Stdout: e.Stdout, Stderr: e.Stderr}
}

// contextGuard is the coordinator's Stop guard (coord-context-guard), wired in coord-settings.json.
func contextGuard(ctx context.Context, e *Env, _ []string) int { return guard.Coord(ctx, e.guard()) }

// droneContextGuard is `hive hook drone-context-guard <drone-dir>`: the drone's guard on its own.
func droneContextGuard(_ context.Context, e *Env, args []string) int {
	if len(args) == 0 || args[0] == "" {
		fmt.Fprintln(e.Stderr, "usage: hive hook drone-context-guard <drone-dir>")
		return 1
	}
	if v := guard.Drone(e.Cfg, args[0], readPayload(e.Stdin).or("transcript_path", "")); v != "" {
		fmt.Fprintln(e.Stdout, v)
	}
	return 0
}

// droneDeny is a codex drone's PreToolUse hook (hive hook drone-deny --engine codex). Other engines
// enforce their deny lists themselves.
func droneDeny(_ context.Context, e *Env, args []string) int {
	if _, eng, err := hookEngineArg(args); err != nil || eng != "codex" || e.env("HIVE_DRONE") == "" {
		return 0
	}
	return guard.CodexDeny(e.guard(), "hive")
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
