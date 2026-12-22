// Package engine is what hive needs to know about the agent a drone runs: how to start it, what
// its startup dialogs look like, how a human's half-typed text shows in its input field, and how
// its hook payloads read. The interface is the one agreed for claude, opencode and codex; the
// lifecycle commands find a drone's engine through ForMeta and never name one.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// Engine is one kind of agent a drone can run.
type Engine interface {
	Name() string      // "claude" | "opencode" | "codex"; meta.json "engine" (absent = claude)
	HerdrKind() string // --kind for herdr agent start
	Caps() Caps

	// Check reports what keeps this engine from starting a drone on this machine.
	Check(ctx context.Context) error
	// NewSessionID mints the session id a new drone starts with; "" means the agent assigns it
	// (the engine then implements SessionDiscoverer).
	NewSessionID() (string, error)
	// ValidateMeta checks the engine-specific shape of a drone's meta.json. revive and move call
	// it before they close anything.
	ValidateMeta(m *drone.Meta) error
	// Prepare does what must happen before the start; it may write into s.AccountDir.
	Prepare(ctx context.Context, s LaunchSpec) error
	// Launch is the argv after `herdr agent start … --` and the environment of the pane. It owns
	// the account's environment. An error means the spec cannot be honoured (DisallowedTools the
	// engine cannot map, for one).
	Launch(s LaunchSpec) (Launch, error)
	// Dialog classifies a screen read off the drone's pane. Permission and Question are never
	// answered by hive.
	Dialog(screen string) Dialog
	// PromptPending is the text a human left in the input field of an ANSI screen; "" = clean.
	PromptPending(ansi string) string
	// ParseEvent reads a hook payload. handle is false for an event hive ignores (a subagent's).
	ParseEvent(k HookKind, stdin io.Reader) (ev DroneEvent, handle bool, err error)
}

// Caps are what an engine supports.
type Caps struct {
	Accounts    bool   // runs on hive's accounts (accounts.conf, --account)
	NativeHooks bool   // signals through hook settings, not a plugin
	ModelSyntax string // "claude-alias" | "provider/model" | ...
	// ResumeNeedsSession: the agent assigns the session id, and a drone whose id was never
	// recorded is not started afresh on revive or move but refused (after SessionDiscoverer).
	ResumeNeedsSession bool
}

// Optional capabilities, found by type assertion.

// SessionDiscoverer finds the session id of a drone whose engine assigned it.
type SessionDiscoverer interface {
	DiscoverSession(ctx context.Context, p herdr.Pane, m *drone.Meta) (string, error)
}

// ContextReader reads the size of a drone's context.
type ContextReader interface {
	ContextTokens(ctx context.Context, m *drone.Meta) (int, error)
}

// Adopter turns an agent of this engine started outside hive into a drone's meta: what revive
// needs to restart it as a drone (engine, session_id, cwd, account; model when the agent records
// it). account is the one adopt was given ("" = the engine's default account). The core adds the
// name, the pane and what the drone owns in herdr.
type Adopter interface {
	Adopt(ctx context.Context, p herdr.Pane, account string) (*drone.Meta, error)
}

// TurnHolder is an engine whose turn-end hook can keep the turn going. HoldTurn is what that hook
// writes to stdout so that the agent goes on with reason as its next instruction; the context
// guard holds a drone this way to have it write its handoff.
type TurnHolder interface {
	HoldTurn(reason string) string
}

// Cleaner removes what Prepare staged outside the drone's directory. kill and prune call it once
// the drone is closed; what lives in the drone's directory goes with the directory.
type Cleaner interface {
	Cleanup(ctx context.Context, m *drone.Meta) error
}

// AccountHomes is an engine whose accounts are directories of its own (codex: CODEX_HOME), not
// the Claude Code accounts of accounts.conf. spawn takes the account named (--account, else
// HIVE_<ENGINE>_ACCOUNT, else the default) as it is: no pick, no room check. revive keeps a drone
// on the account it ran on.
type AccountHomes interface {
	// AccountDir is the account's directory; "" or "default" is the engine's default account.
	AccountDir(home, account string) (string, error)
	// CheckAccount refuses an account the engine cannot run a drone on (logged out).
	CheckAccount(ctx context.Context, account, dir string) error
}

// UsageReader is an engine whose accounts report their limits themselves (codex: its app-server),
// without a model turn. hive accounts measures an account of that engine through it.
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

// Warner names what a drone is about to start without; spawn prints each warning after Prepare
// and starts the drone anyway.
type Warner interface {
	Warnings(s LaunchSpec) []string
}

// Clearer empties an input field that one ctrl+u does not: ClearKeys is one round of keys, which
// hive clear repeats while text is left.
type Clearer interface {
	ClearKeys() []string
}

