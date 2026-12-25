package hive

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/hc/core"
)

// The coordinator on opencode. Its launcher makes the session before opencode's screen is there: a
// session made later would have to be shown, and what a person types just then would be lost. What
// Claude Code does with hooks is done by one plugin (opencode/coord): its TUI half hands over the
// letters, its server half has the reminders, the compactions and the context guard.

// opencodeCoordSettings are the settings an opencode coordinator is started with.
var opencodeCoordSettings = []string{"HIVE_OPENCODE_RULES"}

var errNoCoordModel = Die("coord-start: an opencode coordinator needs a model: --model <provider>/<model> — nothing started")

func (opencodeEngine) coordCheck(e *Env, o *LaunchOptions) error {
	if len(o.Extra) > 0 {
		return Die("coord-start: the arguments after -- are Claude Code's; an opencode coordinator takes none — nothing started")
	}
	if o.RemoteControl != "" {
		fmt.Fprintln(e.Out, "coord-start: --remote-control is ignored: only Claude Code has it")
		o.RemoteControl = ""
	}
	model := o.Model
	if model == "" { // a lost one comes back on its own, which coordStart sees to
		if rec, err := readSession(e.coordPath()); err == nil && rec.engineName() == EngineOpencode {
			model = rec.Model
		}
	}
	if model == "" {
		return errNoCoordModel
	}
	spec := e.opencodeSpec(e.agentNamed("coord"), &Session{Model: model, Cwd: e.coordHome(), Settings: e.settingsNow(opencodeCoordSettings)})
	if err := e.opencodeReady(spec); err != nil {
		return Die("coord-start: %v — nothing started", err)
	}
	if err := e.opencodeKnows(model); err != nil {
		return Die("coord-start: %v — nothing started", err)
	}
	for _, w := range (opencode.Engine{}).Warnings(spec) {
		if !strings.HasPrefix(w, "herdr's opencode integration") { // the TUI hc-hive's status source
			fmt.Fprintf(e.Err, "coord-start: warning — %s\n", w)
		}
	}
	return nil
}

// opencodeKnows refuses a model opencode does not list: a coordinator would fail at its first turn.
func (e *Env) opencodeKnows(model string) error {
	ctx, cancel := e.ctx()
	defer cancel()
	cmd := exec.CommandContext(ctx, "opencode", "models", "--standalone")
	if fi, err := os.Stat(e.coordHome()); err == nil && fi.IsDir() { // a config of its own may add models
		cmd.Dir = e.coordHome()
	}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("opencode models failed (%w)", err)
	}
	name, _, _ := strings.Cut(model, "#")
	if !slices.Contains(strings.Fields(string(out)), name) {
		return fmt.Errorf("opencode knows no model %s (opencode models lists them)", name)
	}
	return nil
}

func (opencodeEngine) coordResume(_ *Env, s, old *Session, _ core.Terminal, o *LaunchOptions) bool {
	o.Model, s.Settings = cmp.Or(o.Model, old.Model), old.Settings
	return true
}

func (opencodeEngine) coordStart(e *Env, s *Session, o LaunchOptions, _ string) (launch, error) {
	if o.Model == "" { // the one on record was not lost, or is not to come back
		return launch{}, errNoCoordModel
	}
	s.Engine, s.Model = EngineOpencode, o.Model
	if s.SessionID == "" {
		s.SessionID, _ = opencodeIDs(e.Now())
	}
	now := e.settingsNow(opencodeCoordSettings)
	maps.Copy(now, s.Settings)
	s.Settings = now
	return e.launcher("coord", s, ""), nil
}

// opencodeUsage is what the plugin writes at a turn's end, in place of a transcript to read it from.
type opencodeUsage struct {
	Tokens int64 `json:"tokens"`
	Window int   `json:"window"` // 0 when opencode does not know the model's
}

// transcript warns at 80% of the model's window: the coordinator compacts at 90%.
func (opencodeEngine) transcript(e *Env) func(string) (int64, int64, bool) {
	return func(path string) (int64, int64, bool) {
		var u opencodeUsage
		if json.Unmarshal(mustRead(path), &u) != nil {
			return 0, 0, false
		}
		return u.Tokens, int64(e.Cfg.Int("HIVE_COORD_WARN_TOKENS", u.Window*8/10)), true
	}
}

