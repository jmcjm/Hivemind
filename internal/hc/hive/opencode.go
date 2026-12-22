package hive

import (
	"crypto/rand"
	"embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/engine/codex"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// opencodeEngine is opencode, on today's hive's engine for it: the per-drone config
// (instructions, deny list, model) and the server plugin that reports turn ends are the same.
// Its own here are the launcher (DroneRun), which reports the way back to the core, and the TUI
// plugin (opencode/tui.ts), which hands over the brief and the letters.
type opencodeEngine struct{}

// tuiPluginDir is where the TUI plugin is written, under HIVE_DIR.
const tuiPluginDir = "engines/opencode/hc-hive-drone"

//go:embed opencode/tui.ts opencode/package.json
var tuiPlugin embed.FS

// opencodeSettings are the hive settings an opencode drone's config is made of. The drone's task
// resolves and records them (Session.Settings); the launcher runs in the core's environment and a
// revive in yet another one, so neither looks at its own.
var opencodeSettings = []string{"HIVE_OPENCODE_DENY", "HIVE_OPENCODE_RULES", "HIVE_DRONE_DISALLOWED_TOOLS"}

func (opencodeEngine) title() string { return "opencode" }

// runsLauncher reports whether a command line is an opencode or codex drone's: the launcher, or
// the opencode it becomes.
func runsLauncher(argv []string) bool {
	return len(argv) > 0 && filepath.Base(argv[0]) == "opencode" || len(argv) == 3 && argv[1] == launcherCmd
}

// launcherCmd is the hidden command a drone's terminal runs for an engine that cannot report its
// own way back (DroneRun).
const launcherCmd = "drone-run"

func (opencodeEngine) check(e *Env, name string, o *TaskOptions, running bool) error {
	if len(o.Extra) > 0 {
		return Die("task: the arguments after -- are Claude Code's; an opencode drone takes none — nothing changed")
	}
	for _, f := range []struct {
		set  bool
		flag string
		why  string
	}{
		{o.Account != "", "--account", "Claude accounts do not apply to opencode, which signs in with its own credentials"},
		{o.Force, "--force", "an opencode drone has no account to check for room"},
		{o.RemoteControl != "", "--remote-control", "only Claude Code has it"},
	} {
		if f.set {
			fmt.Fprintf(e.Out, "task: %s is ignored for %s: %s\n", f.flag, name, f.why)
		}
	}
	o.Account, o.Force, o.RemoteControl = "", false, ""
	if running {
		return nil
	}
	if o.Model == "" {
		o.Model = e.Cfg.String("HIVE_OPENCODE_MODEL", "")
	}
	if o.Model == "" {
		return Die("task: an opencode drone needs a model: --model <provider>/<model>, or HIVE_OPENCODE_MODEL — nothing started")
	}
	spec := e.opencodeSpec(&Session{Name: name, Model: o.Model, Cwd: cwdOr(o.Cwd), Settings: opencodeEngine{}.settings(e)})
	if err := e.opencodeReady(spec); err != nil {
		return Die("task: %v — nothing started", err)
	}
	for _, w := range (opencode.Engine{}).Warnings(spec) {
		if !strings.HasPrefix(w, "herdr's opencode integration") { // the TUI hive's status source
			fmt.Fprintf(e.Err, "task: warning — %s\n", w)
		}
	}
	return nil
}

func (opencodeEngine) account(*Env, string, TaskOptions) (string, string, error) { return "", "", nil }

func (opencodeEngine) settings(e *Env) map[string]string {
	return e.settingsNow(opencodeSettings)
}

func (opencodeEngine) start(e *Env, s *Session, o TaskOptions, _ string) (launch, error) {
	s.Engine, s.Model = EngineOpencode, o.Model
	s.SessionID, s.PromptID = opencodeIDs(e.Now())
	return e.opencodeLaunch(s), nil
}

// settingsNow are those of keys that this process's environment or hive.conf sets.
func (e *Env) settingsNow(keys []string) map[string]string {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := e.Cfg.Get(k); ok {
			out[k] = v
		}
	}
	return out
}

// setting reads a launch setting of drone s: the recorded one, else hive.conf's (set since, or a
// record that holds only what the environment set).
func (e *Env) setting(s *Session) func(key string) (string, bool) {
	return func(key string) (string, bool) {
		if v, ok := s.Settings[key]; ok {
			return v, true
		}
		return e.Cfg.File(key)
	}
}

// recordUsed adds to drone s's record those of keys it lacks and hive.conf sets: this start uses
// them, and a later task is compared with what the drone runs on. Called once the engine's check has
// passed: the record wins over hive.conf, so a refused value in it could not be corrected there. A
// record that cannot be written does not hold up the start.
func (e *Env) recordUsed(s *Session, keys []string) {
	add := func(s *Session) (added bool) {
		for _, k := range keys {
			if _, ok := s.Settings[k]; ok {
				continue
			}
			if v, ok := e.Cfg.File(k); ok {
				if s.Settings == nil {
					s.Settings = map[string]string{}
				}
				s.Settings[k], added = v, true
			}
		}
		return added
	}
	if !add(s) {
		return
	}
	if err := e.update(s.Name, s.Terminal, func(s *Session) { add(s) }); err != nil {
		fmt.Fprintf(e.Err, "%s: cannot record the settings of %s: %v\n", launcherCmd, s.Name, err)
	}
}

