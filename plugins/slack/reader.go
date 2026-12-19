package slack

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Reader makes one set of Slack reads and returns what came back. The watch decides everything
// else in code: which message is new, whose it is, where it belongs, where the markers move. A
// reader only copies.
type Reader interface {
	Read(ctx context.Context, req ReadRequest) ReadResult
}

// ReadRequest is one set of reads.
type ReadRequest struct {
	Prompt string
	Model  string
	// Budget is how long the reads may take.
	Budget time.Duration
	// Dir is the reader's working directory: the watch's state directory.
	Dir string
	// SessionFile and StderrFile keep the reader's output and its stderr for the human who looks
	// into a failure.
	SessionFile string
	StderrFile  string
}

// ReadResult is what a reader returned.
type ReadResult struct {
	Output []byte
	// Session: Output is a recorded headless session (stream-json, one event per line), checked for
	// a connected Slack server, the reads really made and Slack's own answers to them. Otherwise
	// Output is the reader's bare answer (a replay), taken as it is.
	Session bool
	// Why the reads failed; empty when the reader ran.
	Why string
}

// Preflighter is a reader that can say, before it runs, why it must not.
type Preflighter interface {
	Preflight(work string) string
}

// The Slack MCP server of the Claude Code Slack plugin, and its tools as Claude Code names them.
const (
	slackServer = "plugin_slack_slack"
	slackTool   = "mcp__" + slackServer + "__"
)

// slackReads are the only tools the reader may call.
var slackReads = []string{slackTool + toolChannel, slackTool + toolThread}

