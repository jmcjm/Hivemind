package opencode

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// ProtocolFile is the drone's swarm protocol, written by Prepare and listed first in the
// instructions opencode loads into the system prompt.
const ProtocolFile = "protocol.md"

// PluginDir is where hive install puts the hive-drone plugin, under HIVE_DIR.
const PluginDir = "engines/opencode/hive-drone"

// CoordPluginDir is where hc-hive puts its coordinator's plugin, under HIVE_DIR.
const CoordPluginDir = "engines/opencode/hc-hive-coord"

// DefaultDeny are the shell commands an opencode drone is refused outright, a seatbelt under the
// brief's boundaries: pushing, editing pull requests and the destructive git commands. Patterns
// are opencode's globs ('*' is any text); HIVE_OPENCODE_DENY adds more (comma list). Each goes
// into the config through DenyGlobs.
var DefaultDeny = []string{"git push*", "gh pr *", "gh api*", "git reset --hard*", "git clean -f*", "git checkout --*"}

// DenyGlobs is each deny pattern in the forms opencode needs to see through. opencode matches a
// glob against the whole text of every simple command as written, so `git push*` alone misses
// `git -C /r push`, `/usr/bin/git push`, `env X=1 git push`, `sudo git push` and
// `bash -c 'git push'`. Every pattern also goes in with any text and a space, a '/', a ' or a "
// before it, and a git or gh one with global options (`git -* push*`) between the program and
// the subcommand. The price: a git command with a global option and " push" later on, as in
// `git -C /r commit -m 'fix push'`, is refused too. A program name in quotes (`"git" push`)
// still gets through; codex's deny hook, which parses the command, does not let it.
func DenyGlobs(pats []string) []string {
	var out []string
	add := func(g string) {
		if !contains(out, g) {
			out = append(out, g)
		}
	}
	for _, p := range pats {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		forms := []string{p}
		for _, prog := range []string{"git ", "gh "} {
			if rest, ok := strings.CutPrefix(p, prog); ok && !strings.HasPrefix(rest, "-") {
				forms = append(forms, prog+"-* "+rest)
			}
		}
		for _, f := range forms {
			add(f)
			if !strings.HasPrefix(f, "*") {
				for _, before := range []string{"* ", "*/", "*'", `*"`} {
					add(before + f)
				}
			}
		}
	}
	return out
}

// toolKeys maps a tool name of HIVE_DRONE_DISALLOWED_TOOLS (Claude Code's names, shared by every
// drone of a machine, or opencode's own) to opencode's permission key. An empty key is a tool
// opencode has no counterpart of: nothing to take away.
var toolKeys = map[string]string{
	"Agent": "task", "Task": "task",
	"WebFetch": "webfetch", "WebSearch": "websearch",
	"AskUserQuestion": "question",
	"Bash":            "bash",
	"Edit":            "edit", "MultiEdit": "edit", "Write": "edit", "NotebookEdit": "edit",
	"Read": "read", "Grep": "grep", "Glob": "glob",
	"TodoWrite": "todowrite", "Skill": "skill",
	"PushNotification": "",
	"bash":             "bash", "task": "task", "edit": "edit", "read": "read", "glob": "glob", "grep": "grep",
	"list": "list", "webfetch": "webfetch", "websearch": "websearch", "question": "question",
	"skill": "skill", "todowrite": "todowrite", "external_directory": "external_directory",
	"browser": "browser", "apply_patch": "apply_patch",
}

// Prepare writes the swarm protocol to <drone dir>/protocol.md. It is rewritten on every spawn,
// revive and move, so a moved drone's protocol names its new front. It also stages herdr's
// opencode TUI plugin unless the user installed the integration; a drone starts without it when
// that fails, and Warnings says so.
func (Engine) Prepare(ctx context.Context, s engine.LaunchSpec) error {
	if !globalTUI(s.Home) {
		stageTUI(ctx, s.HiveDir)
	}
	p := filepath.Join(s.DroneDir, ProtocolFile)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(s.SystemPrompt+"\n"), 0o644); err != nil {
		return fmt.Errorf("cannot write %s", p)
	}
	if err := os.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("cannot write %s", p)
	}
	return nil
}