func (opencodeEngine) revive(e *Env, s *Session, o ReviveOptions) (launch, error) {
	if o.Account != "" || o.Force {
		fmt.Fprintf(e.Out, "revive: --account and --force are ignored for %s: Claude accounts do not apply to opencode\n", s.Name)
	}
	if err := e.opencodeReady(e.opencodeSpec(s)); err != nil {
		return launch{}, Die("revive: %v — nothing changed", err)
	}
	return e.opencodeLaunch(s), nil
}

// opencodeReady is what is checked before every start of opencode, a revive's too, while an old
// terminal still stands: the config, the plugins and the version.
func (e *Env) opencodeReady(spec engine.LaunchSpec) error {
	if _, err := (opencode.Engine{}).Launch(spec); err != nil {
		return err
	}
	if err := e.installPlugins(); err != nil {
		return err
	}
	ctx, cancel := e.ctx()
	defer cancel()
	// The engine finds its plugin through HIVE_DIR, whose default is today's hive's.
	os.Setenv("HIVE_DIR", e.Machine.Dir)
	return opencode.Engine{}.Check(ctx)
}

// opencodeIDs are a new drone's session id and the message id of its brief, in opencode's form:
// the time (counted down for sessions, so that the newest sorts first), then random. opencode
// takes both from its client and answers a repeat with what it has, so a start that was cut short
// anywhere is simply done again.
func opencodeIDs(now time.Time) (session, prompt string) {
	id := func(t uint64) string {
		var b [7]byte
		rand.Read(b[:])
		return fmt.Sprintf("%012x%x", t&(1<<48-1), b)
	}
	t := uint64(now.UnixMilli())<<12 | 1
	return "ses_" + id(^t), "msg_" + id(t)
}

func (e *Env) opencodeLaunch(s *Session) launch {
	return e.launcher(s, "opencode, "+s.Model)
}

// launcher is a terminal that runs DroneRun.
func (e *Env) launcher(s *Session, where string) launch {
	s.Argv = []string{e.Exe, launcherCmd, s.Name}
	return launch{argv: s.Argv, where: where}
}

// opencodeSpec is what today's engine builds a drone's config from.
func (e *Env) opencodeSpec(s *Session) engine.LaunchSpec {
	conf := e.setting(s)
	tools, _ := conf("HIVE_DRONE_DISALLOWED_TOOLS")
	sid := s.SessionID
	if !s.Briefed { // the plugin makes the session, or shows the one it made before it was cut short
		sid = ""
	}
	return engine.LaunchSpec{
		Drone: s.Name, Front: e.Front.Label(), HiveDir: e.Machine.Dir, DroneDir: e.Front.DroneDir(s.Name),
		Cwd: s.Cwd, SessionID: sid, Model: s.Model, Home: e.Machine.Home, HiveBin: e.Exe,
		DisallowedTools: strings.FieldsFunc(tools, func(r rune) bool { return r == ',' || r == ' ' }),
		Conf:            conf,
	}
}

