package hive

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The engines a drone can run on; a meta.json without one is a Claude Code drone's.
const (
	EngineClaude   = "claude"
	EngineOpencode = "opencode"
	EngineCodex    = "codex"
)

// Engines are the values --engine takes.
var Engines = []string{EngineClaude, EngineOpencode, EngineCodex}

// droneEngine is what differs between the agents a drone runs on: what is checked before a start,
// the command line, its environment, and the way back into a conversation. Briefs, mail, the ear,
// the watch over deaths, fronts and plugins are the same for all of them. Instructions, the
// resume report (OSC 7577) and the wake-up are the command line's business: hooks in a settings
// file for Claude Code, the launcher (DroneRun) and plugins for an engine without them.
type droneEngine interface {
	// title names the agent in letters and messages.
	title() string
	// check refuses a task before anything changes and fills in o's defaults; running tells a
	// letter to a running drone from a start.
	check(e *Env, name string, o *TaskOptions, running bool) error
	// account is where a new drone starts: the account's label and its config dir.
	account(e *Env, name string, o TaskOptions) (label, dir string, err error)
	// settings are the hive settings an agent takes only when it starts, as this task finds them;
	// nil for an engine without any. They are recorded and hold for every later start.
	settings(e *Env) map[string]string
	// start prepares a new drone's files and returns its terminal's command and environment. It
	// fills in the session id (when the engine takes one from us) and the recorded argv of s.
	start(e *Env, s *Session, o TaskOptions, accDir string) (launch, error)
	// revive is start for a drone that goes on in its conversation; it fills in s's new account
	// and argv.
	revive(e *Env, s *Session, o ReviveOptions) (launch, error)
}

// launch is what a drone's terminal runs.
type launch struct {
	argv   []string
	env    map[string]string
	labels map[string]string
	// where says what the drone runs on, for the message of a start ("account default").
	where string
}

func engineNamed(name string) (droneEngine, error) {
	switch name {
	case "", EngineClaude:
		return claudeEngine{}, nil
	case EngineOpencode:
		return opencodeEngine{}, nil
	case EngineCodex:
		return codexEngine{}, nil
	}
	return nil, Die("unknown engine %q — hc-hive runs drones on %s", name, strings.Join(Engines, ", "))
}

// engineName is the drone's engine as recorded, EngineClaude when nothing is.
func (s *Session) engineName() string {
	if s.Engine == "" {
		return EngineClaude
	}
	return s.Engine
}

// titleOf names the agent drone s runs, for letters.
func titleOf(s *Session) string {
	if eng, err := engineNamed(s.Engine); err == nil {
		return eng.title()
	}
	return s.Engine
}

// agentIn reports whether a drone's agent, of any engine, is t's program or its foreground.
func agentIn(t core.Terminal) bool {
	return claudeIn(t) || runsLauncher(t.Argv) || t.Foreground != nil && runsLauncher(t.Foreground.Argv)
}

// droneLabels are the labels of a drone's terminal.
func (e *Env) droneLabels(name string, more map[string]string) map[string]string {
	l := map[string]string{LabelRole: RoleDrone, LabelDrone: name, LabelFront: e.Front.Label()}
	for k, v := range more {
		l[k] = v
	}
	return l
}

// dronePrompt is a drone's system prompt addition: the swarm protocol and the plugins' text.
func (e *Env) dronePrompt(name string) string {
	return withSlot(droneProtocol(name, e.Front.DroneDir(name), e.Front.Name), e.slot(hiveplugin.SlotSystemPrompt, name))
}

// claudeEngine is Claude Code: its hooks ride in a settings file, its session id is ours.
type claudeEngine struct{}

func (claudeEngine) title() string { return "Claude Code" }

func (claudeEngine) check(e *Env, _ string, o *TaskOptions, _ bool) (err error) {
	if o.Effort, err = e.effort("HIVE_EFFORT"); err != nil {
		return Die("task: %v — nothing changed", err)
	}
	return nil
}

func (claudeEngine) account(e *Env, name string, o TaskOptions) (string, string, error) {
	return e.pickAccount(name, o)
}

func (claudeEngine) settings(*Env) map[string]string { return nil }

func (claudeEngine) start(e *Env, s *Session, o TaskOptions, accDir string) (launch, error) {
	settings, err := e.writeSettings(RoleDrone)
	if err != nil {
		return launch{}, Die("task: cannot write the drones' settings: %v", err)
	}
	if o.Model == "" {
		o.Model = e.Cfg.String("HIVE_MODEL", "opus")
	}
	promptFile := filepath.Join(e.Front.DroneDir(s.Name), "prompt.md")
	if err := writePrompt(promptFile, e.dronePrompt(s.Name)); err != nil {
		return launch{}, Die("task: cannot write the prompt of %s: %v", s.Name, err)
	}
	s.SessionID = newSessionID()
	s.Argv = onAccount(e.withoutTools(claudeArgv(settings, s.SessionID, promptFile, o.LaunchOptions)), accDir)
	accounts.EnsureTrusted(e.Machine.Home, accDir, s.Cwd)
	return launch{
		argv:   withPrompt(s.Argv, s.Prompt),
		env:    claudeEnv(accDir),
		labels: map[string]string{LabelSession: s.SessionID},
		where:  "account " + s.Account,
	}, nil
}

// withoutTools adds the tools a drone runs without to argv, a claudeArgv, unless it names the same
// list already. Claude Code adds up repeated --disallowedTools, so a list recorded earlier and one
// among the arguments after -- hold beside it.
func (e *Env) withoutTools(argv []string) []string {
	list := strings.Join(engine.DisallowedTools(e.Cfg.Get), ",")
	if list == "" {
		return argv
	}
	for i, a := range argv[1:] {
		if a == list && argv[i] == "--disallowedTools" {
			return argv
		}
	}
	return slices.Insert(slices.Clone(argv), 2, "--disallowedTools", list) // claude --dangerously-skip-permissions
}

func claudeEnv(accDir string) map[string]string {
	if accDir == "" {
		return nil
	}
	return map[string]string{"CLAUDE_CONFIG_DIR": accDir}
}

// droneEnv is the environment of drone name's terminal running l.
func (e *Env) droneEnv(name string, l launch) map[string]string {
	env := e.termEnv("HIVE_DRONE", name, RoleEnv, RoleDrone)
	for k, v := range l.env {
		env[k] = v
	}
	return env
}

// startDrone runs l as drone s's terminal, a child of the coordinator, and records it.
func (e *Env) startDrone(s *Session, coord *Session, l launch) error {
	ctx, cancel := e.ctx()
	defer cancel()
	t, err := e.Core.Start(ctx, core.Run{
		Argv:          l.argv,
		Cwd:           s.Cwd,
		Env:           e.droneEnv(s.Name, l),
		Labels:        e.droneLabels(s.Name, l.labels),
		Name:          s.Name,
		Parent:        coord.Terminal,
		OutliveParent: true, // a closed coordinator tab must not end the swarm
		NoNotify:      true, // hc's notes would be typed into the coordinator's prompt
		Keep:          true,
	})
	if err != nil {
		return err
	}
	s.Terminal, s.CoreID, s.Started = t.Address, coord.CoreID, e.Now().Format(time.RFC3339)
	return nil
}

// cwdOr is dir, or this process's working directory.
func cwdOr(dir string) string {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	return dir
}