// Launch is `opencode --standalone --auto [--session <id>]` and the pane's environment.
//
//   - --standalone: a private server per drone. Without it opencode attaches to the user's
//     background service, which carries neither the drone's environment nor its config.
//   - --auto approves what is not explicitly denied; the deny rules of the config still hold.
//   - --session resumes the drone's session on revive and move. A new drone starts without it:
//     opencode makes the session at the first prompt, and the plugin reports its id.
//
// The drone's config goes through OPENCODE_CONFIG_CONTENT, layered over the user's own (their
// providers, credentials and MCP servers stay). opencode's implicit load of ~/.claude/CLAUDE.md
// and of a project CLAUDE.md is off: the rules files a drone gets are the ones listed here.
func (Engine) Launch(s engine.LaunchSpec) (engine.Launch, error) {
	if s.Model != "" && !ValidModel(s.Model) {
		return engine.Launch{}, fmt.Errorf("model '%s' rejected: opencode takes <provider>/<model>", s.Model)
	}
	deny, err := denyTools(s.DisallowedTools)
	if err != nil {
		return engine.Launch{}, err
	}
	cfg, err := config(s, deny)
	if err != nil {
		return engine.Launch{}, err
	}
	env := map[string]string{
		"HIVE_DIR":                            s.HiveDir,
		"HIVE_FRONT":                          s.Front,
		"OPENCODE_CONFIG_CONTENT":             cfg,
		"OPENCODE_DISABLE_AUTOUPDATE":         "1",
		"OPENCODE_DISABLE_CLAUDE_CODE_PROMPT": "1",
	}
	if !s.Coordinator { // the hooks take whoever has it for a drone
		env["HIVE_DRONE"] = s.Drone
	}
	// The plugin calls hive back by path: the pane's PATH is the herdr server's.
	if s.HiveBin != "" {
		env["HIVE_BIN"] = s.HiveBin
	}
	if s.CoordPane != "" {
		env["HIVE_COORD_PANE"] = s.CoordPane
	}
	if c := cliConfig(s); c != "" {
		env["OPENCODE_CLI_CONFIG_CONTENT"] = c
	}
	if s.TmpDir != "" {
		env["TMPDIR"] = s.TmpDir
	}
	argv := []string{"--standalone", "--auto"}
	if s.SessionID != "" {
		argv = append(argv, "--session", s.SessionID)
	}
	return engine.Launch{Argv: argv, Env: env}, nil
}

// denyTools maps the disallowed tools to opencode permission keys; a name with no mapping is an
// error, because a seatbelt that silently is not there is worse than none.
func denyTools(tools []string) ([]string, error) {
	var out []string
	for _, t := range tools {
		k, ok := toolKeys[t]
		if !ok {
			return nil, fmt.Errorf("HIVE_DRONE_DISALLOWED_TOOLS: opencode has no tool '%s' to take away — name tools opencode knows (or Claude Code's Agent, Task, WebFetch, WebSearch, Bash, Edit, Write, Read, Grep, Glob, TodoWrite, Skill, PushNotification)", t)
		}
		if k != "" && !contains(out, k) {
			out = append(out, k)
		}
	}
	return out, nil
}