func (opencodeEngine) ownerRules(e *Env, s *Session) []string {
	return opencode.Rules(e.opencodeSpec(e.agentNamed("coord"), s))
}

// runOpencodeCoord is run for the coordinator a.
func (e *Env) runOpencodeCoord(bin string, a agent, s *Session) error {
	made, err := e.importSession(bin, a, s)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	spec := e.opencodeSpec(a, s)
	if err := writePrompt(filepath.Join(a.dir, opencode.ProtocolFile), a.prompt(e)); err != nil {
		return Die("%s: cannot write the coordinator's rules: %v", launcherCmd, err)
	}
	l, err := opencode.Engine{}.Launch(spec)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	e.recordUsed(a, s, opencodeCoordSettings)
	if err := a.update(s.Terminal, func(s *Session) { s.Entered = "" }); err != nil {
		return Die("%s: cannot record the coordinator: %v", launcherCmd, err)
	}
	source := "resume"
	if made {
		source = "startup"
	}
	plugins, _ := json.Marshal(map[string][]string{"plugins": {filepath.Join(e.Machine.Dir, opencode.CoordPluginDir)}})
	env := processEnv()
	maps.Copy(env, l.Env)
	maps.Copy(env, map[string]string{
		"OPENCODE_CLI_CONFIG_CONTENT": string(plugins),
		"HC_HIVE_MODEL":               s.Model,
		"HC_HIVE_SOURCE":              source,
		"HC_HIVE_USAGE":               filepath.Join(a.dir, ".usage.json"),
		// An opencode the coordinator runs in its shell inherits all this, and is no coordinator.
		"HC_HIVE_PID": strconv.Itoa(os.Getpid()),
	})
	return e.becomeOpencode(bin, s, l.Argv, env)
}

// importSession has opencode make the session of s, empty, and reports whether it did: one that is
// there already stays as it is.
func (e *Env) importSession(bin string, a agent, s *Session) (made bool, err error) {
	model := map[string]string{}
	name, variant, _ := strings.Cut(s.Model, "#")
	model["providerID"], model["id"], _ = strings.Cut(name, "/")
	if variant != "" {
		model["variant"] = variant
	}
	now := e.Now().UnixMilli()
	b, err := json.Marshal(map[string]any{
		"info": map[string]any{
			"id": s.SessionID, "projectID": "global", "title": "hc-hive coordinator", "model": model, "cost": 0,
			"tokens":   map[string]any{"input": 0, "output": 0, "reasoning": 0, "cache": map[string]int{"read": 0, "write": 0}},
			"time":     map[string]int64{"created": now, "updated": now},
			"location": map[string]string{"directory": s.Cwd},
		},
		"messages": []any{},
	})
	if err != nil {
		return false, err
	}
	f, err := os.CreateTemp(a.dir, ".session-*.json")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = cmp.Or(err, f.Close()); err != nil {
		return false, err
	}
	ctx, cancel := e.ctx()
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "session", "import", f.Name(), "--standalone")
	cmd.Dir = s.Cwd
	out, err := cmd.CombinedOutput()
	if err != nil && !strings.Contains(string(out), "already exists") {
		return false, fmt.Errorf("opencode cannot make the coordinator's session: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return strings.Contains(string(out), "Imported session"), nil
}

// enterSession is what opencode's plugins ask before a message goes into a session: it puts the
// session on record, as the one a restart comes back to, and prints what the coordinator must be told
// there first. Asked again for the same session, it prints nothing.
func (e *Env) enterSession(p payload, stdout io.Writer) {
	source := ""
	err := e.self().update(e.Getenv("HC_TERMINAL_ID"), func(s *Session) {
		switch p.SessionID {
		case "", s.Entered:
			return
		case s.SessionID:
			source = p.Source
		default: // the person's /new, or another session they opened
			source = "clear"
		}
		s.SessionID, s.Entered = p.SessionID, p.SessionID
	})
	if err == nil {
		e.creedInject(source, stdout)
	}
}
