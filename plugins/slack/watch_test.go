package slack

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Cases the shell watch's suite did not have: the outage letters, a conversation that keeps
// failing, what the reader's session reports, the reader's lock-down, its account, and a letter
// that is not delivered.

func TestOutageLettersOncePerOutage(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.replay("not json")
	for range 4 {
		e.run()
		e.eq(e.rc, 1, "a failed run exits 1")
	}
	e.eq(e.letters, 1, "one DOWN letter for four failed runs")
	e.has(e.mail(), "subject=SLACK WATCH DOWN: reader gave no usable JSON")
	e.has(e.mail(), "on the default account.")
	e.eq(strings.Split(e.read(filepath.Join(e.W, failsName)), "\n")[0], "4", "the streak")
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[]}]}`)
	e.run()
	e.eq(e.letters, 1, "one good run is not yet a recovery")
	e.run()
	e.eq(e.letters, 2, "the OK letter")
	e.has(e.mail(), "subject=SLACK WATCH OK again")
	e.run()
	e.eq(e.letters, 2, "silence after")
}

func TestUndeliveredDownRetried(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.conf("dm Bob D1", "self "+me, "fail_limit 2", "account work")
	e.replay(`{"results":[]}`)
	e.sendFail = true
	e.run()
	e.run()
	if _, err := os.Stat(filepath.Join(e.W, downName)); err == nil {
		t.Fatal("down marker without a delivered letter")
	}
	e.sendFail = false
	e.run()
	e.eq(e.letters, 1, "the DOWN letter, retried")
	e.has(e.mail(), "slack-watch failed 3 runs in a row")
	e.has(e.mail(), "first error: every read failed (0 of 1 answered): no result for any conversation")
}

func TestConversationThatKeepsFailing(t *testing.T) {
	e := newEnv(t)
	e.front("alpha", "first area")
	e.conf("dm Bob D1", "dm Carol D2 alpha", "self "+me)
	e.marks("D1 "+e.ts(-3600), "D2 "+e.ts(-3600))
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[]},{"key":"D2","ok":false,"error":"channel_not_found\n  again"}]}`)
	for range 4 {
		e.run()
		e.eq(e.rc, 0, "the other conversation works: the run did")
	}
	e.eq(e.letters, 1, "one letter")
	e.has(e.mail(), "=== front=alpha subject=SLACK WATCH: cannot read Carol: channel_not_found again\nslack-watch could not read Carol (D2) in 3 runs in a row;")
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[]},{"key":"D2","ok":true,"messages":[]}]}`)
	e.run()
	e.run()
	e.eq(e.letters, 2, "and one when it reads again")
	e.has(e.mail(), "=== front=alpha subject=SLACK WATCH: Carol read again\nslack-watch reads Carol (D2) again: 2 reads in a row worked.")
	entries, _ := os.ReadDir(filepath.Join(e.W, readFailsDir))
	e.eq(len(entries), 0, "counts cleared")
}

func TestSessionChecks(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.recordedReader()
	read := evRead("c1", toolChannel, "D1")
	e.session(1, evInit(), read, evResult("c1"),
		`{"type":"result","is_error":false,"permission_denials":[{"tool_name":"Bash"},{"tool_name":"`+slackTool+`slack_send_message"}],"structured_output":{"results":[{"key":"D1","ok":true,"messages":[]}]}}`)
	e.session(2, `{"type":"system","subtype":"init","mcp_servers":[{"name":"plugin:slack:slack","status":"needs-auth"}]}`, `{"type":"result","is_error":false}`)
	e.session(3, `{"type":"result","is_error":true,"subtype":"error_max_turns"}`)
	e.session(4, evInit(), `{"type":"result","is_error":false,"num_turns":2,"structured_output":{"results":[]}}`)
	e.session(5, evInit(), read, `{"type":"result","is_error":false,"result":"done: {\"results\":[{\"key\":\"D1\",\"ok\":true,\"messages\":[]}]}"}`)
	e.session(6, evInit(), `{"type":"result","is_error":false,"structured_output":{"results":[{"key":"D1","ok":true,"messages":[]}]}}`)
	e.session(7, evInit())
	want := []string{
		"",
		"the Slack MCP server is needs-auth — is the slack plugin logged in (/mcp)?",
		"reader reported an error: error_max_turns",
		"the reader made no Slack read (num_turns=2) — is the Slack MCP server connected?",
		"",
		"the reader made no Slack read (num_turns=None) — is the Slack MCP server connected?",
		"reader gave no result (the session ended before its answer)",
	}
	for i, w := range want {
		e.run()
		if w == "" {
			e.eq(e.rc, 0, "run "+string(rune('1'+i)))
			continue
		}
		e.has(e.err, "slack-watch: "+w)
	}
	e.has(e.mail(), "subject=SLACK WATCH: the reader asked for denied tools: Bash "+slackTool+"slack_send_message")
	e.has(e.mail(), "Nothing was written to Slack (the calls were refused).")
	e.eq(strings.Count(e.mail(), "denied tools"), 1, "one denial letter")
}

func TestReaderCommandLineAndAccount(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.recordedReader()
	t.Setenv("CLAUDE_CODE_EFFORT_LEVEL", "high")
	e.conf("dm Bob D1", "self "+me, "model reader-model", "account work")
	e.write(filepath.Join(e.claude, "rc1"), "5\n")
	e.write(filepath.Join(e.claude, "stderr1"), "first line\nthe last line\n\n")
	e.run()
	e.eq(e.rc, 1, "rc")
	e.has(e.err, "slack-watch: reader failed (rc=5): the last line")
	args := e.read(filepath.Join(e.claude, "args1"))
	for _, a := range []string{"-p\n--model\nreader-model\n--effort\nlow\n--tools\nToolSearch\n--permission-mode\ndontAsk\n--settings\n",
		"--no-session-persistence\n--output-format\nstream-json\n--verbose\n--json-schema\n", `"deny": [`, `"disableAllHooks": true`} {
		e.has(args, a)
	}
	env := e.read(filepath.Join(e.claude, "env1"))
	e.has(env, "CLAUDE_CONFIG_DIR="+filepath.Join(e.T, ".claude-work")+"\n")
	e.hasnt(env, "CLAUDE_CODE_EFFORT_LEVEL")
	// account default: no CLAUDE_CONFIG_DIR at all; no account: the job's own
	e.conf("dm Bob D1", "self "+me, "account default")
	e.run()
	e.hasnt(e.read(filepath.Join(e.claude, "env2")), "CLAUDE_CONFIG_DIR=")
	e.conf("dm Bob D1", "self "+me)
	e.run()
	e.has(e.read(filepath.Join(e.claude, "env3")), "CLAUDE_CONFIG_DIR="+filepath.Join(e.T, "cfg")+"\n")
	e.conf("dm Bob D1", "self "+me, "account ../x")
	e.run()
	e.has(e.err, `account "../x"`)
}

func TestReaderThatIgnoresSIGTERM(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.recordedReader()
	e.vars["HIVE_SLACK_READ_TIMEOUT"] = "1"
	e.conf("dm Bob D1", "self "+me, "kill_after 1")
	e.write(filepath.Join(e.claude, "sleep1"), "30\n")
	e.run()
	e.has(e.err, "slack-watch: reader failed (rc=137): timed out after 1 s, ignored SIGTERM, killed 1 s later")
}

func TestPreflightRefusesAnOpenSlackServer(t *testing.T) {
	e := newEnv(t)
	e.watched()
	e.recordedReader()
	cfg := filepath.Join(e.T, "cfg")
	e.write(filepath.Join(cfg, "settings.json"), `{"permissions":{"allow":["`+slackTool+`slack_read_channel","`+slackTool+`slack_send_message(x)","Read"]}}`)
	e.write(filepath.Join(e.W, ".claude", "settings.local.json"), `{"permissions":{"allow":["mcp__*"]}}`)
	e.write(filepath.Join(cfg, ".claude.json"), `{"projects":{"`+e.W+`/":{"allowedTools":["mcp__plugin_slack_slack"]}}}`)
	e.run()
	e.eq(e.rc, 1, "rc")
	e.has(e.err, "slack-watch: preflight: the user's settings allow mcp__* mcp__plugin_slack_slack "+slackTool+"slack_send_message(x) — the reader could write to Slack; remove the rule")
	e.eq(e.calls(), "", "the reader never ran")
}

func TestUndeliveredLetterKeepsMarkers(t *testing.T) {
	e := newEnv(t)
	e.watched()
	before := e.marksFile() + "|" + e.state()
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[{"user":"U2","ts":"` + e.ts(-5) + `","text":"new"}]}]}`)
	e.sendFail = true
	e.run()
	e.has(e.err, "slack-watch: could not mail the coordinator of front default: SLACK: Bob new")
	e.eq(e.marksFile()+"|"+e.state(), before, "markers and thread state unchanged")
	e.sendFail = false
	e.run()
	e.eq(e.letters, 1, "mailed on the next run")
	e.has(e.marksFile(), "D1 "+e.ts(-5))
}

