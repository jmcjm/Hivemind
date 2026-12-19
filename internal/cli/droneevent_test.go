package cli

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// runIn is run with stdin.
func runIn(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := NewRoot(&App{Config: cfg, Herdr: herdr.Exec{}, Build: Build{Version: "v9.9.9", Commit: "abc"}})
	var out, errb bytes.Buffer
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&out)
	root.SetErr(&errb)
	code = Main(root, args, &errb)
	return code, out.String(), errb.String()
}

// eventLetters are the letters in the default front's coordinator mailbox.
func eventLetters(t *testing.T, d string) []map[string]string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(d, "mail/coord/*.json"))
	var out []map[string]string
	for _, f := range files {
		b, _ := os.ReadFile(f)
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatalf("letter %s: %s", f, err)
		}
		l := map[string]string{}
		for k, v := range m {
			if s, ok := v.(string); ok {
				l[k] = s
			}
		}
		out = append(out, l)
	}
	return out
}

// hive hook drone-event: one engine-neutral entry for every engine's turn, decision, failure and
// session start. The payload is the engine's; the letter is the core's.
func TestDroneEvent(t *testing.T) {
	rows := []struct {
		name, meta, args, payload string
		report, mute              bool
		subject, kind, body       string // the one letter expected; "" = none
		sid, transcript           string // meta after the event
		context                   string // .context after the event
	}{
		{name: "claude turn", args: "turn --engine claude", payload: `{"session_id":"S","last_assistant_message":"hi"}`,
			subject: "finished a turn (report: no report)", kind: "done"},
		{name: "claude subagent turn", args: "turn --engine claude", payload: `{"session_id":"S","agent_id":"a1"}`},
		{name: "opencode turn with report", args: "turn --engine opencode", payload: `{"message":"","session_id":"ses_x"}`, report: true,
			subject: "finished a turn (report: DONE)", kind: "done", body: "report: %D/report.md"},
		{name: "opencode decision", args: "decision --engine=opencode", payload: `{"message":"Allow edit of x?\n"}`,
			subject: "needs a decision", kind: "decision", body: "Allow edit of x?"},
		{name: "opencode failed turn", args: "failed --engine opencode", payload: `{"message":"Rate limit (429) exceeded\nretry later"}`,
			subject: "turn failed: Rate limit 429 exceeded retry later", kind: "done", body: "Rate limit (429) exceeded retry later"},
		{name: "muted", args: "turn --engine claude", payload: `{}`, mute: true},
		{name: "engine from meta", meta: `{"name":"d1","engine":"opencode"}`, args: "turn", payload: `{"subagent":true}`},
		{name: "session start", meta: `{"name":"d1","session_id":""}`, args: "session-start --engine claude",
			payload: `{"session_id":"0199-new"}`, sid: "0199-new"},
		{name: "tokens recorded while muted", args: "turn --engine stub", payload: `{"tokens":1234}`, mute: true,
			context: `{"tokens":1234,"at":`},
		{name: "unknown kind", args: "bogus --engine claude", payload: `{}`},
		{name: "unreadable payload", args: "turn --engine opencode", payload: `not json`},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			d := swarm(t)
			dd := filepath.Join(d, "drones/d1")
			os.MkdirAll(dd, 0o755)
			meta := r.meta
			if meta == "" {
				meta = `{"name":"d1"}`
			}
			os.WriteFile(filepath.Join(dd, "meta.json"), []byte(meta), 0o644)
			if r.report {
				os.WriteFile(filepath.Join(dd, "report.md"), []byte("STATUS: DONE\n"), 0o644)
			}
			if r.mute {
				os.WriteFile(filepath.Join(dd, ".mute"), nil, 0o644)
			}
			t.Setenv("HIVE_DRONE", "d1")
			code, out, _ := runIn(t, r.payload, append([]string{"hook", "drone-event"}, strings.Fields(r.args)...)...)
			if code != 0 || out != "" {
				t.Fatalf("exit %d, stdout %q: a drone hook exits 0 and prints nothing", code, out)
			}
			letters := eventLetters(t, d)
			if r.subject == "" {
				if len(letters) != 0 {
					t.Fatalf("letters %v, want none", letters)
				}
			} else {
				if len(letters) != 1 {
					t.Fatalf("letters %v, want one", letters)
				}
				l := letters[0]
				body := strings.ReplaceAll(r.body, "%D", dd)
				if l["subject"] != r.subject || l["kind"] != r.kind || l["body"] != body || l["from"] != "d1" {
					t.Errorf("letter %v, want subject %q kind %q body %q", l, r.subject, r.kind, body)
				}
			}
			m, _ := drone.LoadMeta(filepath.Join(dd, "meta.json"))
			if r.sid != "" && m.Get("session_id") != r.sid {
				t.Errorf("meta %s, want session_id %s", m.JQ(), r.sid)
			}
			c, _ := os.ReadFile(filepath.Join(dd, ".context"))
			if !strings.HasPrefix(string(c), r.context) || (r.context == "") != (len(c) == 0) {
				t.Errorf(".context %q, want %q…", c, r.context)
			}
		})
	}
}
