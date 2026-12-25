package slack

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The tests run the watch as the job runs it, on a scratch HIVE_DIR, with the reader's answers from
// a replay file (HIVE_SLACK_REPLAY: one file answers both reads) or from recorded sessions played by
// testdata/fake-claude (the real reader's exec path). Letters are recorded instead of sent. No
// Slack, no claude, no real hc-hive directory.

const me = "UOWNER"

type env struct {
	t        *testing.T
	T        string // the scratch directory
	hive     string // HIVE_DIR
	W        string // the watch's state directory
	now      int64  // the second the case began
	vars     map[string]string
	mailLog  strings.Builder
	letters  int
	sendFail bool
	out, err string
	rc       int
	claude   string // FAKE_CLAUDE_DIR, set by recordedReader
}

func newEnv(t *testing.T) *env {
	T := t.TempDir()
	e := &env{t: t, T: T, hive: filepath.Join(T, "hive"), now: time.Now().Unix()}
	e.W = filepath.Join(e.hive, workName)
	for _, d := range []string{e.hive, filepath.Join(T, "cfg")} {
		must(t, os.MkdirAll(d, 0o755))
	}
	// The reader's account: an empty config dir, so the preflight finds no rule.
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(T, "cfg"))
	e.vars = map[string]string{"HOME": T, "HIVE_SLACK_REPLAY": filepath.Join(T, "replay.json")}
	e.conf("dm Bob D1", "self "+me, "model haiku")
	return e
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// conf writes slack-watch.conf; with a recorded reader it also names the fake claude.
func (e *env) conf(lines ...string) {
	if e.claude != "" {
		lines = append(lines, "command "+fakeClaude(e.t))
	}
	e.write(filepath.Join(e.hive, confName), strings.Join(lines, "\n")+"\n")
}

func (e *env) write(path, s string) {
	must(e.t, os.MkdirAll(filepath.Dir(path), 0o755))
	must(e.t, os.WriteFile(path, []byte(s), 0o644))
}

func (e *env) read(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func (e *env) marks(lines ...string) {
	e.write(filepath.Join(e.hive, marksName), strings.Join(lines, "\n")+"\n")
}

func (e *env) marksFile() string {
	return strings.TrimRight(e.read(filepath.Join(e.hive, marksName)), "\n")
}

func (e *env) threadState(lines ...string) {
	e.write(filepath.Join(e.W, "threads.txt"), strings.Join(lines, "\n")+"\n")
}

func (e *env) state() string { return e.read(filepath.Join(e.W, "threads.txt")) }

func (e *env) replay(s string) { e.write(filepath.Join(e.T, "replay.json"), s) }

func (e *env) front(name, desc string) {
	e.write(filepath.Join(e.hive, "fronts", name, "description"), desc+"\n")
}

// run is one run of the watch, as the job makes it; args "--dry-run" for a dry run.
func (e *env) run(args ...string) {
	var out, errb bytes.Buffer
	p := &Plugin{HiveDir: e.hive, Stdout: &out, Stderr: &errb,
		Getenv: func(k string) string { return e.vars[k] },
		Send: func(_ context.Context, from, front, to, subject, body string) error {
			if from != sender || to != "coord" {
				e.t.Errorf("letter from %q to %q", from, to)
			}
			if e.sendFail {
				return errors.New("not delivered")
			}
			fmt.Fprintf(&e.mailLog, "=== front=%s subject=%s\n%s\n", front, subject, body)
			e.letters++
			return nil
		}}
	err := p.Watch(context.Background(), len(args) > 0 && args[0] == "--dry-run")
	e.out, e.err, e.rc = out.String(), errb.String(), 0
	if err != nil {
		e.rc = 1
	}
}

func (e *env) clearMail()   { e.mailLog.Reset(); e.letters = 0 }
func (e *env) mail() string { return e.mailLog.String() }

// ts is a Slack ts sec seconds from the case's start, with micro as its fraction (default 100).
func (e *env) ts(sec int64, micro ...int) string {
	m := 100
	if len(micro) > 0 {
		m = micro[0]
	}
	return fmt.Sprintf("%d.%06d", e.now+sec, m)
}

// shown is how Slack shows a thread's latest reply.
func (e *env) shown(sec int64) string {
	return time.Unix(e.now+sec, 0).Local().Format("2006-01-02 15:04:05 MST")
}

func (e *env) has(where, what string) {
	e.t.Helper()
	if !strings.Contains(where, what) {
		e.t.Errorf("lacks: %s\n--- in:\n%s\n--- stderr:\n%s", what, where, e.err)
	}
}

func (e *env) hasnt(where, what string) {
	e.t.Helper()
	if strings.Contains(where, what) {
		e.t.Errorf("has: %s\n--- in:\n%s\n--- stderr:\n%s", what, where, e.err)
	}
}

func (e *env) eq(got, want any, what string) {
	e.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		e.t.Errorf("%s: expected %v, got %v\n--- stderr:\n%s", what, want, got, e.err)
	}
}

