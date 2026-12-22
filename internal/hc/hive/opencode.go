package hive

import (
	"crypto/rand"
	"embed"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// opencodeEngine is opencode, on today's hive's engine for it: the per-drone config
// (instructions, deny list, model) and the server plugin that reports turn ends are the same.
// Its own here are the launcher (AgentRun), which reports the way back to the core, and the TUI
// plugin (opencode/drone), which hands over the brief and the letters.
type opencodeEngine struct{}

// tuiPluginDir is where the TUI plugin is written, under HIVE_DIR.
const tuiPluginDir = "engines/opencode/hc-hive-drone"

//go:embed opencode
var hcPlugins embed.FS

// opencodeSettings are the hive settings an opencode drone's config is made of. The drone's task
// resolves and records them (Session.Settings); the launcher runs in the core's environment and a
// revive in yet another one, so neither looks at its own.
var opencodeSettings = []string{"HIVE_OPENCODE_DENY", "HIVE_OPENCODE_RULES", "HIVE_DRONE_DISALLOWED_TOOLS"}

func (opencodeEngine) title() string { return "opencode" }

// waitsForBrief: the plugin hands it over and says so.
func (opencodeEngine) waitsForBrief(s *Session) bool { return s.PromptID != "" && !s.Briefed }

func (opencodeEngine) events() (engine.Engine, bool) { return opencode.Engine{}, false }

// runsLauncher reports whether a command line is an opencode or codex agent's: the launcher, or
// the opencode it becomes.
func runsLauncher(argv []string) bool {
	return len(argv) > 0 && filepath.Base(argv[0]) == "opencode" || len(argv) == 3 && argv[1] == launcherCmd
}

// launcherCmd is the hidden command an agent's terminal runs for an engine that cannot report its
// own way back (AgentRun).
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
	return nil
}

