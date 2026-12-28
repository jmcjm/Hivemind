package hive

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jmcjm/Hivemind/internal/shquote"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// An ear waits until mail comes, so its timeout is a week: one that runs out is armed again by
// the next event it is installed for.
const earTimeout = 7 * 24 * 3600

type hookDef struct {
	event, command string
	async          bool
	timeout        int
}

// What Claude Code shows for an ear's wake-up: the line in the terminal (its default, "Stop hook
// feedback", reads as an error of the event that armed the ear) and the prefix of the reminder the
// model gets.
const (
	earSummary = "hc-hive: swarm mail"
	earMessage = "Swarm mail arrived (hc-hive), not an error of this hook:"
)

// resumeHooks report to the core how to resume the session (OSC 7577): when it starts or is
// resumed, when a prompt makes the transcript that --resume needs, and at a turn's end: a turn a
// hook woke submits no prompt, and --session-id is refused once the session has a transcript.
func (e *Env) resumeHooks() []hookDef {
	r := e.hookCommand("resume")
	return []hookDef{{"SessionStart", r, false, 10}, {"UserPromptSubmit", r, false, 10}, {"Stop", r, false, 10}}
}

// CoordHooks are the coordinator's: its ear on every event that can end or start a stretch of
// listening (the end of a turn, a failed one, a prompt, a tool call in a long turn, a new or
// resumed session), and the resume report.
func (e *Env) coordHooks() []hookDef {
	ear := e.hookCommand("coord-ear")
	out := e.resumeHooks()
	for _, ev := range []string{"SessionStart", "Stop", "StopFailure", "UserPromptSubmit", "PostToolUse"} {
		out = append(out, hookDef{ev, ear, true, earTimeout})
	}
	return append(out,
		hookDef{"Stop", e.hookCommand("coord-guard"), false, 15},
		hookDef{"UserPromptSubmit", e.hookCommand("coord-prompt"), false, 10},
		hookDef{"PreCompact", e.hookCommand("coord-compact"), false, 15},
		hookDef{"SessionStart", e.hookCommand("coord-creed"), false, 15},
	)
}

// droneHooks are a drone's: the letter to the coordinator at the end of every turn, a failed one
// included, the ear on the same events as the coordinator's (a tool call re-arms it mid-turn, so
// a letter is told after the next tool call, not at the turn's end), and the resume report.
func (e *Env) droneHooks() []hookDef {
	ear := e.hookCommand("drone-ear")
	out := append(e.resumeHooks(),
		hookDef{"Stop", e.hookCommand("drone-stop"), false, 30},
		hookDef{"StopFailure", e.hookCommand("drone-stop"), false, 30},
	)
	for _, ev := range []string{"SessionStart", "Stop", "StopFailure", "UserPromptSubmit", "PostToolUse"} {
		out = append(out, hookDef{ev, ear, true, earTimeout})
	}
	return out
}

func (e *Env) hookCommand(name string) string { return shquote.Quote(e.Exe) + " hook " + name }

// settingsJSON is a Claude Code settings file: the hooks, beside the settings in top.
func settingsJSON(top map[string]any, hooks []hookDef) []byte {
	type hook struct {
		Type          string `json:"type"`
		Command       string `json:"command"`
		AsyncRewake   bool   `json:"asyncRewake,omitempty"`
		RewakeSummary string `json:"rewakeSummary,omitempty"`
		RewakeMessage string `json:"rewakeMessage,omitempty"`
		Timeout       int    `json:"timeout"`
	}
	type group struct {
		Matcher string `json:"matcher"`
		Hooks   []hook `json:"hooks"`
	}
	byEvent := map[string][]group{}
	for _, h := range hooks {
		hk := hook{Type: "command", Command: h.command, AsyncRewake: h.async, Timeout: h.timeout}
		if h.async {
			hk.RewakeSummary, hk.RewakeMessage = earSummary, earMessage
		}
		byEvent[h.event] = append(byEvent[h.event], group{"*", []hook{hk}})
	}
	doc := map[string]any{"hooks": byEvent}
	for k, v := range top {
		doc[k] = v
	}
	out, _ := json.Marshal(doc, json.Deterministic(true), jsontext.WithIndent("  "))
	return append(out, '\n')
}

// writePrompt writes a session's system prompt addition to path, for --append-system-prompt-file.
func writePrompt(path, text string) error {
	return tmpfile.Write(path, filepath.Base(path)+".", []byte(text+"\n"), 0o644)
}

// writeSettings writes HIVE_DIR/<role>-settings.json and returns its path. It is rewritten on
// every start, so a moved hc-hive binary is followed.
func (e *Env) writeSettings(role string) (string, error) {
	hooks, top := e.droneHooks(), map[string]any(nil)
	if role == RoleCoord {
		hooks, top = e.coordHooks(), coordSettings()
	}
	p := filepath.Join(e.Machine.Dir, role+"-settings.json")
	return p, tmpfile.Write(p, filepath.Base(p)+".", settingsJSON(top, hooks), 0o644)
}