func TestFutureMarkersAndMessages(t *testing.T) {
	e := newEnv(t)
	e.conf("dm Bob D1", "dm Olivia D2", "self "+me)
	thread := "THREAD-D2-" + e.ts(-500)
	e.marks("D2 "+e.ts(999999), thread+" "+e.ts(999999))
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[{"user":"U2","ts":"` + e.ts(-5) + `","text":"old"}]},
 {"key":"D2","ok":true,"messages":[{"user":"U3","user_name":"Olivia","ts":"` + e.ts(-50) + `","text":"from start"},{"user":"U3","ts":"` + e.ts(99999) + `","text":"future"}]},
 {"key":"` + thread + `","ok":true,"messages":[{"user":"U3","ts":"` + e.ts(-40) + `","text":"r"}]}]}`)
	e.run()
	e.has(e.err, "slack-watch: marker of D2 is in the future ("+e.ts(999999)+") — ignored, read from the start")
	e.has(e.err, "slack-watch: D2: ts "+e.ts(99999)+" is in the future — ignored")
	e.has(e.err, "slack-watch: first read of Bob (D1): marker set, earlier messages not mailed")
	e.eq(e.letters, 2, "D2 from the start, its thread")
	e.hasnt(e.mail(), "future")
	e.hasnt(e.mail(), "old")
	e.has(e.marksFile(), "D2 "+e.ts(-50))
	e.has(e.marksFile(), thread+" "+e.ts(-40))
}

func TestNothingToWatch(t *testing.T) {
	e := newEnv(t)
	os.Remove(filepath.Join(e.hive, confName))
	e.run()
	e.eq(e.rc, 0, "rc")
	e.has(e.err, "slack-watch: no "+filepath.Join(e.hive, confName)+" — nothing to watch")
	e.conf("self U1")
	e.run()
	e.eq(strings.TrimSpace(e.out), "slack-watch: no DM and no thread to watch", "stdout")
	fi, err := os.Stat(e.W)
	must(t, err)
	e.eq(fi.Mode().Perm(), os.FileMode(0o700), "state directory mode")
}

// The plugin as hc-hive runs it: the manifest, the job, the command and the text, through the exec
// protocol.
func TestExecProtocol(t *testing.T) {
	e := newEnv(t)
	p := &Plugin{HiveDir: e.hive, Getenv: func(k string) string { return e.vars[k] }, Send: func(context.Context, string, string, string, string, string) error { return nil }}
	serve := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		p.Stdout, p.Stderr = &out, &errb
		rc := hiveplugin.ServeArgs(context.Background(), p.Serve(), args, strings.NewReader(`{"protocol":1}`), &out, &errb)
		return rc, out.String(), errb.String()
	}
	rc, out, _ := serve("hive-plugin", "manifest")
	var m hiveplugin.Manifest
	must(t, json.Unmarshal([]byte(out), &m))
	j, ok := m.Job(JobWatch)
	if rc != 0 || m.Name != "slack" || !ok || j.Timeout != "6m" || !m.Has(hiveplugin.CapText) || m.CommandNames()[0] != "slack" || m.MailLabels["SLACK:"] != "SLACK" {
		t.Fatalf("manifest: rc %d %s", rc, out)
	}
	e.watched()
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[]}]}`)
	if rc, _, errs := serve("hive-plugin", "job", "watch"); rc != 0 {
		t.Fatalf("job: rc %d %s", rc, errs)
	}
	e.replay("garbage")
	if rc, _, errs := serve("hive-plugin", "job", "watch"); rc != 1 || !strings.Contains(errs, "reader gave no usable JSON") {
		t.Fatalf("failed job: rc %d %s", rc, errs)
	}
	if rc, out, _ := serve("hive-plugin", "text", hiveplugin.SlotCreed); rc != 0 || !strings.Contains(out, "SLACK WATCH DOWN") || !strings.Contains(out, filepath.Join(e.hive, marksName)) {
		t.Fatalf("text: rc %d %s", rc, out)
	}
	if rc, out, _ := serve("hive-plugin", "text", hiveplugin.SlotFooter); rc != 0 || out != "" {
		t.Fatalf("text of another slot: %q", out)
	}
	e.replay(`{"results":[{"key":"D1","ok":true,"messages":[{"user":"U2","ts":"` + e.ts(-5) + `","text":"hi"}]}]}`)
	if rc, out, _ := serve("watch", "--dry-run"); rc != 0 || out != "SLACK: Bob hi\n["+localMinute(fts(e.ts(-5)))+"] U2 — channel D1, ts "+e.ts(-5)+"\nhi\n---\n" {
		t.Fatalf("hc-hive slack watch --dry-run: rc %d %q", rc, out)
	}
	if rc, _, _ := serve("bogus"); rc != 2 {
		t.Fatalf("unknown command: rc %d", rc)
	}
	if rc, out, _ := serve("__completeNoDesc", "watch", ""); rc != 0 || out != "--dry-run\n:4\n" {
		t.Fatalf("completion: %q", out)
	}
	os.Remove(filepath.Join(e.hive, confName))
	if _, out, _ := serve("hive-plugin", "text", hiveplugin.SlotCreed); out != "" {
		t.Fatalf("text without a conf: %q", out)
	}
}
