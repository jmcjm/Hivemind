// Package hooks holds the Claude Code hooks of the swarm, run as `hive hook <name>`.
//
// The coordinator hooks are installed into the user's global Claude Code settings, so they fire in
// every session on the machine: drones, unrelated projects, subagents. Everything that is not a
// registered coordinator session exits 0 at once and prints nothing. The drone hook (drone-ping)
// is loaded only by drones, through drone-settings.json.
//
// Every hook exits 0 on every path but two: coord-mail-wake exits 2 with its line on stderr, which
// is how an asyncRewake hook wakes its session, and drone-deny exits 2 to refuse a codex drone's
// command. A hook payload is read from stdin only, never
// passed on as an argument: a Stop or PostToolUse payload can exceed 128 KiB.
//
// The names are the bash scripts' names without ".sh", so the shims that replace the scripts
// (`exec hive hook coord-mail-wake`) keep every settings file working. The short names of the
// migration plan are aliases.
package hooks

import (
	"context"
	"fmt"
	"io"
	"sort"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// Env is what a hook runs with.
type Env struct {
	Cfg   *config.Config
	Herdr herdr.Client
	// SkillDir holds the data files next to the binary: coord-creed.md, clickup-sync.sh.
	SkillDir string
	// Exe is the hive binary, for the child processes a hook starts (the mail watcher).
	Exe string
	// ArmText is what `hive _arm` prints: how a coordinator gets its listener.
	ArmText string
	// Plugins are the machine's plugins: drone events, text slots. nil: none.
	Plugins *plugin.Registry

	// Context reads a coordinator's transcript for the context guard: its size, and the size it
	// warns at when no setting names one (0: the usual one). nil reads Claude Code's.
	Context func(transcript string) (tokens, warn int64, ok bool)

	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer

	// Sleep waits between the session checks of a starting session; time.Sleep unless replaced.
	Sleep func(time.Duration)
	// Now is the clock; time.Now unless replaced.
	Now func() time.Time
}

func (e *Env) machine() paths.Machine { return paths.NewMachine(e.Cfg) }

func (e *Env) env(key string) string {
	v, _ := e.Cfg.Env(key)
	return v
}

func (e *Env) sleep(d time.Duration) {
	if e.Sleep != nil {
		e.Sleep(d)
		return
	}
	time.Sleep(d)
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// A hook returns its exit code.
type hook func(ctx context.Context, e *Env, args []string) int

var hooks = map[string]hook{
	"coord-mail-check":      mailCheck,
	"coord-mail-wake":       mailWake,
	"coord-creed-inject":    creedInject,
	"coord-compact-brief":   compactBrief,
	"coord-context-guard":   contextGuard,
	"coord-prompt-reminder": promptReminder,
	"coord-start-alarm":     startAlarm,
	"drone-ping":            dronePing,
	"drone-event":           droneEvent,
	"drone-deny":            droneDeny,
	"drone-context-guard":   droneContextGuard,
	followUp:                turnFollowUp,
	followUpOld:             turnFollowUp,
}

// internal: a follow-up a hook starts itself, never named by a settings file.
func internal(name string) bool { return name == followUp || name == followUpOld }

// Aliases are the short names of the migration plan (§1.4).
var aliases = map[string]string{
	"mail-check":      "coord-mail-check",
	"mail-wake":       "coord-mail-wake",
	"creed":           "coord-creed-inject",
	"compact-brief":   "coord-compact-brief",
	"context-guard":   "coord-context-guard",
	"prompt-reminder": "coord-prompt-reminder",
}

// Names lists the hooks a settings file or a shim may name, aliases included, sorted. The
// internal follow-up of drone-ping is not one of them.
func Names() []string {
	var out []string
	for n := range hooks {
		if !internal(n) {
			out = append(out, n)
		}
	}
	for n := range aliases {
		out = append(out, n)
	}
	out = append(out, "drone-turn", "drone-decision")
	sort.Strings(out)
	return out
}

// Canonical is the script name (without ".sh") of the hook a settings file or a shim names:
// an alias becomes its full name, drone-turn and drone-decision become drone-ping. false for a
// name that is no hook.
func Canonical(name string) (string, bool) {
	switch name {
	case "drone-turn", "drone-decision":
		return "drone-ping", true
	}
	if a, ok := aliases[name]; ok {
		return a, true
	}
	if _, ok := hooks[name]; ok && !internal(name) {
		return name, true
	}
	return "", false
}

func resolve(name string, args []string) (hook, []string, bool) {
	switch name {
	case "drone-turn":
		return dronePing, append([]string{"done"}, args...), true
	case "drone-decision":
		return dronePing, append([]string{"decision"}, args...), true
	}
	if a, ok := aliases[name]; ok {
		name = a
	}
	h, ok := hooks[name]
	return h, args, ok
}

// Run runs hook name and returns its exit code. A hook that panics exits 0 with nothing on
// stdout: a broken hook must not block a turn or wake a session.
func Run(ctx context.Context, e *Env, name string, args []string) (code int) {
	h, args, ok := resolve(name, args)
	if !ok {
		fmt.Fprintf(e.Stderr, "hive: hook: unknown hook '%s'\n", name)
		return 1
	}
	defer func() {
		if r := recover(); r != nil {
			code = 0
		}
	}()
	return h(ctx, e, args)
}