// PromptPending is the text a human left in the input field of the drone in pane, read the way
// the drone's engine draws it; "" when it is clean. A pane herdr cannot read is an error, never
// clean: typing into it could send what a human left there. A drone of an engine this binary does
// not know is read as Claude Code.
func PromptPending(ctx context.Context, h herdr.Client, pane string, m *drone.Meta) (string, error) {
	screen, err := h.PaneRead(ctx, pane, herdr.ReadOpts{Lines: 60, ANSI: true})
	if err != nil {
		return "", err
	}
	if e, err := ForMeta(m); err == nil {
		return e.PromptPending(screen), nil
	}
	return drone.PendingText(screen), nil
}

// LaunchSpec is everything an engine needs to start a drone.
type LaunchSpec struct {
	Drone, Front, HiveDir, DroneDir, Cwd, SessionID  string
	Resume                                           bool
	Model, Account, AccountDir, SystemPrompt, TmpDir string
	// Effort is Claude Code's --effort level; empty passes none and Claude Code decides.
	Effort string
	// Home is $HOME; SkillDir is where hive's shipped data files are (drone-settings.json).
	Home, SkillDir  string
	CoordPane       string
	DisallowedTools []string
	// HiveBin is the absolute path of the running hive, for agents that call it back by path.
	HiveBin string
	// Coordinator marks the start of a swarm's coordinator, not of a drone (hc-hive only).
	Coordinator bool
	// Conf reads a hive setting (hive.conf, environment wins); nil reads nothing.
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

// Setting is the spec's hive setting key, ok false when unset or when the spec carries no Conf.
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

// Launch is how to start the agent: the argv after `--`, and the pane's environment, which goes
// to herdr's tab or workspace create as --env (agent start has none).
type Launch struct {
	Argv []string
	Env  map[string]string
}

// envOrder is the order the bash hive passed its --env flags in; other keys follow, sorted.
var envOrder = []string{"HIVE_DRONE", "HIVE_DIR", "HIVE_FRONT", "HERDR_HIVE_ROLE", "HIVE_COORD_PANE", "CLAUDE_CONFIG_DIR",
	"CLAUDE_CODE_TMPDIR", "TMPDIR"}

// EnvList is the environment as KEY=VALUE strings in a fixed order: the swarm's keys in the order
// the bash hive used, then the rest by name.
func (l Launch) EnvList() []string {
	var out []string
	for _, k := range envOrder {
		if v, ok := l.Env[k]; ok {
			out = append(out, k+"="+v)
		}
	}
	var rest []string
	for k := range l.Env {
		if !slices.Contains(envOrder, k) {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	for _, k := range rest {
		out = append(out, k+"="+l.Env[k])
	}
	return out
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
	Subagent  bool
	Tokens    int // 0 = unknown
	// Continued: this turn end follows one a turn-end hook held (Claude Code's and codex's
	// stop_hook_active). The turn is over now; the context guard does not hold it again.
	Continued bool
	// Transcript is the agent's own record of the session (session-start), "" when it has none.
	Transcript string
}

// DialogKind is a startup or permission dialog an agent can sit on.
type DialogKind int

const (
	None DialogKind = iota
	Trust
	Consent
	Resume
	Permission
	Question
)

// String is the dialog's name as hive prints it.
func (k DialogKind) String() string {
	return [...]string{"none", "trust", "consent", "resume", "permission", "question"}[k]
}

// Dialog is a dialog found on a screen.
type Dialog struct {
	Kind DialogKind
	Text string   // typed into the pane first (pane send-text), when the answer starts with text
	Keys []string // then these keys (agent send-keys), one at a time
	// Note tells the coordinator what the dialog is and how to get the drone past it, for a
	// dialog hive never answers and herdr may not report as blocked (codex's sign-in menu reads
	// as idle). The sweep alerts with it whatever herdr's status.
	Note string
}

var registry = map[string]Engine{}

// Register adds an engine; the engine packages call it from init.
func Register(e Engine) { registry[e.Name()] = e }

// Default is the engine of a drone whose meta.json names none.
const Default = "claude"

// Get returns the named engine.
func Get(name string) (Engine, error) {
	if e, ok := registry[name]; ok {
		return e, nil
	}
	return nil, fmt.Errorf("unknown engine '%s' (known: %s)", name, strings.Join(Names(), ", "))
}

// Names are the registered engines, sorted.
func Names() []string {
	var out []string
	for n := range registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// ForKind returns the engine herdr reports as agent kind, false when no engine runs it.
func ForKind(kind string) (Engine, bool) {
	for _, n := range Names() {
		if e := registry[n]; e.HerdrKind() == kind {
			return e, true
		}
	}
	return nil, false
}

// ForMeta returns the engine of a drone: its meta's "engine", claude when absent or empty.
func ForMeta(m *drone.Meta) (Engine, error) {
	name := Default
	if m != nil {
		if n := m.Get("engine"); n != "" {
			name = n
		}
	}
	return Get(name)
}
