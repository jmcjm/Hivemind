// Package engine is what hc-hive needs to know about an agent other than Claude Code: what it is started
// with, which rules it is given, and how its hook payloads and its limits read.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Engine is one kind of agent whose hooks report in a payload of its own.
type Engine interface {
	Name() string // "opencode" | "codex"
	// ParseEvent reads a hook payload. handle is false for an event nobody has to hear of (a subagent's).
	ParseEvent(k HookKind, stdin io.Reader) (ev DroneEvent, handle bool, err error)
}

// Optional capabilities, found by type assertion.

// TurnHolder is an engine whose turn-end hook can keep the turn going. HoldTurn is what that hook
// writes to stdout so that the agent goes on with reason as its next instruction; the context
// guard holds a drone this way to have it write its handoff.
type TurnHolder interface {
	HoldTurn(reason string) string
}

// UsageReader is an engine whose accounts report their limits themselves (codex: its app-server),
// without a model turn. hc-hive accounts measures an account of that engine through it.
type UsageReader interface {
	// Usage reads the limits of the account whose directory is accountDir. An account the engine
	// is logged out of is an error that wraps ErrLoggedOut; any other error leaves the account blind.
	Usage(ctx context.Context, accountDir string) (Limits, error)
	// Email is the address the account is logged in with, read from its directory; "" when unknown.
	Email(accountDir string) string
}

// ErrLoggedOut is an account the engine cannot run a drone on until someone logs in. A
// LoggedOut error matches it with errors.Is.
var ErrLoggedOut = errors.New("logged out")

// LoggedOut is a logged-out account, said in the engine's words.
type LoggedOut string

func (e LoggedOut) Error() string        { return string(e) }
func (e LoggedOut) Is(target error) bool { return target == ErrLoggedOut }

// Limits are the rate limits of an account as the engine reports them.
type Limits struct {
	Windows []LimitWindow
	// Reached: the engine says a limit is reached, whatever the percentages say.
	Reached bool
	Plan    string
	// Models are the limits the engine keeps for single models beside the account-wide ones, in a
	// fixed order (codex: sorted by limit id). Information only: nothing picks an account on them.
	Models []ModelLimit
}

// ModelLimit is the rate-limit windows the engine reports for one model, under the name it gives.
type ModelLimit struct {
	Name    string
	Windows []LimitWindow
}

// LimitWindow is one rate-limit window.
type LimitWindow struct {
	UsedPct  float64
	Minutes  int64 // the window's length
	ResetsAt int64 // epoch seconds; 0 when unknown
}

// LaunchSpec is everything an engine needs to start a drone.
type LaunchSpec struct {
	Drone, Front, HiveDir, DroneDir, Cwd, SessionID string
	Model, Home, SystemPrompt                       string
	DisallowedTools                                 []string
	// HiveBin is the absolute path of the running hc-hive, for agents that call it back by path.
	HiveBin string
	// Coordinator marks the start of a swarm's coordinator, not of a drone.
	Coordinator bool
	// Conf reads an hc-hive setting (hive.conf, environment wins); nil reads nothing.
	Conf func(key string) (string, bool)
}

// DisallowedTools are the tools a drone runs without: HIVE_DRONE_DISALLOWED_TOOLS (comma list),
// default PushNotification, so a drone cannot reach the human's phone or desktop on its own. Set
// to the empty string it removes none.
func DisallowedTools(conf func(key string) (string, bool)) []string {
	v, ok := conf("HIVE_DRONE_DISALLOWED_TOOLS")
	if !ok {
		v = "PushNotification"
	}
	var out []string
	for _, t := range strings.Split(v, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// Setting is the spec's hc-hive setting key, ok false when unset or when the spec carries no Conf.
func (s LaunchSpec) Setting(key string) (string, bool) {
	if s.Conf == nil {
		return "", false
	}
	return s.Conf(key)
}

// RuleFiles are the instruction files a drone of an engine that does not read CLAUDE.md itself
// gets, in this order: the owner's rules (the comma list in setting key; default
// ~/.claude/CLAUDE.md, the global file a claude drone on the default account reads), then the
// project's CLAUDE.md and CLAUDE.local.md from the root down to the drone's cwd. Files that do not
// exist are left out.
func RuleFiles(s LaunchSpec, key string) []string {
	var out []string
	add := func(p string) {
		if p == "" || slices.Contains(out, p) {
			return
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	if v, ok := s.Setting(key); ok {
		for _, p := range strings.Split(v, ",") {
			add(strings.TrimSpace(p))
		}
	} else if s.Home != "" {
		add(filepath.Join(s.Home, ".claude", "CLAUDE.md"))
	}
	if s.Cwd != "" {
		var dirs []string
		for d := filepath.Clean(s.Cwd); ; d = filepath.Dir(d) {
			dirs = append(dirs, d)
			if d == filepath.Dir(d) {
				break
			}
		}
		for i := len(dirs) - 1; i >= 0; i-- {
			add(filepath.Join(dirs[i], "CLAUDE.md"))
			add(filepath.Join(dirs[i], "CLAUDE.local.md"))
		}
	}
	return out
}

// RuleWarnings name the owner's rules a drone would start without: a file setting key (or its
// default, ~/.claude/CLAUDE.md) names that is not there, or a setting that names none. RuleFiles
// leaves such files out, and the owner's boundaries live in them.
func RuleWarnings(s LaunchSpec, key string) []string {
	var named []string
	if v, ok := s.Setting(key); ok {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				named = append(named, p)
			}
		}
		if len(named) == 0 {
			return []string{key + " names no file — " + s.Drone + " starts without the owner's rules"}
		}
	} else if s.Home != "" {
		named = append(named, filepath.Join(s.Home, ".claude", "CLAUDE.md"))
	}
	var out []string
	for _, p := range named {
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			out = append(out, "the owner's rules file "+p+" is not there — "+s.Drone+" starts without it")
		}
	}
	return out
}

// Launch is how to start the agent: its arguments, and the environment it needs beside the caller's.
type Launch struct {
	Argv []string
	Env  map[string]string
}

// HookKind names the hook that fired.
type HookKind string

const (
	HookTurn         HookKind = "turn"
	HookDecision     HookKind = "decision"
	HookFailed       HookKind = "failed"
	HookSessionStart HookKind = "session-start"
)

// EventKind is what happened to a drone.
type EventKind int

const (
	TurnEnded EventKind = iota
	Decision
	TurnFailed
	SessionStarted
)

// DroneEvent is a hook payload in engine-neutral form.
type DroneEvent struct {
	Kind      EventKind
	Message   string
	SessionID string
	Tokens    int // 0 = unknown
}

var registry = map[string]Engine{}

// Register adds an engine; the engine packages call it from init.
func Register(e Engine) { registry[e.Name()] = e }

// Get returns the named engine.
func Get(name string) (Engine, error) {
	if e, ok := registry[name]; ok {
		return e, nil
	}
	return nil, fmt.Errorf("unknown engine '%s'", name)
}