// Rules are the instruction files a drone gets besides its protocol, in this order: the owner's
// rules (HIVE_OPENCODE_RULES, a comma list; default ~/.claude/CLAUDE.md, the global file a claude
// drone on the default account reads), then the project's CLAUDE.md and CLAUDE.local.md from the
// root down to the drone's cwd, which Claude Code reads and opencode no longer does once its
// implicit CLAUDE.md load is off. Files that do not exist are left out.
func Rules(s engine.LaunchSpec) []string {
	var out []string
	add := func(p string) {
		if p == "" || contains(out, p) {
			return
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			out = append(out, p)
		}
	}
	if v, ok := s.Setting("HIVE_OPENCODE_RULES"); ok {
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

// config is the drone's opencode config as one line of JSON, keys in a fixed order. The order of
// the bash rules matters to opencode (the last matching rule wins): allow everything, then deny.
func config(s engine.LaunchSpec, deny []string) (string, error) {
	var buf bytes.Buffer
	enc := jsontext.NewEncoder(&buf, jsontext.EscapeForHTML(false))
	str := func(v string) jsontext.Token { return jsontext.String(v) }
	var toks []jsontext.Token
	add := func(t ...jsontext.Token) { toks = append(toks, t...) }

	add(jsontext.BeginObject)
	plugin := filepath.Join(s.HiveDir, PluginDir)
	if s.Coordinator {
		plugin = filepath.Join(s.HiveDir, CoordPluginDir)
	}
	if fi, err := os.Stat(plugin); err == nil && fi.IsDir() {
		add(str("plugins"), jsontext.BeginArray, str(plugin), jsontext.EndArray)
	}
	add(str("instructions"), jsontext.BeginArray, str(filepath.Join(s.DroneDir, ProtocolFile)))
	for _, r := range Rules(s) {
		add(str(r))
	}
	add(jsontext.EndArray)
	if s.Model != "" {
		add(str("model"), str(s.Model))
	}
	if s.Coordinator {
		coordConfig(add)
	} else {
		droneConfig(s, deny, add)
	}
	add(str("autoupdate"), jsontext.False)
	add(jsontext.EndObject)
	for _, t := range toks {
		if err := enc.WriteToken(t); err != nil {
			return "", err
		}
	}
	return strings.TrimRight(buf.String(), "\n"), nil
}

// coordConfig is a coordinator's own part of the config. Nothing is denied to it, and a person sits at
// it for the question tool. It compacts at 90% of the model's window, from what is there at that moment:
// a summary written ahead would miss the state saved when the guard asked for it.
func coordConfig(add func(...jsontext.Token)) {
	add(jsontext.String("compaction"), jsontext.BeginObject,
		jsontext.String("auto"), jsontext.True,
		jsontext.String("background"), jsontext.False,
		jsontext.String("buffer"), jsontext.String("10%"),
		jsontext.EndObject)
}

// droneConfig is a drone's: what it is denied, and no compaction.
func droneConfig(s engine.LaunchSpec, deny []string, add func(...jsontext.Token)) {
	str := func(v string) jsontext.Token { return jsontext.String(v) }
	add(str("permission"), jsontext.BeginObject, str("bash"))
	if contains(deny, "bash") {
		// No shell at all: one deny for every command.
		add(str("deny"))
	} else {
		add(jsontext.BeginObject, str("*"), str("allow"))
		pats := append([]string{}, DefaultDeny...)
		if v, ok := s.Setting("HIVE_OPENCODE_DENY"); ok {
			for _, p := range strings.Split(v, ",") {
				if p = strings.TrimSpace(p); p != "" && !contains(pats, p) {
					pats = append(pats, p)
				}
			}
		}
		for _, p := range DenyGlobs(pats) {
			add(str(p), str("deny"))
		}
		add(jsontext.EndObject)
	}
	// The question tool would leave a drone waiting on a dialog nobody watches: it reports
	// blockers by mail instead.
	keys := []string{"question"}
	for _, k := range deny {
		if k != "bash" && !contains(keys, k) {
			keys = append(keys, k)
		}
	}
	for _, k := range keys {
		add(str(k), str("deny"))
	}
	add(jsontext.EndObject)
	// Claude drones run without auto-compaction; so do these.
	add(str("compaction"), jsontext.BeginObject, str("auto"), jsontext.False, jsontext.EndObject)
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
