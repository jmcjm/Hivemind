package hive

import (
	"cmp"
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
// file for Claude Code, the launcher (AgentRun) and plugins for an engine without them.
type droneEngine interface {
	// title names the agent in letters and messages.
	title() string
	// check refuses options the agent does not take, before anything changes, and fills in o's
	// defaults; running tells a letter to a running drone from a start. It asks nothing of the machine:
	// the drone may be for another.
	check(e *Env, name string, o *TaskOptions, running bool) error
	// ready refuses a start that this machine's agent, its version or its settings would fail.
	ready(e *Env, name string, o TaskOptions) error
	// account is where a new drone starts: the account's label and its config dir.
	account(e *Env, name string, o TaskOptions) (label, dir string, err error)
	// settings are the hc-hive settings an agent takes only when it starts, as this task finds them;
	// nil for an engine without any. They are recorded and hold for every later start.
	settings(e *Env) map[string]string
	// start prepares a new drone's files and returns its terminal's command and environment. It
	// fills in the session id (when the engine takes one from us) and the recorded argv of s.
	start(e *Env, s *Session, o TaskOptions, accDir string) (launch, error)
	// revive is start for a drone that goes on in its conversation; it fills in s's new account
	// and argv.
	revive(e *Env, s *Session, o ReviveOptions) (launch, error)
	// waitsForBrief reports whether s is not on record as having taken its brief.
	waitsForBrief(s *Session) bool
	// events is what reads the agent's hook events (droneEvent), nil for none, and
	// whether the session they name is the drone's: the agent makes its id, not task.
	events() (eng engine.Engine, namesSession bool)
}

// launcherEngine is an engine whose terminals run hc-hive's launcher (AgentRun): run becomes the
// agent, or stays beside it until it ends.
type launcherEngine interface {
	run(e *Env, a agent, s *Session) error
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

// agentIn reports whether an agent of hc-hive's, of any engine, is t's program or its foreground.
func agentIn(t core.Terminal) bool {
	return claudeIn(t) || runsLauncher(t.Argv) || t.Foreground != nil && runsLauncher(t.Foreground.Argv)
}

// coordIn is agentIn for a coordinator: its launcher, or the opencode that becomes, under the command
// line the launcher gives it. A person may have started an opencode of their own in the shell a lost
// coordinator left.
func coordIn(t core.Terminal) bool {
	runs := func(argv []string) bool {
		return len(argv) == 3 && argv[1] == launcherCmd && argv[2] == "coord" ||
			len(argv) == 5 && filepath.Base(argv[0]) == "opencode" && slices.Equal(argv[1:4], []string{"--standalone", "--auto", "--session"})
	}
	return claudeIn(t) || runs(t.Argv) || t.Foreground != nil && runs(t.Foreground.Argv)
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

func (e *Env) dronePromptPath(name string) string {
	return filepath.Join(e.Front.DroneDir(name), "prompt.md")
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

func (claudeEngine) ready(*Env, string, TaskOptions) error { return nil }

func (claudeEngine) account(e *Env, name string, o TaskOptions) (string, string, error) {
	return e.pickAccount(name, o)
}

func (claudeEngine) settings(*Env) map[string]string { return nil }

// waitsForBrief is never true: Claude Code gets the brief on its command line, whatever a plugin
// once left in its record.
func (claudeEngine) waitsForBrief(*Session) bool { return false }

func (claudeEngine) events() (engine.Engine, bool) { return nil, false }

func (claudeEngine) start(e *Env, s *Session, o TaskOptions, accDir string) (launch, error) {
	settings, err := e.writeSettings(RoleDrone)
	if err != nil {
		return launch{}, Die("task: cannot write the drones' settings: %v", err)
	}
	if o.Model == "" {
		o.Model = e.Cfg.String("HIVE_MODEL", "opus")
	}
	promptFile := e.dronePromptPath(s.Name)
	if err := writePrompt(promptFile, e.dronePrompt(s.Name)); err != nil {
		return launch{}, Die("task: cannot write the prompt of %s: %v", s.Name, err)
	}
	s.SessionID = newSessionID()
	o.name = s.Name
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

// droneEnv is the environment of drone name's terminal running l. The drone's temporary files, Claude
// Code's own and those of every tool it runs, go to a directory on disk that clean removes with its
// work: /tmp is often in memory, and nobody could tell there whose they are. In an outpost, where no
// clean runs, they stay in /tmp.
func (e *Env) droneEnv(name string, l launch) map[string]string {
	env := e.termEnv("HIVE_DRONE", name, RoleEnv, RoleDrone)
	if tmp := filepath.Join(e.Machine.Tmp, name); !e.inOutpost() && os.MkdirAll(tmp, 0o700) == nil {
		env["TMPDIR"], env["CLAUDE_CODE_TMPDIR"] = tmp, tmp
	}
	for k, v := range l.env {
		env[k] = v
	}
	return env
}

func (claudeEngine) coordCheck(e *Env, o *LaunchOptions) error {
	if _, err := e.effort("HIVE_COORD_EFFORT"); err != nil {
		return Die("coord-start: %v — nothing started", err)
	}
	if f := sessionFlag(o.Extra); f != "" {
		return &ExitError{Code: 2, Msg: "coord-start: " + f + " after -- picks a conversation, which coord-start does itself: the lost coordinator's, or with --fresh a new one — nothing started"}
	}
	o.lift()
	return nil
}

// coordResume keeps the lost coordinator's account and the options of its command line that this
// coord-start does not name.
func (claudeEngine) coordResume(e *Env, s, old *Session, t core.Terminal, o *LaunchOptions) bool {
	dir, known := ranOn(old, t)
	if !known {
		dir = e.Getenv("CLAUDE_CONFIG_DIR")
	}
	if !e.accountsEngine().SeesSession(dir, old.SessionID) {
		return false
	}
	s.ConfigDir = &dir
	was := launchOptions(old.Argv)
	o.Model = cmp.Or(o.Model, was.Model)
	o.Effort = cmp.Or(o.Effort, was.Effort)
	o.RemoteControl = cmp.Or(o.RemoteControl, was.RemoteControl)
	if len(o.Extra) == 0 {
		o.Extra = was.Extra
	}
	return true
}

func (claudeEngine) coordStart(e *Env, s *Session, o LaunchOptions, promptFile string) (launch, error) {
	settings, err := e.writeSettings(RoleCoord)
	if err != nil {
		return launch{}, Die("coord-start: cannot write the coordinator's settings: %v", err)
	}
	if s.ConfigDir == nil {
		dir := e.Getenv("CLAUDE_CONFIG_DIR")
		s.ConfigDir = &dir
	}
	if s.SessionID == "" {
		s.SessionID = newSessionID()
	}
	o.Model = cmp.Or(o.Model, e.Cfg.String("HIVE_COORD_MODEL", "opus"))
	o.Effort = cmp.Or(o.Effort, e.Cfg.String("HIVE_COORD_EFFORT", ""))
	o.RemoteControl = cmp.Or(o.RemoteControl, e.coordName())
	o.name = "coord " + e.Front.Label()
	s.Argv = onAccount(claudeArgv(settings, s.SessionID, promptFile, o), *s.ConfigDir)
	accounts.EnsureTrusted(e.Machine.Home, *s.ConfigDir, s.Cwd)
	return launch{argv: s.Argv, env: claudeEnv(*s.ConfigDir), labels: map[string]string{LabelSession: s.SessionID}}, nil
}

func (claudeEngine) transcript(*Env) func(string) (int64, int64, bool) { return nil }

func (claudeEngine) ownerRules(e *Env, _ *Session) []string {
	dir := e.Getenv("CLAUDE_CONFIG_DIR")
	if dir == "" {
		dir = filepath.Join(e.Machine.Home, ".claude")
	}
	if p := filepath.Join(dir, "CLAUDE.md"); regularFile(p) {
		return []string{p}
	}
	return nil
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