func (opencodeEngine) ready(e *Env, name string, o TaskOptions) error {
	spec := e.opencodeSpec(e.agentNamed(name), &Session{Model: o.Model, Cwd: cwdOr(o.Cwd), Settings: opencodeEngine{}.settings(e)})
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

// settingsNow are those of keys that this process's environment or hive.conf sets; in an outpost those
// the coordinator's side found.
func (e *Env) settingsNow(keys []string) map[string]string {
	if e.sent != nil {
		return e.sent
	}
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

// recordUsed adds to s, the record of a, those of keys it lacks and hive.conf sets: this start uses
// them, and a later task is compared with what the drone runs on. Called once the engine's check has
// passed: the record wins over hive.conf, so a refused value in it could not be corrected there. A
// record that cannot be written does not hold up the start.
func (e *Env) recordUsed(a agent, s *Session, keys []string) {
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
	if err := a.update(s.Terminal, func(s *Session) { add(s) }); err != nil {
		fmt.Fprintf(e.Err, "%s: cannot record the settings of %s: %v\n", launcherCmd, a.name, err)
	}
}

func (opencodeEngine) revive(e *Env, s *Session, o ReviveOptions) (launch, error) {
	if o.Account != "" || o.Force {
		fmt.Fprintf(e.Out, "revive: --account and --force are ignored for %s: Claude accounts do not apply to opencode\n", s.Name)
	}
	if err := e.opencodeReady(e.opencodeSpec(e.agentNamed(s.Name), s)); err != nil {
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
	return e.launcher(s.Name, s, "opencode, "+s.Model)
}

// launcher is a terminal that runs AgentRun for the agent called name, s on record.
func (e *Env) launcher(name string, s *Session, where string) launch {
	s.Argv = []string{e.Exe, launcherCmd, name}
	return launch{argv: s.Argv, where: where}
}

// opencodeSpec is what today's engine builds the config of agent a, s on record, from.
func (e *Env) opencodeSpec(a agent, s *Session) engine.LaunchSpec {
	conf := e.setting(s)
	if a.coord { // no deny list, no tool taken away
		return engine.LaunchSpec{
			Drone: a.name, Front: e.Front.Label(), HiveDir: e.Machine.Dir, DroneDir: a.dir, Coordinator: true,
			Cwd: s.Cwd, SessionID: s.SessionID, Model: s.Model, Home: e.Machine.Home, HiveBin: e.Exe, Conf: conf,
		}
	}
	tools, _ := conf("HIVE_DRONE_DISALLOWED_TOOLS")
	sid := s.SessionID
	if !s.Briefed { // the plugin makes the session, or shows the one it made before it was cut short
		sid = ""
	}
	return engine.LaunchSpec{
		Drone: a.name, Front: e.Front.Label(), HiveDir: e.Machine.Dir, DroneDir: a.dir,
		Cwd: s.Cwd, SessionID: sid, Model: s.Model, Home: e.Machine.Home, HiveBin: e.Exe,
		DisallowedTools: strings.FieldsFunc(tools, func(r rune) bool { return r == ',' || r == ' ' }),
		Conf:            conf,
	}
}

// installPlugins writes the plugins under HIVE_DIR, like the settings files of Claude Code
// drones: on every start, so they are always this binary's.
func (e *Env) installPlugins() error {
	if _, err := opencode.InstallPlugin(e.Machine.Dir); err != nil {
		return err
	}
	// Each plugin finds hook.ts beside it.
	for dir, from := range map[string]string{tuiPluginDir: "drone", opencode.CoordPluginDir: "coord"} {
		dir = filepath.Join(e.Machine.Dir, dir)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		files, _ := fs.Glob(hcPlugins, "opencode/"+from+"/*")
		for _, f := range append(files, "opencode/hook.ts") {
			b, _ := hcPlugins.ReadFile(f)
			if err := tmpfile.Write(filepath.Join(dir, path.Base(f)), "."+path.Base(f)+".", b, 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// AgentRun is the program of an opencode or codex agent's terminal: a drone's, or the coordinator's
// ("coord"). It tells the core how to bring the terminal back (OSC 7577) and runs the agent. The
// command it reports is itself: what the agent goes on with is read from the record at each start.
func (e *Env) AgentRun(name string) error {
	e.claimStart(name)
	a := e.agentNamed(name)
	s, err := a.recorded(e.Getenv("HC_TERMINAL_ID"))
	if err != nil {
		return err
	}
	eng, err := engineNamed(s.Engine)
	if err != nil {
		return err
	}
	l, ok := eng.(launcherEngine)
	if !ok {
		return Die("%s: %s runs on %s, which needs no launcher", launcherCmd, name, s.engineName())
	}
	return l.run(e, a, s)
}

// run becomes opencode, in the same process. Whether the brief is still to be handed over is read
// from meta.json, so the report to the core holds before opencode has made the session. opencode
// drops the core's report token from its environment on purpose; here it never gets that far.
func (opencodeEngine) run(e *Env, a agent, s *Session) error {
	bin, err := exec.LookPath("opencode")
	if err != nil {
		return Die("%s: opencode is not on PATH", launcherCmd)
	}
	if a.coord {
		return e.runOpencodeCoord(bin, a, s)
	}
	spec := e.opencodeSpec(a, s)
	if err := writePrompt(filepath.Join(spec.DroneDir, opencode.ProtocolFile), a.prompt(e)); err != nil {
		return Die("%s: cannot write the protocol of %s: %v", launcherCmd, a.name, err)
	}
	l, err := opencode.Engine{}.Launch(spec)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	e.recordUsed(a, s, opencodeSettings)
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
	return e.becomeOpencode(bin, s, l.Argv, env)
}

// becomeOpencode reports the launcher to the core and turns it into opencode.
func (e *Env) becomeOpencode(bin string, s *Session, argv []string, env map[string]string) error {
	e.reportLauncher(s, env)
	return Die("%s: cannot run opencode: %v", launcherCmd, syscall.Exec(bin, append([]string{"opencode"}, argv...), environ(env)))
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

// droneEvent is the hook of an opencode drone's plugins and of a codex drone: a turn's end or
// failure becomes the letter a Claude Code drone's Stop hook sends, a needed decision a letter of
// its own, "briefed" records that opencode has the brief, and codex's session-start its thread. An
// event of a terminal the drone has left counts for nothing. The exit code is 1 only for a record
// that could not be written.
func (e *Env) droneEvent(name string, args []string, stdin io.Reader, stdout io.Writer) int {
	if len(args) == 0 {
		return 0
	}
	a, terminal := e.agentNamed(name), e.Getenv("HC_TERMINAL_ID")
	if args[0] == "briefed" {
		if a.update(terminal, func(s *Session) { s.Briefed = true }) != nil {
			return 1
		}
		return 0
	}
	s, err := e.drone(name)
	if err != nil || s == nil || s.Terminal != terminal {
		return 0
	}
	de, err := engineNamed(s.Engine)
	if err != nil {
		return 0
	}
	eng, namesSession := de.events()
	if eng == nil {
		return 0
	}
	ev, ok, err := eng.ParseEvent(engine.HookKind(args[0]), stdin)
	if err != nil || !ok {
		return 0
	}
	switch ev.Kind {
	case engine.SessionStarted:
		if namesSession && ev.SessionID != "" && a.update(terminal, func(s *Session) { s.SessionID = ev.SessionID }) != nil {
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
			why += fmt.Sprintf("\nIts brief did not run. To try the same again: hc-hive revive %s. With another model or brief: hc kill %s, then hc-hive task %s <brief> --model <provider>/<model>", name, e.killName(name), name)
		}
		e.turnLetter(name, true, why)
	case engine.Decision:
		subject := "needs a decision: " + cut(strings.Join(strings.Fields(ev.Message), " "), 160)
		if e.tellCoord(name, "decision", subject, ev.Message) {
			e.unheard(name, subject)
		}
	}
	return 0
}