// LaunchOptions are a start's own choices; those after Model are Claude Code's.
type LaunchOptions struct {
	// Engine is the agent to start on. "" is HIVE_ENGINE for a drone, else claude; for a coordinator
	// the engine of the one that was lost, else claude.
	Engine string
	Model  string
	// Effort is Claude Code's --effort level; empty passes none.
	Effort string
	// RemoteControl, when set, starts the session with Claude Code's Remote Control under this
	// name. Always passed with its name: a bare --remote-control would take the brief prompt
	// that follows it for the name.
	RemoteControl string
	// Extra are Claude Code flags passed through as they are, before the prompt.
	Extra []string
	// name is the session's display name. Claude Code shows it as the terminal's title, which the
	// Herdr app lists, in place of a title it makes up from the conversation.
	name string
	// Fresh starts a coordinator in a new conversation although its last one could be resumed.
	Fresh bool
	// resume continues the session claudeArgv names instead of starting it.
	resume bool
}

// claudeArgv is the command line of an hc-hive session, without the prompt. The system prompt
// addition is a file: the core refuses a resume command with a control character (a newline) in
// any word.
func claudeArgv(settings, sessionID, promptFile string, o LaunchOptions) []string {
	argv := []string{"claude", "--dangerously-skip-permissions"}
	if o.Model != "" {
		argv = append(argv, "--model", o.Model)
	}
	if o.Effort != "" {
		argv = append(argv, "--effort", o.Effort)
	}
	argv = append(argv, "--name", o.name, "--settings", settings)
	if promptFile != "" {
		argv = append(argv, "--append-system-prompt-file", promptFile)
	}
	if o.resume {
		argv = append(argv, "--resume", sessionID)
	} else {
		argv = append(argv, "--session-id", sessionID)
	}
	if o.RemoteControl != "" {
		argv = append(argv, "--remote-control", o.RemoteControl)
	}
	return append(argv, o.Extra...)
}

// launchOptions reads back the options claudeArgv made argv from, but for the session: a flag of
// Extra that names or continues one is dropped.
func launchOptions(argv []string) (o LaunchOptions) {
	rest := offAccount(argv)
	take := func(flag string) (v string) {
		if len(rest) > 1 && rest[0] == flag {
			v, rest = rest[1], rest[2:]
		}
		return v
	}
	rest = rest[min(2, len(rest)):] // claude --dangerously-skip-permissions
	o.Model = take("--model")
	o.Effort = take("--effort")
	take("--name")
	take("--settings")
	take("--append-system-prompt-file")
	take("--session-id")
	take("--resume")
	o.RemoteControl = take("--remote-control")
	extra := ResumeArgv(rest, "", "", true)
	o.Extra = extra[:len(extra)-2] // without the --resume it ends in
	o.lift()
	return o
}

// lift moves a model, effort and Remote Control name given in Extra into their own fields, where
// one given now replaces a recorded one. As on Claude Code's command line, the last one wins.
func (o *LaunchOptions) lift() {
	var rest []string
	for i := 0; i < len(o.Extra); i++ {
		flag, v, eq := strings.Cut(o.Extra[i], "=")
		field := map[string]*string{"--model": &o.Model, "--effort": &o.Effort, "--remote-control": &o.RemoteControl, "--rc": &o.RemoteControl}[flag]
		if flag == "--" {
			rest = append(rest, o.Extra[i:]...)
			break
		}
		if field == nil {
			rest = append(rest, o.Extra[i])
			continue
		}
		if !eq && i+1 < len(o.Extra) && !strings.HasPrefix(o.Extra[i+1], "-") {
			i++
			v = o.Extra[i]
		}
		*field = cmp.Or(v, *field) // Remote Control's name is optional
	}
	o.Extra = rest
}

// sessionFlag is the first of Claude Code's flags in args that picks a conversation, "" for none.
func sessionFlag(args []string) string {
	for _, a := range args {
		flag, _, _ := strings.Cut(a, "=")
		switch {
		case a == "--":
			return ""
		case slices.Contains([]string{"--resume", "--session-id", "--continue", "--fork-session", "--from-pr"}, flag),
			strings.HasPrefix(a, "-r"), strings.HasPrefix(a, "-c"):
			return a
		}
	}
	return ""
}

// withPrompt appends the positional prompt after "--", so no flag before it can take it as its
// value.
func withPrompt(argv []string, prompt string) []string {
	if prompt == "" {
		return argv
	}
	return append(append(append([]string{}, argv...), "--"), prompt)
}

// ResumeArgv is the command line that brings a session back in its conversation: the recorded
// argv (which never holds the prompt) with its session flags replaced by --resume <id>, or by
// --session-id <id> again while no transcript exists. Everything else, --settings,
// --remote-control and the system prompt included, is kept. The first prompt is sent only in the
// second case: a session without a transcript never got it.
func ResumeArgv(argv []string, sessionID, prompt string, resumable bool) []string {
	var out []string
	for i := 0; i < len(argv); i++ {
		switch a := argv[i]; {
		case a == "--session-id" || a == "--resume" || a == "-r":
			if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
			}
		case a == "--continue" || a == "-c" || a == "--fork-session",
			strings.HasPrefix(a, "--session-id="), strings.HasPrefix(a, "--resume="):
		case a == "--":
			i = len(argv) // a prompt after it is never sent twice
		default:
			out = append(out, a)
		}
	}
	if resumable {
		return append(out, "--resume", sessionID)
	}
	return withPrompt(append(out, "--session-id", sessionID), prompt)
}