// checkedNow: the conversation's threads were checked by this run.
func (e *env) checkedNow() {
	e.t.Helper()
	m := regexp.MustCompile(`(?m)^CHECKED D1 (\d+)`).FindStringSubmatch(e.state())
	if m == nil {
		e.t.Errorf("no CHECKED D1:\n%s", e.state())
		return
	}
	var v int64
	fmt.Sscan(m[1], &v)
	if v < e.now || v > e.now+5 {
		e.t.Errorf("CHECKED D1 not moved to this run: %d", v)
	}
}

func (e *env) count(where, what string) int { return strings.Count(where, what) }

// countLines counts the lines starting with prefix.
func countLines(s, prefix string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

// watched: a watched conversation D1 with its marker an hour back and its threads checked 10 min
// ago.
func (e *env) watched() {
	e.marks("D1 " + e.ts(-3600))
	e.threadState("CHECKED D1 " + e.ts(-600))
}

func (e *env) planThreads() string { return e.read(filepath.Join(e.W, "plan-threads.json")) }

func fakeClaude(t *testing.T) string {
	p, err := filepath.Abs("testdata/fake-claude")
	must(t, err)
	return p
}

// recordedReader plays the sessions written with session(n, …): the Nth call of the reader prints
// session<N>.jsonl through testdata/fake-claude.
func (e *env) recordedReader() {
	e.claude = filepath.Join(e.T, "claude")
	must(e.t, os.MkdirAll(e.claude, 0o755))
	e.t.Setenv("FAKE_CLAUDE_DIR", e.claude)
	delete(e.vars, "HIVE_SLACK_REPLAY")
	// The conf names the fake reader from now on.
	c := e.read(filepath.Join(e.hive, confName))
	if !strings.Contains(c, "command ") {
		e.write(filepath.Join(e.hive, confName), c+"command "+fakeClaude(e.t)+"\n")
	}
}

func (e *env) session(n int, events ...string) {
	e.write(filepath.Join(e.claude, fmt.Sprintf("session%d.jsonl", n)), strings.Join(events, "\n")+"\n")
}

func (e *env) calls() string { return strings.TrimSpace(e.read(filepath.Join(e.claude, "calls"))) }

func (e *env) setCalls(n int) { e.write(filepath.Join(e.claude, "calls"), fmt.Sprint(n)+"\n") }

func (e *env) prompt(n int) string {
	return e.read(filepath.Join(e.claude, fmt.Sprintf("prompt%d", n)))
}

func jsonLine(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// What a real headless session prints: the init event, the reads with their ids, Slack's raw
// answers to them, and the reader's structured answer.

func evInit() string {
	return `{"type":"system","subtype":"init","mcp_servers":[{"name":"plugin:slack:slack","status":"connected"}]}`
}

func evRead(id, tool, channel string, thread ...string) string {
	in := map[string]string{"channel_id": channel}
	if len(thread) > 0 {
		in["message_ts"] = thread[0]
	}
	return jsonLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": id, "name": slackTool + tool, "input": in}}}})
}

// evText is Slack's answer to read id: JSON whose 'messages' member holds text.
func evText(id, text string) string {
	inner := jsonLine(map[string]string{"messages": text})
	return jsonLine(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": id, "content": []any{map[string]string{"type": "text", "text": inner}}}}}})
}

// evWho reads a message given as '<ts>' (by Someone, U9) or '<ts>|<name>|<user id>'.
func evWho(m string) (ts, name, user string) {
	p := strings.Split(m, "|")
	ts, name, user = p[0], "Someone", "U9"
	if len(p) > 1 && p[1] != "" {
		name = p[1]
	}
	if len(p) > 2 && p[2] != "" {
		user = p[2]
	}
	return
}

// evResult is Slack's answer to a conversation's read holding these messages, in the format the
// Slack MCP server returns: '=== Message from <name> <e-mail> (<user id>) at <time> ===' and
// 'Message TS: <ts>' over each message, every line of its text starting with '>'.
func evResult(id string, msgs ...string) string {
	text := "Channel: DM\n"
	for _, m := range msgs {
		t, n, u := evWho(m)
		text += "\n=== Message from " + n + " <x@example.com> (" + u + ") at 2026-12-06 10:00:00 CET === \nMessage TS: " + t + "\n> some text\n"
	}
	return evText(id, text)
}

// evThread is Slack's answer to a thread's read: 'From:', 'Time:' and 'Message TS:' under
// '=== THREAD PARENT MESSAGE ===' or '--- Reply N of M ---'.
func evThread(id, parent string, replies ...string) string {
	t, n, u := evWho(parent)
	text := fmt.Sprintf("=== THREAD PARENT MESSAGE ===\nFrom: %s <x@example.com> (%s)\nTime: 2026-12-01 10:00:00 CET\nMessage TS: %s\n> parent\n\n=== THREAD REPLIES (%d total) ===\n", n, u, t, len(replies))
	for i, r := range replies {
		t, n, u := evWho(r)
		text += fmt.Sprintf("\n--- Reply %d of %d ---\nFrom: %s <x@example.com> (%s)\nTime: 2026-12-06 10:00:00 CET\nMessage TS: %s\n> some text\n", i+1, len(replies), n, u, t)
	}
	return evText(id, text)
}

func evAnswer(answer string) string {
	return `{"type":"result","is_error":false,"structured_output":` + strings.ReplaceAll(answer, "\n", " ") + `}`
}