// readerSettings are the reader's permissions. Allowed: the two Slack read tools; dontAsk refuses
// every tool not on the allow list without asking. Denied on top: every Slack tool that writes, by
// name, whole servers that could reach Slack another way (a browser, Zapier), and the built-in
// tools that could act: deny beats an allow rule inherited from the user's settings. Hooks off. They
// go in --settings, not --allowedTools: naming an MCP tool in --allowedTools pulls the schema of
// every tool of every server into the prompt.
var readerSettings = func() string {
	deny := []string{
		slackTool + "slack_send_message", slackTool + "slack_send_message_draft",
		slackTool + "slack_schedule_message", slackTool + "slack_create_canvas",
		slackTool + "slack_update_canvas", slackTool + "slack_add_reaction",
		"mcp__plugin_chrome-devtools-mcp_chrome-devtools", "mcp__plugin_playwright_playwright",
		"mcp__claude_ai_Zapier",
		"Bash", "Write", "Edit", "NotebookEdit", "WebFetch", "WebSearch", "Agent", "Task",
	}
	q := func(xs []string) string {
		var parts []string
		for _, x := range xs {
			parts = append(parts, pyjson.Quote(x, true))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return `{"disableAllHooks": true, "alwaysThinkingEnabled": false, "permissions": {"allow": ` +
		q(slackReads) + `, "deny": ` + q(deny) + `}}`
}()

// answerSchema is the shape of the reader's answer.
const answerSchema = `{"type":"object","properties":{"results":{"type":"array","items":{"type":"object","properties":{"key":{"type":"string"},"ok":{"type":"boolean"},"error":{"type":"string"},"messages":{"type":"array","items":{"type":"object","properties":{"user":{"type":"string"},"user_name":{"type":"string"},"ts":{"type":"string"},"text":{"type":"string"},"front":{"type":"string"},"reply_count":{"type":"integer"},"latest_reply":{"type":"string"}},"required":["user","ts","text"]}}},"required":["key","ok","messages"]}}},"required":["results"]}`

// prompt is the reader's task for a plan. The reader copies the messages newer than each key's
// marker ("text_after"), and of the older ones only the ts of those that head a thread (what the
// thread check needs): copying a week of a conversation on every run would cost a lot of tokens.
// A conversation without a marker is read for its marker only. A thread found in a conversation
// ("parent text too") also gets its parent's text: the letter says which thread a reply is in by
// how the parent begins. With named fronts the reader also says which front each copied message is
// about, except in a conversation whose dm line fixes its front ("front fixed").
func (p *plan) prompt() string {
	var calls []string
	for _, t := range p.Tasks {
		args := `{"channel_id": ` + pyjson.Quote(t.Channel, true)
		if t.Tool == toolChannel {
			args += `, "limit": ` + strconv.Itoa(t.Limit)
			if t.Oldest != "" {
				args += `, "oldest": ` + pyjson.Quote(t.Oldest, true)
			}
		} else {
			args += `, "message_ts": ` + pyjson.Quote(t.MessageTS, true)
		}
		args += "}"
		after := p.Last[t.Key]
		if after == "" {
			if p.Reset[t.Key] || strings.HasPrefix(t.Key, threadPrefix) {
				after = "0"
			} else {
				after = "9999999999"
			}
		}
		line := fmt.Sprintf("- key %s: %s %s; text_after %s", t.Key, t.Tool, args, after)
		if strings.HasPrefix(t.Key, autoPrefix) {
			line += "; parent text too"
		}
		if _, ok := p.DFront[t.Channel]; ok {
			line += "; front fixed"
		}
		calls = append(calls, line)
	}
	route := ""
	if len(p.Fronts) > 0 {
		routed := false
		for _, t := range p.Tasks {
			if _, ok := p.DFront[t.Channel]; !ok {
				routed = true
			}
		}
		if routed {
			list := []string{"- default: anything that fits none of the others"}
			for _, n := range sortedKeys(p.Fronts) {
				d := p.Fronts[n]
				if d == "" {
					d = n
				}
				list = append(list, "- "+n+": "+d)
			}
			route = "\nFor every message whose text you copied under a key not marked 'front fixed', also set front = the ONE front below that the message's text is about; \"default\" when it fits none of them or you are unsure. For a message without copied text leave front out.\n" +
				strings.Join(list, "\n")
		}
	}
	return "You are a read-only Slack reader. In your FIRST reply make ALL of these tool calls at once, in parallel, with exactly the arguments given (the Slack MCP read tools), and no other call:\n" +
		strings.Join(calls, "\n") + "\n\n" +
		"Then return one result per key: ok=false with the error text if its call failed. Otherwise list every message the call returned (thread replies included) whose ts is numerically greater than the key's text_after — when unsure, list it — with user = the author's user id (U...), user_name = the author's name if shown, ts = the message ts copied character for character, text = the full message text. Of the older messages list only those that head a thread, and the thread's parent (its ts is the call's message_ts) when the key says 'parent text too', with text = \"\" except for that parent. A message that heads a thread (the tool shows its replies, e.g. 'Thread: 3 replies (latest: 2026-01-31 14:05:09 CET)') also gets reply_count = the number of replies and latest_reply = the time after 'latest:' copied character for character; leave both out for other messages. Do not filter, judge, summarize or reply. Never send, schedule, draft or react." +
		route
}

// ClaudeReader reads through a headless Claude Code session with the Slack plugin's MCP server.
// The session can do nothing else: no built-in tool but ToolSearch (which loads the deferred Slack
// schemas), only the two read tools allowed, every Slack write tool and every server that could
// reach Slack another way denied, hooks off, thinking off, effort low.
type ClaudeReader struct {
	// Command is the claude executable.
	Command string
	// ConfigDir is the account's CLAUDE_CONFIG_DIR; empty with Inherit false: the default account
	// (~/.claude, no CLAUDE_CONFIG_DIR).
	ConfigDir string
	// Inherit keeps the CLAUDE_CONFIG_DIR of the watch's own environment (no account configured).
	Inherit bool
	// KillAfter is the grace after SIGTERM for a reader that ignores it.
	KillAfter time.Duration
	Home      string
	Env       []string // the environment; nil: the process's
}

func (c *ClaudeReader) env() []string {
	env := c.Env
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		// The herdr-inherited effort level would override --effort low.
		if k == "CLAUDE_CODE_EFFORT_LEVEL" || (!c.Inherit && k == "CLAUDE_CONFIG_DIR") {
			continue
		}
		out = append(out, kv)
	}
	if !c.Inherit && c.ConfigDir != "" {
		out = append(out, "CLAUDE_CONFIG_DIR="+c.ConfigDir)
	}
	return out
}

func (c *ClaudeReader) configDir() (dir string, set bool) {
	if c.Inherit {
		for _, kv := range c.env() {
			if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok && v != "" {
				return v, true
			}
		}
		return filepath.Join(c.Home, ".claude"), false
	}
	if c.ConfigDir != "" {
		return c.ConfigDir, true
	}
	return filepath.Join(c.Home, ".claude"), false
}

// Preflight refuses to run when the account's settings allow a Slack tool beyond the two reads:
// --settings adds to the user's settings, it does not replace them, so an "always allow" clicked
// for the whole Slack server in another session would open a write tool the deny list does not
// name (one the plugin adds later). The per-project rules live in the account's .claude.json, under
// the reader's working directory, compared resolved.
func (c *ClaudeReader) Preflight(work string) string {
	cfg, set := c.configDir()
	state := filepath.Join(c.Home, ".claude.json")
	if set {
		state = filepath.Join(cfg, ".claude.json")
	}
	var found []string
	allow := func(path string) {
		v := readJSONFile(path)
		perms, _ := v.Get("permissions")
		list, _ := perms.Get("allow")
		found = append(found, strings_(list)...)
	}
	for _, f := range []string{"settings.json", "settings.local.json"} {
		allow(filepath.Join(cfg, f))
		allow(filepath.Join(work, ".claude", f))
	}
	here := realpath(work)
	if projects, ok := readJSONFile(state).Get("projects"); ok && projects.Kind == pyjson.Object {
		for _, m := range projects.Obj {
			if realpath(m.Name) != here {
				continue
			}
			list, _ := m.Value.Get("allowedTools")
			found = append(found, strings_(list)...)
		}
	}
	reads := map[string]bool{}
	for _, r := range slackReads {
		reads[r] = true
	}
	bad := map[string]bool{}
	for _, r := range found {
		head, _, _ := strings.Cut(r, "(")
		switch {
		case head == "*" || head == "mcp__*" || head == "mcp__"+slackServer || head == "mcp__"+slackServer+"__*":
			bad[r] = true
		case strings.HasPrefix(r, slackTool) && !reads[head]:
			bad[r] = true
		}
	}
	if len(bad) == 0 {
		return ""
	}
	return "preflight: the user's settings allow " + strings.Join(sortedKeys(bad), " ") + " — the reader could write to Slack; remove the rule"
}

func readJSONFile(path string) *pyjson.Value {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := pyjson.Decode(b)
	if err != nil {
		return nil
	}
	return v
}

// strings_ are the string elements of a JSON array.
func strings_(v *pyjson.Value) []string {
	if v == nil || v.Kind != pyjson.Array {
		return nil
	}
	var out []string
	for _, x := range v.Arr {
		if x.Kind == pyjson.String {
			out = append(out, x.Str)
		}
	}
	return out
}

func realpath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	if r, err := filepath.EvalSymlinks(abs); err == nil {
		return r
	}
	return filepath.Clean(abs)
}