// installPlugins writes both plugins under HIVE_DIR, like the settings files of Claude Code
// drones: on every start, so they are always this binary's.
func (e *Env) installPlugins() error {
	if _, err := opencode.InstallPlugin(e.Machine.Dir); err != nil {
		return err
	}
	dir := filepath.Join(e.Machine.Dir, tuiPluginDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, n := range []string{"tui.ts", "package.json"} {
		b, _ := tuiPlugin.ReadFile("opencode/" + n)
		if err := tmpfile.Write(filepath.Join(dir, n), "."+n+".", b, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// DroneRun is the program of an opencode or codex drone's terminal (for codex: codexRun). It tells
// the core how to bring the terminal back (OSC 7577) and becomes opencode, in the same process. The
// command it reports is itself: whether the brief is still to be handed over is read from meta.json
// at each start, so the report holds before opencode has made the session. opencode drops the
// core's report token from its environment on purpose; here it never gets that far.
func (e *Env) DroneRun(name string) error {
	s, err := e.recorded(name, e.Getenv("HC_TERMINAL_ID"))
	if err != nil {
		return err
	}
	if s.Engine == EngineCodex {
		return e.codexRun(s)
	}
	if s.Engine != EngineOpencode {
		return Die("%s: drone %s runs on %s, which needs no launcher", launcherCmd, name, s.engineName())
	}
	bin, err := exec.LookPath("opencode")
	if err != nil {
		return Die("%s: opencode is not on PATH", launcherCmd)
	}
	spec := e.opencodeSpec(s)
	if err := writePrompt(filepath.Join(spec.DroneDir, opencode.ProtocolFile), e.dronePrompt(name)); err != nil {
		return Die("%s: cannot write the protocol of %s: %v", launcherCmd, name, err)
	}
	l, err := opencode.Engine{}.Launch(spec)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	e.recordUsed(s, opencodeSettings)
	plugins, _ := json.Marshal(map[string][]string{"plugins": {filepath.Join(e.Machine.Dir, tuiPluginDir)}})
	env := processEnv()
	maps.Copy(env, l.Env)
	briefed := ""
	if s.Briefed {
		briefed = "1"
	}
	maps.Copy(env, map[string]string{
		"OPENCODE_CLI_CONFIG_CONTENT": string(jsontext.Value(plugins)),
		"HC_HIVE_PROMPT":              s.Prompt,
		"HC_HIVE_MODEL":               s.Model,
		"HC_HIVE_SESSION":             s.SessionID,
		"HC_HIVE_PROMPT_ID":           s.PromptID,
		"HC_HIVE_BRIEFED":             briefed,
	})
	e.reportLauncher(s, env)
	return Die("%s: cannot run opencode: %v", launcherCmd, syscall.Exec(bin, append([]string{"opencode"}, l.Argv...), environ(env)))
}

// reportLauncher tells the core that this process, the launcher, brings s's terminal back, and
// takes the core's report token out of env.
func (e *Env) reportLauncher(s *Session, env map[string]string) {
	if token := env["OSC7577_TOKEN"]; token != "" {
		if frame, ok := oscResume(os.Getpid(), e.Now().Unix(), s.Argv, s.Cwd, token); ok {
			io.WriteString(os.Stdout, frame)
		}
		delete(env, "OSC7577_TOKEN")
	}
}

func processEnv() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	return env
}

func environ(env map[string]string) []string {
	var out []string
	for _, k := range slices.Sorted(maps.Keys(env)) {
		out = append(out, k+"="+env[k])
	}
	return out
}

// recorded is drone name's record once it names terminal: the start or revive that made the
// terminal writes it a moment after the terminal runs.
func (e *Env) recorded(name, terminal string) (*Session, error) {
	for until := time.Now().Add(15 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if s, err := e.drone(name); err == nil && s != nil && terminal != "" && s.Terminal == terminal {
			return s, nil
		}
		if time.Now().After(until) {
			return nil, Die("%s: drone %s is not recorded in terminal %q", launcherCmd, name, terminal)
		}
	}
}

// droneEvent is the hook of an opencode drone's plugins and of a codex drone: a turn's end or
// failure becomes the letter a Claude Code drone's Stop hook sends, a needed decision a letter of
// its own, "briefed" records that opencode has the brief, and codex's session-start its thread. An
// event of a terminal the drone has left counts for nothing. The exit code is 1 only for a record
// that could not be written.
func (e *Env) droneEvent(name string, args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) == 0 {
		return 0
	}
	terminal := e.Getenv("HC_TERMINAL_ID")
	if args[0] == "briefed" {
		if e.update(name, terminal, func(s *Session) { s.Briefed = true }) != nil {
			return 1
		}
		return 0
	}
	s, err := e.drone(name)
	if err != nil || s == nil || s.Terminal != terminal {
		return 0
	}
	var eng engine.Engine = opencode.Engine{}
	if s.Engine == EngineCodex {
		eng = codex.Engine{}
	}
	ev, ok, err := eng.ParseEvent(engine.HookKind(args[0]), stdin)
	if err != nil || !ok {
		return 0
	}
	switch ev.Kind {
	case engine.SessionStarted:
		// The session opencode's plugin names is not looked at: its id is task's.
		if s.Engine == EngineCodex && ev.SessionID != "" && e.update(name, terminal, func(s *Session) { s.SessionID = ev.SessionID }) != nil {
			return 1
		}
	case engine.TurnEnded:
		if h, ok := eng.(engine.TurnHolder); ok && ev.Tokens > 0 {
			if why := hooks.GuardTurn(&hooks.Env{Cfg: e.Cfg}, e.Front.DroneDir(name), int64(ev.Tokens), ev.Continued); why != "" {
				fmt.Fprintln(stdout, h.HoldTurn(why))
				return 0
			}
		}
		e.turnLetter(name, false, "")
	case engine.TurnFailed:
		why := ev.Message
		if ev.SessionID == "" { // the TUI plugin's: the brief never got in
			why += fmt.Sprintf("\nIts brief did not run. To try the same again: hc-hive revive %s. With another model or brief: hc kill %s, then hc-hive task %s <brief> --model <provider>/<model>", name, name, name)
		}
		e.turnLetter(name, true, why)
	case engine.Decision:
		subject := "needs a decision: " + cut(strings.Join(strings.Fields(ev.Message), " "), 160)
		if _, err := mail.Put(e.Front.Mailbox("coord"), mail.Letter{From: name, To: "coord", Kind: "decision", Subject: subject, Body: ev.Message}); err == nil {
			e.unheard(name, subject)
		}
	}
	return 0
}