// Read runs one headless session. A reader that runs out of its budget gets SIGTERM, and SIGKILL
// KillAfter later when it ignores that, so a hung MCP shutdown still ends inside the job's time and
// the run is counted.
func (c *ClaudeReader) Read(ctx context.Context, req ReadRequest) ReadResult {
	argv := []string{"-p", "--model", req.Model, "--effort", "low",
		"--tools", "ToolSearch", "--permission-mode", "dontAsk", "--settings", readerSettings,
		"--no-session-persistence", "--output-format", "stream-json", "--verbose",
		"--json-schema", answerSchema, "--", req.Prompt}
	cmd := exec.Command(c.Command, argv...)
	cmd.Dir = req.Dir
	cmd.Env = c.env()
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out bytes.Buffer
	cmd.Stdout = &out
	errf, err := os.OpenFile(req.StderrFile, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return ReadResult{Why: "reader failed: " + err.Error()}
	}
	defer errf.Close()
	cmd.Stderr = errf
	t0 := time.Now()
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(errf, err)
		writeSession(req.SessionFile, nil)
		return ReadResult{Why: fmt.Sprintf("reader failed (rc=127): %v", err)}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	budget := time.NewTimer(req.Budget)
	defer budget.Stop()
	var kill <-chan time.Time
	var waitErr error
	timedOut, killed := false, false
	signal := func(s syscall.Signal) { _ = syscall.Kill(-cmd.Process.Pid, s) }
wait:
	for {
		select {
		case waitErr = <-done:
			break wait
		case <-budget.C:
			timedOut = true
			signal(syscall.SIGTERM)
			kill = time.After(c.KillAfter)
		case <-kill:
			killed = true
			signal(syscall.SIGKILL)
		case <-ctx.Done():
			signal(syscall.SIGKILL)
			ctx = context.Background()
		}
	}
	writeSession(req.SessionFile, out.Bytes())
	rc := exitCode(waitErr)
	if rc == 0 {
		return ReadResult{Output: out.Bytes(), Session: true}
	}
	errf.Sync()
	why := lastLine(req.StderrFile)
	took := int(time.Since(t0).Seconds())
	secs := int(req.Budget.Seconds())
	switch {
	case timedOut && killed:
		rc, why = 137, fmt.Sprintf("timed out after %d s, ignored SIGTERM, killed %d s later", secs, int(c.KillAfter.Seconds()))
	case timedOut:
		rc, why = 124, fmt.Sprintf("timed out after %d s", secs)
	case rc == 137:
		why = fmt.Sprintf("killed by SIGKILL after %d s, not by the timeout (the OOM killer?)", took)
	}
	if why != "" {
		why = ": " + why
	}
	return ReadResult{Why: fmt.Sprintf("reader failed (rc=%d)%s", rc, why)}
}

// writeSession keeps a reader's output as the shell watch kept it: trailing newlines folded into one.
func writeSession(path string, b []byte) {
	_ = os.WriteFile(path, append(bytes.TrimRight(b, "\n"), '\n'), 0o600)
}

func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return ee.ExitCode()
	}
	return 1
}

// lastLine is the last line of a file that is not blank.
func lastLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.TrimFunc(lines[i], pytext.IsSpace) != "" {
			return lines[i]
		}
	}
	return ""
}

// ReplayReader answers every read with the contents of one file: a bare answer, as a reader
// returns it, or a recorded session. For tests and for trying a conf without Slack.
type ReplayReader struct{ File string }

// Read returns the file.
func (r ReplayReader) Read(_ context.Context, _ ReadRequest) ReadResult {
	b, err := os.ReadFile(r.File)
	if err != nil {
		return ReadResult{}
	}
	return ReadResult{Output: b}
}
